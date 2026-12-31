package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/endpoint"
	"github.com/trustabl/shadow-ai/schema"
	"github.com/trustabl/shadow-ai/signatures"
)

// linuxFixtureEnv builds an Env over the Linux fixture tree in dir (a folder
// with root/ and processes.json).
func linuxFixtureEnv(t *testing.T, dir string) endpoint.Env {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, "processes.json"))
	if err != nil {
		t.Fatal(err)
	}
	var procs []endpoint.Process
	if err := json.Unmarshal(data, &procs); err != nil {
		t.Fatal(err)
	}
	return endpoint.Env{
		OS: "linux", Root: filepath.Join(dir, "root"), Elevated: true, Hostname: "dev-0142",
		Current:   endpoint.Home{Account: "dana", Path: "/home/dana", Person: true},
		Processes: func() ([]endpoint.Process, error) { return procs, nil },
	}
}

// useEnv makes the endpoint command scan env for the rest of the test.
func useEnv(t *testing.T, env endpoint.Env) {
	t.Helper()
	old := localEnv
	localEnv = func() (endpoint.Env, error) { return env, nil }
	t.Cleanup(func() { localEnv = old })
}

func fixtureDir() string { return filepath.Join("..", "endpoint", "testdata", "linux") }

// bundleNow is a clock a few days after the built-in bundle's date.
func bundleNow(t *testing.T) time.Time {
	t.Helper()
	b, err := signatures.Embedded()
	if err != nil {
		t.Fatal(err)
	}
	d, err := time.Parse("2006-01-02", b.Version)
	if err != nil {
		t.Fatal(err)
	}
	return d.AddDate(0, 0, 3)
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	return lines[len(lines)-1]
}

func TestEndpoint_Report(t *testing.T) {
	useEnv(t, linuxFixtureEnv(t, fixtureDir()))
	now := bundleNow(t)
	code, out, errOut := runAt(now, "endpoint", "--person-domain", "corp.test")
	if code != 0 {
		t.Fatalf("exit %d, stderr %q", code, errOut)
	}
	if strings.Count(strings.TrimSuffix(out, "\n"), "\n") != 0 || !strings.HasSuffix(out, "\n") {
		t.Fatalf("stdout is not one line: %.200q", out)
	}
	rep, refused := schema.ParseReport([]byte(out), now)
	if len(refused) != 0 {
		t.Fatalf("refusals %+v", refused)
	}
	if rep.Collector != "discover-endpoint" || rep.Machine != "dev-0142" || rep.SchemaVersion != "2" {
		t.Errorf("report %q %q %q", rep.Collector, rep.Machine, rep.SchemaVersion)
	}
	if rep.Tool == nil || rep.Tool.Name != "trustabl-discover" {
		t.Errorf("tool %+v", rep.Tool)
	}
	if rep.ReportedAt != now.UTC().Format("2006-01-02T15:04:05Z") {
		t.Errorf("reported_at %q", rep.ReportedAt)
	}
	if !strings.HasPrefix(lastLine(errOut), "endpoint: ") {
		t.Errorf("last stderr line %q", lastLine(errOut))
	}
	if strings.Contains(out, "planted-value-never-printed") {
		t.Error("a planted value reached stdout")
	}
}

func TestEndpoint_SchemaOne(t *testing.T) {
	useEnv(t, linuxFixtureEnv(t, fixtureDir()))
	now := bundleNow(t)
	code, out, errOut := runAt(now, "endpoint", "--schema", "1", "--person-domain", "corp.test")
	if code != 0 {
		t.Fatalf("exit %d, stderr %q", code, errOut)
	}
	rep, refused := schema.ParseReportV1([]byte(out), now)
	if len(refused) != 0 {
		t.Fatalf("refusals %+v", refused)
	}
	if rep.SchemaVersion != "1" {
		t.Errorf("schema %q", rep.SchemaVersion)
	}
	if !strings.Contains(errOut, "left out") {
		t.Errorf("no note on left-out observations: %q", errOut)
	}
	if !strings.HasPrefix(lastLine(errOut), "endpoint: ") {
		t.Errorf("last stderr line %q", lastLine(errOut))
	}
}

func TestEndpoint_IgnoredFlags(t *testing.T) {
	useEnv(t, linuxFixtureEnv(t, fixtureDir()))
	code, _, errOut := runAt(bundleNow(t), "endpoint", "--osqueryi", "/x", "--print-pack")
	if code != 0 {
		t.Fatalf("exit %d, stderr %q", code, errOut)
	}
	for _, want := range []string{
		"note: --osqueryi is ignored in this release; this build runs no helper programs",
		"note: --print-pack is ignored in this release; this build runs no helper programs",
	} {
		if !strings.Contains(errOut, want) {
			t.Errorf("stderr lacks %q: %q", want, errOut)
		}
	}
}

func TestEndpoint_BadFlags(t *testing.T) {
	useEnv(t, linuxFixtureEnv(t, fixtureDir()))
	cases := []struct {
		flag string
		args []string
	}{
		{"--person", []string{"--person", "bad"}},
		{"--person-domain", []string{"--person-domain", "not a domain"}},
		{"--at", []string{"--at", "yesterday"}},
		{"--at", []string{"--at", "2026-12-15T00:00:00+02:00"}},
		{"--schema", []string{"--schema", "3"}},
		{"--machine", []string{"--machine", "bad name!"}},
	}
	for _, c := range cases {
		code, out, errOut := runAt(bundleNow(t), append([]string{"endpoint"}, c.args...)...)
		if code != 2 {
			t.Errorf("%v: exit %d, want 2", c.args, code)
		}
		if out != "" {
			t.Errorf("%v: stdout %q", c.args, out)
		}
		if !strings.Contains(errOut, c.flag) {
			t.Errorf("%v: stderr %q does not name %s", c.args, errOut, c.flag)
		}
		if strings.Contains(errOut, "--help") {
			t.Errorf("%v: stderr has a usage hint: %q", c.args, errOut)
		}
	}
}

func TestEndpoint_NoReadableHome(t *testing.T) {
	env := linuxFixtureEnv(t, fixtureDir())
	env.Root = t.TempDir()
	useEnv(t, env)
	code, out, errOut := runAt(bundleNow(t), "endpoint")
	if code != ExitNoMachine {
		t.Fatalf("exit %d, want %d", code, ExitNoMachine)
	}
	if out != "" {
		t.Errorf("stdout %q", out)
	}
	if strings.TrimSpace(errOut) != "discover: no home on this machine could be read" {
		t.Errorf("stderr %q", errOut)
	}
}

func TestEndpoint_AtSetsReportedAt(t *testing.T) {
	useEnv(t, linuxFixtureEnv(t, fixtureDir()))
	now := bundleNow(t)
	at := now.AddDate(0, 0, -1).UTC().Format("2006-01-02T15:04:05Z")
	code, out, errOut := runAt(now, "endpoint", "--at", at)
	if code != 0 {
		t.Fatalf("exit %d, stderr %q", code, errOut)
	}
	rep, refused := schema.ParseReport([]byte(out), now)
	if len(refused) != 0 {
		t.Fatalf("refusals %+v", refused)
	}
	if rep.ReportedAt != at {
		t.Errorf("reported_at %q, want %q", rep.ReportedAt, at)
	}
}

func TestEndpoint_HelpListsCommand(t *testing.T) {
	_, out, _ := runCLI("--help")
	if !strings.Contains(out, "endpoint") {
		t.Errorf("help lacks endpoint: %q", out)
	}
}

// With --person or --person-domain the report names people, so one line on
// stderr reminds that staff may need to be told. It names the flags given and
// comes before the summary, which stays the last line.
func TestEndpoint_PersonReminder(t *testing.T) {
	useEnv(t, linuxFixtureEnv(t, fixtureDir()))
	now := bundleNow(t)
	const page = "docs/deploying-to-employees.md"
	if _, err := os.Stat(filepath.Join("..", filepath.FromSlash(page))); err != nil {
		t.Fatalf("the page the reminder links: %v", err)
	}
	link := docsFile(currentBuildInfo().Version, page)

	for _, tc := range []struct {
		args []string
		by   string // the flags the reminder names; empty for no reminder
	}{
		{[]string{"--person", "dana@corp.test"}, "--person"},
		{[]string{"--person-domain", "corp.test"}, "--person-domain"},
		{[]string{"--person", "dana@corp.test", "--person-domain", "corp.test"}, "--person and --person-domain"},
		{nil, ""},
		{[]string{"--person", " "}, ""},
		{[]string{"--person-domain", " "}, ""},
	} {
		code, out, errOut := runAt(now, append([]string{"endpoint"}, tc.args...)...)
		if code != 0 {
			t.Fatalf("%v: exit %d, stderr %q", tc.args, code, errOut)
		}
		if strings.Contains(out, "staff may need to be told") {
			t.Errorf("%v: the reminder reached stdout", tc.args)
		}
		if !strings.HasPrefix(lastLine(errOut), "endpoint: ") {
			t.Errorf("%v: last stderr line %q", tc.args, lastLine(errOut))
		}
		var reminders []string
		for line := range strings.SplitSeq(strings.TrimRight(errOut, "\n"), "\n") {
			if strings.Contains(line, "staff may need to be told") {
				reminders = append(reminders, line)
			}
		}
		if tc.by == "" {
			if len(reminders) != 0 {
				t.Errorf("%v printed the reminder: %q", tc.args, errOut)
			}
			continue
		}
		if len(reminders) != 1 {
			t.Fatalf("%v: got %d reminder lines, want 1: %q", tc.args, len(reminders), errOut)
		}
		want := "note: the report names people (" + tc.by + "), "
		if !strings.HasPrefix(reminders[0], want) || !strings.HasSuffix(reminders[0], link) {
			t.Errorf("%v: reminder %q, want one that starts %q and ends with %s", tc.args, reminders[0], want, link)
		}
	}
}
