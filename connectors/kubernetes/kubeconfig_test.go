package kubernetes_test

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connector/connectortest"
	"github.com/trustabl/shadow-ai/connectors/kubernetes"
	"github.com/trustabl/shadow-ai/connectors/kubernetes/kubetest"
	"github.com/trustabl/shadow-ai/detect"
	"github.com/trustabl/shadow-ai/detect/detecttest"
)

func b64(b []byte) string { return base64.StdEncoding.EncodeToString(b) }

// kubeconfigText is a kubeconfig with the context lab, which reads the cluster
// lab-cluster as the user reader. clusterExtra and userYAML are lines of those
// two maps, indented to match.
func kubeconfigText(server, caPEM, clusterExtra, userYAML string) string {
	return fmt.Sprintf(`apiVersion: v1
kind: Config
current-context: lab
contexts:
- name: lab
  context:
    cluster: lab-cluster
    user: reader
- name: orphan
  context:
    cluster: lab-cluster
    user: nobody
- name: lost
  context:
    cluster: nowhere
    user: reader
clusters:
- name: lab-cluster
  cluster:
    server: %s
    certificate-authority-data: %s
%s
users:
- name: reader
  user:
%s
`, server, b64([]byte(caPEM)), clusterExtra, userYAML)
}

func writeKubeconfig(t *testing.T, text string) string {
	t.Helper()
	return kubetest.File(t, "config", []byte(text))
}

func kubeSettings(path string) map[string]string {
	return map[string]string{"kubeconfig": path}
}

func TestSync_KubeconfigToken(t *testing.T) {
	s := kubetest.NewServer(kubetest.Sample())
	defer s.Close()
	path := writeKubeconfig(t, kubeconfigText(s.URL, string(s.CAPEM()), "", "    token: "+kubetest.SampleToken))
	out := mustSync(t, kubeSettings(path), nil)
	if len(out.Observations) != 3 {
		t.Fatalf("observations = %d", len(out.Observations))
	}
	// The name is the context's cluster.
	if got := out.Observations[0].Source; got != "cluster:lab-cluster" {
		t.Errorf("source = %q", got)
	}

	// A named context wins over the current one, and the name setting over both.
	settings := kubeSettings(path)
	settings["name"] = "prod-1"
	settings["context"] = "lab"
	out = mustSync(t, settings, nil)
	if got := out.Observations[0].Source; got != "cluster:prod-1" {
		t.Errorf("source = %q", got)
	}

	// A cluster name that does not fit is made to.
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	odd := strings.ReplaceAll(string(data), "lab-cluster", "arn:aws:eks:us-east-1:123456789012:cluster/Prod_One")
	out = mustSync(t, kubeSettings(writeKubeconfig(t, odd)), nil)
	if got := out.Observations[0].Source; got != "cluster:arn-aws-eks-us-east-1-123456789012-cluster-prod-one" {
		t.Errorf("source = %q", got)
	}
}

// A tokenFile is relative to the kubeconfig's folder, and read each pass.
// The read says which cluster it was, also when no agent is in it.
func TestSync_SaysWhichClusterItRead(t *testing.T) {
	s := kubetest.NewServer(kubetest.Fixture{Token: kubetest.SampleToken})
	defer s.Close()
	settings := kubeSettings(writeKubeconfig(t, kubeconfigText(s.URL, string(s.CAPEM()), "", "    token: "+kubetest.SampleToken)))
	if out := mustSync(t, settings, nil); len(out.Observations) != 0 || out.ClusterRead != "lab-cluster" {
		t.Errorf("read %q, found %+v", out.ClusterRead, out.Observations)
	}
	settings["name"] = "prod-1"
	if out := mustSync(t, settings, nil); out.ClusterRead != "prod-1" {
		t.Errorf("read %q", out.ClusterRead)
	}
}

func TestSync_KubeconfigTokenFile(t *testing.T) {
	s := kubetest.NewServer(kubetest.Sample())
	defer s.Close()
	path := writeKubeconfig(t, kubeconfigText(s.URL, string(s.CAPEM()), "", "    tokenFile: reader.token"))
	tokenPath := filepath.Join(filepath.Dir(path), "reader.token")
	if err := os.WriteFile(tokenPath, []byte(kubetest.SampleToken+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out := mustSync(t, kubeSettings(path), nil); len(out.Observations) != 3 {
		t.Fatalf("observations = %d", len(out.Observations))
	}
	if err := os.WriteFile(tokenPath, []byte("replaced-token"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := sync(t, kubeSettings(path), nil)
	if code := problemCode(t, err); code != connector.CodeCredentialRefused {
		t.Errorf("code = %s", code)
	}
}

// The authority and the user's certificate may be files beside the kubeconfig.
func TestSync_KubeconfigRelativeFiles(t *testing.T) {
	s := kubetest.NewServer(kubetest.Sample())
	defer s.Close()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "ca.crt"), s.CAPEM(), 0o600); err != nil {
		t.Fatal(err)
	}
	text := strings.Replace(kubeconfigText(s.URL, "x", "", "    token: "+kubetest.SampleToken),
		"certificate-authority-data: "+b64([]byte("x")), "certificate-authority: ca.crt", 1)
	path := filepath.Join(dir, "config")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	if out := mustSync(t, kubeSettings(path), nil); len(out.Observations) != 3 {
		t.Fatalf("observations = %d", len(out.Observations))
	}
}

// A user with a client certificate and key reaches an API server that asks for
// one, through the one WithTLS call that also trusts the cluster's authority.
func TestSync_KubeconfigClientCertificate(t *testing.T) {
	cert := kubetest.NewCertificate(t)
	f := kubetest.Sample()
	f.Token = "" // the certificate is the proof
	s := kubetest.NewUnstartedServer(f)
	s.TLS = &tls.Config{ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: cert.Pool}
	s.StartTLS()
	defer s.Close()

	user := "    client-certificate-data: " + b64(cert.CertPEM) + "\n    client-key-data: " + b64(cert.KeyPEM)
	path := writeKubeconfig(t, kubeconfigText(s.URL, string(s.CAPEM()), "", user))
	if out := mustSync(t, kubeSettings(path), nil); len(out.Observations) != 3 {
		t.Fatalf("observations = %d", len(out.Observations))
	}

	// With only a token, the handshake is refused: the server wants the certificate.
	path = writeKubeconfig(t, kubeconfigText(s.URL, string(s.CAPEM()), "", "    token: some-token"))
	if _, err := sync(t, kubeSettings(path), nil); err == nil {
		t.Error("a client with no certificate reached a server that requires one")
	}
}

// A half a certificate pair, or a pair that does not match, is refused.
func TestSync_KubeconfigBadCertificateIsRefused(t *testing.T) {
	cert := kubetest.NewCertificate(t)
	other := kubetest.NewCertificate(t)
	s := kubetest.NewServer(kubetest.Sample())
	defer s.Close()
	for name, user := range map[string]string{
		"certificate alone": "    client-certificate-data: " + b64(cert.CertPEM),
		"key alone":         "    client-key-data: " + b64(cert.KeyPEM),
		"mismatch":          "    client-certificate-data: " + b64(cert.CertPEM) + "\n    client-key-data: " + b64(other.KeyPEM),
		"not base64":        "    client-certificate-data: !!!\n    client-key-data: !!!",
	} {
		path := writeKubeconfig(t, kubeconfigText(s.URL, string(s.CAPEM()), "", user))
		_, err := sync(t, kubeSettings(path), nil)
		if code := problemCode(t, err); code != connector.CodeNotConnected {
			t.Errorf("%s: code = %s", name, code)
		}
	}
}

// A login that runs a command is never run: the pass is refused with the hint,
// and no command starts.
func TestSync_ExecPluginIsRefusedWithAHint(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "ran")
	t.Setenv("ACME_KUBE_MARKER", marker)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	s := kubetest.NewServer(kubetest.Sample())
	defer s.Close()
	user := "    exec:\n      apiVersion: client.authentication.k8s.io/v1\n      command: '" + exe +
		"'\n      args:\n      - -test.run=^TestExecMarkerHelper$"
	path := writeKubeconfig(t, kubeconfigText(s.URL, string(s.CAPEM()), "", user))
	_, err = sync(t, kubeSettings(path), nil)
	if code := problemCode(t, err); code != connector.CodeNotConnected {
		t.Fatalf("code = %s", code)
	}
	msg := connector.ProblemOf(err).Message
	if !strings.Contains(msg, "token_file") || strings.Contains(msg, exe) {
		t.Errorf("message = %q", msg)
	}
	if _, statErr := os.Stat(marker); statErr == nil {
		t.Fatal("the exec plugin ran")
	}
}

// TestExecMarkerHelper is what the exec test's command would run, if anything
// ran it: it leaves a marker file. Outside that test it does nothing.
func TestExecMarkerHelper(t *testing.T) {
	if marker := os.Getenv("ACME_KUBE_MARKER"); marker != "" {
		_ = os.WriteFile(marker, []byte("ran"), 0o600)
	}
}

func TestSync_AuthProviderIsRefused(t *testing.T) {
	s := kubetest.NewServer(kubetest.Sample())
	defer s.Close()
	user := "    auth-provider:\n      name: oidc\n      config:\n        id-token: fake-id-token-value"
	path := writeKubeconfig(t, kubeconfigText(s.URL, string(s.CAPEM()), "", user))
	_, err := sync(t, kubeSettings(path), nil)
	if code := problemCode(t, err); code != connector.CodeNotConnected {
		t.Fatalf("code = %s", code)
	}
	if msg := connector.ProblemOf(err).Message; !strings.Contains(msg, "token_file") || strings.Contains(msg, "fake-id-token-value") {
		t.Errorf("message = %q", msg)
	}
}

func TestSync_PasswordLoginIsRefused(t *testing.T) {
	s := kubetest.NewServer(kubetest.Sample())
	defer s.Close()
	path := writeKubeconfig(t, kubeconfigText(s.URL, string(s.CAPEM()), "", "    username: dana\n    password: fake-password-value"))
	_, err := sync(t, kubeSettings(path), nil)
	if code := problemCode(t, err); code != connector.CodeNotConnected {
		t.Fatalf("code = %s", code)
	}
	if msg := connector.ProblemOf(err).Message; strings.Contains(msg, "fake-password-value") {
		t.Errorf("message = %q", msg)
	}
}

func TestSync_InsecureSkipVerifyIsRefused(t *testing.T) {
	s := kubetest.NewServer(kubetest.Sample())
	defer s.Close()
	path := writeKubeconfig(t, kubeconfigText(s.URL, string(s.CAPEM()), "    insecure-skip-tls-verify: true", "    token: "+kubetest.SampleToken))
	_, err := sync(t, kubeSettings(path), nil)
	if code := problemCode(t, err); code != connector.CodeNotConnected {
		t.Fatalf("code = %s", code)
	}
	if msg := connector.ProblemOf(err).Message; !strings.Contains(msg, "token_file") {
		t.Errorf("message = %q", msg)
	}
	// An explicit false is not a refusal.
	path = writeKubeconfig(t, kubeconfigText(s.URL, string(s.CAPEM()), "    insecure-skip-tls-verify: false", "    token: "+kubetest.SampleToken))
	mustSync(t, kubeSettings(path), nil)
}

// A kubeconfig that names no usable context, cluster or user is a refusal, never
// a panic.
func TestSync_MissingContextIsNotConnected(t *testing.T) {
	s := kubetest.NewServer(kubetest.Sample())
	defer s.Close()
	good := kubeconfigText(s.URL, string(s.CAPEM()), "", "    token: "+kubetest.SampleToken)
	noCurrent := strings.Replace(good, "current-context: lab\n", "", 1)
	for name, c := range map[string]struct{ text, context string }{
		"a context the file lacks":    {good, "missing"},
		"a context with no cluster":   {good, "lost"},
		"a context with no user":      {good, "orphan"},
		"no current-context":          {noCurrent, ""},
		"a current-context not there": {strings.Replace(good, "current-context: lab", "current-context: gone", 1), ""},
		"an empty file":               {"", ""},
		"a list for a map":            {"- a\n- b\n", ""},
		"no contexts at all":          {"apiVersion: v1\nkind: Config\n", ""},
		"a cluster with no server":    {strings.Replace(good, "    server: "+s.URL+"\n", "", 1), ""},
		"a user with no login":        {strings.Replace(good, "    token: "+kubetest.SampleToken, "    as: dana", 1), ""},
	} {
		settings := kubeSettings(writeKubeconfig(t, c.text))
		if c.context != "" {
			settings["context"] = c.context
		}
		_, err := sync(t, settings, nil)
		if code := problemCode(t, err); code != connector.CodeNotConnected {
			t.Errorf("%s: code = %s", name, code)
		}
	}
}

// The reader refuses what it was built to refuse, and its error holds nothing
// from the file.
func TestSync_MalformedKubeconfigIsRefused(t *testing.T) {
	const secret = "fake-secret-in-the-file"
	for name, text := range map[string]string{
		"an anchor":      "base: &b\n  token: " + secret + "\nother: *b\n",
		"a tag":          "token: !!binary " + secret + "\n",
		"two documents":  "a: " + secret + "\n---\nb: 2\n",
		"a tab":          "a:\n\tb: " + secret + "\n",
		"deep nesting":   strings.Repeat("- ", 200) + secret + "\n",
		"broken json":    "{\"a\": \"" + secret,
		"unmatched flow": "a: [" + secret + "\n",
	} {
		_, err := sync(t, kubeSettings(writeKubeconfig(t, text)), nil)
		if code := problemCode(t, err); code != connector.CodeNotConnected {
			t.Errorf("%s: code = %s", name, code)
		}
		if strings.Contains(err.Error(), secret) {
			t.Errorf("%s: the file's text is in the error", name)
		}
	}
}

// A kubeconfig may be JSON.
func TestSync_JSONKubeconfig(t *testing.T) {
	s := kubetest.NewServer(kubetest.Sample())
	defer s.Close()
	text := fmt.Sprintf(`{"current-context":"lab","contexts":[{"name":"lab","context":{"cluster":"c","user":"u"}}],
"clusters":[{"name":"c","cluster":{"server":%q,"certificate-authority-data":%q}}],
"users":[{"name":"u","user":{"token":%q}}]}`, s.URL, b64(s.CAPEM()), kubetest.SampleToken)
	if out := mustSync(t, kubeSettings(writeKubeconfig(t, text)), nil); len(out.Observations) != 3 {
		t.Fatalf("observations = %d", len(out.Observations))
	}
}

// A file that is not a regular file, a missing one and one over the cap are
// refused.
func TestSync_KubeconfigFileLimits(t *testing.T) {
	big := writeKubeconfig(t, "a: "+strings.Repeat("x", 1<<20)+"\n")
	for name, path := range map[string]string{
		"a folder":  t.TempDir(),
		"a missing": filepath.Join(t.TempDir(), "none"),
		"too large": big,
	} {
		_, err := sync(t, kubeSettings(path), nil)
		if code := problemCode(t, err); code != connector.CodeNotConnected {
			t.Errorf("%s: code = %s", name, code)
		}
	}
}

func TestSync_KubeconfigAndAPIURLTogetherAreRefused(t *testing.T) {
	s := kubetest.NewServer(kubetest.Sample())
	defer s.Close()
	path := writeKubeconfig(t, kubeconfigText(s.URL, string(s.CAPEM()), "", "    token: "+kubetest.SampleToken))
	for _, extra := range []string{"api_url", "token_file", "ca_file"} {
		settings := kubeSettings(path)
		settings[extra] = "x"
		_, err := sync(t, settings, nil)
		if code := problemCode(t, err); code != connector.CodeNotConnected {
			t.Errorf("%s: code = %s", extra, code)
		}
		if msg := connector.ProblemOf(err).Message; !strings.Contains(msg, "kubeconfig") {
			t.Errorf("%s: message = %q", extra, msg)
		}
	}
}

func TestSync_KubeconfigRefusedToken401(t *testing.T) {
	s := kubetest.NewServer(kubetest.Sample())
	defer s.Close()
	const token = "wrong-kubeconfig-token-1"
	path := writeKubeconfig(t, kubeconfigText(s.URL, string(s.CAPEM()), "", "    token: "+token))
	_, err := sync(t, kubeSettings(path), nil)
	if code := problemCode(t, err); code != connector.CodeCredentialRefused {
		t.Fatalf("code = %s", code)
	}
	if strings.Contains(err.Error(), token) {
		t.Error("the token is in the error")
	}
}

// A redirect is not followed with the token.
func TestSync_RedirectIsNotFollowed(t *testing.T) {
	s := kubetest.NewServer(kubetest.Sample())
	defer s.Close()
	hit := false
	other := kubetest.NewUnstartedServer(kubetest.Fixture{})
	other.Config.Handler = http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hit = true })
	other.StartTLS()
	defer other.Close()
	redirecting := kubetest.NewUnstartedServer(kubetest.Fixture{})
	redirecting.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+r.URL.Path, http.StatusFound)
	})
	redirecting.StartTLS()
	defer redirecting.Close()
	settings := explicit(t, s)
	settings["api_url"] = redirecting.URL
	settings["ca_file"] = redirecting.CAFile(t)
	if _, err := sync(t, settings, nil); err == nil {
		t.Error("a redirect was accepted")
	}
	if hit {
		t.Error("the redirect was followed")
	}
}

func ctx() context.Context { return context.Background() }

func detectEnv(files map[string][]byte, vars map[string]string) connector.Env {
	return connectortest.FakeEnv{GOOS: "linux", Home: "/home/dana", Vars: vars, Files: files}.Env()
}

func homeConfig() string { return filepath.Join("/home/dana", ".kube", "config") }

func TestDetect_CurrentContext(t *testing.T) {
	text := kubeconfigText("https://10.0.0.1:6443", "x", "", "    token: fake-token-in-file")
	c := kubernetes.New()

	// ~/.kube/config by its current context.
	av, err := c.Detect(ctx(), detectEnv(map[string][]byte{homeConfig(): []byte(text)}, nil))
	if err != nil || !av.Detected {
		t.Fatalf("detect = %+v, %v", av, err)
	}
	// Only the file: the read names the cluster, after the context it uses.
	if want := map[string]string{"kubeconfig": homeConfig(), "api_url": "", "token_file": ""}; !maps.Equal(av.Settings, want) {
		t.Errorf("settings = %v", av.Settings)
	}
	if len(av.Credential) != 0 || strings.Contains(av.From+fmt.Sprint(av.Settings), "fake-token-in-file") {
		t.Errorf("a credential value was returned: %+v", av)
	}
	if av.From != "~/.kube/config" {
		t.Errorf("from = %q", av.From)
	}

	// KUBECONFIG's first file wins over the home file.
	env := detectEnv(map[string][]byte{"/etc/kube/a": []byte(text), homeConfig(): []byte(text)}, map[string]string{"KUBECONFIG": "/etc/kube/a:/etc/kube/b"})
	av, _ = c.Detect(ctx(), env)
	if !av.Detected || av.Settings["kubeconfig"] != "/etc/kube/a" || av.From != "KUBECONFIG" {
		t.Errorf("detect = %+v", av)
	}

	// An unreadable KUBECONFIG falls to the home file.
	env = detectEnv(map[string][]byte{homeConfig(): []byte(text)}, map[string]string{"KUBECONFIG": "/missing"})
	av, _ = c.Detect(ctx(), env)
	if !av.Detected || av.Settings["kubeconfig"] != homeConfig() {
		t.Errorf("detect = %+v", av)
	}

	info := c.Info()
	if field, why := connector.CheckSettings(info.Spec, av.Settings, nil); field != "" {
		t.Errorf("the detected settings fail the spec: %s %s", field, why)
	}

	// No current context, a broken file, nothing at all: not detected, no error.
	for name, files := range map[string]map[string][]byte{
		"no current context": {homeConfig(): []byte(strings.Replace(text, "current-context: lab\n", "", 1))},
		"broken":             {homeConfig(): []byte("a: &x\nb: *x\n")},
		"nothing":            nil,
	} {
		av, err := c.Detect(ctx(), detectEnv(files, nil))
		if err != nil || av.Detected {
			t.Errorf("%s: detect = %+v, %v", name, av, err)
		}
	}
}

func TestDetect_InCluster(t *testing.T) {
	vars := map[string]string{"KUBERNETES_SERVICE_HOST": "10.96.0.1", "KUBERNETES_SERVICE_PORT": "443"}
	files := map[string][]byte{
		"/var/run/secrets/kubernetes.io/serviceaccount/token":  []byte("fake-sa-token"),
		"/var/run/secrets/kubernetes.io/serviceaccount/ca.crt": []byte("fake-ca"),
	}
	av, err := kubernetes.New().Detect(ctx(), detectEnv(files, vars))
	if err != nil || !av.Detected {
		t.Fatalf("detect = %+v, %v", av, err)
	}
	want := map[string]string{
		"name":       "in-cluster",
		"api_url":    "https://10.96.0.1:443",
		"token_file": "/var/run/secrets/kubernetes.io/serviceaccount/token",
		"ca_file":    "/var/run/secrets/kubernetes.io/serviceaccount/ca.crt",
	}
	for k, v := range want {
		if av.Settings[k] != v {
			t.Errorf("settings[%s] = %q, want %q", k, av.Settings[k], v)
		}
	}
	if len(av.Credential) != 0 || strings.Contains(av.From+fmt.Sprint(av.Settings), "fake-sa-token") {
		t.Errorf("a credential value was returned: %+v", av)
	}
	if field, why := connector.CheckSettings(kubernetes.New().Info().Spec, av.Settings, nil); field != "" {
		t.Errorf("the detected settings fail the spec: %s %s", field, why)
	}

	// The service's address alone, with no account files, is not enough.
	av, _ = kubernetes.New().Detect(ctx(), detectEnv(nil, vars))
	if av.Detected {
		t.Error("detected with no service account files")
	}
	// A kubeconfig comes first.
	text := kubeconfigText("https://10.0.0.1:6443", "x", "", "    token: t")
	files[homeConfig()] = []byte(text)
	av, _ = kubernetes.New().Detect(ctx(), detectEnv(files, vars))
	if av.Settings["kubeconfig"] == "" {
		t.Errorf("settings = %v", av.Settings)
	}
}

func survey(t *testing.T, m detecttest.Machine) *detect.Plan {
	t.Helper()
	reg, err := connector.NewRegistry(kubernetes.New())
	if err != nil {
		t.Fatal(err)
	}
	plan, err := detect.Survey(t.Context(), detect.Options{Registry: reg, Machine: m.Machine(), Keyring: detecttest.MockKeyring(t)})
	if err != nil {
		t.Fatal(err)
	}
	return plan
}

// A cluster that this tool's own variables name is the one that is read. Nothing else
// has to be on the machine, and a cluster found there is not mixed in.
func TestSurvey_OwnVariables(t *testing.T) {
	const file, address, token = "/kube/config", "https://k8s.corp.test:6443", "/kube/token"
	bare := detecttest.Machine{GOOS: "linux", Home: "/home/dana"}
	home, pod := bare, bare
	home.Files = map[string][]byte{homeConfig(): []byte(kubeconfigText("https://10.0.0.1:6443", "x", "", "    token: t"))}
	pod.Vars = map[string]string{"KUBERNETES_SERVICE_HOST": "10.96.0.1", "KUBERNETES_SERVICE_PORT": "443"}
	pod.Files = map[string][]byte{
		"/var/run/secrets/kubernetes.io/serviceaccount/token":  []byte("fake-sa-token"),
		"/var/run/secrets/kubernetes.io/serviceaccount/ca.crt": []byte("fake-ca"),
	}
	type settings = map[string]string
	for name, c := range map[string]struct {
		on   detecttest.Machine
		own  settings
		want settings // nil when the source is not detected
	}{
		"a kubeconfig":                      {bare, settings{"kubeconfig": file}, settings{"kubeconfig": file}},
		"an address":                        {bare, settings{"api_url": address, "token_file": token}, settings{"api_url": address, "token_file": token}},
		"an address, a kubeconfig found":    {home, settings{"api_url": address, "token_file": token}, settings{"api_url": address, "token_file": token}},
		"a kubeconfig, another found":       {home, settings{"kubeconfig": file}, settings{"kubeconfig": file}},
		"a kubeconfig, in a pod":            {pod, settings{"kubeconfig": file}, settings{"kubeconfig": file}},
		"a context of the kubeconfig found": {home, settings{"context": "prod"}, settings{"context": "prod", "kubeconfig": homeConfig()}},
		// Half of a way: the read then says what is missing. A token file alone names no
		// cluster, so something else has to show that there is one.
		"an address with no token file": {bare, settings{"api_url": address}, settings{"api_url": address}},
		"a token file, one found":       {home, settings{"token_file": token}, settings{"token_file": token}},
		"nothing that names a cluster":  {bare, settings{"name": "lab", "context": "prod", "token_file": token, "registries": "ghcr.io"}, nil},
		"a blank kubeconfig":            {bare, settings{"kubeconfig": "  "}, nil},
		"no variable":                   {bare, nil, nil},
		"no variable, one found":        {home, nil, settings{"kubeconfig": homeConfig()}},
	} {
		t.Run(name, func(t *testing.T) {
			m := c.on
			m.Vars = map[string]string{}
			maps.Copy(m.Vars, c.on.Vars)
			for k, v := range c.own {
				m.Vars[detect.VarName(kubernetes.ID, k)] = v
			}
			plan := survey(t, m)
			status, jobs := plan.Sources[0].Status, plan.Jobs()
			if c.want == nil {
				if len(jobs) != 0 || status != detect.StatusNotDetected {
					t.Errorf("status = %s, jobs = %+v", status, jobs)
				}
				return
			}
			if len(jobs) != 1 {
				t.Fatalf("status = %s, %d jobs", status, len(jobs))
			}
			if got := jobs[0].Settings; !maps.Equal(got, c.want) {
				t.Errorf("settings = %v, want %v", got, c.want)
			}
		})
	}
}

// With only the context given, the kubeconfig found is read by that context. The cluster
// is then named after it, not after the file's current context.
func TestSurvey_AnotherContextNamesItsOwnCluster(t *testing.T) {
	s := kubetest.NewServer(kubetest.Sample())
	defer s.Close()
	text := kubeconfigText(s.URL, string(s.CAPEM()), "", "    token: "+kubetest.SampleToken)
	text = strings.Replace(text, "contexts:\n", "contexts:\n- name: prod\n  context:\n    cluster: prod-cluster\n    user: reader\n", 1)
	text = strings.Replace(text, "clusters:\n", "clusters:\n- name: prod-cluster\n  cluster:\n    server: "+s.URL+"\n    certificate-authority-data: "+b64(s.CAPEM())+"\n", 1)
	home := t.TempDir()
	path := filepath.Join(home, ".kube", "config")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"": "cluster:lab-cluster", "prod": "cluster:prod-cluster"} {
		jobs := survey(t, detecttest.Machine{
			GOOS: "linux", Home: home,
			Vars:  map[string]string{detect.VarName(kubernetes.ID, "context"): name},
			Files: map[string][]byte{path: []byte(text)},
		}).Jobs()
		if len(jobs) != 1 {
			t.Fatalf("context %q: %d jobs", name, len(jobs))
		}
		out := mustSync(t, jobs[0].Settings, nil)
		if got := out.Observations[0].Source; got != want {
			t.Errorf("context %q: source = %q, want %q", name, got, want)
		}
	}
}
