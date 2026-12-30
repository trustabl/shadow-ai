package run

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connectors/all"
	"github.com/trustabl/shadow-ai/connectors/opentelemetry"
	"github.com/trustabl/shadow-ai/report"
	"github.com/trustabl/shadow-ai/risk"
	"github.com/trustabl/shadow-ai/schema"
	"github.com/trustabl/shadow-ai/state"
)

// recordOf is a platform record as a source writes it.
func recordOf(fingerprint string, evidence schema.Evidence) schema.Observation {
	evidence["kind"] = "platform_record"
	return schema.Observation{Kind: schema.KindAgent, Fingerprint: fingerprint, Evidence: evidence}
}

func TestAccess_PlatformView(t *testing.T) {
	const (
		workflow = "platform:n8n:n8n.corp.test/wf1/node1"
		gateway  = "platform:bedrock-agentcore:arn:aws:bedrock-agentcore:us-east-1:111122223333:gateway/support-a1b2c3d4e5"
		runtime  = "platform:bedrock-agentcore:arn:aws:bedrock-agentcore:us-east-1:111122223333:runtime/support-Ab3dE5gH7j"
		salesbot = "platform:agentforce:00D000000000001/0Xx000000000001"
		copilot  = "platform:copilot-studio:env1/bot1"
	)
	for _, tc := range []struct {
		name        string
		source      string
		fingerprint string
		evidence    schema.Evidence
		touches     []schema.Touch
		judged      bool // when the source was read in full
		reach       risk.Check
	}{
		{"tools, hosts, a credential and an MCP server", "n8n", workflow,
			schema.Evidence{"tools": []string{"Look up order", "weather_mcp"},
				"connectors": []string{"credential:openAiApi", "http:orders.corp.test", "mcp:mcp.corp.test", "model:openai"}},
			[]schema.Touch{{Kind: "credential", Value: "openAiApi"}, {Kind: "host", Value: "orders.corp.test"},
				{Kind: "mcp_server", Value: "mcp.corp.test"}, {Kind: "tool", Value: "Look up order"}, {Kind: "tool", Value: "weather_mcp"}},
			true, risk.Found},
		{"lists read back from JSON", "n8n", workflow,
			schema.Evidence{"tools": []any{"lookup"}, "connectors": []any{"mcp:mcp.corp.test"}},
			[]schema.Touch{{Kind: "mcp_server", Value: "mcp.corp.test"}, {Kind: "tool", Value: "lookup"}}, true, risk.Found},
		{"only a model", "n8n", workflow, schema.Evidence{"connectors": []string{"model:openai"}}, nil, true, risk.NoneFound},
		{"nothing listed", "agentforce", salesbot, schema.Evidence{}, nil, true, risk.NoneFound},
		{"a credential is not reach, and hides what it opens", "n8n", workflow,
			schema.Evidence{"connectors": []string{"credential:postgres", "model:openai"}},
			[]schema.Touch{{Kind: "credential", Value: "postgres"}}, true, risk.NotChecked},
		{"a tool that names nothing it reaches", "agentforce", salesbot, schema.Evidence{"tools": []string{"Get Order Status"}},
			[]schema.Touch{{Kind: "tool", Value: "Get Order Status"}}, true, risk.NotChecked},
		{"a named credential", "agentforce", salesbot,
			schema.Evidence{"tools": []string{"Refund"}, "connectors": []string{"named-credential:Pay_Gateway"}},
			[]schema.Touch{{Kind: "credential", Value: "Pay_Gateway"}, {Kind: "tool", Value: "Refund"}}, true, risk.NotChecked},
		{"an external service names no host", "agentforce", salesbot, schema.Evidence{"connectors": []string{"external-service:Billing"}},
			nil, false, risk.NotChecked},
		{"another agent", "n8n", workflow, schema.Evidence{"connectors": []string{"n8n-agent:abc123"}}, nil, false, risk.NotChecked},
		{"knowledge is not a touch, and hides none found", "n8n", workflow, schema.Evidence{"knowledge": []string{"vector-store"}},
			nil, false, risk.NotChecked},
		{"a gateway's cloud resources keep their kind", "bedrock-agentcore", gateway,
			schema.Evidence{"connectors": []string{"agentcore-runtime:orders-Ab3dE5gH7j", "api-gateway:a1b2c3", "lambda:orders-lookup"}},
			[]schema.Touch{{Kind: "cloud_resource", Value: "agentcore-runtime:orders-Ab3dE5gH7j"},
				{Kind: "cloud_resource", Value: "api-gateway:a1b2c3"}, {Kind: "cloud_resource", Value: "lambda:orders-lookup"}},
			true, risk.Found},
		{"targets that name only their kind", "bedrock-agentcore", gateway, schema.Evidence{"connectors": []string{"openapi", "smithy", "http"}},
			nil, false, risk.NotChecked},
		{"an MCP server with no host is still reach", "bedrock-agentcore", gateway, schema.Evidence{"connectors": []string{"mcp"}},
			nil, false, risk.Found},
		{"a gateway with no target", "bedrock-agentcore", gateway, schema.Evidence{}, nil, true, risk.NoneFound},
		{"a Copilot Studio connector is a cloud service", "copilot-studio", copilot,
			schema.Evidence{"tools": []string{"Send an email (V2)"}, "connectors": []string{"shared_office365"}},
			[]schema.Touch{{Kind: "cloud_resource", Value: "shared_office365"}, {Kind: "tool", Value: "Send an email (V2)"}}, false, risk.Found},
		{"a Copilot Studio agent's topics are not read", "copilot-studio", copilot, schema.Evidence{}, nil, false, risk.NotChecked},
		{"an Agentforce MCP tool names its server first", "agentforce", salesbot,
			schema.Evidence{"connectors": []string{"mcp:zendesk_mcp.close_ticket", "mcp:zendesk_mcp.create_ticket"}},
			[]schema.Touch{{Kind: "mcp_server", Value: "zendesk_mcp"}}, true, risk.Found},
	} {
		t.Run(tc.name, func(t *testing.T) {
			observations := []schema.Observation{recordOf(tc.fingerprint, tc.evidence)}
			from := []Source{{ID: tc.source}}
			full := map[string][]string{tc.source: {schema.RoleAccess, schema.RoleFound}}
			views := platformViews([]int{0}, observations, from, full)
			if len(views) != 1 {
				t.Fatalf("%d views, want 1", len(views))
			}
			v := combine(views)
			if !slices.Equal(v.touches, tc.touches) || v.judged != tc.judged || v.reach != tc.reach || v.priv != risk.NotChecked {
				t.Errorf("read in full: %+v\nwant touches %+v judged %v reach %v", v, tc.touches, tc.judged, tc.reach)
			}
			// Read in part, what was found stays and nothing reads as none found.
			reach := tc.reach
			if reach == risk.NoneFound {
				reach = risk.NotChecked
			}
			v = combine(platformViews([]int{0}, observations, from, nil))
			if !slices.Equal(v.touches, tc.touches) || v.judged || v.reach != reach {
				t.Errorf("read in part: %+v\nwant touches %+v reach %v", v, tc.touches, reach)
			}
		})
	}

	// What a runtime's code calls is not in the control plane, and the other
	// sources that write platform records read no tools.
	for _, tc := range []struct{ source, fingerprint string }{
		{"bedrock-agentcore", runtime}, {"slack", "platform:slack:A1"}, {"agent-365", "platform:agent-365:a1"},
	} {
		read := map[string][]string{tc.source: {schema.RoleAccess}}
		if v := platformViews([]int{0}, []schema.Observation{recordOf(tc.fingerprint, schema.Evidence{})}, []Source{{ID: tc.source}}, read); len(v) != 0 {
			t.Errorf("%s gave a view: %+v", tc.fingerprint, v)
		}
	}
}

// Every builder source that says it fills access has a view, and every source
// with a view says so.
func TestAccess_PlatformSourcesMatchTheCatalog(t *testing.T) {
	seen := 0
	for _, c := range all.Connectors() {
		info := c.Info()
		access := hasRole(info.Roles, connector.RoleAccess)
		has := slices.Contains(platformSources, info.ID)
		if has {
			seen++
		}
		if has && !access {
			t.Errorf("%s has a view and does not claim access", info.ID)
		}
		if info.Category == connector.CategoryBuilder && access && !has {
			t.Errorf("%s claims access and has no view", info.ID)
		}
	}
	if seen != len(platformSources) {
		t.Errorf("%d of %d platform sources are connectors", seen, len(platformSources))
	}
}

// The source whose MCP servers are read as touches is a connector, and says it
// fills access.
func TestAccess_UsageSourceMatchesTheCatalog(t *testing.T) {
	i := slices.IndexFunc(all.Connectors(), func(c connector.Connector) bool { return c.Info().ID == usageSource })
	if i < 0 {
		t.Fatalf("no source has the id %s", usageSource)
	}
	if !hasRole(all.Connectors()[i].Info().Roles, connector.RoleAccess) {
		t.Errorf("%s adds touches and does not claim access", usageSource)
	}
}

// An n8n agent shows what it touches and its score counts it, also when n8n
// was read in part. Only a full read lets an agent with nothing listed read
// none found.
func TestBuild_PlatformAgentTouches(t *testing.T) {
	b := embeddedBundle(t)
	at := bundleDay(t, b).AddDate(0, 0, 3)
	n8n := connector.Info{ID: "n8n", Name: "n8n", Roles: []connector.Role{connector.RoleFound, connector.RoleAccess},
		Category: connector.CategoryBuilder, Mode: connector.ModeSnapshot}
	obs := func(id, name string, evidence schema.Evidence) schema.Observation {
		fp := "platform:n8n:n8n.corp.test/" + id
		o := recordOf(fp, evidence)
		o.Evidence["platform"], o.Evidence["agent_id"], o.Evidence["environment"] = "n8n", id, "n8n.corp.test"
		o.SchemaVersion, o.Collector, o.ObservedAt = schema.Version2, "night", at.Format(time.RFC3339)
		o.Source, o.Layer, o.AgentType, o.Name = "platform:n8n", 3, "builder_agent", name
		o.Confidence, o.Connector, o.Role, o.Keys = 100, "n8n", schema.RoleFound, []string{fp}
		return o
	}
	for _, status := range []string{connector.StatusUsed, connector.StatusPartial} {
		t.Run(status, func(t *testing.T) {
			g := Gathered{
				At: at, RunID: strings.Repeat("0a", 16), Collector: "night", ToolVersion: "9.9.9",
				Bundle: b, State: state.New(), Catalog: catalogOf(n8n),
				Observations: []schema.Observation{
					obs("wf1/n1", "triage", schema.Evidence{"tools": []string{"Look up order"}, "connectors": []string{"mcp:mcp.corp.test", "model:openai"}}),
					obs("wf2/n1", "chat", schema.Evidence{"connectors": []string{"model:openai"}}),
				},
				From:    []Source{{ID: "n8n"}, {ID: "n8n"}},
				Sources: []schema.SourceEntry{report.SourceEntry(n8n, connector.Result{ID: "n8n", Status: status}, "")},
			}
			built, err := Build(g, nil)
			if err != nil {
				t.Fatal(err)
			}
			triage := agentOf(t, built.Report, "triage")
			want := []schema.Touch{{Kind: "mcp_server", Value: "mcp.corp.test"}, {Kind: "tool", Value: "Look up order"}}
			if !slices.Equal(triage.Touches, want) {
				t.Errorf("touches %+v, want %+v", triage.Touches, want)
			}
			if points(triage, risk.FactorSensitiveReach) != 20 || slices.Contains(triage.NotChecked, "touches") ||
				slices.Contains(triage.NotChecked, risk.FactorSensitiveReach) {
				t.Errorf("reach %d, not checked %v", points(triage, risk.FactorSensitiveReach), triage.NotChecked)
			}
			if !slices.Contains(triage.NotChecked, risk.FactorPrivileged) {
				t.Errorf("privileged access reads checked: %v", triage.NotChecked)
			}
			chat := agentOf(t, built.Report, "chat")
			for _, col := range []string{"touches", risk.FactorSensitiveReach} {
				if got := slices.Contains(chat.NotChecked, col); got != (status == connector.StatusPartial) {
					t.Errorf("%s not checked %v with n8n %s", col, got, status)
				}
			}
			raw, err := report.JSON(built.Report)
			if err != nil {
				t.Fatal(err)
			}
			if _, refused := schema.ParseReport(raw, at); len(refused) > 0 {
				t.Errorf("the report does not read back: %+v", refused)
			}
		})
	}
}

// Traces add the tools and the MCP servers an agent was seen using. They were
// recorded for a while only, so they never say there is nothing more, and they
// take nothing from what another source says.
func TestAccess_TracesOnlyAdd(t *testing.T) {
	trace := func(evidence schema.Evidence) []schema.Observation {
		return []schema.Observation{recordOf("platform:opentelemetry:shop/Support", evidence)}
	}
	from := []Source{{ID: opentelemetry.ID}}
	refund, server := schema.Touch{Kind: "tool", Value: "refund"}, schema.Touch{Kind: "mcp_server", Value: "mcp.corp.test"}
	lookup := schema.Touch{Kind: "tool", Value: "lookup"}
	for _, tc := range []struct {
		name     string
		others   []view
		evidence schema.Evidence
		want     view
	}{
		{"alone", nil, schema.Evidence{"tools": []string{"refund"}, "connectors": []string{"data-source:kb-1", "mcp:mcp.corp.test", "model:gpt-5"}},
			view{touches: []schema.Touch{server, refund}, reach: risk.Found}},
		{"read back from JSON", nil, schema.Evidence{"tools": []any{"refund"}}, view{touches: []schema.Touch{refund}}},
		{"only a model", nil, schema.Evidence{"connectors": []string{"model:gpt-5"}}, view{}},
		{"next to a source that found another tool", []view{{touches: []schema.Touch{lookup, refund}, judged: true}},
			schema.Evidence{"tools": []string{"lookup", "refund"}}, view{touches: []schema.Touch{lookup, refund}, judged: true}},
		{"next to a source that found nothing", []view{{judged: true, reach: risk.NoneFound, priv: risk.NoneFound}},
			schema.Evidence{"connectors": []string{"model:gpt-5"}}, view{judged: true, reach: risk.NoneFound, priv: risk.NoneFound}},
		{"a server where another source found none", []view{{judged: true, reach: risk.NoneFound}},
			schema.Evidence{"connectors": []string{"mcp:mcp.corp.test"}}, view{touches: []schema.Touch{server}, judged: true, reach: risk.Found}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := addTraces(combine(tc.others), []int{0}, trace(tc.evidence), from)
			if !slices.Equal(got.touches, tc.want.touches) || got.judged != tc.want.judged || got.reach != tc.want.reach || got.priv != tc.want.priv {
				t.Errorf("got  %+v\nwant %+v", got, tc.want)
			}
		})
	}
	// Every source of traces adds them, and the same record from another gives
	// nothing.
	for _, c := range all.Connectors() {
		info := c.Info()
		got := addTraces(view{}, []int{0}, trace(schema.Evidence{"tools": []string{"refund"}}), []Source{{ID: info.ID}})
		if (len(got.touches) == 1) != (info.Category == connector.CategoryTelemetry) {
			t.Errorf("%s: touches = %+v", info.ID, got.touches)
		}
	}
}

// An agent the traces and the cluster both know by its workload is one agent, with
// what the traces show.
func TestBuild_TracesJoinAWorkload(t *testing.T) {
	b := embeddedBundle(t)
	at := bundleDay(t, b).AddDate(0, 0, 3)
	cluster := connector.Info{ID: "cluster-kubernetes", Name: "Kubernetes", Roles: []connector.Role{connector.RoleFound},
		Category: connector.CategoryCloud, Mode: connector.ModeSnapshot}
	traces := opentelemetry.New().Info()
	const place = "resource:kubernetes:lab/agents/deployment/support/app"
	digest := "sha256:" + strings.Repeat("ab", 32)
	workload := schema.Observation{
		SchemaVersion: schema.Version2, Collector: "night", ObservedAt: at.Format(time.RFC3339),
		Kind: schema.KindAgent, Source: "cluster:lab", Layer: 2, AgentType: "workload", Name: "support", Fingerprint: "image:" + digest,
		Confidence: 100, Connector: cluster.ID, Role: schema.RoleFound, Keys: []string{"image:" + digest, place},
		Evidence: schema.Evidence{"kind": "workload", "workload": "deployment/support", "cluster": "lab", "namespace": "agents",
			"image": "ghcr.io/acme/support@" + digest},
	}
	traced := func(id string, keys ...string) schema.Observation {
		fp := "platform:opentelemetry:" + id
		o := recordOf(fp, schema.Evidence{"platform": "opentelemetry", "agent_id": id,
			"tools": []string{"refund"}, "connectors": []string{"mcp:mcp.corp.test", "model:gpt-5"}})
		o.SchemaVersion, o.Collector, o.ObservedAt = schema.Version2, "night", at.Add(-time.Hour).Format(time.RFC3339)
		o.Source, o.Layer, o.AgentType, o.Name = "service:support", 2, "workload", "Support"
		o.Confidence, o.Connector, o.Role, o.Keys = 90, opentelemetry.ID, schema.RoleFound, append(keys, fp)
		return o
	}
	for name, tc := range map[string]struct {
		traced schema.Observation
		agents int
	}{
		"by its workload":        {traced("support/Support@0a1b2c3d", place), 1},
		"never by its name only": {traced("support/support"), 2},
	} {
		t.Run(name, func(t *testing.T) {
			g := Gathered{
				At: at, RunID: strings.Repeat("0a", 16), Collector: "night", ToolVersion: "9.9.9",
				Bundle: b, State: state.New(), Catalog: catalogOf(cluster, traces),
				Observations: []schema.Observation{workload, tc.traced},
				From:         []Source{{ID: cluster.ID}, {ID: traces.ID}},
				Sources: []schema.SourceEntry{report.SourceEntry(cluster, connector.Result{ID: cluster.ID, Status: connector.StatusUsed}, ""),
					report.SourceEntry(traces, connector.Result{ID: traces.ID, Status: connector.StatusUsed}, "")},
			}
			built, err := Build(g, nil)
			if err != nil {
				t.Fatal(err)
			}
			if len(built.Report.Agents) != tc.agents {
				t.Fatalf("%d agents, want %d", len(built.Report.Agents), tc.agents)
			}
			if tc.agents != 1 {
				return
			}
			a := built.Report.Agents[0]
			if !slices.Equal(a.Sources, []string{cluster.ID, traces.ID}) {
				t.Errorf("sources = %v", a.Sources)
			}
			want := []schema.Touch{{Kind: "mcp_server", Value: "mcp.corp.test"}, {Kind: "tool", Value: "refund"}}
			if !slices.Equal(a.Touches, want) || slices.Contains(a.NotChecked, "touches") || points(a, risk.FactorSensitiveReach) != 20 {
				t.Errorf("touches %+v, not checked %v, reach %d", a.Touches, a.NotChecked, points(a, risk.FactorSensitiveReach))
			}
		})
	}
}
