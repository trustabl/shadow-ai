package cli

import (
	"context"
	"errors"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connector/connectortest"
	"github.com/trustabl/shadow-ai/connectors/ecs"
	"github.com/trustabl/shadow-ai/detect"
	"github.com/trustabl/shadow-ai/detect/detecttest"
	"github.com/trustabl/shadow-ai/state"
)

func oktaConnectSpec() connector.Spec {
	return connector.Spec{
		Settings: []connector.Field{{Name: "domain", Required: true}, {Name: "client_id"}},
		Credentials: []connector.CredentialForm{
			{Name: "token", Fields: []connector.Field{{Name: "token", Required: true, Check: func(v string) string {
				if strings.HasPrefix(v, "bad") {
					return "is not a valid token"
				}
				return ""
			}}}},
			{Name: "private_key", Fields: []connector.Field{{Name: "key_id", Required: true}, {Name: "private_key", Required: true}}},
		},
		FormSettings:    map[string][]string{"private_key": {"client_id"}},
		AddressSettings: []string{"domain"},
	}
}

func oktaConnectFake() *connectortest.Fake {
	f := connectortest.NewFake("okta")
	f.Meta.Name = "Okta"
	f.Meta.Spec = oktaConnectSpec()
	f.Meta.Probes = []connector.Probe{{Kind: connector.ProbeApp, Name: "Okta Verify"}}
	return f
}

// connectDeps is testDeps with a scripted terminal.
func connectDeps(t *testing.T, reg *connector.Registry) (deps, *detecttest.Terminal) {
	t.Helper()
	d := testDeps(t, reg, machine())
	term := detecttest.NewTerminal(t)
	d.terminal = func(io.Writer) detect.Terminal { return term }
	return d, term
}

func TestConnect_StoresToken(t *testing.T) {
	tok := planted()
	f := oktaConnectFake()
	d, term := connectDeps(t, registryOf(t, f))
	term.Line("acme.okta.com").Secret(tok)
	code, out, errOut := runDeps(d, "connect", "okta", "--form", "token")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	if out != "Okta took this credential. It is stored in the OS keychain.\n" {
		t.Errorf("output: %q", out)
	}
	if in := f.Inputs(); len(in) != 1 || in[0].Credential["token"] != tok || in[0].Settings["domain"] != "acme.okta.com" {
		t.Errorf("tried %d times", len(in))
	}
	item, err := d.keyring(true).Get("okta")
	if err != nil {
		t.Fatal(err)
	}
	if item.Form != "token" || item.Settings["domain"] != "acme.okta.com" || item.Credential["token"] != tok {
		t.Errorf("stored item wrong: form %q settings %v", item.Form, item.Settings)
	}
	tr := term.Transcript()
	t.Log("\n" + tr)
	if !strings.Contains(tr, "  token (hidden): [hidden]") || strings.Contains(tr+out+errOut, tok) {
		t.Errorf("transcript wrong or a value leaked:\n%s", tr)
	}
}

// A credential that does not work is stored only when the person says so.
func TestConnect_StoresWhatDoesNotWorkOnlyWhenTold(t *testing.T) {
	const refused = "Okta refused this credential. It may have expired or been revoked.\n"
	for _, c := range []struct {
		name   string
		err    error
		says   string
		answer string // "" ends the input
		stored bool
	}{
		{"refused, no", errRefused, refused, "n", false},
		{"refused, only Enter", errRefused, refused, " ", false},
		{"refused, no answer", errRefused, refused, "", false},
		{"refused, yes", errRefused, refused, "Yes", true},
		{"no answer, y", errNoAnswer, "acme.okta.com did not answer. Check the address, and that this machine can reach it.\n", "y", true},
		{"no permission", connector.Problemf(connector.CodeMissingPermission, "the credential lacks a permission (403, needs okta.apps.read)"),
			"The credential lacks a permission (403, needs okta.apps.read). What it needs: https://github.com/trustabl/shadow-ai/blob/main/docs/connectors/okta.md\n", "n", false},
	} {
		tok := planted()
		d, term := connectDeps(t, registryOf(t, answers(oktaConnectFake(), c.err)))
		term.Line("acme.okta.com").Secret(tok)
		if c.answer == "" {
			term.EOF()
		} else {
			term.Line(c.answer)
		}
		code, out, errOut := runDeps(d, "connect", "okta", "--form", "token")
		_, err := d.keyring(true).Get("okta")
		if c.stored {
			if code != 0 || err != nil || out != "It is stored in the OS keychain. To try it again: discover connections okta\n" {
				t.Errorf("%s: exit %d, %v\n%s%s", c.name, code, err, out, errOut)
			}
		} else if code != ExitError || !errors.Is(err, detect.ErrNotStored) || out != "" || errOut != "discover: nothing was stored\n" {
			t.Errorf("%s: exit %d, %v\n%s%s", c.name, code, err, out, errOut)
		}
		if tr := term.Transcript(); !strings.Contains(tr, "[hidden]\n"+c.says+"Store it anyway? [y/N]: ") || strings.Contains(tr+out+errOut, tok) {
			t.Errorf("%s:\n%s", c.name, tr)
		}
	}
}

// What connect tries is what a run would read with: a setting that it does not ask for
// comes from its variable, and is not stored.
func TestConnect_TriesWithTheVariablesOfARun(t *testing.T) {
	f := oktaConnectFake()
	f.Meta.Spec.Settings = append(f.Meta.Spec.Settings, connector.Field{Name: "tenant"})
	d, term := connectDeps(t, registryOf(t, f))
	m := machine()
	m.Vars = map[string]string{"TRUSTABL_OKTA_TENANT": " analytics "}
	d.machine = func() detect.Machine { return m.Machine() }
	term.Line("acme.okta.com").Secret(planted())
	if code, _, errOut := runDeps(d, "connect", "okta", "--form", "token"); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	if in := f.Inputs(); len(in) != 1 || in[0].Settings["tenant"] != "analytics" {
		t.Errorf("tried %d times", len(in))
	}
	if item, _ := d.keyring(true).Get("okta"); len(item.Settings) != 1 {
		t.Errorf("stored the settings %v", item.Settings)
	}
}

// One that is stopped stores nothing.
func TestConnect_Stopped(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	f := oktaConnectFake()
	f.SyncFunc = func(ctx context.Context, _ connector.Input) (*connector.Output, error) {
		cancel()
		<-ctx.Done()
		return nil, ctx.Err()
	}
	d, term := connectDeps(t, registryOf(t, f))
	term.Line("acme.okta.com").Secret(planted())
	var out, errOut strings.Builder
	code := runWithContext(ctx, []string{"connect", "okta", "--form", "token"}, &out, &errOut, time.Now, d)
	if _, err := d.keyring(true).Get("okta"); code != ExitError || out.Len() != 0 || errOut.String() != "discover: stopped, so nothing was stored\n" || !errors.Is(err, detect.ErrNotStored) {
		t.Errorf("exit %d, %v\n%s%s", code, err, out.String(), errOut.String())
	}
}

func TestConnect_FormFlag(t *testing.T) {
	d, term := connectDeps(t, registryOf(t, oktaConnectFake()))
	term.Line("acme.okta.com").Line("0oa1").Secret("kid-1").Secret("pem-1")
	code, _, errOut := runDeps(d, "connect", "okta", "--form", "private_key")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	want := "  domain: acme.okta.com\n  client_id: 0oa1\n  key_id (hidden): [hidden]\n  private_key (hidden): [hidden]\n"
	if term.Transcript() != want {
		t.Errorf("transcript:\n%s\nwant:\n%s", term.Transcript(), want)
	}
	item, _ := d.keyring(true).Get("okta")
	if item.Form != "private_key" || item.Settings["client_id"] != "0oa1" {
		t.Errorf("item wrong: %v %v", item.Form, item.Settings)
	}
}

func TestConnect_AsksForForm(t *testing.T) {
	d, term := connectDeps(t, registryOf(t, oktaConnectFake()))
	term.Line("private_key").Line("acme.okta.com").Line("0oa1").Secret("kid-1").Secret("pem-1")
	code, _, errOut := runDeps(d, "connect", "okta")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	tr := term.Transcript()
	if !strings.HasPrefix(tr, "Okta takes one of these credentials: token, private_key.\nWhich one? [token]: private_key\n") {
		t.Errorf("transcript:\n%s", tr)
	}
	item, _ := d.keyring(true).Get("okta")
	if item.Form != "private_key" {
		t.Errorf("form %q", item.Form)
	}
}

func TestConnect_UnknownForm(t *testing.T) {
	d, _ := connectDeps(t, registryOf(t, oktaConnectFake()))
	code, _, errOut := runDeps(d, "connect", "okta", "--form", "nope")
	if code != 2 || !strings.Contains(errOut, "okta has no credential form with that name. Forms: token, private_key") {
		t.Errorf("exit %d: %s", code, errOut)
	}
}

func TestConnect_DefaultsFromVariablesAndItem(t *testing.T) {
	tok := planted()
	m := machine()
	m.Vars = map[string]string{"TRUSTABL_OKTA_DOMAIN": "env.okta.com"}
	d := testDeps(t, registryOf(t, oktaConnectFake()), m)
	term := detecttest.NewTerminal(t)
	d.terminal = func(io.Writer) detect.Terminal { return term }
	term.Line("").Secret(tok)
	if code, _, errOut := runDeps(d, "connect", "okta", "--form", "token"); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	if !strings.HasPrefix(term.Transcript(), "  domain [env.okta.com]: \n") {
		t.Errorf("transcript:\n%s", term.Transcript())
	}
	item, _ := d.keyring(true).Get("okta")
	if item.Settings["domain"] != "env.okta.com" {
		t.Errorf("settings %v", item.Settings)
	}

	// Without the variable, the stored item gives the default.
	d.machine = func() detect.Machine { return machine().Machine() }
	term.Line("").Secret(tok)
	if code, _, errOut := runDeps(d, "connect", "okta", "--form", "token"); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	if !strings.Contains(term.Transcript(), "  domain [env.okta.com]: \n") {
		t.Errorf("transcript:\n%s", term.Transcript())
	}
}

// An address that may be left out shows the server it then means, and is kept with
// the credential.
func TestConnect_DefaultAddressShownAndStored(t *testing.T) {
	f := oktaConnectFake()
	f.Meta.Spec.Settings[0] = connector.Field{Name: "domain", Default: "public.okta.com"}
	d, term := connectDeps(t, registryOf(t, f))
	term.Line("").Secret(planted())
	if code, _, errOut := runDeps(d, "connect", "okta", "--form", "token"); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	if !strings.HasPrefix(term.Transcript(), "  domain [public.okta.com]: \n") {
		t.Errorf("transcript:\n%s", term.Transcript())
	}
	if item, _ := d.keyring(true).Get("okta"); item.Settings["domain"] != "public.okta.com" {
		t.Errorf("settings %v", item.Settings)
	}
}

// connect offers the server that this machine is set up for, as the prompt of a run does.
// It asks the vendor's own tool for that server, never for a login.
func TestConnect_OffersTheServerOfThisMachine(t *testing.T) {
	reg, err := builtIn(false)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		what, id string
		vars     map[string]string
		glab     string
		stored   string
		want     string
	}{
		{"nothing", "gitlab", nil, "", "", "https://gitlab.com"},
		{"a variable", "gitlab", map[string]string{"GITLAB_HOST": "gitlab.corp.test", "GITLAB_TOKEN": "x"}, "other.corp.test", "", "https://gitlab.corp.test"},
		{"glab's settings", "gitlab", nil, "gitlab.corp.test\n", "", "https://gitlab.corp.test"},
		{"a stored one first", "gitlab", map[string]string{"GITLAB_HOST": "gitlab.corp.test"}, "", "https://kept.corp.test", "https://kept.corp.test"},
		{"this tool's own variable first", "gitlab", map[string]string{"GITLAB_HOST": "gitlab.corp.test", "TRUSTABL_GITLAB_URL": "https://set.corp.test"}, "", "https://kept.corp.test", "https://set.corp.test"},
		{"nothing", "github", nil, "", "", "https://github.com"},
		{"a variable", "github", map[string]string{"GH_HOST": "ghe.corp.test", "GITHUB_TOKEN": "x"}, "", "", "https://ghe.corp.test"},
	} {
		t.Run(c.id+"/"+c.what, func(t *testing.T) {
			m := machine()
			m.Vars, m.Path, m.Output = c.vars, map[string]string{"gh": "/usr/bin/gh"}, map[string][]byte{}
			if c.glab != "" {
				m.Path["glab"], m.Output["glab config get host"] = "/usr/bin/glab", []byte(c.glab)
			}
			d := testDeps(t, reg, m)
			real, ran := m.Machine(), []string{}
			run := real.Run
			real.Run = func(ctx context.Context, name string, args ...string) ([]byte, error) {
				ran = append(ran, name+" "+strings.Join(args, " "))
				return run(ctx, name, args...)
			}
			d.machine = func() detect.Machine { return real }
			term := detecttest.NewTerminal(t)
			d.terminal = func(io.Writer) detect.Terminal { return term }
			if c.stored != "" {
				if err := d.keyring(true).Set(c.id, detect.Item{Form: "token", Settings: map[string]string{"url": c.stored}, Credential: detect.Secret{"token": "old"}}); err != nil {
					t.Fatal(err)
				}
			}
			term.Line("acme").Line("").Secret(planted()).Line("y")
			if code, _, errOut := runDeps(d, "connect", c.id, "--form", "token"); code != 0 {
				t.Fatalf("exit %d: %s\n%s", code, errOut, term.Transcript())
			}
			if !strings.Contains(term.Transcript(), "  url ["+c.want+"]: \n") {
				t.Errorf("transcript:\n%s", term.Transcript())
			}
			if item, _ := d.keyring(true).Get(c.id); item.Settings["url"] != c.want {
				t.Errorf("stored for %q, want %q", item.Settings["url"], c.want)
			}
			if len(ran) > 0 && !slices.Equal(ran, []string{"glab config get host"}) {
				t.Errorf("it ran %q", ran)
			}
		})
	}
}

// Where a variable names another server, the one this machine is set up for may be the
// wrong one. connect then says so and offers none, and stores nothing without an answer.
func TestConnect_OffersNoServerWhenAVariableNamesAnother(t *testing.T) {
	reg, err := builtIn(false)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ id, name, value, glab, public, corp string }{
		{"gitlab", "GITLAB_BASE_URL", "https://gitlab.corp.test/api/v4/", "", "https://gitlab.com", "https://gitlab.corp.test"},
		{"gitlab", "CI_SERVER_URL", "https://gitlab.com", "gitlab.corp.test\n", "https://gitlab.corp.test", "https://gitlab.com"},
		{"github", "GITHUB_API_URL", "https://ghe.corp.test/api/v3", "", "https://github.com", "https://ghe.corp.test"},
	} {
		start := func(vars map[string]string) (deps, *detecttest.Terminal) {
			m := machine()
			m.Vars, m.Path, m.Output = vars, map[string]string{}, map[string][]byte{}
			if c.glab != "" {
				m.Path["glab"], m.Output["glab config get host"] = "/usr/bin/glab", []byte(c.glab)
			}
			d := testDeps(t, reg, m)
			term := detecttest.NewTerminal(t)
			d.terminal = func(io.Writer) detect.Terminal { return term }
			return d, term.Line("acme")
		}
		vars := map[string]string{c.name: c.value}
		said := "  " + c.name + " names another server than " + c.public + ". Which one is the credential for?\n  url: "

		d, term := start(vars)
		term.Line(c.corp).Secret(planted()).Line("y")
		if code, _, errOut := runDeps(d, "connect", c.id, "--form", "token"); code != 0 || !strings.Contains(term.Transcript(), said+c.corp+"\n") {
			t.Errorf("%s: exit %d: %s\n%s", c.name, code, errOut, term.Transcript())
		}
		if item, _ := d.keyring(true).Get(c.id); item.Settings["url"] != c.corp {
			t.Errorf("%s: stored for %q", c.name, item.Settings["url"])
		}

		d, term = start(vars)
		term.Line("")
		code, _, errOut := runDeps(d, "connect", c.id, "--form", "token")
		if want := "settings.url is required, so nothing was stored"; code == 0 || !strings.Contains(errOut, want) || !strings.HasSuffix(term.Transcript(), said+"\n") {
			t.Errorf("%s, no answer: exit %d: %s\n%s", c.name, code, errOut, term.Transcript())
		}
		if _, err := d.keyring(true).Get(c.id); !errors.Is(err, detect.ErrNotStored) {
			t.Errorf("%s, no answer: stored, %v", c.name, err)
		}

		// One that was given to this tool is offered as ever.
		vars[detect.VarName(c.id, "url")] = c.corp
		d, term = start(vars)
		term.Line("").Secret(planted()).Line("y")
		if code, _, errOut := runDeps(d, "connect", c.id, "--form", "token"); code != 0 || !strings.Contains(term.Transcript(), "  url ["+c.corp+"]: \n") {
			t.Errorf("%s, with the url given: exit %d: %s\n%s", c.name, code, errOut, term.Transcript())
		}
	}
}

// Where nothing can be asked or stored, the variables to set hold the address of
// another server, since the credential may be for one.
func TestConnect_NothingAskedNamesTheAddress(t *testing.T) {
	const set = "set TRUSTABL_GITLAB_ORGS and TRUSTABL_GITLAB_TOKEN (and TRUSTABL_GITLAB_URL for another server than https://gitlab.com) instead"
	reg, err := builtIn(false)
	if err != nil {
		t.Fatal(err)
	}
	d := testDeps(t, reg, machine())
	if code, _, errOut := runDeps(d, "connect", "gitlab"); code == 0 || !strings.Contains(errOut, "needs a terminal") || !strings.Contains(errOut, set) {
		t.Errorf("no terminal: exit %d: %s", code, errOut)
	}
	d.terminal = func(io.Writer) detect.Terminal { return detecttest.NewTerminal(t) }
	d.keyring = func(bool) detect.Keyring { return detecttest.BrokenKeyring(t, errors.New("down")) }
	if code, _, errOut := runDeps(d, "connect", "gitlab"); code == 0 || !strings.Contains(errOut, "nothing can be stored") || !strings.Contains(errOut, "S"+set[1:]) {
		t.Errorf("no keychain: exit %d: %s", code, errOut)
	}
}

// A credential that is not stored is set by variable instead, with the server it is for.
func TestConnect_NotStoredNamesTheAddress(t *testing.T) {
	for typed, want := range map[string]string{
		"acme.okta.com": "Set TRUSTABL_OKTA_DOMAIN and TRUSTABL_OKTA_TOKEN instead",
		"":              "Set TRUSTABL_OKTA_TOKEN instead",
	} {
		f := oktaConnectFake()
		f.Meta.Spec.Settings[0] = connector.Field{Name: "domain", Default: "public.okta.com"}
		d, term := connectDeps(t, registryOf(t, f))
		term.Line(typed).Secret(strings.Repeat("t", 4000))
		if code, _, errOut := runDeps(d, "connect", "okta", "--form", "token"); code == 0 || !strings.Contains(errOut, want) {
			t.Errorf("typed %q: exit %d: %s", typed, code, errOut)
		}
	}
}

// A source whose address may be left out says which one that means, so that a login for
// it is never taken for one of another server. The tenant of agent-365 is no server:
// every tenant is read at one address.
func TestBuiltIn_AnAddressLeftOutHasADefault(t *testing.T) {
	reg, err := builtIn(false)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range reg.IDs() {
		c, _ := reg.Get(id)
		spec := c.Info().Spec
		for _, f := range spec.Settings {
			mayBlank := slices.Contains(spec.AddressSettings, f.Name) && !f.Required && len(spec.Credentials) > 0
			if mayBlank && f.Default == "" && id != "agent-365" {
				t.Errorf("%s: the address %s may be left out and has no default", id, f.Name)
			}
		}
	}
}

func TestConnect_NeedsATerminal(t *testing.T) {
	d := testDeps(t, registryOf(t, oktaConnectFake()), machine())
	code, _, errOut := runDeps(d, "connect", "okta")
	if code != 2 || !strings.Contains(errOut, "needs a terminal") || !strings.Contains(errOut, "TRUSTABL_OKTA_TOKEN") {
		t.Errorf("exit %d: %s", code, errOut)
	}
}

// Nobody types a secret for a command that cannot go on.
func TestConnect_DetectionDataFirst(t *testing.T) {
	d, term := connectDeps(t, registryOf(t, oktaConnectFake()))
	code, _, errOut := runDeps(d, "connect", "okta", "--signatures", filepath.Join(t.TempDir(), "none.json"))
	if code != 2 || !strings.Contains(errOut, "none.json") || term.Transcript() != "" {
		t.Errorf("exit %d: %s%s", code, term.Transcript(), errOut)
	}
}

func TestConnect_NoKeychain(t *testing.T) {
	d, _ := connectDeps(t, registryOf(t, oktaConnectFake()))
	kr := detecttest.BrokenKeyring(t, errors.New("locked"))
	d.keyring = func(bool) detect.Keyring { return kr }
	code, _, errOut := runDeps(d, "connect", "okta")
	if code != 2 || !strings.Contains(errOut, "the OS keychain cannot be used here (") || !strings.Contains(errOut, "Set TRUSTABL_OKTA_DOMAIN and TRUSTABL_OKTA_TOKEN instead") {
		t.Errorf("exit %d: %s", code, errOut)
	}
}

// Nobody types a secret that cannot be stored, and no answer says that a locked keychain
// holds nothing.
func TestConnect_KeychainLocked(t *testing.T) {
	d, term := connectDeps(t, registryOf(t, oktaConnectFake()))
	d.keyring = func(bool) detect.Keyring { return detecttest.LockedKeyring("okta") }
	code, _, errOut := runDeps(d, "connect", "okta")
	if code != 2 || !strings.Contains(errOut, "the OS keychain cannot be used here (it is locked), so nothing can be stored") || term.Transcript() != "" {
		t.Errorf("connect: exit %d: %s%s", code, term.Transcript(), errOut)
	}
	code, _, errOut = runDeps(d, "disconnect", "okta")
	if code != 2 || !strings.Contains(errOut, "the OS keychain cannot be used here (it is locked), so nothing was removed") {
		t.Errorf("disconnect: exit %d: %s", code, errOut)
	}
}

func TestConnect_BadValueNotStored(t *testing.T) {
	d, term := connectDeps(t, registryOf(t, oktaConnectFake()))
	bad := "bad-" + planted()
	term.Line("acme.okta.com").Secret(bad)
	code, out, errOut := runDeps(d, "connect", "okta", "--form", "token")
	if code != 2 || !strings.Contains(errOut, "credential.token is not a valid token, so nothing was stored") {
		t.Errorf("exit %d: %s", code, errOut)
	}
	if _, err := d.keyring(true).Get("okta"); !errors.Is(err, detect.ErrNotStored) {
		t.Errorf("Get: %v", err)
	}
	if strings.Contains(out+errOut+term.Transcript(), bad) {
		t.Error("the value was shown")
	}
}

func TestConnect_PlainHTTPAddressNotStored(t *testing.T) {
	d, term := connectDeps(t, registryOf(t, oktaConnectFake()))
	term.Line("http://okta.corp.test").Secret(planted())
	code, _, errOut := runDeps(d, "connect", "okta", "--form", "token")
	if code != 2 || !strings.Contains(errOut, "settings.domain must start with https://, because a credential is never sent over plain http, so nothing was stored") {
		t.Errorf("exit %d: %s", code, errOut)
	}
	if _, err := d.keyring(true).Get("okta"); !errors.Is(err, detect.ErrNotStored) {
		t.Errorf("Get: %v", err)
	}
}

func TestConnect_EndOfInput(t *testing.T) {
	d, term := connectDeps(t, registryOf(t, oktaConnectFake()))
	term.Line("acme.okta.com").EOF()
	code, _, errOut := runDeps(d, "connect", "okta", "--form", "token")
	if code != 2 || !strings.Contains(errOut, "no answer was given, so nothing was stored") {
		t.Errorf("exit %d: %s", code, errOut)
	}
	if _, err := d.keyring(true).Get("okta"); !errors.Is(err, detect.ErrNotStored) {
		t.Errorf("Get: %v", err)
	}
}

func TestConnect_NeverEchoesTheArgument(t *testing.T) {
	d, term := connectDeps(t, registryOf(t, oktaConnectFake()))
	tok := planted()
	code, out, errOut := runDeps(d, "connect", tok)
	if code != 2 || !strings.Contains(errOut, "there is no source with that name. Known sources: okta") {
		t.Errorf("exit %d: %s", code, errOut)
	}
	if strings.Contains(out+errOut+term.Transcript(), tok) {
		t.Error("the argument was echoed")
	}
}

// The report tells how to read more. Whoever takes that for connect gets the way, not a refusal.
func TestConnect_NothingToConnect(t *testing.T) {
	closed := connectortest.NewFake("closed")
	closed.Meta.Name = "Closed Platform"
	closed.Meta.Gaps = []string{connector.GapNoPublicAPI}
	d, _ := connectDeps(t, registryOf(t, closed))
	for id, want := range map[string]string{
		"code":     "The code scan is built in, so there is nothing to connect. A run scans the repo it starts in, or those you name with --repo PATH.\n",
		"endpoint": "The machine scan is built in, so there is nothing to connect. Every run scans this machine, unless a flag leaves it out.\n",
		"closed":   "Closed Platform publishes no API that lists its agents, so there is nothing to connect.\n",
	} {
		if code, out, errOut := runDeps(d, "connect", id); code != 0 || out != want || errOut != "" {
			t.Errorf("connect %s: exit %d, %q, stderr %q", id, code, out, errOut)
		}
	}
}

func TestConnect_NoConnectors(t *testing.T) {
	d, _ := connectDeps(t, registryOf(t))
	code, _, errOut := runDeps(d, "connect", "okta")
	if code != 2 || !strings.Contains(errOut, "No connectors are built into this version.") {
		t.Errorf("exit %d: %s", code, errOut)
	}
}

// A source without a credential is set up by its variables, so connect names them.
func TestConnect_NoCredentialSource(t *testing.T) {
	for want, spec := range map[string]connector.Spec{
		"plain takes no credential.\n":                          {Settings: []connector.Field{{Name: "hosts", List: true}}},
		"plain takes no credential. Set TRUSTABL_PLAIN_PATH.\n": {Settings: []connector.Field{{Name: "path", Required: true}}},
		"plain takes no credential. Set TRUSTABL_PLAIN_URL and TRUSTABL_PLAIN_FILE, or TRUSTABL_PLAIN_CONFIG.\n": {
			Settings: []connector.Field{{Name: "url"}, {Name: "file"}, {Name: "config"}},
			Ways:     []connector.Way{{Needs: []string{"url", "file"}}, {Needs: []string{"config"}}},
		},
	} {
		f := connectortest.NewFake("plain")
		f.Meta.Spec = spec
		d, _ := connectDeps(t, registryOf(t, f))
		if code, out, errOut := runDeps(d, "connect", "plain"); code != 0 || out != want {
			t.Errorf("exit %d: %q %s, want %q", code, out, errOut, want)
		}
	}
	// One that reads only the hosts it is given says where to list them.
	f := connectortest.NewFake("plain")
	f.Meta.Spec = connector.Spec{Settings: []connector.Field{{Name: connector.NeedHosts, List: true}}}
	f.Meta.Needs = []string{connector.NeedHosts}
	d, _ := connectDeps(t, registryOf(t, f))
	want := "plain takes no credential. List the hosts to read in TRUSTABL_PLAIN_HOSTS.\n"
	if code, out, errOut := runDeps(d, "connect", "plain"); code != 0 || out != want {
		t.Errorf("exit %d: %q %s, want %q", code, out, errOut, want)
	}
}

func storeOkta(t *testing.T, d deps) {
	t.Helper()
	err := d.keyring(true).Set("okta", detect.Item{Form: "token", Settings: map[string]string{"domain": "acme.okta.com"}, Credential: detect.Secret{"token": planted()}})
	if err != nil {
		t.Fatal(err)
	}
}

func TestDisconnect_Removes(t *testing.T) {
	d := testDeps(t, registryOf(t, oktaConnectFake()), machine())
	storeOkta(t, d)
	code, out, errOut := runDeps(d, "disconnect", "okta")
	want := "Removed the okta credential from the OS keychain. A credential in TRUSTABL_OKTA_* variables or a CLI session is still used; pass --skip okta to leave it out of a run.\n"
	if code != 0 || out != want {
		t.Errorf("exit %d: %q %s", code, out, errOut)
	}
	if _, err := d.keyring(true).Get("okta"); !errors.Is(err, detect.ErrNotStored) {
		t.Errorf("Get: %v", err)
	}
}

func TestDisconnect_NothingStored(t *testing.T) {
	d := testDeps(t, registryOf(t, oktaConnectFake()), machine())
	code, out, _ := runDeps(d, "disconnect", "okta")
	if code != 0 || out != "No credential is stored for okta.\n" {
		t.Errorf("exit %d: %q", code, out)
	}
}

func TestDisconnect_NeverEchoesAnUnknownName(t *testing.T) {
	d := testDeps(t, registryOf(t, oktaConnectFake()), machine())
	code, out, errOut := runDeps(d, "disconnect", "gone-source")
	if code != 0 || out != "No credential is stored under that name.\n" || strings.Contains(out+errOut, "gone-source") {
		t.Errorf("exit %d: %q %s", code, out, errOut)
	}
	tok := planted() + " Tok/en"
	code, out, errOut = runDeps(d, "disconnect", tok)
	if code != 2 || !strings.Contains(errOut, "that is not a source name") || strings.Contains(out+errOut, tok) {
		t.Errorf("exit %d: %q %s", code, out, errOut)
	}
}

func TestDisconnect_RemovesAnItemOfARemovedConnector(t *testing.T) {
	d := testDeps(t, registryOf(t, oktaConnectFake()), machine())
	if err := d.keyring(true).Set("gone-source", detect.Item{Form: "token", Credential: detect.Secret{"token": planted()}}); err != nil {
		t.Fatal(err)
	}
	code, out, _ := runDeps(d, "disconnect", "gone-source")
	if code != 0 || out != "Removed the credential stored under that name.\n" {
		t.Errorf("exit %d: %q", code, out)
	}
}

func TestDisconnect_NoKeychain(t *testing.T) {
	d := testDeps(t, registryOf(t, oktaConnectFake()), machine())
	kr := detecttest.BrokenKeyring(t, errors.New("locked"))
	d.keyring = func(bool) detect.Keyring { return kr }
	code, _, errOut := runDeps(d, "disconnect", "okta")
	if code != 2 || !strings.Contains(errOut, "so nothing was removed") {
		t.Errorf("exit %d: %s", code, errOut)
	}
}

func TestConnect_ThenSurveyFindsIt(t *testing.T) {
	d, term := connectDeps(t, registryOf(t, oktaConnectFake()))
	term.Line("acme.okta.com").Secret(planted())
	if code, _, errOut := runDeps(d, "connect", "okta", "--form", "token"); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	dir := t.TempDir()
	st, err := state.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	reg, _ := d.registry()
	plan, err := detect.Survey(context.Background(), detect.Options{Registry: reg, Machine: d.machine(), Keyring: d.keyring(true), Store: st})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Sources) != 1 || plan.Sources[0].Status != detect.StatusReady || plan.Sources[0].From != "OS keychain" {
		t.Errorf("source: %+v", plan.Sources[0])
	}
}

// timeoutKeyring answers every write with ErrKeychainTimeout.
type timeoutKeyring struct{}

func (timeoutKeyring) Available() (bool, string)       { return true, "" }
func (timeoutKeyring) Locked() bool                    { return false }
func (timeoutKeyring) Get(string) (detect.Item, error) { return detect.Item{}, detect.ErrNotStored }
func (timeoutKeyring) Set(string, detect.Item) error   { return detect.ErrKeychainTimeout }
func (timeoutKeyring) Delete(string) error             { return detect.ErrKeychainTimeout }

func TestConnect_KeychainTimeout(t *testing.T) {
	tok := planted()
	d, term := connectDeps(t, registryOf(t, oktaConnectFake()))
	d.keyring = func(bool) detect.Keyring { return timeoutKeyring{} }
	term.Line("acme.okta.com").Secret(tok)
	code, out, errOut := runDeps(d, "connect", "okta", "--form", "token")
	want := "the OS keychain did not answer in time, so the credential may not be stored. To check: discover connections okta"
	if code != 2 || !strings.Contains(errOut, want) {
		t.Errorf("exit %d: %s", code, errOut)
	}
	if strings.Contains(out+errOut, tok) {
		t.Error("the credential was printed")
	}
}

func TestDisconnect_KeychainTimeout(t *testing.T) {
	d := testDeps(t, registryOf(t, oktaConnectFake()), machine())
	d.keyring = func(bool) detect.Keyring { return timeoutKeyring{} }
	code, _, errOut := runDeps(d, "disconnect", "okta")
	want := "the OS keychain did not answer in time, so the credential may still be stored. Run \"discover disconnect\" again"
	if code != 2 || !strings.Contains(errOut, want) {
		t.Errorf("exit %d: %s", code, errOut)
	}
}

func TestConnect_AsksForAnInteractiveKeychain(t *testing.T) {
	var asked []bool
	d, term := connectDeps(t, registryOf(t, oktaConnectFake()))
	inner := d.keyring
	d.keyring = func(interactive bool) detect.Keyring { asked = append(asked, interactive); return inner(interactive) }
	term.Line("acme.okta.com").Secret(planted())
	runDeps(d, "connect", "okta", "--form", "token")
	runDeps(d, "disconnect", "okta")
	runDeps(d, "doctor")
	if len(asked) != 3 || !asked[0] || !asked[1] || asked[2] {
		t.Errorf("interactive flags = %v, want [true true false]", asked)
	}
}

// awsSource is Amazon ECS with a pass that asks nobody. The real one signs in as whoever
// runs the tests.
func awsSource(t *testing.T) *connector.Registry {
	return offline(t, registryOf(t, ecs.New()))
}

// The AWS sources need no key: an empty one stores the regions alone, and the
// source then uses the default chain.
func TestConnect_AWSWithoutAKey(t *testing.T) {
	d, term := connectDeps(t, awsSource(t))
	term.Line("us-east-1").Secret("").Secret("").Secret("")
	code, out, errOut := runDeps(d, "connect", "cloud-ecs")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	if want := "It works with the AWS default credential chain. The settings are stored in the OS keychain.\n"; out != want {
		t.Errorf("output: %q", out)
	}
	if !strings.Contains(term.Transcript(), "Leave the key empty to use the AWS default credential chain.\n") {
		t.Errorf("transcript:\n%s", term.Transcript())
	}
	_, out, _ = runDeps(d, "connections")
	wantRow(t, "stored", out, "cloud-ecs", "AWS default credential chain", "works")
}

func TestConnect_AWSHalfAKeyIsNotStored(t *testing.T) {
	d, term := connectDeps(t, awsSource(t))
	term.Line("us-east-1").Secret("AKIAEXAMPLE000000001").Secret("").Secret("")
	code, _, errOut := runDeps(d, "connect", "cloud-ecs")
	if code == 0 || !strings.Contains(errOut, "credential.secret_access_key is required, so nothing was stored") {
		t.Errorf("exit %d: %s", code, errOut)
	}
}

// A key the keychain cannot hold is not answered with advice that would run
// the source as another identity.
func TestConnect_AWSKeyTooLargeNamesTheKeyVariables(t *testing.T) {
	d, term := connectDeps(t, awsSource(t))
	term.Line("us-east-1").Secret("AKIAEXAMPLE000000001").Secret("x").Secret(strings.Repeat("t", 4000))
	code, _, errOut := runDeps(d, "connect", "cloud-ecs")
	want := "Set TRUSTABL_CLOUD_ECS_REGIONS, and to use a key TRUSTABL_CLOUD_ECS_ACCESS_KEY_ID and TRUSTABL_CLOUD_ECS_SECRET_ACCESS_KEY and TRUSTABL_CLOUD_ECS_SESSION_TOKEN, instead"
	if code == 0 || !strings.Contains(errOut, want) {
		t.Errorf("exit %d: %s", code, errOut)
	}
}
