package cli

import (
	"bytes"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/trustabl/shadow-ai/detect"
	"github.com/trustabl/shadow-ai/detect/detecttest"
	"github.com/trustabl/shadow-ai/endpoint"
	"github.com/trustabl/shadow-ai/pseudonym"
	"github.com/trustabl/shadow-ai/report"
	"github.com/trustabl/shadow-ai/schema"
	"github.com/trustabl/shadow-ai/state"
)

const givenKey = "a-key-that-somebody-chose-0123456789"

// keyRun looks for the key as one run does, and gives the stand-in of one name
// and what the run said.
func keyRun(t *testing.T, ring detect.Keyring, dir string) (standIn, notes string) {
	t.Helper()
	n := &names{r: pseudonym.New()}
	var stderr bytes.Buffer
	if err := n.findKey(&stderr, ring, dir, nil); err != nil {
		t.Fatal(err)
	}
	return n.r.Person("dana"), stderr.String()
}

func keyFile(t *testing.T, dir string) string {
	t.Helper()
	text, err := state.PseudonymKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	return text
}

func TestPseudonymKey_InTheKeychain(t *testing.T) {
	ring, dir := detecttest.MockKeyring(t), t.TempDir()
	first, notes := keyRun(t, ring, dir)
	if !strings.Contains(notes, "kept it in the OS keychain") {
		t.Errorf("the first run says %q", notes)
	}
	if got := keyFile(t, dir); got != keyInKeychain {
		t.Errorf("the state folder holds %q, and only has to say where the key is", got)
	}
	for range 2 {
		next, notes := keyRun(t, ring, dir)
		if next != first || notes != "" {
			t.Errorf("the next run has %s for %s and says %q", next, first, notes)
		}
	}
	// A run that cannot open the keychain, as one from cron, makes no second key.
	closed := detecttest.BrokenKeyring(t, errors.New("locked"))
	other, notes := keyRun(t, closed, dir)
	if other == first || !strings.Contains(notes, "cannot be read here") || !strings.Contains(notes, pseudonym.KeyVariable) {
		t.Errorf("with the keychain locked: %s, %q", other, notes)
	}
	if got := keyFile(t, dir); got != keyInKeychain {
		t.Errorf("a run that could not read the key wrote %q", got)
	}
	// The key is gone from the keychain: a new one is made, and the run says so.
	ring = detecttest.MockKeyring(t)
	other, notes = keyRun(t, ring, dir)
	if other == first || !strings.Contains(notes, "gone from the OS keychain") || !strings.Contains(notes, "kept it in the OS keychain") {
		t.Errorf("with the key gone: %s, %q", other, notes)
	}
	if again, _ := keyRun(t, ring, dir); again != other {
		t.Error("the new key is not kept")
	}
}

// The key in the keychain serves every state folder. One that a run with the
// keychain open has used gets no key of its own from a run with it locked.
func TestPseudonymKey_InAnotherStateFolder(t *testing.T) {
	ring, dir, later := detecttest.MockKeyring(t), t.TempDir(), t.TempDir()
	first, _ := keyRun(t, ring, t.TempDir())
	if next, notes := keyRun(t, ring, dir); next != first || notes != "" || keyFile(t, dir) != keyInKeychain {
		t.Errorf("another folder: %s for %s, %q, and its file says %q", next, first, notes, keyFile(t, dir))
	}
	// While another run has a folder, a run reads the key and leaves no note.
	st, err := state.Open(later)
	if err != nil {
		t.Fatal(err)
	}
	if next, notes := keyRun(t, ring, later); next != first || notes != "" || keyFile(t, later) != "" {
		t.Errorf("a folder in use: %s for %s, %q, and its file says %q", next, first, notes, keyFile(t, later))
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	locked := detecttest.BrokenKeyring(t, errors.New("locked"))
	if next, notes := keyRun(t, locked, dir); next == first || !strings.Contains(notes, "cannot be read here") || keyFile(t, dir) != keyInKeychain {
		t.Errorf("with the keychain locked: %q, and the file says %q", notes, keyFile(t, dir))
	}
}

// The docs give this as the way to start again with other stand-ins.
func TestPseudonymKey_StartAgain(t *testing.T) {
	d := testDeps(t, registryOf(t), detecttest.Machine{GOOS: "linux", Home: t.TempDir()})
	dir := t.TempDir()
	first, _ := keyRun(t, d.keyring(false), dir)
	if code, stdout, stderr := runDeps(d, "disconnect", keyItem); code != ExitOK || !strings.HasPrefix(stdout, "Removed ") {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	if next, notes := keyRun(t, d.keyring(false), dir); next == first || !strings.Contains(notes, "made a key") {
		t.Errorf("after the key was taken out, the next run says %q", notes)
	}
}

func TestPseudonymKey_InTheStateFolder(t *testing.T) {
	ring, dir := detecttest.BrokenKeyring(t, errors.New("no keychain")), t.TempDir()
	first, notes := keyRun(t, ring, dir)
	if !strings.Contains(notes, "kept it in the state folder") {
		t.Errorf("the first run says %q", notes)
	}
	key := keyFile(t, dir)
	if _, err := pseudonym.ParseKey(key); err != nil || strings.Contains(notes, key) {
		t.Errorf("the file holds no key (%v), or the note shows it", err)
	}
	next, notes := keyRun(t, ring, dir)
	if next != first || notes != "" {
		t.Errorf("the next run has %s for %s and says %q", next, first, notes)
	}
	// A file that somebody spoiled is not written over.
	if err := os.WriteFile(filepath.Join(dir, "pseudonym.key"), []byte("short\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, notes := keyRun(t, ring, dir); !strings.Contains(notes, "cannot be read here") || keyFile(t, dir) != "short" {
		t.Errorf("a spoiled key file: %q", notes)
	}
}

func TestPseudonymKey_KeptNowhere(t *testing.T) {
	ring := detecttest.BrokenKeyring(t, errors.New("no keychain"))
	first, notes := keyRun(t, ring, "")
	if !strings.Contains(notes, "could not be kept") || !strings.Contains(notes, "not those of any other run") {
		t.Errorf("the run says %q", notes)
	}
	if next, _ := keyRun(t, ring, ""); next == first {
		t.Error("two runs that keep no key have the same stand-ins")
	}
	// A keychain does without a state folder.
	ring = detecttest.MockKeyring(t)
	first, _ = keyRun(t, ring, "")
	if next, notes := keyRun(t, ring, ""); next != first || notes != "" {
		t.Errorf("with a keychain alone: %s for %s, %q", next, first, notes)
	}
}

func TestPseudonymKey_FolderInUse(t *testing.T) {
	dir := t.TempDir()
	st, err := state.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	n := &names{r: pseudonym.New()}
	var stderr bytes.Buffer
	if err := n.findKey(&stderr, detecttest.MockKeyring(t), dir, nil); err == nil || !strings.Contains(err.Error(), "another run is using") {
		t.Errorf("a first key was made while another run may make one: %v", err)
	}
	// The run that has the folder makes it, and then others only read it.
	if err := n.findKey(&stderr, detecttest.MockKeyring(t), dir, st); err != nil {
		t.Fatal(err)
	}
}

func TestPseudonymize_BadKeyVariable(t *testing.T) {
	for name, value := range map[string]string{"empty": "", "short": "too-short", "with spaces": "a key of several words that is long enough"} {
		t.Run(name, func(t *testing.T) {
			d := testDeps(t, registryOf(t), detecttest.Machine{GOOS: "linux", Home: t.TempDir(), Vars: map[string]string{pseudonym.KeyVariable: value}})
			for _, args := range [][]string{{"--pseudonymize"}, {"code", "--pseudonymize"}, {"endpoint", "--pseudonymize"}} {
				code, stdout, stderr := runDeps(d, args...)
				if code != ExitError || stdout != "" || !strings.Contains(stderr, pseudonym.KeyVariable) || !strings.Contains(stderr, "openssl rand -hex 32") {
					t.Errorf("%v: exit %d, stdout %q, stderr %q", args, code, stdout, stderr)
				}
				if value != "" && strings.Contains(stderr, value) {
					t.Errorf("%v shows the key: %q", args, stderr)
				}
			}
		})
	}
}

// The variable is used as it is, and nothing is looked for or kept.
func TestPseudonymize_KeyVariable(t *testing.T) {
	dir := t.TempDir()
	d := testDeps(t, registryOf(t), detecttest.Machine{GOOS: "linux", Home: t.TempDir(), Vars: map[string]string{pseudonym.KeyVariable: givenKey}})
	d.stateDir = func() (string, error) { return dir, nil }
	out := filepath.Join(t.TempDir(), "r")
	code, stdout, stderr := runDeps(d, "--pseudonymize", "--no-endpoint", "--out", out, "--format", "json,sarif,html")
	if code != 5 { // nothing was read in full
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	if !strings.Contains(stdout, "Pseudonymized: ") || strings.Contains(stderr, "stand-ins") {
		t.Errorf("stdout %q, stderr %q", stdout, stderr)
	}
	if got := keyFile(t, dir); got != "" {
		t.Errorf("the state folder has a key file with %q", got)
	}
	if _, err := d.keyring(false).Get(keyItem); !errors.Is(err, detect.ErrNotStored) {
		t.Errorf("the keychain has a key: %v", err)
	}
	for _, name := range []string{report.FileJSON, report.FileSARIF, report.FileHTML} {
		raw, err := os.ReadFile(filepath.Join(out, name))
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(raw, []byte(givenKey)) {
			t.Errorf("%s holds the key", name)
		}
		if name != report.FileHTML && !regexp.MustCompile(`"pseudonymized": ?true`).Match(raw) {
			t.Errorf("%s does not say that it is pseudonymized", name)
		}
	}
}

// Without the flag the variable changes nothing, whatever is in it.
func TestPseudonymize_OffByDefault(t *testing.T) {
	d := testDeps(t, registryOf(t), detecttest.Machine{GOOS: "linux", Home: t.TempDir(), Vars: map[string]string{pseudonym.KeyVariable: "x"}})
	out := filepath.Join(t.TempDir(), "r")
	code, stdout, stderr := runDeps(d, "--no-endpoint", "--out", out)
	if code != 5 || strings.Contains(stdout+stderr, "stand-in") {
		t.Errorf("exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	if raw, err := os.ReadFile(filepath.Join(out, report.FileJSON)); err != nil || bytes.Contains(raw, []byte("pseudonymized")) {
		t.Errorf("the report says something about it: %v", err)
	}
}

func TestNames_Page(t *testing.T) {
	n := &names{r: pseudonym.New()}
	n.r.Learn([]string{"dana@corp.test"}, nil, []string{"ws-0142"})
	n.learnHomes(&endpoint.Result{Homes: []endpoint.Home{{Account: "grant"}}})
	// Grant has the first repo, and nobody is known to have the second.
	in := &schema.Report{SchemaVersion: "2", Machine: "ws-0142", Setups: []schema.Setup{{Repo: "github.com/acme/dana-tools", Client: "claude"}},
		Observations: []schema.Observation{{Kind: schema.KindLead, Source: "repo:github.com/acme/dana-tools", Person: "grant@corp.test"}}}
	out := n.report(in)
	page := report.Page{
		RunBy: "dana@corp.test", Push: &report.PagePush{To: "ws-0142:8443", Outcome: report.PushSent},
		Sources:       map[string]report.PageSource{"fleet": {Name: "Fleet", Where: "https://fleet.dana.example.test", Setup: "Set FLEET_URL"}},
		Names:         map[string]string{"cursor": "Cursor"},
		DeviceAliases: map[string][]string{"dsc_0123456789abcdef": {"WS-0142", "ws-0143"}},
		Apps:          []report.PageApp{{Name: "Claude desktop app", Servers: []string{"crm", "grant-notes", "ws-0142-files"}}},
		Setups: []report.PageSetup{
			{Repo: "github.com/acme/dana-tools", Client: "claude", Files: map[string]int{"skill": 1}, Servers: []string{"crm", "grant-notes"}, Unread: true},
			{Repo: "github.com/acme/shop", Client: "cursor", Servers: []string{"dana-files", "grant-access"}},
		},
	}
	before := maps.Clone(page.Sources)
	got := n.page(page)
	if got.RunBy != strings.Split(n.r.Person("dana@corp.test"), "@")[0] {
		t.Errorf("run by %q: with a domain, the page takes it for the company's", got.RunBy)
	}
	if got.Push.To != n.r.Machine("ws-0142")+":8443" || got.Push.Outcome != report.PushSent {
		t.Errorf("pushed to %+v", got.Push)
	}
	if s := got.Sources["fleet"]; s.Name != "Fleet" || strings.Contains(s.Where, "dana") || !strings.HasSuffix(s.Where, ".example.test") || s.Setup != "Set FLEET_URL" {
		t.Errorf("the source is %+v", s)
	}
	if list := got.DeviceAliases["dsc_0123456789abcdef"]; len(list) != 2 || strings.Contains(strings.Join(list, " "), "014") {
		t.Errorf("the other names are %v", list)
	}
	servers := []string{"crm", n.r.Machine("ws-0142") + "-files", n.r.Person("grant") + "-notes"}
	slices.Sort(servers)
	if a := got.Apps[0]; a.Name != "Claude desktop app" || !slices.Equal(a.Servers, servers) {
		t.Errorf("the app is %+v", a)
	}
	// A repo has the name it has in the report, and what is in it is read as the report reads it.
	mine, other := got.Setups[0], got.Setups[1]
	if mine.Repo != out.Setups[0].Repo || strings.Contains(mine.Repo, "dana") || mine.Client != "claude" || mine.Files["skill"] != 1 || !mine.Unread ||
		!slices.Contains(mine.Servers, "crm") || len(mine.Servers) != 2 || strings.Contains(strings.Join(mine.Servers, " "), "grant") {
		t.Errorf("the setup is %+v, and the report calls the repo %s", mine, out.Setups[0].Repo)
	}
	if other.Repo != "github.com/acme/shop" || !slices.Contains(other.Servers, "grant-access") || len(other.Servers) != 2 || strings.Contains(strings.Join(other.Servers, " "), "dana") {
		t.Errorf("the setup of the other repo is %+v", other)
	}
	if page.Setups[0].Repo != "github.com/acme/dana-tools" || page.Setups[0].Servers[1] != "grant-notes" {
		t.Errorf("the page given changed: %+v", page.Setups[0])
	}
	if got.Names["cursor"] != "Cursor" || !maps.Equal(fmtSources(before), fmtSources(page.Sources)) || page.Push.To != "ws-0142:8443" || page.Apps[0].Servers[2] != "ws-0142-files" {
		t.Error("a product's name went, or the page given changed")
	}
}

func fmtSources(in map[string]report.PageSource) map[string]string {
	out := map[string]string{}
	for id, s := range in {
		out[id] = s.Name + s.Where + s.Setup
	}
	return out
}

// An error names no one and keeps its exit code.
func TestNames_Err(t *testing.T) {
	n := &names{r: pseudonym.New()}
	n.r.Learn([]string{"dana@corp.test"}, nil, nil)
	got := n.err(&exitError{code: ExitPushFailed, msg: "cannot open /home/dana/x"})
	var ee *exitError
	if !errors.As(got, &ee) || ee.code != ExitPushFailed || strings.Contains(got.Error(), "dana") || !strings.HasPrefix(got.Error(), "cannot open /home/p-") {
		t.Errorf("got %v", got)
	}
	if got := n.err(errors.New("dana is out")); strings.Contains(got.Error(), "dana") {
		t.Errorf("got %v", got)
	}
	if n.err(nil) != nil {
		t.Error("no error turned into one")
	}
}
