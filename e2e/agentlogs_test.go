package e2e

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connectors/opentelemetry"
	"github.com/trustabl/shadow-ai/connectors/opentelemetry/opentelemetrytest"
	"github.com/trustabl/shadow-ai/risk"
	"github.com/trustabl/shadow-ai/schema"
)

// checkAgentLogs: what coding agents log of themselves is tied to the people and
// the Mac that other sources know. A record from Windows or Linux names no machine
// that they know, so there the agent is its person's, and the report says that it
// can be listed twice. Their traces are of the same agents, and none of the names that
// they give their subagents and modes is an agent of its own.
func checkAgentLogs(t *testing.T, r *schema.Report) {
	t.Helper()
	const source = opentelemetry.ID
	type found struct {
		person, via string
		machines    int
		privileged  bool
	}
	got := map[string][]found{}
	var onMac *schema.Agent
	elsewhere := 0
	for i, a := range r.Agents {
		if a.AgentType != "coding_agent" {
			continue
		}
		if !slices.Contains(a.Sources, source) {
			if a.Name == "Claude Code" && a.Owner != nil && a.Owner.Person == "dana@corp.test" {
				elsewhere++
			}
			continue
		}
		f := found{machines: len(a.Devices)}
		if a.Owner != nil {
			f.person, f.via = a.Owner.Person, a.Owner.Via
		}
		p, _ := points(a, risk.FactorPrivileged)
		f.privileged = p == 20
		got[a.Name] = append(got[a.Name], f)
		if len(a.Devices) > 0 {
			onMac = &r.Agents[i]
		}
		if a.Action != risk.ActionMoveToConstrain {
			t.Errorf("%s of %q: next step %q", a.Name, f.person, a.Action)
		}
	}
	for name, want := range map[string][]found{
		"Claude Code": {{"", "", 0, true}, {"dana@corp.test", "device_owner", 0, false}, {"sam@corp.test", "device_owner", 1, true}},
		"Codex":       {{"dana@corp.test", "device_owner", 0, false}, {"lee@corp.test", "device_owner", 0, true}},
		"Gemini CLI":  {{"kim@corp.test", "device_owner", 0, true}},
		"Qwen Code":   {{"", "", 0, false}, {"lin@corp.test", "device_owner", 0, true}},
		// These send traces alone, which say nothing of who used them.
		"GitHub Copilot": {{"", "", 0, false}},
		"Goose":          {{"", "", 0, false}},
	} {
		have := got[name]
		slices.SortFunc(have, func(a, b found) int { return slices.Compare([]string{a.person}, []string{b.person}) })
		if !slices.Equal(have, want) {
			t.Errorf("%s in the log records: %+v, want %+v", name, have, want)
		}
	}
	// Fleet and 1Password list sam's Mac by the id that its records hold.
	if cursor := agentNamed(t, r, "Cursor"); onMac == nil || !slices.Equal(onMac.Devices, cursor.Devices) {
		t.Errorf("sam's Claude Code is on %+v, and sam's Cursor on %v", onMac, cursor.Devices)
	}
	for _, a := range r.Agents {
		if a.Owner == nil || a.Owner.Person != "kim@corp.test" || a.Name != "Gemini CLI" {
			continue
		}
		if got, want := a.Touches, []schema.Touch{{Kind: "mcp_server", Value: "figma"}, {Kind: "mcp_server", Value: "github"}, {Kind: "tool", Value: "run_shell_command"}}; !slices.Equal(got, want) {
			t.Errorf("kim's Gemini CLI touches %+v, want the servers in its log records and the tool in its traces", got)
		}
	}
	for _, a := range r.Agents {
		if slices.Contains([]string{"gemini-cli", "qwen-code", "goose", "copilot", "Explore", "Inline Chat", "GitHub Copilot CLI"}, a.Name) {
			t.Errorf("%s is listed as a %s from %v", a.Name, a.AgentType, a.Sources)
		}
	}
	// An agent that the company built with Claude Code is listed as one, and the
	// customers that its log records name are nowhere.
	if a := agentNamed(t, r, "refund-bot"); a.AgentType != "workload" || a.Owner != nil || a.Action != risk.ActionProposeIsolation ||
		!slices.Equal(a.Touches, []schema.Touch{{Kind: "mcp_server", Value: "orders"}, {Kind: "mcp_server", Value: "payments"}}) {
		t.Errorf("refund-bot is a %s of %+v that touches %+v, with next step %q", a.AgentType, a.Owner, a.Touches, a.Action)
	}
	// A store of traces lists them too.
	inJaeger := slices.IndexFunc(r.Agents, func(a schema.Agent) bool { return a.Name == "Goose" && slices.Equal(a.Sources, []string{"jaeger"}) })
	if inJaeger < 0 || r.Agents[inJaeger].AgentType != "coding_agent" || r.Agents[inJaeger].Action != risk.ActionMoveToConstrain {
		t.Error("the Goose whose traces Jaeger keeps is no coding agent on somebody's machine")
	}
	if elsewhere == 0 {
		t.Error("no other source lists dana's Claude Code, so this shows nothing of an agent listed twice")
	}
}

// checkNoCustomer: whom an agent that the company built worked for is in no file that
// the run wrote, and in nothing that it printed.
func checkNoCustomer(t *testing.T, out outcome) {
	t.Helper()
	said := map[string]string{"what it printed": out.stdout + out.stderr}
	for _, path := range out.written.Paths {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		said[filepath.Base(path)] = string(raw)
	}
	if len(said) < 4 {
		t.Errorf("%d files written, want three", len(said)-1)
	}
	for where, text := range said {
		if strings.Contains(text, opentelemetrytest.Customers) {
			t.Errorf("%s names a customer", where)
		}
	}
}

// On a Mac the id in the log records is the one the machine scan reads, so what a
// coding agent logs and what the scan finds of it are one agent.
func TestRun_AgentLogsOfTheScannedMac(t *testing.T) {
	b := embedded(t)
	now := bundleDay(t, b).AddDate(0, 0, 3)
	dir := t.TempDir()
	logs := strings.ReplaceAll(opentelemetrytest.Logs(now)["claude-code.jsonl"], "sam@corp.test", "dana@corp.test")
	if err := os.WriteFile(filepath.Join(dir, "logs.jsonl"), []byte(logs), 0o600); err != nil {
		t.Fatal(err)
	}
	mac := machineAt(t, hostname)
	mac.Firmware = func() (string, string, error) { return "", "AAAAAAAA-1111-4222-8333-444444444444", nil }
	out := discover(t, org{
		now: now, bundle: b, machine: mac,
		jobs: []connector.Job{{Connector: opentelemetry.New(), Settings: map[string]string{"path": dir}}},
		args: []string{"--format", "json,html"},
	})

	var here []schema.Agent
	for _, a := range out.report.Agents {
		if a.Name == "Claude Code" && len(a.Devices) > 0 {
			here = append(here, a)
		}
	}
	if len(here) != 1 || !slices.Equal(here[0].Sources, []string{"endpoint", opentelemetry.ID}) {
		t.Fatalf("Claude Code on the scanned Mac: %+v", here)
	}
	a := here[0]
	if a.Owner == nil || a.Owner.Person != "dana@corp.test" {
		t.Errorf("owner %+v", a.Owner)
	}
	var servers []string
	for _, x := range a.Touches {
		if x.Kind == "mcp_server" {
			servers = append(servers, x.Value)
		}
	}
	// The scan reads the servers in its settings. The log records also name one that
	// comes with the person's account at the vendor.
	if want := []string{"claude.ai-Gmail", "docs", "github", "wiki"}; !slices.Equal(servers, want) {
		t.Errorf("MCP servers %v, want %v", servers, want)
	}
	if a.PartsRead != nil && !*a.PartsRead {
		t.Error("the scan read its parts, and the report says that no source did")
	}
}
