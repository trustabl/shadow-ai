package run

import (
	"context"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connectors/copilotstudio"
	"github.com/trustabl/shadow-ai/connectors/copilotstudio/copilotstudiotest"
	"github.com/trustabl/shadow-ai/connectors/entra/entratest"
	"github.com/trustabl/shadow-ai/connectors/m365"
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
