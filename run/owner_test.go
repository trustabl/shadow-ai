package run

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connector/connectortest"
	"github.com/trustabl/shadow-ai/connectors/agent365"
	"github.com/trustabl/shadow-ai/connectors/agent365/agent365test"
	"github.com/trustabl/shadow-ai/connectors/copilotstudio"
	"github.com/trustabl/shadow-ai/connectors/copilotstudio/copilotstudiotest"
	"github.com/trustabl/shadow-ai/connectors/entra"
	"github.com/trustabl/shadow-ai/connectors/entra/entratest"
	"github.com/trustabl/shadow-ai/connectors/m365"
	"github.com/trustabl/shadow-ai/schema"
)

// TestDiscover_OwnerNotChecked: Copilot Studio and Microsoft 365 read no
// owner, so an agent only one of them saw says its owner was not checked. It
// never says the agent has none, even when the source was read in full.
func TestDiscover_OwnerNotChecked(t *testing.T) {
	const secret = "test-client-secret-value"
	for _, tc := range []struct {
		name string
		job  func(t *testing.T, o *Options) connector.Job
	}{
		{copilotstudio.ID, func(t *testing.T, o *Options) connector.Job {
			// Only the environment Dataverse reads, so the pass has no gap.
			tenant := copilotstudiotest.Sample()
			tenant.Agents = slices.DeleteFunc(tenant.Agents, func(a map[string]any) bool {
				return a["properties"].(map[string]any)["environmentId"] != copilotstudiotest.SampleDefaultEnvironment
			})
			srv := copilotstudiotest.NewServer(tenant)
			t.Cleanup(srv.Close)
			o.Endpoints = srv.Endpoints()
			return connector.Job{Connector: copilotstudio.New(), Settings: srv.Settings(), Credential: srv.Credential()}
		}},
		{m365.Provider, func(t *testing.T, o *Options) connector.Job {
			srv := httptest.NewServer(entratest.Demo(secret, o.Now).Handler())
			t.Cleanup(srv.Close)
			o.Endpoints = map[string]string{"entra-login": srv.URL, "entra-graph": srv.URL + "/v1.0"}
			return connector.Job{
				Connector:  m365.New(),
				Settings:   map[string]string{"tenant_id": entratest.DemoTenant, "client_id": entratest.DemoClientID},
				Credential: map[string]string{"client_secret": secret},
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o := options(t)
			job := tc.job(t, &o)
			o.Jobs = []connector.Job{job}
			o.Catalog = catalogOf(job.Connector.Info())
			r, err := Discover(context.Background(), o)
			if err != nil {
				t.Fatal(err)
			}
			// A source read in part never says an agent has no owner, so the
			// test needs one read in full.
			if e := entry(t, r.Report, tc.name); e.Status != connector.StatusUsed {
				t.Fatalf("status = %q, gaps %v, want used", e.Status, e.Gaps)
			}
			if len(r.Report.Agents) == 0 {
				t.Fatal("no agents")
			}
			for _, a := range r.Report.Agents {
				if a.Unowned || !slices.Contains(a.NotChecked, "owner") {
					t.Errorf("%s: unowned = %v, not checked = %v, want owner not checked", a.Name, a.Unowned, a.NotChecked)
				}
			}
		})
	}
}

// TestDiscover_EntraOwnerPerApp: Entra names the person who approved an app,
// but nobody when an admin approved it for everyone. That app says its owner
// was not checked, unless another source names one.
func TestDiscover_EntraOwnerPerApp(t *testing.T) {
	const (
		secret   = "test-client-secret-value"
		everyone = "ChatGPT (admin consent for everyone)"
	)
	discover := func(t *testing.T, fakes ...*connectortest.Fake) map[string][]schema.Agent {
		t.Helper()
		o := options(t, fakes...)
		srv := httptest.NewServer(entratest.Demo(secret, o.Now).Handler())
		t.Cleanup(srv.Close)
		o.Endpoints = map[string]string{"entra-login": srv.URL, "entra-graph": srv.URL + "/v1.0"}
		infos := []connector.Info{entra.New().Info()}
		for _, f := range fakes {
			infos = append(infos, f.Info())
		}
		o.Catalog = catalogOf(infos...)
		o.Jobs = append(o.Jobs, connector.Job{
			Connector:  entra.New(),
			Settings:   map[string]string{"tenant_id": entratest.DemoTenant, "client_id": entratest.DemoClientID},
			Credential: map[string]string{"client_secret": secret},
		})
		r, err := Discover(context.Background(), o)
		if err != nil {
			t.Fatal(err)
		}
		if e := entry(t, r.Report, entra.Provider); e.Status != connector.StatusUsed {
			t.Fatalf("status = %q, gaps %v, want used", e.Status, e.Gaps)
		}
		byName := map[string][]schema.Agent{}
		for _, a := range r.Report.Agents {
			byName[a.Name] = append(byName[a.Name], a)
		}
		return byName
	}

	t.Run("entra alone", func(t *testing.T) {
		agents := discover(t)
		if len(agents[everyone]) != 1 {
			t.Fatalf("agents named %q = %d, want 1", everyone, len(agents[everyone]))
		}
		persons := 0
		for name, list := range agents {
			for _, a := range list {
				if name == everyone {
					if a.Owner != nil || a.Unowned || !slices.Contains(a.NotChecked, "owner") {
						t.Errorf("%s: owner = %+v, unowned = %v, not checked = %v, want owner not checked", name, a.Owner, a.Unowned, a.NotChecked)
					}
					continue
				}
				persons++
				if a.Owner == nil || a.Owner.Person == "" || a.Unowned || slices.Contains(a.NotChecked, "owner") {
					t.Errorf("%s: owner = %+v, unowned = %v, not checked = %v, want the person", name, a.Owner, a.Unowned, a.NotChecked)
				}
			}
		}
		if persons == 0 {
			t.Error("no agent of one person")
		}
	})

	t.Run("another source names the owner", func(t *testing.T) {
		f := connectortest.NewFake("acme")
		f.SyncFunc = func(context.Context, connector.Input) (*connector.Output, error) {
			grant := agentObs("agt-1")
			grant.Kind, grant.Layer, grant.AgentType, grant.Name, grant.Fingerprint = schema.KindGrant, 0, "", "", ""
			grant.Role = schema.RoleAccess
			grant.Keys = []string{"platform:entra:" + entratest.DemoChatGPTAppID}
			grant.Attributes = schema.Attributes{"provider": "acme", "client_id": entratest.DemoChatGPTAppID, "person": "kim@corp.test"}
			return &connector.Output{Read: 1, Observations: []schema.Observation{grant}}, nil
		}
		found := false
		for name, list := range discover(t, f) {
			for _, a := range list {
				if slices.Contains(a.Fingerprints, "platform:entra:"+entratest.DemoChatGPTAppID) {
					found = true
					if a.Owner == nil || a.Owner.Person != "kim@corp.test" || slices.Contains(a.NotChecked, "owner") {
						t.Errorf("%s: owner = %+v, not checked = %v, want kim@corp.test", name, a.Owner, a.NotChecked)
					}
				}
			}
		}
		if !found {
			t.Error("the app is not in the report")
		}
	})
}

// TestDiscover_Agent365Owner: Microsoft names the owners and sponsors of an
// agent identity. An owner is the agent's owner, a sponsor only when it has no
// owner, and an agent nobody is named for has no owner only when the source
// was read in full.
func TestDiscover_Agent365Owner(t *testing.T) {
	const (
		hr       = "HR helper"
		sales    = "Acme Sales Agent"
		orphan   = "Invoice reconciler"
		packages = "/v1.0/copilot/admin/catalog/packages"
		none     = `{"value":[]}`
	)
	people := func(id, role string) string {
		return "/v1.0/servicePrincipals/" + id + "/microsoft.graph.agentIdentity/" + role
	}
	registry := func(person string) *schema.Owner {
		return &schema.Owner{Person: person, Via: "registry", Strength: "strong"}
	}
	for _, tc := range []struct {
		name       string
		answers    map[string]string // path: what Graph answers instead of the sample
		status     string
		owners     map[string]*schema.Owner // nil: nobody is named
		notChecked bool                     // the owners left nil are not checked, though read in full
	}{
		{
			name:   "read in part",
			status: connector.StatusPartial,
			owners: map[string]*schema.Owner{
				hr: registry("hr.owner@corp.test"), sales: registry("sam@corp.test"), orphan: registry("priya@corp.test"),
				"Researcher": nil, "Northwind Traders Account Lookup": nil,
			},
		},
		{
			name: "read in full",
			// No package, so every agent has an identity.
			answers: map[string]string{
				packages: none,
				people(agent365test.SampleSalesIdentity, "owners"):    none,
				people(agent365test.SampleSalesIdentity, "sponsors"):  `{"value":[{"@odata.type":"#microsoft.graph.user","mail":"kim@corp.test"}]}`,
				people(agent365test.SampleOrphanIdentity, "owners"):   none,
				people(agent365test.SampleOrphanIdentity, "sponsors"): none,
			},
			status: connector.StatusUsed,
			owners: map[string]*schema.Owner{
				hr: registry("hr.owner@corp.test"), sales: registry("kim@corp.test"), orphan: nil,
			},
		},
		{
			// A group owns it, which the report has no place for.
			name: "owned by a group",
			answers: map[string]string{
				packages: `{"value":[{"id":"P_g","displayName":"Team bot","manifestId":"team-bot","elementTypes":["declarativeAgent"],` +
					`"owners":[{"resourceId":"g","resourceType":"group"}]}]}`,
				packages + "/P_g": `{}`,
				"/v1.0/servicePrincipals/microsoft.graph.agentIdentity": `{"value":[]}`,
			},
			status:     connector.StatusUsed,
			owners:     map[string]*schema.Owner{"Team bot": nil},
			notChecked: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			graph := agent365test.Handler(agent365test.Sample())
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if body, ok := tc.answers[r.URL.Path]; ok {
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(body))
					return
				}
				graph.ServeHTTP(w, r)
			}))
			t.Cleanup(srv.Close)
			o := options(t)
			o.Endpoints = map[string]string{"login": srv.URL, "graph": srv.URL}
			o.Jobs = []connector.Job{{
				Connector:  agent365.New(),
				Settings:   map[string]string{"tenant_id": agent365test.SampleTenant, "client_id": agent365test.SampleClientID},
				Credential: map[string]string{"client_secret": agent365test.SampleClientSecret},
			}}
			o.Catalog = catalogOf(agent365.New().Info())
			r, err := Discover(context.Background(), o)
			if err != nil {
				t.Fatal(err)
			}
			if e := entry(t, r.Report, "agent-365"); e.Status != tc.status {
				t.Fatalf("status = %q, gaps %v, want %s", e.Status, e.Gaps, tc.status)
			}
			if len(r.Report.Agents) != len(tc.owners) {
				t.Errorf("%d agents, want %d", len(r.Report.Agents), len(tc.owners))
			}
			full := tc.status == connector.StatusUsed && !tc.notChecked
			for _, a := range r.Report.Agents {
				want, ok := tc.owners[a.Name]
				if !ok {
					t.Errorf("unexpected agent %q", a.Name)
					continue
				}
				if (a.Owner == nil) != (want == nil) || (want != nil && *a.Owner != *want) {
					t.Errorf("%s: owner = %+v, want %+v", a.Name, a.Owner, want)
				}
				if unowned := want == nil && full; a.Unowned != unowned {
					t.Errorf("%s: unowned = %v, want %v", a.Name, a.Unowned, unowned)
				}
				if notChecked := want == nil && !full; slices.Contains(a.NotChecked, "owner") != notChecked {
					t.Errorf("%s: not checked = %v, want owner in it: %v", a.Name, a.NotChecked, notChecked)
				}
			}
		})
	}
}
