package m365_test

import (
	"context"
	"testing"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connector/connectortest"
	"github.com/trustabl/shadow-ai/connectors/entra/entratest"
	"github.com/trustabl/shadow-ai/connectors/internal/goldentest"
	"github.com/trustabl/shadow-ai/connectors/m365"
)

// detectEnv is a machine with vars, whose client sends every request to fake
// (or is nil). FakeEnv's own client would reach Microsoft, so it is replaced.
func detectEnv(t *testing.T, fake *entratest.Fake, vars map[string]string) connector.Env {
	t.Helper()
	env := connectortest.FakeEnv{GOOS: "linux", Home: "/home/test", Vars: vars}.Env()
	env.Client = nil
	if fake != nil {
		env.Client = goldentest.RoutedClient(t, fake.Handler())
	}
	return env
}

func azureVars() map[string]string {
	return map[string]string{
		"AZURE_TENANT_ID":     entratest.DemoTenant,
		"AZURE_CLIENT_ID":     entratest.DemoClientID,
		"AZURE_CLIENT_SECRET": secret,
	}
}

// The Entra family's variables come first, Azure's own after, and the stand-in
// validates what was found.
func TestDetect(t *testing.T) {
	fake := entratest.Demo(secret, connectortest.Now)
	tok := fake.IssueToken()
	vars := azureVars()
	vars["TRUSTABL_ENTRA_TENANT_ID"] = entratest.DemoTenant
	vars["TRUSTABL_ENTRA_ACCESS_TOKEN"] = tok
	av, err := m365.New().Detect(context.Background(), detectEnv(t, fake, vars))
	if err != nil || !av.Detected || !av.Validated || av.From != "TRUSTABL_ENTRA_ACCESS_TOKEN" || av.Credential["access_token"] != tok {
		t.Fatalf("family: %+v, %v", av, err)
	}
	if f, why := connector.CheckSettings(m365.New().Info().Spec, av.Settings, av.Credential); why != "" {
		t.Errorf("what was found fails the spec: %s %s", f, why)
	}

	av, err = m365.New().Detect(context.Background(), detectEnv(t, fake, azureVars()))
	if err != nil || !av.Validated || av.From != "AZURE_CLIENT_SECRET" || av.Settings["client_id"] != entratest.DemoClientID || av.Credential["client_secret"] != secret {
		t.Fatalf("azure: %+v, %v", av, err)
	}
}

// A login for another cloud than Microsoft's public one is not taken, as in the Entra
// connector.
func TestDetect_AnotherCloud(t *testing.T) {
	fake := entratest.Demo(secret, connectortest.Now)
	vars := azureVars()
	vars["AZURE_AUTHORITY_HOST"] = "https://login.microsoftonline.us"
	av, err := m365.New().Detect(context.Background(), detectEnv(t, fake, vars))
	if err != nil || av.Detected || av.Credential != nil || av.Note == "" {
		t.Fatalf("availability %+v, %v", av, err)
	}
	if reqs := fake.Requests(); len(reqs) != 0 {
		t.Errorf("requests %v", reqs)
	}
}

// A credential Microsoft refuses comes back found, with the problem.
func TestDetect_Refused(t *testing.T) {
	fake := entratest.Demo("another-client-secret-value", connectortest.Now)
	av, err := m365.New().Detect(context.Background(), detectEnv(t, fake, azureVars()))
	if p := connector.ProblemOf(err); err == nil || p.Code != connector.CodeCredentialRefused {
		t.Fatalf("error %v", err)
	}
	if !av.Detected || av.Validated {
		t.Errorf("availability %+v", av)
	}
}

// A credential without its tenant is not returned, and with no client nothing is
// checked.
func TestDetect_IncompleteAndUnchecked(t *testing.T) {
	vars := azureVars()
	delete(vars, "AZURE_TENANT_ID")
	av, err := m365.New().Detect(context.Background(), detectEnv(t, nil, vars))
	if err != nil || av.Detected || av.Credential != nil {
		t.Fatalf("found %+v, %v", av, err)
	}
	av, err = m365.New().Detect(context.Background(), detectEnv(t, nil, azureVars()))
	if err != nil || !av.Detected || av.Validated {
		t.Fatalf("no client: %+v, %v", av, err)
	}
}

// Nothing found, or only the connector's own variables, finds nothing, and no
// request is made.
func TestDetect_NothingFound(t *testing.T) {
	fake := entratest.Demo(secret, connectortest.Now)
	for name, vars := range map[string]map[string]string{
		"empty": nil,
		"own": {
			"TRUSTABL_M365_TENANT_ID":     entratest.DemoTenant,
			"TRUSTABL_M365_CLIENT_ID":     entratest.DemoClientID,
			"TRUSTABL_M365_CLIENT_SECRET": secret,
		},
	} {
		t.Run(name, func(t *testing.T) {
			av, err := m365.New().Detect(context.Background(), detectEnv(t, fake, vars))
			if err != nil || av.Detected || av.Credential != nil || av.From != "" {
				t.Fatalf("found %+v, %v", av, err)
			}
		})
	}
	if reqs := fake.Requests(); len(reqs) != 0 {
		t.Errorf("requests %v", reqs)
	}
}
