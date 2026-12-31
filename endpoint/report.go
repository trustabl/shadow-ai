package endpoint

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/trustabl/shadow-ai/schema"
)

const (
	defaultCollector = "discover-endpoint"
	connectorID      = "endpoint"
	maxNotCovered    = 64
)

// ReportOptions is what BuildReport takes besides the scan result.
type ReportOptions struct {
	Collector string // "" gives "discover-endpoint"
	At        time.Time
	Interval  int // 0: absent
	Tool      schema.Tool
	Stale     bool      // signatures past their age
	Now       time.Time // the schema's clock
	// Tested is the sources entry's test status. Only "live" gives live;
	// anything else, the empty value included, gives untested.
	Tested string
}

// Summary is what the stderr line says.
type Summary struct {
	Observations, Homes, OtherAccounts int
	Gaps                               map[string]int // counted codes, report-time ones included
	Static                             []string       // codes named without a count
	Complete                           bool
}

// Output is a built report with the owner claim of each observation.
type Output struct {
	Report  *schema.Report
	Owners  []OwnerClaim // Owners[i] is the owner claim of Report.Observations[i]
	Summary Summary
}

// Line is the one summary line for stderr.
func (s Summary) Line() string {
	var b strings.Builder
	fmt.Fprintf(&b, "endpoint: %s, %s read", plural(s.Observations, "observation", "observations"),
		plural(s.Homes, "home", "homes"))
	if s.OtherAccounts > 0 {
		fmt.Fprintf(&b, ", %s not read", plural(s.OtherAccounts, "other account", "other accounts"))
	}
	var items []string
	for code, n := range s.Gaps {
		items = append(items, fmt.Sprintf("%s=%d", code, n))
	}
	items = append(items, s.Static...)
	sort.Slice(items, func(i, j int) bool {
		return strings.SplitN(items[i], "=", 2)[0] < strings.SplitN(items[j], "=", 2)[0]
	})
	if len(items) > 0 {
		b.WriteString("; not covered: " + strings.Join(items, ", "))
	}
	return b.String()
}

func plural(n int, one, many string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, one)
	}
	return fmt.Sprintf("%d %s", n, many)
}

// Priority classes, lowest first. Past the cap the later ones are dropped.
const (
	prioDevice = iota
	prioControl
	prioAgent
	prioSettings
	prioPlugin
	prioSkill
)

type candidate struct {
	obs   schema.Observation
	claim OwnerClaim
	prio  int
	canon []byte
}

var gapCode = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

// BuildReport turns a scan into one schema version 2 report. Every
// observation passes schema.ParseReport on its own first; a refused optional
// field is removed, a refused required one drops the observation.
func BuildReport(res *Result, o ReportOptions) (Output, error) {
	collector := o.Collector
	if collector == "" {
		collector = defaultCollector
	}
	at := o.At
	if at.IsZero() {
		at = o.Now
	}
	at = at.UTC().Truncate(time.Second)
	now := o.Now
	if now.IsZero() {
		now = time.Now()
	}
	counts := map[string]int{}
	for code, n := range res.Gaps {
		if n > 0 && gapCode.MatchString(code) {
			counts[code] = n
		}
	}

	b := &builder{
		res: res, collector: collector, at: at.Format("2006-01-02T15:04:05Z"), counts: counts,
		deviceKeys: deviceKeys(res.Machine),
	}
	b.collect()

	var kept []candidate
	seen := map[string]bool{}
	for _, c := range b.cands {
		fitted, removed, ok := schema.Fit(c.obs, res.Machine.Name, now)
		if removed > 0 {
			counts[GapLabel] += removed
		}
		if !ok {
			counts[GapInvalid]++
			continue
		}
		c.obs = fitted
		canon, err := fitted.Canonical()
		if err != nil {
			counts[GapInvalid]++
			continue
		}
		c.canon = canon
		id := string(canon) + "\x00" + c.claim.Via + "\x00" + c.claim.Account + "\x00" + c.claim.Person
		if c.claim.OwnerLooked {
			id += "\x00looked"
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		kept = append(kept, c)
	}
	sort.SliceStable(kept, func(i, j int) bool {
		if kept[i].prio != kept[j].prio {
			return kept[i].prio < kept[j].prio
		}
		return bytes.Compare(kept[i].canon, kept[j].canon) < 0
	})
	if len(kept) > schema.MaxObservations {
		counts[schema.GapSkippedCap] += len(kept) - schema.MaxObservations
		kept = kept[:schema.MaxObservations]
	}

	// The cap can drop observations, so whether the scan read everything is
	// decided after it.
	complete := res.Complete && readInFull(counts)

	static := b.staticCodes(o.Stale)
	var rep *schema.Report
	for round := 0; ; round++ {
		built := b.report(kept, o, counts, static, complete)
		raw, err := json.Marshal(built)
		if err != nil {
			return Output{}, fmt.Errorf("endpoint: encoding the report: %w", err)
		}
		parsed, refusals := schema.ParseReport(raw, now)
		if len(refusals) == 0 {
			rep = parsed
			break
		}
		drop := map[int]bool{}
		for _, r := range refusals {
			if r.Index < 0 || r.Block != "" {
				return Output{}, fmt.Errorf("endpoint: the report was refused: %s", r.Text())
			}
			drop[r.Index] = true
		}
		if round >= 3 {
			return Output{}, fmt.Errorf("endpoint: the report was refused: %s", refusals[0].Text())
		}
		var next []candidate
		for i, c := range kept {
			if drop[i] {
				counts[GapInvalid]++
				continue
			}
			next = append(next, c)
		}
		kept = next
	}

	owners := make([]OwnerClaim, len(kept))
	for i, c := range kept {
		owners[i] = c.claim
	}
	sum := Summary{
		Observations:  len(kept),
		Homes:         len(res.Homes),
		OtherAccounts: res.OtherAccounts,
		Gaps:          counts,
		Static:        static,
		Complete:      complete,
	}
	return Output{Report: rep, Owners: owners, Summary: sum}, nil
}

// builder holds what building the candidates needs.
type builder struct {
	res        *Result
	collector  string
	at         string
	counts     map[string]int
	deviceKeys []string
	cands      []candidate
}

func deviceKeys(m Machine) []string {
	keys := []string{"device-name:" + m.Name}
	for _, k := range []string{m.SerialKey, m.UUIDKey} {
		if k != "" {
			keys = append(keys, k)
		}
	}
	return keys
}

// claimOf returns the claim of the home h, read from the Result's homes.
func (b *builder) claimOf(h *Home) OwnerClaim {
	if h == nil || !h.Person {
		return OwnerClaim{}
	}
	for i := range b.res.Homes {
		if homeKey(&b.res.Homes[i]) == homeKey(h) {
			return b.res.Homes[i].Owner
		}
	}
	return h.Owner
}

// singlePerson reports whether --person is the owner of every item.
func (b *builder) singlePerson() bool {
	return b.res.PersonAccounts <= 1 && schema.ValidPerson(strings.ToLower(strings.TrimSpace(b.res.Person)))
}

func (b *builder) givenPerson() string {
	p := strings.ToLower(strings.TrimSpace(b.res.Person))
	if schema.ValidPerson(p) {
		return p
	}
	return ""
}

// personOf is the person of an agent or lead in home h.
func (b *builder) personOf(h *Home) string {
	if b.singlePerson() {
		return b.givenPerson()
	}
	if h == nil || !h.Person {
		return b.givenPerson()
	}
	return b.claimOf(h).Person
}

func (b *builder) base(kind, role string, confidence int, keys []string) schema.Observation {
	return schema.Observation{
		SchemaVersion: schema.Version2,
		Kind:          kind,
		Collector:     b.collector,
		Connector:     connectorID,
		Role:          role,
		Source:        "device:" + b.res.Machine.Name,
		ObservedAt:    b.at,
		Confidence:    confidence,
		Keys:          append([]string(nil), keys...),
	}
}

func fileEvidence(path string) schema.Evidence {
	return schema.Evidence{"kind": "file", "path": path}
}

func (b *builder) add(obs schema.Observation, claim OwnerClaim, prio int) {
	b.cands = append(b.cands, candidate{obs: obs, claim: claim, prio: prio})
}

func (b *builder) collect() {
	res := b.res
	m := res.Machine

	dev := b.base(schema.KindDevice, schema.RoleFound, 100, b.deviceKeys)
	dev.Evidence = fileEvidence(m.EvidencePath)
	dev.Attributes = schema.Attributes{"device": m.Name, "os": m.OS}
	if m.OSVersion != "" {
		dev.Attributes["os_version"] = m.OSVersion
	}
	if b.singlePerson() {
		dev.Attributes["owner"] = b.givenPerson()
	}
	b.add(dev, OwnerClaim{}, prioDevice)

	for _, c := range res.Controls {
		o := b.base(schema.KindControl, schema.RoleControl, 90, b.deviceKeys)
		o.Evidence = fileEvidence(c.Evidence)
		o.Attributes = schema.Attributes{"mechanism": c.Mechanism, "strength": c.Strength, "mode": "enforce"}
		if c.LogsOnly {
			o.Attributes["mode"] = "observe"
		}
		if c.Target != "" {
			o.Attributes["target"] = c.Target
		}
		b.add(o, OwnerClaim{}, prioControl)
	}

	for _, f := range res.Findings {
		if f.Product == nil {
			continue
		}
		person := b.personOf(f.Home)
		if f.Product.Kind == schema.KindLead && person == "" {
			b.counts[GapLeadNoPerson]++
			continue
		}
		keys := b.deviceKeys
		if k := agentKey(f.Product); k != "" {
			keys = append(append([]string(nil), keys...), k)
		}
		o := b.base(f.Product.Kind, schema.RoleFound, f.Product.Confidence, keys)
		o.Layer = f.Product.Layer
		o.AgentType = f.Product.AgentType
		o.Name = f.Product.Name
		o.Fingerprint = "process:" + f.Product.ID
		o.Person = person
		o.Evidence = copyEvidence(f.Evidence)
		b.add(o, b.claimOf(f.Home), prioAgent)
	}

	for _, p := range res.Parts {
		o := b.base(schema.KindPart, schema.RoleFound, 90, b.deviceKeys)
		o.Evidence = fileEvidence(p.Evidence)
		o.Attributes = copyAttrs(p.Attrs)
		prio := prioSkill
		switch pt, _ := p.Attrs["part_type"].(string); pt {
		case "settings", "hook", "instructions":
			prio = prioSettings
		case "plugin":
			prio = prioPlugin
		}
		b.add(o, b.claimOf(p.Home), prio)
	}
}

func copyEvidence(e schema.Evidence) schema.Evidence {
	out := make(schema.Evidence, len(e))
	for k, v := range e {
		out[k] = v
	}
	return out
}

func copyAttrs(a schema.Attributes) schema.Attributes {
	out := make(schema.Attributes, len(a))
	for k, v := range a {
		out[k] = v
	}
	return out
}

// staticCodes are the codes named without a count: what a later release will
// cover, a stale bundle, and policy that only a server holds.
func (b *builder) staticCodes(stale bool) []string {
	set := map[string]bool{}
	for _, c := range LaterGaps(b.res.Machine.OS) {
		set[c] = true
	}
	if stale {
		set[schema.GapSignaturesStale] = true
	}
	if b.serverPolicy() {
		set[GapServerPolicy] = true
	}
	var out []string
	for c := range set {
		out = append(out, c)
	}
	sort.Strings(out)
	return out
}

// serverPolicy is true when a client is on the machine and its machine
// Setup shows no local managed policy.
func (b *builder) serverPolicy() bool {
	for _, st := range b.res.Setups {
		if st.Home != nil || !st.NoLocalPolicy && (st.Claude == nil || !st.Claude.PolicyNotVisible) {
			continue
		}
		for _, f := range b.res.Findings {
			if f.Product != nil && f.Product.ID == st.Client {
				return true
			}
		}
		for _, p := range b.res.Parts {
			if p.Client == st.Client {
				return true
			}
		}
	}
	return false
}

// report assembles the report for the candidates kept so far.
func (b *builder) report(kept []candidate, o ReportOptions, counts map[string]int, static []string, complete bool) *schema.Report {
	set := map[string]bool{}
	for c := range counts {
		if gapCode.MatchString(c) {
			set[c] = true
		}
	}
	for _, c := range static {
		set[c] = true
	}
	covered := make([]string, 0, len(set))
	for c := range set {
		covered = append(covered, c)
	}
	sort.Strings(covered)
	if len(covered) > maxNotCovered {
		// Keep the codes that make the scan partial first, then fill up
		// to the cap with the rest.
		var first, rest []string
		for _, c := range covered {
			if MakesPartial(c) {
				first = append(first, c)
			} else {
				rest = append(rest, c)
			}
		}
		keep := append(first, rest...)
		covered = keep[:maxNotCovered]
		sort.Strings(covered)
	}

	roles := []string{schema.RoleFound}
	obs := make([]schema.Observation, len(kept))
	for i, c := range kept {
		obs[i] = c.obs
		if c.obs.Role == schema.RoleControl && len(roles) == 1 {
			roles = []string{schema.RoleControl, schema.RoleFound}
		}
	}
	status := "used"
	if !complete {
		status = "partial"
	}
	tool := o.Tool
	return &schema.Report{
		SchemaVersion:   schema.Version2,
		Collector:       b.collector,
		ReportedAt:      b.at,
		Machine:         b.res.Machine.Name,
		IntervalSeconds: o.Interval,
		NotCovered:      &covered,
		Observations:    obs,
		Tool:            &tool,
		Sources: []schema.SourceEntry{{
			ID: connectorID, Roles: roles, Status: status, Tested: testedStatus(o.Tested),
			Observations: len(obs), Gaps: covered,
		}},
	}
}

// testedStatus keeps "live" and turns every other value into "untested", so
// a source is never called tested by mistake.
func testedStatus(s string) string {
	if s == "live" {
		return s
	}
	return "untested"
}
