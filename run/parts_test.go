package run

import (
	"encoding/json"
	"math/rand"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/endpoint"
	"github.com/trustabl/shadow-ai/schema"
	"github.com/trustabl/shadow-ai/signatures"
)

func partOf(client, typ, scope, name string, extra map[string]any) endpoint.Part {
	attrs := schema.Attributes{"client": client, "part_type": typ, "scope": scope, "name": name}
	for k, v := range extra {
		attrs[k] = v
	}
	return endpoint.Part{Client: client, Evidence: "~/.claude/" + name, Attrs: attrs}
}

func withParts(res *endpoint.Result) *endpoint.Result {
	res.Parts = []endpoint.Part{
		partOf("claude", "skill", "user", "review", map[string]any{"tools": []string{"Read"}}),
		partOf("claude", "settings", "user", "settings", map[string]any{"flags": []string{"shell_any"}}),
	}
	return res
}

func buildOf(t *testing.T, g Gathered) *Built {
	t.Helper()
	built, err := Build(g, nil)
	if err != nil {
		t.Fatal(err)
	}
	return built
}

// Claude Code's parts join its record.
func TestBuild_PartsJoinTheRecord(t *testing.T) {
	b := embeddedBundle(t)
	a := buildMachine(t, withParts(workedMachine(b)), b, false)
	want := []schema.Part{
		{Type: "settings", Name: "settings", Scope: "user", Flags: []string{"shell_any"}},
		{Type: "skill", Name: "review", Scope: "user", Tools: []string{"Read"}},
	}
	if !reflect.DeepEqual(a.Parts, want) {
		t.Fatalf("parts = %+v", a.Parts)
	}
	if a.PartsRead != nil {
		t.Fatalf("parts_read = %v", *a.PartsRead)
	}
}

// fleetOnly is an agent only Fleet lists: it is on a machine, the machine
// scan did not find it.
func fleetOnly(t *testing.T, b *signatures.Bundle) Gathered {
	t.Helper()
	at := bundleDay(t, b).AddDate(0, 0, 3)
	g := Gathered{At: at, RunID: "run-1", Collector: "night", ToolVersion: "9.9.9",
		Bundle: b, Catalog: catalogOf(connector.Info{ID: "fleet", Name: "Fleet",
			Roles: []connector.Role{connector.RoleFound}, Category: connector.CategoryDevice, Mode: connector.ModeSnapshot})}
	g.Observations = []schema.Observation{{
		SchemaVersion: schema.Version2, Collector: "night", Connector: "fleet", Role: schema.RoleFound,
		Source: "device:ws-9", ObservedAt: at.Format("2006-01-02T15:04:05Z07:00"),
		Kind: schema.KindAgent, Layer: 2, AgentType: "coding_agent", Name: "Cursor", Confidence: 90,
		Fingerprint: "process:cursor", Evidence: schema.Evidence{"kind": "process", "process": "cursor"},
		Keys: []string{"device-serial:" + strings.Repeat("c", 64)},
	}}
	g.From = []Source{{ID: "fleet"}}
	g.Sources = []schema.SourceEntry{{ID: "fleet", Roles: []string{schema.RoleFound}, Status: connector.StatusUsed,
		Tested: "live", Observations: 1}}
	return g
}

// A coding agent no source read the parts of says so.
func TestBuild_PartsNotRead(t *testing.T) {
	b := embeddedBundle(t)
	built := buildOf(t, fleetOnly(t, b))
	a := agentOf(t, built.Report, "Cursor")
	if len(a.Parts) != 0 || a.PartsRead == nil || *a.PartsRead {
		t.Fatalf("parts %+v read %v", a.Parts, a.PartsRead)
	}
}

// A product with no layouts is not read either.
func TestBuild_NoLayoutsIsNotRead(t *testing.T) {
	b := embeddedBundle(t)
	res := workedMachine(b)
	p, _ := b.ProductByID("opencode")
	if len(p.Layouts) != 0 {
		t.Fatal("OpenCode has layouts now: use a product that has none")
	}
	res.Findings = []endpoint.Finding{{Product: p, Version: "1.2.27", Home: &res.Homes[0],
		Evidence: schema.Evidence{"kind": "process", "process": "opencode"}}}
	res.MCP, res.Setups = nil, nil
	at := bundleDay(t, b).AddDate(0, 0, 3)
	built := buildOf(t, machineGathered(t, b, at, res))
	a := agentOf(t, built.Report, "OpenCode")
	if len(a.Parts) != 0 || a.PartsRead == nil || *a.PartsRead {
		t.Fatalf("parts %+v read %v", a.Parts, a.PartsRead)
	}
}

// otherClients are the clients besides Claude Code whose parts the scan
// reads, each as a scan finds it.
func otherClients(t *testing.T, b *signatures.Bundle, h *endpoint.Home) map[string]endpoint.Finding {
	t.Helper()
	out := map[string]endpoint.Finding{}
	for id, ev := range map[string]schema.Evidence{
		"codex":          {"kind": "process", "process": "codex"},
		"cursor":         {"kind": "process", "process": "cursor"},
		"gemini-cli":     {"kind": "process", "process": "gemini"},
		"github-copilot": {"kind": "npm_package", "package": "@github/copilot", "version": "1.0.0"},
	} {
		p, ok := b.ProductByID(id)
		if !ok {
			t.Fatalf("no product %s", id)
		}
		out[id] = endpoint.Finding{Product: p, Version: "1.0.0", Home: h, Evidence: ev}
	}
	return out
}

// The parts of the other clients join their records too, and the stage of
// each needs every managed source of its own.
func TestBuild_PartsOfTheOtherClients(t *testing.T) {
	b := embeddedBundle(t)
	at := bundleDay(t, b).AddDate(0, 0, 3)
	for _, all := range []bool{true, false} {
		res := workedMachine(b)
		for id, f := range otherClients(t, b, &res.Homes[0]) {
			res.Findings = append(res.Findings, f)
			res.Parts = append(res.Parts, partOf(id, "instructions", "user", id+".md", nil))
			res.Setups = append(res.Setups, endpoint.Setup{Client: id, ManagedRead: all})
		}
		report := buildOf(t, machineGathered(t, b, at, res)).Report
		for id, f := range otherClients(t, b, nil) {
			a := agentOf(t, report, f.Product.Name)
			if want := []schema.Part{{Type: "instructions", Name: id + ".md", Scope: "user"}}; !reflect.DeepEqual(a.Parts, want) || a.PartsRead != nil {
				t.Errorf("%s: parts %+v read %v", id, a.Parts, a.PartsRead)
			}
			if slices.Contains(a.NotChecked, "stage") == all {
				t.Errorf("%s: every managed source read %v, not checked %v", id, all, a.NotChecked)
			}
		}
		// What was not read of the others says nothing about Claude Code.
		if a := agentOf(t, report, "Claude Code"); slices.Contains(a.NotChecked, "stage") {
			t.Errorf("Claude Code: not checked %v", a.NotChecked)
		}
	}
}

// Files a client left behind do not make an agent of it.
func TestBuild_PartsWithNoAgent(t *testing.T) {
	b := embeddedBundle(t)
	at := bundleDay(t, b).AddDate(0, 0, 3)
	res := workedMachine(b)
	want := len(buildOf(t, machineGathered(t, b, at, res)).Report.Agents)
	for id := range otherClients(t, b, nil) {
		res.Parts = append(res.Parts, partOf(id, "skill", "user", "review", nil), partOf(id, "settings", "user", "settings", nil))
		res.Setups = append(res.Setups, endpoint.Setup{Client: id, ManagedRead: true})
	}
	report := buildOf(t, machineGathered(t, b, at, res)).Report
	if len(report.Agents) != want {
		t.Errorf("%d agents, want %d", len(report.Agents), want)
	}
}

// The same observations in any order give the same agents.
func TestBuild_FactsInAnyOrder(t *testing.T) {
	b := embeddedBundle(t)
	at := bundleDay(t, b).AddDate(0, 0, 3)
	base := machineGathered(t, b, at, withParts(workedMachine(b)))
	want := buildOf(t, base).Report.Agents
	for seed := int64(1); seed <= 5; seed++ {
		g := base
		g.Observations = slices.Clone(base.Observations)
		g.From = slices.Clone(base.From)
		rand.New(rand.NewSource(seed)).Shuffle(len(g.Observations), func(i, j int) {
			g.Observations[i], g.Observations[j] = g.Observations[j], g.Observations[i]
			g.From[i], g.From[j] = g.From[j], g.From[i]
		})
		got := buildOf(t, g).Report.Agents
		if len(got) != len(want) {
			t.Fatalf("seed %d: %d agents, want %d", seed, len(got), len(want))
		}
		for _, w := range want {
			a := agentOf(t, &schema.Report{Agents: got}, w.Name)
			if !reflect.DeepEqual(a.Touches, w.Touches) || !reflect.DeepEqual(a.Parts, w.Parts) || !reflect.DeepEqual(a.NotChecked, w.NotChecked) {
				t.Fatalf("seed %d: %s differs", seed, w.Name)
			}
		}
	}
}

// A built report with touches and parts passes the schema reader.
func TestBuild_ReportParses(t *testing.T) {
	b := embeddedBundle(t)
	at := bundleDay(t, b).AddDate(0, 0, 3)
	for name, g := range map[string]Gathered{
		"machine":    machineGathered(t, b, at, withParts(workedMachine(b))),
		"fleet only": fleetOnly(t, b),
	} {
		g.RunID = strings.Repeat("b", 32)
		raw, err := json.Marshal(buildOf(t, g).Report)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := schema.ParseReport(raw, at); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
}
