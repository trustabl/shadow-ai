package run

import (
	"context"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connector/connectortest"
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
