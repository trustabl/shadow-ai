package agent365

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connector/connectortest"
	a3t "github.com/trustabl/shadow-ai/connectors/agent365/agent365test"
	"github.com/trustabl/shadow-ai/schema"
)

const (
	ownerID = "ce4770b3-70b2-4a38-a242-76631e9f7408" // hr.owner@corp.test
	samID   = "c8e256da-843d-4005-acdd-74ede0a23b01"
	goneID  = "00000000-1111-4222-8333-444444444444"
)

// answering runs a pass against the sample, with the paths in answers served as
// given, and returns what each request asked for.
func answering(t *testing.T, f *a3t.Fake, answers map[string]string) (*connector.Output, []*http.Request) {
	t.Helper()
	var mu sync.Mutex
	var asked []*http.Request
	inner := a3t.Handler(f)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		asked = append(asked, r.Clone(context.Background()))
		mu.Unlock()
		if body, ok := answers[r.URL.Path]; ok {
			_, _ = w.Write([]byte(body))
			return
		}
		inner.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	in := connectortest.Input(settings(), secret())
	in.Endpoints = map[string]string{"login": srv.URL, "graph": srv.URL}
	out, err := New().Sync(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	connectortest.Check(t, New().Info(), out)
	return out, asked
}

// registryOnly answers a tenant with these packages and no agent identity.
func registryOnly(packages ...string) map[string]string {
	return map[string]string{
		identitiesPath: `{"value":[]}`,
		packagesPath:   `{"value":[` + strings.Join(packages, ",") + `]}`,
	}
}

// packageOwnedBy is a list entry with these owners, each written type:id.
func packageOwnedBy(id string, owners ...string) string {
	var list []string
	for _, o := range owners {
		kind, oid, _ := strings.Cut(o, ":")
		list = append(list, fmt.Sprintf(`{"resourceType":%q,"resourceId":%q}`, kind, oid))
	}
	return fmt.Sprintf(`{"id":%q,"displayName":%q,"manifestId":%q,"elementTypes":["declarativeAgent"],"owners":[%s]}`,
		id, id, id, strings.Join(list, ","))
}

func record(t *testing.T, out *connector.Output, manifest string) []schema.Observation {
	t.Helper()
	obs := byFingerprint(out.Observations)["platform:agent-365:manifest/"+manifest]
	if len(obs) == 0 {
		t.Fatalf("no record for %s", manifest)
	}
	return obs
}

// The registry's own owners are tied to an agent, from the list or from the
// details, and each user is looked up once. A group is an owner the report
// cannot name, so its agent is not checked rather than unowned.
func TestSync_RegistryOwners(t *testing.T) {
	answers := registryOnly(
		packageOwnedBy("listed", "user:"+ownerID, "group:team-1"),
		packageOwnedBy("again", "user:"+strings.ToUpper(ownerID)),
		packageOwnedBy("detailed"),
		packageOwnedBy("grouped", "group:team-1"),
		packageOwnedBy("gone", "user:"+goneID),
	)
	answers[packagesPath+"/detailed"] = `{"owners":[{"resourceId":"c8e256da-843d-4005-acdd-74ede0a23b01","resourceType":"user"}]}`
	for _, id := range []string{"listed", "again", "grouped", "gone"} {
		answers[packagesPath+"/"+id] = `{}`
	}
	out, asked := answering(t, a3t.Sample(), answers)

	for manifest, want := range map[string]string{"listed": "hr.owner@corp.test", "again": "hr.owner@corp.test", "detailed": "sam@corp.test"} {
		o := record(t, out, manifest)
		if len(o) != 1 || o[0].Person != want || o[0].Role != schema.RoleIdentity {
			t.Errorf("%s: %+v, want %s", manifest, o, want)
			continue
		}
		equal(t, "roles", list(o[0].Evidence["person_roles"]), []string{"owner"})
	}
	equal(t, "not read", out.OwnerNotRead, []string{"platform:agent-365:manifest/grouped"})
	// Only the agent whose one owner is gone has nobody to name.
	equal(t, "gaps", gapNames(out), []string{GapWithoutIdentity})

	users := map[string]int{}
	for _, r := range asked {
		if id, ok := strings.CutPrefix(r.URL.Path, userPath); ok {
			users[id]++
			if r.URL.Query().Get("$select") != "id,mail,userPrincipalName" {
				t.Errorf("query %q", r.URL.RawQuery)
			}
		}
	}
	if len(users) != 3 || users[ownerID] != 1 || users[samID] != 1 || users[goneID] != 1 {
		t.Errorf("users asked %v", users)
	}
}

// An owner this cannot read is not silent, and its id never reaches a path.
func TestSync_AnOwnerThatIsNoUserOrGroup(t *testing.T) {
	out, asked := answering(t, a3t.Sample(), registryOnly(
		packageOwnedBy("odd-id", "user:../me"), packageOwnedBy("odd-kind", "device:"+goneID)))
	if gapReason(out, GapUnreadable) != connector.CodePartial {
		t.Errorf("gaps %v", out.Gaps)
	}
	for _, r := range asked {
		if strings.HasPrefix(r.URL.Path, "/v1.0/users") {
			t.Errorf("asked %s", r.URL.Path)
		}
	}
}

// One pass looks up at most maxUsers owners, and says so.
func TestSync_OwnersOverTheLimit(t *testing.T) {
	var owners []string
	for i := range maxUsers + 1 {
		owners = append(owners, fmt.Sprintf("user:00000000-0000-4000-8000-%012d", i))
	}
	answers := registryOnly(packageOwnedBy("crowd", owners...))
	answers[packagesPath+"/crowd"] = `{}`
	out, asked := answering(t, a3t.Sample(), answers)
	n := 0
	for _, r := range asked {
		if strings.HasPrefix(r.URL.Path, userPath) {
			n++
		}
	}
	if n != maxUsers || gapReason(out, GapOverLimit) != connector.CodeLimitReached {
		t.Errorf("%d users asked, gaps %v", n, out.Gaps)
	}
}

// An app without User.ReadBasic.All gets people with no address: that is a gap
// of its own, not a value left out.
func TestSync_PeopleWithoutAddress(t *testing.T) {
	f := a3t.Sample()
	f.UsersForbidden = true
	out := run(t, f, connectortest.View{})
	equal(t, "gaps", gapNames(out), []string{GapWithoutIdentity, GapPeopleWithoutAddress})
	if gapReason(out, GapPeopleWithoutAddress) != connector.CodeMissingPermission {
		t.Errorf("gaps %v", out.Gaps)
	}
	for _, o := range out.Observations {
		if o.Person != "" {
			t.Errorf("%s: %s", o.Name, o.Person)
		}
	}
	// A user looked up by id that has neither counts the same.
	answers := registryOnly(packageOwnedBy("bare", "user:"+ownerID))
	answers[packagesPath+"/bare"] = `{}`
	answers[userPath+ownerID] = `{"id":"x","mail":null,"userPrincipalName":null}`
	out, _ = answering(t, a3t.Sample(), answers)
	if gapReason(out, GapPeopleWithoutAddress) != connector.CodeMissingPermission || gapReason(out, connector.GapValuesLeftOut) != "" {
		t.Errorf("gaps %v", out.Gaps)
	}
}

// A group that sponsors an identity nobody else is named for leaves its owner
// not checked.
func TestSync_AGroupSponsorIsNotNoOwner(t *testing.T) {
	people := "/v1.0/servicePrincipals/" + a3t.SampleSalesIdentity + "/microsoft.graph.agentIdentity/"
	out, _ := answering(t, a3t.Sample(), map[string]string{
		packagesPath:        `{"value":[]}`,
		people + "owners":   `{"value":[]}`,
		people + "sponsors": `{"value":[{"@odata.type":"#microsoft.graph.group","id":"g"}]}`,
	})
	equal(t, "not read", out.OwnerNotRead, []string{"platform:entra-agent-id:" + a3t.SampleSalesIdentity})
}

// The registry's category decides a package's status when it is one this knows.
func TestReconcile_CatalogStatus(t *testing.T) {
	for _, tc := range []struct {
		pkgs []*pkg
		want string
	}{
		{[]*pkg{{CatalogStatus: "draft", AvailableTo: "all"}}, "draft"},
		{[]*pkg{{CatalogStatus: "notActivated", AvailableTo: "all"}}, "not-activated"},
		{[]*pkg{{CatalogStatus: "notAvailable", AvailableTo: "all"}}, "unavailable"},
		{[]*pkg{{CatalogStatus: "blocked", AvailableTo: "all"}}, "blocked"},
		{[]*pkg{{CatalogStatus: "available", AvailableTo: "none", IsBlocked: flexBool{set: true, value: true}}}, "available"},
		{[]*pkg{{CatalogStatus: "unknownFutureValue", AvailableTo: "all"}}, "available"},
		{[]*pkg{{CatalogStatus: "draft"}, {CatalogStatus: "available"}}, "available"},
		{[]*pkg{{CatalogStatus: "available"}, {CatalogStatus: "blocked"}}, "blocked"},
		{[]*pkg{{CatalogStatus: "draft"}, {CatalogStatus: "notActivated"}}, "not-activated"},
	} {
		for i, k := range tc.pkgs {
			k.ID, k.ManifestID = flexString(fmt.Sprintf("P_%d", i)), "m"
		}
		p := &pass{tenant: a3t.SampleTenant, studio: map[string][]string{}}
		agents := p.reconcile(tc.pkgs, nil, &tally{gaps: map[string]string{}})
		if len(agents) != 1 || agents[0].status != tc.want {
			t.Errorf("want %s, got %+v", tc.want, agents[0])
		}
	}
}

// Graph names the newer categories only to a request that asks, so the list and
// the details ask.
func TestSync_AsksForEveryCatalogStatus(t *testing.T) {
	_, asked := answering(t, a3t.Sample(), nil)
	n := 0
	for _, r := range asked {
		if strings.HasPrefix(r.URL.Path, packagesPath) {
			n++
			if r.Header.Get("Prefer") != "include-unknown-enum-members" {
				t.Errorf("%s: Prefer %q", r.URL.Path, r.Header.Get("Prefer"))
			}
		}
	}
	if n < 3 {
		t.Errorf("%d registry requests", n)
	}
}

// A pass whose time ends while it reads who owns the packages keeps them. When
// it ends while it reads their bots it does not, since an agent built in Copilot
// Studio would then show twice.
func TestSync_ATimeoutInTheDetails(t *testing.T) {
	for _, tc := range []struct {
		endsAt, gap string
		records     int
	}{
		{"P_own", GapDetailsUnread, 2},
		{"P_bot", GapRegistryUnread, 0},
	} {
		answers := registryOnly(
			`{"id":"P_own","manifestId":"own","elementTypes":["declarativeAgent"]}`,
			`{"id":"P_bot","manifestId":"bot","elementTypes":["bot"]}`,
		)
		answers[packagesPath+"/P_bot"], answers[packagesPath+"/P_own"] = `{}`, `{}`
		ctx, cancel := context.WithCancel(context.Background())
		inner := a3t.Handler(a3t.Sample())
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, tc.endsAt) {
				cancel()
				return
			}
			if body, ok := answers[r.URL.Path]; ok {
				_, _ = w.Write([]byte(body))
				return
			}
			inner.ServeHTTP(w, r)
		}))
		in := connectortest.Input(settings(), secret())
		in.Endpoints = map[string]string{"login": srv.URL, "graph": srv.URL}
		out, err := New().Sync(ctx, in)
		srv.Close()
		cancel()
		if err != nil {
			t.Fatalf("%s: %v", tc.endsAt, err)
		}
		if len(out.Observations) != tc.records || gapReason(out, tc.gap) == "" {
			t.Errorf("%s: %d records, gaps %v", tc.endsAt, len(out.Observations), out.Gaps)
		}
	}
}

// An entry that fits no kind of agent is said, not dropped in silence. An agent
// can come under the service's other name for its kind.
func TestSync_RegistryEntriesThisDoesNotKnow(t *testing.T) {
	answers := registryOnly(
		`{"id":"P_tab","manifestId":"tab","elementTypes":["staticTab"]}`,
		`{"id":"P_u","manifestId":"u","governanceMetadata":"Unmanaged"}`,
		`{"id":"P_a","manifestId":"a","governanceMetadata":"AIApp"}`,
		`{"id":"P_d","manifestId":"d","elementTypes":["DeclarativeCopilots"]}`,
	)
	answers[packagesPath+"/P_u"], answers[packagesPath+"/P_a"], answers[packagesPath+"/P_d"] = `{}`, `{}`, `{}`
	out, _ := answering(t, a3t.Sample(), answers)
	if gapReason(out, GapRegistryUnknown) != connector.CodePartial {
		t.Errorf("gaps %v", out.Gaps)
	}
	var got []string
	for f := range byFingerprint(out.Observations) {
		got = append(got, f)
	}
	slices.Sort(got)
	equal(t, "records", got, []string{"platform:agent-365:manifest/a", "platform:agent-365:manifest/d", "platform:agent-365:manifest/u"})
}
