package run

import (
	"fmt"
	"slices"
	"time"

	"github.com/trustabl/shadow-ai/code"
	"github.com/trustabl/shadow-ai/compare"
	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/correlate"
	"github.com/trustabl/shadow-ai/endpoint"
	"github.com/trustabl/shadow-ai/report"
	"github.com/trustabl/shadow-ai/risk"
	"github.com/trustabl/shadow-ai/schema"
	"github.com/trustabl/shadow-ai/signatures"
	"github.com/trustabl/shadow-ai/state"
)

// A run turns an agent's observations into the facts the score reads. It
// judges only what this build can judge, and only from a source whose sources
// entry claims the column's role and that read the agent in full:
//
//   - the machine scan gives the coding agents on this machine their touches,
//     reach and privileged access (from the MCP servers their clients declare
//     and the settings as the client applies them), their parts, and their
//     controls from the managed settings;
//   - the code scan and the Analyzer give agents in code their touches, reach,
//     privileged access and risks. An agent a workflow starts gets only the write
//     permissions its workflow file gives, since the Analyzer reads no such file;
//   - GitHub's secret scanning gives agents in code the risk of an AI provider's
//     key leaked in their repo;
//   - OAuth grants give the agents they are tied to their touches, reach and
//     privileged access (write or admin scopes);
//   - the records of n8n, Agentforce, Copilot Studio and AgentCore gateways give
//     the agents built there their touches and reach, from the tools and
//     connections the platform lists;
//   - the records of an AI or MCP gateway give the agents that go through it the
//     touches and reach it lists, which are never all of them, and the limits it
//     enforces on them as a control;
//   - OpenTelemetry traces add the tools and MCP servers an agent was seen
//     using. They say nothing of what it did not use. The log records of a coding
//     agent add its MCP servers, and privileged access when it ran without asking
//     or outside of its sandbox;
//   - 1Password adds the MCP servers set up in the apps it lists. It says nothing
//     of what else an app touches.
//
// What a grant or a platform record lists counts even when its source was read
// in part. The enforcement point of each agent comes from the detection data.
// 1Password is one for every app it lists, and a platform that governs its agents is
// one for each of them.
// Vault items, known vulnerabilities and departed owners have no source in this
// build: what they would fill stays "not checked", and the score says so.

// Source is where one observation came from.
type Source struct {
	ID     string // a connector id, "endpoint" or "code"
	Claim  correlate.Claim
	Looked bool // the source can see an owner and read this in full
	// RuntimeKnown is true when the source knows what this runs in, and the record has
	// no place for it. RuntimeNotNamed is true when a platform lists this without saying
	// where it runs.
	RuntimeKnown, RuntimeNotNamed bool
	// Places is where in the source it was found, and Way how that was read: what the
	// next run compares with.
	Places []compare.Place
	Way    compare.Way
}

// Gathered is what the sources of one run gave: every observation with the
// source it came from, the sources entries, and what the scans add.
type Gathered struct {
	At                            time.Time
	RunID, Collector, ToolVersion string
	Bundle                        *signatures.Bundle
	State                         *state.State
	Catalog                       []connector.Info
	Observations                  []schema.Observation
	From                          []Source // one per observation
	Sources                       []schema.SourceEntry
	NotCovered                    []string
	Setups                        []schema.Setup
	Machine                       *endpoint.Result      // nil when no machine was scanned
	InCode                        map[string]code.Agent // agents in code by fingerprint
	LeakedKeys                    map[string]string     // by repo, as connector.Output has it
	LeakedFrom                    map[string]Source     // where each of LeakedKeys is known from
	ForGate                       bool                  // also score every agent for the pull request gate
	Interactive                   bool                  // a person could be asked
}

// Built is a finished run.
type Built struct {
	Report *schema.Report
	Gate   []GateAgent // every agent scored for the gate, when ForGate
	// DeviceAliases are the other names of an agent's machines, by agent id.
	DeviceAliases map[string][]string
	// Seen is the agents as the next run compares them.
	Seen []compare.Agent
}

// Build is steps 4 to 6 of a run: it correlates the observations into
// agents, scores each, and finishes the report. lap, when set, is called after
// each step with its name.
func Build(g Gathered, lap func(step string)) (*Built, error) {
	if lap == nil {
		lap = func(string) {}
	}
	// An observation's keys are a set, and a reader of the report gets them
	// back in byte order. The report holds them that way, so the ids that
	// name an agent's observations match however the report is read.
	g.Observations = slices.Clone(g.Observations)
	for i := range g.Observations {
		g.Observations[i].Keys = sortedSet(g.Observations[i].Keys)
	}
	inputs := make([]correlate.Input, len(g.Observations))
	for i, obs := range g.Observations {
		inputs[i] = correlate.Input{Observation: obs, Owner: g.From[i].Claim, OwnerLooked: g.From[i].Looked}
	}
	found, err := correlate.Run(inputs, correlate.Options{At: g.At, Bundle: g.Bundle, State: g.State})
	if err != nil {
		return nil, fmt.Errorf("correlate: %w", err)
	}
	lap("correlate")

	// In a run the machine scan also fills touches, since the run joins each
	// coding agent's MCP servers into its record, so its entry claims access.
	sources := g.Sources
	if g.Machine != nil {
		sources = slices.Clone(g.Sources)
		for i := range sources {
			if sources[i].ID == "endpoint" {
				sources[i].Roles = sortedSet(append(slices.Clone(sources[i].Roles), schema.RoleAccess))
			}
		}
	}
	read, gateways := readRoles(sources), gatewaysOf(g.Catalog)
	agents := make([]schema.Agent, 0, len(found.Agents))
	aliases := map[string][]string{}
	var seen []compare.Agent
	type gateInfo struct {
		facts   risk.Facts
		anchors []string
	}
	var forGate map[string]gateInfo
	if g.ForGate {
		forGate = map[string]gateInfo{}
	}
	for _, rec := range found.Agents {
		var a schema.Agent
		rec.Fill(&a)
		af := factsOf(rec, g, read, gateways)
		f := af.facts
		risk.Assess(f, g.At).Fill(&a)
		// The score fills its own columns; the risks and touches columns are the run's.
		a.Risks = slices.Clone(f.Risks)
		a.Touches = af.touches
		a.ThirdPartyOnly = af.thirdPartyOnly
		if rec.AgentType == "coding_agent" {
			a.Parts = af.parts
			if len(af.parts) == 0 && !af.partsRead {
				notRead := false
				a.PartsRead = &notRead
			}
		}
		a.NotChecked = sortedSet(append(a.NotChecked, af.notChecked...))
		agents = append(agents, a)
		seen = append(seen, g.seen(rec, a, af, func(members []int) []schema.Touch {
			one := rec
			one.Members = members
			return factsOf(one, g, read, gateways).touches
		}))
		if len(rec.DeviceAliases) > 0 {
			aliases[a.ID] = rec.DeviceAliases
		}
		if g.ForGate {
			forGate[a.ID] = gateInfo{facts: f, anchors: anchorsOf(rec.Members, g.Observations, g.From)}
		}
	}
	lap("score")

	stamp := g.At.Format(time.RFC3339)
	r := &schema.Report{
		SchemaVersion: schema.Version2,
		Collector:     g.Collector,
		ReportedAt:    stamp,
		Observations:  g.Observations,
		Tool:          &schema.Tool{Name: code.ToolName, Version: g.ToolVersion, Signatures: g.Bundle.Version},
		Run:           &schema.Run{ID: g.RunID, Part: 1, Parts: 1, Interactive: g.Interactive},
		Sources:       sources,
		Agents:        agents,
		Setups:        g.Setups,
	}
	if nc := sortedSet(append(slices.Clone(g.NotCovered), found.NotCovered...)); len(nc) > 0 {
		if len(nc) > 64 {
			nc = nc[:64]
		}
		r.NotCovered = &nc
	}
	final := report.Finish(r, g.Catalog)
	lap("finish")
	built := &Built{Report: final, DeviceAliases: aliases, Seen: seen}
	if g.ForGate {
		for _, a := range final.Agents {
			info, ok := forGate[a.ID]
			if !ok {
				continue
			}
			// The score for the gate reads no age. It fills its own columns and
			// replaces the not-checked list, so the report's list is merged back.
			c := a
			risk.AssessForGate(info.facts).Fill(&c)
			c.Risks = slices.Clone(info.facts.Risks)
			c.NotChecked = sortedSet(append(slices.Clone(c.NotChecked), a.NotChecked...))
			built.Gate = append(built.Gate, GateAgent{Agent: c, Anchors: info.anchors})
		}
	}
	return built, nil
}

// infoOf finds a source in the catalog.
func infoOf(cat []connector.Info, id string) connector.Info {
	for _, info := range cat {
		if info.ID == id {
			return info
		}
	}
	return connector.Info{ID: id}
}

func hasRole(roles []connector.Role, want connector.Role) bool {
	return slices.Contains(roles, want)
}

// readRoles maps each source read in full to the roles its sources entry
// claims.
func readRoles(sources []schema.SourceEntry) map[string][]string {
	read := map[string][]string{}
	for _, s := range sources {
		if s.Status == connector.StatusUsed {
			read[s.ID] = s.Roles
		}
	}
	return read
}

// gatewaysOf is the ids of the AI and MCP gateways in the catalog.
func gatewaysOf(catalog []connector.Info) map[string]bool {
	ids := map[string]bool{}
	for _, info := range catalog {
		if info.Category == connector.CategoryGateway {
			ids[info.ID] = true
		}
	}
	return ids
}

// agentFacts is what the run works out for one agent: the facts the score
// reads, the touches it writes, and the columns no source could check.
type agentFacts struct {
	facts      risk.Facts
	touches    []schema.Touch
	notChecked []string
	parts      []schema.Part
	partsRead  bool
	// thirdPartyOnly is an agent seen on a machine that the machine scan did
	// not find.
	thirdPartyOnly bool
}

// factsOf works out the facts the score reads for one agent, and the columns
// no source could check. A column is checked when a source that can fill it read
// the agent in full.
func factsOf(rec correlate.Record, g Gathered, read map[string][]string, gateways map[string]bool) agentFacts {
	observations, from, machine := g.Observations, g.From, g.Machine
	var codeAgents []code.Agent
	var fromMachine, throughGateway, runtimeKnown bool
	for _, m := range rec.Members {
		// A cluster's record of a workload names the image it runs. A platform's record says
		// where the agent runs, unless its source says that it does not.
		if observations[m].Evidence["kind"] == "workload" || from[m].RuntimeKnown ||
			observations[m].Layer == 3 && !from[m].RuntimeNotNamed {
			runtimeKnown = true
		}
		if a, ok := g.InCode[observations[m].Fingerprint]; ok {
			codeAgents = append(codeAgents, a)
		}
		if from[m].ID == "endpoint" {
			fromMachine = true
		}
		if gatewayRecord(observations[m], from[m], gateways) && callsThrough(observations[m]) {
			throughGateway = true
		}
	}

	// 1Password lists what people use on their machines, also when it cannot say
	// on which one, and its checks can hold a machine back over an app.
	used := slices.Contains(rec.Sources, usageSource)
	// What a coding agent sends about itself seldom says which machine it ran on. It is
	// the program of whoever started it all the same, and is controlled there.
	onTheirs := used || slices.ContainsFunc(rec.Sources, readsTraces) || len(rec.Devices) > 0
	f := risk.Facts{
		Owner:             ownerTier(rec.Owner),
		FirstSeen:         rec.FirstSeen,
		Confidence:        rec.Confidence,
		AgentType:         rec.AgentType,
		OnPersonsMachine:  rec.AgentType == "coding_agent" && onTheirs,
		InBrowser:         inBrowser(g.Bundle, rec, observations),
		VendorHosted:      rec.AgentType == "personal_agent" && rec.Layer == 4 && len(rec.Devices) == 0,
		RuntimeKnown:      len(rec.Devices) > 0 || runtimeKnown,
		Repo:              rec.Repo,
		FrameworkDetected: len(codeAgents) > 0,
	}
	var notChecked []string

	// Touches, reach and privileged access. Each source that can see the
	// agent's touches gives a view; the views are combined. The Analyzer reads the
	// agents in code, and a workflow file is read on its own. Each such agent says how
	// far it was read, so a gap in the scan of the code takes nothing from the others.
	var views []view
	var analyzed, started []code.Agent
	for _, a := range codeAgents {
		if a.Workflow != nil {
			started = append(started, a)
		} else {
			analyzed = append(analyzed, a)
		}
	}
	if len(analyzed) > 0 {
		views = append(views, codeView(analyzed))
	}
	if len(started) > 0 {
		views = append(views, codeView(started))
	}
	if fromMachine && machine != nil {
		// What the scan found is found, also when it read the machine in part. A
		// personal agent that runs on the machine shows the servers found for it.
		// With none found, its other sources decide.
		v := machineView(machine, clientsOf(rec.Keys))
		if v.priv == risk.NoneFound && !slices.Contains(read["endpoint"], schema.RoleAccess) {
			v.priv = risk.NotChecked
		}
		if rec.AgentType == "coding_agent" || rec.AgentType == "personal_agent" && v.reach == risk.Found {
			views = append(views, v)
		}
	}
	judgedGrants := rec.AgentType == "personal_agent" && grantSourceRead(rec, from, read)
	if v, ok := grantView(rec.Members, observations, judgedGrants); ok {
		views = append(views, v)
	}
	views = append(views, platformViews(rec.Members, observations, from, read)...)
	views = append(views, gatewayViews(rec.Members, observations, from, gateways)...)
	acc := addServers(combine(views), rec.Members, observations, from)
	acc = addTraces(acc, rec.Members, observations, from) // last, because it goes by the names of the others
	f.Privileged = acc.priv
	f.SensitiveReach = acc.reach
	// A touch that was found is found, as for reach: only a column with nothing
	// in it can be not checked.
	if !acc.judged && len(acc.touches) == 0 {
		notChecked = append(notChecked, "touches")
	}

	// Risks: this build can check the Analyzer's findings, and the keys of AI
	// providers leaked in the agent's repo. A risk that was found is found. With
	// none, an agent the Analyzer reads needs its findings read, and one in a
	// workflow file, which the Analyzer does not read, needs the leaked keys.
	findingsRead := len(analyzed) > 0
	for _, a := range analyzed {
		findingsRead = findingsRead && a.RulesRun
		if sev := worst(a.Findings); sev != "" {
			f.Risks = append(f.Risks, schema.Risk{Signal: risk.SignalFinding, Severity: sev, Sources: 1})
		}
	}
	leak, leaksRead := g.LeakedKeys[rec.Repo]
	leaksRead = leaksRead && len(codeAgents) > 0
	if findingsRead {
		f.SignalsChecked = append(f.SignalsChecked, risk.SignalFinding)
	}
	if leaksRead {
		f.SignalsChecked = append(f.SignalsChecked, risk.SignalCredentialLeaked)
		if leak != "" {
			f.Risks = append(f.Risks, schema.Risk{Signal: risk.SignalCredentialLeaked, Severity: leak, Sources: 1})
		}
	}
	if len(f.Risks) == 0 && !findingsRead && (len(analyzed) > 0 || !leaksRead) {
		notChecked = append(notChecked, "risks")
	}

	// Controls. This machine's managed settings are read for the coding agents
	// on it, a gateway gives the limits it enforces on the agents that go through
	// it, and the code of an agent shows a policy toolkit that holds it. Nothing
	// reads any other agent's controls. A gateway with no limit on an agent and
	// code with no toolkit do not say that nothing else holds it, so the stage of
	// both is not checked.
	if fromMachine && machine != nil && f.OnPersonsMachine {
		f.Controls.Managed = &risk.Managed{AllRead: managedRead(machine, clientsOf(rec.Keys))}
		for _, c := range machine.Controls {
			switch {
			case !slices.Contains(rec.Keys, c.Target):
			case c.LogsOnly:
				f.Controls.Observed = append(f.Controls.Observed, c.Mechanism)
			default:
				f.Controls.Enforced = append(f.Controls.Enforced, schema.Control{Mechanism: c.Mechanism, Strength: c.Strength})
			}
		}
	}
	enforced, observed := codeControls(codeAgents)
	f.Controls.Enforced = append(f.Controls.Enforced, enforced...)
	f.Controls.Observed = append(f.Controls.Observed, observed...)
	for _, m := range rec.Members {
		if c, ok := enforcedControl(observations[m]); ok && gateways[from[m].ID] {
			f.Controls.Enforced = append(f.Controls.Enforced, c)
			throughGateway = true
		}
	}
	machineRead := false
	if _, ok := read["endpoint"]; ok && fromMachine {
		machineRead = true
	}
	// A gateway sits in the path of the agents that call through it, so it can hold
	// them. So can a toolkit that an agent's code has already, also one that only
	// logs today.
	inCode := len(enforced)+len(observed) > 0
	// An admin can limit or block an agent on the platform that governs it.
	f.OnPlatform = slices.ContainsFunc(rec.Sources, func(id string) bool { return infoOf(g.Catalog, id).GovernsAgents })
	f.EnforcementPoint = used || throughGateway || inCode || f.OnPlatform || enforcementPoint(g.Bundle, rec, codeAgents)
	return agentFacts{facts: f, touches: acc.touches, notChecked: notChecked,
		parts: partsOf(rec.Members, observations), partsRead: partsWereRead(g.Bundle, clientsOf(rec.Keys), machineRead),
		thirdPartyOnly: len(rec.Devices) > 0 && !slices.Contains(rec.Sources, "endpoint")}
}

// codeControls are the policy toolkits that hold the agents of a record in their
// code, and those that only log. A record can stand for more than one agent in
// code, and the one that is held least decides.
func codeControls(agents []code.Agent) (enforced []schema.Control, observed []string) {
	if len(agents) == 0 {
		return nil, nil
	}
	for _, c := range agents[0].Controls {
		inAll, blocks := true, c.Enforced
		for _, a := range agents[1:] {
			i := slices.IndexFunc(a.Controls, func(o code.Control) bool { return o.Mechanism == c.Mechanism })
			inAll = inAll && i >= 0
			blocks = blocks && i >= 0 && a.Controls[i].Enforced
		}
		switch {
		case blocks:
			enforced = append(enforced, schema.Control{Mechanism: c.Mechanism, Strength: 2})
		case inAll:
			observed = append(observed, c.Mechanism)
		}
	}
	return enforced, observed
}

// enforcedControl is the control an observation says is in force. A control that
// only observes stops nothing.
func enforcedControl(obs schema.Observation) (schema.Control, bool) {
	if obs.Kind != schema.KindControl || obs.Attributes["mode"] != "enforce" {
		return schema.Control{}, false
	}
	mechanism, named := obs.Attributes["mechanism"].(string)
	strength, rated := obs.Attributes["strength"].(int)
	return schema.Control{Mechanism: mechanism, Strength: strength}, named && rated
}

// managedRead reports whether every local managed source of the clients was
// read. An agent no setup speaks for was not read.
func managedRead(machine *endpoint.Result, clients []string) bool {
	seen := false
	for _, s := range machine.Setups {
		if !slices.Contains(clients, s.Client) {
			continue
		}
		seen = true
		if !s.ManagedRead {
			return false
		}
	}
	return seen
}

// ownerTier is how sure the run is about an owner.
func ownerTier(o *schema.Owner) risk.OwnerTier {
	switch {
	case o == nil:
		return risk.OwnerNone
	case o.Strength == "weak":
		return risk.OwnerWeak
	}
	return risk.OwnerStrong
}

// worst is the highest severity a finding count holds, or "".
func worst(f schema.Findings) string {
	switch {
	case f.Critical > 0:
		return risk.SeverityCritical
	case f.High > 0:
		return risk.SeverityHigh
	case f.Medium > 0:
		return risk.SeverityMedium
	case f.Low > 0:
		return risk.SeverityLow
	}
	return ""
}

// sortedSet is list in order with its repeats gone, or nil when empty.
func sortedSet(list []string) []string {
	if len(list) == 0 {
		return nil
	}
	out := slices.Clone(list)
	slices.Sort(out)
	return slices.Compact(out)
}
