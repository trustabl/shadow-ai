package detect_test

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connector/connectortest"
	"github.com/trustabl/shadow-ai/detect"
	"github.com/trustabl/shadow-ai/detect/detecttest"
	"github.com/trustabl/shadow-ai/state"
)

func oktaFake() *connectortest.Fake {
	f := fake("okta")
	f.Meta.Name = "Okta"
	f.Meta.Roles = []connector.Role{connector.RoleFound, connector.RoleIdentity}
	f.Meta.Probes = []connector.Probe{{Kind: connector.ProbeFile, Name: "~/.okta/cfg"}}
	return f
}

func oktaMachine(vars map[string]string) detecttest.Machine {
	return detecttest.Machine{
		GOOS: "linux", Home: "/home/dana", Vars: vars,
		Files: map[string][]byte{filepath.Join("/home/dana", ".okta", "cfg"): nil},
	}
}

const announce = "New: Okta detected. Connecting it adds agents and owners.\n"
const firstLine = "Okta detected. Paste a read-only credential to include it (Enter to skip).\n"

func prep(t *testing.T, o detect.Options, term *detecttest.Terminal) *detect.Plan {
	t.Helper()
	o.Terminal = term
	p, err := detect.Prepare(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestPrepare_AnnouncesOnceAndStores(t *testing.T) {
	o := opts(t, registry(t, oktaFake()), oktaMachine(nil))
	tok := planted()
	term := detecttest.NewTerminal(t).Secret(tok).Line("acme.okta.com")
	p := prep(t, o, term)
	want := announce + firstLine + "  token (hidden): [hidden]\n  domain: acme.okta.com\nStored in the OS keychain.\n"
	if got := term.Transcript(); got != want {
		t.Fatalf("transcript:\n%s", got)
	}
	if !o.Store.Announced("okta") {
		t.Error("not marked announced")
	}
	item, err := o.Keyring.Get("okta")
	if err != nil || item.Settings["domain"] != "acme.okta.com" || item.Credential["token"] != tok {
		t.Errorf("item: %v", err)
	}
	s := find(t, p, "okta")
	if s.Status != detect.StatusReady || s.Origin != detect.OriginKeychain {
		t.Errorf("source: %s %s", s.Status, s.Origin)
	}
	again := detecttest.NewTerminal(t)
	p2 := prep(t, o, again)
	if again.Transcript() != "" {
		t.Errorf("second run said %q", again.Transcript())
	}
	if find(t, p2, "okta").Status != detect.StatusReady {
		t.Error("second run not ready")
	}
}

// A source that takes no credential has nothing to connect, so it is
// announced as one that adds what it fills. One with no host to read is not
// announced until it has one.
func TestPrepare_AnnouncesASourceWithoutCredential(t *testing.T) {
	o := opts(t, registry(t, a2aFake()), detecttest.Machine{GOOS: "linux"})
	term := detecttest.NewTerminal(t)
	p := prep(t, o, term)
	if got := term.Transcript(); got != "" {
		t.Errorf("with no host to read, the run said %q", got)
	}
	if o.Store.Announced("a2a") {
		t.Error("marked announced with no host to read")
	}
	if s := find(t, p, "a2a"); s.Status != detect.StatusNoHosts {
		t.Errorf("a2a: %q", s.Status)
	}

	o.Machine = detecttest.Machine{GOOS: "linux", Vars: map[string]string{detect.VarName("a2a", "hosts"): "agents.example.com"}}.Machine()
	term = detecttest.NewTerminal(t)
	p = prep(t, o, term)
	if got, want := term.Transcript(), "New: A2A agent cards detected. It adds agents.\n"; got != want {
		t.Errorf("transcript %q, want %q", got, want)
	}
	if s := find(t, p, "a2a"); s.Status != detect.StatusReady {
		t.Errorf("a2a: %q", s.Status)
	}
}

// A host source connected at the prompt gives a source that reads hosts one
// to read.
func TestPrepare_HostSourceConnectedAtThePrompt(t *testing.T) {
	idp := oktaFake()
	idp.Meta.Category = connector.CategoryIdentity
	o := opts(t, registry(t, a2aFake(), idp), oktaMachine(nil))
	term := detecttest.NewTerminal(t).Secret(planted()).Line("acme.okta.com")
	p := prep(t, o, term)
	if s := find(t, p, "okta"); s.Status != detect.StatusReady {
		t.Fatalf("okta: %q (%s)\n%s", s.Status, s.Why, term.Transcript())
	}
	if s := find(t, p, "a2a"); s.Status != detect.StatusReady || s.Why != "" {
		t.Errorf("a2a: %q (%s)", s.Status, s.Why)
	}
}

func TestPrepare_SkipIsRemembered(t *testing.T) {
	o := opts(t, registry(t, oktaFake()), oktaMachine(nil))
	term := detecttest.NewTerminal(t).Secret("")
	prep(t, o, term)
	want := announce + firstLine + "  token (hidden): [hidden]\nSkipped. To add it later: trustabl-discover connect okta\n"
	if got := term.Transcript(); got != want {
		t.Fatalf("transcript:\n%s", got)
	}
	if !o.Store.Skipped("okta") {
		t.Error("skip not remembered")
	}
	again := detecttest.NewTerminal(t)
	p := prep(t, o, again)
	if again.Transcript() != "" || !find(t, p, "okta").Skipped {
		t.Errorf("second run asked or lost the skip: %q", again.Transcript())
	}
}

func TestPrepare_EOFIsNotASkip(t *testing.T) {
	o := opts(t, registry(t, oktaFake()), oktaMachine(nil))
	p := prep(t, o, detecttest.NewTerminal(t).EOF())
	if o.Store.Skipped("okta") {
		t.Error("end of input was remembered as a skip")
	}
	if _, err := o.Keyring.Get("okta"); !errors.Is(err, detect.ErrNotStored) {
		t.Errorf("something was stored: %v", err)
	}
	if s := find(t, p, "okta"); s.Status != detect.StatusMissing || s.Skipped {
		t.Errorf("source: %s", s.Status)
	}
}

func TestPrepare_EOFEndsAllQuestions(t *testing.T) {
	a, b := fake("alpha"), fake("beta")
	for _, f := range []*connectortest.Fake{a, b} {
		f.Meta.Name = strings.ToUpper(f.Meta.ID[:1]) + f.Meta.ID[1:]
		f.Meta.Probes = []connector.Probe{{Kind: connector.ProbeFile, Name: "~/.okta/cfg"}}
	}
	o := opts(t, registry(t, a, b), oktaMachine(nil))
	term := detecttest.NewTerminal(t).EOF()
	prep(t, o, term)
	want := "New: Alpha detected. Connecting it adds agents.\n" + "Alpha detected. Paste a read-only credential to include it (Enter to skip).\n" +
		"  token (hidden): \nNew: Beta detected. Connecting it adds agents.\n"
	if got := term.Transcript(); got != want {
		t.Fatalf("transcript:\n%s", got)
	}
}

func TestPrepare_BadInputIsNotStored(t *testing.T) {
	f := oktaFake()
	f.Meta.Spec.Credentials[0].Fields[0].Check = func(string) string { return "looks wrong" }
	o := opts(t, registry(t, f), oktaMachine(nil))
	term := detecttest.NewTerminal(t).Secret("bad").Line("acme.okta.com")
	prep(t, o, term)
	if !strings.HasSuffix(term.Transcript(), "Not stored: credential.token looks wrong.\n") {
		t.Fatalf("transcript:\n%s", term.Transcript())
	}
	if _, err := o.Keyring.Get("okta"); !errors.Is(err, detect.ErrNotStored) {
		t.Errorf("something was stored: %v", err)
	}
	if o.Store.Skipped("okta") {
		t.Error("bad input was remembered as a skip")
	}
}

func TestPrepare_PlainHTTPAddressIsNotStored(t *testing.T) {
	o := opts(t, registry(t, oktaFake()), oktaMachine(nil))
	term := detecttest.NewTerminal(t).Secret(planted()).Line("http://okta.corp.test")
	prep(t, o, term)
	if !strings.HasSuffix(term.Transcript(), "Not stored: settings.domain must start with https://, because a credential is never sent over plain http.\n") {
		t.Fatalf("transcript:\n%s", term.Transcript())
	}
	if _, err := o.Keyring.Get("okta"); !errors.Is(err, detect.ErrNotStored) {
		t.Errorf("something was stored: %v", err)
	}
}

func TestPrepare_NotInteractiveNeverAsks(t *testing.T) {
	cases := map[string]func(*detect.Options, *detecttest.Terminal){
		"off":      func(_ *detect.Options, term *detecttest.Terminal) { term.Off = true },
		"yes":      func(o *detect.Options, _ *detecttest.Terminal) { o.Yes = true },
		"ci":       func(o *detect.Options, _ *detecttest.Terminal) {},
		"nil term": nil,
	}
	for name, set := range cases {
		t.Run(name, func(t *testing.T) {
			vars := map[string]string{}
			if name == "ci" {
				vars["CI"] = "true"
			}
			o := opts(t, registry(t, oktaFake()), oktaMachine(vars))
			term := detecttest.NewTerminal(t)
			if set != nil {
				set(&o, term)
				o.Terminal = term
			}
			p, err := detect.Prepare(context.Background(), o)
			if err != nil {
				t.Fatal(err)
			}
			if term.Transcript() != "" || o.Store.Announced("okta") || o.Store.Skipped("okta") {
				t.Errorf("something was shown or remembered: %q", term.Transcript())
			}
			if find(t, p, "okta").Status != detect.StatusMissing {
				t.Error("status changed")
			}
		})
	}
}

// Over SSH a run asks for no credential that is stored and locked away, and takes no
// Enter for a wish to leave the source out from now on.
func TestPrepare_LockedCredentialIsNotAskedFor(t *testing.T) {
	o := opts(t, registry(t, oktaFake()), oktaMachine(nil))
	o.Keyring = detecttest.LockedKeyring("okta")
	term := detecttest.NewTerminal(t)
	s := find(t, prep(t, o, term), "okta")
	if term.Transcript() != announce || o.Store.Skipped("okta") {
		t.Errorf("skipped %v, transcript:\n%s", o.Store.Skipped("okta"), term.Transcript())
	}
	if s.Status != detect.StatusMissing || !s.Locked || !s.Asked {
		t.Errorf("source: %s, locked %v, asked %v", s.Status, s.Locked, s.Asked)
	}
	// A source with nothing in the keychain is asked about as before.
	o.Store, o.Keyring = state.New(), detecttest.LockedKeyring("github")
	if term = detecttest.NewTerminal(t).Secret(""); find(t, prep(t, o, term), "okta").Locked || !strings.Contains(term.Transcript(), firstLine) {
		t.Errorf("transcript:\n%s", term.Transcript())
	}
}

func TestPrepare_NoKeychainUsesForThisRun(t *testing.T) {
	o := opts(t, registry(t, oktaFake()), oktaMachine(nil))
	o.Keyring = detecttest.BrokenKeyring(t, errors.New("down"))
	tok := planted()
	term := detecttest.NewTerminal(t).Secret(tok).Line("acme.okta.com")
	p := prep(t, o, term)
	line := "The OS keychain cannot be used here, so it is used for this run only. Set TRUSTABL_OKTA_DOMAIN and TRUSTABL_OKTA_TOKEN to keep it.\n"
	if !strings.HasSuffix(term.Transcript(), line) {
		t.Fatalf("transcript:\n%s", term.Transcript())
	}
	s := find(t, p, "okta")
	if s.Status != detect.StatusReady || s.Origin != detect.OriginPrompt || s.From != "prompt" {
		t.Errorf("source: %s %s %s", s.Status, s.Origin, s.From)
	}
	jobs := p.Jobs()
	if len(jobs) != 1 || jobs[0].Credential["token"] != tok || jobs[0].Settings["domain"] != "acme.okta.com" {
		t.Errorf("jobs: %d", len(jobs))
	}
}

// Where the address may be left out, the variables to set hold the one that was typed,
// or else the credential would go to the public server.
func TestPrepare_NoKeychainNamesTheAddress(t *testing.T) {
	for typed, want := range map[string]string{
		"acme.okta.com": "TRUSTABL_OKTA_DOMAIN and TRUSTABL_OKTA_TOKEN",
		"":              "TRUSTABL_OKTA_TOKEN",
	} {
		f := oktaFake()
		f.Meta.Spec.Settings[0] = connector.Field{Name: "domain", Default: "public.okta.com"}
		o := opts(t, registry(t, f), oktaMachine(nil))
		o.Keyring = detecttest.BrokenKeyring(t, errors.New("down"))
		term := detecttest.NewTerminal(t).Secret(planted()).Line(typed)
		prep(t, o, term)
		if !strings.HasSuffix(term.Transcript(), " Set "+want+" to keep it.\n") {
			t.Errorf("typed %q:\n%s", typed, term.Transcript())
		}
	}
	// Skipped, on a machine that is set up for another server and on one that is not.
	for here, want := range map[string]string{
		"acme.okta.com": "TRUSTABL_OKTA_DOMAIN and TRUSTABL_OKTA_TOKEN",
		"":              "TRUSTABL_OKTA_TOKEN (and TRUSTABL_OKTA_DOMAIN for another server than public.okta.com)",
	} {
		f := oktaFake()
		f.Meta.Spec.Settings[0] = connector.Field{Name: "domain", Default: "public.okta.com"}
		f.DetectFunc = func(context.Context, connector.Env) (connector.Availability, error) {
			return connector.Availability{Detected: true, Settings: map[string]string{"domain": here}}, nil
		}
		o := opts(t, registry(t, f), oktaMachine(nil))
		o.Keyring = detecttest.BrokenKeyring(t, errors.New("down"))
		term := detecttest.NewTerminal(t).Secret("")
		prep(t, o, term)
		if !strings.HasSuffix(term.Transcript(), "Skipped. To add it later, set "+want+"\n") {
			t.Errorf("here %q:\n%s", here, term.Transcript())
		}
	}
}

func TestPrepare_ReadyIsAnnouncedNotAsked(t *testing.T) {
	f := oktaFake()
	f.DetectFunc = foundOkta
	o := opts(t, registry(t, f), oktaMachine(nil))
	term := detecttest.NewTerminal(t)
	p := prep(t, o, term)
	if term.Transcript() != announce {
		t.Fatalf("transcript:\n%s", term.Transcript())
	}
	if find(t, p, "okta").Status != detect.StatusReady {
		t.Error("not ready")
	}
}

func TestPrepare_DefaultsShown(t *testing.T) {
	f := oktaFake()
	f.DetectFunc = func(context.Context, connector.Env) (connector.Availability, error) {
		return connector.Availability{Detected: true, Settings: map[string]string{"domain": "acme.okta.com"}}, nil
	}
	o := opts(t, registry(t, f), oktaMachine(nil))
	term := detecttest.NewTerminal(t).Secret(planted()).Line("")
	p := prep(t, o, term)
	if !strings.Contains(term.Transcript(), "  domain [acme.okta.com]: \n") {
		t.Fatalf("transcript:\n%s", term.Transcript())
	}
	if s := find(t, p, "okta"); s.Status != detect.StatusReady || s.Settings["domain"] != "acme.okta.com" {
		t.Errorf("source: %s", s.Status)
	}
}

// Where a credential that is here is left out, the reason stands above the question, so
// nobody pastes the same one.
func TestPrepare_SaysWhyACredentialIsLeftOut(t *testing.T) {
	const note = "the login in OKTA_TOKEN is not used, since OKTA_URL names another cloud"
	f := oktaFake()
	f.DetectFunc = func(context.Context, connector.Env) (connector.Availability, error) {
		return connector.Availability{Note: note}, nil
	}
	term := detecttest.NewTerminal(t).Secret("")
	prep(t, opts(t, registry(t, f), oktaMachine(nil)), term)
	if want := announce + firstLine + "  Note: " + note + ".\n  token (hidden): "; !strings.HasPrefix(term.Transcript(), want) {
		t.Errorf("transcript:\n%s", term.Transcript())
	}
}

// An address that may be left out shows the server it then means, and is kept with
// the credential.
func TestPrepare_DefaultAddressShownAndStored(t *testing.T) {
	f := oktaFake()
	f.Meta.Spec.Settings[0] = connector.Field{Name: "domain", Default: "public.okta.com"}
	o := opts(t, registry(t, f), oktaMachine(nil))
	term := detecttest.NewTerminal(t).Secret(planted()).Line("")
	prep(t, o, term)
	if !strings.Contains(term.Transcript(), "  domain [public.okta.com]: \n") {
		t.Fatalf("transcript:\n%s", term.Transcript())
	}
	if item, err := o.Keyring.Get("okta"); err != nil || item.Settings["domain"] != "public.okta.com" {
		t.Errorf("stored %v, %v", item.Settings, err)
	}
}

// Where a variable names another server, no address is offered, since either may be the
// one that the credential is for. Nothing is stored without an answer.
func TestPrepare_NoAddressOfferedWhenAVariableNamesAnother(t *testing.T) {
	for here, than := range map[string]string{"": "public.okta.com", "acme.okta.com": "acme.okta.com"} {
		for _, answer := range []string{"other.okta.com", ""} {
			f := oktaFake()
			f.Meta.Spec.Settings[0] = connector.Field{Name: "domain", Default: "public.okta.com"}
			f.DetectFunc = func(context.Context, connector.Env) (connector.Availability, error) {
				return connector.Availability{Detected: true, Settings: map[string]string{"domain": here}, Elsewhere: "OKTA_URL"}, nil
			}
			o := opts(t, registry(t, f), oktaMachine(nil))
			term := detecttest.NewTerminal(t).Secret(planted()).Line(answer)
			s := find(t, prep(t, o, term), "okta")
			end, status := answer+"\nStored in the OS keychain.\n", detect.StatusReady
			if answer == "" {
				end, status = "\nNot stored: settings.domain is required.\n", detect.StatusMissing
			}
			if !strings.HasSuffix(term.Transcript(), "  OKTA_URL names another server than "+than+". Which one is the credential for?\n  domain: "+end) {
				t.Errorf("here %q, answer %q:\n%s", here, answer, term.Transcript())
			}
			item, err := o.Keyring.Get("okta")
			if s.Status != status || item.Settings["domain"] != answer || (answer == "") != errors.Is(err, detect.ErrNotStored) {
				t.Errorf("here %q, answer %q: %s, stored %v, %v", here, answer, s.Status, item.Settings, err)
			}
		}
	}
}

func TestPrepare_VariableSettingIsNotAsked(t *testing.T) {
	o := opts(t, registry(t, oktaFake()), oktaMachine(map[string]string{"TRUSTABL_OKTA_DOMAIN": "acme.okta.com"}))
	term := detecttest.NewTerminal(t).Secret(planted())
	p := prep(t, o, term)
	if strings.Contains(term.Transcript(), "domain") {
		t.Fatalf("transcript:\n%s", term.Transcript())
	}
	if find(t, p, "okta").Status != detect.StatusReady {
		t.Error("not ready")
	}
	// The credential is for that address, so it is kept with it.
	if item, err := o.Keyring.Get("okta"); err != nil || item.Settings["domain"] != "acme.okta.com" {
		t.Errorf("stored %v, %v", item.Settings, err)
	}
}

func TestPrepare_NoSecretInTranscript(t *testing.T) {
	o := opts(t, registry(t, oktaFake()), oktaMachine(nil))
	tok := planted()
	term := detecttest.NewTerminal(t).Secret(tok).Line("acme.okta.com")
	prep(t, o, term)
	if strings.Contains(term.Transcript(), tok) {
		t.Error("the transcript holds the credential")
	}
}

// A source without a credential is told about once it can run, and not because its
// tool is here: there is nothing to ask, and it does not add anything yet.
func TestPrepare_ASourceThatCannotRunYetIsNotAnnounced(t *testing.T) {
	o := opts(t, registry(t, clusterFake("")), detecttest.Machine{GOOS: "linux", Path: map[string]string{"cli": "/usr/bin/cli"}})
	term := detecttest.NewTerminal(t)
	prep(t, o, term)
	if got := term.Transcript(); got != "" || o.Store.Announced("cluster") {
		t.Errorf("transcript %q, announced %v", got, o.Store.Announced("cluster"))
	}
}
