package awsread_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/credentials"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connector/connectortest"
	"github.com/trustabl/shadow-ai/connectors/internal/awsread"
	"github.com/trustabl/shadow-ai/connectors/internal/awsread/awsreadtest"
)

const (
	envKey    = "AKIAENVKEY0000000001"
	envSecret = "env-secret-value-0001"
)

func wantCode(t *testing.T, err error, code string) {
	t.Helper()
	p, ok := err.(*connector.Problem)
	if !ok {
		t.Fatalf("error = %v, want a *connector.Problem with code %s", err, code)
	}
	if p.Code != code {
		t.Fatalf("code = %s (%s), want %s", p.Code, p.Message, code)
	}
	for _, secret := range []string{envKey, envSecret} {
		if strings.Contains(p.Message, secret) {
			t.Fatalf("the problem holds a credential value")
		}
	}
}

func TestCredentials_DefaultChainValidatesWithSTS(t *testing.T) {
	awsreadtest.Isolate(t)
	t.Setenv("AWS_ACCESS_KEY_ID", envKey)
	t.Setenv("AWS_SECRET_ACCESS_KEY", envSecret)
	sts := awsreadtest.NewSTS(t)
	creds, err := awsread.Credentials(context.Background(), awsread.Auth{Region: "us-east-1", STSEndpoint: sts.URL})
	if err != nil {
		t.Fatalf("Credentials: %v", err)
	}
	got, err := creds.Retrieve(context.Background())
	if err != nil || got.AccessKeyID != envKey {
		t.Fatalf("Retrieve = %q, %v; want the environment key", got.AccessKeyID, err)
	}
	if n := sts.CallerIdentityCalls(); n != 1 {
		t.Errorf("GetCallerIdentity calls = %d, want 1", n)
	}
}

func TestCredentials_FailedCallerIdentityIsNotConnected(t *testing.T) {
	awsreadtest.Isolate(t)
	t.Setenv("AWS_ACCESS_KEY_ID", envKey)
	t.Setenv("AWS_SECRET_ACCESS_KEY", envSecret)
	sts := awsreadtest.NewSTS(t)
	sts.Refuse(http.StatusForbidden)
	_, err := awsread.Credentials(context.Background(), awsread.Auth{Region: "us-east-1", STSEndpoint: sts.URL})
	wantCode(t, err, connector.CodeNotConnected)
}

func TestCredentials_NoCredentialAnywhereIsNotConnected(t *testing.T) {
	awsreadtest.Isolate(t)
	sts := awsreadtest.NewSTS(t)
	_, err := awsread.Credentials(context.Background(), awsread.Auth{Region: "us-east-1", STSEndpoint: sts.URL})
	wantCode(t, err, connector.CodeNotConnected)
	if n := sts.CallerIdentityCalls(); n != 0 {
		t.Errorf("STS was called %d times with no credential", n)
	}
}

func TestCredentials_CredentialProcessIsRefused(t *testing.T) {
	paths := awsreadtest.Isolate(t)
	marker := filepath.Join(t.TempDir(), "ran")
	t.Setenv("ACME_AWS_MARKER", marker)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	// The command is the test binary, re-run as a helper that leaves a marker
	// file, so "it never ran" holds on every OS.
	script := `"` + filepath.ToSlash(exe) + `" -test.run=^TestProcessMarkerHelper$`
	cfg := "[default]\ncredential_process = " + script + "\nregion = us-east-1\n"
	if err := os.WriteFile(paths.Config, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	sts := awsreadtest.NewSTS(t)
	_, err = awsread.Credentials(context.Background(), awsread.Auth{Region: "us-east-1", STSEndpoint: sts.URL})
	wantCode(t, err, connector.CodeNotConnected)
	if !strings.Contains(err.Error(), "aws configure export-credentials --format env") {
		t.Errorf("the problem gives no hint: %v", err)
	}
	if _, statErr := os.Stat(marker); statErr == nil {
		t.Fatal("the credential process ran")
	}
}

// TestProcessMarkerHelper is what the credential process would run, if
// anything ran it: it leaves a marker file. Outside that test it does nothing.
func TestProcessMarkerHelper(t *testing.T) {
	if marker := os.Getenv("ACME_AWS_MARKER"); marker != "" {
		_ = os.WriteFile(marker, []byte("ran"), 0o600)
	}
}

func TestCredentials_CredentialProcessThroughSourceProfileIsRefused(t *testing.T) {
	paths := awsreadtest.Isolate(t)
	cfg := "[profile work]\nrole_arn = arn:aws:iam::111122223333:role/reader\nsource_profile = base\n\n[profile base]\ncredential_process = /nonexistent/tool\n"
	if err := os.WriteFile(paths.Config, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := awsread.Credentials(context.Background(), awsread.Auth{Region: "us-east-1", Profile: "work", STSEndpoint: awsreadtest.NewSTS(t).URL})
	wantCode(t, err, connector.CodeNotConnected)
}

func TestCredentials_AssumesTheRole(t *testing.T) {
	awsreadtest.Isolate(t)
	t.Setenv("AWS_ACCESS_KEY_ID", envKey)
	t.Setenv("AWS_SECRET_ACCESS_KEY", envSecret)
	sts := awsreadtest.NewSTS(t)
	creds, err := awsread.Credentials(context.Background(), awsread.Auth{
		Region: "us-east-1", STSEndpoint: sts.URL,
		RoleARN: "arn:aws:iam::111122223333:role/reader", ExternalID: "ext-7",
	})
	if err != nil {
		t.Fatalf("Credentials: %v", err)
	}
	got, err := creds.Retrieve(context.Background())
	if err != nil || got.AccessKeyID != sts.RoleKeyID || got.SessionToken != sts.RoleToken {
		t.Fatalf("Retrieve = %+v, %v; want the role's credentials", got.AccessKeyID, err)
	}
	calls := sts.AssumeCalls()
	if len(calls) != 1 {
		t.Fatalf("AssumeRole calls = %d, want 1 (the provider caches)", len(calls))
	}
	c := calls[0]
	if c.SessionName != "trustabl-discover" || c.ExternalID != "ext-7" || c.RoleARN != "arn:aws:iam::111122223333:role/reader" || c.AccessKeyID != envKey {
		t.Errorf("AssumeRole call = %+v", c)
	}
	if n := sts.CallerIdentityCalls(); n != 0 {
		t.Errorf("GetCallerIdentity calls = %d, want 0 once a role is assumed", n)
	}
}

func TestCredentials_AssumeRoleRefusedIsCredentialRefused(t *testing.T) {
	awsreadtest.Isolate(t)
	sts := awsreadtest.NewSTS(t)
	sts.Refuse(http.StatusForbidden)
	_, err := awsread.Credentials(context.Background(), awsread.Auth{
		Region: "us-east-1", STSEndpoint: sts.URL, RoleARN: "arn:aws:iam::111122223333:role/reader",
		AccessKeyID: envKey, SecretAccessKey: envSecret,
	})
	wantCode(t, err, connector.CodeCredentialRefused)
}

func TestCredentials_KeyNeedsNoSTS(t *testing.T) {
	awsreadtest.Isolate(t)
	sts := awsreadtest.NewSTS(t)
	creds, err := awsread.Credentials(context.Background(), awsread.Auth{
		Region: "eu-west-1", STSEndpoint: sts.URL, AccessKeyID: envKey, SecretAccessKey: envSecret, SessionToken: "tok",
	})
	if err != nil {
		t.Fatalf("Credentials: %v", err)
	}
	got, err := creds.Retrieve(context.Background())
	if err != nil || got.AccessKeyID != envKey || got.SessionToken != "tok" {
		t.Fatalf("Retrieve = %q, %v", got.AccessKeyID, err)
	}
	if sts.CallerIdentityCalls() != 0 || len(sts.AssumeCalls()) != 0 {
		t.Error("a given key called STS")
	}
}

func TestAuthFrom_RefusesHalfAKey(t *testing.T) {
	settings := map[string]string{awsread.SettingRegions: "us-west-2, eu-west-1", awsread.SettingProfile: "ops"}
	for name, cred := range map[string]map[string]string{
		"id only":     {awsread.FieldAccessKeyID: envKey},
		"secret only": {awsread.FieldSecretAccessKey: envSecret},
		"token only":  {awsread.FieldSessionToken: "tok"},
	} {
		_, err := awsread.AuthFrom(connectortest.Input(settings, cred))
		if p, ok := err.(*connector.Problem); !ok || p.Code != connector.CodeNotConnected {
			t.Errorf("%s: error = %v, want not_connected", name, err)
		} else if strings.Contains(p.Message, envKey) || strings.Contains(p.Message, envSecret) {
			t.Errorf("%s: the problem holds a value", name)
		}
	}
	in := connectortest.Input(settings, map[string]string{awsread.FieldAccessKeyID: envKey, awsread.FieldSecretAccessKey: envSecret})
	in.Endpoints = map[string]string{"sts": "http://127.0.0.1:1/"}
	a, err := awsread.AuthFrom(in)
	if err != nil || a.Region != "us-west-2" || a.Profile != "ops" || a.AccessKeyID != envKey || a.STSEndpoint != "http://127.0.0.1:1" {
		t.Errorf("AuthFrom = %+v, %v", a, err)
	}
	if _, err := awsread.AuthFrom(connectortest.Input(map[string]string{}, nil)); err == nil {
		t.Error("no regions was accepted")
	}
}

// verifySigV4 recomputes the request's signature the way AWS would.
func verifySigV4(t *testing.T, r *http.Request, body []byte, key, secret, service, region string) {
	t.Helper()
	if err := awsreadtest.CheckSignature(r, body, key, secret, service, region); err != nil {
		t.Error(err)
	}
}

func TestClient_SignsEveryTry(t *testing.T) {
	var tries atomic.Int32
	var mu sync.Mutex
	var signatures []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		verifySigV4(t, r, body, envKey, envSecret, "bedrock-agentcore", "us-east-1")
		mu.Lock()
		signatures = append(signatures, r.Header.Get("Authorization"))
		mu.Unlock()
		if r.URL.Path != "/runtimes/list" || r.URL.Query().Get("maxResults") != "5" || string(body) != `{"a":1}` || r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("request = %s %s %q", r.Method, r.URL.String(), body)
		}
		if tries.Add(1) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()
	base, _ := url.Parse(srv.URL)
	c := &awsread.Client{
		HTTP:    connectortest.Client(),
		Creds:   credentials.NewStaticCredentialsProvider(envKey, envSecret, ""),
		Service: "bedrock-agentcore", Region: "us-east-1", API: "agentcore", Base: base,
	}
	var out struct{ OK bool }
	err := c.Do(context.Background(), http.MethodPost, "/runtimes/list", "/runtimes/list", url.Values{"maxResults": {"5"}}, []byte(`{"a":1}`), nil, &out)
	if err != nil || !out.OK {
		t.Fatalf("Do = %v, %+v", err, out)
	}
	if tries.Load() != 2 {
		t.Errorf("requests = %d, want 2", tries.Load())
	}
	mu.Lock()
	defer mu.Unlock()
	if len(signatures) == 2 && signatures[0] == "" {
		t.Error("the first try was not signed")
	}
}

// awsRefusal answers every request with status and AWS's error type, in the
// header when header is set and in a JSON 1.1 body otherwise.
func awsRefusal(t *testing.T, status int, kind string, header bool) error {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if header {
			w.Header().Set("X-Amzn-ErrorType", kind)
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"message":"refused"}`))
			return
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{"__type":"` + kind + `","message":"refused"}`))
	}))
	defer srv.Close()
	base, _ := url.Parse(srv.URL)
	c := &awsread.Client{HTTP: connectortest.Client(), Creds: credentials.NewStaticCredentialsProvider(envKey, envSecret, ""),
		Service: "ecs", Region: "us-east-1", API: "ecs", Base: base}
	return c.Do(context.Background(), http.MethodPost, "/", "/ECS.ListClusters", nil, []byte(`{}`), nil, nil)
}

func TestClient_RefusalIsAnAPIError(t *testing.T) {
	err := awsRefusal(t, http.StatusForbidden, "AccessDeniedException", false)
	if !connector.IsStatus(err, http.StatusForbidden) {
		t.Fatalf("error = %v, want a 403", err)
	}
	if got := connector.CodeOf(err); got != "AccessDeniedException" {
		t.Errorf("code = %q", got)
	}
	if p := connector.ProblemOf(err); p.Code != connector.CodeMissingPermission {
		t.Errorf("problem = %q", p.Code)
	}
}

// AWS answers a key it does not know, a bad signature and an expired session
// with a 400 or a 403 and an error type: the pass reads that as a refused
// credential, not a missing permission.
func TestClient_RefusalsReadAsWhatAWSSaid(t *testing.T) {
	for _, c := range []struct {
		status int
		kind   string
		header bool
		want   string
	}{
		{http.StatusBadRequest, "UnrecognizedClientException", false, connector.CodeCredentialRefused},
		{http.StatusForbidden, "com.amazonaws.ecs#InvalidSignatureException", false, connector.CodeCredentialRefused},
		{http.StatusForbidden, "UnrecognizedClientException:http://internal.example/coral/", true, connector.CodeCredentialRefused},
		{http.StatusBadRequest, "ExpiredTokenException", true, connector.CodeCredentialRefused},
		{http.StatusForbidden, "AccessDeniedException", true, connector.CodeMissingPermission},
		{http.StatusBadRequest, "ThrottlingException", false, connector.CodeRateLimited},
		{http.StatusBadRequest, "ClusterNotFoundException", false, connector.CodeProviderError},
	} {
		err := awsRefusal(t, c.status, c.kind, c.header)
		if p := connector.ProblemOf(err); p.Code != c.want {
			t.Errorf("%d %s: problem %q, want %q", c.status, c.kind, p.Code, c.want)
		}
		if !connector.IsStatus(err, c.status) {
			t.Errorf("%d %s: the status is lost: %v", c.status, c.kind, err)
		}
		if strings.Contains(err.Error(), "internal.example") {
			t.Errorf("%d %s: the error repeats the type's detail: %v", c.status, c.kind, err)
		}
	}
}

func TestDetect_RegionFromEnvAndConfig(t *testing.T) {
	// A key from the vendor's variables, region from AWS_REGION.
	av := awsread.Detect(connectortest.FakeEnv{Home: "/home/dana", Vars: map[string]string{
		"AWS_ACCESS_KEY_ID": envKey, "AWS_SECRET_ACCESS_KEY": envSecret, "AWS_SESSION_TOKEN": "tok",
		"AWS_REGION": "eu-central-1", "AWS_DEFAULT_REGION": "us-east-2", "AWS_PROFILE": "ops",
	}}.Env())
	if !av.Detected || av.From != "AWS_ACCESS_KEY_ID" || av.Credential[awsread.FieldAccessKeyID] != envKey ||
		av.Credential[awsread.FieldSecretAccessKey] != envSecret || av.Credential[awsread.FieldSessionToken] != "tok" {
		t.Errorf("Detect = %+v", av)
	}
	if av.Settings[awsread.SettingRegions] != "eu-central-1" || av.Settings[awsread.SettingProfile] != "ops" {
		t.Errorf("settings = %v", av.Settings)
	}
	if strings.Contains(av.From, envKey) || strings.Contains(av.From, envSecret) {
		t.Error("From holds a value")
	}

	// AWS_DEFAULT_REGION next.
	av = awsread.Detect(connectortest.FakeEnv{Vars: map[string]string{"AWS_DEFAULT_REGION": "us-east-2"}}.Env())
	if av.Settings[awsread.SettingRegions] != "us-east-2" || av.Credential != nil {
		t.Errorf("Detect = %+v", av)
	}

	// The profile's region in the shared config file, no credential.
	cfg := "[default]\nregion = ap-south-1\n\n[profile ops]\nregion = sa-east-1\noutput = json\n"
	av = awsread.Detect(connectortest.FakeEnv{Home: "/home/dana", Vars: map[string]string{"AWS_PROFILE": "ops"},
		Files: map[string][]byte{"/home/dana/.aws/config": []byte(cfg)}}.Env())
	if av.Settings[awsread.SettingRegions] != "sa-east-1" || av.Credential != nil || !av.Detected {
		t.Errorf("Detect = %+v", av)
	}
	av = awsread.Detect(connectortest.FakeEnv{Home: "/home/dana", Files: map[string][]byte{"/home/dana/.aws/config": []byte(cfg)}}.Env())
	if av.Settings[awsread.SettingRegions] != "ap-south-1" {
		t.Errorf("default profile: %+v", av)
	}

	// AWS_CONFIG_FILE moves the file; nothing anywhere detects nothing.
	av = awsread.Detect(connectortest.FakeEnv{Vars: map[string]string{"AWS_CONFIG_FILE": "/etc/aws"}, Files: map[string][]byte{"/etc/aws": []byte(cfg)}}.Env())
	if av.Settings[awsread.SettingRegions] != "ap-south-1" {
		t.Errorf("AWS_CONFIG_FILE: %+v", av)
	}
	av = awsread.Detect(connectortest.FakeEnv{}.Env())
	if av.Detected || av.Credential != nil || len(av.Settings) != 0 {
		t.Errorf("empty machine: %+v", av)
	}
	// Half a key is given as it is, so it is refused as incomplete and the
	// default chain never stands in for the rest.
	for name, field := range map[string]string{"AWS_ACCESS_KEY_ID": awsread.FieldAccessKeyID, "AWS_SECRET_ACCESS_KEY": awsread.FieldSecretAccessKey} {
		av = awsread.Detect(connectortest.FakeEnv{Vars: map[string]string{name: envKey}}.Env())
		if !av.Detected || av.From != name || len(av.Credential) != 1 || av.Credential[field] != envKey {
			t.Errorf("half a key, %s: %+v", name, av)
		}
		spec := connector.Spec{Credentials: awsread.CredentialForms(), Ambient: awsread.Ambient}
		if _, why := connector.CheckSettings(spec, nil, av.Credential); why == "" {
			t.Errorf("half a key, %s: accepted", name)
		}
	}
}

// Each variable that offers a role is a sign of AWS, by its name alone.
func TestDetect_ARoleIsASignal(t *testing.T) {
	const value = "/v2/credentials/do-not-show"
	for _, name := range []string{"AWS_CONTAINER_CREDENTIALS_RELATIVE_URI", "AWS_CONTAINER_CREDENTIALS_FULL_URI", "AWS_WEB_IDENTITY_TOKEN_FILE"} {
		av := awsread.Detect(connectortest.FakeEnv{Vars: map[string]string{name: value}}.Env())
		if !av.Detected || len(av.Signals) != 1 || av.Signals[0].Name != name || av.Credential != nil || av.From != "" {
			t.Errorf("%s: %+v", name, av)
		}
		if strings.Contains(fmt.Sprintf("%+v", av), value) {
			t.Errorf("%s: its value was kept", name)
		}
	}
}

func TestSpec_FieldsCheck(t *testing.T) {
	spec := connector.Spec{Settings: awsread.Settings(), Credentials: awsread.CredentialForms(), Ambient: awsread.Ambient}
	ok := map[string]string{awsread.SettingRegions: "us-east-1,eu-west-1", awsread.SettingRoleARN: "arn:aws:iam::111122223333:role/path/reader",
		awsread.SettingExternalID: "ext-7", awsread.SettingProfile: "ops"}
	if f, why := connector.CheckSettings(spec, ok, map[string]string{}); why != "" {
		t.Errorf("good settings refused: %s %s", f, why)
	}
	for name, bad := range map[string]map[string]string{
		"region":          {awsread.SettingRegions: "nowhere"},
		"role":            {awsread.SettingRegions: "us-east-1", awsread.SettingRoleARN: "role/reader"},
		"missing":         {},
		"short external":  {awsread.SettingRegions: "us-east-1", awsread.SettingExternalID: "x"},
		"long external":   {awsread.SettingRegions: "us-east-1", awsread.SettingExternalID: strings.Repeat("x", 1225)},
		"spaced external": {awsread.SettingRegions: "us-east-1", awsread.SettingExternalID: "ext 7"},
	} {
		if _, why := connector.CheckSettings(spec, bad, nil); why == "" {
			t.Errorf("%s: accepted", name)
		}
	}
	longest := map[string]string{awsread.SettingRegions: "us-east-1", awsread.SettingExternalID: strings.Repeat("x", 1224)}
	if f, why := connector.CheckSettings(spec, longest, nil); why != "" {
		t.Errorf("a 1224-character external id refused: %s %s", f, why)
	}
	if err := connector.CheckInfo(connector.Info{ID: "x-aws", Name: "X", Roles: []connector.Role{connector.RoleFound}, Category: connector.CategoryCloud,
		Mode: connector.ModeSnapshot, Spec: spec, Probes: awsread.Probes()}); err != nil {
		t.Errorf("CheckInfo: %v", err)
	}
}

// throttleServer answers the first failures requests with a 400 JSON 1.1
// ThrottlingException and then with {"ok":true}. It counts the requests and
// verifies every signature.
func throttleServer(t *testing.T, failures int32, tries *atomic.Int32) *awsread.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		verifySigV4(t, r, body, envKey, envSecret, "ecs", "us-east-1")
		if tries.Add(1) <= failures {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"__type":"com.amazonaws.ecs#ThrottlingException","message":"slow down"}`))
			return
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(srv.Close)
	base, _ := url.Parse(srv.URL)
	return &awsread.Client{HTTP: connectortest.Client(), Creds: credentials.NewStaticCredentialsProvider(envKey, envSecret, ""),
		Service: "ecs", Region: "us-east-1", API: "ecs", Base: base}
}

func TestClient_RetriesAThrottled400(t *testing.T) {
	defer awsread.SetThrottleBackoff(time.Millisecond)()
	var tries atomic.Int32
	c := throttleServer(t, 2, &tries)
	var out struct{ OK bool }
	if err := c.Do(context.Background(), http.MethodPost, "/", "/ECS.ListClusters", nil, []byte(`{}`), nil, &out); err != nil || !out.OK {
		t.Fatalf("Do = %v, %+v", err, out)
	}
	if tries.Load() != 3 {
		t.Errorf("requests = %d, want 3", tries.Load())
	}
}

func TestClient_GivesUpOnAThrottleThatStays(t *testing.T) {
	defer awsread.SetThrottleBackoff(time.Millisecond)()
	var tries atomic.Int32
	c := throttleServer(t, 1000, &tries)
	err := c.Do(context.Background(), http.MethodPost, "/", "/ECS.ListClusters", nil, []byte(`{}`), nil, nil)
	if p := connector.ProblemOf(err); p == nil || p.Code != connector.CodeRateLimited {
		t.Fatalf("error = %v, want rate_limited", err)
	}
	if tries.Load() != 4 {
		t.Errorf("requests = %d, want 1 and 3 retries", tries.Load())
	}
	if !strings.Contains(err.Error(), "ECS.ListClusters") {
		t.Errorf("the error does not name the operation: %v", err)
	}
}

func TestClient_ThrottleRetryStopsWhenTheContextEnds(t *testing.T) {
	defer awsread.SetThrottleBackoff(time.Hour)()
	var tries atomic.Int32
	c := throttleServer(t, 1000, &tries)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	err := c.Do(ctx, http.MethodPost, "/", "/ECS.ListClusters", nil, []byte(`{}`), nil, nil)
	if p := connector.ProblemOf(err); p == nil || p.Code != connector.CodeRateLimited {
		t.Fatalf("error = %v, want rate_limited", err)
	}
	if tries.Load() != 1 {
		t.Errorf("requests = %d, want 1", tries.Load())
	}
}

// A transport failure of STS is unreachable, and a 5xx is provider_error, not
// a refused credential.
func TestCredentials_STSOutagesAreNotRefusals(t *testing.T) {
	awsreadtest.Isolate(t)
	t.Setenv("AWS_ACCESS_KEY_ID", envKey)
	t.Setenv("AWS_SECRET_ACCESS_KEY", envSecret)

	gone := httptest.NewServer(http.NotFoundHandler())
	dead := gone.URL
	gone.Close()
	_, err := awsread.Credentials(context.Background(), awsread.Auth{Region: "us-east-1", STSEndpoint: dead})
	wantCode(t, err, connector.CodeUnreachable)

	sts := awsreadtest.NewSTS(t)
	sts.Refuse(http.StatusInternalServerError)
	_, err = awsread.Credentials(context.Background(), awsread.Auth{Region: "us-east-1", STSEndpoint: sts.URL})
	wantCode(t, err, connector.CodeProviderError)

	_, err = awsread.Credentials(context.Background(), awsread.Auth{
		Region: "us-east-1", STSEndpoint: sts.URL, RoleARN: "arn:aws:iam::111122223333:role/reader",
		AccessKeyID: envKey, SecretAccessKey: envSecret,
	})
	wantCode(t, err, connector.CodeProviderError)
}

// With AWS_CA_BUNDLE set, the SDK's config still loads (it adds the
// certificates to its own client type only).
func TestCredentials_CABundleLoads(t *testing.T) {
	awsreadtest.Isolate(t)
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "corp.test CA"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	pemPath := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(pemPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AWS_CA_BUNDLE", pemPath)
	t.Setenv("AWS_ACCESS_KEY_ID", envKey)
	t.Setenv("AWS_SECRET_ACCESS_KEY", envSecret)
	sts := awsreadtest.NewSTS(t)
	if _, err := awsread.Credentials(context.Background(), awsread.Auth{Region: "us-east-1", STSEndpoint: sts.URL}); err != nil {
		t.Fatalf("Credentials with AWS_CA_BUNDLE: %v", err)
	}
}

// The chain takes a role from the place that offers one, with no key anywhere:
// a task role (or a pod's), an instance role, and a web identity.
func TestCredentials_Roles(t *testing.T) {
	t.Run("task", func(t *testing.T) {
		awsreadtest.Isolate(t)
		sts := awsreadtest.NewSTS(t)
		t.Setenv("AWS_CONTAINER_CREDENTIALS_FULL_URI", awsreadtest.NewRoleEndpoint(t, envKey, envSecret))
		creds, err := awsread.Credentials(context.Background(), awsread.Auth{Region: "us-east-1", STSEndpoint: sts.URL})
		if err != nil {
			t.Fatal(err)
		}
		if got, err := creds.Retrieve(context.Background()); err != nil || got.AccessKeyID != envKey {
			t.Errorf("Retrieve = %q, %v", got.AccessKeyID, err)
		}
	})
	t.Run("instance", func(t *testing.T) {
		awsreadtest.Isolate(t)
		sts := awsreadtest.NewSTS(t)
		t.Setenv("AWS_EC2_METADATA_DISABLED", "")
		t.Setenv("AWS_EC2_METADATA_SERVICE_ENDPOINT", awsreadtest.NewInstance(t, envKey, envSecret))
		creds, err := awsread.Credentials(context.Background(), awsread.Auth{Region: "us-east-1", STSEndpoint: sts.URL})
		if err != nil {
			t.Fatal(err)
		}
		if got, err := creds.Retrieve(context.Background()); err != nil || got.AccessKeyID != envKey {
			t.Errorf("Retrieve = %q, %v", got.AccessKeyID, err)
		}
	})
	t.Run("web identity", func(t *testing.T) {
		awsreadtest.Isolate(t)
		sts := awsreadtest.NewSTS(t)
		webIdentity(t, sts.URL)
		creds, err := awsread.Credentials(context.Background(), awsread.Auth{Region: "us-east-1", STSEndpoint: sts.URL})
		if err != nil {
			t.Fatal(err)
		}
		if got, err := creds.Retrieve(context.Background()); err != nil || got.AccessKeyID != sts.RoleKeyID {
			t.Errorf("Retrieve = %q, %v", got.AccessKeyID, err)
		}
	})
}

const podRole = "arn:aws:iam::111122223333:role/pod-reader"

// webIdentity sets what EKS gives a pod with a role, with STS at url.
func webIdentity(t *testing.T, url string) {
	t.Helper()
	token := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(token, []byte("pod-token-value"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AWS_WEB_IDENTITY_TOKEN_FILE", token)
	t.Setenv("AWS_ROLE_ARN", podRole)
	t.Setenv("AWS_ENDPOINT_URL_STS", url)
}

// profile writes the default profile of the shared config the SDK reads.
func profile(t *testing.T, body string) {
	t.Helper()
	if err := os.WriteFile(os.Getenv("AWS_CONFIG_FILE"), []byte("[default]\nregion = us-east-1\n"+body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// When the chain finds nothing, the problem says what to set, and holds no
// key, token, ARN or address.
func TestCredentials_ProblemsSayWhatToDo(t *testing.T) {
	for _, c := range []struct {
		name, code, says string
		set              func(t *testing.T, sts *awsreadtest.STS)
	}{
		{"nothing", connector.CodeNotConnected, "a role", func(*testing.T, *awsreadtest.STS) {}},
		{"a role endpoint that is gone", connector.CodeNotConnected, "a role", func(t *testing.T, _ *awsreadtest.STS) {
			t.Setenv("AWS_CONTAINER_CREDENTIALS_FULL_URI", "http://127.0.0.1:1/role-path")
		}},
		{"a credential AWS refuses", connector.CodeNotConnected, "did not accept", func(t *testing.T, sts *awsreadtest.STS) {
			t.Setenv("AWS_CONTAINER_CREDENTIALS_FULL_URI", awsreadtest.NewRoleEndpoint(t, envKey, envSecret))
			sts.Refuse(http.StatusForbidden)
		}},
		{"a pod role AWS refuses", connector.CodeNotConnected, "did not accept", func(t *testing.T, sts *awsreadtest.STS) {
			webIdentity(t, sts.URL)
			sts.Refuse(http.StatusForbidden)
		}},
		{"a role on top of an instance role that is not there", connector.CodeNotConnected, "a role", func(t *testing.T, _ *awsreadtest.STS) {
			profile(t, "role_arn = "+podRole+"\ncredential_source = Ec2InstanceMetadata\n")
		}},
		{"a role on top of a task role that is gone", connector.CodeNotConnected, "a role", func(t *testing.T, _ *awsreadtest.STS) {
			t.Setenv("AWS_CONTAINER_CREDENTIALS_FULL_URI", "http://127.0.0.1:1/role-path")
			profile(t, "role_arn = "+podRole+"\ncredential_source = EcsContainer\n")
		}},
		{"a role on top of a sign-in that ended", connector.CodeNotConnected, "sign in", func(t *testing.T, _ *awsreadtest.STS) {
			profile(t, "role_arn = "+podRole+"\nsource_profile = sso\n\n[profile sso]\nsso_session = acme\nsso_account_id = 111122223333\nsso_role_name = reader\n\n"+
				"[sso-session acme]\nsso_region = us-east-1\nsso_start_url = https://acme.awsapps.test/start\n")
		}},
		{"a profile's role AWS refuses", connector.CodeNotConnected, "did not accept", func(t *testing.T, sts *awsreadtest.STS) {
			t.Setenv("AWS_CONTAINER_CREDENTIALS_FULL_URI", awsreadtest.NewRoleEndpoint(t, envKey, envSecret))
			t.Setenv("AWS_ENDPOINT_URL_STS", sts.URL)
			profile(t, "role_arn = "+podRole+"\ncredential_source = EcsContainer\n")
			sts.Refuse(http.StatusForbidden)
		}},
		{"a pod role and no network", connector.CodeUnreachable, "could not be reached", func(t *testing.T, _ *awsreadtest.STS) {
			webIdentity(t, "http://127.0.0.1:1")
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			awsreadtest.Isolate(t)
			sts := awsreadtest.NewSTS(t)
			c.set(t, sts)
			_, err := awsread.Credentials(context.Background(), awsread.Auth{Region: "us-east-1", STSEndpoint: sts.URL})
			wantCode(t, err, c.code)
			if !strings.Contains(err.Error(), c.says) {
				t.Errorf("the problem does not say %q: %v", c.says, err)
			}
			for _, v := range []string{"127.0.0.1", "169.254", "arn:", "111122223333", "pod-token-value", "role-path"} {
				if strings.Contains(err.Error(), v) {
					t.Errorf("the problem holds %q: %v", v, err)
				}
			}
		})
	}
}

// A place that takes the connection and never answers, as a metadata address
// can off AWS, holds a source up for seconds and not for minutes.
func TestCredentials_ASilentRoleEndpointIsGivenUpOn(t *testing.T) {
	for name, set := range map[string]func(t *testing.T, url string){
		"instance": func(t *testing.T, url string) {
			t.Setenv("AWS_EC2_METADATA_DISABLED", "")
			t.Setenv("AWS_EC2_METADATA_SERVICE_ENDPOINT", url)
		},
		"task": func(t *testing.T, url string) { t.Setenv("AWS_CONTAINER_CREDENTIALS_FULL_URI", url) },
	} {
		t.Run(name, func(t *testing.T) {
			awsreadtest.Isolate(t)
			defer awsread.SetRoleTimeout(200 * time.Millisecond)()
			stop := make(chan struct{})
			srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				select {
				case <-stop:
				case <-r.Context().Done():
				}
			}))
			defer srv.Close()
			defer close(stop)
			set(t, srv.URL)
			start := time.Now()
			_, err := awsread.Credentials(context.Background(), awsread.Auth{Region: "us-east-1", STSEndpoint: srv.URL})
			wantCode(t, err, connector.CodeNotConnected)
			if took := time.Since(start); took > 20*time.Second {
				t.Errorf("it took %s", took)
			}
		})
	}
}

// AWS_EC2_METADATA_DISABLED keeps the chain off the metadata address.
func TestCredentials_MetadataDisabledIsHonoured(t *testing.T) {
	awsreadtest.Isolate(t)
	var asked atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { asked.Add(1) }))
	defer srv.Close()
	t.Setenv("AWS_EC2_METADATA_SERVICE_ENDPOINT", srv.URL)
	_, err := awsread.Credentials(context.Background(), awsread.Auth{Region: "us-east-1", STSEndpoint: srv.URL})
	wantCode(t, err, connector.CodeNotConnected)
	if asked.Load() != 0 {
		t.Errorf("the metadata address was asked %d times", asked.Load())
	}
}
