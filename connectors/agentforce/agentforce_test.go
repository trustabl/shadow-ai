package agentforce_test

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connector/connectortest"
	"github.com/trustabl/shadow-ai/connectors/agentforce"
	aft "github.com/trustabl/shadow-ai/connectors/agentforce/agentforcetest"
	"github.com/trustabl/shadow-ai/schema"
)

func settings(url string) map[string]string {
	return map[string]string{"my_domain_url": url, "client_id": aft.SampleClientID}
}

func secret() map[string]string { return map[string]string{"client_secret": aft.SampleClientSecret} }

func sync(t *testing.T, in connector.Input) (*connector.Output, error) {
	t.Helper()
	return agentforce.New().Sync(context.Background(), in)
}

func collect(t *testing.T, f aft.Fixture) (*connector.Output, *aft.Server) {
	t.Helper()
	s := aft.NewServer(f)
	t.Cleanup(s.Close)
	out, err := sync(t, connectortest.Input(settings(s.URL), secret()))
	if err != nil {
		t.Fatalf("Sync: %v", err)
	}
	connectortest.Check(t, agentforce.New().Info(), out)
	return out, s
}

func fingerprint(bot string) string {
	return "platform:agentforce:" + aft.SampleOrgID + "/" + bot
}

func byFingerprint(out *connector.Output) map[string]schema.Observation {
	m := map[string]schema.Observation{}
	for _, o := range out.Observations {
		m[o.Fingerprint] = o
	}
	return m
}

func list(v any) []string {
	l, _ := v.([]string)
	return l
}

func gapReason(out *connector.Output, name string) string {
	for _, g := range out.Gaps {
		if g.Name == name {
			return g.Reason
		}
	}
	return ""
}

func equal(t *testing.T, what string, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("%s = %q, want %q", what, got, want)
	}
}

func problemOf(t *testing.T, err error) *connector.Problem {
	t.Helper()
	if err == nil {
		t.Fatal("no error")
	}
	return connector.ProblemOf(err)
}

func TestInfo_IsValid(t *testing.T) {
	if err := connector.CheckInfo(agentforce.New().Info()); err != nil {
		t.Fatal(err)
	}
}

// Agents appear with the actions each can take and the systems those actions
// reach. An Einstein bot is not an agent, an action in the library is no agent's,
// and an older version's action is not the agent's any more.
func TestSync_ListsEachAgentWithItsActionsAndSystems(t *testing.T) {
	out, s := collect(t, aft.Sample())

	agents := byFingerprint(out)
	if len(agents) != 2 {
		t.Fatalf("%d agents, want 2", len(agents))
	}
	service, ok := agents[fingerprint(aft.SampleServiceAgent)]
	if !ok {
		t.Fatal("the service agent is missing")
	}
	if service.Name != "Customer Service Agent" || service.Layer != 3 || service.AgentType != "builder_agent" ||
		service.Source != "platform:agentforce" || service.Role != schema.RoleFound {
		t.Errorf("service agent = %+v", service)
	}
	if service.Evidence["agent_id"] != aft.SampleServiceAgent || service.Evidence["environment"] != aft.SampleOrgID {
		t.Errorf("evidence = %v", service.Evidence)
	}
	equal(t, "keys", service.Keys, []string{fingerprint(aft.SampleServiceAgent)})
	equal(t, "tools", list(service.Evidence["tools"]),
		[]string{"Answer from knowledge", "Create support case", "Look up order status", "Track shipment"})
	equal(t, "connectors", list(service.Evidence["connectors"]), []string{"mcp:zendesk_mcp.create_ticket", "named-credential:Shipping_Carrier"})
	equal(t, "knowledge", list(service.Evidence["knowledge"]), []string{"data-library"})

	employee := agents[fingerprint(aft.SampleEmployeeAgent)]
	if employee.Name != "Agentforce Employee Agent" {
		t.Errorf("employee name %q", employee.Name)
	}
	equal(t, "employee tools", list(employee.Evidence["tools"]), []string{"Post to Slack", "Reset a password", "Summarize record"})
	if _, ok := employee.Evidence["connectors"]; ok {
		t.Error("an Apex action's callouts are in its code, so none are named")
	}
	if len(out.Gaps) != 0 {
		t.Errorf("gaps %v: the always-named gap lives in Info", out.Gaps)
	}
	if out.Read < 2 {
		t.Errorf("Read = %d", out.Read)
	}
	if !slices.Contains(s.Queries, "SELECT Id, DeveloperName, MasterLabel FROM BotDefinition WHERE Type != 'Bot' ORDER BY DeveloperName") {
		t.Errorf("queries %v", s.Queries)
	}
}

// A planner names its version through the REST API alone: the Tooling API's planner
// has no LinkedBotVersionId and refuses the column, which fails the whole pass, so
// the listing goes through SOQL.
func TestSync_ReadsEachPlannersVersionThroughSOQL(t *testing.T) {
	_, s := collect(t, aft.Sample())
	const q = "SELECT Id, LinkedBotVersionId FROM GenAiPlannerDefinition"
	if !slices.Contains(s.Queries, q) || slices.Contains(s.Queries, "tooling "+q) {
		t.Errorf("queries %v", s.Queries)
	}
}

// With no active version, the newest counts; an active older version wins over a
// newer draft.
func TestSync_TheVersionThatRunsCounts(t *testing.T) {
	setStatus := func(f aft.Fixture, statuses ...string) aft.Fixture {
		for i, v := range f.Objects["BotVersion"][:2] {
			v["Status"] = statuses[i]
		}
		return f
	}
	out, _ := collect(t, setStatus(aft.Sample(), "Inactive", "Inactive"))
	if slices.Contains(list(byFingerprint(out)[fingerprint(aft.SampleServiceAgent)].Evidence["tools"]), "Issue refund") {
		t.Error("the newest version has no refund")
	}
	out, _ = collect(t, setStatus(aft.Sample(), "Active", "Inactive"))
	equal(t, "tools", list(byFingerprint(out)[fingerprint(aft.SampleServiceAgent)].Evidence["tools"]), []string{"Issue refund"})
}

// GenAiPluginDefinition is documented in neither API: read through the REST API
// when the Tooling API does not have it, and named as a gap when neither does,
// with the agents' own actions still reported.
func TestSync_TopicsTheOrgWillNotShowAreAGap(t *testing.T) {
	f := aft.Sample()
	f.OnREST = map[string]bool{"GenAiPluginDefinition": true}
	out, s := collect(t, f)
	if n := len(list(byFingerprint(out)[fingerprint(aft.SampleServiceAgent)].Evidence["tools"])); n != 4 {
		t.Errorf("%d tools, want 4", n)
	}
	if !slices.Contains(s.Queries, "SELECT Id, PlannerId FROM GenAiPluginDefinition") {
		t.Errorf("queries %v", s.Queries)
	}
	if r := gapReason(out, agentforce.GapTopicActions); r != "" {
		t.Errorf("topic-actions gap %q although the REST API served them", r)
	}

	f = aft.Sample()
	f.Refuse = map[string]string{"GenAiPluginDefinition": "INVALID_TYPE"}
	out, _ = collect(t, f)
	if r := gapReason(out, agentforce.GapTopicActions); r != connector.CodeNotVisible {
		t.Errorf("topic-actions reason %q", r)
	}
	agents := byFingerprint(out)
	equal(t, "service tools", list(agents[fingerprint(aft.SampleServiceAgent)].Evidence["tools"]), []string{"Look up order status"})
	equal(t, "employee tools", list(agents[fingerprint(aft.SampleEmployeeAgent)].Evidence["tools"]), []string{"Post to Slack"})
}

// An org on a release that cannot name an action's agent fails the pass, and
// the problem says why.
func TestSync_AnOlderReleaseSaysWhy(t *testing.T) {
	f := aft.Sample()
	f.Refuse = map[string]string{"GenAiFunctionDefinition": "INVALID_FIELD"}
	s := aft.NewServer(f)
	t.Cleanup(s.Close)
	_, err := sync(t, connectortest.Input(settings(s.URL), secret()))
	p := problemOf(t, err)
	if p.Code != connector.CodeProviderError || !strings.Contains(p.Message, "v65.0") {
		t.Errorf("problem %q: %q", p.Code, p.Message)
	}
}

// A run-as user who may not read the external service registrations leaves an
// external service action named by its own target, and the gap says the system
// behind it is not known.
func TestSync_ExternalServicesTheOrgWillNotShowAreAGap(t *testing.T) {
	f := aft.Sample()
	f.Refuse = map[string]string{"ExternalServiceRegistration": "INSUFFICIENT_ACCESS"}
	out, _ := collect(t, f)
	if r := gapReason(out, agentforce.GapConnectedSystems); r != connector.CodeMissingPermission {
		t.Errorf("connected-systems reason %q", r)
	}
	equal(t, "connectors", list(byFingerprint(out)[fingerprint(aft.SampleServiceAgent)].Evidence["connectors"]),
		[]string{"external-service:ShippingCarrierAPI.trackShipment", "mcp:zendesk_mcp.create_ticket"})
}

// A topic that names no planner is a library topic: its action is no agent's that
// the connector can show, and the gap says so.
func TestSync_ALibraryTopicsActionsAreAGap(t *testing.T) {
	f := aft.Sample()
	f.Objects["GenAiPluginDefinition"] = append(f.Objects["GenAiPluginDefinition"],
		map[string]any{"Id": "17y5g000000TOPLIBA", "DeveloperName": "Library_Topic", "MasterLabel": "Library topic", "PlannerId": nil})
	f.Objects["GenAiFunctionDefinition"] = append(f.Objects["GenAiFunctionDefinition"], map[string]any{
		"Id": "1795g000000ACT10AA", "DeveloperName": "Library_Action", "MasterLabel": "Library action",
		"InvocationTargetType": "flow", "InvocationTarget": "Library_Flow", "PlannerId": nil, "PluginId": "17y5g000000TOPLIBA"})
	out, _ := collect(t, f)
	if r := gapReason(out, agentforce.GapTopicActions); r != connector.CodeNotVisible {
		t.Errorf("topic-actions reason %q", r)
	}
	for _, o := range out.Observations {
		if slices.Contains(list(o.Evidence["tools"]), "Library action") {
			t.Error("a library action was tied to an agent")
		}
	}
}

// An external service action reaches the registration with the longest name it
// starts with, whatever order the org lists them in.
func TestSync_TheLongestRegistrationNameWins(t *testing.T) {
	f := aft.Sample()
	f.Objects["ExternalServiceRegistration"] = []map[string]any{
		{"Id": "0Pr5g000000PAYAAAA", "DeveloperName": "Shipping", "NamedCredential": "Shipping_Short"},
		{"Id": "0Pr5g000000SHIPAAA", "DeveloperName": "ShippingCarrierAPI", "NamedCredential": "Shipping_Carrier"},
		{"Id": "0Pr5g000000SHIPBAA", "DeveloperName": "ShippingCarrier", "NamedCredential": "Shipping_Medium"},
	}
	f.Objects["GenAiFunctionDefinition"][2]["InvocationTarget"] = "ShippingCarrierAPI.trackShipment"
	out, _ := collect(t, f)
	got := list(byFingerprint(out)[fingerprint(aft.SampleServiceAgent)].Evidence["connectors"])
	if !slices.Contains(got, "named-credential:Shipping_Carrier") || slices.Contains(got, "named-credential:Shipping_Short") {
		t.Errorf("connectors %v", got)
	}
}

// A registration names its named credential by the old text column or, in an org
// with new-style named credentials, by lookup; with neither, the registration is
// the system the action reaches.
func TestSync_NamesTheNamedCredentialByTextOrByLookup(t *testing.T) {
	const shipping = "0XA5g000000SHIPAAA"
	cases := []struct {
		name      string
		text, ref any
		want      string
	}{
		{"lookup", nil, shipping, "named-credential:Shipping_Carrier"},
		{"text", "Shipping_Text", nil, "named-credential:Shipping_Text"},
		{"both", "Shipping_Text", shipping, "named-credential:Shipping_Text"},
		{"neither", nil, nil, "external-service:ShippingCarrierAPI"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := aft.Sample()
			reg := f.Objects["ExternalServiceRegistration"][0]
			reg["NamedCredential"], reg["NamedCredentialReferenceId"] = c.text, c.ref
			out, _ := collect(t, f)
			got := list(byFingerprint(out)[fingerprint(aft.SampleServiceAgent)].Evidence["connectors"])
			if !slices.Contains(got, c.want) {
				t.Errorf("connectors %v, want %q", got, c.want)
			}
		})
	}
}

// An external service action made in the Agentforce Builder holds a record id as its
// target, which names no system: the connector asks for the action's Metadata, one
// row to a query, and names the registration and its named credential from that. A
// record id is never shown as a connector.
func TestSync_NamesAnExternalServiceActionWhoseTargetIsAnId(t *testing.T) {
	out, s := collect(t, aft.Sample())
	got := list(byFingerprint(out)[fingerprint(aft.SampleServiceAgent)].Evidence["connectors"])
	if !slices.Contains(got, "named-credential:Shipping_Carrier") {
		t.Errorf("connectors %v", got)
	}
	for _, c := range got {
		if strings.Contains(c, "1XO") {
			t.Errorf("connector %q is a record id", c)
		}
	}
	if !slices.Contains(s.Queries, "tooling SELECT Id, Metadata FROM GenAiFunctionDefinition WHERE Id = '1795g000000ACT03AA'") {
		t.Errorf("queries %v", s.Queries)
	}
	if r := gapReason(out, agentforce.GapConnectedSystems); r != "" {
		t.Errorf("connected-systems gap %q although every target was named", r)
	}
}

// An action whose name cannot be read (the run-as user may not read its Metadata, or
// the org gives it none) is left out of the connectors, never shown as its record
// id, and the gap says why. The agent keeps the action.
func TestSync_AnActionWhoseTargetCannotBeNamedIsLeftOut(t *testing.T) {
	refused := aft.Sample()
	refused.RefuseMetadata = "INSUFFICIENT_ACCESS"
	nameless := aft.Sample()
	delete(nameless.Objects["GenAiFunctionDefinition"][2], "Metadata")
	for name, c := range map[string]struct {
		f      aft.Fixture
		reason string
	}{
		"refused":  {refused, connector.CodeMissingPermission},
		"nameless": {nameless, connector.CodeNotVisible},
	} {
		t.Run(name, func(t *testing.T) {
			out, _ := collect(t, c.f)
			service := byFingerprint(out)[fingerprint(aft.SampleServiceAgent)]
			equal(t, "connectors", list(service.Evidence["connectors"]), []string{"mcp:zendesk_mcp.create_ticket"})
			if !slices.Contains(list(service.Evidence["tools"]), "Track shipment") {
				t.Errorf("tools %v lack the action", list(service.Evidence["tools"]))
			}
			if r := gapReason(out, agentforce.GapConnectedSystems); r != c.reason {
				t.Errorf("connected-systems reason %q, want %q", r, c.reason)
			}
		})
	}
}

// Each action named through its Metadata is a request, so only the first fifty are:
// the rest are left out and the gap says the limit was reached.
func TestSync_OnlyFiftyActionsAreNamedThroughTheirMetadata(t *testing.T) {
	f := aft.Sample()
	f.PageSize = 100
	for i := range 52 {
		id := fmt.Sprintf("1795g000000EXTRA%02d", i)
		row := map[string]any{
			"Id": id, "DeveloperName": fmt.Sprintf("Extra_%d", i), "MasterLabel": fmt.Sprintf("Extra action %d", i),
			"InvocationTargetType": "externalService", "InvocationTarget": fmt.Sprintf("1XO5g0000EXTRAOP%02d", i),
			"PlannerId": nil, "PluginId": "17y5g000000TOPORDR",
			"Metadata": map[string]any{"invocationTarget": fmt.Sprintf("ShippingCarrierAPI.extra%d", i)},
		}
		f.Objects["GenAiFunctionDefinition"] = append(f.Objects["GenAiFunctionDefinition"], row)
	}
	out, s := collect(t, f)
	lookups := 0
	for _, q := range s.Queries {
		if strings.HasPrefix(q, "tooling SELECT Id, Metadata FROM GenAiFunctionDefinition WHERE Id = ") {
			lookups++
		}
	}
	if lookups != 50 {
		t.Errorf("%d Metadata lookups, want 50", lookups)
	}
	if r := gapReason(out, agentforce.GapConnectedSystems); r != connector.CodeLimitReached {
		t.Errorf("connected-systems reason %q", r)
	}
	for _, c := range list(byFingerprint(out)[fingerprint(aft.SampleServiceAgent)].Evidence["connectors"]) {
		if strings.Contains(c, "1XO") {
			t.Errorf("connector %q is a record id", c)
		}
	}
}

// A token that lapses between two pages of one query is renewed and the read goes
// on.
func TestSync_ATokenThatLapsesMidReadIsRenewed(t *testing.T) {
	f := aft.Sample()
	f.PageSize = 1
	f.ExpireAfter = 3
	out, s := collect(t, f)
	if len(out.Observations) != 2 {
		t.Fatalf("%d agents", len(out.Observations))
	}
	if n := len(list(byFingerprint(out)[fingerprint(aft.SampleServiceAgent)].Evidence["tools"])); n != 4 {
		t.Errorf("%d tools", n)
	}
	if s.Issued() != 2 {
		t.Errorf("%d tokens issued, want 2", s.Issued())
	}
}

// The token goes only to the org's own instance, and a next page is only a query's
// next page: an instance on another host, or a next link to another resource on
// the instance, fails the read.
func TestSync_TheTokenStaysWithTheOrg(t *testing.T) {
	stranger := 0
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { stranger++ }))
	defer other.Close()
	elsewhere := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"access_token":"t","instance_url":"` + other.URL + `","id":"http://x/id/` + aft.SampleOrgID + `/` + aft.SampleUserID + `"}`))
	}))
	defer elsewhere.Close()
	_, err := sync(t, connectortest.Input(settings(elsewhere.URL), secret()))
	if p := problemOf(t, err); p.Code != connector.CodeCredentialRefused || !strings.Contains(p.Message, "not on a Salesforce domain") {
		t.Errorf("problem %+v", p)
	}
	if stranger != 0 {
		t.Errorf("%d requests reached the other host", stranger)
	}

	linked := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/services/oauth2/token" {
			_, _ = w.Write([]byte(`{"access_token":"t","instance_url":"http://` + r.Host + `","id":"http://x/id/` + aft.SampleOrgID + `/` + aft.SampleUserID + `"}`))
			return
		}
		if strings.Contains(r.URL.Path, "/sobjects/") {
			t.Errorf("a next link to another resource was followed: %s", r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"done":false,"records":[],"nextRecordsUrl":"/services/data/v65.0/sobjects/User/describe"}`))
	}))
	defer linked.Close()
	_, err = sync(t, connectortest.Input(settings(linked.URL), secret()))
	if p := problemOf(t, err); !strings.Contains(p.Message, "not a path on the instance") {
		t.Errorf("problem %+v", p)
	}
}

// A token answer that names an instance on another host is refused with
// credential_refused, and nothing is sent there.
func TestSync_RefusesAnInstanceOffSalesforce(t *testing.T) {
	var hits int
	stranger := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits++ }))
	defer stranger.Close()
	org := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"access_token":"tok-abc","instance_url":"` + stranger.URL + `","id":"http://x/id/` + aft.SampleOrgID + `/` + aft.SampleUserID + `"}`))
	}))
	defer org.Close()
	_, err := sync(t, connectortest.Input(settings(org.URL), secret()))
	p := problemOf(t, err)
	if p.Code != connector.CodeCredentialRefused {
		t.Errorf("code %q", p.Code)
	}
	if strings.Contains(p.Message, "tok-abc") || hits != 0 {
		t.Errorf("message %q, %d hits", p.Message, hits)
	}
}

// An org that lets no agent object be read fails the pass, so the report shows the
// connector failing rather than an org with no agents.
func TestSync_AnOrgWithoutAgentsFailsThePass(t *testing.T) {
	f := aft.Sample()
	f.Refuse = map[string]string{"BotDefinition": "INVALID_TYPE"}
	s := aft.NewServer(f)
	defer s.Close()
	out, err := sync(t, connectortest.Input(settings(s.URL), secret()))
	if err == nil || out != nil {
		t.Fatalf("Sync = %v, %v", out, err)
	}
	if !connector.IsStatus(err, http.StatusBadRequest) || connector.CodeOf(err) != "INVALID_TYPE" {
		t.Errorf("error %v", err)
	}
}

// The same org read twice is the same content.
func TestSync_ARepeatIsTheSameContent(t *testing.T) {
	s := aft.NewServer(aft.Sample())
	defer s.Close()
	first, err := sync(t, connectortest.Input(settings(s.URL), secret()))
	if err != nil {
		t.Fatal(err)
	}
	in := connectortest.Input(settings(s.URL), secret())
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
		if a.ContentSHA256() != b.ContentSHA256() {
			t.Errorf("observation %d changed", i)
		}
	}
}

// A lapsed session is renewed once and the page asked again; a token the org keeps
// refusing fails the pass instead of looping.
func TestSync_ALapsedSessionIsRenewedOnce(t *testing.T) {
	tokens := 0
	refusing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/services/oauth2/token" {
			tokens++
			_, _ = w.Write([]byte(`{"access_token":"t","instance_url":"http://` + r.Host + `","id":"http://` + r.Host + `/id/` + aft.SampleOrgID + `/` + aft.SampleUserID + `"}`))
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`[{"message":"Session expired or invalid","errorCode":"INVALID_SESSION_ID"}]`))
	}))
	defer refusing.Close()
	_, err := sync(t, connectortest.Input(settings(refusing.URL), secret()))
	if p := problemOf(t, err); p.Code != connector.CodeCredentialRefused {
		t.Errorf("problem %+v", p)
	}
	if tokens != 2 {
		t.Errorf("%d tokens asked for, want one renewal", tokens)
	}
}

// An app the org refuses fails the read; the error names Salesforce's code, never
// the secret or the id sent.
func TestSync_ARefusedAppFailsWithoutEchoing(t *testing.T) {
	s := aft.NewServer(aft.Sample())
	defer s.Close()
	in := connectortest.Input(settings(s.URL), map[string]string{"client_secret": "not-the-secret"})
	_, err := sync(t, in)
	p := problemOf(t, err)
	if p.Code != connector.CodeCredentialRefused || !strings.Contains(p.Message, "invalid_client") || strings.Contains(p.Message, "not-the-secret") {
		t.Errorf("problem %+v", p)
	}

	set := settings(s.URL)
	set["client_id"] = "not-the-app"
	_, err = sync(t, connectortest.Input(set, secret()))
	p = problemOf(t, err)
	if p.Code != connector.CodeCredentialRefused || !strings.Contains(p.Message, "invalid_client_id") || strings.Contains(p.Message, "not-the-app") {
		t.Errorf("problem %+v", p)
	}
}

// Every page is read, and a next page is followed only as a path on the instance,
// so the token never goes to another host.
func TestSync_FollowsPagesOnTheInstanceOnly(t *testing.T) {
	f := aft.Sample()
	f.PageSize = 1
	out, s := collect(t, f)
	if len(out.Observations) != 2 {
		t.Fatalf("%d agents", len(out.Observations))
	}
	pages := 0
	for path, n := range s.Requests {
		if strings.Contains(path, "/query/01g") {
			pages += n
		}
	}
	if pages <= 5 {
		t.Errorf("%d later pages asked for", pages)
	}

	stranger := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("a request reached another host, with Authorization %q", r.Header.Get("Authorization"))
	}))
	defer stranger.Close()
	f = aft.Sample()
	f.NextOrigin = stranger.URL
	s2 := aft.NewServer(f)
	defer s2.Close()
	_, err := sync(t, connectortest.Input(settings(s2.URL), secret()))
	if p := problemOf(t, err); !strings.Contains(p.Message, "not a path on the instance") {
		t.Errorf("problem %+v", p)
	}
}

// A name the schema refuses is left out of the agent's list, not the agent, and
// the gap says a list is not whole.
func TestSync_AValueTheSchemaRefusesIsLeftOutAndNamed(t *testing.T) {
	f := aft.Sample()
	actions := f.Objects["GenAiFunctionDefinition"]
	actions[1]["MasterLabel"] = "Call https://user:hunter2@orders.example.com"
	actions[1]["DeveloperName"] = "Call_Orders"
	out, _ := collect(t, f)
	tools := list(byFingerprint(out)[fingerprint(aft.SampleServiceAgent)].Evidence["tools"])
	if !slices.Contains(tools, "Call_Orders") {
		t.Errorf("the API name stands in for a label the schema refuses: %v", tools)
	}
	for _, tool := range tools {
		if strings.Contains(tool, "hunter2") {
			t.Errorf("tool %q", tool)
		}
	}

	actions[1]["DeveloperName"] = "AKIAIOSFODNN7EXAMPLE"
	out, _ = collect(t, f)
	if gapReason(out, connector.GapValuesLeftOut) != connector.CodeValuesLeftOut {
		t.Errorf("gaps %v", out.Gaps)
	}
	if len(out.Observations) != 2 {
		t.Error("the agent is still reported")
	}
}

// The settings are checked: a plain URL, a missing app or secret, an API version
// that does not name an action's agent, and a URL with user information are
// refused naming the setting, never its value.
func TestSync_RefusesBadSettings(t *testing.T) {
	strict := func(set map[string]string, cred map[string]string) error {
		in := connectortest.Input(set, cred)
		in.Client = connector.NewClient(connector.ClientOptions{})
		_, err := sync(t, in)
		return err
	}
	good := map[string]string{"my_domain_url": "https://acme.my.salesforce.com", "client_id": "c"}
	with := func(k, v string) map[string]string {
		m := map[string]string{}
		for a, b := range good {
			m[a] = b
		}
		m[k] = v
		return m
	}
	for name, err := range map[string]error{
		"plain http":    strict(with("my_domain_url", "http://acme.my.salesforce.com"), map[string]string{"client_secret": "s"}),
		"no client id":  strict(map[string]string{"my_domain_url": good["my_domain_url"]}, map[string]string{"client_secret": "s"}),
		"no credential": strict(good, map[string]string{}),
		"old version":   strict(with("api_version", "v64.0"), map[string]string{"client_secret": "s"}),
		"bad version":   strict(with("api_version", "65.0"), map[string]string{"client_secret": "s"}),
		"no minor":      strict(with("api_version", "v65"), map[string]string{"client_secret": "s"}),
		"minor not 0":   strict(with("api_version", "v65.1"), map[string]string{"client_secret": "s"}),
		"user info":     strict(with("my_domain_url", "https://user:pw@acme.my.salesforce.com"), map[string]string{"client_secret": "s"}),
	} {
		p := problemOf(t, err)
		if p.Code != connector.CodeNotConnected {
			t.Errorf("%s: code %q", name, p.Code)
		}
		if strings.Contains(p.Message, "pw@") {
			t.Errorf("%s: message %q", name, p.Message)
		}
	}
	spec := agentforce.New().Info().Spec
	if f, why := connector.CheckSettings(spec, with("api_version", "v68.0"), map[string]string{"client_secret": "s"}); f != "" {
		t.Errorf("v68.0 refused: %s %s", f, why)
	}
	if f, _ := connector.CheckSettings(spec, with("api_version", "v64.0"), nil); f != "settings.api_version" {
		t.Errorf("v64.0 field %q", f)
	}
	if f, _ := connector.CheckSettings(spec, map[string]string{"my_domain_url": good["my_domain_url"]}, map[string]string{"client_secret": "s"}); f != "settings.client_id" {
		t.Errorf("client secret without an id: %q", f)
	}
	if f, why := connector.CheckSettings(spec, map[string]string{"my_domain_url": good["my_domain_url"]}, map[string]string{"access_token": "x"}); f != "" {
		t.Errorf("an access token needs no client id: %s %s", f, why)
	}
}

// A Salesforce CLI session's token reads the org with no login, and the org's id
// comes from the Organization query.
func TestSync_ReadsWithAnSfSessionToken(t *testing.T) {
	s := aft.NewServer(aft.Sample())
	defer s.Close()
	in := connectortest.Input(map[string]string{"my_domain_url": s.URL}, map[string]string{"access_token": aft.SampleSessionToken})
	out, err := sync(t, in)
	if err != nil {
		t.Fatal(err)
	}
	connectortest.Check(t, agentforce.New().Info(), out)
	if n := s.Requests["/services/oauth2/token"]; n != 0 {
		t.Errorf("%d token requests", n)
	}
	if !slices.Contains(s.Queries, "SELECT Id FROM Organization") {
		t.Errorf("queries %v", s.Queries)
	}
	ref, _ := collect(t, aft.Sample())
	if len(out.Observations) != 2 || len(ref.Observations) != 2 {
		t.Fatalf("%d and %d agents", len(out.Observations), len(ref.Observations))
	}
	for i := range out.Observations {
		if out.Observations[i].ContentSHA256() != ref.Observations[i].ContentSHA256() {
			t.Errorf("observation %d differs from the client secret read", i)
		}
	}
}

// The session token is not sent to a host that is not Salesforce's, outside a
// test client, and a refused token is credential_refused without being echoed.
func TestSync_SfSessionTokenStaysOnSalesforce(t *testing.T) {
	in := connectortest.Input(map[string]string{"my_domain_url": "https://acme.example.test"}, map[string]string{"access_token": "tok-xyz"})
	in.Client = connector.NewClient(connector.ClientOptions{})
	_, err := sync(t, in)
	p := problemOf(t, err)
	if p.Code != connector.CodeNotConnected || strings.Contains(p.Message, "tok-xyz") || strings.Contains(p.Message, "acme.example") {
		t.Errorf("problem %+v", p)
	}

	s := aft.NewServer(aft.Sample())
	defer s.Close()
	_, err = sync(t, connectortest.Input(map[string]string{"my_domain_url": s.URL}, map[string]string{"access_token": "tok-lapsed"}))
	p = problemOf(t, err)
	if p.Code != connector.CodeCredentialRefused || strings.Contains(p.Message, "tok-lapsed") {
		t.Errorf("problem %+v", p)
	}
	if n := s.Requests["/services/oauth2/token"]; n != 0 {
		t.Errorf("a CLI token cannot be renewed, but %d logins were tried", n)
	}
}

func runner(buf *bytes.Buffer) connector.Runner {
	r := connector.Runner{Client: connectortest.Options(), Now: func() time.Time { return connectortest.Now }}
	if buf != nil {
		r.Log = slog.New(slog.NewTextHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	}
	return r
}

func TestRunner_UsesTheOrg(t *testing.T) {
	s := aft.NewServer(aft.Sample())
	defer s.Close()
	r := runner(nil)
	results, err := r.Run(context.Background(), []connector.Job{{Connector: agentforce.New(), Settings: settings(s.URL), Credential: secret()}})
	if err != nil {
		t.Fatal(err)
	}
	res := results[0]
	if res.Status != connector.StatusUsed || res.Problem != nil {
		t.Fatalf("status %q, problem %+v", res.Status, res.Problem)
	}
	if len(res.Output.Observations) != 2 {
		t.Fatalf("%d agents", len(res.Output.Observations))
	}
	connectortest.Check(t, agentforce.New().Info(), res.Output)
	if !slices.Contains(res.Gaps, connector.Gap{Name: agentforce.GapIndirectCallouts, Reason: connector.CodeNotVisible}) {
		t.Errorf("gaps %v", res.Gaps)
	}
	if res.Output.Observations[0].Connector != agentforce.ID {
		t.Errorf("connector %q", res.Output.Observations[0].Connector)
	}
}

// A refused token is a failed pass with credential_refused, and neither the
// problem nor the log holds the secret or the token.
func TestRunner_ARefusedCredentialFailsWithoutLeaking(t *testing.T) {
	s := aft.NewServer(aft.Sample())
	defer s.Close()
	for name, job := range map[string]connector.Job{
		"secret": {Settings: settings(s.URL), Credential: map[string]string{"client_secret": "wrong-secret-value"}},
		"token":  {Settings: map[string]string{"my_domain_url": s.URL}, Credential: map[string]string{"access_token": "wrong-token-value"}},
	} {
		var buf bytes.Buffer
		r := runner(&buf)
		job.Connector = agentforce.New()
		results, err := r.Run(context.Background(), []connector.Job{job})
		if err != nil {
			t.Fatal(err)
		}
		res := results[0]
		if res.Status != connector.StatusFailed || res.Problem == nil || res.Problem.Code != connector.CodeCredentialRefused {
			t.Fatalf("%s: status %q, problem %+v", name, res.Status, res.Problem)
		}
		for _, secret := range []string{"wrong-secret-value", "wrong-token-value", aft.SampleClientSecret} {
			if strings.Contains(res.Problem.Message, secret) || strings.Contains(buf.String(), secret) {
				t.Errorf("%s: %q reached the problem or the log", name, secret)
			}
		}
	}
}

// A healthy org with nothing in it is used, not failed.
func TestRunner_AnEmptyOrgIsUsed(t *testing.T) {
	f := aft.Sample()
	f.Objects = map[string][]map[string]any{}
	s := aft.NewServer(f)
	defer s.Close()
	r := runner(nil)
	results, err := r.Run(context.Background(), []connector.Job{{Connector: agentforce.New(), Settings: settings(s.URL), Credential: secret()}})
	if err != nil {
		t.Fatal(err)
	}
	res := results[0]
	if res.Status != connector.StatusUsed || res.Output == nil || res.Output.Read < 1 || len(res.Output.Observations) != 0 {
		t.Fatalf("status %q, output %+v, problem %+v", res.Status, res.Output, res.Problem)
	}
	connectortest.Check(t, agentforce.New().Info(), res.Output)
}

const sfDisplay = `{"status":0,"result":{"id":"00D5g00000FAKEORGA","accessToken":"00D5g00000FAKEORGA!AQfakeSessionToken","instanceUrl":"https://acme.my.salesforce.com","username":"dana@corp.test"}}`

func TestDetect_SfSession(t *testing.T) {
	env := connectortest.FakeEnv{
		Path:   map[string]string{"sf": "/usr/local/bin/sf"},
		Output: map[string][]byte{"sf org display --json": []byte(sfDisplay)},
	}
	a, err := agentforce.New().Detect(context.Background(), env.Env())
	if err != nil {
		t.Fatal(err)
	}
	if !a.Detected || a.Credential["access_token"] != "00D5g00000FAKEORGA!AQfakeSessionToken" || len(a.Credential) != 1 {
		t.Errorf("availability %+v", a)
	}
	if a.Settings["my_domain_url"] != "https://acme.my.salesforce.com" || len(a.Settings) != 1 {
		t.Errorf("settings %v", a.Settings)
	}
	if a.From != "sf org display" || strings.Contains(a.From, "AQ") {
		t.Errorf("from %q", a.From)
	}
	spec := agentforce.New().Info().Spec
	if f, why := connector.CheckSettings(spec, a.Settings, a.Credential); f != "" {
		t.Errorf("detected values do not fit the spec: %s %s", f, why)
	}
	if connector.FormOf(spec, a.Credential) != "access_token" {
		t.Error("the credential is not the access_token form")
	}
}

func TestDetect_SfFailsQuietly(t *testing.T) {
	cases := map[string]connectortest.FakeEnv{
		"bad json":   {Output: map[string][]byte{"sf org display --json": []byte("not json")}},
		"signed out": {Output: map[string][]byte{"sf org display --json": []byte(`{"status":1,"message":"no org"}`)}},
		"no token":   {Output: map[string][]byte{"sf org display --json": []byte(`{"status":0,"result":{"instanceUrl":"https://acme.my.salesforce.com"}}`)}},
		"no cli":     {},
	}
	for name, env := range cases {
		a, err := agentforce.New().Detect(context.Background(), env.Env())
		if err != nil || a.Detected || len(a.Credential) != 0 || a.From != "" {
			t.Errorf("%s: %+v, %v", name, a, err)
		}
	}
}

// Detect never reads the connector's own variables, which the detection layer reads.
func TestDetect_ReadsNoVariable(t *testing.T) {
	env := connectortest.FakeEnv{}.Env()
	env.Vars = func(key string) (string, bool) {
		t.Errorf("Detect read the variable %s", key)
		return "", false
	}
	if _, err := agentforce.New().Detect(context.Background(), env); err != nil {
		t.Fatal(err)
	}
}

// A strict client sends a client secret only to a Salesforce domain: a
// my_domain_url elsewhere fails with not_connected, naming the setting, and no
// request is sent.
func TestSync_ClientSecretStaysOnSalesforce(t *testing.T) {
	hits := 0
	in := connectortest.Input(settings("https://acme.example.test"), secret())
	opts := connector.ClientOptions{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		hits++
		return nil, http.ErrHandlerTimeout
	})}
	in.Client = connector.NewClient(opts)
	_, err := sync(t, in)
	p := problemOf(t, err)
	if p.Code != connector.CodeNotConnected || !strings.Contains(p.Message, "settings.my_domain_url") ||
		strings.Contains(p.Message, "example.test") || strings.Contains(p.Message, aft.SampleClientSecret) {
		t.Errorf("problem %+v", p)
	}
	if hits != 0 {
		t.Errorf("%d requests were sent", hits)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// stubOrg serves a sign-in and then queries: the BotDefinition query is
// answered by bots, every other query is an empty, complete listing.
func stubOrg(t *testing.T, bots func(w http.ResponseWriter, n int)) (*httptest.Server, *int) {
	t.Helper()
	botRequests := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/services/oauth2/token" {
			_, _ = w.Write([]byte(`{"access_token":"t","instance_url":"http://` + r.Host + `","id":"http://x/id/` + aft.SampleOrgID + `/` + aft.SampleUserID + `"}`))
			return
		}
		if strings.Contains(r.URL.Query().Get("q"), "FROM BotDefinition") || strings.Contains(r.URL.Path, "/query/01gBOT") {
			botRequests++
			bots(w, botRequests)
			return
		}
		_, _ = w.Write([]byte(`{"done":true,"records":[]}`))
	}))
	t.Cleanup(srv.Close)
	return srv, &botRequests
}

// A listing that ends without a next link, or runs past the page cap, is not
// a failed pass: the rows read stay and the pass names a gap.
func TestSync_AnIncompleteListingIsAGapNotAFailure(t *testing.T) {
	cases := map[string]struct {
		bots   func(w http.ResponseWriter, n int)
		reason string
	}{
		"no next link": {func(w http.ResponseWriter, n int) {
			_, _ = w.Write([]byte(`{"done":false,"records":[]}`))
		}, connector.CodePartial},
		"page cap": {func(w http.ResponseWriter, n int) {
			_, _ = w.Write([]byte(`{"done":false,"records":[],"nextRecordsUrl":"/services/data/v65.0/query/01gBOT-1"}`))
		}, connector.CodeLimitReached},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			srv, _ := stubOrg(t, c.bots)
			out, err := sync(t, connectortest.Input(settings(srv.URL), secret()))
			if err != nil {
				t.Fatalf("Sync: %v", err)
			}
			if got := gapReason(out, agentforce.GapQueriesIncomplete); got != c.reason {
				t.Errorf("gap reason %q, want %q", got, c.reason)
			}
			if out.Read == 0 {
				t.Errorf("Read = 0, the listings read were not counted")
			}
		})
	}
}
