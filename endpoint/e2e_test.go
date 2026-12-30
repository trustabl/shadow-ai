package endpoint

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/endpoint/internal/winreg"
	"github.com/trustabl/shadow-ai/schema"
)

// fixtureEnv builds an elevated Env over a fixture tree: dir holds root/,
// processes.json and, for Windows, registry.json.
func fixtureEnv(t *testing.T, osName, dir string) Env {
	t.Helper()
	env := Env{OS: osName, Root: filepath.Join(dir, "root"), Elevated: true, Hostname: "dev-0142"}
	switch osName {
	case "darwin":
		env.Current = Home{Account: "dana", Path: "/Users/dana", Person: true}
	case "windows":
		env.SystemDrive = "C:"
		env.ProgramFiles = "C:/Program Files"
		env.ProgramData = "C:/ProgramData"
		env.Current = Home{Account: "dana", Path: "C:/Users/dana", Person: true}
		data, err := os.ReadFile(filepath.Join(dir, "registry.json"))
		if err != nil {
			t.Fatal(err)
		}
		reg, err := winreg.LoadFake(data)
		if err != nil {
			t.Fatal(err)
		}
		env.Registry = reg
	default:
		env.Current = Home{Account: "dana", Path: "/home/dana", Person: true}
	}
	data, err := os.ReadFile(filepath.Join(dir, "processes.json"))
	if err != nil {
		t.Fatal(err)
	}
	var procs []Process
	if err := json.Unmarshal(data, &procs); err != nil {
		t.Fatal(err)
	}
	env.Processes = func() ([]Process, error) { return procs, nil }
	return env
}

func scanFixture(t *testing.T, env Env, person string) (*Result, Output, []byte) {
	t.Helper()
	opts := scanOpts(t, env)
	opts.PersonDomain = "corp.test"
	opts.Person = person
	res, err := Scan(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	out, err := BuildReport(res, ReportOptions{
		Tool: schema.Tool{Name: "trustabl-discover", Version: "0.0.0-dev"},
		At:   time.Now(),
		Now:  time.Now(),
	})
	if err != nil {
		t.Fatal(err)
	}
	canon, err := out.Report.Canonical()
	if err != nil {
		t.Fatal(err)
	}
	return res, out, canon
}

// partNames returns the names of the part observations of one part type.
func partNames(rep *schema.Report, partType string) []string {
	var names []string
	for _, o := range rep.Observations {
		if o.Kind == schema.KindPart && o.Attributes["part_type"] == partType {
			n, _ := o.Attributes["name"].(string)
			names = append(names, n)
		}
	}
	return names
}

func controlMechanisms(rep *schema.Report) []string {
	var out []string
	for _, o := range rep.Observations {
		if o.Kind == schema.KindControl {
			m, _ := o.Attributes["mechanism"].(string)
			out = append(out, m)
		}
	}
	return out
}

func checkFixtureReport(t *testing.T, osName string, res *Result, out Output, canon []byte) {
	t.Helper()
	rep := out.Report
	if !res.Complete {
		t.Errorf("scan not complete: %v", res.Gaps)
	}
	if len(res.Homes) != 2 {
		t.Fatalf("homes %+v", res.Homes)
	}
	for _, h := range res.Homes {
		if h.Owner.Via != "person_domain" || h.Owner.Person != strings.ToLower(h.Account)+"@corp.test" {
			t.Errorf("home %s claim %+v", h.Account, h.Owner)
		}
	}
	if len(out.Owners) != len(rep.Observations) {
		t.Fatalf("%d claims for %d observations", len(out.Owners), len(rep.Observations))
	}
	// The report parses again with no refusals.
	if _, refused := schema.ParseReport(canon, time.Now()); len(refused) != 0 {
		t.Fatalf("refusals: %+v", refused)
	}

	// Agents and leads carry their home's person.
	people := map[string]bool{}
	for i, o := range rep.Observations {
		if o.Kind != schema.KindAgent && o.Kind != schema.KindLead {
			continue
		}
		c := out.Owners[i]
		if c.Via == "person_domain" {
			if o.Person != c.Person {
				t.Errorf("observation %d person %q, claim %q", i, o.Person, c.Person)
			}
			people[o.Person] = true
		}
	}
	if !people["dana@corp.test"] || !people["lee@corp.test"] {
		t.Errorf("people %v", people)
	}

	names := map[string]bool{}
	hasExtension := false
	for _, o := range rep.Observations {
		if o.Kind == schema.KindAgent || o.Kind == schema.KindLead {
			names[o.Name] = true
			if o.Evidence["kind"] == "ide_extension" {
				hasExtension = true
			}
		}
	}
	if !names["Claude Code"] || !names["Codex"] && osName == "darwin" {
		t.Errorf("agents %v", names)
	}
	if !names["Claude desktop app"] && osName != "linux" {
		t.Errorf("lead missing: %v", names)
	}
	if !hasExtension {
		t.Error("no ide_extension observation")
	}

	for part, want := range map[string]string{"skill": "review", "subagent": "triage", "plugin": "lint"} {
		if !slices.Contains(partNames(rep, part), want) {
			t.Errorf("part %s %q missing: %v", part, want, partNames(rep, part))
		}
	}
	for _, pt := range []string{"settings", "hook"} {
		if len(partNames(rep, pt)) == 0 {
			t.Errorf("no %s part", pt)
		}
	}
	mechs := controlMechanisms(rep)
	if !slices.Contains(mechs, "hooks") || !slices.Contains(mechs, "vendor-policy") {
		t.Errorf("controls %v", mechs)
	}
	var codexFlags bool
	for _, o := range rep.Observations {
		if o.Kind == schema.KindPart && o.Attributes["client"] == "codex" {
			codexFlags = true
		}
	}
	if !codexFlags {
		t.Error("no codex settings part")
	}

	for _, gone := range []string{"libfoo", "left-pad", "Contoso", "Notes", "bash", "explorer"} {
		if bytes.Contains(canon, []byte(gone)) {
			t.Errorf("%q reached the report", gone)
		}
	}
	if bytes.Contains(canon, []byte(planted)) {
		t.Error("a planted value reached the report")
	}

	// MCP servers: package and host only.
	byName := map[string]MCPUse{}
	for _, u := range res.MCP {
		byName[u.Server.Name] = u
	}
	if byName["github"].Server.Package != "@modelcontextprotocol/server-github" ||
		byName["docs"].Server.Host != "mcp.acme.test" || byName["wiki"].Server.Host != "wiki.acme.test" {
		t.Errorf("mcp %+v", byName)
	}
	if strings.Contains(strings.ReplaceAll(strings.TrimSpace(formatMCP(res.MCP)), `"`, ""), planted) {
		t.Error("a planted value reached the MCP list")
	}

	var covered []string
	if rep.NotCovered != nil {
		covered = *rep.NotCovered
	}
	for _, code := range LaterGaps(osName) {
		if !slices.Contains(covered, code) {
			t.Errorf("not_covered lacks %q: %v", code, covered)
		}
	}
	if osName == "windows" && !slices.Contains(covered, GapUnloadedProfile) {
		t.Errorf("not_covered lacks %q: %v", GapUnloadedProfile, covered)
	}
}

// checkApps holds that the report has an installed app with each product name,
// app name and version.
func checkApps(t *testing.T, out Output, want ...string) {
	t.Helper()
	var got []string
	for _, o := range out.Report.Observations {
		if o.Evidence["kind"] == "installed_app" {
			version, _ := o.Evidence["version"].(string)
			got = append(got, fmt.Sprintf("%s %s %s", o.Name, o.Evidence["app"], version))
		}
	}
	for _, w := range want {
		if !slices.Contains(got, w) {
			t.Errorf("no app %q: %q", w, got)
		}
	}
}

// checkClientParts holds that the report has the parts of the clients dana has
// files of, on every system, and the controls the machine's policy gives.
func checkClientParts(t *testing.T, osName string, res *Result, out Output) {
	t.Helper()
	got := map[string]bool{}
	marked := map[string]bool{}
	for _, o := range out.Report.Observations {
		if o.Kind != schema.KindPart {
			continue
		}
		a := o.Attributes
		name := fmt.Sprintf("%v %v %v %v", a["client"], a["part_type"], a["scope"], a["name"])
		got[name] = true
		// Windows has two managed sources of Claude Code, and only the
		// registry's is in force: the hook of the other one is off.
		if a["control"] == true {
			if a["enabled"] == false {
				t.Errorf("%s: a control that is off", name)
			}
			marked[name] = true
		}
	}
	// Nothing holds Codex on the Mac: the runs over that machine need one such
	// agent.
	codexHeld := osName != "darwin"
	for name := range got {
		if strings.HasPrefix(name, "codex ") && strings.Contains(name, " managed ") && !codexHeld {
			t.Errorf("%s: no organization manages Codex here", name)
		}
	}
	wantParts := []string{
		"codex hook user PostToolUse",
		"codex skill user deploy", "codex subagent user reviewer", "codex instructions user AGENTS.md",
		"cursor hook managed beforeShellExecution", "cursor hook user afterFileEdit", "cursor settings user permissions",
		"cursor skill user release", "cursor subagent user tester", "cursor plugin user board", "cursor skill plugin triage-board",
		"gemini-cli settings managed policy shell", "gemini-cli settings user user settings", "gemini-cli hook user AfterTool",
		"gemini-cli subagent user scout", "gemini-cli instructions user GEMINI.md", "gemini-cli plugin user docs", "gemini-cli skill plugin lookup",
		"github-copilot settings managed managed settings", "github-copilot settings user user settings", "github-copilot settings user VS Code settings",
		"github-copilot hook user postToolUse", "github-copilot subagent user planner", "github-copilot instructions user go.instructions.md",
	}
	// A hook that can hold its agent back has the mark, and no other part has.
	want := map[string]bool{"claude hook managed PreToolUse": true, "cursor hook managed beforeShellExecution": true}
	mechanisms := map[string]string{"claude": "hooks", "cursor": "hooks", "gemini-cli": "vendor-policy"}
	if codexHeld {
		wantParts = append(wantParts, "codex settings managed requirements", "codex hook managed PreToolUse")
		want["codex hook managed PreToolUse"] = true
		mechanisms["codex"] = "hooks"
	}
	for _, w := range wantParts {
		if !got[w] {
			t.Errorf("no part %q", w)
		}
	}
	if !maps.Equal(marked, want) {
		t.Errorf("marked as controls: %v", marked)
	}
	for client, mech := range mechanisms {
		if !slices.ContainsFunc(res.Controls, func(c Control) bool { return c.Client == client && c.Mechanism == mech }) {
			t.Errorf("no %s control for %s: %+v", mech, client, res.Controls)
		}
	}
	for client, server := range map[string]string{"cursor": "tasks", "gemini-cli": "handbook"} {
		if !slices.Contains(serverNames(res.MCP, client), server) {
			t.Errorf("no server %q of a plugin of %s", server, client)
		}
	}
}

func formatMCP(uses []MCPUse) string {
	b, _ := json.Marshal(uses)
	return string(b)
}

func TestEndToEnd_Linux(t *testing.T) {
	env := fixtureEnv(t, "linux", filepath.Join("testdata", "linux"))
	res, out, canon := scanFixture(t, env, "")
	checkFixtureReport(t, "linux", res, out, canon)
	checkClientParts(t, "linux", res, out)
	checkApps(t, out, "Cursor cursor 3.36.19", "Claude Code claude-code 2.1.352", // rpm
		"Gemini CLI gemini-cli 0.73.0", "OpenCode ai.opencode.opencode ") // snap, Flatpak
	if out.Summary.Gaps[GapLeadNoPerson] == 0 {
		t.Errorf("the machine-wide lead should have been dropped: %v", out.Summary.Gaps)
	}

	// With --person the machine-wide lead stays, on that person.
	_, out2, _ := scanFixture(t, env, "pat@corp.test")
	found := false
	for _, o := range out2.Report.Observations {
		if o.Kind == schema.KindLead && o.Person == "pat@corp.test" {
			found = true
		}
	}
	if !found {
		t.Error("no lead on the --person address")
	}
}

func TestEndToEnd_Darwin(t *testing.T) {
	env := fixtureEnv(t, "darwin", filepath.Join("testdata", "darwin"))
	res, out, canon := scanFixture(t, env, "")
	checkFixtureReport(t, "darwin", res, out, canon)
	checkClientParts(t, "darwin", res, out)
}

func TestEndToEnd_Windows(t *testing.T) {
	env := fixtureEnv(t, "windows", filepath.Join("testdata", "windows"))
	res, out, canon := scanFixture(t, env, "")
	checkFixtureReport(t, "windows", res, out, canon)
	checkClientParts(t, "windows", res, out)
	checkApps(t, out, "Claude desktop app Claude 0.9.1", "ChatGPT desktop app OpenAI.Codex 26.1218.14179.0") // uninstall key, MSIX
	if nc := *out.Report.NotCovered; !slices.Contains(nc, "wsl.ubuntu") {
		t.Errorf("not_covered lacks the WSL distribution: %v", nc)
	}
}
