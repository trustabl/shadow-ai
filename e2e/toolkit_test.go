package e2e

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/trustabl/shadow-ai/endpoint"
	"github.com/trustabl/shadow-ai/risk"
	"github.com/trustabl/shadow-ai/schema"
)

// governed is a repo of four projects and a machine. A policy toolkit blocks in
// refunds and only warns in orders. In search it is installed and not used, and
// mail does not have it. The code of the first two names all the agent is given, a
// tool and nothing. What a variable gives the other two is not known. On the machine the managed settings turn its plugin on
// in Claude Code, and mode is what its policy there says. Each policy holds a
// secret that no output may show.
func governed(t *testing.T, mode string) org {
	t.Helper()
	b := embedded(t)
	repo := t.TempDir()
	const (
		uses  = "[project]\nname = \"x\"\ndependencies = [\"openai-agents\", \"agent-governance-toolkit\"]\n"
		call  = "from agentmesh.governance import govern\n\nsafe_send = govern(send, policy=\"policy.yaml\")\n"
		rules = "apiVersion: governance.toolkit/v1\nname: mail\ndefault_action: allow\nrules:\n" +
			"  - name: outside\n    condition: \"action.type == 'send_email'\"\n    message: PLANTEDSECRET-policy\n    action: "
	)
	files := map[string]string{
		"refunds/pyproject.toml": uses, "refunds/gov.py": call, "refunds/policy.yaml": rules + "deny\n",
		"orders/pyproject.toml": uses, "orders/gov.py": call, "orders/policy.yaml": rules + "warn\n",
		"search/pyproject.toml": uses,
		"mail/pyproject.toml":   "[project]\nname = \"mail\"\ndependencies = [\"openai-agents\"]\n",
	}
	var agents []string
	for _, a := range []struct{ name, code, args, refs string }{
		{"refunds", ", tools=[refund]", `,"tools":{"value":{"kind":"list","text":"[refund]","list":[{"kind":"name_ref","text":"refund"}]}}`,
			`"tool_refs":[{"name":"refund","external":false}]`},
		{"orders", "", "", `"tool_refs":null`},
		{"search", ", tools=[WebSearchTool()], mcp_servers=servers",
			`,"mcp_servers":{"value":{"kind":"name_ref","text":"servers"}},"tools":{"value":{"kind":"list","text":"[WebSearchTool()]","list":[{"kind":"call","text":"WebSearchTool()"}]}}`,
			`"tool_refs":null,"hosted_tool_refs":[{"class":"WebSearchTool"}]`},
		{"mail", ", tools=mail_tools", `,"tools":{"value":{"kind":"name_ref","text":"mail_tools"}}`, `"tool_refs":null,"opaque":true`},
	} {
		files[a.name+"/agent.py"] = fmt.Sprintf("from agents import Agent\n\n%s_agent = Agent(name=\"%s_agent\"%s)\n", a.name, a.name, a.code)
		agents = append(agents, fmt.Sprintf(`{"sdk":"openai_agents","class":"Agent","language":"python","file_path":"%s/agent.py","start_line":3,"end_line":3,"name":"%s_agent",`+
			`"kwargs":{"children":{"name":{"value":{"kind":"literal_string","text":"\"%s_agent\""}}%s}},%s}`, a.name, a.name, a.name, a.args, a.refs))
	}
	files[".fake-analyzer.json"] = `{"repo":"/work/governed","scan_id":"scan-0002","rules_version":"2026.12.01","findings":[],` +
		`"tools":[{"name":"refund","kind":"openai_tool","language":"python","file_path":"refunds/agent.py","start_line":1,"end_line":2,"param_names":["order_id"]}],` +
		`"skills":[],"subagents":[],"claude_settings":[],"agents":[` + strings.Join(agents, ",") + `]}`
	writeFiles(t, repo, files)
	git(t, repo, "init", "-q", "-b", "main")
	git(t, repo, "remote", "add", "origin", "https://github.com/acme/governed.git")
	git(t, repo, "add", "-A")
	commit(t, repo, "the governed repo")

	const plugin = "home/dana/.claude/plugins/cache/agent-governance-toolkit/agt-governance/5.0.0"
	machine := t.TempDir()
	writeFiles(t, machine, map[string]string{
		"etc/claude-code/managed-settings.json": `{"env":{"API_KEY":"PLANTEDSECRET-managed-env"},` +
			`"enabledPlugins":{"agt-governance@agent-governance-toolkit":true}}`,
		"home/dana/.claude/settings.json": `{}`,
		"home/dana/.claude/plugins/installed_plugins.json": `{"version":2,"plugins":{"agt-governance@agent-governance-toolkit":[` +
			`{"scope":"user","installPath":"/` + plugin + `","version":"5.0.0"}]}}`,
		plugin + "/hooks/hooks.json": `{"hooks":{` +
			`"SessionStart":[{"hooks":[{"type":"command","command":"node","args":["${CLAUDE_PLUGIN_ROOT}/hooks/session-start.mjs"]}]}],` +
			`"PreToolUse":[{"hooks":[{"type":"command","command":"node","args":["${CLAUDE_PLUGIN_ROOT}/hooks/pre-tool-use.mjs"]}]}]}}`,
		"home/dana/.claude/agt/policy.json": `{"mode":"` + mode + `","blockedToolCalls":["PLANTEDSECRET-machine-policy"]}`,
	})
	return org{
		now: bundleDay(t, b).AddDate(0, 0, 3), bundle: b,
		repos: []string{repo}, analyzer: useFakeAnalyzer(t),
		machine: &endpoint.Env{
			OS: "linux", Root: machine, Hostname: "ws-0417",
			Current:   endpoint.Home{Account: "dana", Path: "/home/dana", Person: true},
			Processes: func() ([]endpoint.Process, error) { return nil, nil },
		},
	}
}

// A policy toolkit is an agent's control where it is used: in force when it
// blocks, observed when it only logs. A package nobody uses and a policy in
// another project are none, and an agent with none reads as not checked.
func TestRun_PolicyToolkit(t *testing.T) {
	type held struct {
		strength      int
		stage, action string
	}
	inCode := map[string]held{
		"refunds_agent": {2, risk.StageConstrained, risk.ActionManageInTrustabl},
		"orders_agent":  {1, risk.StageObserved, risk.ActionMoveToConstrain},
		"search_agent":  {0, "", risk.ActionMoveToConstrain},
		"mail_agent":    {0, "", risk.ActionMoveToConstrain},
	}
	for mode, machine := range map[string]held{
		"enforce":  {2, risk.StageConstrained, risk.ActionManageInTrustabl},
		"advisory": {1, risk.StageObserved, risk.ActionMoveToConstrain},
	} {
		t.Run(mode, func(t *testing.T) {
			out := discover(t, governed(t, mode))
			if len(out.report.Agents) != 5 {
				t.Errorf("%d agents, want 5: a control makes none", len(out.report.Agents))
			}
			check := func(name string, want held) {
				t.Helper()
				a := agentNamed(t, out.report, name)
				got := held{stage: a.Stage, action: a.Action}
				if a.Control != nil {
					got.strength = a.Control.Strength
					if a.Control.Mechanism != "agt" {
						t.Errorf("%s: mechanism %q", name, a.Control.Mechanism)
					}
				}
				if got != want || slices.Contains(a.NotChecked, risk.NotCheckedStage) != (want.stage == "") {
					t.Errorf("%s: %+v, not checked %v, want %+v", name, got, a.NotChecked, want)
				}
			}
			for name, want := range inCode {
				check(name, want)
			}
			check("Claude Code", machine)

			var log struct {
				Runs []struct {
					Results []struct {
						Properties struct {
							AgentID    string   `json:"agent_id"`
							Action     string   `json:"action"`
							NotChecked []string `json:"not_checked"`
						} `json:"properties"`
					} `json:"results"`
				} `json:"runs"`
			}
			if err := json.Unmarshal(readWritten(t, out.written, ".sarif"), &log); err != nil {
				t.Fatal(err)
			}
			byID := map[string]schema.Agent{}
			for _, a := range out.report.Agents {
				byID[a.ID] = a
			}
			if n := len(log.Runs[0].Results); n != len(inCode) {
				t.Errorf("%d SARIF results, want one for each agent in code", n)
			}
			for _, r := range log.Runs[0].Results {
				want := inCode[byID[r.Properties.AgentID].Name]
				if r.Properties.Action != want.action || slices.Contains(r.Properties.NotChecked, risk.NotCheckedStage) != (want.stage == "") {
					t.Errorf("SARIF %s: %+v", byID[r.Properties.AgentID].Name, r.Properties)
				}
			}
			// A run says where a toolkit is, and never tips to install one.
			if strings.Contains(out.stdout, "Governance Toolkit") {
				t.Errorf("the summary names the toolkit:\n%s", out.stdout)
			}
			for _, ext := range []string{".json", ".sarif", ".html"} {
				if bytes.Contains(readWritten(t, out.written, ext), []byte("PLANTEDSECRET")) {
					t.Errorf("%s shows what a policy or a setting holds", ext)
				}
			}
		})
	}
}
