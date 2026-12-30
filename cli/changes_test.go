package cli

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/detect"
	"github.com/trustabl/shadow-ai/detect/detecttest"
	"github.com/trustabl/shadow-ai/report"
	"github.com/trustabl/shadow-ai/schema"
	"github.com/trustabl/shadow-ai/signatures"
)

// seenFile is what a run keeps for the next one to compare with.
const seenFile = "seen.json.gz"

// platform is a source whose agents a test changes between two runs that share a
// state folder.
type platform struct {
	t     *testing.T
	d     deps
	state string
	out   string
	bots  map[string][]string // the tools of each, by name
	err   error
	reads int
}

func newPlatform(t *testing.T) *platform {
	t.Helper()
	p := &platform{t: t, out: filepath.Join(t.TempDir(), "r")}
	f := fakeSource("n8n")
	f.Meta.Roles = []connector.Role{connector.RoleFound, connector.RoleIdentity, connector.RoleAccess}
	f.Meta.Spec.Settings = []connector.Field{{Name: "url"}}
	f.SyncFunc = func(_ context.Context, in connector.Input) (*connector.Output, error) {
		p.reads++
		if p.err != nil {
			return nil, p.err
		}
		out := &connector.Output{Read: 1}
		for name, tools := range p.bots {
			id := strings.ToLower(strings.ReplaceAll(name, " ", "-"))
			key := "platform:n8n:n8n.corp.test/" + id
			evidence := schema.Evidence{"kind": "platform_record", "platform": "n8n", "agent_id": id}
			if len(tools) > 0 {
				evidence["tools"] = tools
			}
			out.Observations = append(out.Observations, schema.Observation{
				Kind: schema.KindAgent, Source: "platform:n8n", ObservedAt: in.Now.UTC().Format(time.RFC3339), Layer: 3, AgentType: "builder_agent",
				Name: name, Fingerprint: key, Confidence: 100, Evidence: evidence, Role: schema.RoleFound, Keys: []string{key},
			})
		}
		slices.SortFunc(out.Observations, func(a, b schema.Observation) int { return strings.Compare(a.Name, b.Name) })
		return out, nil
	}
	p.d = testDeps(t, registryOf(t, f), detecttest.Machine{GOOS: "linux", Home: t.TempDir(), Vars: map[string]string{
		detect.VarName("n8n", "token"): "tok-" + t.Name(), detect.VarName("n8n", "url"): "https://n8n.corp.test",
	}})
	p.state, _ = p.d.stateDir()
	return p
}

// run is one run n days after the first, over these agents. It gives the exit code and
// what was printed.
func (p *platform) run(n int, bots map[string][]string, args ...string) (int, string, string) {
	p.t.Helper()
	p.bots = bots
	return runDepsAt(3+n, p.d, append([]string{"--no-endpoint", "--yes", "--out", p.out}, args...)...)
}

// changes is the changes block of the report, with the names of the agents that it
// gives by id.
func (p *platform) changes() (c schema.Changes, added, changed []string) {
	p.t.Helper()
	raw, err := os.ReadFile(filepath.Join(p.out, report.FileJSON))
	if err != nil {
		p.t.Fatal(err)
	}
	r, refused := schema.ParseReport(raw, time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC))
	if len(refused) > 0 || r.Changes == nil {
		p.t.Fatalf("the report has no changes block that reads back: %+v", refused)
	}
	name := map[string]string{}
	for _, a := range r.Agents {
		name[a.ID] = a.Name
	}
	for _, id := range r.Changes.New {
		added = append(added, name[id])
	}
	for _, a := range r.Changes.Changed {
		changed = append(changed, name[a.ID])
	}
	slices.Sort(added)
	slices.Sort(changed)
	return *r.Changes, added, changed
}

func (p *platform) want(added, changed, gone []string) {
	p.t.Helper()
	c, gotAdded, gotChanged := p.changes()
	var gotGone []string
	for _, g := range c.Gone {
		gotGone = append(gotGone, g.Name)
	}
	slices.Sort(gotGone)
	if c.Status != schema.ChangesCompared || !slices.Equal(gotAdded, added) || !slices.Equal(gotChanged, changed) || !slices.Equal(gotGone, gone) {
		p.t.Errorf("%s: new %v, changed %v, gone %v; want new %v, changed %v, gone %v", c.Status, gotAdded, gotChanged, gotGone, added, changed, gone)
	}
}

func contains(t *testing.T, text string, parts ...string) {
	t.Helper()
	for _, part := range parts {
		if !strings.Contains(text, part) {
			t.Errorf("no %q in:\n%s", part, text)
		}
	}
}

func TestChanges_RunsInTurn(t *testing.T) {
	p := newPlatform(t)
	code, stdout, stderr := p.run(0, map[string][]string{"Alpha": {"mail"}, "Beta": nil})
	if code != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	if c, _, _ := p.changes(); !reflect.DeepEqual(c, schema.Changes{Status: schema.ChangesFirstRun}) {
		t.Errorf("the first run says %+v", c)
	}
	contains(t, stdout, "Since the last run: nothing to compare with yet.")

	_, stdout, _ = p.run(1, map[string][]string{"Alpha": {"mail"}, "Beta": nil})
	p.want(nil, nil, nil)
	contains(t, stdout, "no agent is new, changed or gone.")

	_, stdout, _ = p.run(2, map[string][]string{"Alpha": {"mail", "files"}, "Gamma": nil})
	p.want([]string{"Gamma"}, []string{"Alpha"}, []string{"Beta"})
	contains(t, stdout, ": 1 new, 1 changed, 1 gone.\n", " Gamma (builder_agent)", " Alpha (builder_agent): tool added: files\n", " Beta (builder_agent), Medium, last seen by n8n on ")

	// What cannot be read is not gone, and it is still known when it can be read again.
	p.err = connector.Problemf(connector.CodeUnreachable, "no answer")
	_, stdout, _ = p.run(3, nil)
	p.want(nil, nil, nil)
	contains(t, stdout, "2 agents that earlier runs saw are not in this report and may still be there: n8n failed (2).")
	p.err = nil
	p.run(4, map[string][]string{"Alpha": {"mail", "files"}})
	p.want(nil, nil, []string{"Gamma"})
}

// The set moves forward only after the report was written. A run that ends before that
// takes nothing from the next one, and one that ends after it makes that one say it
// again.
func TestChanges_ARunThatStops(t *testing.T) {
	before, after := map[string][]string{"Alpha": nil}, map[string][]string{"Alpha": nil, "Beta": nil}
	t.Run("before the report", func(t *testing.T) {
		p := newPlatform(t)
		p.run(0, before)
		good := p.out
		p.out = filepath.Join(t.TempDir(), "a file")
		if err := os.WriteFile(p.out, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if code, _, stderr := p.run(1, after); code != ExitError || !strings.Contains(stderr, "the report could not be written") {
			t.Fatalf("exit %d, stderr %q", code, stderr)
		}
		p.out = good
		p.run(2, after)
		p.want([]string{"Beta"}, nil, nil)
	})
	t.Run("after the report", func(t *testing.T) {
		p := newPlatform(t)
		p.run(0, before)
		p.bots = after
		b, err := signatures.Embedded()
		if err != nil {
			t.Fatal(err)
		}
		date, _ := time.Parse("2006-01-02", b.Version)
		var stderr bytes.Buffer
		code := runWith([]string{"--no-endpoint", "--yes", "--out", p.out}, brokenPipe{}, &stderr, func() time.Time { return date.AddDate(0, 0, 4) }, p.d)
		if code == 0 {
			t.Fatal("the run did not stop")
		}
		p.want([]string{"Beta"}, nil, nil) // the report of the run that stopped
		p.run(2, after)
		p.want([]string{"Beta"}, nil, nil)
	})
}

type brokenPipe struct{}

func (brokenPipe) Write([]byte) (int, error) { return 0, errors.New("nobody listens") }

// The state of a version that kept no observations: ids and dates, and no set.
func TestChanges_OldState(t *testing.T) {
	p := newPlatform(t)
	p.run(0, map[string][]string{"Alpha": nil})
	if err := os.Remove(filepath.Join(p.state, seenFile)); err != nil {
		t.Fatal(err)
	}
	p.run(1, map[string][]string{"Alpha": nil, "Beta": nil})
	if c, _, _ := p.changes(); !reflect.DeepEqual(c, schema.Changes{Status: schema.ChangesFirstRun}) {
		t.Errorf("the first run with an old state says %+v", c)
	}
	p.run(2, map[string][]string{"Alpha": nil})
	p.want(nil, nil, []string{"Beta"})
}

// With --no-compare nothing that was seen stays on disk, also what an earlier run kept.
func TestChanges_Off(t *testing.T) {
	p := newPlatform(t)
	bots := map[string][]string{"Alpha Vextro": {"quillmail"}}
	p.run(0, bots)
	if err := os.WriteFile(filepath.Join(p.state, seenFile+".tmp"), []byte("of a run that was stopped"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, stdout, stderr := p.run(1, bots, "--no-compare")
	if code != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	if c, _, _ := p.changes(); !reflect.DeepEqual(c, schema.Changes{Status: schema.ChangesOff}) {
		t.Errorf("the report says %+v", c)
	}
	contains(t, stdout, "Since the last run: not compared, and nothing is kept to compare with (--no-compare).")
	files := 0
	err := filepath.WalkDir(p.state, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		files++
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if strings.HasPrefix(d.Name(), seenFile) || bytes.Contains(data, []byte("Vextro")) || bytes.Contains(data, []byte("quillmail")) {
			t.Errorf("%s is still there", path)
		}
		return nil
	})
	if err != nil || files == 0 {
		t.Fatalf("%d files, %v", files, err)
	}
	p.run(2, bots)
	if c, _, _ := p.changes(); c.Status != schema.ChangesFirstRun {
		t.Errorf("the run after it says %q", c.Status)
	}
}

// A set that cannot be read is never taken for an empty one. The run says so before it
// reads any source.
func TestChanges_BadSet(t *testing.T) {
	pack := func(text string) []byte {
		var b bytes.Buffer
		z := gzip.NewWriter(&b)
		_, _ = z.Write([]byte(text))
		_ = z.Close()
		return b.Bytes()
	}
	for name, tc := range map[string]struct {
		file []byte
		want string
	}{
		"not packed":      {[]byte("{}"), "is damaged"},
		"not a set":       {pack(`{"version":1,"agents":"Alpha"}`), "is damaged"},
		"a newer version": {pack(`{"version":99}`), "was written by a newer version of trustabl-discover"},
	} {
		t.Run(name, func(t *testing.T) {
			p := newPlatform(t)
			path := filepath.Join(p.state, seenFile)
			if err := os.WriteFile(path, tc.file, 0o600); err != nil {
				t.Fatal(err)
			}
			code, _, stderr := p.run(0, map[string][]string{"Alpha": nil})
			if code != ExitError || p.reads > 0 || exists(p.out) {
				t.Errorf("exit %d after %d reads, report %v", code, p.reads, exists(p.out))
			}
			contains(t, stderr, path+" "+tc.want, "Delete that file, or run once with --no-compare")
			if strings.Contains(stderr, "Alpha") {
				t.Errorf("the message holds what is in the file: %q", stderr)
			}
			if code, _, stderr := p.run(0, map[string][]string{"Alpha": nil}, "--no-compare"); code != 0 || exists(path) {
				t.Errorf("exit %d, still there %v, stderr %q", code, exists(path), stderr)
			}
		})
	}
}

func TestChanges_Flags(t *testing.T) {
	for name, tc := range map[string]struct {
		args []string
		want string
	}{
		"new only with no gate":    {[]string{"--new-only"}, "--new-only needs --fail-on"},
		"new only with no compare": {[]string{"--fail-on", "high", "--new-only", "--no-compare"}, "--new-only needs what the last run saw, and --no-compare keeps nothing"},
	} {
		t.Run(name, func(t *testing.T) {
			p := newPlatform(t)
			p.run(0, map[string][]string{"Alpha": nil})
			p.out = filepath.Join(t.TempDir(), "r")
			reads := p.reads
			code, _, stderr := p.run(1, nil, tc.args...)
			if code != ExitError || p.reads != reads || exists(p.out) || !exists(filepath.Join(p.state, seenFile)) {
				t.Errorf("exit %d, %d reads, report %v", code, p.reads-reads, exists(p.out))
			}
			contains(t, stderr, tc.want)
		})
	}
}

func TestGate_NewOnly(t *testing.T) {
	p := newPlatform(t)
	gate := func(n int, bots map[string][]string, args ...string) (int, string) {
		t.Helper()
		code, stdout, stderr := p.run(n, bots, append([]string{"--fail-on", "medium"}, args...)...)
		_, after, ok := strings.Cut(stdout, "Gate --fail-on medium: ")
		if !ok {
			t.Fatalf("exit %d, no gate line, stderr %q", code, stderr)
		}
		return code, after
	}
	one, two := map[string][]string{"Alpha": nil}, map[string][]string{"Alpha": nil, "Beta": nil}
	if code, said := gate(0, one, "--new-only"); code != report.ExitFailOn || !strings.Contains(said, "Counted: every agent, because there is no earlier run to compare with (--new-only).") {
		t.Errorf("the first run: exit %d\n%s", code, said)
	}
	if code, said := gate(1, one, "--new-only"); code != 0 || !strings.HasPrefix(said, "no agent met it.") || !strings.Contains(said, "Counted: agents that no earlier run saw (--new-only).") {
		t.Errorf("no new agent: exit %d\n%s", code, said)
	}
	if code, said := gate(2, one); code != report.ExitFailOn || strings.Contains(said, "Counted") {
		t.Errorf("without the flag: exit %d\n%s", code, said)
	}
	if code, said := gate(3, two, "--new-only"); code != report.ExitFailOn || !strings.HasPrefix(said, "1 agent met it.") || !strings.Contains(said, " Beta (") || strings.Contains(said, " Alpha (") || strings.Contains(said, "may not be new") {
		t.Errorf("a new agent: exit %d\n%s", code, said)
	}
	if code, said := gate(4, two, "--new-only"); code != 0 {
		t.Errorf("the run after it: exit %d\n%s", code, said)
	}
	// Another server is another place: what is there may not be new, and it counts.
	other := p.d.machine
	p.d.machine = func() detect.Machine {
		m := other()
		base := m.Getenv
		m.Getenv = func(name string) (string, bool) {
			if name == detect.VarName("n8n", "url") {
				return "https://n8n2.corp.test", true
			}
			return base(name)
		}
		return m
	}
	if code, said := gate(5, map[string][]string{"Gamma": nil}, "--new-only"); code != report.ExitFailOn || !strings.Contains(said, "1 of them may not be new: no earlier run had looked where it is.") {
		t.Errorf("another server: exit %d\n%s", code, said)
	}
}

// The state keeps the real names on purpose. What is printed and written of a run with
// stand-ins holds none of them, and the two kinds of run compare with each other.
func TestChanges_Pseudonymized(t *testing.T) {
	p := newPlatform(t)
	p.run(0, map[string][]string{"Alpha": nil, "Moreau helper": nil})
	for n, args := range [][]string{{"--pseudonymize"}, nil, {"--pseudonymize"}} {
		bots := map[string][]string{"Alpha": nil, "Moreau helper": nil}
		if n == 2 {
			delete(bots, "Moreau helper")
		}
		_, stdout, stderr := p.run(n+1, bots, args...)
		c, added, changed := p.changes()
		if len(added)+len(changed) > 0 || len(c.Gone) != n/2 {
			t.Errorf("run %d says %+v", n+1, c)
		}
		if raw, _ := os.ReadFile(filepath.Join(p.out, report.FileJSON)); n == 2 && strings.Contains(string(raw)+stdout+stderr, "Moreau") {
			t.Errorf("the name of the agent that is gone is still there:\n%s", stdout)
		}
	}
}
