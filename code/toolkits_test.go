package code

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/trustabl/shadow-ai/internal/yamlite"
	"github.com/trustabl/shadow-ai/schema"
)

const (
	agtProject = "[project]\nname = \"x\"\ndependencies = [\"openai-agents\", \"agent-governance-toolkit[full]\"]\n"
	agtCall    = "from agentmesh.governance import govern\n\nsafe = govern(send, policy=\"policy.yaml\")\n"
	agtDenies  = `apiVersion: governance.toolkit/v1
name: mail
default_action: allow
rules:
  - name: no-external
    condition: "action.type == 'send_email'"
    action: deny
`
	agtWarns = `apiVersion: governance.toolkit/v1
name: mail
default_action: allow
rules:
  - name: watch
    condition: "action.type == 'send_email'"
    action: warn
  - name: keep
    condition: "action.type == 'read'"
    action: log
`
	acsManifest = "agent_control_specification_version: \"1.0\"\npolicies:\n  main:\n    type: rego\n"
)

// controlsOf writes a repo and returns the controls of the agent in one file.
func controlsOf(t *testing.T, agent string, files map[string]string) []Control {
	t.Helper()
	if _, ok := files[agent]; !ok {
		files[agent] = "x = 1\n"
	}
	f, err := find(context.Background(), writeRepo(t, files), embeddedBundle(t), DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	return f.controls(agent)
}

func TestControls(t *testing.T) {
	enforced := func(p string) []Control { return []Control{{Mechanism: "agt", Enforced: true, Path: p}} }
	logged := func(p string) []Control { return []Control{{Mechanism: "agt", Path: p}} }
	const agent = "src/agents/support.py"
	for name, tc := range map[string]struct {
		files map[string]string
		want  []Control
	}{
		"a call that blocks": {map[string]string{"pyproject.toml": agtProject, "src/gov.py": agtCall}, enforced("src/gov.py")},
		"with its policy":    {map[string]string{"src/gov.py": agtCall, "policy.yaml": agtDenies}, enforced("src/gov.py")},
		"in the agent's own file": {map[string]string{agent: "from agent_os.integrations import OpenAIKernel\nkernel = OpenAIKernel(runtime=runtime)\n"},
			enforced(agent)},
		"the first of two files": {map[string]string{"src/z.py": agtCall, "src/b.py": agtCall}, enforced("src/b.py")},

		"the package alone":         {map[string]string{"pyproject.toml": agtProject}, nil},
		"an import alone":           {map[string]string{"pyproject.toml": agtProject, "src/gov.py": "from agentmesh.governance import govern\n"}, nil},
		"a policy and no package":   {map[string]string{"policy.yaml": agtDenies}, nil},
		"another package's govern":  {map[string]string{"src/gov.py": "from ours import govern\nsafe = govern(send)\n"}, nil},
		"another kind of policy":    {map[string]string{"pyproject.toml": agtProject, "policy.yaml": "apiVersion: v1\nkind: Policy\n"}, nil},
		"the key inside a policy":   {map[string]string{"pyproject.toml": agtProject, "policy.yaml": "spec:\n  apiVersion: governance.toolkit/v1\n"}, nil},
		"a policy that is not YAML": {map[string]string{"pyproject.toml": agtProject, "policy.yaml": "apiVersion: governance.toolkit/v1\n\tbad\n"}, nil},

		"a policy and the package": {map[string]string{"pyproject.toml": agtProject, "policies/p.yaml": agtDenies}, logged("policies/p.yaml")},
		"a policy and an import": {map[string]string{"src/gov.py": "import agentmesh\n", "policies/p.json": `{"apiVersion":"governance.toolkit/v1","rules":[]}`},
			logged("policies/p.json")},
		"a policy that only warns": {map[string]string{"src/gov.py": agtCall, "policy.yaml": agtWarns}, logged("policy.yaml")},
		"one policy of two":        {map[string]string{"src/gov.py": agtCall, "a.yaml": agtDenies, "b.yaml": agtWarns}, logged("b.yaml")},
		"a policy that adds to another": {map[string]string{"src/gov.py": agtCall, "policy.yaml": agtWarns + "extends: base.yaml\n"},
			enforced("src/gov.py")},
		"a mode that only logs": {map[string]string{"src/gov.py": "from agent_control_specification import AgentControl, EnforcementMode\n" +
			"result = await control.run_tool(name, args, mode=EnforcementMode.EVALUATE_ONLY)\n", "src/other.py": agtCall}, logged("src/gov.py")},
		"a call that only decides": {map[string]string{"src/gov.py": "from agent_os import StatelessKernel\nkernel = StatelessKernel()\n"},
			logged("src/gov.py")},
		"a manifest": {map[string]string{"pyproject.toml": agtProject, "policies/manifest.yaml": acsManifest}, logged("policies/manifest.yaml")},
		"a manifest and a call": {map[string]string{"src/gov.py": "from agent_control_specification import AgentControl\nsafe = control.protect_tool(\"send\", send)\n",
			"policies/manifest.yaml": acsManifest}, enforced("src/gov.py")},

		"a call in another project": {map[string]string{"pyproject.toml": agtProject, "billing/pyproject.toml": agtProject, "billing/gov.py": agtCall}, nil},
		"a call around the project": {map[string]string{"src/requirements.txt": "openai-agents\n", "gov.py": agtCall}, nil},
		"a policy in another project": {map[string]string{"pyproject.toml": agtProject, "billing/requirements/base.txt": "x\n",
			"billing/policy.yaml": agtDenies}, nil},
		"a package in another project": {map[string]string{"billing/pyproject.toml": agtProject, "policy.yaml": agtDenies}, nil},
		"a lax policy in another project": {map[string]string{"src/gov.py": agtCall, "billing/pyproject.toml": agtProject,
			"billing/policy.yaml": agtWarns}, enforced("src/gov.py")},
		"a call in another language": {map[string]string{"pyproject.toml": agtProject,
			"src/gov.ts": "import { AgentControl } from \"agent-control-specification\";\nconst send = control.protectTool(\"send\", sendEmail);\n"}, nil},
		"a package of another language": {map[string]string{"package.json": `{"dependencies":{"@microsoft/agent-governance-sdk":"5"}}`,
			"policy.yaml": agtDenies}, nil},

		"an example":             {map[string]string{"examples/gov.py": agtCall}, nil},
		"a test folder":          {map[string]string{"src/tests/gov.py": agtCall}, nil},
		"a test beside the code": {map[string]string{"src/test_gov.py": agtCall, "src/gov_test.py": agtCall, "src/conftest.py": agtCall}, nil},
		"a policy in the docs":   {map[string]string{"pyproject.toml": agtProject, "docs/policy.yaml": agtDenies}, nil},
		"a comment and a docstring": {map[string]string{"src/gov.py": "\"\"\"Governance.\n\n    safe = govern(send)\n\"\"\"\nfrom agentmesh.governance import govern\n" +
			"# safe = govern(send)\nx = 1  # was govern(send)\n'''govern(send)'''\n"}, nil},
		"a function of that name": {map[string]string{"src/gov.py": "import agentmesh\ndef govern(tool):\n    return tool\nasync def guard_tool(t): ...\nclass PolicyEngine(Base): ...\n"}, nil},
	} {
		if got := controlsOf(t, agent, tc.files); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: %+v, want %+v", name, got, tc.want)
		}
	}
}

func TestControls_TypeScript(t *testing.T) {
	const agent = "src/agents/review.ts"
	const imports = "import { AgentControl, EnforcementMode } from \"agent-control-specification\";\n"
	for name, tc := range map[string]struct {
		code string
		want []Control
	}{
		"blocks":     {"const send = control.protectTool(\"send\", sendEmail);\n", []Control{{Mechanism: "agt", Enforced: true, Path: "src/gov.ts"}}},
		"only logs":  {"const send = control.protectTool(\"send\", sendEmail);\nconst o = { mode: \"evaluate_only\" };\n", []Control{{Mechanism: "agt", Path: "src/gov.ts"}}},
		"a comment":  {"// control.protectTool(\"send\", sendEmail)\n/* control.protectTool(\"send\", sendEmail)\n   control.protectTool(\"x\", x) */\n", nil},
		"not a call": {"function guardLangChainTool(control, tool) { return tool; }\n", nil},
		// Two slashes inside a string start no comment.
		"after an address": {"const u = \"https://corp.test\"; const send = control.protectTool(\"send\", sendEmail);\n",
			[]Control{{Mechanism: "agt", Enforced: true, Path: "src/gov.ts"}}},
	} {
		if got := controlsOf(t, agent, map[string]string{"src/gov.ts": imports + tc.code}); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: %+v, want %+v", name, got, tc.want)
		}
	}
	if got := controlsOf(t, agent, map[string]string{"src/gov.spec.ts": imports + "control.protectTool(\"send\", sendEmail);\n"}); got != nil {
		t.Errorf("a test beside the code: %+v", got)
	}
	// An example is held by a call in its own folder only.
	files := map[string]string{"examples/mail/agent.ts": "", "examples/mail/gov.ts": imports + "control.protectTool(\"send\", sendEmail);\n", "examples/files/agent.ts": ""}
	if got := controlsOf(t, "examples/mail/agent.ts", files); len(got) != 1 || !got[0].Enforced {
		t.Errorf("an example's own call: %+v", got)
	}
	if got := controlsOf(t, "examples/files/agent.ts", files); got != nil {
		t.Errorf("another example's call: %+v", got)
	}
}

func TestProjectOf(t *testing.T) {
	s := &toolkitSigns{folders: map[string]bool{"app": true, "app/web": true, "examples": true, "examples/shop": true}}
	for rel, want := range map[string]string{
		"main.py":                         ".",
		"src/agents/a.py":                 ".",
		"app/agents/a.py":                 "app",
		"app/web/src/a.ts":                "app/web",
		"app/tests/a.py":                  "app/tests",
		"app/tests/unit/deep/a.py":        "app/tests/unit/deep",
		"examples/a.py":                   "examples",
		"examples/python/mail/a.py":       "examples/python/mail",
		"examples/shop/agents/a.py":       "examples/shop",
		"examples/shop/Docs/agents/a.py":  "examples/shop/Docs/agents",
		"application/a.py":                ".",
		"app/requirements/base.txt":       "app",
		"examples/shop/requirements.txt":  "examples/shop",
		"docs/requirements.txt":           "docs",
		"app/testsuite/helpers/policy.py": "app",
	} {
		if got := s.projectOf(rel); got != want {
			t.Errorf("%s: project %q, want %q", rel, got, want)
		}
	}
}

func TestPolicyStopsNothing(t *testing.T) {
	kit, ok := embeddedBundle(t).ToolkitForFramework("agent-governance-toolkit")
	if !ok {
		t.Fatal("no toolkit")
	}
	const head = "apiVersion: governance.toolkit/v1\n"
	for name, tc := range map[string]struct {
		body string
		want bool
	}{
		"no default denies":         {"rules: []\n", false},
		"default deny":              {"default_action: deny\n", false},
		"default allow, no rules":   {"default_action: allow\n", true},
		"default allow, empty list": {"default_action: allow\nrules: []\nextends: []\n", true},
		"a deny rule":               {"default_action: allow\nrules:\n  - action: deny\n", false},
		"a deny rule turned off":    {"default_action: allow\nrules:\n  - action: deny\n    enabled: false\n", true},
		"approval":                  {"default_action: allow\nrules:\n  - action: require_approval\n", false},
		"warn and log":              {"default_action: allow\nrules:\n  - action: warn\n  - action: log\n", true},
		"a rate limit":              {"default_action: allow\nrules:\n  - action: allow\n    limit: 10/hour\n", false},
		"a rule with no action":     {"default_action: allow\nrules:\n  - name: x\n", false},
		"an unknown action":         {"default_action: allow\nrules:\n  - action: block\n", false},
		"rules of another shape":    {"default_action: allow\nrules:\n  a: warn\n", false},
		"a rule of another shape":   {"default_action: allow\nrules:\n  - deny\n", false},
		"it adds to another policy": {"default_action: allow\nextends: base.yaml\n", false},
		"it adds to two policies":   {"default_action: allow\nextends:\n  - a.yaml\n  - b.yaml\n", false},
		// In TypeScript, action is the name of what the agent does.
		"TypeScript denies": {"default_action: allow\nrules:\n  - action: allow\n    effect: deny\n", false},
		"TypeScript allows": {"default_action: allow\nrules:\n  - action: data.delete\n    ruleAction: allow\n    effect: deny\n", true},
	} {
		doc, err := yamlite.ParseDoc([]byte(head + tc.body))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := stopsNothing(&kit.Policies[0], doc.Root.(map[string]any)); got != tc.want {
			t.Errorf("%s: %v, want %v", name, got, tc.want)
		}
	}
	if stopsNothing(&kit.Policies[1], map[string]any{"agent_control_specification_version": "1.0"}) {
		t.Error("a manifest that does not say what it does reads as one that stops nothing")
	}
}

func TestCodeOnly(t *testing.T) {
	for _, tc := range []struct{ language, in, want string }{
		{"python", "a = 1 # b\nc = '# d' # e\n", "a = 1 \nc = '# d' \n"},
		{"python", "\"\"\"x\ny\"\"\"\nz = \"a\\\"#b\"\n", "\n\nz = \"a\\\"#b\"\n"},
		{"python", "f('''a''', \"b\")\n", "f(, \"b\")\n"},
		{"python", "x = \"\"\"never closed\ngovern(a)\n", "x = \n\n"},
		{"python", "it = 'open\ngovern(a)\n", "it = 'open\ngovern(a)\n"},
		{"javascript", "a(); // b\n/* c\nd */ e();\n", "a(); \n\n e();\n"},
		{"javascript", "const u = 'https://corp.test'; f(`a//b\n/*c`);\n", "const u = 'https://corp.test'; f(`a//b\n/*c`);\n"},
	} {
		if got := string(codeOnly([]byte(tc.in), tc.language)); got != tc.want {
			t.Errorf("%s %q: %q, want %q", tc.language, tc.in, got, tc.want)
		}
	}
}

// An agent of the code scan carries the control of its project into the report,
// and an agent in another language does not.
func TestBuildReport_Controls(t *testing.T) {
	repo := scanFixture(t)
	for rel, content := range map[string]string{"src/governance.py": agtCall, "policies/mail.yaml": agtDenies} {
		p := filepath.Join(repo, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	exe := fakeAnalyzer(t, map[string]string{"CODE_FAKE_STDOUT_FILE": fixtureJSONPath(t)})
	for name, tc := range map[string]struct {
		policy   string
		strength int
		mode     string
		path     string
	}{
		"enforced":  {agtDenies, 2, "enforce", "src/governance.py"},
		"logs only": {agtWarns, 1, "observe", "policies/mail.yaml"},
	} {
		if err := os.WriteFile(filepath.Join(repo, "policies", "mail.yaml"), []byte(tc.policy), 0o644); err != nil {
			t.Fatal(err)
		}
		res, err := Scan(context.Background(), scanOpts(t, exe, RepoInput{Path: repo, Local: true}))
		if err != nil {
			t.Fatal(err)
		}
		r, err := BuildReport(res, reportMeta)
		if err != nil {
			t.Fatal(err)
		}
		checkClean(t, r)
		if roles := r.Sources[0].Roles; !reflect.DeepEqual(roles, []string{"access", "control", "found", "identity", "risk"}) {
			t.Errorf("%s: roles %v", name, roles)
		}
		inPython := map[string]bool{}
		for _, o := range byKind(r, schema.KindAgent) {
			if o.Evidence["language"] == "python" {
				inPython[o.Fingerprint] = true
			}
		}
		controls := byKind(r, schema.KindControl)
		if len(controls) != 4 || len(inPython) != 4 {
			t.Fatalf("%s: %d controls for %d agents", name, len(controls), len(inPython))
		}
		for _, o := range controls {
			target, _ := o.Attributes["target"].(string)
			want := schema.Attributes{"mechanism": "agt", "strength": tc.strength, "mode": tc.mode, "target": target}
			if !inPython[target] || !reflect.DeepEqual(o.Attributes, want) || !reflect.DeepEqual(o.Keys, []string{target}) ||
				!reflect.DeepEqual(o.Evidence, schema.Evidence{"kind": "repo_file", "path": tc.path}) ||
				o.Role != schema.RoleControl || o.Confidence != 90 || o.Connector != ConnectorID || o.Source != repoKey {
				t.Errorf("%s: control %+v", name, o)
			}
			delete(inPython, target)
		}
	}
}

// Without the Analyzer there is no agent to hold, so there is no control.
func TestBuildReport_NoControlWithoutAnAgent(t *testing.T) {
	root := writeRepo(t, map[string]string{"pyproject.toml": agtProject, "src/gov.py": agtCall})
	o := scanOpts(t, "", RepoInput{Path: root, Name: "github.com/acme/agents"})
	o.NoAnalyze = true
	res, err := Scan(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	r, err := BuildReport(res, reportMeta)
	if err != nil {
		t.Fatal(err)
	}
	checkClean(t, r)
	if len(byKind(r, schema.KindLead)) != 1 || len(byKind(r, schema.KindControl)) != 0 || contains(r.Sources[0].Roles, schema.RoleControl) {
		t.Errorf("%+v", r.Observations)
	}
}

// A full report gives up a control before an agent.
func TestBuildReport_ControlsGiveWay(t *testing.T) {
	for _, tc := range []struct{ agents, wantControls int }{
		{schema.MaxObservations / 2, schema.MaxObservations / 2},
		{schema.MaxObservations - 3, 3},
		{schema.MaxObservations, 0},
	} {
		var agents []Agent
		for i := range tc.agents {
			p := fmt.Sprintf("src/a%04d.py", i)
			agents = append(agents, Agent{ID: AgentID("openai_agents", "Agent", p, "a"), SDK: "openai_agents", Class: "Agent", Path: p,
				Name: "a", StartLine: 1, Controls: []Control{{Mechanism: "agt", Enforced: true, Path: "src/gov.py"}}})
		}
		r, err := BuildReport(oneRepo(agents...), reportMeta)
		if err != nil {
			t.Fatal(err)
		}
		checkClean(t, r)
		found, controls := len(byKind(r, schema.KindAgent)), len(byKind(r, schema.KindControl))
		if found != tc.agents || controls != tc.wantControls || contains(r.Sources[0].Gaps, schema.GapSkippedCap) != (controls < tc.agents) {
			t.Errorf("%d agents: %d agents, %d controls, gaps %v", tc.agents, found, controls, r.Sources[0].Gaps)
		}
	}
}

// Arbitrary text never panics, and nothing it leaves out comes back.
func FuzzCodeOnly(f *testing.F) {
	for _, s := range []string{"a # b", "'''", "\"\"\"a\"\"\"", "/* a", "`a\\", "'a\\\n'"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		for _, language := range []string{"python", "javascript"} {
			got := codeOnly([]byte(s), language)
			if len(got) > len(s) || strings.Count(string(got), "\n") != strings.Count(s, "\n") {
				t.Fatalf("%s: %q gives %q", language, s, got)
			}
		}
	})
}
