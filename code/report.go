package code

import (
	"errors"
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/trustabl/shadow-ai/schema"
)

// ConnectorID is the id of the code scan in a report's sources block and on
// every observation it makes.
const ConnectorID = "code"

// ToolName is the name this tool gives in a report's tool block.
const ToolName = "trustabl-discover"

// ReportMeta is what a report says about the run, beyond the scan result.
// Gaps are extra report gaps, such as signatures_stale.
type ReportMeta struct {
	Collector, ToolVersion, Signatures, RunID string
	Now                                       time.Time
	Gaps                                      []string
	// Tested is the sources entry's test status. Only "live" gives live;
	// anything else, the empty value included, gives untested.
	Tested string
}

const (
	agentConfidence   = 100
	controlConfidence = 90
	leadConfidence    = 50
	maxBuildRounds    = 8
)

var (
	evidenceToken = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._:/@+-]{0,127}$`)
	commitShape   = regexp.MustCompile(`^[0-9a-f]{40}$`)
)

// entry is one observation on its way into the report, with the names an
// agent may fall back to when the schema refuses the one it has.
type entry struct {
	obs   schema.Observation
	names []string
	next  int
	// sortKey is the fingerprint, or for a part the evidence path.
	sortKey string
	// workflow marks an agent of a workflow file. Such an agent has two entries,
	// side by side.
	workflow bool
}

var kindRank = map[string]int{schema.KindAgent: 0, schema.KindLead: 1, schema.KindPart: 2, schema.KindControl: 3}

// BuildReport turns a scan result into a version 2 report that schema.ParseReport
// accepts. A name the schema refuses falls back to the next one; any other
// observation or setup it refuses is left out and counted in values_left_out.
// Past schema.MaxObservations, the rest are left out and skipped_cap is named. For
// an agent of a workflow file, workflow_files_not_read is named in place of both.
// It fails only when the report itself is refused: a bad collector, run id or time.
func BuildReport(res *Result, meta ReportMeta) (*schema.Report, error) {
	if res == nil {
		return nil, errors.New("no scan result to report")
	}
	at := meta.Now.UTC().Format(time.RFC3339)
	var entries []*entry
	var setups []schema.Setup
	for i := range res.Repos {
		rr := &res.Repos[i]
		if rr.Name == "" {
			continue
		}
		e, s := repoEntries(rr, meta, at)
		entries = append(entries, e...)
		setups = append(setups, s...)
	}
	sort.SliceStable(entries, func(i, j int) bool {
		a, b := entries[i], entries[j]
		if a.obs.Source != b.obs.Source {
			return a.obs.Source < b.obs.Source
		}
		if ra, rb := kindRank[a.obs.Kind], kindRank[b.obs.Kind]; ra != rb {
			return ra < rb
		}
		if a.sortKey != b.sortKey {
			return a.sortKey < b.sortKey
		}
		return a.obs.Name < b.obs.Name
	})
	sort.SliceStable(setups, func(i, j int) bool {
		if setups[i].Repo != setups[j].Repo {
			return setups[i].Repo < setups[j].Repo
		}
		return setups[i].Client < setups[j].Client
	})
	extra := gaps{}
	entries = fit(entries, extra)

	for round := 0; round < maxBuildRounds; round++ {
		report := assemble(res, meta, at, entries, setups, extra)
		raw, err := report.Canonical()
		if err != nil {
			return nil, errors.New("the report could not be encoded")
		}
		_, refusals := schema.ParseReport(raw, meta.Now)
		if len(refusals) == 0 {
			return report, nil
		}
		dropObs := map[int]bool{}
		dropSetup := map[int]bool{}
		for _, rf := range refusals {
			switch {
			case rf.Index == schema.WholeReport:
				return nil, errors.New("the report is refused: " + rf.Text())
			case rf.Block == "":
				e := entries[rf.Index]
				if e.obs.Kind == schema.KindAgent && rf.Field == "name" && e.next < len(e.names) {
					e.obs.Name = e.names[e.next]
					e.next++
					continue
				}
				dropObs[rf.Index] = true
			case rf.Block == schema.BlockSetups:
				dropSetup[rf.Index] = true
			default:
				return nil, errors.New("the report is refused: " + rf.Block + " " + rf.Text())
			}
		}
		if len(dropObs) > 0 {
			var kept []*entry
			for i, e := range entries {
				switch {
				case !dropObs[i]:
					kept = append(kept, e)
				case e.workflow:
					extra.add(GapWorkflowFilesNotRead)
				default:
					extra.add(GapValuesLeftOut)
				}
			}
			entries = kept
		}
		if len(dropSetup) > 0 {
			var kept []schema.Setup
			for i, s := range setups {
				if !dropSetup[i] {
					kept = append(kept, s)
				}
			}
			setups = kept
			extra.add(GapValuesLeftOut)
		}
	}
	return nil, errors.New("the report could not be made to pass the schema")
}

// fit leaves out the entries a report has no room for, and names the gap. The
// agents of workflow files go first: anyone who can open a pull request can write
// many of them, and they must not push the others out. Controls go next: an agent
// without its control reads as not checked, and one left out is not seen at all.
func fit(entries []*entry, extra gaps) []*entry {
	over := len(entries) - schema.MaxObservations
	if over <= 0 {
		return entries
	}
	flows := 0
	for _, e := range entries {
		if e.workflow {
			flows++
		}
	}
	if flows > 0 {
		extra.add(GapWorkflowFilesNotRead)
	}
	if over > flows {
		extra.add(schema.GapSkippedCap)
	}
	room := max(0, flows-over) / 2 * 2 // both entries of an agent, or none
	over -= flows
	var kept []*entry
	for _, e := range entries {
		if e.workflow {
			if room == 0 {
				continue
			}
			room--
		}
		if e.obs.Kind == schema.KindControl && over > 0 {
			over--
			continue
		}
		kept = append(kept, e)
	}
	return kept[:min(len(kept), schema.MaxObservations)]
}

func assemble(res *Result, meta ReportMeta, at string, entries []*entry, setups []schema.Setup, extra gaps) *schema.Report {
	gapSet := map[string]bool{}
	for _, g := range res.Gaps {
		gapSet[g] = true
	}
	for i := range res.Repos {
		for _, g := range res.Repos[i].Gaps {
			gapSet[g] = true
		}
	}
	for _, g := range meta.Gaps {
		gapSet[g] = true
	}
	for g := range extra {
		gapSet[g] = true
	}
	var gapList []string
	for g := range gapSet {
		gapList = append(gapList, g)
	}
	sort.Strings(gapList)

	roles := []string{schema.RoleAccess, schema.RoleFound, schema.RoleIdentity, schema.RoleRisk}
	if slices.ContainsFunc(entries, func(e *entry) bool { return e.obs.Kind == schema.KindControl }) {
		roles = slices.Insert(roles, 1, schema.RoleControl)
	}
	src := schema.SourceEntry{
		ID:           ConnectorID,
		Roles:        roles,
		Status:       "used",
		Tested:       testedStatus(meta.Tested),
		Observations: len(entries),
	}
	r := &schema.Report{
		SchemaVersion: schema.Version2,
		Collector:     meta.Collector,
		ReportedAt:    at,
		Observations:  make([]schema.Observation, 0, len(entries)),
		Tool:          &schema.Tool{Name: ToolName, Version: meta.ToolVersion, Signatures: meta.Signatures},
		Run:           &schema.Run{ID: meta.RunID, Part: 1, Parts: 1},
		Setups:        setups,
	}
	if len(gapList) > 0 {
		// Every gap is listed, but a standing limit alone leaves the source read in full.
		if degrades(gapList) {
			src.Status = "partial"
		}
		src.Gaps = gapList
		nc := append([]string(nil), gapList...)
		r.NotCovered = &nc
	}
	r.Sources = []schema.SourceEntry{src}
	for _, e := range entries {
		r.Observations = append(r.Observations, e.obs)
	}
	return r
}

// repoEntries makes the observations and setups of one repo that has a name.
func repoEntries(rr *RepoResult, meta ReportMeta, at string) ([]*entry, []schema.Setup) {
	source := "repo:" + rr.Name
	repoKey := source
	var images []string
	for _, k := range rr.LinkKeys {
		if strings.HasPrefix(k, "image:") {
			images = append(images, k)
		}
	}
	base := func(kind string) schema.Observation {
		return schema.Observation{
			SchemaVersion: schema.Version2,
			Kind:          kind,
			Collector:     meta.Collector,
			Connector:     ConnectorID,
			Role:          schema.RoleFound,
			Source:        source,
			ObservedAt:    at,
		}
	}
	keySet := func(extra ...string) []string {
		set := map[string]bool{repoKey: true}
		for _, k := range images {
			set[k] = true
		}
		for _, k := range extra {
			set[k] = true
		}
		out := make([]string, 0, len(set))
		for k := range set {
			out = append(out, k)
		}
		sort.Strings(out)
		return out
	}

	var out []*entry
	for _, a := range rr.Agents {
		o := base(schema.KindAgent)
		o.Layer = 1
		o.AgentType = "code_agent"
		o.Confidence = agentConfidence
		o.Fingerprint = repoKey + ":" + a.Path + "#" + a.ID
		o.Keys = keySet(o.Fingerprint)
		ev := schema.Evidence{"kind": "repo_file", "path": a.Path}
		if a.StartLine > 0 {
			ev["start_line"] = a.StartLine
		}
		if evidenceToken.MatchString(a.SDK) {
			ev["sdk"] = a.SDK
		}
		if evidenceToken.MatchString(a.Language) {
			ev["language"] = a.Language
		}
		o.Evidence = ev
		if a.Owner.Via == ViaCodeOwners && schema.ValidAddress(a.Owner.Person) {
			o.Person = a.Owner.Person
		}
		var names []string
		for _, n := range []string{a.Name, fileStem(a.Path), a.ID} {
			if n != "" && (len(names) == 0 || names[len(names)-1] != n) {
				names = append(names, n)
			}
		}
		if len(names) > 0 {
			o.Name = names[0]
		}
		out = append(out, &entry{obs: o, names: names, next: 1, sortKey: o.Fingerprint, workflow: a.Workflow != nil})
		if a.Workflow != nil {
			// What the workflow says about it, on the same fingerprint, so both
			// are one agent.
			o.Evidence = workflowRecord(a.Workflow)
			out = append(out, &entry{obs: o, names: names, next: 1, sortKey: o.Fingerprint, workflow: true})
		}
		for _, c := range a.Controls {
			co := base(schema.KindControl)
			co.Role = schema.RoleControl
			co.Confidence = controlConfidence
			co.Keys = []string{o.Fingerprint}
			co.Evidence = schema.Evidence{"kind": "repo_file", "path": c.Path}
			co.Attributes = schema.Attributes{"mechanism": c.Mechanism, "strength": 1, "mode": "observe", "target": o.Fingerprint}
			if c.Enforced {
				co.Attributes["strength"], co.Attributes["mode"] = 2, "enforce"
			}
			out = append(out, &entry{obs: co, sortKey: o.Fingerprint})
		}
	}

	if c := rr.Candidate; c != nil {
		o := base(schema.KindLead)
		o.Layer = 1
		o.AgentType = "code_agent"
		o.Confidence = leadConfidence
		o.Name = rr.Name
		o.Fingerprint = repoKey + ":" + c.Path
		o.Keys = keySet()
		ev := schema.Evidence{"kind": "repo_file", "path": c.Path}
		if evidenceToken.MatchString(c.Framework) {
			ev["sdk"] = c.Framework
			if evidenceToken.MatchString(c.Language) {
				ev["language"] = c.Language
			}
		}
		o.Evidence = ev
		if schema.ValidAddress(c.Owner.Person) {
			o.Person = c.Owner.Person
		}
		out = append(out, &entry{obs: o, sortKey: o.Fingerprint})
	}

	var setups []schema.Setup
	for _, s := range rr.Setups {
		su := schema.Setup{Repo: rr.Name, Client: s.Client, Findings: s.Findings}
		for _, p := range s.Parts {
			su.Parts = append(su.Parts, p.Part)
			o := base(schema.KindPart)
			o.Confidence = agentConfidence
			o.Keys = []string{repoKey}
			o.Evidence = schema.Evidence{"kind": "repo_file", "path": p.Path}
			at := schema.Attributes{"part_type": p.Part.Type, "client": s.Client, "scope": p.Part.Scope, "name": p.Part.Name}
			if len(p.Part.Tools) > 0 {
				at["tools"] = append([]string(nil), p.Part.Tools...)
			}
			if len(p.Part.Flags) > 0 {
				at["flags"] = append([]string(nil), p.Part.Flags...)
			}
			if p.Model != "" {
				at["model"] = p.Model
			}
			if p.Rules != nil {
				at["rules"] = map[string]any{"allow": p.Rules.Allow, "ask": p.Rules.Ask, "deny": p.Rules.Deny}
			}
			if p.DefaultMode != "" {
				at["default_mode"] = p.DefaultMode
			}
			o.Attributes = at
			out = append(out, &entry{obs: o, sortKey: p.Path})
		}
		setups = append(setups, su)
	}
	return out, setups
}

// workflowRecord is the evidence of how a workflow starts an agent: the job, the
// agent's action, its version and the events. A version or an event that the
// schema does not take is left out.
func workflowRecord(w *Workflow) schema.Evidence {
	ev := schema.Evidence{"kind": "platform_record", "platform": "github-actions", "agent_id": w.Job, "built_with": w.Agent}
	events := make([]string, len(w.Events))
	for i, e := range w.Events {
		events[i] = strings.ReplaceAll(e, "_", "-") // the schema takes no underscore here
	}
	if kept, _ := schema.KeepEvidenceValues("platform_record", "channels", events); len(kept) > 0 {
		ev["channels"] = kept
	}
	ref := w.Ref
	if commitShape.MatchString(ref) {
		ref = ref[:12] // a full commit reads as a secret
	}
	if kept, _ := schema.KeepEvidenceValues("platform_record", "versions", []string{ref}); len(kept) > 0 {
		ev["versions"] = kept
	}
	return ev
}

// fileStem is a path's file name without its extension.
func fileStem(p string) string {
	b := path.Base(strings.ReplaceAll(p, `\`, "/"))
	if b == "." || b == "/" {
		return ""
	}
	return strings.TrimSuffix(b, path.Ext(b))
}

// testedStatus keeps "live" and turns every other value into "untested", so
// a source is never called tested by mistake.
func testedStatus(s string) string {
	if s == "live" {
		return s
	}
	return "untested"
}
