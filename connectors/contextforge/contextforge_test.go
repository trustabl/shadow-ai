package contextforge_test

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
	"github.com/trustabl/shadow-ai/connectors/contextforge"
	fake "github.com/trustabl/shadow-ai/connectors/contextforge/contextforgetest"
	"github.com/trustabl/shadow-ai/schema"
)

const (
	pathSelf      = "/v1/auth/email/me"
	pathServers   = "/v1/servers"
	pathTools     = "/v1/tools"
	pathUpstreams = "/v1/gateways"
	pathAgents    = "/v1/a2a"
)

var paths = []string{pathSelf, pathServers, pathTools, pathUpstreams, pathAgents}

// run makes one pass over a fake gateway the way the command does.
func run(t *testing.T, f fake.Fixture) (connector.Result, *fake.Fake) {
	t.Helper()
	s := fake.NewServer(f)
	t.Cleanup(s.Close)
	return runAt(t, s.URL, f.Token), s
}

func runAt(t *testing.T, address, token string) connector.Result {
	t.Helper()
	return runLogged(t, address, token, io.Discard)
}

func runLogged(t *testing.T, address, token string, log io.Writer) connector.Result {
	t.Helper()
	runner := connector.Runner{Client: connectortest.Options(), Now: func() time.Time { return connectortest.Now },
		Log: slog.New(slog.NewJSONHandler(log, &slog.HandlerOptions{Level: slog.LevelDebug}))}
	results, err := runner.Run(context.Background(), []connector.Job{{Connector: contextforge.New(),
		Settings: map[string]string{"url": address}, Credential: map[string]string{"token": token}}})
	if err != nil {
		t.Fatal(err)
	}
	if results[0].Output != nil {
		connectortest.Check(t, contextforge.New().Info(), results[0].Output)
	}
	return results[0]
}

// record is what a test compares of one observation.
type record struct {
	Kind, Type, Name, Person, Status, Place string
	Tools, Uses                             []string
}

// recordsOf are the observations by the id after the gateway's name. The place is
// what follows the gateway's name in the environment. No observation is ever a
// control.
func recordsOf(t *testing.T, r connector.Result, instance string) map[string]record {
	t.Helper()
	if r.Output == nil {
		t.Fatalf("no output: %+v", r.Problem)
	}
	records := map[string]record{}
	for _, o := range r.Output.Observations {
		id, ok := strings.CutPrefix(o.Keys[0], "platform:contextforge:"+instance+"/")
		if _, twice := records[id]; !ok || twice || o.Kind == schema.KindControl {
			t.Fatalf("a wrong record %+v", o)
		}
		rec := record{Kind: o.Kind, Type: o.AgentType, Name: o.Name, Person: o.Person}
		if o.Kind == schema.KindPrincipal {
			rec.Type, _ = o.Attributes["principal_type"].(string)
			if o.Attributes["principal_id"] != instance+"/"+id {
				t.Errorf("principal_id = %v, want %s", o.Attributes["principal_id"], id)
			}
		}
		if roles, _ := o.Evidence["person_roles"].([]string); (o.Person != "") != slices.Equal(roles, []string{"owner"}) {
			t.Errorf("%s: person %q has the roles %v", id, o.Person, roles)
		}
		rec.Status, _ = o.Evidence["status"].(string)
		rec.Tools, _ = o.Evidence["tools"].([]string)
		rec.Uses, _ = o.Evidence["connectors"].([]string)
		place, _ := o.Evidence["environment"].(string)
		rec.Place = strings.TrimPrefix(strings.TrimPrefix(place, instance), "/")
		records[id] = rec
	}
	return records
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
	info := contextforge.New().Info()
	if err := connector.CheckInfo(info); err != nil {
		t.Fatal(err)
	}
	if info.Category != connector.CategoryGateway || info.Tested != (connector.Tested{Date: "2026-12-30", Tenant: connector.TenantSelfHosted}) || slices.Contains(info.Roles, connector.RoleControl) {
		t.Errorf("info = %+v", info)
	}
	for _, c := range []struct {
		address, token string
		good           bool
	}{
		{"https://gateway.corp.test", "eyJ.a.b", true}, {"https://gateway.corp.test/forge", "eyJ.a.b", true}, {"", "eyJ.a.b", false},
		{"gateway.corp.test", "eyJ.a.b", false}, {"https://dana:pw@gateway.corp.test", "eyJ.a.b", false}, {"https://gateway.corp.test", "two words", false},
	} {
		if _, why := connector.CheckSettings(info.Spec, map[string]string{"url": c.address}, map[string]string{"token": c.token}); (why == "") != c.good {
			t.Errorf("%q with %q: %q", c.address, c.token, why)
		}
	}
}

// The sample in full: each agent and virtual server with its owner and its team,
// what it reaches of what is turned on, the gateway itself, and the teams.
func TestSync_ReadsAGateway(t *testing.T) {
	for _, old := range []bool{false, true} {
		t.Run(fmt.Sprintf("1.0.5 %t", old), func(t *testing.T) { readsAGateway(t, old) })
	}
}

func readsAGateway(t *testing.T, old bool) {
	f := fake.Sample()
	f.Old = old
	r, s := run(t, f)
	if r.Status != connector.StatusUsed || len(r.Output.Gaps) != 0 {
		t.Fatalf("status %q, problem %v, gaps %v", r.Status, r.Problem, r.Output.Gaps)
	}
	records := recordsOf(t, r, hostOf(s))
	want := map[string]record{
		"a2a/" + fake.SampleTriageAgent:  {Kind: "agent", Type: "workload", Name: "Ticket triage", Person: "omar@corp.test", Place: "support"},
		"a2a/" + fake.SampleReportsAgent: {Kind: "agent", Type: "workload", Name: "Weekly reports", Person: "dana@corp.test", Place: "Data-Platform"},
		"a2a/" + fake.SampleOldAgent:     {Kind: "agent", Type: "workload", Name: "Old helper", Status: "disabled"},
		"server/" + fake.SampleEngineering: {Kind: "agent", Type: "mcp_server", Name: "Engineering", Person: "dana@corp.test", Place: "Data-Platform",
			Tools: []string{"github-create-issue", "github-list-pulls"}, Uses: []string{"mcp:github"}},
		"server/" + fake.SampleSupportDesk: {Kind: "agent", Type: "mcp_server", Name: "Support desk", Person: "omar@corp.test", Place: "support",
			Tools: []string{"a2a-ticket-triage", "tickets-find-ticket"}, Uses: []string{"a2a-agent:ticket-triage", "mcp:tickets"}},
		"server/" + fake.SampleSandbox: {Kind: "agent", Type: "mcp_server", Name: "Sandbox", Person: "dana@corp.test", Place: "Data-Platform", Status: "disabled",
			Tools: []string{"send-invoice"}, Uses: []string{"a2a-agent:weekly-reports"}},
		"mcp": {Kind: "agent", Type: "mcp_server", Name: "ContextForge at " + hostOf(s),
			Tools: []string{"a2a-ticket-triage", "github-create-issue", "github-list-pulls", "send-invoice", "tickets-find-ticket"},
			Uses:  []string{"a2a-agent:ticket-triage", "a2a-agent:weekly-reports", "mcp:github", "mcp:tickets"}},
		"team/" + fake.SamplePlatformTeam: {Kind: "principal", Type: "application", Place: "Data-Platform",
			Tools: []string{"github-create-issue", "github-list-pulls"}, Uses: []string{"a2a-agent:weekly-reports", "mcp:github"}},
		"team/" + fake.SampleSupportTeam: {Kind: "principal", Type: "application", Place: "support",
			Tools: []string{"a2a-ticket-triage", "send-invoice", "tickets-find-ticket"}, Uses: []string{"a2a-agent:ticket-triage", "mcp:tickets"}},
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
	// The old agent has no owner, and the report may say so. The gateway's own is not
	// something it names.
	if want := []string{"platform:contextforge:" + hostOf(s) + "/mcp"}; !slices.Equal(r.Output.OwnerNotRead, want) {
		t.Errorf("OwnerNotRead = %v, want %v", r.Output.OwnerNotRead, want)
	}
}

// Every request is a GET of a path the docs list, and asks for what is turned off too.
func TestSync_ReadsOnly(t *testing.T) {
	_, s := run(t, fake.Sample())
	seen := map[string]bool{}
	for _, r := range s.Requests() {
		path, query, _ := strings.Cut(strings.TrimPrefix(r, "GET "), "?")
		if !strings.HasPrefix(r, "GET ") || !slices.Contains(paths, path) {
			t.Errorf("request %s", r)
		}
		if path != pathSelf && (!strings.Contains(query, "include_inactive=true") || !strings.Contains(query, "limit=100")) {
			t.Errorf("request %s", r)
		}
		seen[path] = true
	}
	if len(seen) != len(paths) {
		t.Errorf("paths = %v", seen)
	}
}

// Nothing planted in the gateway's records or errors, and no token, reaches an
// observation, a gap, a problem or the log, whatever each path answers.
func TestSync_KeepsNoSecret(t *testing.T) {
	cases := []map[string]int{nil, {pathServers: 403, pathTools: 403, pathUpstreams: 403, pathAgents: 403}}
	for _, path := range paths {
		for _, status := range []int{400, 401, 403, 404, 500} {
			cases = append(cases, map[string]int{path: status})
		}
	}
	for _, status := range cases {
		f := fake.Sample()
		f.Status = status
		s := fake.NewServer(f)
		var log bytes.Buffer
		r := runLogged(t, s.URL, f.Token, &log)
		s.Close()
		out, err := json.Marshal(r.Output)
		if err != nil {
			t.Fatal(err)
		}
		all := string(out) + log.String() + fmt.Sprintf("%+v %+v", r.Problem, r.Interactions.Endpoints())
		for _, secret := range []string{fake.Planted, strings.ToLower(fake.Planted), fake.SampleToken, "203.0.113.7", "helpful server"} {
			if strings.Contains(all, secret) {
				t.Errorf("with %v, a secret got out (%.12s...)", status, secret)
			}
		}
	}
}

// An admin's token can change the gateway, so it is refused with the role to use
// instead, before anything is read with it.
func TestSync_RefusesAnAdminToken(t *testing.T) {
	f := fake.Sample()
	f.Self["is_admin"] = true
	r, s := run(t, f)
	if r.Output != nil || r.Problem == nil || r.Problem.Code != connector.CodeCredentialRefused || !strings.Contains(r.Problem.Message, "platform_viewer") {
		t.Errorf("output %v, problem %v", r.Output, r.Problem)
	}
	if got := s.Requests(); len(got) != 1 {
		t.Errorf("requests = %v", got)
	}
}

func TestSync_FailsWhenThereIsNothingToRead(t *testing.T) {
	if r := runAt(t, "", ""); r.Output != nil {
		t.Error("a pass with no token read something")
	}
	f := fake.Sample()
	s := fake.NewServer(f)
	defer s.Close()
	if r := runAt(t, s.URL, "wrong"); r.Problem == nil || r.Problem.Code != connector.CodeCredentialRefused {
		t.Errorf("a wrong token: %v", r.Problem)
	}
	f.Status = map[string]int{pathServers: 403, pathTools: 403, pathUpstreams: 403, pathAgents: 403}
	if r, _ := run(t, f); r.Problem == nil || r.Problem.Code != connector.CodeMissingPermission {
		t.Errorf("a token with no permission: %v", r.Problem)
	}
	delete(f.Status, pathAgents)
	f.Self = fake.Person("discover@corp.test", fake.Row{"features": fake.Row{"a2a": false}})
	if r, _ := run(t, f); r.Problem == nil || r.Problem.Code != connector.CodeMissingPermission {
		t.Errorf("a token with no permission and A2A turned off: %v", r.Problem)
	}
	// An older version, or another service, knows none of the paths.
	other := httptest.NewServer(http.NotFoundHandler())
	defer other.Close()
	if r := runAt(t, other.URL, "t"); r.Problem == nil || !strings.Contains(r.Problem.Message, "1.0.5 or later") {
		t.Errorf("another service: %v", r.Problem)
	}
	for name, body := range map[string]string{"a web page": "<html>Sign in</html>", "another API": `{"user": "dana"}`} {
		page := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, body) }))
		if r := runAt(t, page.URL, "t"); r.Problem == nil || r.Problem.Code != connector.CodeProviderError {
			t.Errorf("%s: %v", name, r.Problem)
		}
		page.Close()
	}
}

// A path that is refused or missing is a named gap, and the rest still reads.
func TestSync_NamesWhatItCouldNotRead(t *testing.T) {
	engineering, triage := "server/"+fake.SampleEngineering, "a2a/"+fake.SampleTriageAgent
	for _, c := range []struct {
		path   string
		status int
		gap    string
		reason string
		has    string // a record that is still there
	}{
		{pathSelf, 403, contextforge.GapRole, connector.CodeMissingPermission, engineering},
		{pathSelf, 404, contextforge.GapRole, connector.CodeProviderError, engineering},
		{pathServers, 403, contextforge.GapServers, connector.CodeMissingPermission, triage},
		{pathTools, 404, contextforge.GapTools, connector.CodeProviderError, engineering},
		{pathUpstreams, 500, contextforge.GapUpstreams, connector.CodeProviderError, engineering},
		{pathAgents, 403, contextforge.GapAgents, connector.CodeMissingPermission, engineering},
	} {
		f := fake.Sample()
		f.Status = map[string]int{c.path: c.status}
		r, s := run(t, f)
		if want := map[string]string{c.gap: c.reason}; !reflect.DeepEqual(gapsOf(r), want) || r.Status != connector.StatusPartial {
			t.Errorf("%s answers %d: status %q, gaps %v, want %v", c.path, c.status, r.Status, gapsOf(r), want)
		}
		if records := recordsOf(t, r, hostOf(s)); records[c.has].Kind == "" || records["mcp"].Kind == "" {
			t.Errorf("%s answers %d: no record of %s or of the gateway in %v", c.path, c.status, c.has, records)
		}
	}
	// With no list of tools, a virtual server keeps the names it offers. Which of them
	// are off, and where they lead, is not known.
	f := fake.Sample()
	f.Status = map[string]int{pathTools: 403}
	r, s := run(t, f)
	if got := recordsOf(t, r, hostOf(s))["server/"+fake.SampleEngineering]; len(got.Tools) != 3 || got.Uses != nil {
		t.Errorf("the virtual server = %+v", got)
	}
}

// A gateway with A2A turned off serves no agent and says so. A version that does not
// say is asked.
func TestSync_A2ATurnedOff(t *testing.T) {
	f := fake.Sample()
	f.Self["features"] = fake.Row{"a2a": false}
	r, s := run(t, f)
	if r.Status != connector.StatusUsed || len(gapsOf(r)) != 0 || slices.ContainsFunc(s.Requests(), func(r string) bool { return strings.Contains(r, pathAgents) }) {
		t.Errorf("status %q, gaps %v, requests %v", r.Status, gapsOf(r), s.Requests())
	}
	if got := recordsOf(t, r, hostOf(s))["server/"+fake.SampleSupportDesk]; !slices.Equal(got.Uses, []string{"mcp:tickets"}) {
		t.Errorf("a virtual server = %+v", got)
	}
	f = fake.Sample()
	delete(f.Self, "features")
	r, s = run(t, f)
	if records := recordsOf(t, r, hostOf(s)); r.Status != connector.StatusUsed || records["a2a/"+fake.SampleTriageAgent].Kind == "" {
		t.Errorf("status %q, %v", r.Status, records)
	}
}

// A token sees what it may see with a 200, so an empty gateway is never "none":
// every report names what a token hides.
func TestSync_AnEmptyGatewayIsNotNone(t *testing.T) {
	f := fake.Sample()
	f.Servers, f.Tools, f.Upstreams, f.Agents = nil, nil, nil, nil
	r, _ := run(t, f)
	if r.Status != connector.StatusUsed || len(r.Output.Observations) != 0 {
		t.Errorf("status %q, %v", r.Status, r.Output)
	}
	for _, gap := range []string{contextforge.GapHidden, contextforge.GapPeople, contextforge.GapLimits} {
		if !slices.Contains(contextforge.New().Info().Gaps, gap) {
			t.Errorf("the gap %s is not in every report", gap)
		}
	}
}

// A virtual server can offer a tool or an agent that the token does not show, and an
// MCP server can serve tools that nobody lists. Both are named.
func TestSync_WhatTheTokenDoesNotShow(t *testing.T) {
	f := fake.Sample()
	f.Tools = slices.DeleteFunc(f.Tools, func(row fake.Row) bool { return row["id"] == "tool-find-ticket" })
	r, s := run(t, f)
	if got := gapsOf(r); !reflect.DeepEqual(got, map[string]string{contextforge.GapTools: connector.CodeNotVisible}) {
		t.Errorf("a hidden tool: gaps %v", got)
	}
	if got := recordsOf(t, r, hostOf(s))["server/"+fake.SampleSupportDesk]; !slices.Contains(got.Tools, "tickets-find-ticket") || slices.Contains(got.Uses, "mcp:tickets") {
		t.Errorf("a hidden tool: %+v", got)
	}

	// The tool made of a hidden agent names it on every version. The list of a virtual
	// server names it on an old one only.
	for _, c := range []struct {
		agent     string
		old, want bool
	}{{fake.SampleTriageAgent, false, true}, {fake.SampleTriageAgent, true, true}, {fake.SampleReportsAgent, false, false}, {fake.SampleReportsAgent, true, true}} {
		f = fake.Sample()
		f.Old = c.old
		f.Agents = slices.DeleteFunc(f.Agents, func(row fake.Row) bool { return row["id"] == c.agent })
		if r, _ = run(t, f); (gapsOf(r)[contextforge.GapAgents] == connector.CodeNotVisible) != c.want {
			t.Errorf("%s hidden, 1.0.5 %t: gaps %v", c.agent, c.old, gapsOf(r))
		}
	}

	for _, on := range []bool{true, false} {
		f = fake.Sample()
		f.Upstreams[0]["gatewayMode"], f.Upstreams[0]["enabled"] = "direct_proxy", on
		if r, _ = run(t, f); (gapsOf(r)[contextforge.GapTools] == connector.CodeNotVisible) != on {
			t.Errorf("an MCP server in direct proxy mode, on %t: gaps %v", on, gapsOf(r))
		}
	}
}

// A listing that repeats, never ends, fails halfway or does not say whether it goes
// on is read as far as it goes and named as not whole.
func TestSync_OddPaging(t *testing.T) {
	for name, c := range map[string]struct {
		edit func(n int, body map[string]any)
		want string
	}{
		"the cursor leads back to the first page": {func(n int, body map[string]any) { body["nextCursor"] = "not a cursor" }, connector.CodePartial},
		"never ends": {func(n int, body map[string]any) {
			body["tools"], body["nextCursor"] = []any{fake.Tool(fmt.Sprint("endless-", n), "endless", nil)}, fmt.Sprint("next", n)
		}, connector.CodeLimitReached},
		"no word on the next page": {func(n int, body map[string]any) { delete(body, "nextCursor") }, connector.CodePartial},
		"an odd cursor":            {func(n int, body map[string]any) { body["nextCursor"] = 7 }, connector.CodePartial},
		"no rows field":            {func(n int, body map[string]any) { delete(body, "tools") }, connector.CodeProviderError},
		"null rows":                {func(n int, body map[string]any) { body["tools"] = nil }, connector.CodeProviderError},
		"an empty cursor": {func(n int, body map[string]any) {
			if body["nextCursor"] == nil {
				body["nextCursor"] = ""
			}
		}, ""},
	} {
		f := fake.Sample()
		f.Edit = func(path string, n int, body map[string]any) {
			if path == pathTools {
				c.edit(n, body)
			}
		}
		r, s := run(t, f)
		if got := gapsOf(r)[contextforge.GapTools]; got != c.want {
			t.Errorf("%s: gap %q, want %q", name, got, c.want)
		}
		if records := recordsOf(t, r, hostOf(s)); records["server/"+fake.SampleEngineering].Kind == "" {
			t.Errorf("%s: the virtual servers are lost: %v", name, records)
		}
	}
}

// One row that is not what ContextForge documents costs that row, never the listing.
func TestSync_AnOddRowCostsItself(t *testing.T) {
	f := fake.Sample()
	f.Servers = append(f.Servers, fake.Server("srv-odd", "Odd", nil, nil, fake.Row{"associatedTools": "github-create-issue"}))
	f.Tools = append(f.Tools, fake.Row{"id": 7})
	f.Upstreams = append(f.Upstreams, fake.Row{"name": "no id"})
	f.Agents = append(f.Agents, fake.Agent("a2a-odd", "Odd", "odd", fake.Row{"enabled": "yes"}))
	r, s := run(t, f)
	want := map[string]string{contextforge.GapServers: connector.CodePartial, contextforge.GapTools: connector.CodePartial,
		contextforge.GapUpstreams: connector.CodePartial, contextforge.GapAgents: connector.CodePartial}
	if !reflect.DeepEqual(gapsOf(r), want) {
		t.Errorf("gaps = %v", gapsOf(r))
	}
	if records := recordsOf(t, r, hostOf(s)); len(records) != 9 {
		t.Errorf("records = %d, want the sample's 9", len(records))
	}
	// Null lists and flags are nothing said, not an odd row.
	f = fake.Sample()
	for _, field := range []string{"associatedTools", "associatedToolIds", "associatedA2aAgents", "enabled"} {
		f.Servers[0][field] = nil
	}
	r, s = run(t, f)
	if got := recordsOf(t, r, hostOf(s))["server/"+fake.SampleEngineering]; len(gapsOf(r)) != 0 || got.Kind == "" || got.Status != "" || got.Tools != nil {
		t.Errorf("a virtual server with nulls = %+v, gaps %v", got, gapsOf(r))
	}
}

// Only a tool that ContextForge made of an agent leads to it. What an MCP server writes
// in its own tools' annotations is not believed, and an odd annotation costs nothing.
func TestSync_ToolsMadeOfAgents(t *testing.T) {
	for _, c := range []struct {
		name string
		tool fake.Row
		want bool
	}{
		{"made of the agent", fake.Row{"integrationType": "A2A", "annotations": fake.Row{"a2a_agent_id": fake.SampleReportsAgent}}, true},
		{"an MCP server's own word", fake.Row{"integrationType": "MCP", "annotations": fake.Row{"a2a_agent_id": fake.SampleReportsAgent}}, false},
		{"made of an agent that is off", fake.Row{"integrationType": "A2A", "annotations": fake.Row{"a2a_agent_id": fake.SampleOldAgent}}, false},
		{"an odd id", fake.Row{"integrationType": "A2A", "annotations": fake.Row{"a2a_agent_id": 7}}, false},
		{"odd annotations", fake.Row{"integrationType": "A2A", "annotations": "none"}, false},
		{"no annotations", fake.Row{"integrationType": "A2A", "annotations": nil}, false},
	} {
		f := fake.Sample()
		tool := fake.Tool("tool-x", "x", nil, c.tool)
		f.Tools = append(f.Tools, tool)
		f.Servers = append(f.Servers, fake.Server("srv-x", "X", []fake.Row{tool}, nil))
		r, s := run(t, f)
		got := recordsOf(t, r, hostOf(s))["server/srv-x"]
		if slices.Contains(got.Uses, "a2a-agent:weekly-reports") != c.want || !c.want && got.Uses != nil || !slices.Equal(got.Tools, []string{"x"}) || len(gapsOf(r)) != 0 {
			t.Errorf("%s: %+v, gaps %v", c.name, got, gapsOf(r))
		}
	}
}

// A gateway served under a path is asked under that path, and its records carry it.
func TestSync_AGatewayUnderAPath(t *testing.T) {
	s := httptest.NewServer(http.StripPrefix("/forge", fake.Handler(fake.Sample())))
	defer s.Close()
	r := runAt(t, s.URL+"/forge/", fake.SampleToken)
	if records := recordsOf(t, r, strings.TrimPrefix(s.URL, "http://")+"/forge"); r.Status != connector.StatusUsed || len(records) != 9 {
		t.Errorf("status %q, problem %v, %d records", r.Status, r.Problem, len(records))
	}
}

// Names, owners and teams the report cannot hold are left out and counted, and never
// cost the record. An owner that cannot be named is not "no owner".
func TestSync_OddNames(t *testing.T) {
	f := fake.Sample()
	f.Agents[0]["name"], f.Agents[0]["ownerEmail"] = "{odd}", "admin"
	f.Agents[1]["team"] = "データ"
	f.Agents[2]["id"] = "two words"
	var many []fake.Row
	for i := range 300 {
		many = append(many, fake.Tool(fmt.Sprintf("tool-%03d", i), fmt.Sprintf("tool %03d", i), nil))
	}
	f.Tools = append(f.Tools, many...)
	f.PageSize = 50
	f.Servers = append(f.Servers, fake.Server("srv-large", "Large", many, nil))
	r, s := run(t, f)
	records := recordsOf(t, r, hostOf(s))
	triage := "a2a/" + fake.SampleTriageAgent
	if got := records[triage]; got.Name != "ContextForge agent "+fake.SampleTriageAgent || got.Person != "" {
		t.Errorf("an odd name and owner: %+v", got)
	}
	if !slices.Contains(r.Output.OwnerNotRead, "platform:contextforge:"+hostOf(s)+"/"+triage) {
		t.Errorf("OwnerNotRead = %v", r.Output.OwnerNotRead)
	}
	if got := records["a2a/"+fake.SampleReportsAgent].Place; got != fake.SamplePlatformTeam {
		t.Errorf("a team with an odd name is at %q", got)
	}
	if got := records["server/srv-large"].Tools; len(got) != 200 {
		t.Errorf("a large virtual server has %d tools", len(got))
	}
	if want := map[string]string{connector.GapValuesLeftOut: connector.CodeValuesLeftOut}; !reflect.DeepEqual(gapsOf(r), want) || len(records) != 9 {
		t.Errorf("gaps %v, %d records", gapsOf(r), len(records))
	}
}
