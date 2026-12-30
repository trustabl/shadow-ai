package run

import (
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/code"
	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/correlate"
	"github.com/trustabl/shadow-ai/endpoint"
	"github.com/trustabl/shadow-ai/endpoint/parts"
	"github.com/trustabl/shadow-ai/report"
	"github.com/trustabl/shadow-ai/risk"
	"github.com/trustabl/shadow-ai/schema"
	"github.com/trustabl/shadow-ai/signatures"
	"github.com/trustabl/shadow-ai/state"
)

// machineGathered runs the machine step of a run over res.
func machineGathered(t *testing.T, b *signatures.Bundle, at time.Time, res *endpoint.Result) Gathered {
	t.Helper()
	out, err := endpoint.BuildReport(res, endpoint.ReportOptions{
		Collector: "night", At: at,
		Tool: schema.Tool{Name: code.ToolName, Version: "9.9.9", Signatures: b.Version},
		Now:  at,
	})
	if err != nil {
		t.Fatal(err)
	}
	g := Gathered{
		At: at, RunID: "run-1", Collector: "night", ToolVersion: "9.9.9",
		Bundle: b, State: state.New(), Catalog: catalogOf(),
		Sources: out.Report.Sources, Machine: res,
	}
	for i, obs := range out.Report.Observations {
		c := out.Owners[i]
		g.Observations = append(g.Observations, obs)
		g.From = append(g.From, Source{ID: "endpoint",
			Claim:  correlate.Claim{Via: c.Via, Person: c.Person, Account: c.Account},
			Looked: c.OwnerLooked})
	}
	return g
}

// workedMachine is a macOS machine with Claude Code and three MCP servers.
func workedMachine(b *signatures.Bundle) *endpoint.Result {
	home := func(acct string) endpoint.Home {
		return endpoint.Home{Account: acct, Path: "/Users/" + acct, Person: true,
			Owner: endpoint.OwnerClaim{Via: "home_account", Account: acct, OwnerLooked: true}}
	}
	res := &endpoint.Result{
		Machine: endpoint.Machine{Name: "ws-1", OS: "darwin", OSVersion: "14.5", EvidencePath: "/System/Library/CoreServices/SystemVersion.plist",
			SerialKey: "device-serial:" + strings.Repeat("a", 64), UUIDKey: "device-uuid:" + strings.Repeat("b", 64)},
		Homes:          []endpoint.Home{home("dana"), home("lee")},
		PersonAccounts: 2,
		Gaps:           map[string]int{},
		Complete:       true,
	}
	p, _ := b.ProductByID("claude")
	res.Findings = []endpoint.Finding{{Product: p, Version: "1.2.3", Home: &res.Homes[0],
		Evidence: schema.Evidence{"kind": "process", "process": "claude"}}}
	res.MCP = []endpoint.MCPUse{
		{Client: "claude", Home: &res.Homes[0], Config: "~/.claude.json",
			Server: parts.MCPServer{Name: "github", Launcher: "npx", Package: "@modelcontextprotocol/server-github"}},
		{Client: "claude", Home: &res.Homes[0], Config: "~/.claude.json",
			Server: parts.MCPServer{Name: "docs", Host: "mcp.acme.test"}},
		{Client: "claude", Home: &res.Homes[1], Config: "~/.claude.json",
			Server: parts.MCPServer{Name: "wiki", Host: "wiki.acme.test"}},
	}
	res.Setups = []endpoint.Setup{{Client: "claude", Claude: &parts.Effective{}, ManagedRead: true}}
	return res
}

func points(a schema.Agent, factor string) int {
	for _, f := range a.Factors {
		if f.Factor == factor {
			return f.Points
		}
	}
	return 0
}

func agentOf(t *testing.T, r *schema.Report, name string) schema.Agent {
	t.Helper()
	for _, a := range r.Agents {
		if a.Name == name {
			return a
		}
	}
	t.Fatalf("no agent named %q", name)
	return schema.Agent{}
}

func buildMachine(t *testing.T, res *endpoint.Result, b *signatures.Bundle, partial bool) schema.Agent {
	t.Helper()
	at := bundleDay(t, b).AddDate(0, 0, 3)
	if partial {
		res.Complete = false
	}
	g := machineGathered(t, b, at, res)
	for i := range g.Observations {
		if g.Observations[i].Kind == schema.KindAgent && g.Observations[i].Name == "Claude Code" {
			g.Observations[i].Confidence = 95
		}
	}
	built, err := Build(g, nil)
	if err != nil {
		t.Fatal(err)
	}
	return agentOf(t, built.Report, "Claude Code")
}

// The worked example: Claude Code on a machine with three MCP servers, on a
// plain run (its home's account as the suggested owner), no control, first
// seen today, confidence 95, scores at least 53, Medium.
func TestBuild_WorkedExample(t *testing.T) {
	b := embeddedBundle(t)
	a := buildMachine(t, workedMachine(b), b, false)
	if a.Score == nil || *a.Score != 53 || a.Band != "medium" || !a.ScorePartial {
		t.Fatalf("score %v band %q partial %v", a.Score, a.Band, a.ScorePartial)
	}
	if got := points(a, risk.FactorSensitiveReach); got != 20 {
		t.Fatalf("sensitive reach points %d", got)
	}
	want := []schema.Touch{{Kind: "mcp_server", Value: "docs"}, {Kind: "mcp_server", Value: "github"}, {Kind: "mcp_server", Value: "wiki"}}
	if !slices.Equal(a.Touches, want) {
		t.Fatalf("touches = %+v", a.Touches)
	}
	if slices.Contains(a.NotChecked, "touches") || slices.Contains(a.NotChecked, risk.FactorSensitiveReach) {
		t.Fatalf("not checked = %v", a.NotChecked)
	}
	if !slices.Contains(a.NotChecked, risk.FactorActiveRisk) {
		t.Fatalf("not checked = %v", a.NotChecked)
	}
	if slices.Contains(a.NotChecked, risk.FactorPrivileged) || points(a, risk.FactorPrivileged) != 0 {
		t.Fatalf("privileged: points %d, not checked = %v", points(a, risk.FactorPrivileged), a.NotChecked)
	}
}

// A coding agent with no MCP server in the files the scan read can still have some
// in a place the scan does not read. So its touches and its reach are not checked,
// however well the scan went.
func TestBuild_NoMCPServerIsNotChecked(t *testing.T) {
	b := embeddedBundle(t)
	res := workedMachine(b)
	res.MCP = nil
	a := buildMachine(t, res, b, false)
	if len(a.Touches) != 0 {
		t.Fatalf("touches = %+v", a.Touches)
	}
	if !slices.Contains(a.NotChecked, "touches") || !slices.Contains(a.NotChecked, risk.FactorSensitiveReach) {
		t.Fatalf("not checked = %v", a.NotChecked)
	}
	if got := points(a, risk.FactorSensitiveReach); got != 0 {
		t.Fatalf("sensitive reach points %d", got)
	}
}

// What the scan found is found, also when it could not read all of the machine: one
// folder it may not open takes no server off an agent. With nothing found, a scan
// that is partial says nothing.
func TestBuild_PartialMachineKeepsWhatWasFound(t *testing.T) {
	b := embeddedBundle(t)
	whole, part := buildMachine(t, workedMachine(b), b, false), buildMachine(t, workedMachine(b), b, true)
	if len(part.Touches) != 3 || !slices.Equal(part.Touches, whole.Touches) {
		t.Fatalf("touches = %+v, want %+v", part.Touches, whole.Touches)
	}
	if got := points(part, risk.FactorSensitiveReach); got != 20 {
		t.Fatalf("sensitive reach points %d", got)
	}
	if !slices.Contains(part.NotChecked, risk.FactorPrivileged) || points(part, risk.FactorPrivileged) != 0 {
		t.Fatalf("no flag: privileged points %d, not checked = %v", points(part, risk.FactorPrivileged), part.NotChecked)
	}

	res := workedMachine(b)
	res.Setups[0].Claude.ApprovalsOff = true
	if a := buildMachine(t, res, b, true); points(a, risk.FactorPrivileged) == 0 || slices.Contains(a.NotChecked, risk.FactorPrivileged) {
		t.Fatalf("approvals off: privileged points %d, not checked = %v", points(a, risk.FactorPrivileged), a.NotChecked)
	}

	res = workedMachine(b)
	res.MCP = nil
	if a := buildMachine(t, res, b, true); len(a.Touches) != 0 || !slices.Contains(a.NotChecked, "touches") || !slices.Contains(a.NotChecked, risk.FactorSensitiveReach) {
		t.Fatalf("no server: touches = %+v, not checked = %v", a.Touches, a.NotChecked)
	}
}

// A server with a space in its name is listed as every source writes it. One whose
// name no touch can hold is left out, and still counts as reach.
func TestAccess_OddServerNames(t *testing.T) {
	b := embeddedBundle(t)
	res := workedMachine(b)
	res.MCP = []endpoint.MCPUse{
		{Client: "claude", Server: parts.MCPServer{Name: "GitHub MCP"}},
		{Client: "claude", Server: parts.MCPServer{Name: "ghp_" + strings.Repeat("a", 36)}},
	}
	v := machineView(res, []string{"claude"})
	if want := []schema.Touch{{Kind: "mcp_server", Value: "GitHub-MCP"}}; !slices.Equal(v.touches, want) || v.reach != risk.Found {
		t.Fatalf("view = %+v, want touches %+v", v, want)
	}
	res.MCP = res.MCP[1:]
	if v := machineView(res, []string{"claude"}); len(v.touches) != 0 || v.judged || v.reach != risk.Found {
		t.Fatalf("no name fits: view = %+v", v)
	}
}

// An app that people sign in to is no agent of the report, unless another source lists it on
// this machine. It counts once, with the servers of every home, also with nobody to name.
func TestAppsOf(t *testing.T) {
	b := embeddedBundle(t)
	product := func(id string) *signatures.Product {
		for i := range b.Products {
			if b.Products[i].ID == id {
				return &b.Products[i]
			}
		}
		t.Fatalf("no product %s", id)
		return nil
	}
	dana, sam := &endpoint.Home{Account: "dana"}, &endpoint.Home{Account: "sam"}
	m := &endpoint.Result{
		Machine: endpoint.Machine{Name: "ws-0142"},
		Findings: []endpoint.Finding{
			{Product: product("workbuddy")}, {Product: product("claude")}, {},
			{Product: product("claude-desktop"), Home: dana}, {Product: product("claude-desktop"), Home: sam},
		},
		MCP: []endpoint.MCPUse{
			{Client: "claude-desktop", Home: sam, Server: parts.MCPServer{Name: "files"}},
			{Client: "claude-desktop", Home: dana, Server: parts.MCPServer{Name: "crm"}},
			{Client: "claude-desktop", Home: dana, Server: parts.MCPServer{Name: "files"}},
			{Client: "claude", Home: dana, Server: parts.MCPServer{Name: "tickets"}},
		},
	}
	listed := schema.Agent{Fingerprints: []string{"process:claude-desktop"}, Devices: []string{"ws-0143"}}
	want := []report.PageApp{{Name: "Claude desktop app", Servers: []string{"crm", "files"}}, {Name: "WorkBuddy"}}
	if got := appsOf(m, []schema.Agent{listed}); !reflect.DeepEqual(got, want) {
		t.Errorf("listed on another machine: apps %+v, want %+v", got, want)
	}
	listed.Devices = []string{"ws-0142", "ws-0143"}
	want[0].Listed = true
	if got := appsOf(m, []schema.Agent{listed}); !reflect.DeepEqual(got, want) {
		t.Errorf("listed on this machine: apps %+v, want %+v", got, want)
	}
	if got := appsOf(nil, nil); got != nil {
		t.Errorf("no machine scan: apps %+v", got)
	}
}

// An app that a source saw on machines counts once a machine, the most first. The machines
// where the report lists it as an agent are counted apart, by any name the machine has. Of
// two machines with one name, nobody knows on which it is listed, so both may be missing.
func TestAppsElsewhere(t *testing.T) {
	seen := func(product string, devices ...string) (out []connector.App) {
		for _, d := range devices {
			out = append(out, connector.App{Product: product, Device: d})
		}
		return out
	}
	passes := []connector.Result{
		{ID: "okta"},
		{ID: "slack", Output: &connector.Output{}},
		{ID: "fleet", Output: &connector.Output{Apps: slices.Concat(
			seen("claude-desktop", "ws-0142", "ws-0143", "ws-0144", "mac-7"), seen("no-such-product", "ws-0142"),
			seen("chatgpt-desktop", "ws-0142", "ws-0143", "ws-0144", "ws-0145", "macbook-pro", "macbook-pro"), seen("workbuddy", "mac-7"))}},
	}
	agents := []schema.Agent{
		{ID: "a1", Fingerprints: []string{"process:claude-desktop"}, Devices: []string{"ws-0143", "danas-mac", "ws-0999"}},
		{ID: "a2", Fingerprints: []string{"process:claude"}, Devices: []string{"ws-0142"}},
		{ID: "a3", Fingerprints: []string{"process:workbuddy"}, Devices: []string{"mac-7"}},
		{ID: "a4", Fingerprints: []string{"process:chatgpt-desktop"}, Devices: []string{"macbook-pro"}},
	}
	want := []report.PageApp{
		{Name: "ChatGPT desktop app", Source: "fleet", Machines: 6},
		{Name: "Claude desktop app", Source: "fleet", Machines: 2},
		{Name: "Claude desktop app", Source: "fleet", Machines: 2, Listed: true},
		{Name: "WorkBuddy", Source: "fleet", Machines: 1, Listed: true},
	}
	if got := appsElsewhere(passes, embeddedBundle(t), agents, map[string][]string{"a1": {"mac-7"}, "a2": {"ws-0143"}}); !reflect.DeepEqual(got, want) {
		t.Errorf("apps %+v\nwant %+v", got, want)
	}
	if got := appsElsewhere(passes[:2], embeddedBundle(t), agents, nil); got != nil {
		t.Errorf("no app was seen: %+v", got)
	}
}

// Two settings files can write one server's name in two ways. It is listed once.
func TestBuild_OneServerListedOnce(t *testing.T) {
	b := embeddedBundle(t)
	res := workedMachine(b)
	for _, name := range []string{"GitHub MCP", "GitHub-MCP"} {
		res.MCP = append(res.MCP, endpoint.MCPUse{Client: "claude", Home: &res.Homes[0], Server: parts.MCPServer{Name: name}})
	}
	n := 0
	for _, touch := range buildMachine(t, res, b, true).Touches {
		if touch.Value == "GitHub-MCP" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("listed %d times", n)
	}
}

// The machine scan says which servers it found, and never that there is none, for
// any client of the bundle.
func TestAccess_MachineNeverSaysNone(t *testing.T) {
	b := embeddedBundle(t)
	res := workedMachine(b)
	seen := map[string]bool{}
	for _, c := range b.MCPConfigs {
		if seen[c.Client] {
			continue
		}
		seen[c.Client] = true
		res.MCP = nil
		if v := machineView(res, []string{c.Client}); v.judged || v.reach != risk.NotChecked || len(v.touches) != 0 {
			t.Errorf("%s, no server: view = %+v", c.Client, v)
		}
		res.MCP = []endpoint.MCPUse{{Client: c.Client, Server: parts.MCPServer{Name: "docs"}}}
		want := []schema.Touch{{Kind: "mcp_server", Value: "docs"}}
		if v := machineView(res, []string{c.Client}); v.judged || v.reach != risk.Found || !slices.Equal(v.touches, want) {
			t.Errorf("%s, one server: view = %+v", c.Client, v)
		}
	}
	if len(seen) == 0 {
		t.Fatal("no client")
	}
}

// A personal agent that runs on the machine shows the MCP servers found for it.
// With none found, its touches stay not checked.
func TestBuild_PersonalAgentsServers(t *testing.T) {
	b := embeddedBundle(t)
	p, ok := b.ProductByID("hermes-agent")
	if !ok || p.AgentType != "personal_agent" {
		t.Fatalf("hermes-agent: %v, type %q", ok, p.AgentType)
	}
	for _, want := range [][]schema.Touch{{{Kind: "mcp_server", Value: "docs"}}, nil} {
		res := workedMachine(b)
		res.Findings[0].Product = p
		res.MCP = nil
		for _, w := range want {
			res.MCP = append(res.MCP, endpoint.MCPUse{Client: p.ID, Home: &res.Homes[0], Server: parts.MCPServer{Name: w.Value}})
		}
		built, err := Build(machineGathered(t, b, bundleDay(t, b).AddDate(0, 0, 3), res), nil)
		if err != nil {
			t.Fatal(err)
		}
		a := agentOf(t, built.Report, p.Name)
		if !slices.Equal(a.Touches, want) {
			t.Errorf("touches = %+v, want %+v", a.Touches, want)
		}
		if got := slices.Contains(a.NotChecked, "touches"); got != (want == nil) {
			t.Errorf("%d servers: not checked = %v", len(want), a.NotChecked)
		}
		if !slices.Contains(a.NotChecked, risk.FactorPrivileged) {
			t.Errorf("%d servers: privileged access is judged", len(want))
		}
	}
}

func grantObs(scopes any) schema.Observation {
	return schema.Observation{Kind: schema.KindAgent, Evidence: schema.Evidence{"kind": "oauth_grant", "scopes": scopes}}
}

func TestAccess_GrantView(t *testing.T) {
	for name, scopes := range map[string]any{
		"strings": []string{"repo", "read:user"},
		"decoded": []any{"repo", "read:user"},
	} {
		v, ok := grantView([]int{0}, []schema.Observation{grantObs(scopes)}, false)
		want := []schema.Touch{{Kind: "oauth_scope", Value: "read:user"}, {Kind: "oauth_scope", Value: "repo"}}
		if !ok || v.reach != risk.Found || v.judged || !slices.Equal(combine([]view{v}).touches, want) {
			t.Fatalf("%s, not judged: view %+v ok %v", name, v, ok)
		}
		v, ok = grantView([]int{0}, []schema.Observation{grantObs(scopes)}, true)
		if !ok || v.reach != risk.Found || !v.judged || !slices.Equal(combine([]view{v}).touches, want) {
			t.Fatalf("%s, judged: view %+v ok %v", name, v, ok)
		}
	}
	none := []schema.Observation{{Kind: schema.KindAgent, Evidence: schema.Evidence{"kind": "process"}}}
	v, ok := grantView([]int{0}, none, true)
	if !ok || v.reach != risk.NoneFound || len(v.touches) != 0 {
		t.Fatalf("judged, no grant: %+v %v", v, ok)
	}
	if _, ok := grantView([]int{0}, none, false); ok {
		t.Fatal("not judged and no grant gave a view")
	}
}

func TestAccess_CodeView(t *testing.T) {
	a := code.Agent{Tools: []string{"lookup_order"}, HostedTools: []string{"web_search"}, MCPServers: []string{"stdio"}, AllRead: true}
	v := codeView([]code.Agent{a})
	want := []schema.Touch{{Kind: "mcp_server", Value: "stdio"}, {Kind: "tool", Value: "lookup_order"}, {Kind: "tool", Value: "web_search"}}
	if !slices.Equal(combine([]view{v}).touches, want) || !v.judged || v.reach != risk.Found || v.priv != risk.NoneFound {
		t.Fatalf("view = %+v", v)
	}
	// What was found is found, also when the code does not show all it is given.
	a.AllRead = false
	v = codeView([]code.Agent{a})
	if !slices.Equal(combine([]view{v}).touches, want) || v.judged || v.reach != risk.Found || v.priv != risk.NotChecked {
		t.Fatalf("view of a part = %+v", v)
	}
	if v := codeView([]code.Agent{{Privileged: true}}); v.judged || v.reach != risk.NotChecked || v.priv != risk.Found {
		t.Fatalf("privileged view of a part = %+v", v)
	}
	all, part := code.Agent{AllRead: true}, code.Agent{}
	if v := codeView([]code.Agent{all}); !v.judged || v.reach != risk.NoneFound || v.priv != risk.NoneFound {
		t.Fatalf("view of an agent with nothing = %+v", v)
	}
	for _, agents := range [][]code.Agent{{part}, {all, part}, {part, all}} {
		if v := codeView(agents); v.judged || v.reach != risk.NotChecked || v.priv != risk.NotChecked {
			t.Fatalf("view of %+v = %+v", agents, v)
		}
	}
}

// A tool in code keeps a name with a space in it. With one that the report cannot show,
// it is not said that the agent has no tool, server or reach.
func TestAccess_CodeViewOddNames(t *testing.T) {
	v := codeView([]code.Agent{{Tools: []string{"Look up an order"}, MCPServers: []string{"GitHub MCP"}, AllRead: true}})
	want := []schema.Touch{{Kind: "mcp_server", Value: "GitHub-MCP"}, {Kind: "tool", Value: "Look up an order"}}
	if !slices.Equal(combine([]view{v}).touches, want) || !v.judged || v.reach != risk.Found {
		t.Fatalf("view = %+v", v)
	}
	key := "ghp_" + strings.Repeat("a", 36)
	for name, a := range map[string]code.Agent{
		"tool":           {Tools: []string{key}, AllRead: true},
		"tool in a home": {Tools: []string{"/Users/Dana Reyes/scripts/run.sh"}, AllRead: true},
		"hosted tool":    {HostedTools: []string{key}, AllRead: true},
		"server":         {MCPServers: []string{key}, AllRead: true},
	} {
		v := codeView([]code.Agent{a})
		if len(v.touches) != 0 || v.judged {
			t.Errorf("%s: view = %+v", name, v)
		}
		if want := map[bool]risk.Check{true: risk.Found, false: risk.NotChecked}[name == "server"]; v.reach != want {
			t.Errorf("%s: reach = %v, want %v", name, v.reach, want)
		}
	}
}

func TestAccess_Combine(t *testing.T) {
	if v := combine(nil); v.judged || v.reach != risk.NotChecked || v.priv != risk.NotChecked {
		t.Fatalf("no views = %+v", v)
	}
	none := view{judged: true, reach: risk.NoneFound, priv: risk.NoneFound}
	found := view{judged: true, reach: risk.Found, priv: risk.Found, touches: []schema.Touch{{Kind: "tool", Value: "b"}, {Kind: "mcp_server", Value: "z"}}}
	unknown := view{}
	if v := combine([]view{none, none}); !v.judged || v.reach != risk.NoneFound || v.priv != risk.NoneFound {
		t.Fatalf("none+none = %+v", v)
	}
	v := combine([]view{none, found, unknown})
	if v.judged || v.reach != risk.Found || v.priv != risk.Found {
		t.Fatalf("mixed = %+v", v)
	}
	if want := []schema.Touch{{Kind: "mcp_server", Value: "z"}, {Kind: "tool", Value: "b"}}; !slices.Equal(v.touches, want) {
		t.Fatalf("touches = %+v", v.touches)
	}
	if v := combine([]view{none, unknown}); v.reach != risk.NotChecked || v.judged {
		t.Fatalf("none+unknown = %+v", v)
	}
	var many view
	for i := range 1200 {
		many.touches = append(many.touches, schema.Touch{Kind: "tool", Value: "t" + strings.Repeat("a", i%50) + string(rune('a'+i%26)) + string(rune('a'+i/26%26)) + string(rune('a'+i/676))})
	}
	if v := combine([]view{many}); len(v.touches) > 1000 {
		t.Fatalf("touches = %d", len(v.touches))
	}
}

// An owned agent in code can reach High at the pull request gate once reach is
// judged.
func TestBuild_OwnedCodeAgentCanBeHigh(t *testing.T) {
	b := embeddedBundle(t)
	at := bundleDay(t, b).AddDate(0, 0, 3)
	const fp = "repo:github.com/acme/a:src/a.py#agt_1"
	obs := schema.Observation{
		SchemaVersion: schema.Version2, Collector: "night", ObservedAt: at.Format(time.RFC3339),
		Kind: schema.KindAgent, Source: "repo:github.com/acme/a", Layer: 1, AgentType: "code_agent",
		Name: "a", Fingerprint: fp, Confidence: 100, Connector: code.ConnectorID,
		Evidence: schema.Evidence{"kind": "repo_file", "language": "python", "path": "src/a.py",
			"sdk": "openai_agents", "start_line": 3},
		Person: "dana@corp.test", Role: schema.RoleFound, Keys: []string{"repo:github.com/acme/a", fp},
	}
	for _, tc := range []struct {
		name  string
		f     schema.Findings
		score int
		band  string
	}{
		{"with a finding", schema.Findings{Medium: 1}, 75, "high"},
		{"without", schema.Findings{}, 65, "medium"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := Gathered{
				At: at, RunID: "run-1", Collector: "night", ToolVersion: "9.9.9",
				Bundle: b, State: state.New(), Catalog: catalogOf(),
				Observations: []schema.Observation{obs},
				From: []Source{{ID: code.ConnectorID, Looked: true,
					Claim: correlate.Claim{Via: "codeowners", Person: "dana@corp.test"}}},
				Sources: []schema.SourceEntry{report.SourceEntry(codeInfo(),
					connector.Result{ID: code.ConnectorID, Status: connector.StatusUsed}, "")},
				InCode:  map[string]code.Agent{fp: {Privileged: true, MCPServers: []string{"stdio"}, Findings: tc.f}},
				ForGate: true,
			}
			built, err := Build(g, nil)
			if err != nil {
				t.Fatal(err)
			}
			if len(built.Gate) != 1 {
				t.Fatalf("gate = %d", len(built.Gate))
			}
			a := built.Gate[0].Agent
			if a.Score == nil || *a.Score != tc.score || a.Band != tc.band {
				t.Fatalf("score %v band %q, want %d %s", a.Score, a.Band, tc.score, tc.band)
			}
		})
	}
}

// The scans read no grants.
func TestAccess_ScansReadNoGrants(t *testing.T) {
	read := map[string][]string{
		"endpoint":       {schema.RoleAccess},
		code.ConnectorID: {schema.RoleAccess},
		"google":         {schema.RoleAccess},
		"identity-only":  {schema.RoleFound},
	}
	from := []Source{{ID: "endpoint"}, {ID: code.ConnectorID}, {ID: "google"}, {ID: "identity-only"}}
	rec := func(members ...int) correlate.Record { return correlate.Record{Members: members} }
	if grantSourceRead(rec(0, 1), from, read) {
		t.Fatal("the scans read grants")
	}
	if !grantSourceRead(rec(0, 2), from, read) {
		t.Fatal("a used access source did not read grants")
	}
	if grantSourceRead(rec(3), from, read) {
		t.Fatal("a source with no access role read grants")
	}
}

func TestAccess_SettingsPriv(t *testing.T) {
	claude := func(c parts.Effective, read bool) endpoint.Setup {
		return endpoint.Setup{Client: "claude", Claude: &c, ManagedRead: read}
	}
	codex := func(c parts.CodexEffective, read bool) endpoint.Setup {
		return endpoint.Setup{Client: "codex", Codex: &c, ManagedRead: read}
	}
	for _, tc := range []struct {
		name    string
		setups  []endpoint.Setup
		clients []string
		want    risk.Check
	}{
		{"claude shell any", []endpoint.Setup{claude(parts.Effective{ShellAny: true}, true)}, []string{"claude"}, risk.Found},
		{"claude approvals off", []endpoint.Setup{claude(parts.Effective{ApprovalsOff: true}, true)}, []string{"claude"}, risk.Found},
		{"codex sandbox off", []endpoint.Setup{codex(parts.CodexEffective{SandboxOff: true}, true)}, []string{"codex"}, risk.Found},
		{"codex approvals off", []endpoint.Setup{codex(parts.CodexEffective{ApprovalsOff: true}, true)}, []string{"codex"}, risk.Found},
		{"plain claude", []endpoint.Setup{claude(parts.Effective{}, true)}, []string{"claude"}, risk.NoneFound},
		{"plain, managed not read", []endpoint.Setup{claude(parts.Effective{}, false)}, []string{"claude"}, risk.NotChecked},
		{"no setup for the client", []endpoint.Setup{codex(parts.CodexEffective{}, true)}, []string{"claude"}, risk.NotChecked},
		{"a flag", []endpoint.Setup{{Client: "gemini-cli", Flags: []string{"auto_approve"}}}, []string{"gemini-cli"}, risk.Found},
		{"no flag", []endpoint.Setup{{Client: "gemini-cli", ManagedRead: true}}, []string{"gemini-cli"}, risk.NoneFound},
		{"no flag, but the app holds some", []endpoint.Setup{{Client: "cursor", ManagedRead: true, Unseen: true}}, []string{"cursor"}, risk.NotChecked},
		{"flags on another client", []endpoint.Setup{claude(parts.Effective{}, true), codex(parts.CodexEffective{SandboxOff: true}, true)}, []string{"claude"}, risk.NoneFound},
	} {
		if got := settingsPriv(tc.setups, tc.clients); got != tc.want {
			t.Errorf("%s: got %v want %v", tc.name, got, tc.want)
		}
	}
}

func TestAccess_GrantPriv(t *testing.T) {
	for _, tc := range []struct {
		name   string
		obs    []schema.Observation
		judged bool
		want   risk.Check
	}{
		{"write scope, judged", []schema.Observation{grantObs([]string{"files:write"})}, true, risk.Found},
		{"write scope, not judged", []schema.Observation{grantObs([]string{"files:write"})}, false, risk.Found},
		{"read only, judged", []schema.Observation{grantObs([]string{"files:read"})}, true, risk.NoneFound},
		{"repo scope, judged", []schema.Observation{grantObs([]string{"files:read", "repo"})}, true, risk.Found},
		{"unknown scope, judged", []schema.Observation{grantObs([]string{"files:read", "notifications"})}, true, risk.NotChecked},
		{"sign-in scopes, judged", []schema.Observation{grantObs([]string{"openid", "email"})}, true, risk.NoneFound},
		{"no scopes, judged", []schema.Observation{grantObs([]string{})}, true, risk.NotChecked},
		{"read only, not judged", []schema.Observation{grantObs([]string{"files:read"})}, false, risk.NotChecked},
		{"judged, no grant", []schema.Observation{{Kind: schema.KindAgent, Evidence: schema.Evidence{"kind": "process"}}}, true, risk.NoneFound},
	} {
		v, ok := grantView([]int{0}, tc.obs, tc.judged)
		if !ok || v.priv != tc.want {
			t.Errorf("%s: got %v (ok %v) want %v", tc.name, v.priv, ok, tc.want)
		}
	}
}

func TestBuild_SettingsMakePrivileged(t *testing.T) {
	b := embeddedBundle(t)
	res := workedMachine(b)
	res.Setups[0].Claude.ShellAny = true
	a := buildMachine(t, res, b, false)
	if got := points(a, risk.FactorPrivileged); got != 20 {
		t.Fatalf("privileged points %d", got)
	}
	if slices.Contains(a.NotChecked, risk.FactorPrivileged) {
		t.Fatalf("not checked = %v", a.NotChecked)
	}
}
