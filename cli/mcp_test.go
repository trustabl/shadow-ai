package cli

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/detect"
	"github.com/trustabl/shadow-ai/detect/detecttest"
	"github.com/trustabl/shadow-ai/endpoint"
	"github.com/trustabl/shadow-ai/internal/lastreport"
	"github.com/trustabl/shadow-ai/report"
)

// noted is the report the state folder of d names as the newest one.
func noted(t *testing.T, d deps) string {
	t.Helper()
	dir, err := d.stateDir()
	if err != nil {
		t.Fatal(err)
	}
	file, err := lastreport.Load(dir)
	if errors.Is(err, lastreport.ErrNone) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	return file
}

func TestDiscover_NotesTheNewestReport(t *testing.T) {
	reg, m, _ := oneSource(t)
	d := testDeps(t, reg, m)
	work := t.TempDir()
	t.Chdir(work)
	if code, _, stderr := runDeps(d, "--no-endpoint", "--yes"); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	got := noted(t, d)
	if !filepath.IsAbs(got) || filepath.Base(got) != report.FileJSON || !exists(got) {
		t.Fatalf("the note names %q, want the report of this run", got)
	}

	next := filepath.Join(t.TempDir(), "next")
	if code, _, stderr := runDeps(d, "--no-endpoint", "--yes", "--out", next); code != 0 {
		t.Fatalf("second run: exit %d, stderr %q", code, stderr)
	}
	if got, want := noted(t, d), filepath.Join(next, report.FileJSON); got != want {
		t.Errorf("after a second run the note names %q, want %q", got, want)
	}
}

// The mcp command answers from a version 2 JSON report. A run that wrote none
// leaves the note on the last one that did.
func TestDiscover_NotesOnlyAReportThatCanBeAsked(t *testing.T) {
	for _, flags := range [][]string{{"--format", "html,sarif"}, {"--schema", "1"}} {
		t.Run(strings.Join(flags, " "), func(t *testing.T) {
			reg, m, _ := oneSource(t)
			d := testDeps(t, reg, m)
			args := append([]string{"--no-endpoint", "--yes", "--out", filepath.Join(t.TempDir(), "r")}, flags...)
			if code, _, stderr := runDeps(d, args...); code != 0 {
				t.Fatalf("exit %d, stderr %q", code, stderr)
			}
			if got := noted(t, d); got != "" {
				t.Errorf("the note names %q, want none", got)
			}
		})
	}
}

func TestDiscover_ANoteThatCannotBeSavedIsAWarning(t *testing.T) {
	reg, m, _ := oneSource(t)
	d := testDeps(t, reg, m)
	dir, _ := d.stateDir()
	// A folder that is not empty is in the way of the note.
	if err := os.MkdirAll(filepath.Join(dir, lastreport.FileName, "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "r")
	code, _, stderr := runDeps(d, "--no-endpoint", "--yes", "--out", out)
	if code != 0 || !exists(filepath.Join(out, report.FileJSON)) {
		t.Fatalf("exit %d, stderr %q, want a report and exit 0", code, stderr)
	}
	if !strings.Contains(stderr, "warning: the mcp command will not find this report by itself, and can still answer from an older one: ") {
		t.Errorf("stderr %q has no warning", stderr)
	}
}

// mcpClient is a coding agent that started the mcp command.
type mcpClient struct {
	t      *testing.T
	in     *io.PipeWriter
	out    *bufio.Reader
	stderr *strings.Builder // to be read after stop
	exit   chan int
}

func startMCP(t *testing.T, d deps, args ...string) *mcpClient {
	t.Helper()
	stdin, in := io.Pipe()
	out, stdout := io.Pipe()
	c := &mcpClient{t: t, in: in, out: bufio.NewReader(out), stderr: &strings.Builder{}, exit: make(chan int, 1)}
	d.stdin = stdin
	go func() {
		code := runWith(append([]string{"mcp"}, args...), stdout, c.stderr, time.Now, d)
		// A command that ended must not leave the test waiting for it.
		stdin.Close()
		stdout.Close()
		c.exit <- code
	}()
	t.Cleanup(func() { in.Close() })
	return c
}

// ask calls a tool and gives the text of its answer.
func (c *mcpClient) ask(tool, args string) (text string, failed bool) {
	c.t.Helper()
	if _, err := fmt.Fprintf(c.in, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":%q,"arguments":%s}}`+"\n", tool, args); err != nil {
		c.t.Fatal(err)
	}
	line, err := c.out.ReadBytes('\n')
	if err != nil {
		c.t.Fatalf("no answer: %v", err)
	}
	var a struct {
		Result struct {
			Content []struct{ Text string }
			IsError bool
		}
	}
	if err := json.Unmarshal(line, &a); err != nil || len(a.Result.Content) != 1 {
		c.t.Fatalf("got %s, %v", line, err)
	}
	return a.Result.Content[0].Text, a.Result.IsError
}

// names asks for the agents and gives their names.
func (c *mcpClient) names() string {
	c.t.Helper()
	text, failed := c.ask("list_report_agents", "{}")
	if failed {
		c.t.Fatalf("the tool refused: %s", text)
	}
	var a struct{ Agents []struct{ Name string } }
	if err := json.Unmarshal([]byte(text), &a); err != nil {
		c.t.Fatal(err)
	}
	var names []string
	for _, agent := range a.Agents {
		names = append(names, agent.Name)
	}
	return strings.Join(names, ",")
}

// stop closes the server's input, as a coding agent does when it ends.
func (c *mcpClient) stop() (code int, stderr string) {
	c.t.Helper()
	c.in.Close()
	code = <-c.exit
	return code, c.stderr.String()
}

// onlyReads makes every way to scan or sign in fail the test.
func onlyReads(t *testing.T, d deps) deps {
	t.Helper()
	d.machine = func() detect.Machine { t.Error("the mcp command looked at the machine"); return detect.Machine{} }
	d.keyring = func(bool) detect.Keyring { t.Error("the mcp command opened the keychain"); return nil }
	d.endpoint = func() (endpoint.Env, error) {
		t.Error("the mcp command scanned the machine")
		return endpoint.Env{}, errors.New("no")
	}
	d.sleep = nil
	d.client = &connector.ClientOptions{}
	return d
}

func TestMCP_FollowsTheNewestReport(t *testing.T) {
	reg, m, _ := oneSource(t)
	d := testDeps(t, reg, m)
	c := startMCP(t, onlyReads(t, d))

	// It starts with no report, and says what makes one.
	text, failed := c.ask("get_report_summary", "{}")
	if !failed || !strings.Contains(text, "run trustabl-discover in a terminal") {
		t.Fatalf("with no report: %q", text)
	}

	// Each run writes to a folder of its own, and the server is in neither.
	for range 2 {
		out := filepath.Join(t.TempDir(), "r")
		if code, _, stderr := runDeps(d, "--no-endpoint", "--yes", "--out", out); code != 0 {
			t.Fatalf("exit %d, stderr %q", code, stderr)
		}
		if got := c.names(); got != "Expense helper" {
			t.Errorf("after a run the agents are %q", got)
		}
		text, _ := c.ask("get_report_summary", "{}")
		if !strings.Contains(text, filepath.ToSlash(filepath.Base(filepath.Dir(out)))) {
			t.Errorf("the answer is not from %s: %s", out, text)
		}
	}
	if code, stderr := c.stop(); code != 0 || stderr != "" {
		t.Errorf("exit %d, stderr %q, want a silent end", code, stderr)
	}
}

func TestMCP_ReportFlag(t *testing.T) {
	reg, m, _ := oneSource(t)
	d := testDeps(t, reg, m)
	work := t.TempDir()
	t.Chdir(work)
	if code, _, stderr := runDeps(d, "--no-endpoint", "--yes", "--out", "r"); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	d.stateDir = func() (string, error) { t.Error("the state folder was looked up"); return "", errors.New("no") }
	c := startMCP(t, onlyReads(t, d), "--report", filepath.Join("r", report.FileJSON))
	if got := c.names(); got != "Expense helper" {
		t.Errorf("the agents are %q", got)
	}
	c.stop()

	c = startMCP(t, onlyReads(t, d), "--report", "none.json")
	if text, failed := c.ask("get_report_summary", "{}"); !failed || !strings.Contains(text, "is not there") {
		t.Errorf("a file that does not exist: %q", text)
	}
	c.stop()
}

// Only a report that this user names may be one that others can write to.
func TestMCP_AReportThatOthersCanWriteTo(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a file's mode does not say this on Windows")
	}
	reg, m, _ := oneSource(t)
	d := testDeps(t, reg, m)
	out := filepath.Join(t.TempDir(), "r")
	if code, _, stderr := runDeps(d, "--no-endpoint", "--yes", "--out", out); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	file := filepath.Join(out, report.FileJSON)
	if err := os.Chmod(file, 0o666); err != nil {
		t.Fatal(err)
	}
	c := startMCP(t, onlyReads(t, d))
	if text, failed := c.ask("get_report_summary", "{}"); !failed || !strings.Contains(text, "--report FILE") {
		t.Errorf("got %q, want a refusal and the flag that goes around it", text)
	}
	c.stop()
	c = startMCP(t, onlyReads(t, d), "--report", file)
	if got := c.names(); got != "Expense helper" {
		t.Errorf("with --report the agents are %q", got)
	}
	c.stop()
}

func TestMCP_ANoteThatCannotBeRead(t *testing.T) {
	reg, m, _ := oneSource(t)
	d := testDeps(t, reg, m)
	dir, _ := d.stateDir()
	if err := os.WriteFile(filepath.Join(dir, lastreport.FileName), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	c := startMCP(t, d)
	text, failed := c.ask("list_report_sources", "{}")
	if !failed || !strings.Contains(text, lastreport.FileName) || !strings.Contains(text, "--report FILE") {
		t.Errorf("got %q, want the file and the flag that goes around it", text)
	}
	if code, _ := c.stop(); code != 0 {
		t.Errorf("exit %d", code)
	}
}

func TestMCP_ByHandSaysWhatItIs(t *testing.T) {
	reg, m, _ := oneSource(t)
	d := testDeps(t, reg, m)
	d.terminal = func(io.Writer) detect.Terminal { return &detecttest.Terminal{} }
	page := docsFile(currentBuildInfo().Version, "docs/mcp-server.md")
	if code, stderr := startMCP(t, d).stop(); code != 0 || !strings.Contains(stderr, "A coding agent starts this command") || !strings.Contains(stderr, page) {
		t.Errorf("exit %d, stderr %q", code, stderr)
	}
}

func TestMCP_BadUse(t *testing.T) {
	reg, m, _ := oneSource(t)
	d := testDeps(t, reg, m)
	for _, args := range [][]string{{"mcp", planted()}, {"mcp", "--report", ""}, {"mcp", "--port", "80"}} {
		code, stdout, stderr := runDeps(d, args...)
		if code != ExitError || stdout != "" || stderr == "" || strings.Contains(stderr, planted()) {
			t.Errorf("%v: exit %d, stdout %q, stderr %q", args, code, stdout, stderr)
		}
	}
}

// A person copies the lines of the docs page, and learns from it what to ask.
func TestMCP_DocsPage(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "docs", "mcp-server.md"))
	if err != nil {
		t.Fatal(err)
	}
	page := strings.ReplaceAll(string(raw), "\r\n", "\n")

	reg, m, _ := oneSource(t)
	d := testDeps(t, reg, m)
	d.stdin = strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}` + "\n")
	code, stdout, stderr := runDeps(d, "mcp")
	var list struct {
		Result struct {
			Tools []struct {
				Name        string
				InputSchema struct{ Properties map[string]any }
			}
		}
	}
	if err := json.Unmarshal([]byte(stdout), &list); err != nil || code != 0 || len(list.Result.Tools) == 0 {
		t.Fatalf("exit %d, stdout %q, stderr %q, %v", code, stdout, stderr, err)
	}
	for _, tool := range list.Result.Tools {
		_, row, found := strings.Cut(page, "\n| `"+tool.Name+"` |")
		if row, _, _ = strings.Cut(row, "\n"); !found {
			t.Errorf("the page has no row for %s", tool.Name)
		}
		for name := range tool.InputSchema.Properties {
			if !strings.Contains(row, "`"+name+"`") {
				t.Errorf("the row of %s does not name %s", tool.Name, name)
			}
		}
	}
	for _, flag := range []string{"`--report FILE`", "`--state-dir DIR`"} {
		if !strings.Contains(page, flag) {
			t.Errorf("the page does not name %s", flag)
		}
	}

	blocks := map[string][]string{}
	for i, part := range strings.Split(page, "\n```") {
		if language, text, ok := strings.Cut(part, "\n"); ok && i%2 == 1 {
			blocks[language] = append(blocks[language], text)
		}
	}
	if want := []string{
		"claude mcp add --transport stdio --scope user trustablDiscover -- trustabl-discover mcp",
		"codex mcp add trustablDiscover -- trustabl-discover mcp",
	}; !slices.Equal(blocks["sh"], want) {
		t.Errorf("the commands are %q, want %q", blocks["sh"], want)
	}
	if want := []string{"[mcp_servers.trustablDiscover]\ncommand = \"trustabl-discover\"\nargs = [\"mcp\"]"}; !slices.Equal(blocks["toml"], want) {
		t.Errorf("the TOML is %q, want %q", blocks["toml"], want)
	}
	if len(blocks["json"]) != 2 {
		t.Errorf("%d JSON blocks, want one for Cursor and one for VS Code", len(blocks["json"]))
	}
	for _, block := range blocks["json"] {
		var file struct {
			Servers map[string]struct {
				Type, Command string
				Args          []string
			} `json:"mcpServers"`
		}
		err := json.Unmarshal([]byte(block), &file)
		if s := file.Servers["trustablDiscover"]; err != nil || s.Type != "stdio" || s.Command != "trustabl-discover" || !slices.Equal(s.Args, []string{"mcp"}) {
			t.Errorf("this does not start the server: %v\n%s", err, block)
		}
	}
}
