package e2e

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connectors/opentelemetry"
	"github.com/trustabl/shadow-ai/connectors/opentelemetry/opentelemetrytest"
	"github.com/trustabl/shadow-ai/e2e/fakeorg"
	"github.com/trustabl/shadow-ai/report"
	"github.com/trustabl/shadow-ai/report/pushtest"
	"github.com/trustabl/shadow-ai/schema"
)

// samplesVariable names the folder TestHTMLSamples writes to.
const samplesVariable = "TRUSTABL_HTML_SAMPLES"

// plantedName is a script an agent's name could carry. The page must show it
// as text.
const plantedName = `</script><script>window.planted=1</script><img src=x onerror="window.planted=2">`

// plantedOwner is an address with no place to break, wider than its column of
// the agent table. The page must keep it inside its cell.
const plantedOwner = "firstname.lastname.contractor@subsidiary.example.com"

// plantedHost is a machine name with no place to break. Paper shows it in
// full under the agent's name, so it must not widen the table.
const plantedHost = "customer_support_escalation_and_refunds_build_host"

// TestHTMLSamples writes the HTML report of these runs to the folder the
// variable names: the whole fixture org, pushed to a stand-in Console
// (full.html); this machine, a repo, one in which the Analyzer lists no agent,
// and a folder with no remote, with no tool connected (local.html);
// and a run in the Docker image that skips Okta and reads nothing
// (nothing.html), where each source says how it is set up without a keychain.
// one.html is the org again, with every tool set up and a caller who names
// one that is untested. planted.html is the whole org's report with a script
// planted in an agent's name, and an owner, a machine and risks as long as a
// cell of the agent table may have to hold.
// logs.html is a run that only read what Claude Code logs of itself on two Macs.
// controls.html and observed.html are a repo and a machine with a policy
// toolkit, which blocks on the machine in the first and only logs there in the
// second. changed.html is the third run in a row over the org: since the second, one
// agent is new, two changed and one is gone, and a source was not read, one was read
// for the first time and one for the first time since the first run. The others have
// nothing to compare with, and logs.html is told not to compare. The check in CI reads
// them. Without the variable the test is skipped.
func TestHTMLSamples(t *testing.T) {
	dir := os.Getenv(samplesVariable)
	if dir == "" {
		t.Skip(samplesVariable + " names no folder")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	b := embedded(t)
	now := bundleDay(t, b).AddDate(0, 0, 3)
	html := []string{"--format", "json,sarif,html"}
	keep := func(out outcome, name string) {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(filepath.Dir(out.written.Paths[0]), report.FileHTML))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	fake := fakeorg.Start(t, now)
	console := pushtest.New(t, pushtest.Options{
		Tokens: map[string]string{runCollector: collectorToken},
		Now:    func() time.Time { return now },
	})
	full := discover(t, org{
		now: now, bundle: b,
		jobs: fake.Jobs, endpoints: fake.Endpoints, hosts: fake.Hosts, client: fake.Client, vendors: fake.Vendors,
		machine:  machineAt(t, hostname),
		repos:    []string{copyRepo(t)},
		analyzer: useFakeAnalyzer(t),
		push:     console.URL, token: collectorToken,
		args: html,
	})
	keep(full, "full.html")

	// Both repositories start an agent from a workflow of one name.
	support, desk := copyRepo(t), unlistedRepo(t)
	for _, repo := range []string{support, desk} {
		writeFiles(t, repo, map[string]string{
			".github/workflows/review.yml": "on: pull_request\njobs:\n  review:\n    steps:\n      - uses: anthropics/claude-code-action@v1\n",
		})
	}
	// One of them is set up for two coding agents.
	writeFiles(t, support, map[string]string{
		".claude/skills/deploy/SKILL.md": "---\nname: deploy\n---\nDeploy it.\n",
		".mcp.json":                      `{"mcpServers": {"tickets": {"command": "npx"}, "docs": {"type": "http", "url": "https://mcp.corp.test"}}}`,
	})
	keep(discover(t, org{
		now: now, bundle: b,
		machine:  machineAt(t, hostname),
		repos:    []string{support, desk, t.TempDir()},
		analyzer: useFakeAnalyzer(t),
		args:     html,
	}), "local.html")

	// Five coding agents, one of them with a policy that is not in force, a sixth of
	// which only the MCP servers are read, and an app with servers.
	agents := codingAgents(t)
	agents.Root = copyTree(t, agents.Root)
	writeFiles(t, agents.Root, map[string]string{
		"home/dana/.config/goose/config.yaml":                 "extensions:\n  tickets:\n    type: stdio\n    name: tickets\n    cmd: npx\n",
		"home/dana/.config/Claude/claude_desktop_config.json": `{"mcpServers": {"crm": {"command": "crm"}, "docs": {"command": "docs"}}}`,
	})
	agents.AdminOnly = func(path string) (bool, error) { return !strings.Contains(path, "gemini-cli"), nil }
	keep(discover(t, org{now: now, bundle: b, machine: agents, args: html}), "agents.html")

	keep(discover(t, org{now: now, bundle: b, image: true, args: append([]string{"--skip", "okta"}, html...)}), "nothing.html")

	keep(discover(t, org{
		now: now, bundle: b,
		jobs: fake.Jobs, endpoints: fake.Endpoints, hosts: fake.Hosts, client: fake.Client, vendors: fake.Vendors,
		args: append([]string{"--only", "slack"}, html...),
	}), "one.html")

	logs := t.TempDir()
	writeFiles(t, logs, map[string]string{"logs.jsonl": twoMacs(now)})
	keep(discover(t, org{
		now: now, bundle: b,
		jobs: []connector.Job{{Connector: opentelemetry.New(), Settings: map[string]string{"path": logs}}},
		args: append([]string{"--only", opentelemetry.ID, "--no-compare"}, html...),
	}), "logs.html")

	since, answers := whole(t)
	since.args = html
	var third outcome
	for day, leave := range [][]string{{"slack"}, {"slack", "okta"}, {"cluster-kubernetes"}} {
		o := since.onDay(day)
		o.jobs, o.heard = allBut(answers, leave...), without("Policy checker")
		if day == 2 {
			o.heard = without("Grok", "Get weather", "https://www.googleapis.com/auth/drive.readonly")
		}
		third = discover(t, o)
	}
	keep(third, "changed.html")

	for mode, name := range map[string]string{"enforce": "controls.html", "advisory": "observed.html"} {
		o := governed(t, mode)
		o.args = html
		if name == "observed.html" {
			o.goos = "windows"
		}
		keep(discover(t, o), name)
	}

	r := full.report
	// The agent table opens with the highest scores, a page at a time, so the
	// planted values go on an agent of the first page.
	top := 0
	for i, a := range r.Agents {
		if a.Score != nil && (r.Agents[top].Score == nil || *a.Score > *r.Agents[top].Score) {
			top = i
		}
	}
	r.Agents[top].Name = plantedName
	r.Agents[top].Owner = &schema.Owner{Person: plantedOwner, Via: "codeowners", Strength: "strong"}
	r.Agents[top].Devices = []string{plantedHost}
	r.Agents[top].Risks = []schema.Risk{
		{Signal: "credential_breached", Severity: "critical", Sources: 1},
		{Signal: "finding", Severity: "critical", Sources: 12},
	}
	r.Agents[top].NotChecked = slices.DeleteFunc(r.Agents[top].NotChecked, func(what string) bool { return what == "risks" })
	// More apps than the overview names, and one that another source lists as an agent. And
	// setups in repositories that were not analyzed, which the report does not hold, two of
	// them with no name.
	page, err := report.HTML(r, report.Page{Sources: map[string]report.PageSource{"fleet": {Name: "Fleet"}}, Names: map[string]string{"cursor": "Cursor"}, Apps: []report.PageApp{
		{Name: "ChatGPT desktop app"}, {Name: "Claude Duet"}, {Name: "Claude desktop app", Listed: true}, {Name: "Grok desktop app"}, {Name: "WorkBuddy"},
		{Name: "ChatGPT desktop app", Source: "fleet", Machines: 214}, {Name: "Claude desktop app", Source: "fleet", Machines: 3, Listed: true}, {Name: "WorkBuddy", Source: "fleet", Machines: 1},
	}, Setups: []report.PageSetup{
		{Repo: "github.com/acme/desk", Client: "codex", Files: map[string]int{"settings": 1}},
		{Repo: "github.com/acme/shop", Client: "cursor", Unread: true},
		{Repo: "github.com/acme/shop", Client: "windsurf", Servers: []string{"crm", plantedHost, plantedName}, Unread: true},
	}, SetupsNoName: 2})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "planted.html"), page, 0o600); err != nil {
		t.Fatal(err)
	}
}

// twoMacs is what Claude Code logs of itself on two Macs of one name: Sam's, where a
// session ran without asking, and Kim's, where each of them asked.
func twoMacs(now time.Time) string {
	var sams strings.Builder
	for line := range strings.Lines(opentelemetrytest.Logs(now)["claude-code.jsonl"]) {
		if strings.Contains(line, "AAAAAAAA-1111") {
			sams.WriteString(line)
		}
	}
	kims := strings.NewReplacer("AAAAAAAA-1111", "CCCCCCCC-1111", "Sam@Corp.test", "kim@corp.test", "-aaaa-4aaa-", "-cccc-4ccc-",
		"bypassPermissions", "default").Replace(sams.String())
	return sams.String() + kims
}
