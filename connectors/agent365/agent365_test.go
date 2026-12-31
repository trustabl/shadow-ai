package agent365

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connector/connectortest"
	a3t "github.com/trustabl/shadow-ai/connectors/agent365/agent365test"
	"github.com/trustabl/shadow-ai/schema"
)

const hrEnv = "default-72f988bf-86f1-41af-91ab-2d7cd011db47"
const hrStudio = hrEnv + "/" + a3t.SampleHRHelperBot

func settings() map[string]string {
	return map[string]string{"tenant_id": a3t.SampleTenant, "client_id": a3t.SampleClientID}
}

func secret() map[string]string { return map[string]string{"client_secret": a3t.SampleClientSecret} }

// studioView is a run in which the copilot-studio connector read and found ids.
func studioView(ids ...string) connectortest.View {
	return connectortest.View{
		Platforms: map[string][]string{PlatformCopilotStudio: ids},
		SyncedIDs: map[string]bool{PlatformCopilotStudio: true},
	}
}

func input(s *a3t.Server, view connectortest.View) connector.Input {
	in := connectortest.Input(settings(), secret())
	in.Run = view
	in.Endpoints = map[string]string{"login": s.URL, "graph": s.URL}
	return in
}

func serve(t *testing.T, f *a3t.Fake) *a3t.Server {
	t.Helper()
	s := a3t.NewServer(f)
	t.Cleanup(s.Close)
	return s
}

func run(t *testing.T, f *a3t.Fake, view connectortest.View) *connector.Output {
	t.Helper()
	out, err := New().Sync(context.Background(), input(serve(t, f), view))
	if err != nil {
		t.Fatalf("Sync: %v", err)
	}
	connectortest.Check(t, New().Info(), out)
	return out
}

func byFingerprint(obs []schema.Observation) map[string][]schema.Observation {
	out := map[string][]schema.Observation{}
	for _, o := range obs {
		out[o.Fingerprint] = append(out[o.Fingerprint], o)
	}
	for _, list := range out {
		sort.Slice(list, func(i, j int) bool { return list[i].Person < list[j].Person })
	}
	return out
}

func gapNames(out *connector.Output) []string {
	var names []string
	for _, g := range out.SortedGaps() {
		names = append(names, g.Name)
	}
	return names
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

func list(v any) []string {
	l, _ := v.([]string)
	return l
}

func TestInfo_IsValid(t *testing.T) {
	if err := connector.CheckInfo(New().Info()); err != nil {
		t.Fatal(err)
	}
	info := New().Info()
	// It reads who owns an agent, not what the agent touches.
	if !slices.Equal(info.Roles, []connector.Role{connector.RoleFound, connector.RoleIdentity}) {
		t.Errorf("roles %v", info.Roles)
	}
	equal(t, "needs", info.Needs, []string{connector.NeedPlatform("copilot-studio")})
	equal(t, "gaps", info.Gaps, []string{GapRegistryTools})
}

// Registry agents appear with their platform, publisher types, channels,
// versions, status and owners, one record per agent across its packages.
func TestSync_RegistryAgentsAreOneRecordEach(t *testing.T) {
	out := run(t, a3t.Sample(), connectortest.View{})
	fps := byFingerprint(out.Observations)
	if len(fps) != 5 {
		t.Fatalf("%d records: HR helper, the sales agent, Researcher, Northwind's agent and the identity with no package", len(fps))
	}

	hr := fps["platform:entra-agent-id:"+a3t.SampleHRHelperIdentity]
	if len(hr) != 2 {
		t.Fatalf("HR helper: %d observations, want one for each person tied to it", len(hr))
	}
	e := hr[0].Evidence
	if hr[0].Name != "HR helper" || e["built_with"] != "copilot-studio" || e["status"] != "available" || e["identity_state"] != "enabled" {
		t.Errorf("HR helper %q %v", hr[0].Name, e)
	}
	equal(t, "publishers", list(e["publishers"]), []string{"custom", "shared"})
	equal(t, "channels", list(e["channels"]), []string{"copilot", "teams"})
	equal(t, "versions", list(e["versions"]), []string{"1.0.0", "1.2.0"})
	if hr[0].Person != "dana@corp.test" || hr[0].Role != schema.RoleIdentity {
		t.Errorf("person %q role %q", hr[0].Person, hr[0].Role)
	}
	equal(t, "roles of dana", list(hr[0].Evidence["person_roles"]), []string{"sponsor"})
	if hr[1].Person != "hr.owner@corp.test" {
		t.Errorf("person %q", hr[1].Person)
	}
	equal(t, "roles of the owner", list(hr[1].Evidence["person_roles"]), []string{"owner"})

	sales := fps["platform:entra-agent-id:"+a3t.SampleSalesIdentity]
	if len(sales) != 1 || sales[0].Person != "sam@corp.test" || sales[0].Evidence["built_with"] != "microsoft-365-copilot-agent-builder" {
		t.Fatalf("sales %+v", sales)
	}
	equal(t, "sales channels", list(sales[0].Evidence["channels"]), []string{"outlook", "sharepoint", "teams"})

	researcher := fps["platform:agent-365:manifest/researcher"]
	if len(researcher) != 1 || researcher[0].Person != "" || researcher[0].Role != schema.RoleFound {
		t.Fatalf("Microsoft's agent has no identity, so it is keyed by its manifest: %+v", researcher)
	}
	equal(t, "researcher publishers", list(researcher[0].Evidence["publishers"]), []string{"microsoft"})

	northwind := fps["platform:agent-365:bot/"+a3t.SampleNorthwindBot]
	if len(northwind) != 1 || northwind[0].Evidence["status"] != "blocked" {
		t.Fatalf("a partner's custom engine agent, keyed by its bot: %+v", northwind)
	}
	equal(t, "northwind publishers", list(northwind[0].Evidence["publishers"]), []string{"external"})

	equal(t, "gaps", gapNames(out), []string{GapWithoutIdentity})
	if gapReason(out, GapWithoutIdentity) != connector.CodeNotVisible {
		t.Errorf("reason %q", gapReason(out, GapWithoutIdentity))
	}
	if out.Lag != time.Hour {
		t.Errorf("lag %v", out.Lag)
	}
	if out.Read < 1 {
		t.Errorf("read %d", out.Read)
	}
}

// A Copilot Studio agent the run's copilot-studio connector found keeps its
// record, and its agent identity is that record, not one of its own.
func TestSync_ACopilotStudioAgentKeepsItsRecord(t *testing.T) {
	out := run(t, a3t.Sample(), studioView(hrStudio, "default-other/0e1f2a3b-4c5d-4e6f-8a7b-9c0d1e2f3a4b"))
	fps := byFingerprint(out.Observations)
	hr := fps["platform:copilot-studio:"+hrStudio]
	if len(hr) != 2 {
		t.Fatalf("%d observations", len(hr))
	}
	e := hr[0].Evidence
	if e["platform"] != "copilot-studio" || e["agent_id"] != a3t.SampleHRHelperBot || e["environment"] != hrEnv || e["agent_identity"] != a3t.SampleHRHelperIdentity {
		t.Errorf("evidence %v", e)
	}
	if len(fps["platform:entra-agent-id:"+a3t.SampleHRHelperIdentity]) != 0 {
		t.Error("the identity made a record of its own")
	}
	if len(fps) != 5 {
		t.Errorf("%d records", len(fps))
	}
}

// The ids come from the run: <environment>/<bot id> of what the copilot-studio
// connector found, and the record's keys carry the Copilot Studio platform key
// beside the agent identity's.
func TestSync_ReadsCopilotStudioIDsFromTheRun(t *testing.T) {
	out := run(t, a3t.Sample(), studioView(hrStudio))
	hr := byFingerprint(out.Observations)["platform:copilot-studio:"+hrStudio]
	if len(hr) != 2 {
		t.Fatalf("%d observations", len(hr))
	}
	for _, want := range []string{
		"platform:copilot-studio:" + hrStudio,
		"entra-object:" + a3t.SampleHRHelperIdentity,
		"entra-app:6e5d4c3b-2a19-4f08-8e7d-6c5b4a392817",
	} {
		if !slices.Contains(hr[0].Keys, want) {
			t.Errorf("keys %v lack %s", hr[0].Keys, want)
		}
	}
	for _, o := range out.Observations {
		for _, k := range o.Keys {
			if _, ok := schema.ParseKey(k); !ok {
				t.Errorf("key %q does not parse", k)
			}
		}
	}
	if gapReason(out, GapStudioPending) != "" {
		t.Error("nothing waits")
	}
	// Researcher keeps only its own platform key.
	r := byFingerprint(out.Observations)["platform:agent-365:manifest/researcher"][0]
	equal(t, "researcher keys", r.Keys, []string{"platform:agent-365:manifest/researcher"})
}

// With Copilot Studio absent from the run, no Copilot Studio agent waits: they
// keep records of their own and nothing is named pending.
func TestSync_NoCopilotStudioInTheRunNamesNothingPending(t *testing.T) {
	out := run(t, a3t.Sample(), connectortest.View{})
	if r := gapReason(out, GapStudioPending); r != "" {
		t.Errorf("gap %s with reason %q", GapStudioPending, r)
	}
	fps := byFingerprint(out.Observations)
	if len(fps["platform:entra-agent-id:"+a3t.SampleHRHelperIdentity]) != 2 {
		t.Error("the HR helper has no record of its own")
	}
}

// While the copilot-studio connector read in the run, a Copilot Studio agent it
// did not find waits for its record rather than making records that would
// outlive the join.
func TestSync_ACopilotStudioAgentWaitsForItsRecord(t *testing.T) {
	out := run(t, a3t.Sample(), studioView())
	fps := byFingerprint(out.Observations)
	if len(fps) != 4 {
		t.Errorf("%d records: the sales agent, Researcher, Northwind's agent and the identity with no package", len(fps))
	}
	if len(fps["platform:entra-agent-id:"+a3t.SampleHRHelperIdentity]) != 0 {
		t.Error("the waiting agent made a record")
	}
	if gapReason(out, GapStudioPending) == "" {
		t.Error("no pending gap")
	}

	out = run(t, a3t.Sample(), studioView(hrStudio))
	if len(byFingerprint(out.Observations)["platform:copilot-studio:"+hrStudio]) != 2 {
		t.Error("the found agent has no record")
	}
	if gapReason(out, GapStudioPending) != "" {
		t.Error("pending after it was found")
	}
}

// An identity no package names is a record of its own, with its owners and
// sponsors as people; a group or an app among them is no person.
func TestSync_AnIdentityWithNoPackageIsItsOwnRecord(t *testing.T) {
	out := run(t, a3t.Sample(), connectortest.View{})
	orphan := byFingerprint(out.Observations)["platform:entra-agent-id:"+a3t.SampleOrphanIdentity]
	if len(orphan) != 1 {
		t.Fatalf("%d observations, want one person who is both owner and sponsor", len(orphan))
	}
	o := orphan[0]
	if o.Name != "Invoice reconciler" || o.Person != "priya@corp.test" || o.Evidence["platform"] != "entra-agent-id" ||
		o.Evidence["identity_state"] != "disabled" || o.Evidence["blueprint"] != "55556666-cccc-7777-dddd-8888eeee9999" {
		t.Errorf("observation %+v", o)
	}
	equal(t, "roles", list(o.Evidence["person_roles"]), []string{"owner", "sponsor"})
	if !slices.Contains(o.Keys, "entra-app:8a7f6e5d-4c3b-4a2a-8a9f-8e7d6c5b4a39") {
		t.Errorf("keys %v", o.Keys)
	}
	for _, obs := range out.Observations {
		if obs.Person == "hr-team@corp.test" {
			t.Error("a group sponsor is a person")
		}
	}
}

// The registry and Entra Agent ID list agents wherever they run. HR helper was built with
// Copilot Studio, the sales agent with Agent Builder, and Researcher is Microsoft's own.
// Nothing says where Northwind's agent and the identity with no package run.
func TestSync_SaysWhichRuntimesAreNotNamed(t *testing.T) {
	want := []string{"platform:agent-365:bot/" + a3t.SampleNorthwindBot, "platform:entra-agent-id:" + a3t.SampleOrphanIdentity}
	for name, view := range map[string]connectortest.View{"alone": {}, "with Copilot Studio": studioView(hrStudio)} {
		got := slices.Clone(run(t, a3t.Sample(), view).RuntimeNotNamed)
		slices.Sort(got)
		equal(t, name+": runtime not named", got, want)
	}
}

// The registry's platform is the product that built an agent, or a place it is made for, such
// as teams or web. Only a product that runs what it builds says where the agent runs, and one
// of the agent's packages is enough to say it.
func TestAgent_NamesRuntime(t *testing.T) {
	type names struct{ publisher, platform string } // as the registry spells them
	for _, tc := range []struct {
		packages  []names // of one agent
		bot       string  // the Copilot Studio source found the bot "studio"
		builtWith string
		want      bool
	}{
		{[]names{{"custom", "Copilot Studio"}}, "", "copilot-studio", true},
		{[]names{{"external", "Microsoft 365 Copilot Agent Builder"}}, "", "microsoft-365-copilot-agent-builder", true},
		{[]names{{"custom", ""}}, "studio", "", true},
		{[]names{{"microsoft", ""}}, "", "", true},
		{[]names{{"microsoft", "web"}}, "", "web", true},
		{[]names{{"custom", "teams"}, {"shared", "Copilot Studio"}}, "", "copilot-studio", true},
		{[]names{{"external", ""}}, "other", "", false},
		{[]names{{"external", "web"}}, "", "web", false},
		{[]names{{"custom", "teams"}, {"shared", "web"}}, "", "teams", false},
		{[]names{{"shared", "Something New"}}, "", "something-new", false},
	} {
		var pkgs []*pkg
		for _, n := range tc.packages {
			k := &pkg{ID: flexString("P_" + n.publisher), Type: flexString(n.publisher), Platform: flexString(n.platform), ManifestID: "m-1"}
			if tc.bot != "" {
				k.bots = []string{tc.bot}
			}
			pkgs = append(pkgs, k)
		}
		p := &pass{studio: map[string][]string{"studio": {"env/studio"}}}
		a := p.reconcile(pkgs, nil, &tally{gaps: map[string]string{}})[0]
		if a.builtWith != tc.builtWith || a.namesRuntime() != tc.want {
			t.Errorf("%v, bot %q: built with %q, runtime named %v, want %q and %v", tc.packages, tc.bot, a.builtWith, a.namesRuntime(), tc.builtWith, tc.want)
		}
	}
}

// Coverage names what the pass could not see: the registry refusing, agents with
// no identity, and sponsors the app may not read. Identities are still read.
func TestSync_NamesItsGaps(t *testing.T) {
	f := a3t.Sample()
	f.Unlicensed, f.SponsorsForbidden = true, true
	out := run(t, f, connectortest.View{})
	equal(t, "gaps", gapNames(out), []string{GapUnlicensed, GapWithoutIdentity, GapSponsorsUnread})
	if gapReason(out, GapUnlicensed) != connector.CodeNotLicensed || gapReason(out, GapSponsorsUnread) != connector.CodeMissingPermission {
		t.Errorf("gaps %v", out.Gaps)
	}
	fps := byFingerprint(out.Observations)
	if len(fps) != 3 {
		t.Errorf("%d records, want the three identities", len(fps))
	}
	for _, list := range fps {
		for _, o := range list {
			if slices.Contains(o.Evidence["person_roles"].([]string), "sponsor") {
				t.Error("a sponsor was read")
			}
		}
	}

	f = a3t.Sample()
	f.IdentitiesForbidden = true
	out = run(t, f, connectortest.View{})
	equal(t, "gaps", gapNames(out), []string{GapIdentitiesUnread, GapWithoutIdentity})
	if gapReason(out, GapIdentitiesUnread) != connector.CodeMissingPermission {
		t.Errorf("reason %q", gapReason(out, GapIdentitiesUnread))
	}
	if n := len(byFingerprint(out.Observations)); n != 4 {
		t.Errorf("%d records, want the registry's agents", n)
	}
}

// The registry offers descriptions, instructions and conversation starters;
// none is kept.
func TestSync_NoInstructionsOrContentAreKept(t *testing.T) {
	out := run(t, a3t.Sample(), connectortest.View{})
	raw, err := json.Marshal(out.Observations)
	if err != nil {
		t.Fatal(err)
	}
	for _, planted := range []string{"PLANTED", "salaries", "handbook", "days of leave", "account details", "user-123"} {
		if strings.Contains(string(raw), planted) {
			t.Errorf("%q was kept", planted)
		}
	}
}

// A pass only reads, and asks for one token.
func TestSync_OnlyReads(t *testing.T) {
	f := a3t.Sample()
	run(t, f, connectortest.View{})
	posts := 0
	for _, a := range f.Asked() {
		if strings.HasPrefix(a, "POST ") {
			posts++
			if a != "POST /"+a3t.SampleTenant+"/oauth2/v2.0/token" {
				t.Errorf("post %q", a)
			}
		}
	}
	if posts != 1 {
		t.Errorf("%d posts", posts)
	}
	asked := f.Asked()
	if !slices.Contains(asked, "GET /v1.0/copilot/admin/catalog/packages/P_5f8b2c3d-hr-helper") {
		t.Error("the bot package's details were not read")
	}
	// The list names no owners, so a declarative agent's details are read too.
	if !slices.Contains(asked, "GET /v1.0/copilot/admin/catalog/packages/P_19ae1zz1-56bc-505a-3d42-156df75a4xxy") {
		t.Error("an agent with no owner in the list did not have its details read")
	}
}

// A wrong secret fails the pass rather than reporting nothing.
func TestSync_AWrongSecretFailsThePass(t *testing.T) {
	s := serve(t, a3t.Sample())
	in := input(s, connectortest.View{})
	in.Credential = map[string]string{"client_secret": "wrong"}
	_, err := New().Sync(context.Background(), in)
	p := connector.ProblemOf(err)
	if err == nil || p.Code != connector.CodeCredentialRefused {
		t.Fatalf("err %v, problem %+v", err, p)
	}
}

func testGraph(t *testing.T, url string) *graph {
	t.Helper()
	c := connectortest.Client()
	base, err := c.BaseURL(url)
	if err != nil {
		t.Fatal(err)
	}
	return &graph{client: c, base: base, token: staticToken("t")}
}

// A next link off Graph's own origin is not followed.
func TestList_RefusesANextLinkElsewhere(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"value":[{"id":"a"}],"@odata.nextLink":"https://elsewhere.test/v1.0/next"}`))
	}))
	t.Cleanup(srv.Close)
	g := testGraph(t, srv.URL)
	_, err := g.list(context.Background(), "/v1.0/x", "/v1.0/x", nil, 10, func(json.RawMessage) bool { return true })
	if !errors.Is(err, errLinks) {
		t.Errorf("err %v", err)
	}
}

// A next link that repeats is not followed forever.
func TestList_StopsOnARepeatedNextLink(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"value":[],"@odata.nextLink":"` + srv.URL + `/v1.0/x?$skiptoken=same"}`))
	}))
	t.Cleanup(srv.Close)
	g := testGraph(t, srv.URL)
	_, err := g.list(context.Background(), "/v1.0/x", "/v1.0/x", nil, 10, func(json.RawMessage) bool { return true })
	if !errors.Is(err, errLinks) {
		t.Errorf("err %v", err)
	}
}

// A source that fails is a gap and the other is still reported; both failing
// fails the pass. A package whose details fail keeps its list's values.
func TestSync_ASourceThatFailsIsAGap(t *testing.T) {
	f := a3t.Sample()
	f.IdentitiesFail = true
	out := run(t, f, connectortest.View{})
	if gapReason(out, GapIdentitiesUnread) == "" || len(byFingerprint(out.Observations)) != 4 {
		t.Errorf("gaps %v, %d records", out.Gaps, len(byFingerprint(out.Observations)))
	}

	f = a3t.Sample()
	f.RegistryFail = true
	out = run(t, f, connectortest.View{})
	equal(t, "gaps", gapNames(out), []string{GapRegistryUnread, GapWithoutIdentity})
	if gapReason(out, GapRegistryUnread) != connector.CodeProviderError || len(byFingerprint(out.Observations)) != 3 {
		t.Errorf("gaps %v, %d records", out.Gaps, len(byFingerprint(out.Observations)))
	}

	f = a3t.Sample()
	f.RegistryFail, f.IdentitiesFail = true, true
	if _, err := New().Sync(context.Background(), input(serve(t, f), connectortest.View{})); err == nil {
		t.Error("both sources failing did not fail the pass")
	}

	f = a3t.Sample()
	f.DetailsForbidden = true
	out = run(t, f, connectortest.View{})
	if gapReason(out, GapDetailsUnread) != connector.CodeMissingPermission || gapReason(out, GapUnlicensed) != "" {
		t.Errorf("gaps %v", out.Gaps)
	}

	f = a3t.Sample()
	f.OwnersGone = true
	out = run(t, f, connectortest.View{})
	if gapReason(out, GapOwnersUnread) != "" {
		t.Error("an identity deleted mid-pass is no refusal")
	}
	hr := byFingerprint(out.Observations)["platform:entra-agent-id:"+a3t.SampleHRHelperIdentity]
	// The registry still names its own owner.
	if len(hr) != 2 || hr[0].Person != "dana@corp.test" || hr[1].Person != "hr.owner@corp.test" {
		t.Errorf("hr %+v", hr)
	}
}

// An access token from an az session is read the same way, and an identity list
// Graph refuses (403) is a gap, never a failed pass.
func TestSync_AzTokenRefusedForIdentitiesIsAGap(t *testing.T) {
	f := a3t.Sample()
	f.IdentitiesForbidden = true
	s := serve(t, f)
	in := connectortest.Input(map[string]string{"tenant_id": a3t.SampleTenant}, map[string]string{"access_token": a3t.SampleToken})
	in.Endpoints = map[string]string{"login": s.URL, "graph": s.URL}
	out, err := New().Sync(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	connectortest.Check(t, New().Info(), out)
	if gapReason(out, GapIdentitiesUnread) != connector.CodeMissingPermission {
		t.Errorf("gaps %v", out.Gaps)
	}
	if len(out.Observations) == 0 {
		t.Error("the registry was not read")
	}
	for _, a := range f.Asked() {
		if strings.HasPrefix(a, "POST ") {
			t.Errorf("a token was asked for: %s", a)
		}
	}
}

// Packages of one manifest are one agent; an id the fingerprint cannot spell is
// hashed; availability nobody gave is no status.
func TestReconcile_ManifestsIDsAndStatus(t *testing.T) {
	p := &pass{tenant: a3t.SampleTenant, studio: map[string][]string{}}
	tl := &tally{gaps: map[string]string{}}
	pkgs := []*pkg{
		{ID: "P_a", Type: "shared", ManifestID: "M-1", AvailableTo: "some", DisplayName: "Planner"},
		{ID: "P_b", Type: "custom", ManifestID: "m-1", AvailableTo: "all", DisplayName: "Planner"},
		{ID: "P with a space", Type: "custom", DisplayName: "Odd"},
	}
	agents := p.reconcile(pkgs, nil, tl)
	if len(agents) != 2 {
		t.Fatalf("%d agents", len(agents))
	}
	byName := map[string]*agent{}
	for _, a := range agents {
		byName[a.name] = a
	}
	if byName["Planner"].fingerprint != "platform:agent-365:manifest/m-1" || byName["Planner"].status != "available" {
		t.Errorf("planner %+v", byName["Planner"])
	}
	equal(t, "publishers", byName["Planner"].publishers, []string{"custom", "shared"})
	if !strings.HasPrefix(byName["Odd"].fingerprint, "platform:agent-365:package/sha256-") || byName["Odd"].status != "" {
		t.Errorf("odd %+v", byName["Odd"])
	}
}

// A value Graph spells oddly costs that value, not the agent.
func TestPkg_OddValuesCostThemselvesOnly(t *testing.T) {
	var p pkg
	if err := json.Unmarshal([]byte(`{"id":"P_x","version":3,"requestStatus":{"x":1},"supportedHosts":["Copilot",7],"isBlocked":null,"elementTypes":["Bots"]}`), &p); err != nil {
		t.Fatal(err)
	}
	if string(p.Version) != "3" || string(p.RequestStatus) != "" || p.IsBlocked.set || !p.isAgent() {
		t.Errorf("pkg %+v", p)
	}
	equal(t, "hosts", []string(p.SupportedHosts), []string{"Copilot"})
	_, user := directoryObject{Type: "#microsoft.graph.user", UPN: "guest_partner.test#EXT#@acme.onmicrosoft.com"}.address()
	if !user {
		t.Error("a user with no address the schema takes is counted as left out")
	}
}

// Malformed settings are refused before anything is sent, naming the setting.
func TestSync_RefusesBadSettings(t *testing.T) {
	s := serve(t, a3t.Sample())
	cases := map[string]func(in *connector.Input){
		"tenant":  func(in *connector.Input) { in.Settings["tenant_id"] = "not-a-guid" },
		"client":  func(in *connector.Input) { delete(in.Settings, "client_id") },
		"no cred": func(in *connector.Input) { in.Credential = map[string]string{} },
	}
	for name, mutate := range cases {
		in := input(s, connectortest.View{})
		mutate(&in)
		_, err := New().Sync(context.Background(), in)
		p := connector.ProblemOf(err)
		if err == nil || p.Code != connector.CodeNotConnected {
			t.Errorf("%s: %v", name, err)
		}
	}
	if len(s.Fake.Asked()) != 0 {
		t.Errorf("asked %v", s.Fake.Asked())
	}
}

func runner(log *bytes.Buffer, s *a3t.Server) *connector.Runner {
	r := &connector.Runner{
		Client:    connectortest.Options(),
		Now:       func() time.Time { return connectortest.Now },
		Endpoints: map[string]string{"login": s.URL, "graph": s.URL},
	}
	if log != nil {
		r.Log = slog.New(slog.NewTextHandler(log, &slog.HandlerOptions{Level: slog.LevelDebug}))
	}
	return r
}

func TestRunner_UsesTheTenant(t *testing.T) {
	s := serve(t, a3t.Sample())
	results, err := runner(nil, s).Run(context.Background(), []connector.Job{{Connector: New(), Settings: settings(), Credential: secret()}})
	if err != nil {
		t.Fatal(err)
	}
	res := results[0]
	if res.Status != connector.StatusPartial || res.Problem != nil || res.Phase != 2 {
		t.Fatalf("status %q phase %d problem %+v", res.Status, res.Phase, res.Problem)
	}
	if len(res.Output.Observations) != 6 {
		t.Fatalf("%d observations", len(res.Output.Observations))
	}
	connectortest.Check(t, New().Info(), res.Output)
	if res.Output.Observations[0].Connector != ID {
		t.Errorf("connector %q", res.Output.Observations[0].Connector)
	}
}

// A refused credential is a failed pass with credential_refused, and neither the
// problem nor the log holds a secret or a token.
func TestRunner_ARefusedCredentialFailsWithoutLeaking(t *testing.T) {
	s := serve(t, a3t.Sample())
	for name, job := range map[string]connector.Job{
		"secret": {Settings: settings(), Credential: map[string]string{"client_secret": "wrong-secret-value"}},
		"token":  {Settings: map[string]string{"tenant_id": a3t.SampleTenant}, Credential: map[string]string{"access_token": "wrong-token-value"}},
	} {
		var buf bytes.Buffer
		job.Connector = New()
		results, err := runner(&buf, s).Run(context.Background(), []connector.Job{job})
		if err != nil {
			t.Fatal(err)
		}
		res := results[0]
		if res.Status != connector.StatusFailed || res.Problem == nil || res.Problem.Code != connector.CodeCredentialRefused {
			t.Fatalf("%s: status %q, problem %+v", name, res.Status, res.Problem)
		}
		for _, v := range []string{"wrong-secret-value", "wrong-token-value", a3t.SampleClientSecret, a3t.SampleToken} {
			if strings.Contains(res.Problem.Message, v) || strings.Contains(buf.String(), v) {
				t.Errorf("%s: %q reached the problem or the log", name, v)
			}
		}
	}
}

// A healthy tenant with nothing in it is used, not failed.
func TestRunner_AnEmptyTenantIsUsed(t *testing.T) {
	f := a3t.Sample()
	f.Empty = true
	s := serve(t, f)
	results, err := runner(nil, s).Run(context.Background(), []connector.Job{{Connector: New(), Settings: settings(), Credential: secret()}})
	if err != nil {
		t.Fatal(err)
	}
	res := results[0]
	if res.Status != connector.StatusUsed || res.Output == nil || res.Output.Read < 1 || len(res.Output.Observations) != 0 {
		t.Fatalf("status %q, output %+v, problem %+v", res.Status, res.Output, res.Problem)
	}
	connectortest.Check(t, New().Info(), res.Output)
}

const azToken = `{"accessToken":"eyJfake-az-access-token","expiresOn":"2026-12-15 10:00:00.000000","subscription":"s","tenant":"` + a3t.SampleTenant + `","tokenType":"Bearer"}`

const (
	azLine  = "az account get-access-token --resource https://graph.microsoft.com --output json"
	azCloud = "az cloud show --query name --output tsv"
)

func TestDetect_AzToken(t *testing.T) {
	env := connectortest.FakeEnv{
		Path:   map[string]string{"az": "/usr/bin/az"},
		Output: map[string][]byte{azLine: []byte(azToken), azCloud: []byte("AzureCloud\n")},
	}
	a, err := New().Detect(context.Background(), env.Env())
	if err != nil {
		t.Fatal(err)
	}
	if !a.Detected || a.Credential["access_token"] != "eyJfake-az-access-token" || len(a.Credential) != 1 {
		t.Errorf("availability %+v", a)
	}
	if a.Settings["tenant_id"] != a3t.SampleTenant || len(a.Settings) != 1 {
		t.Errorf("settings %v", a.Settings)
	}
	if a.From != "az account get-access-token" || strings.Contains(a.From, "eyJ") {
		t.Errorf("from %q", a.From)
	}
	spec := New().Info().Spec
	if f, why := connector.CheckSettings(spec, a.Settings, a.Credential); f != "" {
		t.Errorf("detected values do not fit the spec: %s %s", f, why)
	}
	if connector.FormOf(spec, a.Credential) != "access_token" {
		t.Error("the credential is not the access_token form")
	}
}

func TestDetect_FamilyVariablesWinOverAz(t *testing.T) {
	env := connectortest.FakeEnv{
		Vars: map[string]string{
			"TRUSTABL_ENTRA_TENANT_ID":     a3t.SampleTenant,
			"TRUSTABL_ENTRA_CLIENT_ID":     a3t.SampleClientID,
			"TRUSTABL_ENTRA_CLIENT_SECRET": a3t.SampleClientSecret,
		},
		Output: map[string][]byte{azLine: []byte(azToken), azCloud: []byte("AzureCloud\n")},
	}
	a, err := New().Detect(context.Background(), env.Env())
	if err != nil {
		t.Fatal(err)
	}
	if !a.Detected || a.Credential["client_secret"] != a3t.SampleClientSecret || len(a.Credential) != 1 {
		t.Errorf("availability %+v", a)
	}
	if a.Settings["tenant_id"] != a3t.SampleTenant || a.Settings["client_id"] != a3t.SampleClientID || len(a.Settings) != 2 {
		t.Errorf("settings %v", a.Settings)
	}
	if a.From != "TRUSTABL_ENTRA_CLIENT_SECRET" || strings.Contains(a.From, a3t.SampleClientSecret) {
		t.Errorf("from %q", a.From)
	}
	spec := New().Info().Spec
	if f, why := connector.CheckSettings(spec, a.Settings, a.Credential); f != "" {
		t.Errorf("detected values do not fit the spec: %s %s", f, why)
	}
	// Two of the three is not the family: az answers.
	delete(env.Vars, "TRUSTABL_ENTRA_CLIENT_ID")
	a, _ = New().Detect(context.Background(), env.Env())
	if a.Credential["access_token"] == "" {
		t.Errorf("availability %+v", a)
	}
}

func TestDetect_AzFailsQuietly(t *testing.T) {
	cases := map[string]connectortest.FakeEnv{
		"bad json":   {Output: map[string][]byte{azLine: []byte("not json")}},
		"signed out": {Output: map[string][]byte{azLine: []byte(`{"error":"login"}`)}},
		"no az":      {},
	}
	for name, env := range cases {
		a, err := New().Detect(context.Background(), env.Env())
		if err != nil || a.Detected || len(a.Credential) != 0 || a.From != "" {
			t.Errorf("%s: %+v, %v", name, a, err)
		}
	}
}

// The token of an az that is set up for another Microsoft cloud is not taken.
func TestDetect_AzOfAnotherCloud(t *testing.T) {
	env := connectortest.FakeEnv{Output: map[string][]byte{azLine: []byte(azToken), azCloud: []byte("AzureUSGovernment\n")}}
	a, err := New().Detect(context.Background(), env.Env())
	if err != nil || a.Detected || a.Credential != nil || a.Settings != nil || a.Note == "" {
		t.Fatalf("availability %+v, %v", a, err)
	}
}

// Detect reads only the shared Entra variables, never the connector's own,
// which the detection layer reads.
func TestDetect_ReadsOnlyTheEntraFamily(t *testing.T) {
	env := connectortest.FakeEnv{}.Env()
	env.Vars = func(key string) (string, bool) {
		if !strings.HasPrefix(key, "TRUSTABL_ENTRA_") {
			t.Errorf("Detect read the variable %s", key)
		}
		return "", false
	}
	if _, err := New().Detect(context.Background(), env); err != nil {
		t.Fatal(err)
	}
}

// The same Copilot Studio bot in two environments is not guessed at: the
// registry agent keeps its own record and the pass names the gap.
func TestSync_ABotInTwoEnvironmentsIsNotJoined(t *testing.T) {
	other := "default-other/" + a3t.SampleHRHelperBot
	out := run(t, a3t.Sample(), studioView(hrStudio, other))
	fps := byFingerprint(out.Observations)
	if len(fps["platform:copilot-studio:"+hrStudio]) != 0 || len(fps["platform:copilot-studio:"+other]) != 0 {
		t.Error("the registry agent was joined to one of two environments")
	}
	if len(fps["platform:entra-agent-id:"+a3t.SampleHRHelperIdentity]) == 0 {
		t.Error("the registry agent lost its own record")
	}
	if gapReason(out, GapStudioAmbiguous) != connector.CodePartial {
		t.Errorf("gaps %v", out.Gaps)
	}
	if gapReason(out, GapStudioPending) != "" {
		t.Errorf("an ambiguous agent is not pending: %v", out.Gaps)
	}

	// One environment only: joined as before, and no gap.
	out = run(t, a3t.Sample(), studioView(hrStudio))
	if gapReason(out, GapStudioAmbiguous) != "" {
		t.Errorf("gaps %v", out.Gaps)
	}
}

// One identity whose owners answer 500 keeps the identity list: the others
// keep their records and owners, and the pass names the gap.
func TestSync_OneFailedOwnersListKeepsTheOtherIdentities(t *testing.T) {
	f := a3t.Sample()
	f.OwnersFail = a3t.SampleSalesIdentity
	out := run(t, f, connectortest.View{})
	if gapReason(out, GapIdentitiesUnread) != "" {
		t.Errorf("the identity list was thrown away: %v", out.Gaps)
	}
	if gapReason(out, GapOwnersUnread) == "" {
		t.Errorf("gaps %v", out.Gaps)
	}
	fps := byFingerprint(out.Observations)
	hr := fps["platform:entra-agent-id:"+a3t.SampleHRHelperIdentity]
	if len(hr) != 2 {
		t.Errorf("HR helper kept %d observations, want its owner and sponsor", len(hr))
	}
	if len(fps["platform:entra-agent-id:"+a3t.SampleOrphanIdentity]) == 0 {
		t.Error("an identity with no package lost its record")
	}
}

// A package id that is not an opaque id is not put in a path: no details call
// is made for it, and it counts toward the details gap.
func TestSync_ABadPackageIDMakesNoDetailsCall(t *testing.T) {
	var mu sync.Mutex
	var asked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		asked = append(asked, r.URL.EscapedPath())
		mu.Unlock()
		switch {
		case strings.HasSuffix(r.URL.Path, "/oauth2/v2.0/token"):
			_, _ = w.Write([]byte(`{"access_token":"t","expires_in":3600}`))
		case r.URL.Path == packagesPath:
			_, _ = w.Write([]byte(`{"value":[
				{"id":"a/b","type":"custom","displayName":"One","elementTypes":["bot"]},
				{"id":"..","type":"custom","displayName":"Two","elementTypes":["bot"]},
				{"id":"P_ok.1","type":"custom","displayName":"Three","elementTypes":["bot"]}]}`))
		case r.URL.Path == identitiesPath:
			_, _ = w.Write([]byte(`{"value":[]}`))
		default:
			_, _ = w.Write([]byte(`{"elementDetails":[]}`))
		}
	}))
	t.Cleanup(srv.Close)
	in := connectortest.Input(settings(), secret())
	in.Endpoints = map[string]string{"login": srv.URL, "graph": srv.URL}
	out, err := New().Sync(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if gapReason(out, GapDetailsUnread) == "" {
		t.Errorf("gaps %v", out.Gaps)
	}
	var details []string
	for _, a := range asked {
		if strings.HasPrefix(a, packagesPath+"/") {
			details = append(details, a)
		}
	}
	if len(details) != 1 || details[0] != packagesPath+"/P_ok.1" {
		t.Errorf("details calls %q, want only the valid id, escaped once", details)
	}
	for _, good := range []string{"P_ok.1", "P_4e7a1b2c-hr-helper-shared", "a-b_c"} {
		if !packageIDShape.MatchString(good) {
			t.Errorf("%q refused", good)
		}
	}
	for _, bad := range []string{"", ".", "..", "a/b", "a b", "a%2Fb", "../x", ".hidden"} {
		if packageIDShape.MatchString(bad) {
			t.Errorf("%q accepted", bad)
		}
	}
}

// A second identity stands in for a first one Graph did not list; none listed
// leaves the identity unlinked.
func TestReconcile_ASecondIdentityStandsInForAMissingFirst(t *testing.T) {
	const first, second = "aaaaaaaa-1111-4111-8111-aaaaaaaaaaaa", "bbbbbbbb-2222-4222-8222-bbbbbbbbbbbb"
	pkgs := func() []*pkg {
		return []*pkg{
			{ID: "P_a", Type: "custom", ManifestID: "m-1", DisplayName: "Planner", AgentIdentityID: first},
			{ID: "P_b", Type: "shared", ManifestID: "m-1", DisplayName: "Planner", AgentIdentityID: second},
		}
	}
	p := &pass{tenant: a3t.SampleTenant, studio: map[string][]string{}}
	tl := &tally{gaps: map[string]string{}}
	i2 := &identity{ID: second, people: map[string]map[string]bool{"dana@corp.test": {"owner": true}}}
	agents := p.reconcile(pkgs(), []*identity{i2}, tl)
	var planner *agent
	for _, a := range agents {
		if a.name == "Planner" {
			planner = a
		}
	}
	if planner == nil || planner.identity != i2 || !i2.linked {
		t.Fatalf("second identity not attached: %+v linked %v", planner, i2.linked)
	}

	lone := &identity{ID: "cccccccc-3333-4333-8333-cccccccccccc", people: map[string]map[string]bool{}}
	p.reconcile(pkgs(), []*identity{lone}, tl)
	if lone.linked {
		t.Error("an identity no package names was linked")
	}
}

// An agent with more people than one record keeps gives up sponsors before an
// owner, whatever their addresses.
func TestObservations_OwnersAreKeptFirst(t *testing.T) {
	people := map[string]map[string]bool{"zoe@corp.test": {"owner": true}}
	for i := range maxPeople {
		people[string(rune('a'+i))+"@corp.test"] = map[string]bool{"sponsor": true}
	}
	a := &agent{fingerprint: "platform:" + PlatformIdentity + ":" + a3t.SampleOrphanIdentity, platform: PlatformIdentity,
		agentID: a3t.SampleOrphanIdentity, name: "Planner", identity: &identity{people: people}}
	obs, dropped := a.observations(time.Now())
	if len(obs) != maxPeople || dropped != 1 {
		t.Fatalf("%d observations, %d dropped, want %d and 1", len(obs), dropped, maxPeople)
	}
	if last := obs[len(obs)-1]; last.Person != "zoe@corp.test" {
		t.Errorf("last person %q, want the owner", last.Person)
	}
}

// A pass whose time ends after it read something returns what it read, so the
// Runner can add its timeout gap; one that read nothing fails.
func TestSync_ATimeoutAfterReadingKeepsTheOutput(t *testing.T) {
	f := a3t.Sample()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	inner := a3t.Handler(f)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, packagesPath+"/") {
			cancel() // the pass's time ends once the lists are read
		}
		inner.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	in := connectortest.Input(settings(), secret())
	in.Endpoints = map[string]string{"login": srv.URL, "graph": srv.URL}
	out, err := New().Sync(ctx, in)
	if err != nil || out == nil || out.Read == 0 {
		t.Fatalf("out %+v, err %v", out, err)
	}

	done, stop := context.WithCancel(context.Background())
	stop()
	if _, err := New().Sync(done, in); err == nil {
		t.Error("a pass that read nothing did not fail")
	}
}

// A client secret of spaces is no secret: detection treats it as unset.
func TestDetect_ABlankSecretIsUnset(t *testing.T) {
	env := connectortest.FakeEnv{
		Vars: map[string]string{
			"TRUSTABL_ENTRA_TENANT_ID":     a3t.SampleTenant,
			"TRUSTABL_ENTRA_CLIENT_ID":     a3t.SampleClientID,
			"TRUSTABL_ENTRA_CLIENT_SECRET": " \n ",
		},
	}
	a, err := New().Detect(context.Background(), env.Env())
	if err != nil {
		t.Fatal(err)
	}
	if a.Detected {
		t.Errorf("availability %+v", a)
	}
	env.Vars["TRUSTABL_ENTRA_CLIENT_SECRET"] = "  " + a3t.SampleClientSecret + "\n"
	a, _ = New().Detect(context.Background(), env.Env())
	if a.Credential["client_secret"] != a3t.SampleClientSecret {
		t.Errorf("availability %+v", a)
	}
}
