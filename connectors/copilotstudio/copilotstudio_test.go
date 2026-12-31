package copilotstudio_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connector/connectortest"
	"github.com/trustabl/shadow-ai/connectors/copilotstudio"
	cst "github.com/trustabl/shadow-ai/connectors/copilotstudio/copilotstudiotest"
	"github.com/trustabl/shadow-ai/schema"
)

// inputFor is an input for the sample tenant on the fake: with the inventory
// when withInventory, with Dataverse when withDataverse.
func inputFor(s *cst.Server, withInventory, withDataverse bool) connector.Input {
	settings, cred := s.Settings(), s.Credential()
	if !withInventory {
		delete(cred, "refresh_token")
	}
	if !withDataverse {
		delete(settings, "dataverse")
		delete(cred, "client_secret")
	}
	in := connectortest.Input(settings, cred)
	in.Endpoints = s.Endpoints()
	return in
}

func sync(t *testing.T, in connector.Input) (*connector.Output, error) {
	t.Helper()
	return copilotstudio.New().Sync(context.Background(), in)
}

func collect(t *testing.T, in connector.Input) *connector.Output {
	t.Helper()
	out, err := sync(t, in)
	if err != nil {
		t.Fatalf("Sync: %v", err)
	}
	connectortest.Check(t, copilotstudio.New().Info(), out)
	return out
}

func byFingerprint(out *connector.Output) map[string]schema.Observation {
	m := map[string]schema.Observation{}
	for _, o := range out.Observations {
		m[o.Fingerprint] = o
	}
	return m
}

func fingerprint(env, bot string) string {
	return "platform:copilot-studio:" + strings.ToLower(env) + "/" + strings.ToLower(bot)
}

func gapReason(out *connector.Output, name string) string {
	for _, g := range out.Gaps {
		if g.Name == name {
			return g.Reason
		}
	}
	return ""
}

func gapNames(out *connector.Output) []string {
	var names []string
	for _, g := range out.Gaps {
		names = append(names, g.Name)
	}
	slices.Sort(names)
	return names
}

func equal(t *testing.T, what string, got any, want []string) {
	t.Helper()
	l, _ := got.([]string)
	if !slices.Equal(l, want) {
		t.Errorf("%s = %q, want %q", what, l, want)
	}
}

func problemOf(t *testing.T, err error) *connector.Problem {
	t.Helper()
	if err == nil {
		t.Fatal("no error")
	}
	return connector.ProblemOf(err)
}

func runner(s *cst.Server, log *bytes.Buffer) *connector.Runner {
	r := &connector.Runner{
		Client:    connectortest.Options(),
		Endpoints: s.Endpoints(),
		Now:       func() time.Time { return connectortest.Now },
	}
	if log != nil {
		r.Log = slog.New(slog.NewTextHandler(log, &slog.HandlerOptions{Level: slog.LevelDebug}))
	}
	return r
}

func TestInfo_IsValid(t *testing.T) {
	info := copilotstudio.New().Info()
	if err := connector.CheckInfo(info); err != nil {
		t.Fatal(err)
	}
	// It reads no owner, so it does not claim one.
	if !slices.Equal(info.Roles, []connector.Role{connector.RoleFound, connector.RoleAccess}) {
		t.Errorf("roles %v", info.Roles)
	}
}

// With both sources, the inventory's agents and Dataverse's drafts and classic
// chatbots are each one record, and every observation passes the schema.
func TestSync_BothSourcesListEveryAgentWithItsPlatformFingerprint(t *testing.T) {
	s := cst.NewServer(cst.Sample())
	defer s.Close()
	out := collect(t, inputFor(s, true, true))

	agents := byFingerprint(out)
	if len(agents) != 4 {
		t.Fatalf("%d agents, want 4", len(agents))
	}
	for _, want := range []struct{ env, bot, name string }{
		{cst.SampleProductionEnvironment, cst.SampleCustomerSupport, "Customer Support Agent"},
		{cst.SampleDefaultEnvironment, cst.SampleHRHelper, "HR helper"},
		{cst.SampleDefaultEnvironment, cst.SampleExpenseDraft, "Expense agent"},
		{cst.SampleDefaultEnvironment, cst.SampleClassicFAQ, "Benefits FAQ (classic)"},
	} {
		o, ok := agents[fingerprint(want.env, want.bot)]
		if !ok {
			t.Errorf("%s is missing", want.name)
			continue
		}
		if o.Name != want.name || o.Layer != 3 || o.AgentType != "builder_agent" || o.Source != "platform:copilot-studio" {
			t.Errorf("%s: %+v", want.name, o)
		}
		if o.Role != schema.RoleFound || o.Person != "" {
			t.Errorf("%s: role %q, person %q", want.name, o.Role, o.Person)
		}
		if !slices.Equal(o.Keys, []string{o.Fingerprint}) {
			t.Errorf("%s: keys %v", want.name, o.Keys)
		}
		if o.Evidence["agent_id"] != strings.ToLower(want.bot) || o.Evidence["environment"] != strings.ToLower(want.env) {
			t.Errorf("%s: evidence %v", want.name, o.Evidence)
		}
		if o.Connector != "" || o.SchemaVersion != "" || o.Collector != "" {
			t.Errorf("%s: the runner sets the connector and the version: %+v", want.name, o)
		}
	}
}

// The inventory's 20 minutes go on the pass, and classic chatbots and drafts are
// named as gaps whenever the inventory is the source, because it cannot see them
// in an environment read through no Dataverse.
func TestSync_NamesTheInventorysLagAndItsLimits(t *testing.T) {
	s := cst.NewServer(cst.Sample())
	defer s.Close()

	out := collect(t, inputFor(s, true, true))
	if out.Lag != 20*time.Minute {
		t.Errorf("lag %v", out.Lag)
	}
	if got := gapNames(out); !slices.Equal(got, []string{"environments-without-dataverse"}) {
		t.Errorf("gaps %v: the always-known ones are Info's, and the production environment has agents and no Dataverse read", got)
	}
	if r := gapReason(out, "environments-without-dataverse"); r != connector.CodeNotVisible {
		t.Errorf("reason %q", r)
	}
	info := copilotstudio.New().Info()
	if !slices.Equal(info.Gaps, []string{"classic-agents", "unpublished-changes"}) {
		t.Errorf("Info gaps %v", info.Gaps)
	}

	inventoryOnly := collect(t, inputFor(s, true, false))
	if len(inventoryOnly.Observations) != 2 {
		t.Errorf("%d agents: the inventory sees neither the draft nor the classic chatbot", len(inventoryOnly.Observations))
	}
	if gapReason(inventoryOnly, "environments-without-dataverse") == "" {
		t.Errorf("gaps %v", inventoryOnly.Gaps)
	}

	dataverseOnly := collect(t, inputFor(s, false, true))
	if dataverseOnly.Lag != 0 {
		t.Errorf("Dataverse is read live, lag %v", dataverseOnly.Lag)
	}
	if got := gapNames(dataverseOnly); !slices.Equal(got, []string{"unlisted-environments"}) {
		t.Errorf("gaps %v", got)
	}
	if len(dataverseOnly.Observations) != 3 {
		t.Errorf("%d agents, want the configured environment's 3", len(dataverseOnly.Observations))
	}
}

// Dataverse's only environment is not listed by the inventory: that is a pass
// with a named gap, so its status is partial.
func TestSync_DataverseOnlyNamesUnlistedEnvironments(t *testing.T) {
	s := cst.NewServer(cst.Sample())
	defer s.Close()
	in := inputFor(s, false, true)
	results, err := runner(s, nil).Run(context.Background(), []connector.Job{{
		Connector: copilotstudio.New(), Settings: in.Settings, Credential: in.Credential,
	}})
	if err != nil {
		t.Fatal(err)
	}
	res := results[0]
	if res.Status != connector.StatusPartial || res.Problem != nil {
		t.Fatalf("status %q, problem %+v", res.Status, res.Problem)
	}
	if !slices.Contains(res.Gaps, connector.Gap{Name: "unlisted-environments", Reason: connector.CodeNotVisible}) {
		t.Errorf("gaps %v", res.Gaps)
	}
	if len(res.Output.Observations) != 3 {
		t.Errorf("%d agents", len(res.Output.Observations))
	}
}

// Dataverse's tools replace the inventory's operation ids with the names the
// planner sees, every kind of tool counts, knowledge is its kind and host with
// no path, and a component whose YAML is broken costs nothing but itself.
func TestSync_ReadsToolsConnectorsAndKnowledge(t *testing.T) {
	s := cst.NewServer(cst.Sample())
	defer s.Close()
	agents := byFingerprint(collect(t, inputFor(s, true, true)))

	hr := agents[fingerprint(cst.SampleDefaultEnvironment, cst.SampleHRHelper)].Evidence
	equal(t, "hr tools", hr["tools"], []string{"GitHub", "Send an email (V2)"})
	equal(t, "hr connectors", hr["connectors"], []string{"shared_github-mcp", "shared_office365"})
	equal(t, "hr knowledge", hr["knowledge"], []string{"files", "public-site:benefits.acme.corp.test", "sharepoint:acme.sharepoint.com"})

	support := agents[fingerprint(cst.SampleProductionEnvironment, cst.SampleCustomerSupport)].Evidence
	equal(t, "support tools", support["tools"], []string{"shared_excelonlinebusiness/RunScriptProd", "shared_office365/SendEmailV2"})
	equal(t, "support connectors", support["connectors"], []string{"shared_excelonlinebusiness", "shared_office365"})
	equal(t, "support knowledge", support["knowledge"], []string{"web-search"})

	draft := agents[fingerprint(cst.SampleDefaultEnvironment, cst.SampleExpenseDraft)].Evidence
	equal(t, "draft tools", draft["tools"], []string{"Submit expense"})
	if _, has := draft["knowledge"]; has {
		t.Error("an empty list is left out")
	}

	for _, o := range agents {
		doc, err := json.Marshal(o.Evidence)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(doc), "/sites/HR") || strings.Contains(string(doc), "You answer questions") {
			t.Errorf("a path or the instructions reached the evidence: %s", doc)
		}
	}
}

// Components that are not the YAML subset (anchors, tags, tabs, deep nesting,
// a list at the top) cost nothing but themselves, and never panic.
func TestSync_MalformedComponentsAreUnread(t *testing.T) {
	f := cst.Sample()
	env := f.Environments[cst.SampleDefaultEnvironment]
	bad := []string{
		"kind: &a TaskDialog\nmodelDisplayName: Anchored\n",
		"kind: !!str TaskDialog\nmodelDisplayName: Tagged\n",
		"kind: TaskDialog\naction:\n\tkind: Tabbed\n",
		"- kind: TaskDialog\n- modelDisplayName: AList\n",
		strings.Repeat("a:\n", 1) + strings.Repeat(" ", 2) + "b: " + strings.Repeat("[", 200) + strings.Repeat("]", 200) + "\n",
		"kind: TaskDialog\nmodelDisplayName: One\n---\nkind: TaskDialog\nmodelDisplayName: Two\n",
	}
	for i, content := range bad {
		env.Components = append(env.Components, map[string]any{
			"botcomponentid": "c0000002-0000-4000-8000-00000000000" + string(rune('0'+i)), "_parentbotid_value": cst.SampleHRHelper,
			"componenttype": 9, "name": "Bad " + string(rune('0'+i)), "schemaname": "cr5e3_hrHelper.action.Bad", "content": content,
		})
	}
	f.Environments[cst.SampleDefaultEnvironment] = env
	s := cst.NewServer(f)
	defer s.Close()
	out := collect(t, inputFor(s, true, true))
	hr := byFingerprint(out)[fingerprint(cst.SampleDefaultEnvironment, cst.SampleHRHelper)].Evidence
	// The email tool is listed once, by the name Dataverse has for it.
	equal(t, "hr tools", hr["tools"], []string{"GitHub", "Send an email (V2)"})
	if gapReason(out, "components-unreadable") != connector.CodePartial {
		t.Errorf("gaps %v", out.Gaps)
	}
}

// Every component of a healthy tenant is read, so no gap names components.
func TestSync_ReadableComponentsRaiseNoGap(t *testing.T) {
	s := cst.NewServer(cst.Sample())
	defer s.Close()
	out := collect(t, inputFor(s, true, true))
	if gapReason(out, "components-unreadable") != "" {
		t.Errorf("gaps %v", out.Gaps)
	}
}

// The inventory names a connector's tool by its operation, and Dataverse by its
// name. One tool is listed once. An operation no part stands for stays when a
// topic uses it, and else only while a part of the agent could not be read.
func TestSync_KeepsTheOperationsDataverseDoesNotName(t *testing.T) {
	op := func(id, usedAs string) map[string]any {
		return map[string]any{"operationId": id, "usedAs": usedAs, "isEnabled": true}
	}
	for _, tc := range []struct {
		name    string
		content string // of one more component
		want    []string
	}{
		{"all read", "kind: AdaptiveDialog\n", []string{"GitHub", "Send an email (V2)", "shared_office365/FlagEmail"}},
		{"a part unread", "kind: &a TaskDialog\n", []string{"GitHub", "Send an email (V2)", "shared_office365/DeleteEmail", "shared_office365/FlagEmail"}},
	} {
		f := cst.Sample()
		f.Agents[1]["properties"].(map[string]any)["powerPlatformConnectors"] = []any{
			map[string]any{"connectorId": "shared_office365", "operations": []any{
				op("SendEmailV2", "Tool"), op("sendemailv2", "Topic Tool"), op("FlagEmail", "Topic Tool"), op("DeleteEmail", "Tool"),
			}},
			map[string]any{"connectorId": "shared_github-mcp", "operations": []any{op("mcp_GitHub", "Tool")}},
		}
		env := f.Environments[cst.SampleDefaultEnvironment]
		env.Components = append(env.Components, map[string]any{
			"botcomponentid": "c0000002-0000-4000-8000-000000000001", "_parentbotid_value": cst.SampleHRHelper, "componenttype": 9, "name": "More", "content": tc.content,
		})
		f.Environments[cst.SampleDefaultEnvironment] = env
		s := cst.NewServer(f)
		hr := byFingerprint(collect(t, inputFor(s, true, true)))[fingerprint(cst.SampleDefaultEnvironment, cst.SampleHRHelper)].Evidence
		s.Close()
		equal(t, tc.name, hr["tools"], tc.want)
	}
}

// A tool or source with no usable name is unreadable, and a kind the connector
// does not read is not.
func TestSync_NamelessToolsAreUnreadableAndOtherKindsAreNot(t *testing.T) {
	for name, tc := range map[string]struct {
		content string
		gap     bool
	}{
		"nameless tool":      {"kind: TaskDialog\n", true},
		"nameless agent":     {"kind: AgentDialog\n", true},
		"nameless knowledge": {"kind: KnowledgeSourceConfiguration\nsource: {}\n", true},
		"topic":              {"kind: AdaptiveDialog\n", false},
		"empty":              {"", false},
	} {
		f := cst.Sample()
		env := f.Environments[cst.SampleDefaultEnvironment]
		env.Components = append(env.Components, map[string]any{
			"botcomponentid": "c0000002-0000-4000-8000-000000000099", "_parentbotid_value": cst.SampleHRHelper,
			"componenttype": 9, "name": "", "schemaname": "", "content": tc.content,
		})
		f.Environments[cst.SampleDefaultEnvironment] = env
		s := cst.NewServer(f)
		out := collect(t, inputFor(s, true, true))
		s.Close()
		if got := gapReason(out, "components-unreadable") != ""; got != tc.gap {
			t.Errorf("%s: gap %v, want %v (gaps %v)", name, got, tc.gap, out.Gaps)
		}
	}
}

// repeating serves the fake, but answers a request that match picks with a
// page whose next link (or skip token) is the page itself.
func repeating(inner http.Handler, match func(*http.Request) bool, body func(*http.Request) string) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if match(r) {
			_, _ = w.Write([]byte(body(r)))
			return
		}
		inner.ServeHTTP(w, r)
	}))
}

// A Dataverse that repeats its next link is stopped on the repeat, as the page
// cap stops it: the environment is a gap, not 2000 requests.
func TestSync_ARepeatedDataverseNextLinkStops(t *testing.T) {
	var hits int
	srv := repeating(cst.Handler(cst.Sample()),
		func(r *http.Request) bool { return strings.HasSuffix(r.URL.Path, "/botcomponents") },
		func(r *http.Request) string {
			hits++
			return `{"value":[],"@odata.nextLink":"http://` + r.Host + r.URL.RequestURI() + `"}`
		})
	defer srv.Close()
	fake := cst.NewServer(cst.Sample())
	defer fake.Close()
	in := inputFor(fake, true, true)
	in.Settings["dataverse"] = cst.SampleDefaultEnvironment + "=" + srv.URL + "/dv/" + cst.SampleDefaultEnvironment
	in.Endpoints = map[string]string{"login": srv.URL, "inventory": srv.URL}
	out := collect(t, in)
	if gapReason(out, "dataverse-unreadable") != connector.CodeProviderError {
		t.Errorf("gaps %v", out.Gaps)
	}
	if hits > 3 {
		t.Errorf("%d requests for a repeated link", hits)
	}
}

// An inventory that repeats its skip token is stopped on the repeat.
func TestSync_ARepeatedInventorySkipTokenStops(t *testing.T) {
	var hits int
	srv := repeating(cst.Handler(cst.Sample()),
		func(r *http.Request) bool { return r.URL.Path == "/resourcequery/resources/query" },
		func(r *http.Request) string {
			hits++
			return `{"data":[],"skipToken":"same"}`
		})
	defer srv.Close()
	fake := cst.NewServer(cst.Sample())
	defer fake.Close()
	in := inputFor(fake, true, false)
	in.Endpoints = map[string]string{"login": srv.URL, "inventory": srv.URL}
	_, err := sync(t, in)
	if p := problemOf(t, err); p.Code != connector.CodeProviderError {
		t.Errorf("problem %+v", p)
	}
	if hits > 3 {
		t.Errorf("%d requests for a repeated token", hits)
	}
}

// A refused inventory beside readable Dataverse environments is a gap, and the
// pass goes on to read Dataverse.
func TestSync_ARefusedInventoryIsAGapWhenDataverseReads(t *testing.T) {
	s := cst.NewServer(cst.Sample())
	defer s.Close()
	in := inputFor(s, true, true)
	in.Credential["refresh_token"] = "not-the-grant"
	out := collect(t, in)
	if gapReason(out, "inventory-unread") != connector.CodeCredentialRefused {
		t.Errorf("gaps %v", out.Gaps)
	}
	if len(out.Observations) != 3 {
		t.Errorf("%d agents, want Dataverse's 3", len(out.Observations))
	}
	if out.Lag != 0 {
		t.Errorf("lag %v without an inventory read", out.Lag)
	}
}

// A refused inventory and an unreadable Dataverse read nothing: the pass fails
// with the inventory's error.
func TestSync_RefusedInventoryAndDataverseFails(t *testing.T) {
	s := cst.NewServer(cst.Sample())
	defer s.Close()
	in := inputFor(s, true, true)
	in.Credential["refresh_token"] = "not-the-grant"
	in.Settings["dataverse"] = "a=" + s.DataverseURL("no-such-environment")
	_, err := sync(t, in)
	if p := problemOf(t, err); p.Code != connector.CodeCredentialRefused {
		t.Errorf("problem %+v", p)
	}
}

// Dataverse items with no client secret are not read, and the pass says so.
func TestSync_DataverseItemsWithoutASecretAreAGap(t *testing.T) {
	s := cst.NewServer(cst.Sample())
	defer s.Close()
	in := inputFor(s, true, true)
	delete(in.Credential, "client_secret")
	out := collect(t, in)
	if gapReason(out, "environments-without-dataverse") != connector.CodeNotVisible {
		t.Errorf("gaps %v", out.Gaps)
	}
}

// Reading the tenant again finds the same content.
func TestSync_ARepeatIsTheSameContent(t *testing.T) {
	s := cst.NewServer(cst.Sample())
	defer s.Close()
	first := collect(t, inputFor(s, true, true))
	in := inputFor(s, true, true)
	in.Now = in.Now.Add(time.Hour)
	second, err := sync(t, in)
	if err != nil {
		t.Fatal(err)
	}
	if len(first.Observations) != len(second.Observations) {
		t.Fatalf("%d then %d", len(first.Observations), len(second.Observations))
	}
	for i := range first.Observations {
		a, b := first.Observations[i], second.Observations[i]
		a.ObservedAt, b.ObservedAt = "", ""
		if !reflect.DeepEqual(a, b) {
			t.Errorf("observation %d moved: %+v then %+v", i, a, b)
		}
	}
}

// The inventory takes only a delegated token; the connector holds a refresh
// token and uses the newest one Entra hands back. With a token that lives under
// two minutes every request asks for a new one, so the second asks with what
// the first got, the only one the strict fake still takes. The pages of both
// APIs are followed.
func TestSync_RotatesTheRefreshTokenAndFollowsPages(t *testing.T) {
	fixture := cst.Sample()
	fixture.PageSize = 1
	fixture.StrictRefresh = true
	fixture.TokenSeconds = 60
	s := cst.NewServer(fixture)
	defer s.Close()
	out := collect(t, inputFor(s, true, true))
	if len(out.Observations) != 4 {
		t.Fatalf("%d agents", len(out.Observations))
	}
	if s.Requests["/resourcequery/resources/query"] != 2 {
		t.Errorf("inventory requests %d, want 2 pages", s.Requests["/resourcequery/resources/query"])
	}
	if got := s.Requests["/"+cst.SampleTenant+"/oauth2/v2.0/token"]; got < 4 {
		t.Errorf("token requests %d", got)
	}
	want := []any{map[string]any{"$type": "where", "FieldName": "type", "Operator": "==", "Values": []any{"'microsoft.copilotstudio/agents'"}}}
	if !reflect.DeepEqual(s.LastInventoryBody["Clauses"], want) {
		t.Errorf("clauses %v", s.LastInventoryBody["Clauses"])
	}
}

// With a token that lasts, one pass asks once for a delegated token and once for
// the app's.
func TestSync_KeepsATokenWhileItLasts(t *testing.T) {
	fixture := cst.Sample()
	fixture.PageSize = 1
	s := cst.NewServer(fixture)
	defer s.Close()
	collect(t, inputFor(s, true, true))
	if got := s.Requests["/"+cst.SampleTenant+"/oauth2/v2.0/token"]; got != 2 {
		t.Errorf("token requests %d, want one delegated and one app token", got)
	}
}

// The rotated refresh token is for the pass only: not in the output, the
// cursor, the log, or the credential the pass was given.
func TestSync_TheRotatedRefreshTokenStaysInThePass(t *testing.T) {
	fixture := cst.Sample()
	fixture.PageSize = 1
	fixture.TokenSeconds = 60
	s := cst.NewServer(fixture)
	defer s.Close()
	var log bytes.Buffer
	in := inputFor(s, true, true)
	in.Log = slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug}))
	out := collect(t, in)
	if out.Cursor != "" {
		t.Errorf("cursor %q", out.Cursor)
	}
	if in.Credential["refresh_token"] != cst.SampleRefreshToken {
		t.Errorf("the credential map was rewritten: %q", in.Credential["refresh_token"])
	}
	doc, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	for _, leaked := range []string{"refresh-1", "refresh-2", "refresh-3", "delegated-", "app-"} {
		if strings.Contains(string(doc), leaked) || strings.Contains(log.String(), leaked) {
			t.Errorf("%q reached the output or the log", leaked)
		}
	}
	if strings.Contains(log.String(), cst.SampleClientSecret) || strings.Contains(log.String(), cst.SampleRefreshToken) {
		t.Error("a credential reached the log")
	}
}

// A grant Entra refuses fails the read; the problem says which call failed and
// why in Entra's own code, and nothing else Entra sent back or the connector
// sent.
func TestSync_ARefusedGrantFailsTheReadWithoutEchoing(t *testing.T) {
	s := cst.NewServer(cst.Sample())
	defer s.Close()
	in := inputFor(s, true, false)
	in.Credential["refresh_token"] = "not-the-grant"
	_, err := sync(t, in)
	p := problemOf(t, err)
	if p.Code != connector.CodeCredentialRefused {
		t.Fatalf("code %q", p.Code)
	}
	if !strings.Contains(p.Message, "invalid_grant") {
		t.Errorf("message %q", p.Message)
	}
	for _, leaked := range []string{"AADSTS", "not-the-grant", cst.SampleClientSecret} {
		if strings.Contains(p.Message, leaked) {
			t.Errorf("%q in %q", leaked, p.Message)
		}
	}
}

// An environment whose Dataverse cannot be read is a gap, not a failed pass:
// the tenant's other agents are still reported.
func TestSync_AnUnreadableEnvironmentIsAGap(t *testing.T) {
	s := cst.NewServer(cst.Sample())
	defer s.Close()
	in := inputFor(s, true, true)
	in.Settings["dataverse"] += "," + cst.SampleProductionEnvironment + "=" + s.DataverseURL("no-such-environment")
	out := collect(t, in)
	if gapReason(out, "dataverse-unreadable") != connector.CodeProviderError {
		t.Errorf("gaps %v", out.Gaps)
	}
	agents := byFingerprint(out)
	if len(agents) != 3 {
		t.Errorf("%d agents, want the readable environment's 3", len(agents))
	}
	if _, reported := agents[fingerprint(cst.SampleProductionEnvironment, cst.SampleCustomerSupport)]; reported {
		t.Error("an unreadable environment's agents sit this pass out rather than swap their tools' names for operation ids")
	}

	in = inputFor(s, false, true)
	in.Settings["dataverse"] = "a=" + s.DataverseURL("no-such-environment")
	if _, err := sync(t, in); err == nil {
		t.Error("a pass that read nothing has failed")
	}
}

// A next-page link to another host is not followed, so a token never leaves the
// environment's host.
func TestSync_NeverFollowsANextLinkToAnotherHost(t *testing.T) {
	stranger := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("a request reached another host, with Authorization %q", r.Header.Get("Authorization"))
	}))
	defer stranger.Close()
	evil := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/oauth2/v2.0/token") {
			_, _ = w.Write([]byte(`{"access_token":"app-1","expires_in":3600}`))
			return
		}
		_, _ = w.Write([]byte(`{"value":[],"@odata.nextLink":"` + stranger.URL + `/api/data/v9.2/bots?page=2"}`))
	}))
	defer evil.Close()
	in := connectortest.Input(
		map[string]string{"tenant_id": "t", "client_id": "c", "dataverse": "env=" + evil.URL},
		map[string]string{"client_secret": "s"})
	in.Endpoints = map[string]string{"login": evil.URL}
	_, err := sync(t, in)
	p := problemOf(t, err)
	if !strings.Contains(p.Message, "not on the environment's host") {
		t.Errorf("message %q", p.Message)
	}
}

// A real platform is https: a plain URL is refused unless the client sends plain
// HTTP, as a test's does, and the problem names no secret.
func TestSync_RefusesPlainHTTPAndIncompleteSettings(t *testing.T) {
	in := connectortest.Input(
		map[string]string{"tenant_id": "t", "client_id": "c"},
		map[string]string{"refresh_token": "secret-refresh"})
	in.Client = connector.NewClient(connector.ClientOptions{})
	in.Endpoints = map[string]string{"inventory": "http://inventory.corp.test"}
	_, err := sync(t, in)
	p := problemOf(t, err)
	if p.Code != connector.CodeNotConnected || strings.Contains(p.Message, "secret-refresh") {
		t.Errorf("problem %+v", p)
	}

	in = connectortest.Input(
		map[string]string{"tenant_id": "t", "client_id": "c", "dataverse": "env=http://dv.corp.test"},
		map[string]string{"client_secret": "secret-value"})
	in.Client = connector.NewClient(connector.ClientOptions{})
	_, err = sync(t, in)
	if p := problemOf(t, err); p.Code != connector.CodeNotConnected || strings.Contains(p.Message, "dv.corp.test") {
		t.Errorf("problem %+v", p)
	}

	for name, in := range map[string]connector.Input{
		"no tenant": connectortest.Input(map[string]string{"client_id": "c"}, map[string]string{"refresh_token": "r"}),
		"a secret and no environment": connectortest.Input(
			map[string]string{"tenant_id": "t", "client_id": "c"}, map[string]string{"client_secret": "s"}),
	} {
		_, err := sync(t, in)
		if p := problemOf(t, err); p.Code != connector.CodeNotConnected {
			t.Errorf("%s: %+v", name, p)
		}
	}
}

// An item of the dataverse setting with no = is refused by the spec, and the
// runner reports the job as not connected.
func TestSync_RefusesADataverseItemWithoutEquals(t *testing.T) {
	spec := copilotstudio.New().Info().Spec
	for _, item := range []string{
		"no-equals-here", "=https://dv.corp.test", "env=", "env=ftp://dv.corp.test", "env=https://u:p@dv.corp.test", "env=https://dv.corp.test?x=1",
	} {
		settings := map[string]string{"tenant_id": "t", "client_id": "c", "dataverse": item}
		if f, why := connector.CheckSettings(spec, settings, nil); f != "settings.dataverse" || why == "" {
			t.Errorf("%q: field %q, reason %q", item, f, why)
		}
	}
	good := map[string]string{"tenant_id": "t", "client_id": "c", "dataverse": "a=https://dv.corp.test, b=https://dv2.corp.test/"}
	if f, why := connector.CheckSettings(spec, good, map[string]string{"client_secret": "s"}); f != "" {
		t.Errorf("%s %s", f, why)
	}

	s := cst.NewServer(cst.Sample())
	defer s.Close()
	in := inputFor(s, true, true)
	in.Settings["dataverse"] = "missing-the-equals-sign"
	results, err := runner(s, nil).Run(context.Background(), []connector.Job{{
		Connector: copilotstudio.New(), Settings: in.Settings, Credential: in.Credential,
	}})
	if err != nil {
		t.Fatal(err)
	}
	if res := results[0]; res.Status != connector.StatusNotConnected || res.Problem == nil || res.Problem.Code != connector.CodeNotConnected {
		t.Fatalf("status %q, problem %+v", results[0].Status, results[0].Problem)
	}
}

// The credential forms: a secret with or without a refresh token, or a refresh
// token alone.
func TestSpec_CredentialForms(t *testing.T) {
	spec := copilotstudio.New().Info().Spec
	settings := map[string]string{"tenant_id": "t", "client_id": "c"}
	for name, cred := range map[string]map[string]string{
		"client_secret": {"client_secret": "s"},
		"both":          {"client_secret": "s", "refresh_token": "r"},
		"refresh_token": {"refresh_token": "r"},
	} {
		if f, why := connector.CheckSettings(spec, settings, cred); f != "" {
			t.Errorf("%s: %s %s", name, f, why)
		}
	}
	if f, _ := connector.CheckSettings(spec, map[string]string{"client_id": "c"}, map[string]string{"refresh_token": "r"}); f == "" {
		t.Error("the tenant is required")
	}
}

func TestRunner_UsesTheTenant(t *testing.T) {
	f := cst.Sample()
	// Only the environment Dataverse is read for, so no gap is left.
	f.Agents = f.Agents[1:]
	s := cst.NewServer(f)
	defer s.Close()
	in := inputFor(s, true, true)
	results, err := runner(s, nil).Run(context.Background(), []connector.Job{{
		Connector: copilotstudio.New(), Settings: in.Settings, Credential: in.Credential,
	}})
	if err != nil {
		t.Fatal(err)
	}
	res := results[0]
	if res.Status != connector.StatusUsed || res.Problem != nil {
		t.Fatalf("status %q, problem %+v", res.Status, res.Problem)
	}
	if len(res.Output.Observations) != 3 {
		t.Fatalf("%d agents", len(res.Output.Observations))
	}
	connectortest.Check(t, copilotstudio.New().Info(), res.Output)
	for _, g := range []string{"classic-agents", "unpublished-changes"} {
		if !slices.Contains(res.Gaps, connector.Gap{Name: g, Reason: connector.CodeNotVisible}) {
			t.Errorf("gap %s missing from %v", g, res.Gaps)
		}
	}
	if res.Output.Observations[0].Connector != copilotstudio.ID {
		t.Errorf("connector %q", res.Output.Observations[0].Connector)
	}
	if res.Output.Read < 1 {
		t.Errorf("read %d", res.Output.Read)
	}
}

// A refused credential is a failed pass with credential_refused, and neither the
// problem nor the log holds a secret or a token.
func TestRunner_ARefusedCredentialFailsWithoutLeaking(t *testing.T) {
	s := cst.NewServer(cst.Sample())
	defer s.Close()
	for name, cred := range map[string]map[string]string{
		"grant": {"refresh_token": "wrong-refresh-value"},
		"dv":    {"client_secret": "wrong-secret-value"},
	} {
		in := inputFor(s, true, true)
		var log bytes.Buffer
		results, err := runner(s, &log).Run(context.Background(), []connector.Job{{
			Connector: copilotstudio.New(), Settings: in.Settings, Credential: cred,
		}})
		if err != nil {
			t.Fatal(err)
		}
		res := results[0]
		if res.Status != connector.StatusFailed || res.Problem == nil || res.Problem.Code != connector.CodeCredentialRefused {
			t.Fatalf("%s: status %q, problem %+v", name, res.Status, res.Problem)
		}
		for _, secret := range []string{"wrong-refresh-value", "wrong-secret-value", cst.SampleClientSecret, cst.SampleRefreshToken} {
			if strings.Contains(res.Problem.Message, secret) || strings.Contains(log.String(), secret) {
				t.Errorf("%s: %q reached the problem or the log", name, secret)
			}
		}
	}
}

// A wrong client secret beside a good grant loses Dataverse only: the inventory
// is still read, and the gap says the credential was refused.
func TestRunner_ARefusedSecretIsAGapWhenTheInventoryReads(t *testing.T) {
	s := cst.NewServer(cst.Sample())
	defer s.Close()
	in := inputFor(s, true, true)
	var log bytes.Buffer
	results, err := runner(s, &log).Run(context.Background(), []connector.Job{{
		Connector: copilotstudio.New(), Settings: in.Settings,
		Credential: map[string]string{"client_secret": "wrong-secret-value", "refresh_token": cst.SampleRefreshToken},
	}})
	if err != nil {
		t.Fatal(err)
	}
	res := results[0]
	if res.Status != connector.StatusPartial || len(res.Output.Observations) != 1 {
		t.Fatalf("status %q, %d agents (the unreadable environment sits out)", res.Status, len(res.Output.Observations))
	}
	if !slices.Contains(res.Gaps, connector.Gap{Name: "dataverse-unreadable", Reason: connector.CodeCredentialRefused}) {
		t.Errorf("gaps %v", res.Gaps)
	}
	if strings.Contains(log.String(), "wrong-secret-value") {
		t.Error("the secret reached the log")
	}
}

// A healthy tenant with nothing in it is used, not failed.
func TestRunner_AnEmptyTenantIsUsed(t *testing.T) {
	f := cst.Sample()
	f.Agents = nil
	f.Environments = map[string]cst.Environment{cst.SampleDefaultEnvironment: {}}
	s := cst.NewServer(f)
	defer s.Close()
	in := inputFor(s, true, true)
	results, err := runner(s, nil).Run(context.Background(), []connector.Job{{
		Connector: copilotstudio.New(), Settings: in.Settings, Credential: in.Credential,
	}})
	if err != nil {
		t.Fatal(err)
	}
	res := results[0]
	if res.Status != connector.StatusUsed || res.Output == nil || res.Output.Read < 1 || len(res.Output.Observations) != 0 {
		t.Fatalf("status %q, output %+v, problem %+v", res.Status, res.Output, res.Problem)
	}
	connectortest.Check(t, copilotstudio.New().Info(), res.Output)
}

func TestDetect_FamilyVariables(t *testing.T) {
	env := connectortest.FakeEnv{Vars: map[string]string{
		"TRUSTABL_ENTRA_TENANT_ID":     "corp.test",
		"TRUSTABL_ENTRA_CLIENT_ID":     "00001111-aaaa-2222-bbbb-3333cccc4444",
		"TRUSTABL_ENTRA_CLIENT_SECRET": "entra-secret-value",
	}}
	asked := map[string]bool{}
	e := env.Env()
	vars := e.Vars
	e.Vars = func(key string) (string, bool) { asked[key] = true; return vars(key) }
	a, err := copilotstudio.New().Detect(context.Background(), e)
	if err != nil {
		t.Fatal(err)
	}
	if !a.Detected || a.Settings["tenant_id"] != "corp.test" || len(a.Settings) != 2 || a.Validated {
		t.Errorf("availability %+v", a)
	}
	if a.Credential["client_secret"] != "entra-secret-value" || len(a.Credential) != 1 {
		t.Errorf("credential %v", a.Credential)
	}
	if a.From != "TRUSTABL_ENTRA_CLIENT_SECRET" || strings.Contains(a.From, "entra-secret-value") {
		t.Errorf("from %q", a.From)
	}
	for key := range asked {
		if !strings.HasPrefix(key, "TRUSTABL_ENTRA_") {
			t.Errorf("Detect read %s", key)
		}
	}
	spec := copilotstudio.New().Info().Spec
	if f, why := connector.CheckSettings(spec, a.Settings, a.Credential); f != "" {
		t.Errorf("detected values do not fit the spec: %s %s", f, why)
	}

	// Without the secret the settings are still found, with no credential.
	delete(env.Vars, "TRUSTABL_ENTRA_CLIENT_SECRET")
	a, err = copilotstudio.New().Detect(context.Background(), env.Env())
	if err != nil || !a.Detected || len(a.Credential) != 0 || a.From != "" {
		t.Errorf("without a secret: %+v, %v", a, err)
	}
}

func TestDetect_NothingFoundIsQuiet(t *testing.T) {
	for name, vars := range map[string]map[string]string{
		"none":        nil,
		"tenant only": {"TRUSTABL_ENTRA_TENANT_ID": "corp.test"},
		"blank":       {"TRUSTABL_ENTRA_TENANT_ID": " ", "TRUSTABL_ENTRA_CLIENT_ID": " "},
	} {
		a, err := copilotstudio.New().Detect(context.Background(), connectortest.FakeEnv{Vars: vars}.Env())
		if err != nil || a.Detected || len(a.Credential) != 0 || len(a.Settings) != 0 {
			t.Errorf("%s: %+v, %v", name, a, err)
		}
	}
}

// Detect never reads the connector's own variables or the az CLI: no command
// runs.
func TestDetect_RunsNoCommand(t *testing.T) {
	env := connectortest.FakeEnv{Vars: map[string]string{
		"TRUSTABL_ENTRA_TENANT_ID": "corp.test", "TRUSTABL_ENTRA_CLIENT_ID": "c",
	}}.Env()
	env.Commands = func(_ context.Context, name string, _ ...string) ([]byte, error) {
		t.Errorf("Detect ran %s", name)
		return nil, nil
	}
	if _, err := copilotstudio.New().Detect(context.Background(), env); err != nil {
		t.Fatal(err)
	}
}

// sharedSample is the sample with a tool and a knowledge source in a component
// collection that two agents use, and an unreadable part in one no agent uses.
func sharedSample() cst.Fixture {
	const shared, unused = "cc000000-0000-4000-8000-000000000001", "cc000000-0000-4000-8000-000000000002"
	f := cst.Sample()
	env := f.Environments[cst.SampleDefaultEnvironment]
	env.Components = append(env.Components,
		map[string]any{"botcomponentid": "c0000002-0000-4000-8000-000000000001", "_parentbotcomponentcollectionid_value": shared, "componenttype": 9,
			"name": "Shared tool", "content": "kind: TaskDialog\nmodelDisplayName: Shared tool\naction:\n  kind: InvokeConnectorTaskAction\n  connectionReference: cr5e3_githubmcp_d4e5\n  operationId: SharedOp\n"},
		map[string]any{"botcomponentid": "c0000002-0000-4000-8000-000000000002", "_parentbotcomponentcollectionid_value": shared, "componenttype": 16,
			"name": "Shared site", "content": "kind: KnowledgeSourceConfiguration\nsource:\n  kind: PublicSiteSearchSource\n  site: https://shared.example.com\n"},
		map[string]any{"botcomponentid": "c0000002-0000-4000-8000-000000000003", "_parentbotcomponentcollectionid_value": unused, "componenttype": 9,
			"name": "Broken", "content": "kind: [TaskDialog"})
	env.Collections = map[string][]string{cst.SampleHRHelper: {shared}, cst.SampleExpenseDraft: {shared}}
	f.Environments[cst.SampleDefaultEnvironment] = env
	hr := f.Agents[1]["properties"].(map[string]any)
	hr["powerPlatformConnectors"] = append(hr["powerPlatformConnectors"].([]any), map[string]any{"connectorId": "shared_github-mcp", "operations": []any{
		map[string]any{"operationId": "SharedOp", "usedAs": "Tool", "isEnabled": true},
	}})
	return f
}

func strs(v any) []string { l, _ := v.([]string); return l }

// Every agent that uses a component collection has its parts, and a part of a
// collection no agent uses is nobody's and no gap.
func TestSync_GivesSharedComponentsToTheAgentsThatUseThem(t *testing.T) {
	s := cst.NewServer(sharedSample())
	defer s.Close()
	out := collect(t, inputFor(s, true, true))

	agents := byFingerprint(out)
	for _, bot := range []string{cst.SampleHRHelper, cst.SampleExpenseDraft} {
		e := agents[fingerprint(cst.SampleDefaultEnvironment, bot)].Evidence
		if !slices.Contains(strs(e["tools"]), "Shared tool") || !slices.Contains(strs(e["knowledge"]), "public-site:shared.example.com") {
			t.Errorf("%s: tools %v, knowledge %v", bot, e["tools"], e["knowledge"])
		}
		if !slices.Contains(strs(e["connectors"]), "shared_github-mcp") {
			t.Errorf("%s: connectors %v", bot, e["connectors"])
		}
	}
	classic := agents[fingerprint(cst.SampleDefaultEnvironment, cst.SampleClassicFAQ)].Evidence
	if len(strs(classic["tools"])) != 0 {
		t.Errorf("an agent with no collection has tools %v", classic["tools"])
	}
	if got := gapNames(out); !slices.Equal(got, []string{"environments-without-dataverse"}) {
		t.Errorf("gaps %v", got)
	}
	// Two pages of bots, and two more with their collections.
	if n := s.Requests["/dv/"+cst.SampleDefaultEnvironment+"/api/data/v9.2/bots"]; n != 4 {
		t.Errorf("%d reads of bots, want 4", n)
	}
}

// With no part in a collection, the collections are not asked for.
func TestSync_ReadsCollectionsOnlyWhenAPartIsInOne(t *testing.T) {
	f := cst.Sample()
	env := f.Environments[cst.SampleDefaultEnvironment]
	env.RefuseCollections = true
	f.Environments[cst.SampleDefaultEnvironment] = env
	s := cst.NewServer(f)
	defer s.Close()
	out := collect(t, inputFor(s, true, true))
	if gapReason(out, "component-collections-unread") != "" {
		t.Errorf("gaps %v", out.Gaps)
	}
	if n := s.Requests["/dv/"+cst.SampleDefaultEnvironment+"/api/data/v9.2/bots"]; n != 2 {
		t.Errorf("%d reads of bots, want 2", n)
	}
}

// A refused read of the collections is a gap: the environment is still read, and
// a tool of a collection stays as the inventory named it.
func TestSync_RefusedCollectionsAreAGapAndKeepTheInventorysTools(t *testing.T) {
	f := sharedSample()
	env := f.Environments[cst.SampleDefaultEnvironment]
	env.RefuseCollections = true
	f.Environments[cst.SampleDefaultEnvironment] = env
	s := cst.NewServer(f)
	defer s.Close()
	out := collect(t, inputFor(s, true, true))

	if r := gapReason(out, "component-collections-unread"); r == "" || r == connector.CodePartial {
		t.Errorf("reason %q, gaps %v", r, out.Gaps)
	}
	if gapReason(out, "dataverse-unreadable") != "" {
		t.Errorf("gaps %v", out.Gaps)
	}
	// Nobody knows whether the unused collection is unused.
	if gapReason(out, "components-unreadable") == "" {
		t.Errorf("gaps %v", out.Gaps)
	}
	agents := byFingerprint(out)
	if len(agents) != 4 {
		t.Fatalf("%d agents", len(agents))
	}
	equal(t, "hr tools", agents[fingerprint(cst.SampleDefaultEnvironment, cst.SampleHRHelper)].Evidence["tools"],
		[]string{"GitHub", "Send an email (V2)", "shared_github-mcp/SharedOp"})
}

func TestSync_MarksAgentBuilderAgents(t *testing.T) {
	f := cst.Sample()
	f.Agents[1]["properties"].(map[string]any)["createdIn"] = "Microsoft Copilot Agent Builder"
	s := cst.NewServer(f)
	defer s.Close()
	agents := byFingerprint(collect(t, inputFor(s, true, true)))
	if got := agents[fingerprint(cst.SampleDefaultEnvironment, cst.SampleHRHelper)].Evidence["built_with"]; got != "microsoft-365-copilot-agent-builder" {
		t.Errorf("Agent Builder agent: built_with %v", got)
	}
	if got, ok := agents[fingerprint(cst.SampleProductionEnvironment, cst.SampleCustomerSupport)].Evidence["built_with"]; ok {
		t.Errorf("Copilot Studio agent: built_with %v", got)
	}
}

// A list at the inventory's limit of 200 is a gap when it may be short, also
// where Dataverse was read.
func TestSync_NamesACutList(t *testing.T) {
	many := func(connectors, operations int) []any {
		var out []any
		for c := range connectors {
			var ops []any
			for o := range operations {
				ops = append(ops, map[string]any{"operationId": fmt.Sprintf("Op%d", o), "usedAs": "Tool", "isEnabled": false})
			}
			out = append(out, map[string]any{"connectorId": fmt.Sprintf("shared_c%d", c), "operations": ops})
		}
		return out
	}
	counts := func(connectors, operations int) map[string]any {
		return map[string]any{"distinctPowerPlatformConnectors": connectors, "distinctPowerPlatformConnectorsOperations": operations}
	}
	const support, hr = 0, 1
	for _, tc := range []struct {
		name      string
		agent     int
		list      []any
		counts    map[string]any
		dataverse bool
		cut       bool
	}{
		{"operations past the limit", support, many(1, 200), counts(1, 201), true, true},
		{"connectors past the limit", support, many(200, 0), counts(250, 0), true, true},
		{"no count", support, many(1, 200), nil, true, true},
		{"exactly 200", support, many(1, 200), counts(1, 200), true, false},
		{"under the limit", support, many(1, 199), counts(1, 300), true, false},
		{"Dataverse read", hr, many(1, 200), counts(1, 201), true, true},
		{"Dataverse not read", hr, many(1, 200), counts(1, 201), false, true},
	} {
		f := cst.Sample()
		p := f.Agents[tc.agent]["properties"].(map[string]any)
		p["powerPlatformConnectors"], p["capabilitiesCounts"] = tc.list, tc.counts
		s := cst.NewServer(f)
		out := collect(t, inputFor(s, true, tc.dataverse))
		s.Close()
		if got := gapReason(out, "connectors-cut") != ""; got != tc.cut {
			t.Errorf("%s: cut %v, gaps %v", tc.name, got, out.Gaps)
		}
	}
}
