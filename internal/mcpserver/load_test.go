package mcpserver

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/schema"
)

func TestReport_NoneYetAndThenOne(t *testing.T) {
	path := filepath.Join(t.TempDir(), "report.json")
	o := serving(path)
	o.Find = func() (string, error) {
		if _, err := os.Stat(path); err != nil {
			return "", ErrNoReport
		}
		return path, nil
	}
	s := start(t, o)
	for tool, args := range everyTool {
		text, failed := textOf(t, s.send(call(tool, args)))
		if !failed || !strings.Contains(text, "run trustabl-discover in a terminal") || !strings.Contains(text, "this user account") {
			t.Errorf("%s: got %q, want whose reports it looked for and the command that makes one", tool, text)
		}
	}
	put(t, path, sample())
	if got := at(t, s.ask("get_report_summary", ""), "agents.total"); got != 5. {
		t.Errorf("after a run the server knows %v agents, want 5", got)
	}
}

func TestReport_ReplacedWhileTheServerRuns(t *testing.T) {
	path := filepath.Join(t.TempDir(), "report.json")
	put(t, path, sample())
	s := start(t, serving(path))
	if got := at(t, s.ask("get_report_summary", ""), "agents.total"); got != 5. {
		t.Fatalf("the first report has %v agents, want 5", got)
	}
	next := crowd(7, func(i int) string { return fmt.Sprintf("agent %d", i) })
	next.ReportedAt = "2026-12-30T11:30:00Z"
	put(t, path, next)
	v := s.ask("get_report_summary", "")
	if got := at(t, v, "agents.total"); got != 7. {
		t.Errorf("after a new run the server knows %v agents, want 7", got)
	}
	if got := at(t, v, "report.age"); got != "30 minutes" {
		t.Errorf("report.age = %v", got)
	}
	if text, failed := textOf(t, s.send(call("get_report_agent", `{"id":"dsc_00000000000000a1"}`))); !failed {
		t.Errorf("an agent of the old report is still answered: %s", text)
	}
}

// A run can replace the report at any moment, also between two reads of one
// question. Each answer must be about one report from start to end, and neither
// side may fail because of the other.
func TestReport_ReplacedAtAnyMoment(t *testing.T) {
	path := filepath.Join(t.TempDir(), "report.json")
	var both [2][]byte
	for i, word := range []string{"old", "new"} {
		r := crowd(30*(i+1), func(n int) string { return fmt.Sprintf("%s %02d", word, n) })
		r.Run.ID = strings.Repeat(fmt.Sprint(i), 32)
		raw, err := r.Canonical()
		if err != nil {
			t.Fatal(err)
		}
		both[i] = raw
	}
	putRaw(t, path, both[0])

	stop, done := make(chan struct{}), make(chan struct{})
	var written atomic.Int64
	go func() {
		defer close(done)
		for i := 1; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			if err := swap(path, both[i%2]); err != nil {
				t.Errorf("the report could not be replaced: %v", err)
				return
			}
			written.Add(1)
			time.Sleep(time.Millisecond)
		}
	}()
	t.Cleanup(func() {
		close(stop)
		<-done
		t.Logf("the report was replaced %d times", written.Load())
	})

	s := start(t, serving(path))
	for range 20 {
		v := s.ask("list_report_agents", `{"limit":3}`)
		word := map[any]string{30.: "old", 60.: "new"}[v["of"]]
		if want := word + " 00," + word + " 01," + word + " 02"; column(t, v, "agents", "name") != want {
			t.Fatalf("of %v agents the first are %s, want %s", v["of"], column(t, v, "agents", "name"), want)
		}
		v = s.ask("get_report_agent", `{"id":"dsc_0000000000000001"}`)
		if name := at(t, v, "agent.name"); column(t, v, "sightings", "name") != name {
			t.Fatalf("the agent %v was built from %s", name, column(t, v, "sightings", "name"))
		}
	}
}

// On Windows the name of a file that is being replaced can be missing for a
// moment.
func TestReport_MissingForAMoment(t *testing.T) {
	dir := t.TempDir()
	path, next := filepath.Join(dir, "report.json"), filepath.Join(dir, "next.json")
	put(t, next, sample())
	o := serving(path)
	o.Find = func() (string, error) {
		time.AfterFunc(30*time.Millisecond, func() {
			if err := os.Rename(next, path); err != nil {
				t.Error(err)
			}
		})
		return path, nil
	}
	if got := at(t, ask(t, o, "get_report_summary", ""), "agents.total"); got != 5. {
		t.Errorf("the report has %v agents, want 5", got)
	}
}

// An old answer would look current, so a report that cannot be read gives none.
func TestReport_DamagedAfterItWasGood(t *testing.T) {
	path := filepath.Join(t.TempDir(), "report.json")
	put(t, path, sample())
	s := start(t, serving(path))
	s.ask("get_report_summary", "")
	putRaw(t, path, []byte(`{"schema_version":"2","agents":[{"id":`))
	text, failed := textOf(t, s.send(call("get_report_summary", "")))
	if !failed || !strings.Contains(text, "damaged") || !strings.Contains(text, "~/report.json") {
		t.Errorf("got %q, want an error that names the file", text)
	}
	put(t, path, sample())
	if got := at(t, s.ask("get_report_summary", ""), "agents.total"); got != 5. {
		t.Errorf("a good report after a damaged one: %v agents, want 5", got)
	}
}

// The file is open only while a question is answered. On Windows an open file
// keeps the user from moving or deleting the folder it is in.
func TestReport_ItsFolderCanBeMoved(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "out")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "report.json")
	put(t, path, sample())
	s := start(t, serving(path))
	s.ask("get_report_agent", `{"id":"dsc_00000000000000a1"}`)
	if err := os.Rename(dir, dir+"-old"); err != nil {
		t.Errorf("the folder cannot be moved while the server is up: %v", err)
	}
	text, failed := textOf(t, s.send(call("get_report_summary", "")))
	if !failed || !strings.Contains(text, "is not there") || !strings.Contains(text, "run trustabl-discover") {
		t.Errorf("got %q, want an error that says the report is gone", text)
	}
}

func TestReport_ThatCannotBeUsed(t *testing.T) {
	good, err := sample().Canonical()
	if err != nil {
		t.Fatal(err)
	}
	v1 := schema.Report{SchemaVersion: "1", Collector: "discover", ReportedAt: "2026-12-30T09:00:00Z"}
	machine := sample()
	machine.Run, machine.Agents, machine.Machine = nil, nil, "dana-win11"
	machine.Sources = machine.Sources[3:4]
	stoodIn := machine // with pseudonyms it has a run too
	stoodIn.Run = sample().Run
	repos := sample()
	repos.Agents, repos.Sources = nil, repos.Sources[2:3]
	text := func(r schema.Report) string {
		raw, err := r.Canonical()
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	for name, c := range map[string]struct{ text, want string }{
		"empty":              {"", "damaged"},
		"cut short":          {string(good[:len(good)/2]), "damaged"},
		"no report":          {"{}", "damaged"},
		"a list":             {"[]", "damaged"},
		"null":               {"null", "damaged"},
		"more after the end": {string(good) + "{}", "damaged"},
		"no time":            {strings.Replace(string(good), `"reported_at":"2026-12-30T09:00:00Z"`, `"reported_at":"today"`, 1), "damaged"},
		"agents are no list": {strings.Replace(string(good), `"agents":[`, `"agents":{"a":[`, 1), "damaged"},
		"a score in words":   {strings.Replace(string(good), `"score":82`, `"score":"82"`, 1), "damaged"},
		"a newer schema":     {strings.ReplaceAll(string(good), `"schema_version":"2"`, `"schema_version":"3"`), "newer version"},
		"of another shape":   {`{"agents":{"dsc_1":{"score":{"value":82}}},"reported_at":"2030-01-01T00:00:00Z","schema_version":"3"}`, "newer version"},
		"schema version 1":   {text(v1), "schema version 1"},
		"one machine":        {text(machine), "trustabl-discover endpoint"},
		"one machine, a run": {text(stoodIn), "trustabl-discover endpoint"},
		"repos alone":        {text(repos), "trustabl-discover code"},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "report.json")
			putRaw(t, path, []byte(c.text))
			for tool, args := range everyTool {
				if got := refused(t, serving(path), tool, args); !strings.Contains(got, c.want) {
					t.Errorf("%s: got %q, want %q", tool, got, c.want)
				}
			}
		})
	}
}

// A report that the user did not name must be their own: another user can put a
// file where the last run wrote one, once that folder is gone.
func TestReport_ThatIsNotTheUsersOwn(t *testing.T) {
	path := filepath.Join(t.TempDir(), "report.json")
	put(t, path, sample())
	o, own := serving(path), false
	o.Own = func(info fs.FileInfo) bool { return own && info.Name() == "report.json" }
	s := start(t, o)
	for _, mine := range []bool{false, true, false} { // the last with the report in memory
		own = mine
		text, failed := textOf(t, s.send(call("get_report_summary", "")))
		if failed == mine || failed && (!strings.Contains(text, "other user") || !strings.Contains(text, "--report FILE")) {
			t.Errorf("own is %v: got %q", mine, text)
		}
	}
}

func TestReport_NotAPlainFile(t *testing.T) {
	if got := refused(t, serving(t.TempDir()), "get_report_summary", ""); !strings.Contains(got, "is not a plain file") {
		t.Errorf("a folder: got %q", got)
	}
}

func TestReport_OverTheSizeLimit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "report.json")
	put(t, path, sample())
	defer func(n int64) { maxReport = n }(maxReport)
	maxReport = 1000
	if got := refused(t, serving(path), "get_report_summary", ""); !strings.Contains(got, "is larger than") {
		t.Errorf("got %q", got)
	}
}

func TestReport_ThroughALink(t *testing.T) {
	path := filepath.Join(t.TempDir(), "report.json")
	put(t, path, sample())
	link := filepath.Join(t.TempDir(), "latest.json")
	if err := os.Symlink(path, link); err != nil {
		t.Skipf("this user may not make symlinks: %v", err)
	}
	if got := at(t, ask(t, serving(link), "get_report_summary", ""), "agents.total"); got != 5. {
		t.Errorf("through a link the report has %v agents, want 5", got)
	}
}

// A run that found nothing is an answer, but never a clean one.
func TestReport_WithNoAgents(t *testing.T) {
	r := sample()
	r.Agents, r.Observations, r.Setups = nil, nil, nil
	for i := range r.Sources {
		r.Sources[i].Status, r.Sources[i].Gaps = "not_connected", nil
	}
	o := with(t, r)
	v := ask(t, o, "list_report_agents", "")
	if v["of"] != 0. || !strings.Contains(notes(t, v), "No agent is in this report") {
		t.Errorf("of %v, notes %q", v["of"], notes(t, v))
	}
	for tool := range map[string]bool{"list_report_agents": true, "get_report_summary": true, "list_report_sources": true} {
		short, _ := at(t, ask(t, o, tool, ""), "coverage.in_short").(string)
		if !strings.HasPrefix(short, "0 of 9 sources were read in full and 0 in part. 9 were not read.") || !strings.Contains(short, "unknown, not clean") {
			t.Errorf("%s: coverage.in_short = %q", tool, short)
		}
	}
	if v := ask(t, o, "get_report_summary", ""); v["repo_setups"] != nil {
		t.Errorf("repo_setups = %v for a run that read no code", v["repo_setups"])
	}
}

func TestReport_Pseudonyms(t *testing.T) {
	raw, err := sample().Canonical()
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	path := filepath.Join(home, "dana", "report.json")
	if err := os.Mkdir(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	o := serving(path)
	o.Home = home
	putRaw(t, path, raw)
	v := ask(t, o, "get_report_summary", "")
	if names, file := at(t, v, "report.names"), at(t, v, "report.file"); names != nil || file != "~/dana/report.json" {
		t.Errorf("a plain report says of its names %v and is in %v", names, file)
	}
	putRaw(t, path, []byte(strings.Replace(string(raw), `"run":{`, `"run":{"pseudonymized":true,`, 1)))
	for tool, args := range everyTool {
		v := ask(t, o, tool, args)
		if got, _ := at(t, v, "report.names").(string); !strings.Contains(got, "pseudonyms") {
			t.Errorf("%s: report.names = %q", tool, got)
		}
		if got := at(t, v, "report.file"); got != "report.json" {
			t.Errorf("%s: report.file = %v, and a folder can be called after a person", tool, got)
		}
	}
}

func TestAge(t *testing.T) {
	for ago, want := range map[time.Duration]string{
		0:                          "less than a minute",
		59 * time.Second:           "less than a minute",
		time.Minute:                "1 minute",
		119 * time.Minute:          "1 hour",
		47 * time.Hour:             "47 hours",
		48 * time.Hour:             "2 days",
		100*24*time.Hour + 5:       "100 days",
		-time.Minute:               "less than a minute", // two clocks are never quite the same
		-time.Hour:                 "unknown: it was made at a time that is ahead of this machine's clock",
		-10 * 365 * 24 * time.Hour: "unknown: it was made at a time that is ahead of this machine's clock",
	} {
		if got := age(clock.Add(-ago), clock); got != want {
			t.Errorf("%v ago: got %q, want %q", ago, got, want)
		}
	}
}

func TestContentHash_IsTheSchemas(t *testing.T) {
	odd := seen("code", "agent", `a "quoted" <b>&amp; ünïcödé 🤖 name`, schema.Evidence{
		"kind": "code", "path": `src\a&b.py`, "count": 12345678901, "scopes": []string{"b", "a<", "a"}})
	odd.Attributes = schema.Attributes{"z": "1", "a": []string{"x"}}
	odd.Person, odd.Fingerprint = "sam@corp.test", "agt_00000001"
	for _, o := range append(sample().Observations, odd) {
		raw, err := json.MarshalIndent(o, "", "  ") // any layout gives the same hash
		if err != nil {
			t.Fatal(err)
		}
		h, err := contentHash(raw)
		if err != nil {
			t.Fatal(err)
		}
		if got := hex.EncodeToString(h[:]); got != o.ContentSHA256() {
			t.Errorf("%s: got %s, want %s", o.Name, got, o.ContentSHA256())
		}
	}
}

// The server reads one file. These are the packages that could do more.
func TestImports(t *testing.T) {
	out, err := exec.Command("go", "list", "-deps", ".").Output()
	if err != nil {
		t.Fatal(err)
	}
	const module = "github.com/trustabl/shadow-ai/"
	for _, p := range strings.Fields(string(out)) {
		switch {
		case p == "net", p == "net/http", p == "os/exec", p == "plugin":
			t.Errorf("the server imports %s", p)
		case strings.HasPrefix(p, module) && p != module+"schema" && p != module+"internal/mcpserver":
			t.Errorf("the server imports %s", p)
		}
	}
}
