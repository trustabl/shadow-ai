package run

import (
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

// A coding agent with no MCP server, on a client whose MCP configs the scan
// reads, touches nothing: reach none found.
func TestBuild_NoMCPServerIsNoneFound(t *testing.T) {
	b := embeddedBundle(t)
	res := workedMachine(b)
	res.MCP = nil
	a := buildMachine(t, res, b, false)
	if len(a.Touches) != 0 {
		t.Fatalf("touches = %+v", a.Touches)
	}
	if slices.Contains(a.NotChecked, "touches") || slices.Contains(a.NotChecked, risk.FactorSensitiveReach) {
		t.Fatalf("not checked = %v", a.NotChecked)
	}
	if got := points(a, risk.FactorSensitiveReach); got != 0 {
		t.Fatalf("sensitive reach points %d", got)
	}
}

// A scan that is partial judges nothing.
func TestBuild_PartialMachineKeepsNotChecked(t *testing.T) {
	b := embeddedBundle(t)
	a := buildMachine(t, workedMachine(b), b, true)
	if len(a.Touches) != 0 {
		t.Fatalf("touches = %+v", a.Touches)
	}
	if !slices.Contains(a.NotChecked, "touches") || !slices.Contains(a.NotChecked, risk.FactorSensitiveReach) {
		t.Fatalf("not checked = %v", a.NotChecked)
	}
}

// Names the schema refuses as touch values are left out; the server still
// counts as reach.
func TestAccess_OddNamesLeftOut(t *testing.T) {
	b := embeddedBundle(t)
	res := workedMachine(b)
	res.MCP = []endpoint.MCPUse{
		{Client: "claude", Server: parts.MCPServer{Name: "my server"}},
		{Client: "claude", Server: parts.MCPServer{Name: "ghp_" + strings.Repeat("a", 36)}},
	}
	v := machineView(b, res, []string{"claude"})
	if len(v.touches) != 0 || v.reach != risk.Found {
		t.Fatalf("view = %+v", v)
	}
	got := tokenTouches("tool", []string{"lookup_order", "two words"})
	if !slices.Equal(got, []schema.Touch{{Kind: "tool", Value: "lookup_order"}}) {
		t.Fatalf("tokenTouches = %+v", got)
	}
}

// A client that also takes servers from places the scan does not read, such as
// its plugins, is never said to have none.
func TestAccess_ServersElsewhere(t *testing.T) {
	b := embeddedBundle(t)
	res := workedMachine(b)
	res.MCP = nil
	clients := []string{"opencode"}
	if v := machineView(b, res, clients); v.judged || v.reach != risk.NotChecked || len(v.touches) != 0 {
		t.Fatalf("no server: view = %+v", v)
	}
	res.MCP = []endpoint.MCPUse{{Client: "opencode", Server: parts.MCPServer{Name: "docs"}}}
	want := []schema.Touch{{Kind: "mcp_server", Value: "docs"}}
	if v := machineView(b, res, clients); v.judged || v.reach != risk.Found || !slices.Equal(v.touches, want) {
		t.Fatalf("one server: view = %+v", v)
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
	v := codeView([]code.Agent{{Tools: []string{"lookup_order"}, HostedTools: []string{"web_search"}, MCPServers: []string{"stdio"}}})
	want := []schema.Touch{{Kind: "mcp_server", Value: "stdio"}, {Kind: "tool", Value: "lookup_order"}, {Kind: "tool", Value: "web_search"}}
	if !slices.Equal(combine([]view{v}).touches, want) || !v.judged || v.reach != risk.Found || v.priv != risk.NoneFound {
		t.Fatalf("view = %+v", v)
	}
	o := codeView([]code.Agent{{Opaque: true}})
	if o.judged || o.reach != risk.NotChecked || o.priv != risk.NotChecked {
		t.Fatalf("opaque view = %+v", o)
	}
	if o := codeView([]code.Agent{{Opaque: true, Privileged: true}}); o.priv != risk.Found {
		t.Fatalf("opaque privileged view = %+v", o)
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
