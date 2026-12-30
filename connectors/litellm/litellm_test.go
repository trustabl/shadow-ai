package litellm_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connector/connectortest"
	"github.com/trustabl/shadow-ai/connectors/litellm"
	fake "github.com/trustabl/shadow-ai/connectors/litellm/litellmtest"
	"github.com/trustabl/shadow-ai/schema"
)

// run makes one pass over a fake gateway the way the command does.
func run(t *testing.T, f fake.Fixture) (connector.Result, *fake.Fake) {
	t.Helper()
	s := fake.NewServer(f)
	t.Cleanup(s.Close)
	return runAt(t, s.URL, f.APIKey), s
}

func runAt(t *testing.T, address, key string) connector.Result {
	t.Helper()
	return runLogged(t, address, key, io.Discard)
}

func runLogged(t *testing.T, address, key string, log io.Writer) connector.Result {
	t.Helper()
	runner := connector.Runner{Client: connectortest.Options(), Now: func() time.Time { return connectortest.Now },
		Log: slog.New(slog.NewJSONHandler(log, &slog.HandlerOptions{Level: slog.LevelDebug}))}
	results, err := runner.Run(context.Background(), []connector.Job{{Connector: litellm.New(),
		Settings: map[string]string{"url": address}, Credential: map[string]string{"api_key": key}}})
	if err != nil {
		t.Fatal(err)
	}
	if results[0].Output != nil {
		connectortest.Check(t, litellm.New().Info(), results[0].Output)
	}
	return results[0]
}

// record is what a test compares of one observation.
type record struct {
	Kind, Type, Name, Person, Status string
	Uses, Tools                      []string
}

// recordsOf are the observations by the id after the gateway's name, and the
// controls by the id of what they hold.
func recordsOf(t *testing.T, r connector.Result, instance string) (map[string]record, map[string]string) {
	t.Helper()
	if r.Output == nil {
		t.Fatalf("no output: %+v", r.Problem)
	}
	records, limits := map[string]record{}, map[string]string{}
	for _, o := range r.Output.Observations {
		id, ok := strings.CutPrefix(o.Keys[0], "platform:litellm:"+instance+"/")
		if !ok {
			t.Fatalf("key %q is not one of %s", o.Keys[0], instance)
		}
		if o.Kind == schema.KindControl {
			if limits[id] != "" {
				t.Errorf("%s has two controls", id)
			}
			want := schema.Attributes{"mechanism": "mcp-gateway", "strength": 2, "mode": "enforce"}
			if !reflect.DeepEqual(o.Attributes, want) {
				t.Errorf("control = %v", o.Attributes)
			}
			limits[id], _ = o.Evidence["endpoint"].(string)
			continue
		}
		if _, twice := records[id]; twice {
			t.Errorf("%s has two records", id)
		}
		rec := record{Kind: o.Kind, Type: o.AgentType, Name: o.Name, Person: o.Person}
		if o.Kind == schema.KindPrincipal {
			rec.Type, _ = o.Attributes["principal_type"].(string)
		}
		rec.Status, _ = o.Evidence["status"].(string)
		rec.Uses, _ = o.Evidence["connectors"].([]string)
		rec.Tools, _ = o.Evidence["tools"].([]string)
		records[id] = rec
	}
	return records, limits
}

func hostOf(s *fake.Fake) string {
	u, _ := url.Parse(s.URL)
	return u.Host
}

func gapsOf(r connector.Result) map[string]string {
	out := map[string]string{}
	if r.Output != nil {
		for _, g := range r.Output.Gaps {
			out[g.Name] = g.Reason
		}
	}
	return out
}

func TestInfo_IsValid(t *testing.T) {
	info := litellm.New().Info()
	if err := connector.CheckInfo(info); err != nil {
		t.Fatal(err)
	}
	if info.Category != connector.CategoryGateway || info.Tested != (connector.Tested{Date: "2026-12-30", Tenant: connector.TenantSelfHosted}) {
		t.Errorf("info = %+v", info)
	}
	if field, why := connector.CheckSettings(info.Spec, map[string]string{"url": "https://llm.corp.test"}, map[string]string{"api_key": "sk-1"}); why != "" {
		t.Errorf("a good input is refused: %s %s", field, why)
	}
	for _, bad := range []string{"", "llm.corp.test", "https://dana:pw@llm.corp.test", "https://llm.corp.test/?key=1"} {
		if _, why := connector.CheckSettings(info.Spec, map[string]string{"url": bad}, map[string]string{"api_key": "sk-1"}); why == "" {
			t.Errorf("url %q is taken", bad)
		}
	}
}

// The sample in full: what each agent, person, service and team may use, and a
// control only where no key of theirs is without a limit.
func TestSync_ReadsAGateway(t *testing.T) {
	r, s := run(t, fake.Sample())
	if r.Status != connector.StatusUsed || len(r.Output.Gaps) != 0 {
		t.Fatalf("status %q, problem %v, gaps %v", r.Status, r.Problem, r.Output.Gaps)
	}
	records, limits := recordsOf(t, r, hostOf(s))
	want := map[string]record{
		fake.SampleTriageAgent: {Kind: "agent", Type: "workload", Name: "Ticket triage", Person: "dana@corp.test",
			Uses: []string{"mcp:github", "mcp:status", "model:gpt-5"}, Tools: []string{"create_issue", "list_issues"}},
		fake.SampleResearchAgent: {Kind: "agent", Type: "workload", Name: "Research helper", Person: "omar@corp.test",
			Uses: []string{"mcp:status", "model:all-proxy-models"}},
		fake.SampleInvoiceAgent: {Kind: "agent", Type: "workload", Name: "Invoice matcher",
			Uses: []string{"mcp:tickets", "model:gpt-5"}, Tools: []string{"find_ticket"}},
		"user/" + fake.SampleDana: {Kind: "lead", Type: "personal_agent", Name: "LiteLLM keys", Person: "dana@corp.test",
			Uses: []string{"mcp:status", "model:all-proxy-models", "model:claude-sonnet-5", "model:openai"}},
		"user/" + fake.SampleOmar: {Kind: "lead", Type: "personal_agent", Name: "LiteLLM keys", Person: "omar@corp.test",
			Uses: []string{"mcp:status", "model:gpt-5-mini"}},
		"user/" + fake.SampleService: {Kind: "principal", Type: "service_account", Uses: []string{"mcp:status", "model:all-proxy-models"}},
		"team/" + fake.SampleSupportTeam: {Kind: "principal", Type: "application",
			Uses: []string{"mcp:github", "mcp:status", "mcp:tickets", "model:gpt-5"}, Tools: []string{"create_issue", "list_issues"}},
		"mcp": {Kind: "agent", Type: "mcp_server", Name: "LiteLLM at " + hostOf(s),
			Uses: []string{"mcp:github", "mcp:status", "mcp:tickets"}, Tools: []string{"create_issue", "list_issues"}},
	}
	for id, w := range want {
		if got := records[id]; !reflect.DeepEqual(got, w) {
			t.Errorf("%s:\n got %+v\nwant %+v", id, got, w)
		}
		delete(records, id)
	}
	if len(records) > 0 {
		t.Errorf("more records: %+v", records)
	}
	wantLimits := map[string]string{
		fake.SampleTriageAgent:           "/key/list",
		fake.SampleInvoiceAgent:          "/v1/agents",
		"user/" + fake.SampleOmar:        "/user/list",
		"user/" + fake.SampleService:     "/key/list",
		"team/" + fake.SampleSupportTeam: "/team/info",
	}
	if !reflect.DeepEqual(limits, wantLimits) {
		t.Errorf("limits = %v, want %v", limits, wantLimits)
	}
	for _, o := range r.Output.Observations {
		if o.Name == "Ticket triage" && !slices.Equal(o.Evidence["person_roles"].([]string), []string{"key-holder"}) {
			t.Errorf("roles = %v", o.Evidence["person_roles"])
		}
		if id := o.Attributes["principal_id"]; o.Kind == schema.KindPrincipal && id != strings.TrimPrefix(o.Keys[0], "platform:litellm:") {
			t.Errorf("principal_id = %v", id)
		}
		if o.Attributes["principal_type"] == "application" && o.Evidence["environment"] != hostOf(s)+"/support" {
			t.Errorf("the team's environment = %v", o.Evidence["environment"])
		}
	}
}

// Every request is a GET of a path the docs list, and none asks for a health check.
func TestSync_ReadsOnly(t *testing.T) {
	_, s := run(t, fake.Sample())
	allowed := []string{"/key/info", "/user/list", "/key/list", "/v2/team/list", "/team/info", "/v1/agents", "/v1/agents/" + fake.SampleTriageAgent,
		"/v1/agents/" + fake.SampleResearchAgent, "/v1/mcp/server"}
	seen := map[string]bool{}
	for _, r := range s.Requests() {
		path, query, _ := strings.Cut(strings.TrimPrefix(r, "GET "), "?")
		if !strings.HasPrefix(r, "GET ") || !slices.Contains(allowed, path) || strings.Contains(query, "health") {
			t.Errorf("request %s", r)
		}
		seen[path] = true
	}
	if len(seen) != len(allowed) {
		t.Errorf("paths = %v", seen)
	}
}

// Nothing planted in the gateway's records or errors, no key and no key's hash
// reaches an observation, a gap, a problem or the log, whatever each path answers.
func TestSync_KeepsNoSecret(t *testing.T) {
	secrets := []string{fake.Planted, strings.ToLower(fake.Planted), fake.SampleAPIKey, fake.Hash(fake.SampleAPIKey)}
	for _, k := range fake.Sample().Keys {
		secrets = append(secrets, k["token"].(string))
	}
	cases := []map[string]int{nil}
	for _, path := range []string{"/key/info", "/user/list", "/key/list", "/v2/team/list", "/team/info", "/v1/agents", "/v1/agents/" + fake.SampleTriageAgent, "/v1/mcp/server"} {
		for _, status := range []int{400, 401, 403, 404, 500} {
			cases = append(cases, map[string]int{path: status})
		}
	}
	cases = append(cases, map[string]int{"/key/list": 403, "/v1/agents": 500})
	for _, status := range cases {
		f := fake.Sample()
		f.Status = status
		s := fake.NewServer(f)
		var log bytes.Buffer
		r := runLogged(t, s.URL, f.APIKey, &log)
		s.Close()
		out, err := json.Marshal(r.Output)
		if err != nil {
			t.Fatal(err)
		}
		all := string(out) + log.String() + fmt.Sprintf("%+v %+v", r.Problem, r.Interactions.Endpoints())
		for _, secret := range secrets {
			if strings.Contains(all, secret) {
				t.Errorf("with %v, a secret got out (%.12s...)", status, secret)
			}
		}
	}
}

// A key that can change the gateway is refused, with the role to use instead.
func TestSync_RefusesAnAdminKey(t *testing.T) {
	master := fake.Sample()
	master.Self = nil
	admin := fake.Sample()
	admin.Users[1]["user_role"] = "proxy_admin"
	builtIn := fake.Sample()
	builtIn.Self["user_id"] = "default_user_id"
	builtIn.Status = map[string]int{"/user/list": 500}
	last := fake.Sample()
	last.Users = append(last.Users[2:], fake.User(fake.SampleViewer, fake.Row{"user_role": "proxy_admin"}))
	last.Edit = func(path string, page int, body map[string]any) {
		if path == "/user/list" && page > 1 {
			delete(body, "users")
		}
	}
	for name, f := range map[string]fake.Fixture{"master key": master, "an admin's key": admin, "the built-in admin's key": builtIn,
		"the key of an admin whom the listing never gets to": last} {
		r, s := run(t, f)
		if r.Output != nil || r.Problem == nil || r.Problem.Code != connector.CodeCredentialRefused || !strings.Contains(r.Problem.Message, "proxy_admin_viewer") {
			t.Errorf("%s: output %v, problem %v", name, r.Output, r.Problem)
		}
		// The master key has no record, so everyone is asked for to tell it from another service.
		if got := s.Requests(); len(got) > 2 && name != "master key" || slices.ContainsFunc(got, func(r string) bool { return strings.Contains(r, "/key/list") }) {
			t.Errorf("%s: it was used to read more: %v", name, got)
		}
	}
}

// The role of a key's user is still known when LiteLLM does not take the question for
// one user, and when it gives others whose id has that one in it.
func TestSync_FindsItsOwnUser(t *testing.T) {
	f := fake.Sample()
	f.Users = append([]fake.Row{fake.User("old-"+fake.SampleViewer, fake.Row{"user_role": "proxy_admin"})}, f.Users...)
	if r, _ := run(t, f); r.Status != connector.StatusUsed || len(gapsOf(r)) != 0 {
		t.Errorf("another user's id has this one in it: status %q, problem %v, gaps %v", r.Status, r.Problem, gapsOf(r))
	}
	for role, status := range map[string]string{"proxy_admin_viewer": connector.StatusUsed, "proxy_admin": connector.StatusFailed} {
		f = fake.Sample()
		f.Users[1]["user_role"] = role
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Has("user_ids") {
				w.WriteHeader(http.StatusUnprocessableEntity)
				return
			}
			fake.Handler(f).ServeHTTP(w, r)
		}))
		if r := runAt(t, s.URL, f.APIKey); r.Status != status {
			t.Errorf("a gateway that does not take the question, role %s: status %q, problem %v", role, r.Status, r.Problem)
		}
		s.Close()
	}
}

func TestSync_FailsWhenThereIsNothingToRead(t *testing.T) {
	if r := runAt(t, "", ""); r.Output != nil {
		t.Error("a pass with no key read something")
	}
	f := fake.Sample()
	s := fake.NewServer(f)
	defer s.Close()
	if r := runAt(t, s.URL, "sk-wrong"); r.Problem == nil || r.Problem.Code != connector.CodeCredentialRefused {
		t.Errorf("a wrong key: %v", r.Problem)
	}
	f.Status = map[string]int{"/key/list": 403, "/v1/agents": 404}
	if r, _ := run(t, f); r.Problem == nil || r.Problem.Code != connector.CodeMissingPermission {
		t.Errorf("neither keys nor agents: %v", r.Problem)
	}
	other := httptest.NewServer(http.NotFoundHandler())
	defer other.Close()
	if r := runAt(t, other.URL, "sk-1"); r.Problem == nil || !strings.Contains(r.Problem.Message, "no LiteLLM API") {
		t.Errorf("another service: %v", r.Problem)
	}
	page := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "<html>Sign in</html>") }))
	defer page.Close()
	if r := runAt(t, page.URL, "sk-1"); r.Problem == nil || r.Problem.Code != connector.CodeProviderError {
		t.Errorf("a web page: %v", r.Problem)
	}
}

// A path that is refused or missing is a named gap, and the rest still reads. No
// limit is counted from keys that may not be all of them.
func TestSync_NamesWhatItCouldNotRead(t *testing.T) {
	for _, c := range []struct {
		name   string
		status map[string]int
		gaps   []string
		limits int
		has    string // a record that is still there
	}{
		{"own record", map[string]int{"/key/info": 403}, []string{litellm.GapRole, litellm.GapServers}, 1, "user/" + fake.SampleDana},
		{"people", map[string]int{"/user/list": 403}, []string{litellm.GapPeople, litellm.GapRole, litellm.GapServers}, 1, fake.SampleTriageAgent},
		{"keys", map[string]int{"/key/list": 404}, []string{litellm.GapKeys}, 1, fake.SampleInvoiceAgent},
		{"team listing", map[string]int{"/v2/team/list": 404}, nil, 5, fake.SampleTriageAgent},
		{"one team", map[string]int{"/team/info": 403}, []string{litellm.GapTeams}, 5, fake.SampleTriageAgent},
		{"agents", map[string]int{"/v1/agents": 404}, []string{litellm.GapAgents}, 4, fake.SampleTriageAgent},
		{"one agent", map[string]int{"/v1/agents/" + fake.SampleTriageAgent: 500}, []string{litellm.GapAgents}, 5, fake.SampleTriageAgent},
		{"MCP servers", map[string]int{"/v1/mcp/server": 404}, []string{litellm.GapServers}, 5, fake.SampleTriageAgent},
	} {
		f := fake.Sample()
		f.Status = c.status
		r, s := run(t, f)
		records, limits := recordsOf(t, r, hostOf(s))
		gaps := gapsOf(r)
		for _, g := range c.gaps {
			if gaps[g] == "" {
				t.Errorf("%s: no gap %s", c.name, g)
			}
			delete(gaps, g)
		}
		if len(gaps) > 0 || len(c.gaps) > 0 && r.Status != connector.StatusPartial {
			t.Errorf("%s: more gaps %v, status %q", c.name, gaps, r.Status)
		}
		if len(limits) != c.limits {
			t.Errorf("%s: limits = %v, want %d", c.name, limits, c.limits)
		}
		if records[c.has].Kind == "" {
			t.Errorf("%s: no record of %s in %v", c.name, c.has, records)
		}
	}
}

// A list of tools on the MCP servers that were read is no limit while the team that
// may grant more was not.
func TestSync_NoLimitWhenATeamWasNotRead(t *testing.T) {
	for status, want := range map[int]string{0: "/v1/mcp/server", 403: "", 404: ""} {
		f := fake.Sample()
		f.Teams[0]["models"] = nil
		for _, server := range f.Servers {
			server["allowed_tools"] = []string{"get"}
		}
		f.Status = map[string]int{"/team/info": status}
		r, s := run(t, f)
		if _, limits := recordsOf(t, r, hostOf(s)); limits["team/"+fake.SampleSupportTeam] != want || (gapsOf(r)[litellm.GapTeams] == "") != (status == 0) {
			t.Errorf("the team answers %d: limit %q, want %q, gaps %v", status, limits["team/"+fake.SampleSupportTeam], want, gapsOf(r))
		}
	}
}

// A narrower role gets its own rows with a 200, so a short or empty listing is
// never "none".
func TestSync_AShortListingIsNotNone(t *testing.T) {
	f := fake.Sample()
	f.Users[1]["user_role"] = "internal_user"
	f.Keys, f.Granted, f.Servers = nil, nil, nil
	r, _ := run(t, f)
	if r.Status != connector.StatusPartial || gapsOf(r)[litellm.GapRole] != connector.CodeNotVisible || gapsOf(r)[litellm.GapServers] != connector.CodeNotVisible {
		t.Errorf("status %q, gaps %v", r.Status, gapsOf(r))
	}
	for _, narrow := range []fake.Row{
		{"team_id": fake.SampleDataTeam}, {"allowed_routes": []string{"management_routes"}},
		{"object_permission": fake.Permission(nil)}, {"user_id": fake.SampleService},
	} {
		f := fake.Sample()
		for k, v := range narrow {
			f.Self[k] = v
		}
		if r, _ := run(t, f); gapsOf(r)[litellm.GapServers] == "" {
			t.Errorf("a key with %v sees every MCP server?", narrow)
		}
	}
}

// Blocked, expired and signed-in keys are not access, and neither is a key of a
// blocked team. The agent a dead key names is still registered.
func TestSync_LeavesOutDeadKeys(t *testing.T) {
	for name, dead := range map[string]fake.Row{
		"blocked":         {"blocked": true},
		"expired":         {"expires": "2026-01-15T09:29:59Z"},
		"expired, local":  {"expires": "2026-01-15 09:29:59.123456"},
		"expired, offset": {"expires": "2026-01-15T10:29:59+01:00"},
	} {
		f := fake.Sample()
		// The agent's own rate is no limit either: the gateway takes no call of its own.
		f.Agents[0]["rpm_limit"] = 5
		for k, v := range dead {
			f.Keys[1][k], f.Keys[5][k] = v, v
		}
		r, s := run(t, f)
		records, limits := recordsOf(t, r, hostOf(s))
		if got := records[fake.SampleTriageAgent]; got.Name != "Ticket triage" || got.Uses != nil || got.Person != "" || limits[fake.SampleTriageAgent] != "" {
			t.Errorf("%s: the agent = %+v, limit %q", name, got, limits[fake.SampleTriageAgent])
		}
		if records["user/"+fake.SampleOmar].Kind != "" {
			t.Errorf("%s: a dead key made a record of its holder", name)
		}
	}
	f := fake.Sample()
	f.Keys[5]["expires"] = "2026-01-15T09:30:01Z"
	f.Teams[0]["blocked"] = true
	r, s := run(t, f)
	records, _ := recordsOf(t, r, hostOf(s))
	if records["user/"+fake.SampleOmar].Kind == "" {
		t.Error("a key with a second left is dead")
	}
	if records["team/"+fake.SampleSupportTeam].Kind != "" || records[fake.SampleTriageAgent].Uses != nil {
		t.Error("a blocked team's keys are access")
	}
}

// Listings that repeat a page, change their total or never end are read as far as
// they go and named as not whole.
func TestSync_OddPaging(t *testing.T) {
	first := map[string]any{}
	for name, c := range map[string]struct {
		edit func(path string, page int, body map[string]any)
		want string
	}{
		"repeats": {func(path string, page int, body map[string]any) {
			if path == "/key/list" && page == 1 {
				first["keys"] = body["keys"]
			} else if path == "/key/list" {
				body["keys"] = first["keys"]
			}
		}, connector.CodePartial},
		"ends early": {func(path string, page int, body map[string]any) {
			if path == "/key/list" && page > 2 {
				body["keys"] = []any{}
			}
		}, connector.CodePartial},
		"total shrinks": {func(path string, page int, body map[string]any) {
			if path == "/key/list" && page > 1 {
				body["total_count"] = 10
			}
		}, connector.CodePartial},
		"total grows": {func(path string, page int, body map[string]any) {
			if path == "/key/list" && page > 1 {
				body["total_count"] = 12
			}
		}, connector.CodePartial},
		"never ends": {func(path string, page int, body map[string]any) {
			if path == "/key/list" {
				body["keys"] = []any{fake.Key(fmt.Sprint("endless", page), fake.Row{"user_id": fake.SampleDana})}
				body["total_count"] = 1 << 30
			}
		}, connector.CodeLimitReached},
		"no total": {func(path string, page int, body map[string]any) { delete(body, "total_count"); delete(body, "total") }, ""},
	} {
		f := fake.Sample()
		f.Edit = c.edit
		r, s := run(t, f)
		_, limits := recordsOf(t, r, hostOf(s))
		if got := gapsOf(r)[litellm.GapKeys]; got != c.want {
			t.Errorf("%s: gap %q, want %q", name, got, c.want)
		}
		if c.want != "" && len(limits) != 1 {
			t.Errorf("%s: limits = %v from keys that are not all there", name, limits)
		}
	}
}

// One row that is not what LiteLLM documents costs that row, never the listing.
func TestSync_AnOddRowCostsItself(t *testing.T) {
	f := fake.Sample()
	f.Keys = append(f.Keys, fake.Key("odd", fake.Row{"models": "gpt-5"}))
	f.Users = append(f.Users, fake.User("", nil))
	f.Servers = append(f.Servers, fake.Row{"server_id": 7})
	f.Agents = append(f.Agents, fake.Row{"agent_id": "agt-odd", "agent_name": []int{1}})
	f.Granted = append(f.Granted, "agt-odd")
	r, s := run(t, f)
	records, _ := recordsOf(t, r, hostOf(s))
	for _, g := range []string{litellm.GapKeys, litellm.GapPeople, litellm.GapServers, litellm.GapAgents} {
		if gapsOf(r)[g] != connector.CodePartial {
			t.Errorf("gap %s = %q", g, gapsOf(r)[g])
		}
	}
	if len(records) != 8 {
		t.Errorf("records = %d, want the sample's 8", len(records))
	}
}

// A gateway served under a path is asked under that path, and its records carry it.
func TestSync_AGatewayUnderAPath(t *testing.T) {
	s := httptest.NewServer(http.StripPrefix("/llm", fake.Handler(fake.Sample())))
	defer s.Close()
	r := runAt(t, s.URL+"/llm/", fake.SampleAPIKey)
	records, _ := recordsOf(t, r, strings.TrimPrefix(s.URL, "http://")+"/llm")
	if r.Status != connector.StatusUsed || len(records) != 8 {
		t.Errorf("status %q, problem %v, %d records", r.Status, r.Problem, len(records))
	}
}

// A holder is a person when the gateway knows an address, on the row or as the id,
// and is never lost over an id that no report can hold.
func TestSync_Holders(t *testing.T) {
	f := fake.Sample()
	f.Users = append(f.Users,
		fake.User("Lee Park (contractor)", fake.Row{"user_email": "lee@corp.test"}),
		fake.User("Batch job (nightly)", nil))
	f.Keys = append(f.Keys,
		fake.Key("a", fake.Row{"user_id": "Lee Park (contractor)"}),
		fake.Key("b", fake.Row{"user_id": "Sam@corp.test"}),
		fake.Key("c", fake.Row{"user_id": "Batch job (nightly)"}),
		fake.Key("d", nil))
	r, s := run(t, f)
	records, _ := recordsOf(t, r, hostOf(s))
	if records["user/lee@corp.test"].Person != "lee@corp.test" || records["user/Sam@corp.test"].Person != "sam@corp.test" {
		t.Errorf("records = %+v", records)
	}
	gaps := gapsOf(r)
	if gaps[connector.GapValuesLeftOut] == "" || gaps[litellm.GapOtherKeys] == "" || r.Output.Unattributed != 1 {
		t.Errorf("gaps = %v, unattributed %d", gaps, r.Output.Unattributed)
	}

	// Two holders, or a key with none, leave the agent with nobody to name.
	for _, other := range []any{fake.SampleOmar, nil} {
		f := fake.Sample()
		f.Keys = append(f.Keys, fake.Key("e", fake.Row{"agent_id": fake.SampleTriageAgent, "user_id": other, "max_budget": 5}))
		r, s := run(t, f)
		if records, limits := recordsOf(t, r, hostOf(s)); records[fake.SampleTriageAgent].Person != "" || limits[fake.SampleTriageAgent] == "" {
			t.Errorf("a second holder %v: %+v, limit %q", other, records[fake.SampleTriageAgent], limits[fake.SampleTriageAgent])
		}
	}
	// One more key without a limit leaves the agent without one.
	f = fake.Sample()
	f.Keys = append(f.Keys, fake.Key("f", fake.Row{"agent_id": fake.SampleTriageAgent, "user_id": fake.SampleDana, "team_id": fake.SampleDataTeam}))
	r, s = run(t, f)
	if _, limits := recordsOf(t, r, hostOf(s)); limits[fake.SampleTriageAgent] != "" {
		t.Errorf("a key with no limit is held to %q", limits[fake.SampleTriageAgent])
	}
}

// An agent a key names is read by its id. One that is gone leaves its key to who
// holds it.
func TestSync_AgentsThatKeysName(t *testing.T) {
	f := fake.Sample()
	f.Agents = slices.DeleteFunc(f.Agents, func(a fake.Row) bool { return a["agent_id"] == fake.SampleTriageAgent })
	f.Agents[0]["enabled"], f.Agents[0]["agent_name"] = false, "{odd}"
	r, s := run(t, f)
	records, _ := recordsOf(t, r, hostOf(s))
	if _, there := records[fake.SampleTriageAgent]; there || !slices.Contains(records["user/"+fake.SampleDana].Uses, "mcp:github") {
		t.Errorf("a deleted agent: %+v", records)
	}
	if got := records[fake.SampleResearchAgent]; got.Status != "disabled" || got.Name != "LiteLLM agent "+fake.SampleResearchAgent {
		t.Errorf("a disabled agent = %+v", got)
	}

	// LiteLLM takes no call from an agent with an identity of its own that is turned
	// off. Another agent's key works all the same.
	f = fake.Sample()
	f.Agents[1]["enabled"], f.Agents[2]["enabled"] = false, false
	r, s = run(t, f)
	records, limits := recordsOf(t, r, hostOf(s))
	if got := records[fake.SampleInvoiceAgent]; got.Status != "disabled" || got.Uses != nil || got.Tools != nil || limits[fake.SampleInvoiceAgent] != "" {
		t.Errorf("a managed agent that is turned off = %+v, limit %q", got, limits[fake.SampleInvoiceAgent])
	}
	if got := records[fake.SampleResearchAgent]; got.Status != "disabled" || got.Uses == nil {
		t.Errorf("another agent that is turned off = %+v", got)
	}

	f = fake.Sample()
	f.Keys = append(f.Keys, fake.Key("path", fake.Row{"agent_id": "../../user/info", "user_id": fake.SampleDana}))
	r, s = run(t, f)
	if gapsOf(r)[litellm.GapAgents] == "" || slices.ContainsFunc(s.Requests(), func(r string) bool { return strings.Contains(r, "user/info") }) {
		t.Errorf("an id with a path: gaps %v", gapsOf(r))
	}
}

// Many tools and names no report can hold are counted as left out, and access that
// comes through a group is named.
func TestSync_LargeAndOddValues(t *testing.T) {
	var tools []string
	for i := range 300 {
		tools = append(tools, fmt.Sprintf("tool %03d", i))
	}
	f := fake.Sample()
	f.Servers[0]["allowed_tools"] = tools
	f.Servers[1]["server_name"] = "ticket desk"
	f.Keys[2]["access_group_ids"] = []string{"grp-1"}
	r, s := run(t, f)
	records, _ := recordsOf(t, r, hostOf(s))
	if got := records[fake.SampleTriageAgent].Tools; len(got) != 200 {
		t.Errorf("tools = %d", len(got))
	}
	if !slices.Contains(records["mcp"].Uses, "mcp:"+fake.SampleTickets) {
		t.Errorf("a server with an odd name is not named by its id: %v", records["mcp"].Uses)
	}
	if gaps := gapsOf(r); gaps[connector.GapValuesLeftOut] == "" || gaps[litellm.GapAccessGroups] != connector.CodeNotVisible {
		t.Errorf("gaps = %v", gaps)
	}
}
