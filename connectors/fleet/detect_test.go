package fleet

import (
	"context"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connector/connectortest"
)

const testHome = "/home/dana"

func configPath() string { return filepath.Join(testHome, ".fleet", "config") }

func configFor(address, token, prefix string) []byte {
	return []byte("contexts:\n  default:\n    address: " + address + "\n    token: " + token +
		"\n    url-prefix: \"" + prefix + "\"\n")
}

func detectEnv(files map[string][]byte) connector.Env {
	return connectortest.FakeEnv{GOOS: "linux", Home: testHome, Files: files}.Env()
}

func TestDetect_NoHome(t *testing.T) {
	env := connectortest.FakeEnv{GOOS: "linux", Files: map[string][]byte{configPath(): configFor("https://fleet.corp.test", "abc", "")}}.Env()
	got, err := fleetConnector{}.Detect(context.Background(), env)
	if err != nil || !reflect.DeepEqual(got, connector.Availability{}) {
		t.Fatalf("got %+v, %v; want zero", got, err)
	}
}

func TestDetect_NoConfig(t *testing.T) {
	got, err := fleetConnector{}.Detect(context.Background(), detectEnv(nil))
	if err != nil || !reflect.DeepEqual(got, connector.Availability{}) {
		t.Fatalf("got %+v, %v; want zero", got, err)
	}
}

func TestDetect_NoDefaultContext(t *testing.T) {
	cfg := []byte("contexts:\n  prod:\n    address: https://fleet.corp.test\n    token: abc\n")
	got, err := fleetConnector{}.Detect(context.Background(), detectEnv(map[string][]byte{configPath(): cfg}))
	if err != nil || !reflect.DeepEqual(got, connector.Availability{}) {
		t.Fatalf("got %+v, %v; want zero", got, err)
	}
}

func TestDetect_MissingAddressOrToken(t *testing.T) {
	for _, cfg := range []string{
		"contexts:\n  default:\n    token: abc\n",
		"contexts:\n  default:\n    address: https://fleet.corp.test\n",
	} {
		got, err := fleetConnector{}.Detect(context.Background(), detectEnv(map[string][]byte{configPath(): []byte(cfg)}))
		if err != nil || !reflect.DeepEqual(got, connector.Availability{}) {
			t.Fatalf("got %+v, %v; want zero", got, err)
		}
	}
}

func TestDetect_Found(t *testing.T) {
	rec := load(t, "me.json")
	srv := connectortest.NewServer(t, rec)
	env := detectEnv(map[string][]byte{configPath(): configFor(srv.URL, rec.Token, "")})
	got, err := fleetConnector{}.Detect(context.Background(), env)
	if err != nil {
		t.Fatalf("Detect: %v", err)
	}
	want := connector.Availability{
		Detected:   true,
		Signals:    []connector.Probe{{Kind: connector.ProbeFile, Name: "~/.fleet/config"}},
		Credential: map[string]string{"token": rec.Token},
		From:       "fleetctl",
		Settings:   map[string]string{"url": srv.URL},
		Validated:  true,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v\nwant %+v", got, want)
	}
	if reqs := srv.Requests(); !reflect.DeepEqual(reqs, []string{"GET /api/v1/fleet/me"}) {
		t.Errorf("requests = %v", reqs)
	}
}

func TestDetect_URLPrefix(t *testing.T) {
	rec := load(t, "me.json")
	rec.Exchanges[0].Path = "/fleet/api/v1/fleet/me"
	srv := connectortest.NewServer(t, rec)
	env := detectEnv(map[string][]byte{configPath(): configFor(srv.URL, rec.Token, "/fleet")})
	got, err := fleetConnector{}.Detect(context.Background(), env)
	if err != nil {
		t.Fatalf("Detect: %v", err)
	}
	if got.Settings["url"] != srv.URL+"/fleet" || !got.Validated {
		t.Errorf("got %+v", got)
	}
	if reqs := srv.Requests(); !reflect.DeepEqual(reqs, []string{"GET /fleet/api/v1/fleet/me"}) {
		t.Errorf("requests = %v", reqs)
	}
}

func TestDetect_Refused(t *testing.T) {
	rec := load(t, "me.json")
	srv := connectortest.NewServer(t, rec)
	const bad = "wrong-token-value"
	env := detectEnv(map[string][]byte{configPath(): configFor(srv.URL, bad, "")})
	got, err := fleetConnector{}.Detect(context.Background(), env)
	p := connector.ProblemOf(err)
	if err == nil || p.Code != connector.CodeCredentialRefused {
		t.Fatalf("error = %v, want credential_refused", err)
	}
	if strings.Contains(err.Error(), bad) || strings.Contains(err.Error(), srv.URL) {
		t.Errorf("error leaks a value: %q", err.Error())
	}
	if !got.Detected || got.Validated || got.Credential["token"] != bad || got.Settings["url"] != srv.URL || got.From != "fleetctl" || len(got.Signals) != 1 {
		t.Errorf("availability = %+v", got)
	}
}

func TestDetect_UnusableToken(t *testing.T) {
	rec := load(t, "me.json")
	srv := connectortest.NewServer(t, rec)
	const bad = "two words"
	env := detectEnv(map[string][]byte{configPath(): configFor(srv.URL, bad, "")})
	got, err := fleetConnector{}.Detect(context.Background(), env)
	if p := connector.ProblemOf(err); err == nil || p.Code != connector.CodeNotConnected {
		t.Fatalf("error = %v, want not_connected", err)
	}
	if strings.Contains(err.Error(), bad) || strings.Contains(err.Error(), srv.URL) {
		t.Errorf("error leaks a value: %q", err.Error())
	}
	if !got.Detected || got.Validated || got.Credential["token"] != bad {
		t.Errorf("availability = %+v", got)
	}
	if n := len(srv.Requests()); n != 0 {
		t.Errorf("requests = %d, want none before the token is usable", n)
	}
}

func TestDetect_NoClient(t *testing.T) {
	env := detectEnv(map[string][]byte{configPath(): configFor("https://fleet.corp.test", "abc", "")})
	env.Client = nil
	got, err := fleetConnector{}.Detect(context.Background(), env)
	if err != nil {
		t.Fatalf("Detect: %v", err)
	}
	if !got.Detected || got.Validated || got.Credential["token"] != "abc" || got.Settings["url"] != "https://fleet.corp.test" {
		t.Errorf("got %+v", got)
	}
}

// An address over plain http is no failure to reach the server: nothing is sent, and
// the shared detect step says what is wrong with it.
func TestDetect_PlainHTTPIsNotCalled(t *testing.T) {
	srv := connectortest.NewServer(t, load(t, "me.json"))
	env := detectEnv(map[string][]byte{configPath(): configFor(srv.URL, "abc", "")})
	env.Client = connector.NewClient(connector.ClientOptions{})
	got, err := fleetConnector{}.Detect(context.Background(), env)
	if err != nil {
		t.Fatalf("Detect: %v", err)
	}
	if !got.Detected || got.Validated || got.Settings["url"] != srv.URL {
		t.Errorf("got %+v", got)
	}
	if reqs := srv.Requests(); len(reqs) != 0 {
		t.Errorf("requests = %v, want none", reqs)
	}
}

func TestDetect_NeverReadsOwnVariables(t *testing.T) {
	env := connectortest.FakeEnv{GOOS: "linux", Home: testHome, Vars: map[string]string{
		"TRUSTABL_FLEET_URL":   "https://fleet.corp.test",
		"TRUSTABL_FLEET_TOKEN": "abc",
	}}.Env()
	got, err := fleetConnector{}.Detect(context.Background(), env)
	if err != nil || !reflect.DeepEqual(got, connector.Availability{}) {
		t.Fatalf("got %+v, %v; want zero", got, err)
	}
}
