package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/cli"
	"github.com/trustabl/shadow-ai/code"
	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connectors/all"
	"github.com/trustabl/shadow-ai/detect"
	"github.com/trustabl/shadow-ai/detect/detecttest"
	"github.com/trustabl/shadow-ai/endpoint"
	"github.com/trustabl/shadow-ai/report"
	"github.com/trustabl/shadow-ai/schema"
	"github.com/trustabl/shadow-ai/signatures"
)

// This file drives the discovery run through the real command: it builds the
// command line and the machine a test describes, runs cli.RunWith, and reads
// back what the command wrote and printed. Nothing here does a step of the run
// itself.
//
// The run judges what this build can judge. Privileged access and risks come
// from the code scan and the Analyzer, for agents in code, and controls from
// this machine's managed settings, for the coding agents on it. Every other
// column is "not checked", and the score says so. Touches and reach come from
// the machine's MCP configs, the code scan, OAuth grants and the records of the
// builder platforms.

// runCollector is the collector name a full run reports under.
const runCollector = "discover"

// home is this package's folder. Tests change the working folder, so every
// path to a fixture is made from here.
var home = func() string {
	wd, err := os.Getwd()
	if err != nil {
		panic(err)
	}
	return wd
}()

// org is what one run reads and where its report goes.
type org struct {
	// now is the run's start: the report's reported_at and every clock.
	now    time.Time
	bundle *signatures.Bundle
	// jobs are the connected connectors, each pointed at its fake through
	// endpoints. The command finds them the way it finds the real ones: the
	// settings and credential of each job are given as variables. A connector
	// with no job is listed as skipped.
	jobs      []connector.Job
	endpoints map[string]string
	hosts     []string
	client    connector.ClientOptions
	// vendors are the fakes that answer the checks detection makes with a
	// vendor's own host (fakeorg.Org.Vendors).
	vendors map[string]string
	// goos is the system the command runs on, as runtime.GOOS names it. Empty is
	// none of those it knows.
	goos string
	// image runs the command as the Docker image has it: the sources that read
	// AWS take no key.
	image bool
	// machine is the machine to scan, nil for none (--no-endpoint).
	machine *endpoint.Env
	// deadline, when set, is the machine scan's time limit, and machineClock
	// the clock it runs on (nil: the real one).
	deadline     time.Duration
	machineClock func() time.Time
	// repos are the local repo folders to scan (--repo), none for no code
	// scan. analyzer is the Analyzer to run on them; empty runs the code scan
	// with --no-analyze.
	repos    []string
	analyzer string
	// stateDir is kept between runs. Empty uses a new empty folder.
	stateDir string
	// out is the report folder. Empty uses a new temporary folder.
	out string
	// push is the Console address to push to, empty for no push. token is
	// the collector token.
	push, token string
	// heard, when set, is given every answer a source gives, and the run reads
	// what it returns.
	heard func(body []byte) []byte
	// keyring is the keychain, when it has to live through more than one run.
	// Nil is a new empty one.
	keyring detect.Keyring
	// args are more command line words, after the ones above.
	args []string
}

// outcome is what one run did.
type outcome struct {
	report  *schema.Report // the JSON file the run wrote, read back
	written report.Written
	stdout  string
	stderr  string
	summary string // the terminal summary: what the run printed
	exit    int
	at      time.Time // the run's clock
}

// endpointInfo and codeInfo describe the two scans as the command line lists
// them.
func endpointInfo() connector.Info {
	return connector.Info{
		ID: "endpoint", Name: "This machine",
		Roles:    []connector.Role{connector.RoleFound, connector.RoleIdentity, connector.RoleAccess, connector.RoleControl},
		Category: connector.CategoryEndpoint, Free: true, Mode: connector.ModeSnapshot,
	}
}

func codeInfo() connector.Info {
	return connector.Info{
		ID: code.ConnectorID, Name: "Code scan",
		Roles:    []connector.Role{connector.RoleFound, connector.RoleIdentity, connector.RoleAccess, connector.RoleRisk, connector.RoleControl},
		Category: connector.CategoryCode, Free: true, Mode: connector.ModeSnapshot,
	}
}

// catalog is every source this build knows, in id order.
func catalog() []connector.Info {
	infos := []connector.Info{codeInfo(), endpointInfo()}
	for _, c := range all.Connectors() {
		infos = append(infos, c.Info())
	}
	sort.Slice(infos, func(i, j int) bool { return infos[i].ID < infos[j].ID })
	return infos
}

// embedded returns the built-in signatures bundle.
func embedded(t testing.TB) *signatures.Bundle {
	t.Helper()
	b, err := signatures.Embedded()
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// bundleDay is the day the bundle's data was made.
func bundleDay(t testing.TB, b *signatures.Bundle) time.Time {
	t.Helper()
	d, err := time.Parse("2006-01-02", b.Version)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// runID is a run id made from the run's time, so the same run gives the same
// bytes.
func runID(at time.Time) string { return fmt.Sprintf("%032x", at.Unix()) }

// noSleep makes a push's retries wait for nothing.
func noSleep(ctx context.Context, _ time.Duration) error { return ctx.Err() }

// copyRepo copies the fixture repo out of this repo's work tree, so the code
// scan never reads this repo's history.
func copyRepo(t testing.TB) string {
	t.Helper()
	dir := copyTree(t, filepath.Join(home, "testdata", "repo"))
	hermeticGit(t)
	git(t, dir, "init", "-q", "-b", "main")
	git(t, dir, "remote", "add", "origin", "https://github.com/acme/support-agents.git")
	git(t, dir, "add", "-A")
	commit(t, dir, "the fixture repo")
	return dir
}

// unlistedRepo is a repo that uses an agent framework and in which the Analyzer lists no
// agent.
func unlistedRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"desk.py":             "from claude_agent_sdk import ClaudeAgentOptions, query\n",
		".fake-analyzer.json": `{"agents":null,"tools":null,"findings":null}`,
	})
	git(t, dir, "init", "-q", "-b", "main")
	git(t, dir, "remote", "add", "origin", "https://github.com/acme/desk.git")
	git(t, dir, "add", "-A")
	commit(t, dir, "the repo with no agent listed")
	return dir
}

// hermeticGit keeps git from reading this machine's own configuration, for
// the commands a test runs and the ones the command runs.
func hermeticGit(t testing.TB) {
	t.Helper()
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
}

// git runs git in dir for a test's set up and fails the test on an error. It
// returns what git printed. After a commit, git can start its own upkeep in the
// background, and its lock file comes and goes while a test reads the folder.
func git(t testing.TB, dir string, args ...string) string {
	t.Helper()
	hermeticGit(t)
	full := append([]string{"-c", "user.name=Dana", "-c", "user.email=dana@corp.test", "-c", "commit.gpgsign=false", "-c", "maintenance.auto=false"}, args...)
	cmd := exec.Command("git", full...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// commit commits what is staged, dated 2020-01-01: outside the 90 days the
// code scan reads committers from, so no committer is named in a report.
func commit(t testing.TB, dir, message string) {
	t.Helper()
	t.Setenv("GIT_AUTHOR_DATE", "2020-01-01T00:00:00Z")
	t.Setenv("GIT_COMMITTER_DATE", "2020-01-01T00:00:00Z")
	git(t, dir, "commit", "-q", "--allow-empty", "-m", message)
}

// copyTree copies the folder src into a new temporary folder.
func copyTree(t testing.TB, src string) string {
	t.Helper()
	dst := t.TempDir()
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
	return dst
}

// discover does one run over o through the command and fails the test when
// the run cannot be read back.
func discover(t testing.TB, o org) outcome {
	t.Helper()
	hermeticGit(t)
	// A run with no --repo scans the folder it is in when that is a git work
	// tree, so every run starts in an empty folder.
	t.Chdir(t.TempDir())
	at := o.now.UTC().Truncate(time.Second)
	clock := func() time.Time { return at }

	dir := o.out
	if dir == "" {
		dir = filepath.Join(t.TempDir(), report.DefaultDir)
	}
	stateDir := o.stateDir
	if stateDir == "" {
		stateDir = t.TempDir()
	}
	// No --format: the run writes the reports the command writes by
	// default, JSON, SARIF and HTML.
	args := []string{"--yes", "--out", dir, "--state-dir", stateDir}
	for _, r := range o.repos {
		args = append(args, "--repo", r)
	}
	if o.machine == nil {
		args = append(args, "--no-endpoint")
	}
	if o.analyzer == "" {
		args = append(args, "--no-analyze")
	}
	if o.push != "" {
		args = append(args, "--push", o.push)
		t.Setenv("TRUSTABL_COLLECTOR_TOKEN", o.token)
	}
	args = append(args, o.args...)

	// The jobs reach detection as variables, as an operator would set them.
	vars := map[string]string{}
	files := map[string][]byte{}
	var hosts []string
	for _, j := range o.jobs {
		id := j.Connector.Info().ID
		for k, v := range j.Settings {
			vars[detect.VarName(id, k)] = v
		}
		for k, v := range j.Credential {
			vars[detect.VarName(id, k)] = v
		}
		switch id {
		case "a2a-cards":
			hosts = o.hosts
		case "cluster-kubernetes":
			// A cluster is found on the machine, not by a variable, so the
			// machine is one that runs in a pod: its settings are then
			// replaced by the job's own.
			vars["KUBERNETES_SERVICE_HOST"], vars["KUBERNETES_SERVICE_PORT"] = "10.0.0.1", "443"
			files["/var/run/secrets/kubernetes.io/serviceaccount/token"] = []byte("x")
			files["/var/run/secrets/kubernetes.io/serviceaccount/ca.crt"] = []byte("x")
		}
	}
	client := o.client
	client.Now = clock
	if len(o.vendors) > 0 {
		client.Transport = vendorFakes{vendors: o.vendors, next: http.DefaultTransport}
	}
	if o.heard != nil {
		next := client.Transport
		if next == nil {
			next = http.DefaultTransport
		}
		client.Transport = listener{next: next, heard: o.heard}
	}
	kr := o.keyring
	if kr == nil {
		kr = detecttest.MockKeyring(t)
	}
	if o.image { // a container has none
		kr = detecttest.BrokenKeyring(t, errors.New("no keychain"))
	}
	h := cli.Hooks{
		Now:      clock,
		Registry: func() (*connector.Registry, error) { return tracedRegistry(o.image) },
		Machine:  detecttest.Machine{GOOS: o.goos, Vars: vars, Files: files}.Machine,
		Keyring:  func(bool) detect.Keyring { return kr },
		Terminal: func(io.Writer) detect.Terminal { return &detecttest.Terminal{Off: true} },
		RunID:    func() (string, error) { return runID(at), nil },
		Client:   &client, Endpoints: o.endpoints, Hosts: hosts,
		MachineDeadline: o.deadline, MachineClock: o.machineClock,
		Analyzer: o.analyzer, Sleep: noSleep,
	}
	if o.machine != nil {
		env := *o.machine
		h.Endpoint = func() (endpoint.Env, error) { return env, nil }
	}
	var stdout, stderr bytes.Buffer
	exit := cli.RunWith(args, &stdout, &stderr, h)

	out := outcome{stdout: stdout.String(), stderr: stderr.String(), summary: stdout.String(), exit: exit, at: at}
	for _, ext := range []string{".json", ".sarif", ".html"} {
		matches, _ := filepath.Glob(filepath.Join(dir, "*"+ext))
		if len(matches) != 1 {
			continue
		}
		out.written.Paths = append(out.written.Paths, matches[0])
	}
	if len(out.written.Paths) == 0 {
		t.Fatalf("the run (exit %d) wrote no report\nstderr:\n%s", exit, out.stderr)
	}
	r, refused := schema.ParseReport(readWritten(t, out.written, ".json"), at)
	if len(refused) > 0 {
		t.Fatalf("the written report does not read back: %+v", refused)
	}
	out.report = r
	return out
}

// steps is a clock that moves an hour at each reading, so a time limit set on
// it has passed by its first check, however coarse the real clock is.
func steps(from time.Time) func() time.Time {
	var mu sync.Mutex
	next := from
	return func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		now := next
		next = next.Add(time.Hour)
		return now
	}
}

// machineAt is the macOS machine of the endpoint package's fixture, under the
// host name the operating system reports: with capitals, as macOS gives it.
func machineAt(t testing.TB, hostname string) *endpoint.Env {
	t.Helper()
	return fixtureMachine(t, "darwin", hostname, "/Users/dana")
}

// fixtureMachine is one of the endpoint package's fixture machines, with the
// home of the person who uses it.
func fixtureMachine(t testing.TB, osName, hostname, person string) *endpoint.Env {
	t.Helper()
	dir := filepath.Join(home, "..", "endpoint", "testdata", osName)
	data, err := os.ReadFile(filepath.Join(dir, "processes.json"))
	if err != nil {
		t.Fatal(err)
	}
	var procs []endpoint.Process
	if err := json.Unmarshal(data, &procs); err != nil {
		t.Fatal(err)
	}
	return &endpoint.Env{
		OS: osName, Root: filepath.Join(dir, "root"), Elevated: true, Hostname: hostname,
		Current:   endpoint.Home{Account: "dana", Path: person, Person: true},
		Processes: func() ([]endpoint.Process, error) { return procs, nil },
	}
}

// infoOf finds a source in the catalog.
func infoOf(cat []connector.Info, id string) connector.Info {
	for _, info := range cat {
		if info.ID == id {
			return info
		}
	}
	return connector.Info{ID: id}
}

func hasRole(roles []connector.Role, want connector.Role) bool {
	return slices.Contains(roles, want)
}
