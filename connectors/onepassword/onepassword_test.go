package onepassword_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connector/connectortest"
	"github.com/trustabl/shadow-ai/connectors/onepassword"
	"github.com/trustabl/shadow-ai/connectors/onepassword/onepasswordtest"
	"github.com/trustabl/shadow-ai/correlate"
	"github.com/trustabl/shadow-ai/schema"
	"github.com/trustabl/shadow-ai/signatures"
)

// key is made when the tests run, so no key-shaped string sits in a file.
var key = "k2sk" + "_v1_" + "fixturefixture0123456789"

type row = map[string]any

type setup struct {
	fake *onepasswordtest.Fake
	in   connector.Input
}

// newSetup starts the demo account, changed by mutate.
func newSetup(t *testing.T, mutate func(*onepasswordtest.Fake)) *setup {
	t.Helper()
	fake := onepasswordtest.Demo(key, connectortest.Now)
	if mutate != nil {
		mutate(fake)
	}
	return serve(t, fake, fake.Handler())
}

func serve(t *testing.T, fake *onepasswordtest.Fake, h http.Handler) *setup {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	in := connectortest.Input(map[string]string{}, map[string]string{"api_key": key})
	in.Client = connector.NewClient(connectortest.Options())
	in.Endpoints = map[string]string{onepassword.EndpointName: srv.URL}
	return &setup{fake: fake, in: in}
}

func sync(t *testing.T, s *setup) *connector.Output {
	t.Helper()
	out, err := onepassword.New().Sync(context.Background(), s.in)
	if err != nil {
		t.Fatal(err)
	}
	connectortest.Check(t, onepassword.New().Info(), out)
	return out
}

func gapCodes(out *connector.Output) map[string]string {
	m := map[string]string{}
	for _, g := range out.Gaps {
		m[g.Name] = g.Reason
	}
	return m
}

// find is one app or tool of 1Password's in one place.
func find(t *testing.T, out *connector.Output, id string) schema.Observation {
	t.Helper()
	for _, o := range out.Observations {
		if o.Kind == schema.KindAgent && o.Evidence["agent_id"] == id {
			return o
		}
	}
	t.Fatalf("no agent %s among %v", id, agentIDs(out))
	return schema.Observation{}
}

func agentIDs(out *connector.Output) []string {
	var ids []string
	for _, o := range out.Observations {
		if o.Kind == schema.KindAgent {
			ids = append(ids, o.Evidence["agent_id"].(string))
		}
	}
	return ids
}

// devices are the machines of an output, by name.
func devices(out *connector.Output) map[string]schema.Observation {
	m := map[string]schema.Observation{}
	for _, o := range out.Observations {
		if o.Kind == schema.KindDevice {
			m[schema.MachineOf(o.Source)] = o
		}
	}
	return m
}

func addresses(out *connector.Output) []string {
	var list []string
	for _, o := range out.Observations {
		if o.Kind == schema.KindPrincipal {
			list = append(list, o.Attributes["address"].(string))
		}
	}
	return list
}

// correlated is what the outputs of several sources are together.
func correlated(t *testing.T, outs map[string]*connector.Output) correlate.Result {
	t.Helper()
	b, err := signatures.Embedded()
	if err != nil {
		t.Fatal(err)
	}
	var inputs []correlate.Input
	for id, out := range outs {
		for _, o := range out.Observations {
			o.Connector, o.Collector, o.SchemaVersion = id, "discover", schema.Version2
			o.Keys = slices.Sorted(slices.Values(o.Keys))
			inputs = append(inputs, correlate.Input{Observation: o})
		}
	}
	found, err := correlate.Run(inputs, correlate.Options{At: connectortest.Now, Bundle: b})
	if err != nil {
		t.Fatal(err)
	}
	return found
}

func TestInfo(t *testing.T) {
	info := onepassword.New().Info()
	if err := connector.CheckInfo(info); err != nil {
		t.Fatal(err)
	}
	if info.ID != "onepassword" || info.Name != "1Password" || info.Category != connector.CategoryDevice || info.Mode != connector.ModeSnapshot || info.Free {
		t.Errorf("info %+v", info)
	}
	if !slices.Equal(info.Roles, []connector.Role{connector.RoleFound, connector.RoleIdentity, connector.RoleAccess}) {
		t.Errorf("roles %v", info.Roles)
	}
	if info.Tested.Live() {
		t.Error("the connector claims a live run")
	}
	if !strings.Contains(strings.Join(info.Spec.Requirements, " "), "AI Insights") {
		t.Error("the requirements do not name AI Insights")
	}
}

// The check knows the documented form of a key, and never says the value back.
func TestCheckKey(t *testing.T) {
	spec := onepassword.New().Info().Spec
	secret := "fixturefixture0123456789"
	for _, v := range []string{key, "k2sk" + "_v2_" + secret, "k3ab" + "_v10_" + strings.ToUpper(secret)} {
		if _, why := connector.CheckSettings(spec, nil, map[string]string{"api_key": v}); why != "" {
			t.Errorf("a key was refused: %s", why)
		}
	}
	for name, v := range map[string]string{
		"blank": "", "no version": "k2sk" + "_" + secret, "short": "k2sk" + "_v1_" + "abc",
		"a service account token of 1Password's vaults": "ops" + "_" + secret + secret,
		"two lines": key + "\n" + key, "a header": "Bearer " + key,
	} {
		_, why := connector.CheckSettings(spec, nil, map[string]string{"api_key": v})
		if why == "" {
			t.Errorf("%s passed", name)
		}
		if strings.Contains(why, secret) {
			t.Errorf("%s: the answer repeats the key", name)
		}
	}
}

// 1Password has no variable or command line session that holds a Device Trust
// key, and TRUSTABL_ONEPASSWORD_API_KEY belongs to the detect package.
func TestDetect(t *testing.T) {
	for name, env := range map[string]connectortest.FakeEnv{
		"empty":                {},
		"given key":            {Vars: map[string]string{"TRUSTABL_ONEPASSWORD_API_KEY": key}},
		"1Password's own tool": {Vars: map[string]string{"OP_SERVICE_ACCOUNT_TOKEN": "ops" + "_fixture"}},
	} {
		av, err := onepassword.New().Detect(context.Background(), env.Env())
		if err != nil || av.Detected || av.Credential != nil || av.From != "" {
			t.Errorf("%s: %+v, %v", name, av, err)
		}
	}
}

// A run finds the apps, the people, the machines and the MCP servers, and says
// of each app where it is: on a machine an MCP server names, else with the
// person who uses it.
func TestSync_Demo(t *testing.T) {
	s := newSetup(t, nil)
	out := sync(t, s)
	if len(out.Gaps) != 0 || len(out.OwnerNotRead) != 0 || out.Unattributed != 0 {
		t.Fatalf("gaps %v, owners not read %v, unattributed %d", out.Gaps, out.OwnerNotRead, out.Unattributed)
	}
	// Eleven lists, and the 25 records in them.
	if out.Read != 36 {
		t.Errorf("read %d, want 36", out.Read)
	}

	// lee's machine has no AI app on it, and kim uses none.
	on := devices(out)
	if len(on) != 2 {
		t.Errorf("machines %v", on)
	}
	mac := on["sam-s-macbook-pro"]
	if a := mac.Attributes; a["os"] != "darwin" || a["os_version"] != "15.2.0" || a["owner"] != "sam@corp.test" || a["managed_by"] != "onepassword" {
		t.Errorf("sam's machine %v", a)
	}
	if len(mac.Keys) != 4 {
		t.Errorf("sam's machine has the keys %v, want a name, 1Password's id, a serial and a UUID", mac.Keys)
	}
	if got := on["dana-win11"].Attributes; got["os"] != "windows" || got["os_version"] != "10.0.26100" {
		t.Errorf("dana's machine %v", got)
	}
	if got := addresses(out); !slices.Equal(got, []string{"dana@corp.test", "lee@corp.test", "sam@corp.test"}) {
		t.Errorf("people %v", got)
	}

	if len(agentIDs(out)) != 6 {
		t.Errorf("agents %v, want 6", agentIDs(out))
	}
	for _, tc := range []struct {
		id, source, fingerprint, name, agentType, person, status string
		layer, confidence                                        int
		channels, servers                                        []string
	}{
		{"app/claude/device/501", "device:sam-s-macbook-pro", "process:claude-desktop", "Claude desktop app", "personal_agent", "sam@corp.test", "accepted",
			4, 80, []string{"desktop-app"}, []string{"mcp:Google-Drive"}},
		{"tool/cursor/device/501", "device:sam-s-macbook-pro", "process:cursor", "Cursor", "coding_agent", "sam@corp.test", "discovered",
			2, 85, []string{"desktop-app"}, []string{"mcp:acme/tickets", "mcp:github"}},
		{"tool/claude/device/502", "device:dana-win11", "process:claude", "Claude Code", "coding_agent", "dana@corp.test", "accepted",
			2, 85, []string{"cli"}, []string{"mcp:github"}},
		{"app/claude/person/32", "saas:onepassword", "platform:onepassword:app/claude/person/32", "Claude", "personal_agent", "dana@corp.test", "accepted",
			4, 85, []string{"browser"}, nil},
		{"app/chatgpt/person/33", "saas:onepassword", "platform:onepassword:app/chatgpt/person/33", "ChatGPT", "personal_agent", "lee@corp.test", "rejected",
			4, 85, []string{"browser"}, nil},
		{"app/granola/person/32", "saas:onepassword", "platform:onepassword:app/granola/person/32", "Granola", "personal_agent", "dana@corp.test", "discovered",
			4, 60, []string{"desktop-app"}, nil},
	} {
		o := find(t, out, tc.id)
		if o.Source != tc.source || o.Fingerprint != tc.fingerprint || o.Name != tc.name || o.AgentType != tc.agentType || o.Person != tc.person ||
			o.Layer != tc.layer || o.Confidence != tc.confidence {
			t.Errorf("%s: %+v", tc.id, o)
		}
		if o.Evidence["status"] != tc.status {
			t.Errorf("%s: the company's mark is %v, want %s", tc.id, o.Evidence["status"], tc.status)
		}
		if got, _ := o.Evidence["channels"].([]string); !slices.Equal(got, tc.channels) {
			t.Errorf("%s: used through %v, want %v", tc.id, got, tc.channels)
		}
		if got, _ := o.Evidence["connectors"].([]string); !slices.Equal(got, tc.servers) {
			t.Errorf("%s: MCP servers %v, want %v", tc.id, got, tc.servers)
		}
	}
	// 1Password marks an app, and does not say the mark holds anything back.
	for _, o := range out.Observations {
		if o.Kind == schema.KindControl || o.Kind == schema.KindLead {
			t.Errorf("a %s observation: %+v", o.Kind, o)
		}
	}
	// The ignored app is not among what is reported.
	if raw, _ := json.Marshal(out.Observations); strings.Contains(strings.ToLower(string(raw)), "grammarly") {
		t.Error("an ignored app is reported")
	}
}

// The API gives at most 100 records at a time. A pass follows the cursor to the
// end, and never the link an answer holds, since the key must not go elsewhere.
func TestSync_Pages(t *testing.T) {
	whole := sync(t, newSetup(t, nil))
	s := newSetup(t, func(f *onepasswordtest.Fake) { f.PageSize = 1 })
	paged := sync(t, s)
	want, _ := json.Marshal(whole.Observations)
	got, _ := json.Marshal(paged.Observations)
	if string(want) != string(got) || paged.Read != whole.Read {
		t.Errorf("read %d records in pages of one and %d in whole pages:\n%s\n%s", paged.Read, whole.Read, got, want)
	}
	n := 0
	for _, r := range s.fake.Requests() {
		if r == "GET /people" {
			n++
		}
	}
	if n != 4 {
		t.Errorf("%d requests for four people in pages of one", n)
	}
}

// Only reads are made, and each part of a name in a path is escaped.
func TestSync_Requests(t *testing.T) {
	s := newSetup(t, nil)
	sync(t, s)
	want := []string{
		"GET /insights/ai/apps", "GET /insights/ai/integrations", "GET /people", "GET /devices",
		"GET /insights/ai/integrations/Google%20Drive/connections",
		"GET /insights/ai/integrations/acme%2Ftickets/connections",
		"GET /insights/ai/integrations/github/connections",
		"GET /insights/ai/apps/claude/person_usages", "GET /insights/ai/apps/cursor/person_usages",
		"GET /insights/ai/apps/chatgpt/person_usages", "GET /insights/ai/apps/granola/person_usages",
	}
	if got := s.fake.Requests(); !slices.Equal(got, want) {
		t.Errorf("requests\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// Use in a browser is a person's use of an app. It names no machine, even when
// the person has one, and it is no install.
func TestSync_BrowserOnly(t *testing.T) {
	s := newSetup(t, func(f *onepasswordtest.Fake) {
		f.Connections = map[string][]row{}
		f.Servers = nil
		for slug, rows := range f.Usages {
			for _, r := range rows {
				r["top_interaction_surfaces"] = []any{row{"name": "Chrome", "type": "browser", "total_usage_count": 1}}
				r["browser_visits_count"], r["desktop_usage_count"] = 1, 0
			}
			f.Usages[slug] = rows
		}
	})
	out := sync(t, s)
	want := []string{"app/chatgpt/person/33", "app/claude/person/31", "app/claude/person/32", "app/cursor/person/31", "app/granola/person/32"}
	if got := agentIDs(out); !slices.Equal(got, want) {
		t.Fatalf("agents %v, want %v", got, want)
	}
	for _, o := range out.Observations {
		if o.Kind == schema.KindDevice || schema.MachineOf(o.Source) != "" {
			t.Errorf("a machine is named: %+v", o)
		}
		if o.Kind == schema.KindAgent && (o.AgentType != "personal_agent" || strings.HasPrefix(o.Fingerprint, "process:")) {
			t.Errorf("use in a browser is an install: %+v", o)
		}
	}
	found := correlated(t, map[string]*connector.Output{onepassword.ID: out})
	if len(found.Agents) != 5 {
		t.Errorf("%d agents, want 5", len(found.Agents))
	}
	for _, a := range found.Agents {
		if len(a.Devices) != 0 {
			t.Errorf("%s is on %v", a.Name, a.Devices)
		}
	}
}

// An MCP server that an app's website connects to is the person's, on no
// machine.
func TestSync_ServerOfAWebsite(t *testing.T) {
	out := sync(t, newSetup(t, func(f *onepasswordtest.Fake) {
		f.Connections["github"][1]["interaction_surface"] = "Browser"
	}))
	o := find(t, out, "app/claude/person/32")
	if got, _ := o.Evidence["connectors"].([]string); !slices.Equal(got, []string{"mcp:github"}) {
		t.Errorf("MCP servers %v", got)
	}
	if _, there := devices(out)["dana-win11"]; there {
		t.Error("the machine is listed though nothing is on it")
	}
	// Claude Code was still used, with nothing to say on which machine.
	if o := find(t, out, "tool/claude/person/32"); o.Source != "saas:onepassword" || o.AgentType != "coding_agent" {
		t.Errorf("%+v", o)
	}
}
