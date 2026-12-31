package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connector/connectortest"
	"github.com/trustabl/shadow-ai/connectors/all"
	"github.com/trustabl/shadow-ai/connectors/ecs"
	"github.com/trustabl/shadow-ai/connectors/fleet"
	"github.com/trustabl/shadow-ai/detect"
	"github.com/trustabl/shadow-ai/detect/detecttest"
	"github.com/trustabl/shadow-ai/state"
)

func planted() string { return "tok-" + strconv.Itoa(os.Getpid()) }

func tokenSpec() connector.Spec {
	return connector.Spec{
		Credentials: []connector.CredentialForm{
			{Name: "token", Fields: []connector.Field{{Name: "token", Required: true}}},
		},
	}
}

func fakeSource(id string, probes ...connector.Probe) *connectortest.Fake {
	f := connectortest.NewFake(id)
	f.Meta.Spec = tokenSpec()
	f.Meta.Probes = probes
	return f
}

func registryOf(t *testing.T, cs ...connector.Connector) *connector.Registry {
	t.Helper()
	reg, err := connector.NewRegistry(cs...)
	if err != nil {
		t.Fatal(err)
	}
	return reg
}

// threeSources are okta (app found, no credential), github (a borrowed CLI
// session) and slack (nothing found, tested live).
func threeSources(t *testing.T) *connector.Registry {
	okta := fakeSource("okta", connector.Probe{Kind: connector.ProbeApp, Name: "Okta Verify"})
	github := fakeSource("github", connector.Probe{Kind: connector.ProbeCommand, Name: "gh"})
	github.Meta.Roles = []connector.Role{connector.RoleFound, connector.RoleIdentity, connector.RoleAccess}
	github.DetectFunc = func(context.Context, connector.Env) (connector.Availability, error) {
		return connector.Availability{Detected: true, From: "gh auth token", Credential: map[string]string{"token": planted()}}, nil
	}
	slack := fakeSource("slack", connector.Probe{Kind: connector.ProbeApp, Name: "Slack"})
	slack.Meta.Tested = connector.Tested{Date: "2026-11-01", Tenant: connector.TenantTrial}
	return registryOf(t, okta, github, slack)
}

func machine() detecttest.Machine {
	return detecttest.Machine{GOOS: "linux", Home: "/home/dana", Path: map[string]string{"gh": "/usr/bin/gh"}, Apps: []string{"Okta Verify"}}
}

const (
	// builtInLine is what doctor says of the two scans on Linux, which is the
	// system the tests run as (see TestMain).
	builtInLine      = "Built in: code (live 2026-12-17, own), endpoint (live 2026-12-16, own). They need no credential.\n"
	untestedFootnote = "Untested, use at your own risk: an untested source has never run against a real account. " +
		"Tell us how one went: trustabl-discover feedback ID\n"
)

// TestDoctor_BuiltInConnectors runs doctor over every built-in connector with
// no credential anywhere: this process's TRUSTABL_ variables cleared, an empty
// keychain and a machine that holds none. No source that takes a credential may
// be connected, or reach a status that only a credential check gives, and each
// source is marked untested. A source that takes none is ready without one,
// but a2a-cards also needs a host to read, and has none here.
func TestDoctor_BuiltInConnectors(t *testing.T) {
	for _, kv := range os.Environ() {
		if k, _, _ := strings.Cut(kv, "="); strings.HasPrefix(k, "TRUSTABL_") {
			t.Setenv(k, "")
			if err := os.Unsetenv(k); err != nil {
				t.Fatal(err)
			}
		}
	}
	reg, err := all.Registry()
	if err != nil {
		t.Fatal(err)
	}
	code, out, errOut := runDeps(testDeps(t, reg, machine()), "doctor")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	columns := regexp.MustCompile(` {2,}`)
	for _, c := range reg.All() {
		info := c.Info()
		id := info.ID
		var row []string
		for _, line := range strings.Split(out, "\n") {
			if strings.HasPrefix(line, id+" ") {
				row = columns.Split(strings.TrimSpace(line), -1)
			}
		}
		if len(row) < 3 {
			t.Errorf("doctor has no row for %s:\n%s", id, out)
			continue
		}
		switch row[1] {
		case detect.StatusReady, detect.StatusRefused, detect.StatusFailed:
			if len(info.Spec.Credentials) > 0 {
				t.Errorf("%s is %q with no credential set", id, row[1])
			}
		}
		if want := info.Tested.Describe(); row[len(row)-1] != want {
			t.Errorf("%s is not marked %q: %q", id, want, row)
		}
	}
	if strings.Count(out, untestedFootnote) != 1 {
		t.Errorf("the untested line is not printed once:\n%s", out)
	}
}

// TestDoctor_PlainHTTPInAList: a run refuses the whole source when one address
// in a list is plain http, so doctor does not show such a source as connected.
func TestDoctor_PlainHTTPInAList(t *testing.T) {
	reg, err := all.Registry()
	if err != nil {
		t.Fatal(err)
	}
	token := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(token, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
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
		for scheme, want := range map[string]string{"https": detect.StatusReady, "http": detect.StatusIncomplete} {
			m := machine()
			m.Path["kubectl"] = "/usr/bin/kubectl"
			m.Vars = map[string]string{detect.VarName(tc.id, tc.setting): fmt.Sprintf(tc.list, scheme)}
			for name, v := range tc.others {
				m.Vars[detect.VarName(tc.id, name)] = v
			}
			code, out, errOut := runDeps(testDeps(t, reg, m), "doctor", "--only", tc.id)
			if code != 0 {
				t.Fatalf("%s, %s: exit %d: %s", tc.id, scheme, code, errOut)
			}
			if !regexp.MustCompile(`(?m)^` + tc.id + ` +` + want + ` `).MatchString(out) {
				t.Errorf("%s with an %s address in %s is not %q:\n%s", tc.id, scheme, tc.setting, want, out)
			}
			why := tc.id + ": " + detect.VarName(tc.id, tc.setting) + " must hold no http:// address, because a run reads over https only\n"
			if (scheme == "http") != strings.Contains(out, why) {
				t.Errorf("%s, %s: doctor gives the wrong reason:\n%s", tc.id, scheme, out)
			}
		}
	}
}

// A source that was given a setting and no credential names the variables it still
// needs, in doctor and in a run. With no keychain to store one in, that is all it says.
func TestDoctor_NamesWhatIsMissing(t *testing.T) {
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
	d := testDeps(t, reg, m)
	_, stored, _ := runDeps(d, "doctor")
	_, _, run := runDeps(d, "--no-endpoint", "--yes", "--out", filepath.Join(t.TempDir(), "r"))
	d.keyring = func(bool) detect.Keyring { return detecttest.BrokenKeyring(t, errors.New("locked")) }
	_, unstored, _ := runDeps(d, "doctor")
	says := func(out, id string) []string {
		var lines []string
		for _, line := range strings.Split(out, "\n") {
			if rest, ok := strings.CutPrefix(line, id+": "); ok {
				lines = append(lines, rest)
			}
		}
		return lines
	}
	known := map[string]string{
		"fleet":   "set TRUSTABL_FLEET_TOKEN",
		"github":  "set TRUSTABL_GITHUB_TOKEN, or TRUSTABL_GITHUB_APP_ID and TRUSTABL_GITHUB_PRIVATE_KEY (and TRUSTABL_GITHUB_URL for another server than https://github.com)",
		"litellm": "set TRUSTABL_LITELLM_API_KEY",
		"okta":    "set TRUSTABL_OKTA_CLIENT_ID and TRUSTABL_OKTA_PRIVATE_KEY, or TRUSTABL_OKTA_API_TOKEN",
	}
	for _, info := range half {
		id := info.ID
		if !regexp.MustCompile(`(?m)^` + id + ` +missing +none `).MatchString(stored) {
			t.Errorf("%s is not missing:\n%s", id, stored)
		}
		lines := says(stored, id)
		if len(lines) != 2 || lines[1] != `run "trustabl-discover connect `+id+`" to add a credential` {
			t.Errorf("%s: doctor says %q", id, lines)
			continue
		}
		why := lines[0]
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
		if got := says(unstored, id); len(got) != 1 || got[0] != why {
			t.Errorf("%s: with no keychain doctor says %q, want %q", id, got, why)
		}
		if !strings.Contains(run, "note: "+id+" is not connected: "+why+"\n") {
			t.Errorf("%s: the run does not say %q:\n%s", id, why, run)
		}
	}
	if len(known) != 0 {
		t.Errorf("not looked at: %v", known)
	}
}

// A fleetctl login over plain http is not used. Doctor, a run that did not name Fleet
// and the run's page all say why.
func TestDoctor_FleetLoginOverPlainHTTP(t *testing.T) {
	const home, why = "/home/dana", "the url found on this machine must start with https://, because a credential is never sent over plain http"
	m := detecttest.Machine{GOOS: "linux", Home: home, Files: map[string][]byte{
		filepath.Join(home, ".fleet", "config"): []byte("contexts:\n  default:\n    address: http://fleet.corp.test:1337\n    token: " + planted() + "\n"),
	}}
	d := testDeps(t, registryOf(t, fleet.New()), m)
	code, out, _ := runDeps(d, "doctor")
	if code != 0 || !regexp.MustCompile(`(?m)^fleet +incomplete +none +~/\.fleet/config `).MatchString(out) || !strings.Contains(out, "\nfleet: "+why+"\n") {
		t.Errorf("exit %d:\n%s", code, out)
	}
	if strings.Contains(out, planted()) || strings.Contains(out, "fleet.corp.test") {
		t.Errorf("doctor shows a value:\n%s", out)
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

func TestDoctor_NoConnectors(t *testing.T) {
	code, out, errOut := runDeps(testDeps(t, registryOf(t), machine()), "doctor")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	for _, want := range []string{"Trustabl Discover doctor\n", "signatures: ", "keychain: available\n", "CI: not detected\n",
		"No connectors are built into this version.\n", builtInLine} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "SOURCE") {
		t.Errorf("an empty registry printed a table:\n%s", out)
	}
	// Both scans are live and no connector is listed, so nothing is untested.
	if strings.Contains(strings.ToLower(out), "untested") {
		t.Errorf("doctor lists no untested source but says untested:\n%s", out)
	}
}

// On a system where the endpoint scan has not had its live check, doctor says so
// and closes with the untested line.
func TestDoctor_EndpointUntestedOnOtherSystem(t *testing.T) {
	useOS(t, "freebsd")
	code, out, errOut := runDeps(testDeps(t, registryOf(t), machine()), "doctor")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	const want = "Built in: code (live 2026-12-17, own), endpoint (untested). They need no credential.\n"
	if !strings.Contains(out, want) {
		t.Errorf("output lacks %q:\n%s", want, out)
	}
	if strings.Count(out, untestedFootnote) != 1 {
		t.Errorf("the untested line is not printed once:\n%s", out)
	}
}

func TestDoctor_Table(t *testing.T) {
	code, out, errOut := runDeps(testDeps(t, threeSources(t), machine()), "doctor")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	t.Log("\n" + out)
	for _, want := range []string{
		"SOURCE", "DETECTED BY", "missing", "connected", "not detected",
		"gh auth token (borrowed)", "Okta Verify app", "gh on PATH",
		"found, identity, access", "live 2026-11-01, trial", "untested",
		`okta: run "trustabl-discover connect okta" to add a credential`,
		builtInLine, untestedFootnote,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q", want)
		}
	}
	if strings.Count(out, untestedFootnote) != 1 {
		t.Error("the untested line is not printed exactly once")
	}
	if strings.Contains(out, planted()) || strings.Contains(errOut, planted()) {
		t.Error("a credential value was printed")
	}
}

func TestDoctor_SkippedPromptShows(t *testing.T) {
	d := testDeps(t, threeSources(t), machine())
	dir, _ := d.stateDir()
	st, err := state.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.MarkSkipped("okta"); err != nil {
		t.Fatal(err)
	}
	if err := st.Save(); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	code, out, errOut := runDeps(d, "doctor")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	if !strings.Contains(out, "none (prompt skipped)") {
		t.Errorf("output lacks the skip:\n%s", out)
	}
}

func TestDoctor_YesAndCI(t *testing.T) {
	_, out, _ := runDeps(testDeps(t, threeSources(t), machine()), "doctor", "--yes")
	if !strings.Contains(out, "--yes: no prompts; a borrowed credential is used only for a source named with --only.\n") || !strings.Contains(out, "github  not named") {
		t.Errorf("--yes output wrong:\n%s", out)
	}
	_, out, _ = runDeps(testDeps(t, threeSources(t), machine()), "doctor", "--yes", "--only", "github")
	if !strings.Contains(out, "github  connected") || strings.Contains(out, "github  not named") {
		t.Errorf("--yes --only github output wrong:\n%s", out)
	}
	m := machine()
	m.Vars = map[string]string{"GITHUB_ACTIONS": "true"}
	_, out, _ = runDeps(testDeps(t, threeSources(t), m), "doctor")
	// Doctor has no --org, so its rule names --only alone. A run's rule names
	// both (TestDiscover_CIDetectedLine).
	if !strings.Contains(out, "CI: detected (GITHUB_ACTIONS). No prompts; a borrowed credential is used only for a source named with --only.\n") {
		t.Errorf("CI line wrong:\n%s", out)
	}
}

// TestDoctor_OnlyAndSkipNameTheScans: doctor takes the scans' names in --only
// and --skip, as a run does, leaves out every connector --only does not name,
// and says which scan such a run leaves out.
// A source that reads only hosts, such as a2a-cards, is not shown as
// connected while it has no host to read. doctor names the variable that
// lists hosts.
func TestDoctor_NoHosts(t *testing.T) {
	a2a := connectortest.NewFake("a2a-cards")
	a2a.Meta.Needs = []string{connector.NeedHosts}
	a2a.Meta.Spec = connector.Spec{Settings: []connector.Field{{Name: "hosts", List: true}}}
	a2a.DetectFunc = func(context.Context, connector.Env) (connector.Availability, error) {
		return connector.Availability{Detected: true}, nil
	}
	columns := regexp.MustCompile(` {2,}`)
	status := func(out string) string {
		for _, line := range strings.Split(out, "\n") {
			if strings.HasPrefix(line, "a2a-cards ") {
				return columns.Split(strings.TrimSpace(line), -1)[1]
			}
		}
		return ""
	}
	code, out, errOut := runDeps(testDeps(t, registryOf(t, a2a), machine()), "doctor")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	if got := status(out); got != detect.StatusNoHosts {
		t.Errorf("status %q, want %q:\n%s", got, detect.StatusNoHosts, out)
	}
	if want := "a2a-cards: no host to read: list hosts in TRUSTABL_A2A_CARDS_HOSTS, or connect an identity, cloud or builder source\n"; !strings.Contains(out, want) {
		t.Errorf("doctor does not say %q:\n%s", want, out)
	}

	m := machine()
	m.Vars = map[string]string{detect.VarName("a2a-cards", "hosts"): "agents.example.com"}
	code, out, errOut = runDeps(testDeps(t, registryOf(t, a2a), m), "doctor")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	if got := status(out); got != detect.StatusReady {
		t.Errorf("with a listed host, status %q:\n%s", got, out)
	}
}

func TestDoctor_OnlyAndSkipNameTheScans(t *testing.T) {
	code, out, errOut := runDeps(testDeps(t, threeSources(t), machine()), "doctor", "--only", "code")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	for _, id := range []string{"github", "okta", "slack"} {
		if !regexp.MustCompile(`(?m)^` + id + ` +left out `).MatchString(out) {
			t.Errorf("%s is not left out:\n%s", id, out)
		}
	}
	if !strings.Contains(out, "Built in: code (live 2026-12-17, own), endpoint (live 2026-12-16, own, not named with --only). They need no credential.\n") {
		t.Errorf("the built-in line does not leave the machine scan out:\n%s", out)
	}
	code, out, errOut = runDeps(testDeps(t, threeSources(t), machine()), "doctor", "--skip", "endpoint,code")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	if !strings.Contains(out, "Built in: code (live 2026-12-17, own, left out with --skip), endpoint (live 2026-12-16, own, left out with --skip). They need no credential.\n") {
		t.Errorf("the built-in line does not leave the scans out:\n%s", out)
	}
	if regexp.MustCompile(`(?m)^okta +left out `).MatchString(out) {
		t.Errorf("--skip of the scans left a connector out:\n%s", out)
	}
}

func TestDoctor_UnknownOnlyIsNotEchoed(t *testing.T) {
	code, out, errOut := runDeps(testDeps(t, threeSources(t), machine()), "doctor", "--only", planted())
	if code != 2 {
		t.Fatalf("exit %d, want 2", code)
	}
	if strings.Contains(out, planted()) || strings.Contains(errOut, planted()) {
		t.Error("the unknown name was echoed")
	}
}

func TestDoctor_KeychainDown(t *testing.T) {
	d := testDeps(t, threeSources(t), machine())
	d.keyring = func(bool) detect.Keyring { return detecttest.BrokenKeyring(t, errors.New("locked")) }
	code, out, _ := runDeps(d, "doctor")
	if code != 0 {
		t.Fatalf("exit %d", code)
	}
	if !strings.Contains(out, "keychain: not available (") || !strings.Contains(out, "Credentials come from environment variables only.") {
		t.Errorf("keychain line wrong:\n%s", out)
	}
	if want := "okta: set TRUSTABL_OKTA_TOKEN to add a credential\n"; !strings.Contains(out, want) || strings.Contains(out, "discover connect") {
		t.Errorf("want %q, and no word of connect:\n%s", want, out)
	}
}

// Over SSH the keychain of a Mac is locked. Only the source with an item in it says so.
func TestDoctor_KeychainLocked(t *testing.T) {
	d := testDeps(t, threeSources(t), machine())
	d.keyring = func(bool) detect.Keyring { return detecttest.LockedKeyring("okta") }
	code, out, _ := runDeps(d, "doctor")
	if code != 0 || !strings.Contains(out, "keychain: not available (it is locked). Credentials come from environment variables only.\n") {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	if line := storedIsLocked + "\n"; !strings.Contains(out, "okta: "+line) || strings.Count(out, line) != 1 {
		t.Errorf("want one line for okta:\n%s", out)
	}
}

func TestDoctor_StaleSignatures(t *testing.T) {
	code, _, errOut := runDepsAt(200, testDeps(t, threeSources(t), machine()), "doctor")
	if code != 0 {
		t.Fatalf("exit %d", code)
	}
	if !strings.Contains(errOut, "warning: the detection data is 200 days old") {
		t.Errorf("no stale warning: %q", errOut)
	}
}

func TestDoctor_NoSecretPrinted(t *testing.T) {
	m := machine()
	m.Vars = map[string]string{"TRUSTABL_OKTA_TOKEN": planted()}
	code, out, errOut := runDeps(testDeps(t, threeSources(t), m), "doctor")
	if code != 0 {
		t.Fatalf("exit %d", code)
	}
	if !strings.Contains(out, "TRUSTABL_OKTA_TOKEN") {
		t.Errorf("the variable name is not shown:\n%s", out)
	}
	if strings.Contains(out, planted()) || strings.Contains(errOut, planted()) {
		t.Error("a credential value was printed")
	}
}

func scopedSource(access connector.Access, scopes ...string) *connector.Registry {
	f := fakeSource("github", connector.Probe{Kind: connector.ProbeCommand, Name: "gh"})
	f.DetectFunc = func(context.Context, connector.Env) (connector.Availability, error) {
		return connector.Availability{Detected: true, From: "gh auth token", Credential: map[string]string{"token": planted()},
			Access: access, Scopes: scopes}, nil
	}
	reg, err := connector.NewRegistry(f)
	if err != nil {
		panic(err)
	}
	return reg
}

func TestDoctor_AccessLines(t *testing.T) {
	cases := []struct {
		access  connector.Access
		scopes  []string
		want    []string
		notWant []string
	}{
		{connector.AccessRead, []string{"repo:read"}, []string{"github: access: read, scopes: repo:read."}, []string{"read-only credential is safer"}},
		{connector.AccessRead, nil, []string{"github: access: read, scopes: none reported."}, []string{"read-only credential is safer"}},
		{connector.AccessWrite, []string{"repo", "gist"}, []string{"github: access: write, scopes: repo, gist.",
			"github: this credential can change data. Discover makes read-only calls only, but a read-only credential is safer: trustabl-discover connect github"}, nil},
		{connector.AccessAdmin, []string{"admin:org"}, []string{"github: access: admin, scopes: admin:org.",
			"github: this credential has admin rights. Discover makes read-only calls only, but a read-only credential is safer: trustabl-discover connect github"}, nil},
	}
	for _, c := range cases {
		_, out, _ := runDeps(testDeps(t, scopedSource(c.access, c.scopes...), machine()), "doctor")
		for _, w := range c.want {
			if !strings.Contains(out, w) {
				t.Errorf("%s: output lacks %q:\n%s", c.access, w, out)
			}
		}
		for _, w := range c.notWant {
			if strings.Contains(out, w) {
				t.Errorf("%s: output holds %q", c.access, w)
			}
		}
	}

	// With no keychain there is nothing for connect to do.
	d := testDeps(t, scopedSource(connector.AccessWrite, "repo"), machine())
	kr := detecttest.BrokenKeyring(t, errors.New("no keychain"))
	d.keyring = func(bool) detect.Keyring { return kr }
	_, out, _ := runDeps(d, "doctor")
	if !strings.Contains(out, "a read-only credential is safer: set TRUSTABL_GITHUB_") || strings.Contains(out, "discover connect") {
		t.Errorf("no keychain:\n%s", out)
	}
}

func TestDoctor_ElevatedLine(t *testing.T) {
	_, out, _ := runDeps(testDeps(t, threeSources(t), machine()), "doctor")
	if strings.Contains(out, "elevated:") {
		t.Error("elevated line shown for a normal run")
	}
	m := machine()
	m.Elevated = true
	_, out, _ = runDeps(testDeps(t, threeSources(t), m), "doctor")
	if !strings.Contains(out, "elevated: yes. Programs on PATH are not run, so CLI sessions are not borrowed.\n") {
		t.Errorf("no elevated line:\n%s", out)
	}
}

func TestDoctor_RejectsArgumentWithoutEchoingIt(t *testing.T) {
	arg := planted()
	code, out, errOut := runDeps(testDeps(t, threeSources(t), machine()), "doctor", arg)
	if code != 2 || !strings.Contains(errOut, "doctor takes no arguments") {
		t.Errorf("exit %d: %s", code, errOut)
	}
	if strings.Contains(out, arg) || strings.Contains(errOut, arg) {
		t.Error("the argument was echoed")
	}
}

// doctor says what an AWS source reads with, and what to set when it waits.
func TestDoctor_AWSDefaultChain(t *testing.T) {
	for name, c := range map[string]struct {
		vars map[string]string
		args []string
		want string
	}{
		"set up":   {map[string]string{"TRUSTABL_CLOUD_ECS_REGIONS": "us-east-1"}, nil, "cloud-ecs  connected  AWS default credential chain  "},
		"borrowed": {map[string]string{"AWS_PROFILE": "ops", "AWS_REGION": "us-east-1"}, []string{"--only", "cloud-ecs"}, "cloud-ecs  connected  AWS default credential chain (borrowed)  "},
		"waiting": {map[string]string{"AWS_PROFILE": "ops", "AWS_REGION": "us-east-1"}, nil,
			"cloud-ecs: the AWS default credential chain is used once you set TRUSTABL_CLOUD_ECS_REGIONS, name the source with --only, or say yes when a run asks\n"},
	} {
		m := machine()
		m.Vars = c.vars
		code, out, errOut := runDeps(testDeps(t, registryOf(t, ecs.New()), m), append([]string{"doctor"}, c.args...)...)
		if code != 0 || !strings.Contains(out, c.want) {
			t.Errorf("%s: exit %d %s\n%s", name, code, errOut, out)
		}
	}
}

// What doctor says of a cluster is what the run says and what its page says: that it
// is not connected, and why. The run asks nobody anything to find that out.
func TestDoctor_AgreesWithTheRunAboutACluster(t *testing.T) {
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
	token := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(token, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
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
		_, out, _ := runDeps(d, "doctor")
		if !regexp.MustCompile(`(?m)^`+id+` +incomplete `).MatchString(out) || !strings.Contains(out, id+": "+c.why+"\n") {
			t.Errorf("%s: doctor says\n%s", c.name, out)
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
		if got, want := src["setup"], strings.ToUpper(c.why[:1])+c.why[1:]+"."; got != want {
			t.Errorf("%s: the page says %v, want %s", c.name, got, want)
		}
	}
}
