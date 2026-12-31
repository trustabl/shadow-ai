package detect_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connector/connectortest"
	"github.com/trustabl/shadow-ai/detect"
	"github.com/trustabl/shadow-ai/detect/detecttest"
	"github.com/trustabl/shadow-ai/state"
)

func oktaSpec() connector.Spec {
	return connector.Spec{
		Settings: []connector.Field{{Name: "domain", Required: true}, {Name: "client_id"}},
		Credentials: []connector.CredentialForm{
			{Name: "token", Fields: []connector.Field{{Name: "token", Required: true}}},
			{Name: "private_key", Fields: []connector.Field{{Name: "key_id", Required: true}, {Name: "private_key", Required: true}}},
		},
		FormSettings:    map[string][]string{"private_key": {"client_id"}},
		AddressSettings: []string{"domain"},
	}
}

func fake(id string) *connectortest.Fake {
	f := connectortest.NewFake(id)
	f.Meta.Spec = oktaSpec()
	return f
}

func planted() string { return "tok-" + strconv.Itoa(os.Getpid()) }

func registry(t *testing.T, cs ...connector.Connector) *connector.Registry {
	t.Helper()
	r, err := connector.NewRegistry(cs...)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func opts(t *testing.T, reg *connector.Registry, m detecttest.Machine) detect.Options {
	return detect.Options{Registry: reg, Machine: m.Machine(), Keyring: detecttest.MockKeyring(t), Store: state.New()}
}

func find(t *testing.T, p *detect.Plan, id string) detect.Source {
	t.Helper()
	for _, s := range p.Sources {
		if s.ID == id {
			return s
		}
	}
	t.Fatalf("no source %s", id)
	return detect.Source{}
}

func hasNote(s detect.Source, sub string) bool {
	for _, n := range s.Notes {
		if strings.Contains(n, sub) {
			return true
		}
	}
	return false
}

var foundOkta = func(context.Context, connector.Env) (connector.Availability, error) {
	return connector.Availability{
		Detected: true, Credential: map[string]string{"token": planted()}, From: "okta-cli",
		Settings: map[string]string{"domain": "acme.okta.com"},
	}, nil
}

func TestSurvey_NoCredentials(t *testing.T) {
	a, b, c := fake("alpha"), fake("beta"), fake("gamma")
	a.Meta.Probes = []connector.Probe{{Kind: connector.ProbeFile, Name: "~/.alpha/cfg"}}
	m := detecttest.Machine{GOOS: "linux", Home: "/home/dana", Files: map[string][]byte{filepath.Join("/home/dana", ".alpha", "cfg"): nil}}
	o := opts(t, registry(t, a, b, c), m)
	p, err := detect.Survey(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"alpha": detect.StatusMissing, "beta": detect.StatusNotDetected, "gamma": detect.StatusNotDetected}
	for id, st := range want {
		if got := find(t, p, id).Status; got != st {
			t.Errorf("%s: %q, want %q", id, got, st)
		}
	}
	if !find(t, p, "alpha").Detected || len(find(t, p, "alpha").Signals) != 1 {
		t.Error("alpha should be detected with one signal")
	}
	if len(p.Jobs()) != 0 {
		t.Error("jobs not empty")
	}
}

func TestSurvey_DetectGetsHiddenVariables(t *testing.T) {
	f := fake("okta")
	var seen atomic.Value
	f.DetectFunc = func(_ context.Context, env connector.Env) (connector.Availability, error) {
		_, ok := env.Getenv("TRUSTABL_OKTA_TOKEN")
		seen.Store(ok)
		return connector.Availability{}, nil
	}
	m := detecttest.Machine{GOOS: "linux", Vars: map[string]string{"TRUSTABL_OKTA_TOKEN": planted()}}
	if _, err := detect.Survey(context.Background(), opts(t, registry(t, f), m)); err != nil {
		t.Fatal(err)
	}
	if v, ok := seen.Load().(bool); !ok || v {
		t.Errorf("Detect saw the variable: %v", v)
	}
}

// The run refuses plain http before it sends anything, so the survey says so
// first and hands over no credential. A client made for tests takes it.
func TestSurvey_PlainHTTPAddress(t *testing.T) {
	m := detecttest.Machine{GOOS: "linux", Home: "/home/dana", Vars: map[string]string{
		"TRUSTABL_OKTA_DOMAIN": "http://okta.corp.test", "TRUSTABL_OKTA_TOKEN": planted(),
	}}
	o := opts(t, registry(t, fake("okta")), m)
	p, err := detect.Survey(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	s := find(t, p, "okta")
	if s.Status != detect.StatusIncomplete || s.Credential != nil || len(p.Jobs()) != 0 ||
		s.Why != "TRUSTABL_OKTA_DOMAIN must start with https://, because a credential is never sent over plain http" {
		t.Errorf("%s, %q, %d jobs", s.Status, s.Why, len(p.Jobs()))
	}
	o.Client = connector.NewClient(connector.ClientOptions{AllowPlainHTTP: true})
	if p, err = detect.Survey(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	if s := find(t, p, "okta"); s.Status != detect.StatusReady {
		t.Errorf("with a client for tests: %s, %q", s.Status, s.Why)
	}
}

// A detection that fails is said as such, also for a source that somebody named.
func TestSurvey_NamedAndNotDetected(t *testing.T) {
	const how = "set TRUSTABL_CLUSTER_ADDRESS and TRUSTABL_CLUSTER_TOKEN_FILE, or TRUSTABL_CLUSTER_CONFIG"
	for name, c := range map[string]struct {
		err         error
		status, why string
	}{
		"nothing here": {nil, detect.StatusIncomplete, how},
		"it failed":    {connector.Problemf(connector.CodeUnreachable, "no"), detect.StatusFailed, connector.CodeUnreachable},
	} {
		f := clusterFake("")
		f.DetectFunc = func(context.Context, connector.Env) (connector.Availability, error) {
			return connector.Availability{}, c.err
		}
		o := opts(t, registry(t, f), detecttest.Machine{GOOS: "linux"})
		o.Only = []string{"cluster"}
		p, err := detect.Survey(t.Context(), o)
		if err != nil {
			t.Fatal(err)
		}
		if s := find(t, p, "cluster"); s.Status != c.status || s.Why != c.why {
			t.Errorf("%s: %s (%s)", name, s.Status, s.Why)
		}
	}
}

// Asked tells a source that somebody set up, if only in part, from one that
// another tool left a sign of.
func TestSurvey_Asked(t *testing.T) {
	stored := detect.Item{Form: "token", Settings: map[string]string{"domain": "acme.okta.com"}, Credential: detect.Secret{"token": planted()}}
	for _, c := range []struct {
		name   string
		vars   map[string]string
		stored bool
		found  func(context.Context, connector.Env) (connector.Availability, error)
		only   []string
		status string
		want   bool
	}{
		{"nothing", nil, false, nil, nil, detect.StatusNotDetected, false},
		{"nothing, and named", nil, false, nil, []string{"okta"}, detect.StatusMissing, true},
		{"only a setting", map[string]string{"TRUSTABL_OKTA_DOMAIN": "acme.okta.com"}, false, nil, nil, detect.StatusMissing, true},
		{"only a credential", map[string]string{"TRUSTABL_OKTA_TOKEN": planted()}, false, nil, nil, detect.StatusIncomplete, true},
		{"stored", nil, true, nil, nil, detect.StatusReady, true},
		{"left by another tool", nil, false, foundOkta, nil, detect.StatusReady, false},
		{"left by another tool, and named", nil, false, foundOkta, []string{"okta"}, detect.StatusReady, true},
	} {
		f := fake("okta")
		f.DetectFunc = c.found
		o := opts(t, registry(t, f), detecttest.Machine{GOOS: "linux", Home: "/home/dana", Vars: c.vars})
		o.Only = c.only
		if c.stored {
			if err := o.Keyring.Set("okta", stored); err != nil {
				t.Fatal(err)
			}
		}
		p, err := detect.Survey(context.Background(), o)
		if err != nil {
			t.Fatal(err)
		}
		if s := find(t, p, "okta"); s.Asked != c.want || s.Status != c.status {
			t.Errorf("%s: asked %v, status %s", c.name, s.Asked, s.Status)
		}
	}
}

func TestSurvey_UnattendedRule(t *testing.T) {
	cases := []struct {
		name      string
		yes       bool
		ci        bool
		only      []string
		named     []string
		keychain  bool
		vars      bool
		want      string
		unattened bool
	}{
		{"interactive", false, false, nil, nil, false, false, detect.StatusReady, false},
		{"yes", true, false, nil, nil, false, false, detect.StatusNotNamed, true},
		{"ci", false, true, nil, nil, false, false, detect.StatusNotNamed, true},
		{"yes only", true, false, []string{"okta"}, nil, false, false, detect.StatusReady, true},
		{"ci named", false, true, nil, []string{"okta"}, false, false, detect.StatusReady, true},
		{"yes keychain", true, false, nil, nil, true, false, detect.StatusReady, true},
		{"ci variables", false, true, nil, nil, false, true, detect.StatusReady, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := fake("okta")
			f.DetectFunc = foundOkta
			m := detecttest.Machine{GOOS: "linux", Vars: map[string]string{}}
			if c.ci {
				m.Vars["CI"] = "true"
			}
			if c.vars {
				m.Vars["TRUSTABL_OKTA_DOMAIN"] = "acme.okta.com"
				m.Vars["TRUSTABL_OKTA_TOKEN"] = planted()
			}
			o := opts(t, registry(t, f), m)
			o.Yes, o.Only, o.Named = c.yes, c.only, c.named
			if c.keychain {
				if err := o.Keyring.Set("okta", detect.Item{Form: "token", Settings: map[string]string{"domain": "acme.okta.com"}, Credential: detect.Secret{"token": planted()}}); err != nil {
					t.Fatal(err)
				}
			}
			p, err := detect.Survey(context.Background(), o)
			if err != nil {
				t.Fatal(err)
			}
			s := find(t, p, "okta")
			if s.Status != c.want {
				t.Errorf("status %q (%s), want %q", s.Status, s.Why, c.want)
			}
			if p.Unattended != c.unattened || (c.ci && p.CI != "CI") || (!c.ci && p.CI != "") {
				t.Errorf("Unattended %v CI %q", p.Unattended, p.CI)
			}
			if c.want == detect.StatusNotNamed && !strings.Contains(s.Why, "--only") {
				t.Errorf("why %q", s.Why)
			}
			if (c.want == detect.StatusReady) != (len(p.Jobs()) == 1) {
				t.Errorf("jobs %d", len(p.Jobs()))
			}
		})
	}
}

func TestSurvey_LeftOutAreNotDetected(t *testing.T) {
	for _, c := range []struct {
		name string
		o    func(*detect.Options)
		out  string
		in   string
	}{
		{"skip", func(o *detect.Options) { o.Skip = []string{"okta"} }, "okta", "github"},
		{"only", func(o *detect.Options) { o.Only = []string{"github"} }, "okta", "github"},
	} {
		t.Run(c.name, func(t *testing.T) {
			var calls atomic.Int32
			okta, gh := fake("okta"), fake("github")
			okta.DetectFunc = func(context.Context, connector.Env) (connector.Availability, error) {
				calls.Add(1)
				return connector.Availability{}, nil
			}
			gh.DetectFunc = okta.DetectFunc
			o := opts(t, registry(t, okta, gh), detecttest.Machine{GOOS: "linux"})
			c.o(&o)
			p, err := detect.Survey(context.Background(), o)
			if err != nil {
				t.Fatal(err)
			}
			if s := find(t, p, c.out); s.Status != detect.StatusLeftOut || s.Detected {
				t.Errorf("%s: %q detected %v", c.out, s.Status, s.Detected)
			}
			if find(t, p, c.in).Status == detect.StatusLeftOut {
				t.Errorf("%s was left out", c.in)
			}
			if calls.Load() != 1 {
				t.Errorf("Detect calls = %d", calls.Load())
			}
		})
	}
}

func TestSurvey_UnknownIDs(t *testing.T) {
	secretish := "nope-" + planted()
	for _, set := range []func(*detect.Options){
		func(o *detect.Options) { o.Only = []string{secretish} },
		func(o *detect.Options) { o.Skip = []string{secretish} },
		func(o *detect.Options) { o.Named = []string{secretish} },
	} {
		o := opts(t, registry(t, fake("okta"), fake("github")), detecttest.Machine{GOOS: "linux"})
		set(&o)
		_, err := detect.Survey(context.Background(), o)
		if err == nil {
			t.Fatal("no error")
		}
		if strings.Contains(err.Error(), secretish) || !strings.Contains(err.Error(), "Known sources: github, okta") || !strings.HasPrefix(err.Error(), "detect: there is no source with that name.") {
			t.Errorf("error %q", err)
		}
	}
	o := opts(t, registry(t), detecttest.Machine{GOOS: "linux"})
	o.Only = []string{"x"}
	if _, err := detect.Survey(context.Background(), o); err == nil || !strings.HasSuffix(err.Error(), "Known sources: none") {
		t.Errorf("error %v", err)
	}
}

// TestSurvey_BuiltinNames: --only, --skip and the named list may name a source
// built into the program, such as a scan, though no connector has its name.
// An --only list that names only such a source leaves every connector out, so
// no Detect runs, and the built-in source never becomes a connector source.
func TestSurvey_BuiltinNames(t *testing.T) {
	var calls atomic.Int32
	okta, gh := fake("okta"), fake("github")
	okta.DetectFunc = func(context.Context, connector.Env) (connector.Availability, error) {
		calls.Add(1)
		return connector.Availability{}, nil
	}
	gh.DetectFunc = okta.DetectFunc
	o := opts(t, registry(t, okta, gh), detecttest.Machine{GOOS: "linux"})
	o.Builtin = []string{"endpoint", "code"}
	o.Only, o.Skip, o.Named = []string{"code"}, []string{"endpoint"}, []string{"code"}
	p, err := detect.Survey(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Sources) != 2 {
		t.Fatalf("sources = %d, want the 2 connectors", len(p.Sources))
	}
	for _, id := range []string{"github", "okta"} {
		if s := find(t, p, id); s.Status != detect.StatusLeftOut || s.Why != "not named with --only" {
			t.Errorf("%s: %q (%s)", id, s.Status, s.Why)
		}
	}
	if calls.Load() != 0 {
		t.Errorf("Detect calls = %d, want 0", calls.Load())
	}
	if len(p.Jobs()) != 0 {
		t.Errorf("jobs = %d, want 0", len(p.Jobs()))
	}

	// An unknown name lists the built-in sources with the connectors.
	o.Only = []string{"nope"}
	if _, err := detect.Survey(context.Background(), o); err == nil ||
		!strings.HasSuffix(err.Error(), "Known sources: code, endpoint, github, okta") {
		t.Errorf("error %v", err)
	}
}

// a2aFake reads only hosts, like a2a-cards: those in its hosts setting and
// those other sources find. It takes no credential and is always detected.
func a2aFake() *connectortest.Fake {
	f := connectortest.NewFake("a2a")
	f.Meta.Name = "A2A agent cards"
	f.Meta.Needs = []string{connector.NeedHosts}
	f.Meta.Spec = connector.Spec{Settings: []connector.Field{{Name: "hosts", List: true}}}
	f.DetectFunc = func(context.Context, connector.Env) (connector.Availability, error) {
		return connector.Availability{Detected: true}, nil
	}
	return f
}

// A source that reads only hosts is not connected while it has none to read:
// none in its hosts setting, none given to the run, and no connected source
// that finds hosts.
func TestSurvey_NoHosts(t *testing.T) {
	survey := func(t *testing.T, vars map[string]string, hosts []string) *detect.Plan {
		t.Helper()
		idp := fake("okta")
		idp.Meta.Category = connector.CategoryIdentity
		o := opts(t, registry(t, a2aFake(), idp), detecttest.Machine{GOOS: "linux", Vars: vars})
		o.Hosts = hosts
		p, err := detect.Survey(context.Background(), o)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	oktaVars := map[string]string{detect.VarName("okta", "domain"): "acme.okta.com", detect.VarName("okta", "token"): planted()}

	p := survey(t, map[string]string{detect.VarName("okta", "domain"): "acme.okta.com"}, nil)
	s := find(t, p, "a2a")
	if s.Status != detect.StatusNoHosts || !strings.Contains(s.Why, "TRUSTABL_A2A_HOSTS") {
		t.Errorf("with no host to read: %q (%s)", s.Status, s.Why)
	}
	if len(p.Jobs()) != 0 {
		t.Errorf("jobs = %d, want none: okta has no credential and a2a no host", len(p.Jobs()))
	}

	for name, c := range map[string]struct {
		vars  map[string]string
		hosts []string
	}{
		"a listed host":           {vars: map[string]string{detect.VarName("a2a", "hosts"): "agents.example.com"}},
		"a connected host source": {vars: oktaVars},
		"a host given to the run": {hosts: []string{"agents.example.com"}},
	} {
		t.Run(name, func(t *testing.T) {
			p := survey(t, c.vars, c.hosts)
			if s := find(t, p, "a2a"); s.Status != detect.StatusReady || s.Why != "" {
				t.Errorf("a2a: %q (%s)", s.Status, s.Why)
			}
		})
	}
}

// A source with no credential, such as a folder of files, shows on no machine by
// itself. Giving it the settings it requires is how somebody asks for it.
func TestSurvey_NoCredentialButItsSettings(t *testing.T) {
	files := connectortest.NewFake("files")
	files.Meta.Spec = connector.Spec{Settings: []connector.Field{
		{Name: "path", Required: true, Check: func(v string) string {
			if strings.Contains(v, "://") {
				return "must not be an address"
			}
			return ""
		}},
		{Name: "note"},
	}}
	path, note := detect.VarName("files", "path"), detect.VarName("files", "note")
	for name, c := range map[string]struct {
		vars   map[string]string
		status string
		found  bool
	}{
		"set":                        {map[string]string{path: "/var/traces"}, detect.StatusReady, true},
		"not set":                    {nil, detect.StatusNotDetected, false},
		"blank":                      {map[string]string{path: "  "}, detect.StatusNotDetected, false},
		"only one it can do without": {map[string]string{note: "x"}, detect.StatusIncomplete, false},
		"set to what it refuses":     {map[string]string{path: "https://files.example.com"}, detect.StatusIncomplete, true},
	} {
		t.Run(name, func(t *testing.T) {
			p, err := detect.Survey(t.Context(), opts(t, registry(t, files), detecttest.Machine{GOOS: "linux", Vars: c.vars}))
			if err != nil {
				t.Fatal(err)
			}
			s := find(t, p, "files")
			if s.Status != c.status || s.Detected != c.found {
				t.Errorf("status = %q (%s), detected = %v", s.Status, s.Why, s.Detected)
			}
			if c.status == detect.StatusReady && (len(p.Jobs()) != 1 || p.Jobs()[0].Settings["path"] != "/var/traces") {
				t.Errorf("jobs = %+v", p.Jobs())
			}
		})
	}

	// A source that finds an identity by itself says whether it found one.
	files.Meta.Spec.Ambient = "role of this machine"
	p, err := detect.Survey(t.Context(), opts(t, registry(t, files), detecttest.Machine{GOOS: "linux", Vars: map[string]string{path: "/var/traces"}}))
	if err != nil {
		t.Fatal(err)
	}
	if s := find(t, p, "files"); s.Detected {
		t.Errorf("found by its settings alone, with an identity of its own: %+v", s)
	}
}

func TestSurvey_Refused(t *testing.T) {
	f := fake("okta")
	f.DetectFunc = func(context.Context, connector.Env) (connector.Availability, error) {
		a, _ := foundOkta(context.Background(), connector.Env{})
		return a, connector.Problemf(connector.CodeCredentialRefused, "the vendor refused it")
	}
	reg := registry(t, f)
	p, err := detect.Survey(context.Background(), opts(t, reg, detecttest.Machine{GOOS: "linux"}))
	if err != nil {
		t.Fatal(err)
	}
	if s := find(t, p, "okta"); s.Status != detect.StatusRefused || s.Credential != nil {
		t.Errorf("status %q", s.Status)
	}
	m := detecttest.Machine{GOOS: "linux", Vars: map[string]string{"TRUSTABL_OKTA_DOMAIN": "acme.okta.com", "TRUSTABL_OKTA_TOKEN": planted()}}
	p, err = detect.Survey(context.Background(), opts(t, reg, m))
	if err != nil {
		t.Fatal(err)
	}
	s := find(t, p, "okta")
	if s.Status != detect.StatusReady || s.Origin != detect.OriginEnv || !hasNote(s, "refused") {
		t.Errorf("status %q notes %v", s.Status, s.Notes)
	}
}

// A login that was found, and that detection met a problem with, keeps its name and the
// problem, so that somebody can be told where to renew it. One that was not found has none.
func TestSurvey_KeepsWhatItMetWithALogin(t *testing.T) {
	for _, c := range []struct {
		name         string
		from         string
		err          error
		status, code string
		origin       detect.Origin
	}{
		{"refused", "okta-cli", connector.Problemf(connector.CodeCredentialRefused, "no"), detect.StatusRefused, connector.CodeCredentialRefused, detect.OriginFound},
		{"no answer", "okta-cli", connector.Problemf(connector.CodeUnreachable, "no"), detect.StatusFailed, connector.CodeUnreachable, detect.OriginFound},
		{"another error", "okta-cli", errors.New("no"), detect.StatusFailed, connector.CodeProviderError, detect.OriginFound},
		{"nothing found", "", connector.Problemf(connector.CodeUnreachable, "no"), detect.StatusFailed, connector.CodeUnreachable, ""},
	} {
		f := fake("okta")
		f.DetectFunc = func(context.Context, connector.Env) (connector.Availability, error) {
			return connector.Availability{Detected: c.from != "", From: c.from}, c.err
		}
		p, err := detect.Survey(t.Context(), opts(t, registry(t, f), detecttest.Machine{GOOS: "linux"}))
		if err != nil {
			t.Fatal(err)
		}
		s := find(t, p, "okta")
		if s.Status != c.status || s.From != c.from || s.Origin != c.origin || s.Problem == nil || s.Problem.Code != c.code || s.Credential != nil {
			t.Errorf("%s: %s, origin %q, from %q, problem %v", c.name, s.Status, s.Origin, s.From, s.Problem)
		}
	}
}

// A source with no credential says what it reads by, where it knows more than one way.
func TestSurvey_SaysWhatASourceReadsBy(t *testing.T) {
	for _, c := range []struct {
		name  string
		vars  map[string]string
		found connector.Availability
		want  string
	}{
		{"found", nil, connector.Availability{Detected: true, From: "~/.cluster/config", Settings: map[string]string{"config": "/home/dana/.cluster/config"}}, "~/.cluster/config"},
		{"named by a variable", map[string]string{"TRUSTABL_CLUSTER_CONFIG": "/srv/config"},
			connector.Availability{Detected: true, From: "~/.cluster/config", Settings: map[string]string{"config": "/home/dana/.cluster/config"}}, "TRUSTABL_CLUSTER_CONFIG"},
	} {
		f := clusterFake("")
		f.DetectFunc = func(context.Context, connector.Env) (connector.Availability, error) { return c.found, nil }
		p, err := detect.Survey(t.Context(), opts(t, registry(t, f), detecttest.Machine{GOOS: "linux", Vars: c.vars}))
		if err != nil {
			t.Fatal(err)
		}
		if s := find(t, p, "cluster"); s.Status != detect.StatusReady || s.From != c.want || s.Borrowed() {
			t.Errorf("%s: %s (%s), from %q", c.name, s.Status, s.Why, s.From)
		}
	}
}

// A login that was found and refused, and a look for one that failed, stay the reason
// for a source that was given an address and no credential.
func TestSurvey_HalfSetUpWithABadLogin(t *testing.T) {
	for code, want := range map[string]string{connector.CodeCredentialRefused: detect.StatusRefused, connector.CodeUnreachable: detect.StatusFailed} {
		f := fake("okta")
		f.DetectFunc = func(context.Context, connector.Env) (connector.Availability, error) {
			a, _ := foundOkta(context.Background(), connector.Env{})
			return a, connector.Problemf(code, "no")
		}
		m := detecttest.Machine{GOOS: "linux", Vars: map[string]string{"TRUSTABL_OKTA_DOMAIN": "acme.okta.com"}}
		p, err := detect.Survey(context.Background(), opts(t, registry(t, f), m))
		if err != nil {
			t.Fatal(err)
		}
		if s := find(t, p, "okta"); s.Status != want || strings.Contains(s.Why, "TRUSTABL_") {
			t.Errorf("%s: %s (%s), want %s", code, s.Status, s.Why, want)
		}
	}
}

// A program that hangs with its output held open keeps Detect a little longer than its
// time limit (Machine.Run). What Detect knows by then counts: here that a token may be for
// another server.
func TestSurvey_DetectEndsALittleLate(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := fake("okta")
		f.Meta.Spec.Settings[0] = connector.Field{Name: "domain", Default: "public.okta.com"}
		f.DetectFunc = func(ctx context.Context, _ connector.Env) (connector.Availability, error) {
			<-ctx.Done()
			time.Sleep(2 * time.Second)
			return connector.Availability{Elsewhere: "OKTA_URL"}, nil
		}
		m := detecttest.Machine{GOOS: "linux", Vars: map[string]string{"TRUSTABL_OKTA_TOKEN": planted()}}
		p, err := detect.Survey(t.Context(), opts(t, registry(t, f), m))
		if err != nil {
			t.Fatal(err)
		}
		if s := find(t, p, "okta"); s.Status != detect.StatusIncomplete {
			t.Errorf("%s (%s), notes %q", s.Status, s.Why, s.Notes)
		}
	})
}

func TestSurvey_DetectPanicsOrHangs(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		boom, hang, ok := fake("boom"), fake("hang"), fake("fine")
		boom.DetectFunc = func(context.Context, connector.Env) (connector.Availability, error) {
			panic("kaboom " + planted())
		}
		hang.DetectFunc = func(ctx context.Context, _ connector.Env) (connector.Availability, error) {
			<-ctx.Done()
			time.Sleep(time.Minute)
			return connector.Availability{}, nil
		}
		ok.DetectFunc = foundOkta
		o := opts(t, registry(t, boom, hang, ok), detecttest.Machine{GOOS: "linux"})
		o.Timeout = 100 * time.Millisecond
		start := time.Now()
		p, err := detect.Survey(t.Context(), o)
		if err != nil {
			t.Fatal(err)
		}
		if d := time.Since(start); d > 5*time.Second {
			t.Errorf("took %v", d)
		}
		if s := find(t, p, "boom"); s.Status != detect.StatusFailed || !strings.Contains(s.Why, "panic") || strings.Contains(s.Why, planted()) {
			t.Errorf("boom: %q %q", s.Status, s.Why)
		}
		if s := find(t, p, "hang"); s.Status != detect.StatusFailed || !strings.Contains(s.Why, "timeout") {
			t.Errorf("hang: %q %q", s.Status, s.Why)
		}
		if s := find(t, p, "fine"); s.Status != detect.StatusReady {
			t.Errorf("fine: %q %q", s.Status, s.Why)
		}
		time.Sleep(time.Minute) // until the one that hangs has ended
	})
}

func TestSurvey_DetectErrorKeepsVariableCredential(t *testing.T) {
	f := fake("okta")
	f.DetectFunc = func(context.Context, connector.Env) (connector.Availability, error) {
		return connector.Availability{}, errors.New("whoami failed with " + planted())
	}
	m := detecttest.Machine{GOOS: "linux", Vars: map[string]string{"TRUSTABL_OKTA_DOMAIN": "acme.okta.com", "TRUSTABL_OKTA_TOKEN": planted()}}
	p, err := detect.Survey(context.Background(), opts(t, registry(t, f), m))
	if err != nil {
		t.Fatal(err)
	}
	s := find(t, p, "okta")
	if s.Status != detect.StatusReady || !hasNote(s, "detection failed") || strings.Contains(fmt.Sprint(s.Notes), planted()) {
		t.Errorf("status %q notes %v", s.Status, s.Notes)
	}
}

func TestSurvey_ProblemCodeIsTheCause(t *testing.T) {
	f := fake("okta")
	f.DetectFunc = func(context.Context, connector.Env) (connector.Availability, error) {
		return connector.Availability{}, connector.Problemf(connector.CodeUnreachable, "no route")
	}
	p, err := detect.Survey(context.Background(), opts(t, registry(t, f), detecttest.Machine{GOOS: "linux"}))
	if err != nil {
		t.Fatal(err)
	}
	if s := find(t, p, "okta"); s.Status != detect.StatusFailed || !strings.Contains(s.Why, connector.CodeUnreachable) {
		t.Errorf("%q %q", s.Status, s.Why)
	}
}

func TestSurvey_KeychainDownUsesVariables(t *testing.T) {
	f := fake("okta")
	m := detecttest.Machine{GOOS: "linux", Vars: map[string]string{"TRUSTABL_OKTA_DOMAIN": "acme.okta.com", "TRUSTABL_OKTA_TOKEN": planted()}}
	o := opts(t, registry(t, f), m)
	o.Keyring = detecttest.BrokenKeyring(t, errors.New("locked"))
	p, err := detect.Survey(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	s := find(t, p, "okta")
	if s.Status != detect.StatusReady || s.Origin != detect.OriginEnv {
		t.Errorf("status %q origin %q", s.Status, s.Origin)
	}
	if p.Keychain || p.KeychainWhy == "" {
		t.Errorf("keychain %v why %q", p.Keychain, p.KeychainWhy)
	}
}

func TestSurvey_NilKeyringIsDown(t *testing.T) {
	o := opts(t, registry(t, fake("okta")), detecttest.Machine{GOOS: "linux"})
	o.Keyring = nil
	p, err := detect.Survey(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	if p.Keychain || !strings.Contains(p.KeychainWhy, "no keychain was given") {
		t.Errorf("%v %q", p.Keychain, p.KeychainWhy)
	}
}

func TestSurvey_KeychainCredentialAndDamagedItem(t *testing.T) {
	f := fake("okta")
	o := opts(t, registry(t, f), detecttest.Machine{GOOS: "linux"})
	if err := o.Keyring.Set("okta", detect.Item{Form: "token", Settings: map[string]string{"domain": "acme.okta.com"}, Credential: detect.Secret{"token": planted()}}); err != nil {
		t.Fatal(err)
	}
	p, err := detect.Survey(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	if s := find(t, p, "okta"); s.Status != detect.StatusReady || s.Origin != detect.OriginKeychain || s.From != "OS keychain" || s.Form != "token" {
		t.Errorf("%q %q %q", s.Status, s.Origin, s.From)
	}
}

func TestSurvey_NoSecretInPlan(t *testing.T) {
	f := fake("okta")
	f.DetectFunc = foundOkta
	o := opts(t, registry(t, f), detecttest.Machine{GOOS: "linux"})
	p, err := detect.Survey(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	for _, verb := range []string{"%v", "%+v", "%#v"} {
		if out := fmt.Sprintf(verb, p); strings.Contains(out, planted()) {
			t.Errorf("%s holds the secret", verb)
		}
	}
	if find(t, p, "okta").Credential["token"] != planted() {
		t.Error("credential missing from the source")
	}
}

func TestPlan_JobsAreCopies(t *testing.T) {
	f := fake("okta")
	f.DetectFunc = foundOkta
	p, err := detect.Survey(context.Background(), opts(t, registry(t, f), detecttest.Machine{GOOS: "linux"}))
	if err != nil {
		t.Fatal(err)
	}
	jobs := p.Jobs()
	if len(jobs) != 1 || jobs[0].Connector == nil || jobs[0].Credential["token"] != planted() || jobs[0].Settings["domain"] != "acme.okta.com" {
		t.Fatalf("jobs %+v", jobs)
	}
	clear(jobs[0].Credential)
	clear(jobs[0].Settings)
	s := find(t, p, "okta")
	if s.Credential["token"] != planted() || s.Settings["domain"] != "acme.okta.com" {
		t.Error("the source changed")
	}
}

func TestSurvey_ScopesCopied(t *testing.T) {
	f := fake("okta")
	f.DetectFunc = func(ctx context.Context, env connector.Env) (connector.Availability, error) {
		a, _ := foundOkta(ctx, env)
		a.Scopes = []string{"okta.users.read"}
		a.Access = connector.AccessRead
		a.Validated = true
		return a, nil
	}
	g := fake("github")
	g.DetectFunc = f.DetectFunc
	m := detecttest.Machine{GOOS: "linux", Vars: map[string]string{"TRUSTABL_GITHUB_DOMAIN": "acme.okta.com", "TRUSTABL_GITHUB_TOKEN": planted()}}
	p, err := detect.Survey(context.Background(), opts(t, registry(t, f, g), m))
	if err != nil {
		t.Fatal(err)
	}
	s := find(t, p, "okta")
	if len(s.Scopes) != 1 || s.Access != connector.AccessRead || !s.Validated {
		t.Errorf("okta scopes %v access %q", s.Scopes, s.Access)
	}
	if s := find(t, p, "github"); len(s.Scopes) != 0 || s.Access != "" || s.Origin != detect.OriginEnv {
		t.Errorf("github scopes %v access %q origin %q", s.Scopes, s.Access, s.Origin)
	}
}

func TestSurvey_SkippedAndElevatedAndNilStore(t *testing.T) {
	f := fake("okta")
	st := state.New()
	if err := st.MarkSkipped("okta"); err != nil {
		t.Fatal(err)
	}
	m := detecttest.Machine{GOOS: "linux", Elevated: true}
	o := opts(t, registry(t, f), m)
	o.Store = st
	p, err := detect.Survey(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	if !find(t, p, "okta").Skipped || !p.Elevated {
		t.Error("skipped or elevated not carried")
	}
	o.Store = nil
	if p, err = detect.Survey(context.Background(), o); err != nil || find(t, p, "okta").Skipped {
		t.Errorf("nil store: %v", err)
	}
}

func TestSurvey_OrderIsByID(t *testing.T) {
	var fs []connector.Connector
	for _, id := range []string{"d", "b", "a", "c"} {
		f := fake(id)
		d := map[string]time.Duration{"a": 30 * time.Millisecond, "b": 10 * time.Millisecond}[id]
		f.DetectFunc = func(context.Context, connector.Env) (connector.Availability, error) {
			time.Sleep(d)
			return connector.Availability{}, nil
		}
		fs = append(fs, f)
	}
	p, err := detect.Survey(context.Background(), opts(t, registry(t, fs...), detecttest.Machine{GOOS: "linux"}))
	if err != nil {
		t.Fatal(err)
	}
	for i, id := range []string{"a", "b", "c", "d"} {
		if p.Sources[i].ID != id {
			t.Errorf("source %d is %s", i, p.Sources[i].ID)
		}
	}
}

// checked is a source whose connector tells what it would not read (connector.Checker).
type checked struct {
	*connectortest.Fake
	check func(connector.Input) error
}

func (c checked) Check(in connector.Input) error { return c.check(in) }

// clusterFake is pointed at a cluster by its address or by a config file, and finds
// the config of this machine when there is one. cli is its command line tool.
func clusterFake(config string) *connectortest.Fake {
	f := connectortest.NewFake("cluster")
	f.Meta.Category = connector.CategoryCloud
	f.Meta.Probes = []connector.Probe{{Kind: connector.ProbeCommand, Name: "cli"}}
	f.Meta.Spec = connector.Spec{
		Settings:        []connector.Field{{Name: "name"}, {Name: "address"}, {Name: "token_file"}, {Name: "config"}},
		Ways:            []connector.Way{{Needs: []string{"address", "token_file"}}, {Needs: []string{"config"}}},
		AddressSettings: []string{"address", "token_file", "config"},
	}
	f.DetectFunc = func(context.Context, connector.Env) (connector.Availability, error) {
		if config == "" {
			return connector.Availability{}, nil
		}
		return connector.Availability{Detected: true, From: "its config", Settings: map[string]string{"config": config}}, nil
	}
	return f
}

// A source with two ways to set it up is connected once one of them is whole, also on
// a machine that shows no other sign of it, and never because its tool is here. A
// source that reads the hosts of others waits for one that is really read.
func TestSurvey_Ways(t *testing.T) {
	const address, token, config, name = "TRUSTABL_CLUSTER_ADDRESS", "TRUSTABL_CLUSTER_TOKEN_FILE", "TRUSTABL_CLUSTER_CONFIG", "TRUSTABL_CLUSTER_NAME"
	const how = "set " + address + " and " + token + ", or " + config
	tool := map[string]string{"cli": "/usr/bin/cli"}
	for _, c := range []struct {
		what            string
		path, vars      map[string]string
		found           string
		status, why     string
		detected, asked bool
	}{
		{"nothing", nil, nil, "", detect.StatusNotDetected, "", false, false},
		{"only its tool", tool, nil, "", detect.StatusIncomplete, how, true, false},
		{"its config is here", nil, nil, "/c", detect.StatusReady, "", true, false},
		{"an address and a token", nil, map[string]string{address: "https://a.corp.test", token: "/t"}, "", detect.StatusReady, "", true, true},
		{"a config", nil, map[string]string{config: "/c"}, "", detect.StatusReady, "", true, true},
		{"half of one", nil, map[string]string{address: "https://a.corp.test"}, "", detect.StatusIncomplete, "set " + token, true, true},
		{"only a name", nil, map[string]string{name: "mine"}, "", detect.StatusIncomplete, how, false, true},
		{"blank", nil, map[string]string{config: " "}, "", detect.StatusNotDetected, "", false, false},
	} {
		p, err := detect.Survey(t.Context(), opts(t, registry(t, clusterFake(c.found), a2aFake()), detecttest.Machine{GOOS: "linux", Path: c.path, Vars: c.vars}))
		if err != nil {
			t.Fatal(err)
		}
		s := find(t, p, "cluster")
		if s.Status != c.status || s.Why != c.why || s.Detected != c.detected || s.Asked != c.asked || s.Unusable {
			t.Errorf("%s: %s (%s), detected %v, asked %v, unusable %v", c.what, s.Status, s.Why, s.Detected, s.Asked, s.Unusable)
		}
		want := detect.StatusNoHosts
		if c.status == detect.StatusReady {
			want = detect.StatusReady
		}
		if got := find(t, p, "a2a").Status; got != want {
			t.Errorf("%s: the source of hosts is %s, want %s", c.what, got, want)
		}
	}
}

// What a connector would refuse before it asks anybody anything is said here, in its
// own words, and not found out by a pass.
func TestSurvey_AsksTheConnector(t *testing.T) {
	client := connector.NewClient(connector.ClientOptions{AllowPlainHTTP: true})
	refuse := func(in connector.Input) error {
		if in.Client != client || in.Settings["config"] != "/c" {
			return connector.Problemf(connector.CodeNotConnected, "asked with %v and not the run's client", in.Settings)
		}
		return connector.Problemf(connector.CodeNotConnected, "the config signs in through a command")
	}
	for _, c := range []struct {
		what     string
		found    string
		vars     map[string]string
		check    func(connector.Input) error
		status   string
		why      string
		unusable bool
	}{
		{"found and refused", "/c", nil, refuse, detect.StatusIncomplete, "the config signs in through a command", true},
		{"set and refused", "", map[string]string{"TRUSTABL_CLUSTER_CONFIG": "/c"}, refuse, detect.StatusIncomplete, "the config signs in through a command", true},
		{"nothing to ask about", "", nil, refuse, detect.StatusNotDetected, "", false},
		{"fine", "/c", nil, func(connector.Input) error { return nil }, detect.StatusReady, "", false},
		{"one that panics is left to its pass", "/c", nil, func(connector.Input) error { panic("boom") }, detect.StatusReady, "", false},
	} {
		o := opts(t, registry(t, checked{clusterFake(c.found), c.check}), detecttest.Machine{GOOS: "linux", Vars: c.vars})
		o.Client = client
		p, err := detect.Survey(t.Context(), o)
		if err != nil {
			t.Fatal(err)
		}
		s := find(t, p, "cluster")
		if s.Status != c.status || s.Why != c.why || s.Unusable != c.unusable {
			t.Errorf("%s: %s (%s), unusable %v", c.what, s.Status, s.Why, s.Unusable)
		}
		if jobs := len(p.Jobs()); (jobs == 1) != (c.status == detect.StatusReady) {
			t.Errorf("%s: %d jobs", c.what, jobs)
		}
	}
}
