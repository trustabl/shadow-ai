package run

import (
	"encoding/json"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/code"
	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/correlate"
	"github.com/trustabl/shadow-ai/report"
	"github.com/trustabl/shadow-ai/risk"
	"github.com/trustabl/shadow-ai/schema"
	"github.com/trustabl/shadow-ai/signatures"
	"github.com/trustabl/shadow-ai/state"
)

// endpointInfo and codeInfo describe the two scans as the command line lists
// them.
func endpointInfo() connector.Info {
	return connector.Info{
		ID: "endpoint", Name: "This machine",
		Roles:    []connector.Role{connector.RoleFound, connector.RoleIdentity, connector.RoleAccess, connector.RoleControl},
		Category: connector.CategoryEndpoint, Free: true, Mode: connector.ModeSnapshot,
	}
}

func codeInfo() connector.Info {
	return connector.Info{
		ID: code.ConnectorID, Name: "Code scan",
		Roles:    []connector.Role{connector.RoleFound, connector.RoleIdentity, connector.RoleAccess, connector.RoleRisk, connector.RoleControl},
		Category: connector.CategoryCode, Free: true, Mode: connector.ModeSnapshot,
	}
}

// catalogOf is the code and machine infos plus infos, in id order.
func catalogOf(infos ...connector.Info) []connector.Info {
	cat := append([]connector.Info{codeInfo(), endpointInfo()}, infos...)
	sort.Slice(cat, func(i, j int) bool { return cat[i].ID < cat[j].ID })
	return cat
}

func embeddedBundle(t testing.TB) *signatures.Bundle {
	t.Helper()
	b, err := signatures.Embedded()
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func bundleDay(t testing.TB, b *signatures.Bundle) time.Time {
	t.Helper()
	d, err := time.Parse("2006-01-02", b.Version)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestBuild_RisksAndNotChecked(t *testing.T) {
	b := embeddedBundle(t)
	at := bundleDay(t, b).AddDate(0, 0, 3)
	const fp = "repo:github.com/acme/a:src/a.py#agt_1"
	obs := schema.Observation{
		SchemaVersion: schema.Version2, Collector: "night", ObservedAt: at.Format(time.RFC3339),
		Kind: schema.KindAgent, Source: "repo:github.com/acme/a", Layer: 1, AgentType: "code_agent",
		Name: "a", Fingerprint: fp, Confidence: 100, Connector: code.ConnectorID,
		Evidence: schema.Evidence{"kind": "repo_file", "language": "python", "path": "src/a.py",
			"sdk": "openai_agents", "start_line": 3},
		Person: "dana@corp.test", Role: schema.RoleFound,
		Keys: []string{"repo:github.com/acme/a", fp},
	}
	for _, tc := range []struct {
		name      string
		status    string
		wantRisks bool
	}{
		{"full", connector.StatusUsed, true},
		{"partial", connector.StatusPartial, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := Gathered{
				At: at, RunID: "run-1", Collector: "night", ToolVersion: "9.9.9",
				Bundle: b, State: state.New(), Catalog: catalogOf(),
				Observations: []schema.Observation{obs},
				From: []Source{{ID: code.ConnectorID, Looked: true,
					Claim: correlate.Claim{Via: "codeowners", Person: "dana@corp.test"}}},
				Sources: []schema.SourceEntry{report.SourceEntry(codeInfo(),
					connector.Result{ID: code.ConnectorID, Status: tc.status}, "")},
				InCode: map[string]code.Agent{fp: {Privileged: true, Findings: schema.Findings{High: 1}}},
			}
			built, err := Build(g, nil)
			if err != nil {
				t.Fatal(err)
			}
			r := built.Report
			if r.Collector != "night" || r.Run.ID != "run-1" || r.Tool.Version != "9.9.9" {
				t.Fatalf("collector %q run %q version %q", r.Collector, r.Run.ID, r.Tool.Version)
			}
			if len(r.Agents) != 1 {
				t.Fatalf("agents = %d", len(r.Agents))
			}
			a := r.Agents[0]
			if tc.wantRisks {
				want := []schema.Risk{{Signal: risk.SignalFinding, Severity: risk.SeverityHigh, Sources: 1}}
				if !slices.Equal(a.Risks, want) {
					t.Fatalf("risks = %+v", a.Risks)
				}
				if slices.Contains(a.NotChecked, "risks") {
					t.Fatalf("not checked = %v", a.NotChecked)
				}
			} else if !slices.Contains(a.NotChecked, "risks") {
				t.Fatalf("not checked = %v", a.NotChecked)
			}
			// The agent's code was read in full and it reaches nothing, so
			// touches are checked; a partial scan checks nothing.
			if got := slices.Contains(a.NotChecked, "touches"); got == tc.wantRisks {
				t.Fatalf("not checked = %v", a.NotChecked)
			}
		})
	}
}

// A leaked key is a risk of every agent in its repo. No leaked key is no risk
// only where nothing else had to be read: the Analyzer reads agents in code, but
// no workflow file.
func TestBuild_LeakedKeys(t *testing.T) {
	b := embeddedBundle(t)
	at := bundleDay(t, b).AddDate(0, 0, 3)
	finding := schema.Risk{Signal: risk.SignalFinding, Severity: risk.SeverityHigh, Sources: 1}
	leak := func(severity string) schema.Risk {
		return schema.Risk{Signal: risk.SignalCredentialLeaked, Severity: severity, Sources: 1}
	}
	for name, tc := range map[string]struct {
		workflow bool
		status   string // of the code scan
		leaked   map[string]string
		want     []schema.Risk
		checked  bool
	}{
		"a leak and a finding":                 {false, connector.StatusUsed, map[string]string{"github.com/acme/a": "critical"}, []schema.Risk{leak("critical"), finding}, true},
		"a leak, with the findings not read":   {false, connector.StatusPartial, map[string]string{"github.com/acme/a": "low"}, []schema.Risk{leak("low")}, true},
		"no leak, with the findings not read":  {false, connector.StatusPartial, map[string]string{"github.com/acme/a": ""}, nil, false},
		"a leak in another repo":               {false, connector.StatusPartial, map[string]string{"github.com/acme/b": "critical"}, nil, false},
		"a workflow, with a leak":              {true, connector.StatusUsed, map[string]string{"github.com/acme/a": "high"}, []schema.Risk{leak("high")}, true},
		"a workflow, with no leak":             {true, connector.StatusUsed, map[string]string{"github.com/acme/a": ""}, nil, true},
		"a workflow, with no leak looked for":  {true, connector.StatusUsed, nil, nil, false},
		"a workflow, in a repo not looked at":  {true, connector.StatusUsed, map[string]string{"github.com/acme/b": ""}, nil, false},
		"a workflow, with a partial code scan": {true, connector.StatusPartial, map[string]string{"github.com/acme/a": ""}, nil, true},
	} {
		t.Run(name, func(t *testing.T) {
			path, agent := "src/a.py", code.Agent{Findings: schema.Findings{High: 1}}
			if tc.workflow {
				path, agent = ".github/workflows/a.yml", code.Agent{Workflow: &code.Workflow{}}
			}
			fp := "repo:github.com/acme/a:" + path + "#agt_1"
			built, err := Build(Gathered{
				At: at, RunID: "run-1", Collector: "night", ToolVersion: "9.9.9",
				Bundle: b, State: state.New(), Catalog: catalogOf(),
				Observations: []schema.Observation{{
					SchemaVersion: schema.Version2, Collector: "night", ObservedAt: at.Format(time.RFC3339),
					Kind: schema.KindAgent, Source: "repo:github.com/acme/a", Layer: 1, AgentType: "code_agent",
					Name: "a", Fingerprint: fp, Confidence: 100, Connector: code.ConnectorID, Role: schema.RoleFound,
					Evidence: schema.Evidence{"kind": "repo_file", "language": "python", "path": path, "sdk": "openai_agents", "start_line": 3},
					Keys:     []string{"repo:github.com/acme/a", fp},
				}},
				From: []Source{{ID: code.ConnectorID}},
				Sources: []schema.SourceEntry{report.SourceEntry(codeInfo(),
					connector.Result{ID: code.ConnectorID, Status: tc.status}, "")},
				InCode: map[string]code.Agent{fp: agent}, LeakedKeys: tc.leaked,
			}, nil)
			if err != nil {
				t.Fatal(err)
			}
			a := built.Report.Agents[0]
			if !slices.Equal(a.Risks, tc.want) || slices.Contains(a.NotChecked, "risks") == tc.checked {
				t.Errorf("risks %+v, not checked %v", a.Risks, a.NotChecked)
			}
		})
	}
}

// A connector may list an observation's keys in any order, and a reader of the
// report gets them back sorted. The report holds them sorted, so every id an
// agent entry gives for its observations is one the report, read back from
// disk, still holds, and the run's input is left as it was.
func TestBuild_AgentsNameTheirObservationsWhenReadBack(t *testing.T) {
	b := embeddedBundle(t)
	at := bundleDay(t, b).AddDate(0, 0, 3)
	cluster := connector.Info{ID: "cluster-kubernetes", Name: "Kubernetes", Roles: []connector.Role{connector.RoleFound},
		Category: connector.CategoryCloud, Mode: connector.ModeSnapshot}
	digest := "sha256:" + strings.Repeat("ab", 32)
	keys := []string{"resource:kubernetes:lab/agents/pod/bot/bot", "image:" + digest}
	obs := schema.Observation{
		SchemaVersion: schema.Version2, Collector: "night", ObservedAt: at.Format(time.RFC3339),
		Kind: schema.KindAgent, Source: "cluster:lab", Layer: 2, AgentType: "workload",
		Name: "bot", Fingerprint: "image:" + digest, Confidence: 100, Connector: cluster.ID,
		Evidence: schema.Evidence{"kind": "workload", "workload": "pod/bot", "cluster": "lab", "namespace": "agents",
			"image": "ghcr.io/acme/bot@" + digest},
		Role: schema.RoleFound, Keys: keys,
	}
	g := Gathered{
		At: at, RunID: strings.Repeat("0a", 16), Collector: "night", ToolVersion: "9.9.9",
		Bundle: b, State: state.New(), Catalog: catalogOf(cluster),
		Observations: []schema.Observation{obs},
		From:         []Source{{ID: cluster.ID}},
		Sources: []schema.SourceEntry{report.SourceEntry(cluster,
			connector.Result{ID: cluster.ID, Status: connector.StatusUsed}, "")},
	}
	built, err := Build(g, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(g.Observations[0].Keys, keys) {
		t.Errorf("the input's keys changed: %v", g.Observations[0].Keys)
	}
	if len(built.Report.Agents) != 1 {
		t.Fatalf("agents = %d, want 1", len(built.Report.Agents))
	}
	// The cluster names the image the workload runs, so its runtime is known.
	if iso := built.Report.Agents[0].Isolation; iso == nil || iso.Level != risk.ReadinessRuntime {
		t.Errorf("isolation = %+v, want level %d", iso, risk.ReadinessRuntime)
	}
	raw, err := json.Marshal(built.Report)
	if err != nil {
		t.Fatal(err)
	}
	parsed, refused := schema.ParseReport(raw, at)
	if len(refused) > 0 || parsed == nil {
		t.Fatalf("the report does not read back: %+v", refused)
	}
	held := map[string]bool{}
	for _, o := range parsed.Observations {
		held[o.ContentSHA256()] = true
	}
	for _, a := range parsed.Agents {
		for _, id := range a.Observations {
			if !held[id] {
				t.Errorf("agent %s names observation %s, which the report read back does not hold", a.ID, id)
			}
		}
	}
	if n := len(report.Unlisted(parsed)); n != 0 {
		t.Errorf("%d observations read back with no agent", n)
	}
}
