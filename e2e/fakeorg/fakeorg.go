// Package fakeorg starts a stand-in organization for end-to-end tests: every
// built-in connector that has a fake is connected and pointed at it. All the
// servers listen on the loopback address only, so nothing leaves the machine.
// The OpenTelemetry source reads a folder with a trace file in it instead.
//
// Left out on purpose: openai-frontier (it can never connect) and the four
// repo connectors (azure-devops, bitbucket, github, gitlab).
package fakeorg

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"embed"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connector/connectortest"
	"github.com/trustabl/shadow-ai/connectors/a2acards"
	"github.com/trustabl/shadow-ai/connectors/a2acards/a2atest"
	"github.com/trustabl/shadow-ai/connectors/agent365"
	"github.com/trustabl/shadow-ai/connectors/agent365/agent365test"
	"github.com/trustabl/shadow-ai/connectors/agentcore"
	"github.com/trustabl/shadow-ai/connectors/agentcore/agentcoretest"
	"github.com/trustabl/shadow-ai/connectors/agentforce"
	"github.com/trustabl/shadow-ai/connectors/agentforce/agentforcetest"
	"github.com/trustabl/shadow-ai/connectors/chromeenterprise"
	"github.com/trustabl/shadow-ai/connectors/chromeenterprise/chrometest"
	"github.com/trustabl/shadow-ai/connectors/contextforge"
	"github.com/trustabl/shadow-ai/connectors/contextforge/contextforgetest"
	"github.com/trustabl/shadow-ai/connectors/copilotstudio"
	"github.com/trustabl/shadow-ai/connectors/copilotstudio/copilotstudiotest"
	"github.com/trustabl/shadow-ai/connectors/ecs"
	"github.com/trustabl/shadow-ai/connectors/ecs/ecstest"
	"github.com/trustabl/shadow-ai/connectors/entra"
	"github.com/trustabl/shadow-ai/connectors/entra/entratest"
	"github.com/trustabl/shadow-ai/connectors/fleet"
	"github.com/trustabl/shadow-ai/connectors/google"
	"github.com/trustabl/shadow-ai/connectors/google/googletest"
	"github.com/trustabl/shadow-ai/connectors/jaeger"
	"github.com/trustabl/shadow-ai/connectors/jaeger/jaegertest"
	"github.com/trustabl/shadow-ai/connectors/kubernetes"
	"github.com/trustabl/shadow-ai/connectors/kubernetes/kubetest"
	"github.com/trustabl/shadow-ai/connectors/litellm"
	"github.com/trustabl/shadow-ai/connectors/litellm/litellmtest"
	"github.com/trustabl/shadow-ai/connectors/m365"
	"github.com/trustabl/shadow-ai/connectors/n8n"
	"github.com/trustabl/shadow-ai/connectors/n8n/n8ntest"
	"github.com/trustabl/shadow-ai/connectors/okta"
	"github.com/trustabl/shadow-ai/connectors/okta/oktatest"
	"github.com/trustabl/shadow-ai/connectors/onepassword"
	"github.com/trustabl/shadow-ai/connectors/onepassword/onepasswordtest"
	"github.com/trustabl/shadow-ai/connectors/opentelemetry"
	"github.com/trustabl/shadow-ai/connectors/opentelemetry/opentelemetrytest"
	"github.com/trustabl/shadow-ai/connectors/slack"
	"github.com/trustabl/shadow-ai/connectors/slack/slacktest"
	"github.com/trustabl/shadow-ai/connectors/tempo"
	"github.com/trustabl/shadow-ai/connectors/tempo/tempotest"
)

//go:embed testdata/fleet.json
var fleetRecording embed.FS

// Org is the fixture org with every fake running.
type Org struct {
	// Jobs holds one job per connector, connected and pointed at its fake, in connector id order.
	Jobs []connector.Job
	// Endpoints is the one map a connector.Runner takes: endpoint name to fake base URL.
	Endpoints map[string]string
	// Hosts are hosts a runner should know before any pass, if a connector needs them (connector.Runner.Hosts). Nil when none are needed.
	Hosts []string
	// Client is the client options a runner needs for these fakes (connectortest.Options() with Now set to now).
	Client connector.ClientOptions
	// Vendors maps a vendor's own host to the fake that stands in for it.
	// Detection checks a credential it finds with the vendor's own host, and
	// it cannot be given the fakes' addresses as a run's passes are, so a
	// test sends those checks here.
	Vendors map[string]string
	// Folders hold what a source reads from files, where no answer brings it.
	Folders []string
}

// Start starts every fake and returns the org. The fakes stop when the test ends. now is the run's clock: fakes that check token or record times are given it.
func Start(t testing.TB, now time.Time) *Org {
	t.Helper()
	org := &Org{Endpoints: map[string]string{}, Vendors: map[string]string{}}
	org.Client = connectortest.Options()
	org.Client.Now = func() time.Time { return now }

	serve := func(h http.Handler) *httptest.Server {
		s := httptest.NewServer(h)
		t.Cleanup(s.Close)
		return s
	}
	add := func(c connector.Connector, settings, credential map[string]string) {
		org.Jobs = append(org.Jobs, connector.Job{Connector: c, Settings: settings, Credential: credential})
	}

	// a2a-cards: one signed card, read from the host named in the settings.
	signer, err := a2atest.NewSigner()
	if err != nil {
		t.Fatalf("fakeorg: a2a signer: %v", err)
	}
	a2a := serve(a2atest.Handler(signer))
	add(a2acards.New(), map[string]string{"hosts": a2a.URL}, nil)

	// agent-365 and copilot-studio share the endpoint name "login", so one
	// server answers it and hands each request to the fake of the tenant in
	// its path.
	agent365Fake := agent365test.NewServer(agent365test.Sample())
	t.Cleanup(agent365Fake.Close)
	studioFixture := copilotstudiotest.Sample()
	// The sample's production environment has no Dataverse the connector may
	// read. Give it an empty one, so no environment is left unread.
	studioFixture.Environments[copilotstudiotest.SampleProductionEnvironment] = copilotstudiotest.Environment{}
	studio := copilotstudiotest.NewServer(studioFixture)
	t.Cleanup(studio.Close)
	org.Endpoints["login"] = serve(loginRouter(t, map[string]string{
		agent365test.SampleTenant:      agent365Fake.URL,
		copilotstudiotest.SampleTenant: studio.URL,
	})).URL
	org.Endpoints["graph"] = agent365Fake.URL
	org.Endpoints["inventory"] = studio.URL
	add(agent365.New(),
		map[string]string{"tenant_id": agent365test.SampleTenant, "client_id": agent365test.SampleClientID},
		map[string]string{"client_secret": agent365test.SampleClientSecret})

	// agentforce: the org's address is a setting, not an endpoint name.
	force := agentforcetest.NewServer(agentforcetest.Sample())
	t.Cleanup(force.Close)
	add(agentforce.New(),
		map[string]string{"my_domain_url": force.URL, "client_id": agentforcetest.SampleClientID},
		map[string]string{"client_secret": agentforcetest.SampleClientSecret})

	// bedrock-agentcore, and cloud-ecs below, read with an access key, one endpoint name each.
	core := agentcoretest.NewServer(agentcoretest.Sample())
	t.Cleanup(core.Close)
	org.Endpoints["agentcore"] = core.URL
	add(agentcore.New(),
		map[string]string{"regions": agentcoretest.SampleRegion},
		map[string]string{"access_key_id": agentcoretest.SampleAccessKeyID, "secret_access_key": agentcoretest.SampleSecretAccessKey})

	// chrome-enterprise and google-workspace sign in as one service account, so
	// one token endpoint serves both. Its key is made now, never a real one.
	keyJSON, pub := googletest.ServiceAccountKey(t)
	googleSettings := func() map[string]string { return map[string]string{"admin_email": googletest.Admin} }
	googleCred := func() map[string]string { return map[string]string{"service_account_key": keyJSON} }
	workspace := googletest.Demo(pub, now)
	workspace.Delegated = append(workspace.Delegated, chrometest.Scopes...)
	workspaceSrv := serve(workspace.Handler())
	org.Endpoints["google-oauth"] = workspaceSrv.URL
	org.Endpoints["google-admin"] = workspaceSrv.URL
	chrome := chrometest.For(workspace.Issuer, now)
	for name, records := range chrome.Records {
		// Without the machine and the profile that report nothing, which are
		// gaps by design.
		chrome.Records[name] = records[:2]
	}
	org.Endpoints["chrome-management"] = serve(chrome.Handler()).URL
	add(chromeenterprise.New(), googleSettings(), googleCred())

	ecsFake := ecstest.NewServer(withDigests(ecstest.Sample()))
	t.Cleanup(ecsFake.Close)
	org.Endpoints["ecs"] = ecsFake.URL
	add(ecs.New(),
		map[string]string{"regions": ecstest.SampleRegion},
		map[string]string{"access_key_id": ecstest.SampleAccessKeyID, "secret_access_key": ecstest.SampleSecretAccessKey})

	// cluster-kubernetes: the fake serves TLS with its own certificate, which
	// the connector trusts through a CA file.
	kube := kubetest.NewServer(kubetest.Sample())
	t.Cleanup(kube.Close)
	dir := t.TempDir()
	caFile := filepath.Join(dir, "ca.crt")
	tokenFile := filepath.Join(dir, "token")
	if err := os.WriteFile(caFile, kube.CAPEM(), 0o600); err != nil {
		t.Fatalf("fakeorg: %v", err)
	}
	if err := os.WriteFile(tokenFile, []byte(kubetest.SampleToken+"\n"), 0o600); err != nil {
		t.Fatalf("fakeorg: %v", err)
	}
	add(kubernetes.New(),
		map[string]string{"name": "lab", "api_url": kube.URL, "ca_file": caFile, "token_file": tokenFile}, nil)

	// contextforge: the gateway's address is a setting.
	forge := serve(contextforgetest.Handler(contextforgetest.Sample()))
	add(contextforge.New(), map[string]string{"url": forge.URL}, map[string]string{"token": contextforgetest.SampleToken})

	// copilot-studio: the studio fake's own settings and credential.
	studioSettings := studio.Settings()
	studioSettings["dataverse"] += "," + copilotstudiotest.SampleProductionEnvironment + "=" +
		studio.DataverseURL(copilotstudiotest.SampleProductionEnvironment)
	add(copilotstudio.New(), studioSettings, studio.Credential())

	// entra and m365 read one tenant, so they share one fake.
	const entraSecret = "fixture-entra-client-secret-0001"
	tenant := entratest.Demo(entraSecret, now)
	tenantSrv := serve(tenant.Handler())
	org.Endpoints["entra-login"] = tenantSrv.URL
	org.Endpoints["entra-graph"] = tenantSrv.URL + "/v1.0"
	// m365's detection borrows the Entra credential and checks it with
	// Microsoft's own hosts. The tenant fake answers that check too.
	org.Vendors["login.microsoftonline.com"] = tenantSrv.URL
	org.Vendors["graph.microsoft.com"] = tenantSrv.URL
	entraSettings := func() map[string]string {
		return map[string]string{"tenant_id": entratest.DemoTenant, "client_id": entratest.DemoClientID}
	}
	entraSecretCred := func() map[string]string { return map[string]string{"client_secret": entraSecret} }
	add(entra.New(), entraSettings(), entraSecretCred())

	// fleet has no exported fake: a recording of two hosts is replayed.
	rec, err := connectortest.LoadRecording(fleetRecording, "testdata/fleet.json")
	if err != nil {
		t.Fatalf("fakeorg: fleet recording: %v", err)
	}
	fleetSrv := connectortest.NewServer(t, rec)
	add(fleet.New(), map[string]string{"url": fleetSrv.URL}, map[string]string{"token": rec.Token})

	add(google.New(), googleSettings(), googleCred())

	// jaeger, and tempo below: the store's address is a setting.
	const jaegerToken = "fixture-jaeger-token-0001"
	jaegerSrv := jaegertest.Demo(jaegerToken, now)
	t.Cleanup(jaegerSrv.Close)
	add(jaeger.New(), map[string]string{"url": jaegerSrv.URL}, map[string]string{"token": jaegerToken})

	// litellm: the gateway's address is a setting.
	llm := serve(litellmtest.Handler(litellmtest.Sample()))
	add(litellm.New(), map[string]string{"url": llm.URL}, map[string]string{"api_key": litellmtest.SampleAPIKey})

	add(m365.New(), entraSettings(), entraSecretCred())

	// n8n: the instance address is a setting.
	n8nSrv := n8ntest.NewServer(readableN8n(t, n8ntest.Sample()))
	t.Cleanup(n8nSrv.Close)
	add(n8n.New(), map[string]string{"url": n8nSrv.URL}, map[string]string{"api_key": n8ntest.SampleAPIKey})

	// okta: signs in with a P-256 key made now.
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("fakeorg: okta key: %v", err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatalf("fakeorg: okta key: %v", err)
	}
	oktaPEM := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
	org.Endpoints["okta"] = serve(oktatest.Demo(&key.PublicKey, now).Handler()).URL
	add(okta.New(),
		map[string]string{"domain": "acme.okta.com", "client_id": oktatest.DemoClientID},
		map[string]string{"private_key": oktaPEM})

	// onepassword: sam's machine is the one Fleet's recording holds. The key is
	// built in pieces so no key-shaped string sits in a file.
	usageKey := "k2sk" + "_v1_" + "fixturefixture0123456789"
	org.Endpoints["onepassword"] = serve(onepasswordtest.Demo(usageKey, now).Handler()).URL
	add(onepassword.New(), map[string]string{}, map[string]string{"api_key": usageKey})

	// opentelemetry: a folder with one trace file, and the traces and the log records
	// of coding agents. Its agent Support runs in the deployment of the cluster above,
	// and sam's Mac is the one Fleet's recording holds.
	telemetry := t.TempDir()
	files := opentelemetrytest.Logs(now)
	files["traces.jsonl"] = opentelemetrytest.File(now)
	files["coding-agents.jsonl"] = opentelemetrytest.CodingAgents(now)
	for name, lines := range files {
		if err := os.WriteFile(filepath.Join(telemetry, name), []byte(lines), 0o600); err != nil {
			t.Fatalf("fakeorg: %v", err)
		}
	}
	org.Folders = append(org.Folders, telemetry)
	add(opentelemetry.New(), map[string]string{"path": telemetry}, nil)

	// slack: the token is built in pieces so no token-shaped string sits in a file.
	token := "xox" + "p-1234567890-fixture-owner-token-abcdef"
	slackSrv := serve(slacktest.Demo(token, now).Handler())
	org.Endpoints["slack-api"] = slackSrv.URL
	org.Endpoints["slack-audit"] = slackSrv.URL
	add(slack.New(), map[string]string{}, map[string]string{"token": token})

	const tempoUser, tempoPassword, tempoTenant = "fixture-tempo-user-0001", "fixture-tempo-password-0001", "analytics"
	tempoSrv := tempotest.Demo(tempoUser, tempoPassword, tempoTenant, now)
	t.Cleanup(tempoSrv.Close)
	add(tempo.New(), map[string]string{"url": tempoSrv.URL, "tenant": tempoTenant},
		map[string]string{"user": tempoUser, "password": tempoPassword})

	return org
}

// loginRouter answers the login endpoint for several fakes: the first part of
// the path is the tenant, and the request goes to the fake that tenant belongs to.
func loginRouter(t testing.TB, byTenant map[string]string) http.Handler {
	proxies := map[string]*httputil.ReverseProxy{}
	for tenant, base := range byTenant {
		u, err := url.Parse(base)
		if err != nil {
			t.Fatalf("fakeorg: %v", err)
		}
		proxies[tenant] = httputil.NewSingleHostReverseProxy(u)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tenant, _, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
		p, ok := proxies[tenant]
		if !ok {
			http.NotFound(w, r)
			return
		}
		p.ServeHTTP(w, r)
	})
}

// withDigests gives every container an image digest. The sample keeps one task
// still pulling its image, and a task with no digest is a gap by design.
func withDigests(f ecstest.Fixture) ecstest.Fixture {
	const digest = "sha256:" + "7c7c7c7c7c7c7c7c7c7c7c7c7c7c7c7c7c7c7c7c7c7c7c7c7c7c7c7c7c7c7c7c"
	for _, region := range f.Regions {
		for _, tasks := range region.Clusters {
			for _, task := range tasks {
				containers, _ := task["containers"].([]map[string]any)
				for _, c := range containers {
					if _, ok := c["imageDigest"]; !ok {
						c["imageDigest"] = digest
					}
				}
			}
		}
	}
	return f
}

// readableN8n turns the two tools of the n8n sample that the connector cannot
// see into plain ones: a tool that runs another workflow becomes a code tool,
// and a tool whose address is an expression gets a fixed address. Both are
// gaps by design in the sample, and this org reads in full.
func readableN8n(t testing.TB, f n8ntest.Fixture) n8ntest.Fixture {
	raw, err := json.Marshal(f.Workflows)
	if err != nil {
		t.Fatalf("fakeorg: %v", err)
	}
	text := string(raw)
	for from, to := range map[string]string{
		"n8n-nodes-langchain.toolWorkflow": "n8n-nodes-langchain.toolCode",
		"={{ $fromAI('order_url') }}":      "https://orders.corp.test/lookup",
	} {
		text = strings.ReplaceAll(text, from, to)
	}
	if err := json.Unmarshal([]byte(text), &f.Workflows); err != nil {
		t.Fatalf("fakeorg: %v", err)
	}
	return f
}
