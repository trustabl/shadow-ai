package cli

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connector/connectortest"
	"github.com/trustabl/shadow-ai/connectors/a2acards"
	"github.com/trustabl/shadow-ai/connectors/all"
	"github.com/trustabl/shadow-ai/connectors/ecs"
	"github.com/trustabl/shadow-ai/connectors/fleet"
	"github.com/trustabl/shadow-ai/connectors/opentelemetry"
	"github.com/trustabl/shadow-ai/detect"
	"github.com/trustabl/shadow-ai/detect/detecttest"
)

// answers makes a fake source answer a trial: nil is a credential that works.
func answers(f *connectortest.Fake, err error) *connectortest.Fake {
	f.SyncFunc = func(context.Context, connector.Input) (*connector.Output, error) {
		if err != nil {
			return nil, err
		}
		return &connector.Output{Read: 1}, nil
	}
	return f
}

// finds makes a fake source find a login on the machine.
func finds(f *connectortest.Fake, av connector.Availability) *connectortest.Fake {
	av.Detected = true
	f.DetectFunc = func(context.Context, connector.Env) (connector.Availability, error) { return av, nil }
	return f
}

var (
	errRefused  = connector.Problemf(connector.CodeCredentialRefused, "the provider refused the credential (401)")
	errNoAnswer = connector.Problemf(connector.CodeUnreachable, "the provider did not answer in time")
)

// githubSource is a code host whose login gh has, with what it may do.
func githubSource(access connector.Access) *connectortest.Fake {
	f := fakeSource("github", connector.Probe{Kind: connector.ProbeCommand, Name: "gh"})
	f.Meta.Name, f.Meta.Category = "GitHub organization repos", connector.CategoryCode
	f.Meta.Spec.Settings = []connector.Field{{Name: "orgs", Required: true, List: true}}
	return finds(f, connector.Availability{From: "gh auth token", Credential: map[string]string{"token": planted()}, Validated: true, Access: access})
}

// TestConnections_Screen is the approved screen, word for word.
func TestConnections_Screen(t *testing.T) {
	cluster := finds(connectortest.NewFake("cluster-kubernetes"), connector.Availability{
		From: "~/.kube/config", Settings: map[string]string{"kubeconfig": "/home/dana/.kube/config"}})
	cluster.Meta.Spec = connector.Spec{
		Settings: []connector.Field{{Name: "api_url"}, {Name: "kubeconfig"}},
		Ways:     []connector.Way{{Needs: []string{"api_url"}}, {Needs: []string{"kubeconfig"}}},
	}
	litellm := answers(fakeSource("litellm"), errNoAnswer)
	litellm.Meta.Spec = connector.Spec{
		Settings:        []connector.Field{{Name: "url", Required: true}},
		Credentials:     []connector.CredentialForm{{Name: "api_key", Fields: []connector.Field{{Name: "api_key", Required: true}}}},
		AddressSettings: []string{"url"},
	}
	okta := answers(fakeSource("okta"), errRefused)
	okta.Meta.Name = "Okta"
	sources := []connector.Connector{
		cluster,
		finds(fakeSource("fleet"), connector.Availability{From: "fleetctl", Credential: map[string]string{"token": planted()}, Access: connector.AccessRead}),
		githubSource(connector.AccessWrite),
		litellm,
		okta,
		fakeSource("slack", connector.Probe{Kind: connector.ProbeApp, Name: "Slack"}),
	}
	for i := range 20 {
		sources = append(sources, fakeSource(fmt.Sprintf("source-%02d", i)))
	}
	m := detecttest.Machine{GOOS: "linux", Home: "/home/dana", Apps: []string{"Slack"}, Vars: map[string]string{
		"TRUSTABL_GITHUB_ORGS": "acme", "TRUSTABL_LITELLM_URL": "https://litellm.corp.test/v1", "TRUSTABL_LITELLM_API_KEY": planted()}}
	d := testDeps(t, registryOf(t, sources...), m)
	store(t, d, "okta", detect.Item{Form: "token", Credential: detect.Secret{"token": planted()}})

	code, out, errOut := runDeps(d, "connections")
	if want := "Trying 5 credentials with read-only requests.\n\n"; errOut != want {
		t.Errorf("stderr is\n%q\nwant\n%q", errOut, want)
	}
	const want = `SOURCE              CREDENTIAL                RESULT
cluster-kubernetes  ~/.kube/config            works
fleet               fleetctl (borrowed)       works
github              gh (borrowed)             works, can change data
litellm             TRUSTABL_LITELLM_API_KEY  no answer
okta                OS keychain               refused

github: this credential can change data. Discover only reads, but a read-only one is safer: discover connect github
litellm: https://litellm.corp.test did not answer. Check the address, and that this machine can reach it.
okta: Okta refused this credential. It may have expired or been revoked. Store a new one: discover connect okta
slack: its app is on this machine, but there is no credential yet. Add one: discover connect slack

The other 20 sources are not set up here. See them all: discover sources
`
	if out != want || code != ExitPartial {
		t.Errorf("exit %d\n%s\nwant\n%s", code, out, want)
	}

	// The other half of the screen: a new credential is stored, and that one source is tried.
	answers(okta, nil)
	code, out, errOut = runDeps(d, "connections", "okta")
	if errOut != "Trying 1 credential with read-only requests.\n\n" || out != "SOURCE  CREDENTIAL   RESULT\nokta    OS keychain  works\n" || code != 0 {
		t.Errorf("exit %d\n%s%s", code, errOut, out)
	}
	if in := okta.Inputs(); len(in) != 2 || in[1].Credential["token"] != planted() {
		t.Errorf("okta was tried %d times", len(in))
	}
}

// store puts an item in the keychain of a test.
func store(t *testing.T, d deps, id string, item detect.Item) {
	t.Helper()
	if err := d.keyring(true).Set(id, item); err != nil {
		t.Fatal(err)
	}
}

// says are the lines about one source.
func says(out, id string) []string {
	var lines []string
	for _, line := range strings.Split(out, "\n") {
		if rest, ok := strings.CutPrefix(line, id+": "); ok {
			lines = append(lines, rest)
		}
	}
	return lines
}

// row are the cells of one source, or nil when it has no row.
func row(out, id string) []string {
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, id+" ") {
			return regexp.MustCompile(` {2,}`).Split(strings.TrimSpace(line), -1)[1:]
		}
	}
	return nil
}

func wantRow(t *testing.T, name, out, id, credential, result string) {
	t.Helper()
	if got := row(out, id); len(got) != 2 || got[0] != credential || got[1] != result {
		t.Errorf("%s: %s has the row %q, want %q and %q:\n%s", name, id, got, credential, result, out)
	}
}

// What each result says and where it sends the reader, by where the credential came from.
func TestConnections_WhatToDo(t *testing.T) {
	const docs = "What it needs: https://github.com/trustabl/shadow-ai/blob/main/docs/connectors/acme.md"
	problem := func(code, msg string) error { return connector.Problemf(code, "%s", msg) }
	borrowed := func(from string) *connector.Availability {
		return &connector.Availability{From: from, Credential: map[string]string{"token": planted()}}
	}
	for _, c := range []struct {
		name               string
		found              *connector.Availability
		env                bool
		err                error
		credential, result string
		line               string
	}{
		{"a variable, refused", nil, true, errRefused, "TRUSTABL_ACME_TOKEN", "refused",
			"Acme refused this credential. It may have expired or been revoked. Set a new one in TRUSTABL_ACME_TOKEN."},
		{"a program's login, refused", borrowed("acmectl auth token"), false, errRefused, "acmectl (borrowed)", "refused",
			"Acme refused this credential. It may have expired or been revoked. Sign in to acmectl again, or give Discover one of its own: discover connect acme"},
		{"another tool's variable, refused", borrowed("ACME_TOKEN"), false, errRefused, "ACME_TOKEN (borrowed)", "refused",
			"Acme refused this credential. It may have expired or been revoked. Set a new one in ACME_TOKEN, or give Discover one of its own: discover connect acme"},
		{"another tool's file, refused", borrowed("~/.acme/config"), false, errRefused, "~/.acme/config (borrowed)", "refused",
			"Acme refused this credential. It may have expired or been revoked. Set a new one in ~/.acme/config, or give Discover one of its own: discover connect acme"},
		{"the source's own words", nil, true, problem(connector.CodeCredentialRefused, "Acme refused the token (token_expired)"), "TRUSTABL_ACME_TOKEN", "refused",
			"Acme refused the token (token_expired). Set a new one in TRUSTABL_ACME_TOKEN."},
		{"no permission", nil, true, problem(connector.CodeMissingPermission, "the credential lacks a permission (403, needs audit:read)"), "TRUSTABL_ACME_TOKEN", "no permission",
			"the credential lacks a permission (403, needs audit:read). " + docs},
		{"no permission, with no reason", nil, true, problem(connector.CodeMissingPermission, "nothing could be read"), "TRUSTABL_ACME_TOKEN", "no permission",
			"this credential may not read what Discover asks for. " + docs},
		{"not licensed", nil, true, problem(connector.CodeNotLicensed, "nothing could be read"), "TRUSTABL_ACME_TOKEN", "not licensed",
			"the plan of this account does not include what Discover asks for. " + docs},
		{"busy", nil, true, problem(connector.CodeRateLimited, "the provider asked to slow down (429)"), "TRUSTABL_ACME_TOKEN", "busy",
			"Acme asked to slow down (429). Try again later."},
		{"no answer", nil, true, errNoAnswer, "TRUSTABL_ACME_TOKEN", "no answer",
			"Acme did not answer. Check that this machine can reach it."},
		{"a certificate", nil, true, problem(connector.CodeUnreachable, "the provider's certificate is not trusted"), "TRUSTABL_ACME_TOKEN", "no answer",
			"Acme's certificate is not trusted. Check that this machine can reach it."},
		{"broken", nil, true, problem(connector.CodeProviderError, "the provider had an error (503)"), "TRUSTABL_ACME_TOKEN", "failed",
			"Acme had an error (503)."},
		{"a page in place of data", nil, true, problem(connector.CodeProviderError, "nothing could be read"), "TRUSTABL_ACME_TOKEN", "failed",
			"Acme gave no answer that Discover can read."},
		{"busy, with no reason", nil, true, problem(connector.CodeRateLimited, "nothing could be read"), "TRUSTABL_ACME_TOKEN", "busy",
			"Acme asked to slow down. Try again later."},
		{"not one to read with", nil, true, problem(connector.CodeNotConnected, "the server keeps traces by tenant and none is set"), "TRUSTABL_ACME_TOKEN", "not connected",
			"the server keeps traces by tenant and none is set."},
	} {
		f := answers(fakeSource("acme"), c.err)
		f.Meta.Name = "Acme"
		if c.found != nil {
			finds(f, *c.found)
		}
		m := detecttest.Machine{GOOS: "linux"}
		if c.env {
			m.Vars = map[string]string{"TRUSTABL_ACME_TOKEN": planted()}
		}
		code, out, errOut := runDeps(testDeps(t, registryOf(t, f), m), "connections")
		wantRow(t, c.name, out, "acme", c.credential, c.result)
		if got := says(out, "acme"); len(got) != 1 || got[0] != c.line {
			t.Errorf("%s: says %q, want %q", c.name, got, c.line)
		}
		if code != ExitPartial || strings.Contains(out+errOut, planted()) {
			t.Errorf("%s: exit %d, or a value was printed:\n%s%s", c.name, code, errOut, out)
		}
	}
}

// A login that detection already had an answer about is not sent a second time.
func TestConnections_WhatDetectionMet(t *testing.T) {
	refused := fakeSource("acme")
	refused.DetectFunc = func(context.Context, connector.Env) (connector.Availability, error) {
		return connector.Availability{Detected: true, From: "acmectl"}, errRefused
	}
	code, out, errOut := runDeps(testDeps(t, registryOf(t, refused), machine()), "connections")
	wantRow(t, "refused", out, "acme", "acmectl (borrowed)", "refused")
	if code != ExitPartial || len(refused.Inputs()) != 0 || !strings.HasPrefix(errOut, "Trying 1 credential ") {
		t.Errorf("exit %d, tried %d times:\n%s", code, len(refused.Inputs()), errOut)
	}

	// The login works, and what is missing is what to read with it.
	gh := githubSource(connector.AccessRead)
	code, out, _ = runDeps(testDeps(t, registryOf(t, gh), machine()), "connections")
	wantRow(t, "no organization", out, "github", "gh (borrowed)", "works")
	if got := says(out, "github"); code != 0 || len(got) != 1 || got[0] != "name the organization to read: discover --org github:NAME" {
		t.Errorf("exit %d, says %q", code, got)
	}

	// Detection that fails without a login has nothing to try.
	broken := fakeSource("acme")
	broken.DetectFunc = func(context.Context, connector.Env) (connector.Availability, error) {
		return connector.Availability{}, errors.New("no")
	}
	code, out, errOut = runDeps(testDeps(t, registryOf(t, broken), machine()), "connections")
	if got := says(out, "acme"); code != 0 || errOut != "" || row(out, "acme") != nil || len(got) != 1 || got[0] != "detection failed (error)." {
		t.Errorf("exit %d, says %q:\n%s%s", code, got, errOut, out)
	}
}

// In CI, and for the login of the cloud, it tries what a run would use and no more.
func TestConnections_OnlyWhatARunWouldUse(t *testing.T) {
	m := machine()
	m.Vars = map[string]string{"GITHUB_ACTIONS": "true"}
	acme := finds(fakeSource("acme"), connector.Availability{From: "acmectl auth token", Credential: map[string]string{"token": planted()}})
	d := testDeps(t, registryOf(t, acme), m)
	code, out, errOut := runDeps(d, "connections")
	if got := says(out, "acme"); code != 0 || errOut != "" || row(out, "acme") != nil || len(acme.Inputs()) != 0 || len(got) != 1 ||
		got[0] != "in CI (GITHUB_ACTIONS), a run uses the credential of acmectl only for a source you name. To try it: discover connections acme" {
		t.Errorf("exit %d, tried %d times:\n%s%s", code, len(acme.Inputs()), errOut, out)
	}
	if code, out, _ = runDeps(d, "connections", "acme"); code != 0 || len(acme.Inputs()) != 1 {
		t.Errorf("named: exit %d, tried %d times:\n%s", code, len(acme.Inputs()), out)
	}

	// One that somebody began to set up, and that a run would leave out, does not work.
	m.Vars["TRUSTABL_GITHUB_ORGS"] = "acme"
	gh := githubSource(connector.AccessRead)
	code, out, _ = runDeps(testDeps(t, registryOf(t, gh), m), "connections")
	wantRow(t, "in CI", out, "github", "gh (borrowed)", "not connected")
	if got := says(out, "github"); code != ExitPartial || len(gh.Inputs()) != 0 || len(got) != 1 ||
		got[0] != "a borrowed credential runs under --yes or in CI only for a source named with --only." {
		t.Errorf("in CI: exit %d, says %q", code, got)
	}

	m = machine()
	m.Vars = map[string]string{"AWS_PROFILE": "ops", "AWS_REGION": "us-east-1"}
	code, out, errOut = runDeps(testDeps(t, awsSource(t), m), "connections")
	const want = "AWS_PROFILE is set here, but it is not set up. The AWS default credential chain is used once you set TRUSTABL_CLOUD_ECS_REGIONS, name the source with --only, or say yes when a run asks."
	if got := says(out, "cloud-ecs"); code != 0 || errOut != "" || row(out, "cloud-ecs") != nil || len(got) != 1 || got[0] != want {
		t.Errorf("AWS: exit %d, says %q:\n%s", code, got, errOut)
	}
}

// An organization is given as it is to a run: it names the code host, and it goes over
// the variable.
func TestConnections_Org(t *testing.T) {
	m := machine()
	m.Vars = map[string]string{"GITHUB_ACTIONS": "true", "TRUSTABL_GITHUB_ORGS": "other", "TRUSTABL_SLACK_TOKEN": planted()}
	for _, c := range []struct {
		args  []string
		slack bool
	}{
		{[]string{"--org", "github:acme"}, true},
		{[]string{"github", "--org", "github:acme"}, false},
		{[]string{"slack", "--org", "github:acme"}, true},
		{[]string{"endpoint", "--org", "github:acme"}, false},
	} {
		gh := githubSource(connector.AccessRead)
		d := testDeps(t, registryOf(t, gh, fakeSource("slack")), m)
		code, out, errOut := runDeps(d, append([]string{"connections"}, c.args...)...)
		if in := gh.Inputs(); code != 0 || len(in) != 1 || in[0].Settings["orgs"] != "acme" {
			t.Errorf("%q: exit %d, tried with %v\n%s%s", c.args, code, in, errOut, out)
		}
		if (row(out, "slack") != nil) != c.slack {
			t.Errorf("%q: slack is there or not:\n%s", c.args, out)
		}
	}
	d := testDeps(t, registryOf(t, githubSource(connector.AccessRead)), detecttest.Machine{GOOS: "linux", Vars: map[string]string{"TRUSTABL_GITHUB_TOKEN": planted()}})
	code, out, _ := runDeps(d, "connections")
	if got := says(out, "github"); code != ExitPartial || len(got) != 1 || got[0] != "set TRUSTABL_GITHUB_ORGS, or name the organization with --org github:NAME" {
		t.Errorf("a token and no organization: exit %d, says %q", code, got)
	}
	if code, _, errOut := runDeps(d, "connections", "--org", "acme"); code != ExitError || !strings.Contains(errOut, "--org") {
		t.Errorf("a wrong --org: exit %d: %s", code, errOut)
	}
}

func TestConnections_NothingSetUp(t *testing.T) {
	d := testDeps(t, registryOf(t, fakeSource("okta"), fakeSource("slack")), machine())
	// It opens no state folder, so it can work beside a run.
	d.stateDir = func() (string, error) { return "", errors.New("no state folder") }
	code, out, errOut := runDeps(d, "connections")
	if want := "No source is set up here, so there is nothing to try.\n\nSee every source: discover sources\n"; code != 0 || out != want || errOut != "" {
		t.Errorf("exit %d\n%s%s", code, errOut, out)
	}
	code, out, _ = runDeps(d, "connections", "okta")
	wantRow(t, "named", out, "okta", "none", "not connected")
	if got := says(out, "okta"); code != ExitPartial || len(got) != 1 || got[0] != "set TRUSTABL_OKTA_TOKEN, or store a credential: discover connect okta" {
		t.Errorf("named: exit %d, says %q", code, got)
	}
	if strings.Contains(out, "slack") || strings.Contains(out, "other") {
		t.Errorf("says something of a source that was not named:\n%s", out)
	}
}

func TestConnections_Keychain(t *testing.T) {
	d := testDeps(t, threeSources(t), machine())
	d.keyring = func(bool) detect.Keyring { return detecttest.LockedKeyring("slack") }
	code, out, _ := runDeps(d, "connections")
	wantRow(t, "locked", out, "slack", "OS keychain", "locked")
	if got := says(out, "slack"); code != ExitPartial || len(got) != 1 || got[0] != storedIsLocked+"." || strings.Contains(out, "cannot be used here") {
		t.Errorf("locked: exit %d, says %q:\n%s", code, got, out)
	}

	d.keyring = func(bool) detect.Keyring { return detecttest.BrokenKeyring(t, errors.New("no bus")) }
	code, out, _ = runDeps(d, "connections")
	if !strings.Contains(out, "\nThe OS keychain cannot be used here (") || strings.Contains(out, "discover connect") || code != 0 {
		t.Errorf("no keychain: exit %d:\n%s", code, out)
	}
	if got := says(out, "okta"); len(got) != 1 || got[0] != "its app is on this machine, but there is no credential yet. Add one: set TRUSTABL_OKTA_TOKEN" {
		t.Errorf("no keychain: says %q", got)
	}

	d = testDeps(t, registryOf(t, fakeSource("slack")), machine())
	d.keyring = func(bool) detect.Keyring { return damagedKeyring{detecttest.MockKeyring(t)} }
	code, out, _ = runDeps(d, "connections")
	if got := says(out, "slack"); code != ExitPartial || len(got) != 1 || got[0] != `the stored credential cannot be read; run "discover connect slack" again.` {
		t.Errorf("damaged: exit %d, says %q:\n%s", code, got, out)
	}
}

func TestConnections_Elevated(t *testing.T) {
	m := machine()
	m.Elevated = true
	_, out, _ := runDeps(testDeps(t, threeSources(t), m), "connections")
	if !strings.Contains(out, "\nDiscover runs as an administrator here, so it asks no other program for its login.\n") {
		t.Errorf("no word of it:\n%s", out)
	}
}

// A name that is not known may be a token pasted by mistake.
func TestConnections_NeverEchoesTheArgument(t *testing.T) {
	code, out, errOut := runDeps(testDeps(t, threeSources(t), machine()), "connections", "okta", planted())
	if code != 2 || out != "" || !strings.Contains(errOut, "there is no source with that name") || strings.Contains(errOut, planted()) {
		t.Errorf("exit %d\n%s%s", code, errOut, out)
	}
}

func TestConnections_TheScansNeedNone(t *testing.T) {
	code, out, _ := runDeps(testDeps(t, threeSources(t), machine()), "connections", "code", "endpoint")
	if code != 0 || strings.Count(out, "is built in, so there is nothing to connect") != 2 || strings.Contains(out, "SOURCE") {
		t.Errorf("exit %d\n%s", code, out)
	}
}

// A source that reads the hosts of others is tried only with hosts of its own.
func TestConnections_Hosts(t *testing.T) {
	a2a := connectortest.NewFake("a2a-cards")
	a2a.Meta.Needs = []string{connector.NeedHosts}
	a2a.Meta.Spec = connector.Spec{Settings: []connector.Field{{Name: "hosts", List: true}}}
	d := testDeps(t, registryOf(t, a2a), machine())
	if code, out, _ := runDeps(d, "connections"); code != 0 || strings.Contains(out, "a2a-cards") {
		t.Errorf("no hosts: exit %d\n%s", code, out)
	}
	code, out, _ := runDeps(d, "connections", "a2a-cards")
	wantRow(t, "named", out, "a2a-cards", "none", "not connected")
	if got := says(out, "a2a-cards"); code != ExitPartial || len(got) != 1 || got[0] != "list the hosts to read in TRUSTABL_A2A_CARDS_HOSTS." {
		t.Errorf("named: exit %d, says %q", code, got)
	}
	m := machine()
	m.Vars = map[string]string{"TRUSTABL_A2A_CARDS_HOSTS": "agents.corp.test"}
	code, out, errOut := runDeps(testDeps(t, registryOf(t, a2a), m), "connections")
	wantRow(t, "with hosts", out, "a2a-cards", "none needed", "works")
	if code != 0 || errOut != "Trying 1 source with read-only requests.\n\n" || len(a2a.Inputs()) != 1 {
		t.Errorf("with hosts: exit %d\n%s", code, errOut)
	}
}

// Hosts that have no agent card were read, however many there are. A run says the same.
func TestConnections_ManyHosts(t *testing.T) {
	var hosts []string
	for range 5 {
		srv := httptest.NewServer(http.NotFoundHandler())
		defer srv.Close()
		hosts = append(hosts, srv.URL)
	}
	m := machine()
	m.Vars = map[string]string{"TRUSTABL_A2A_CARDS_HOSTS": strings.Join(hosts, ",")}
	d := testDeps(t, registryOf(t, a2acards.New()), m)
	d.client = &connector.ClientOptions{AllowPlainHTTP: true}
	code, out, _ := runDeps(d, "connections")
	wantRow(t, "no card", out, "a2a-cards", "none needed", "works")
	if code != 0 {
		t.Errorf("exit %d\n%s", code, out)
	}
}

// A server that wants a sign-in, where none is set, did not refuse a credential.
func TestConnections_WantsASignIn(t *testing.T) {
	f := answers(fakeSource("acme"), connector.Problemf(connector.CodeMissingPermission, "the credential lacks a permission (403)"))
	f.Meta.Name = "Acme"
	f.Meta.Category = connector.CategoryTelemetry
	f.Meta.Spec.Ambient = "no credential where the server asks for none"
	f.Meta.Spec.Settings = []connector.Field{{Name: "url", Required: true}}
	m := machine()
	m.Vars = map[string]string{"TRUSTABL_ACME_URL": "https://acme.corp.test"}
	code, out, _ := runDeps(testDeps(t, registryOf(t, f), m), "connections")
	wantRow(t, "no sign-in", out, "acme", "none needed", "no permission")
	if got := says(out, "acme"); code != ExitPartial || len(got) != 1 || got[0] != "Acme refused a request that had no credential. Add one: discover connect acme" {
		t.Errorf("exit %d, says %q", code, got)
	}
}

// A source that reads files takes no credential, so none is asked for.
func TestConnections_Files(t *testing.T) {
	m := machine()
	m.Vars = map[string]string{"TRUSTABL_OPENTELEMETRY_PATH": filepath.Join(t.TempDir(), "nothing-here")}
	code, out, _ := runDeps(testDeps(t, registryOf(t, opentelemetry.New()), m), "connections")
	wantRow(t, "a wrong path", out, "opentelemetry", "none needed", "failed")
	if got := says(out, "opentelemetry"); code != ExitPartial || len(got) != 1 || got[0] != "the path: could not be opened. Check that it exists and that you may read it." {
		t.Errorf("exit %d, says %q", code, got)
	}
	f := answers(fakeSource("acme"), connector.Problemf(connector.CodeMissingPermission, "a.json: could not be opened."))
	f.Meta.Category = connector.CategoryTelemetry
	f.Meta.Spec = connector.Spec{Settings: []connector.Field{{Name: "path", Required: true}}}
	m.Vars = map[string]string{"TRUSTABL_ACME_PATH": t.TempDir()}
	code, out, _ = runDeps(testDeps(t, registryOf(t, f), m), "connections")
	if got := says(out, "acme"); code != ExitPartial || len(got) != 1 || !strings.HasPrefix(got[0], "a.json: could not be opened. What it needs: ") {
		t.Errorf("exit %d, says %q", code, got)
	}
}

// A run that is stopped stops the trials, and shows no half of a table.
func TestConnections_Stopped(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	okta := fakeSource("okta")
	okta.SyncFunc = func(ctx context.Context, _ connector.Input) (*connector.Output, error) {
		cancel()
		<-ctx.Done()
		return nil, ctx.Err()
	}
	m := machine()
	m.Vars = map[string]string{"TRUSTABL_OKTA_TOKEN": planted()}
	var out, errOut strings.Builder
	code := runWithContext(ctx, []string{"connections"}, &out, &errOut, time.Now, testDeps(t, registryOf(t, okta), m))
	if code != ExitError || out.Len() != 0 || !strings.HasSuffix(errOut.String(), "\ndiscover: stopped\n") {
		t.Errorf("exit %d\n%s%s", code, errOut.String(), out.String())
	}
}

// Every built-in source, on a machine that has nothing: none is tried, and one that is
// named says what it needs.
func TestConnections_BuiltIn(t *testing.T) {
	reg, err := all.Registry()
	if err != nil {
		t.Fatal(err)
	}
	d := testDeps(t, reg, detecttest.Machine{GOOS: "linux"})
	if code, out, errOut := runDeps(d, "connections"); code != 0 || errOut != "" || !strings.HasPrefix(out, "No source is set up here") {
		t.Errorf("exit %d\n%s%s", code, errOut, out)
	}
	for _, c := range reg.All() {
		info := c.Info()
		// The AWS sources ask the machine this test runs on for its own login.
		if info.ID == ecs.ID || info.ID == "bedrock-agentcore" {
			continue
		}
		code, out, errOut := runDeps(d, "connections", info.ID)
		wantRow(t, "named", out, info.ID, "none", "not connected")
		if got := says(out, info.ID); code != ExitPartial || errOut != "" || len(got) != 1 || len(got[0]) < 20 {
			t.Errorf("%s: exit %d, says %q\n%s", info.ID, code, got, errOut)
		}
	}
}

// A fleetctl login over plain http is not used. This command, a run that did not name
// Fleet and the run's page all say why.
func TestConnections_FleetLoginOverPlainHTTP(t *testing.T) {
	const home, why = "/home/dana", "the url found on this machine must start with https://, because a credential is never sent over plain http"
	m := detecttest.Machine{GOOS: "linux", Home: home, Files: map[string][]byte{
		filepath.Join(home, ".fleet", "config"): []byte("contexts:\n  default:\n    address: http://fleet.corp.test:1337\n    token: " + planted() + "\n"),
	}}
	d := testDeps(t, registryOf(t, fleet.New()), m)
	code, out, _ := runDeps(d, "connections")
	if got := says(out, "fleet"); code != ExitPartial || len(got) != 1 || got[0] != why+"." {
		t.Errorf("exit %d:\n%s", code, out)
	}
	if strings.Contains(out, planted()) || strings.Contains(out, "fleet.corp.test") {
		t.Errorf("shows a value:\n%s", out)
	}
	dir := filepath.Join(t.TempDir(), "r")
	_, out, errOut := runDeps(d, "--no-endpoint", "--yes", "--out", dir)
	if !strings.Contains(out, "\nSources not connected: fleet\n") || !strings.Contains(errOut, "note: fleet is not connected: "+why+"\n") {
		t.Errorf("the run says\n%s%s", out, errOut)
	}
	sources, _ := pageData(t, dir)["sources"].(map[string]any)
	src, _ := sources["fleet"].(map[string]any)
	if src["setup"] != "T"+why[1:]+"." {
		t.Errorf("the page says %v", src["setup"])
	}
}

// A run refuses the whole source when one address in a list is plain http, so such a
// source is not tried.
func TestConnections_PlainHTTPInAList(t *testing.T) {
	reg, err := all.Registry()
	if err != nil {
		t.Fatal(err)
	}
	reg = offline(t, reg)
	token := aFile(t, t.TempDir(), "token")
	for _, tc := range []struct {
		id, setting, list string
		// others are what the source needs besides the list.
		others map[string]string
	}{
		{"a2a-cards", "hosts", "agents.corp.test,%s://cards.corp.test", nil},
		{"cloud-ecs", "registries", "ghcr.io,%s://registry.corp.test", map[string]string{"regions": "us-east-1"}},
		{"cluster-kubernetes", "registries", "ghcr.io,%s://registry.corp.test",
			map[string]string{"api_url": "https://k8s.corp.test", "token_file": token}},
		{"copilot-studio", "dataverse", "env1=%s://acme.crm.corp.test", map[string]string{
			"tenant_id": "11111111-1111-1111-1111-111111111111", "client_id": "app", "client_secret": planted()}},
	} {
		for scheme, result := range map[string]string{"https": "works", "http": notConnected} {
			m := detecttest.Machine{GOOS: "linux", Vars: map[string]string{detect.VarName(tc.id, tc.setting): fmt.Sprintf(tc.list, scheme)}}
			for name, v := range tc.others {
				m.Vars[detect.VarName(tc.id, name)] = v
			}
			_, out, _ := runDeps(testDeps(t, reg, m), "connections", tc.id)
			if got := row(out, tc.id); len(got) != 2 || got[1] != result {
				t.Errorf("%s with an %s address in %s has the row %q, want %q:\n%s", tc.id, scheme, tc.setting, got, result, out)
			}
			want := ""
			if scheme == "http" {
				want = detect.VarName(tc.id, tc.setting) + " must hold no http:// address, because a run reads over https only."
			}
			if got := strings.Join(says(out, tc.id), " "); got != want {
				t.Errorf("%s, %s: says %q, want %q", tc.id, scheme, got, want)
			}
		}
	}
}

// A source that was given a setting and no credential names the variables it still
// needs, here and in a run. With no keychain to store one in, that is all it says.
func TestConnections_NamesWhatIsMissing(t *testing.T) {
	reg, err := all.Registry()
	if err != nil {
		t.Fatal(err)
	}
	m := detecttest.Machine{GOOS: "linux", Vars: map[string]string{}}
	var half []connector.Info
	for _, c := range reg.All() {
		// One that can read with no credential is set up by its address alone.
		if info := c.Info(); len(info.Spec.Credentials) > 0 && len(info.Spec.Settings) > 0 && info.Spec.Ambient == "" {
			half = append(half, info)
			m.Vars[detect.VarName(info.ID, info.Spec.Settings[0].Name)] = "x"
		}
	}
	d := testDeps(t, offline(t, reg), m)
	_, stored, _ := runDeps(d, "connections")
	_, _, run := aRun(t, d)
	d.keyring = func(bool) detect.Keyring { return detecttest.BrokenKeyring(t, errors.New("locked")) }
	_, unstored, _ := runDeps(d, "connections")
	known := map[string]string{
		"fleet":   "set TRUSTABL_FLEET_TOKEN",
		"github":  "set TRUSTABL_GITHUB_TOKEN, or TRUSTABL_GITHUB_APP_ID and TRUSTABL_GITHUB_PRIVATE_KEY (and TRUSTABL_GITHUB_URL for another server than https://github.com)",
		"litellm": "set TRUSTABL_LITELLM_API_KEY",
		"okta":    "set TRUSTABL_OKTA_CLIENT_ID and TRUSTABL_OKTA_PRIVATE_KEY, or TRUSTABL_OKTA_API_TOKEN",
	}
	for _, info := range half {
		id := info.ID
		wantRow(t, "half set up", stored, id, "none", notConnected)
		line := strings.Join(says(stored, id), " ")
		why, ok := strings.CutSuffix(line, ", or store a credential: discover connect "+id)
		if !ok {
			t.Errorf("%s: says %q", id, line)
			continue
		}
		if want := known[id]; want != "" && why != want {
			t.Errorf("%s: %q, want %q", id, why, want)
		}
		delete(known, id)
		if !strings.HasPrefix(why, "set TRUSTABL_") || strings.Contains(why, detect.VarName(id, info.Spec.Settings[0].Name)) {
			t.Errorf("%s: %q names what is set, or no variable", id, why)
		}
		for _, form := range info.Spec.Credentials {
			for _, f := range form.Fields {
				if name := detect.VarName(id, f.Name); f.Required && !strings.Contains(why, name) {
					t.Errorf("%s: %q does not name %s", id, why, name)
				}
			}
		}
		if got := says(unstored, id); len(got) != 1 || got[0] != why+"." {
			t.Errorf("%s: with no keychain it says %q, want %q", id, got, why)
		}
		if !strings.Contains(run, "note: "+id+" is not connected: "+why+"\n") {
			t.Errorf("%s: the run does not say %q:\n%s", id, why, run)
		}
	}
	if len(known) != 0 {
		t.Errorf("not looked at: %v", known)
	}
}

// What this command says of a cluster is what the run says and what its page says: that
// it is not connected, and why. Nobody is asked anything to find that out.
func TestConnections_AgreesWithTheRunAboutACluster(t *testing.T) {
	const id, prefix = "cluster-kubernetes", "TRUSTABL_CLUSTER_KUBERNETES_"
	const text = "contexts:\n- name: prod\n  context:\n    cluster: prod\n    user: dana\n" +
		"clusters:\n- name: prod\n  cluster:\n    server: https://k8s.corp.test\nusers:\n- name: dana\n  user:\n    exec:\n      command: cloud\n"
	withConfig := func(text string) detecttest.Machine {
		home := t.TempDir()
		config := filepath.Join(home, ".kube", "config")
		if err := os.Mkdir(filepath.Dir(config), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(config, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return detecttest.Machine{GOOS: "linux", Home: home, Files: map[string][]byte{config: []byte(text)}}
	}
	const how = "set " + prefix + "API_URL and " + prefix + "TOKEN_FILE, or "
	token := aFile(t, t.TempDir(), "token")
	address := func(url string, more ...string) detecttest.Machine {
		vars := map[string]string{prefix + "API_URL": url, prefix + "TOKEN_FILE": token}
		for i := 0; i+1 < len(more); i += 2 {
			vars[prefix+more[i]] = more[i+1]
		}
		return detecttest.Machine{GOOS: "linux", Vars: vars}
	}
	for _, c := range []struct {
		name string
		m    detecttest.Machine
		why  string
		note bool // the run says it too: a tool that is only installed is not worth a line
	}{
		{"only kubectl", detecttest.Machine{GOOS: "linux", Path: map[string]string{"kubectl": "/usr/bin/kubectl"}}, how + prefix + "KUBECONFIG", false},
		{"half of an address", detecttest.Machine{GOOS: "linux", Vars: map[string]string{prefix + "API_URL": "https://k8s.corp.test"}}, "set " + prefix + "TOKEN_FILE", true},
		{"a login through a command", withConfig("current-context: prod\n" + text),
			"the kubeconfig's user logs in through exec, which Discover never runs: " + how + "use a context with a token or a client certificate", true},
		{"a kubeconfig that picks no context", withConfig(text), "the kubeconfig names no current-context: set " + prefix + "CONTEXT to one of its contexts", true},
		{"an address with no https", address("k8s.corp.test:6443"), prefix + "API_URL must start with https://", true},
		{"an address over plain http", address("http://k8s.corp.test"), prefix + "API_URL must start with https://, because a credential is never sent over plain http", true},
		{"a registry with a path", address("https://k8s.corp.test", "REGISTRIES", "ghcr.io/acme"), prefix + "REGISTRIES must hold registry hosts such as ghcr.io, with no path", true},
	} {
		reg, err := all.Registry()
		if err != nil {
			t.Fatal(err)
		}
		d := testDeps(t, reg, c.m)
		_, out, asked := runDeps(d, "connections")
		want := c.why + "."
		if !c.note {
			want = "kubectl is on this machine, but it is not set up. " + sentence(c.why)
		}
		if got := strings.Join(says(out, id), " "); got != want || (row(out, id) != nil) != c.note || asked != "" {
			t.Errorf("%s: says %q, want %q:\n%s%s", c.name, got, want, asked, out)
		}
		dir := filepath.Join(t.TempDir(), "r")
		_, out, errOut := runDeps(d, "--no-endpoint", "--yes", "--out", dir)
		if !regexp.MustCompile(`(?m)^Sources not connected: .*\b` + id + `\b`).MatchString(out) {
			t.Errorf("%s: the run says\n%s", c.name, out)
		}
		if got := strings.Contains(errOut, "note: "+id+" is not connected: "+c.why+"\n"); got != c.note || strings.Contains(errOut, "note: "+id) != c.note {
			t.Errorf("%s: the run notes\n%s", c.name, errOut)
		}
		sources, _ := pageData(t, dir)["sources"].(map[string]any)
		src, _ := sources[id].(map[string]any)
		if got, want := src["setup"], sentence(c.why); got != want {
			t.Errorf("%s: the page says %v, want %s", c.name, got, want)
		}
	}
}
