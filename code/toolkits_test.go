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
		"in the agent's own file": {map[string]string{agent: "from agent_os.integrations import OpenAIKernel\nkernel = OpenAIKernel(runtime=runtime)\n" +
			"assistant = kernel.wrap(assistant, client)\n"}, enforced(agent)},
		"the first of two files": {map[string]string{"src/z.py": agtCall, "src/b.py": agtCall}, enforced("src/b.py")},

		"the package alone":        {map[string]string{"pyproject.toml": agtProject}, nil},
		"an import alone":          {map[string]string{"pyproject.toml": agtProject, "src/gov.py": "from agentmesh.governance import govern\n"}, nil},
		"a policy and no package":  {map[string]string{"policy.yaml": agtDenies}, nil},
		"another package's govern": {map[string]string{"src/gov.py": "from ours import govern\nsafe = govern(send)\n"}, nil},
		"another kind of policy":   {map[string]string{"pyproject.toml": agtProject, "policy.yaml": "apiVersion: v1\nkind: Policy\n"}, nil},
		"the key inside a policy":  {map[string]string{"pyproject.toml": agtProject, "policy.yaml": "spec:\n  apiVersion: governance.toolkit/v1\n"}, nil},
		"another file that is not YAML": {map[string]string{"pyproject.toml": agtProject,
			"mail.yaml": "kind: ConfigMap\ndata:\n  policy.yaml: |\n    apiVersion: governance.toolkit/v1\n---\nkind: Service\n"}, nil},

		"a policy and the package": {map[string]string{"pyproject.toml": agtProject, "policies/p.yaml": agtDenies}, logged("policies/p.yaml")},
		"a policy and an import": {map[string]string{"src/gov.py": "import agentmesh\n", "policies/p.json": `{"apiVersion":"governance.toolkit/v1","rules":[]}`},
			logged("policies/p.json")},
		"a policy that only warns": {map[string]string{"src/gov.py": agtCall, "policy.yaml": agtWarns}, logged("policy.yaml")},
		"one policy of two":        {map[string]string{"src/gov.py": agtCall, "a.yaml": agtDenies, "b.yaml": agtWarns}, logged("b.yaml")},
		"a policy that adds to another": {map[string]string{"src/gov.py": agtCall, "policy.yaml": agtWarns + "extends: base.yaml\n"},
			enforced("src/gov.py")},
		"a mode that only logs": {map[string]string{"src/gov.py": "from agent_control_specification import AgentControl, EnforcementMode\n" +
			"result = await control.run_tool(name, args, mode=EnforcementMode.EVALUATE_ONLY)\n", "src/other.py": agtCall}, logged("src/gov.py")},
		"a mode in quotes": {map[string]string{"src/gov.py": "from agent_control_specification import AgentControl\n" +
			"result = await control.run_tool(name, args, mode=\"evaluate_only\")\n"}, logged("src/gov.py")},
		"a mode in a file with a byte order mark": {map[string]string{"src/gov.py": agtCall,
			"src/mode.py": "\ufefffrom agent_control_specification import EnforcementMode\nMODE = EnforcementMode.EVALUATE_ONLY\n"}, logged("src/mode.py")},
		"a policy that is not YAML": {map[string]string{"pyproject.toml": agtProject, "policy.yaml": "apiVersion: governance.toolkit/v1\n\tbad\n"},
			logged("policy.yaml")},
		// AGT reads one document a file. What one with two does is not known.
		"a policy of two documents": {map[string]string{"src/gov.py": agtCall, "policy.yaml": agtWarns + "---\n" + agtDenies}, logged("policy.yaml")},
		"a policy with comments in JSON": {map[string]string{"src/gov.py": agtCall,
			"policy.json": "{\n  // mail\n  \"apiVersion\": \"governance.toolkit/v1\",\n  \"default_action\": \"allow\"\n}\n"}, logged("policy.json")},
		"a call that only decides": {map[string]string{"src/gov.py": "from agent_os import StatelessKernel\nkernel = StatelessKernel()\n"},
			logged("src/gov.py")},
		// An adapter gives a verdict. The call that attaches it is what blocks.
		"an adapter that nothing attaches": {map[string]string{"src/gov.py": "from agent_os.integrations import LangChainKernel\n" +
			"kernel = LangChainKernel(runtime=runtime)\nresult = kernel.evaluate_input(context, text)\n"}, logged("src/gov.py")},
		"an adapter attached in another file": {map[string]string{
			"src/gov.py": "from agent_os.integrations import LangChainKernel\nkernel = LangChainKernel(runtime=runtime)\n",
			"src/app.py": "from agent_os.exceptions import PolicyViolationError\nagent = create_agent(model, middleware=[kernel.as_middleware()])\n",
		}, enforced("src/app.py")},
		"a denial that the code raises": {map[string]string{"src/gov.py": "from agent_os.exceptions import PolicyViolationError\n" +
			"session = HostSession(runtime)\nif not result.allowed:\n    raise result.to_policy_violation(PolicyViolationError)\n"}, enforced("src/gov.py")},
		"a manifest": {map[string]string{"pyproject.toml": agtProject, "policies/manifest.yaml": acsManifest}, logged("policies/manifest.yaml")},
		"a manifest and a call": {map[string]string{"src/gov.py": "from agent_control_specification import AgentControl\nsafe = control.protect_tool(\"send\", send)\n",
			"policies/manifest.yaml": acsManifest}, enforced("src/gov.py")},

		"a call in another project": {map[string]string{"pyproject.toml": agtProject, "billing/pyproject.toml": agtProject, "billing/gov.py": agtCall}, nil},
		"a call around the project": {map[string]string{"src/requirements.txt": "openai-agents\n", "gov.py": agtCall}, nil},
		"a policy in another project": {map[string]string{"pyproject.toml": agtProject, "billing/requirements/base.txt": "x\n",
			"billing/policy.yaml": agtDenies}, nil},
		"a call in a project with a setup file": {map[string]string{"pyproject.toml": agtProject, "billing/setup.py": "setup(name=\"x\")\n",
			"billing/gov.py": agtCall, "mail/setup.cfg": "[metadata]\n", "mail/gov.py": agtCall, "ops/environment.yml": "name: ops\n", "ops/gov.py": agtCall}, nil},
		"a package in another project": {map[string]string{"billing/pyproject.toml": agtProject, "policy.yaml": agtDenies}, nil},
		"a lax policy in another project": {map[string]string{"src/gov.py": agtCall, "billing/pyproject.toml": agtProject,
			"billing/policy.yaml": agtWarns}, enforced("src/gov.py")},
		"a call in another language": {map[string]string{"pyproject.toml": agtProject,
			"src/gov.ts": "import { AgentControl } from \"agent-control-specification\";\nconst send = control.protectTool(\"send\", sendEmail);\n"}, nil},
		"a package of another language": {map[string]string{"package.json": `{"dependencies":{"@microsoft/agent-governance-sdk":"5"}}`,
			"policy.yaml": agtDenies}, nil},

		"an example":    {map[string]string{"examples/gov.py": agtCall}, nil},
		"a test folder": {map[string]string{"src/tests/gov.py": agtCall}, nil},
		"a test beside the code": {map[string]string{"src/test_gov.py": agtCall, "src/gov_test.py": agtCall, "src/conftest.py": agtCall,
			"src/tests.py": agtCall, "src/test.py": agtCall, "src/gov_tests.py": agtCall}, nil},
		"a policy in the docs": {map[string]string{"pyproject.toml": agtProject, "docs/policy.yaml": agtDenies}, nil},
		"a comment and a docstring": {map[string]string{"src/gov.py": "\"\"\"Governance.\n\n    safe = govern(send)\n\"\"\"\nfrom agentmesh.governance import govern\n" +
			"# safe = govern(send)\nx = 1  # was govern(send)\n'''govern(send)'''\n"}, nil},
		"a call named in a message": {map[string]string{"src/gov.py": "import agentmesh\nraise RuntimeError(\"wrap it with govern(tool) first\")\n" +
			"log.warning('not done: govern(send)')\n"}, nil},
		"a call after a message":  {map[string]string{"src/gov.py": "import agentmesh\nlog.info(\"it's on\"); safe = agentmesh.govern(send)\n"}, enforced("src/gov.py")},
		"a method of that name":   {map[string]string{"src/gov.py": "import agentmesh\nself.govern(send)\nversion_control.run(cmd)\nlines = textwrap.wrap(text)\n"}, nil},
		"a function of that name": {map[string]string{"src/gov.py": "import agentmesh\ndef govern(tool):\n    return tool\nasync def guard_tool(t): ...\nclass PolicyEngine(Base): ...\n"}, nil},
	} {
		if got := controlsOf(t, agent, tc.files); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: %+v, want %+v", name, got, tc.want)
		}
	}
}

// A folder named requirements holds the lists of the project above it, or is a
// project of its own.
func TestControls_FolderNamedRequirements(t *testing.T) {
	files := map[string]string{"requirements/pyproject.toml": agtProject, "gov.py": agtCall}
	if got := controlsOf(t, "requirements/agent.py", files); got != nil {
		t.Errorf("a project named requirements: %+v", got)
	}
	files = map[string]string{"app/requirements/base.txt": "agent-governance-toolkit\n", "app/policy.yaml": agtDenies, "gov.py": agtCall}
	if got := controlsOf(t, "app/agent.py", files); len(got) != 1 || got[0].Path != "app/policy.yaml" {
		t.Errorf("a list in a folder named requirements: %+v", got)
	}
}

func TestControls_TypeScript(t *testing.T) {
	const agent = "src/agents/review.ts"
	const imports = "import { AgentControl, EnforcementMode } from \"agent-control-specification\";\n"
	for name, tc := range map[string]struct {
		code string
		want []Control
	}{
		"blocks":                           {"const send = control.protectTool(\"send\", sendEmail);\n", []Control{{Mechanism: "agt", Enforced: true, Path: "src/gov.ts"}}},
		"only logs":                        {"const send = control.protectTool(\"send\", sendEmail);\nconst o = { mode: \"evaluate_only\" };\n", []Control{{Mechanism: "agt", Path: "src/gov.ts"}}},
		"a comment":                        {"// control.protectTool(\"send\", sendEmail)\n/* control.protectTool(\"send\", sendEmail)\n   control.protectTool(\"x\", x) */\n", nil},
		"not a call":                       {"function guardLangChainTool(control, tool) { return tool; }\n", nil},
		"a message":                        {"throw new Error(\"use control.protectTool(name, fn)\");\nlog(`use control.protectTool(name, fn)`);\n", nil},
		"an adapter that nothing attaches": {"const adapter = createLangChainAdapter(control);\n", []Control{{Mechanism: "agt", Path: "src/gov.ts"}}},
		"an adapter that is attached": {"const chain = createLangChainAdapter(control).guard(runnable);\n",
			[]Control{{Mechanism: "agt", Enforced: true, Path: "src/gov.ts"}}},
		// A regular expression can hold what opens a comment or a string.
		"after an expression with a star": {"const send = control.protectTool(\"send\", url.replace(/\\/*$/, \"\"));\nconst o = { mode: \"evaluate_only\" };\n",
			[]Control{{Mechanism: "agt", Path: "src/gov.ts"}}},
		"after an expression with a backtick": {"const re = /[`/]/;\n// control.protectTool(\"send\", sendEmail)\n", nil},
		"after a division":                    {"const half = total / 2; const send = control.protectTool(\"send\", sendEmail); const third = total / 3;\n", []Control{{Mechanism: "agt", Enforced: true, Path: "src/gov.ts"}}},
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
		"app/mocks/policy.py":             "app/mocks",
		"app/web/__mocks__/policy.ts":     "app/web/__mocks__",
	} {
		if got := s.projectOf(rel); got != want {
			t.Errorf("%s: project %q, want %q", rel, got, want)
		}
	}
}

func TestIsTestFile(t *testing.T) {
	for rel, want := range map[string]bool{
		"src/test_gov.py": true, "src/gov_test.py": true, "src/gov_tests.py": true, "src/conftest.py": true, "src/tests.py": true, "src/Test.py": true,
		"src/gov.test.ts": true, "src/gov.spec.tsx": true, "src/gov-test.js": true, "src/test-gov.mjs": true,
		"src/gov.py": false, "src/latest.py": false, "src/contest.py": false, "src/testing.py": false, "src/tester.ts": false, "src/inspect.ts": false,
	} {
		if got := isTestFile(rel); got != want {
			t.Errorf("%s: %v, want %v", rel, got, want)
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

func TestReadCode(t *testing.T) {
	for _, tc := range []struct{ language, in, text, code string }{
		{"python", "a = 1 # b\nc = '# d' # e\n", "a = 1 \nc = '# d' \n", "a = 1 \nc = '' \n"},
		{"python", "\"\"\"x\ny\"\"\"\nz = \"a\\\"#b\"\n", "\n\nz = \"a\\\"#b\"\n", "\n\nz = \"\"\n"},
		{"python", "f('''a''', \"b\")\n", "f(, \"b\")\n", "f(, \"\")\n"},
		{"python", "x = \"\"\"never closed\ngovern(a)\n", "x = \n\n", "x = \n\n"},
		{"python", "it = 'open\ngovern(a)\n", "it = 'open\ngovern(a)\n", "it = ''\ngovern(a)\n"},
		{"python", "x = 'a\\\nb'; f()\n", "x = 'a\\\nb'; f()\n", "x = '\n'; f()\n"},
		{"javascript", "a(); // b\n/* c\nd */ e();\n", "a(); \n\n e();\n", "a(); \n\n e();\n"},
		{"javascript", "const u = 'https://corp.test'; f(`a//b\n/*c`);\n", "const u = 'https://corp.test'; f(`a//b\n/*c`);\n", "const u = ''; f(`\n`);\n"},
		{"javascript", "x.replace(/\\/*$/, ''); // b\n", "x.replace(/\\/*$/, ''); \n", "x.replace(//, ''); \n"},
		{"javascript", "return /[/'`]/g.test(s) // b\n", "return /[/'`]/g.test(s) \n", "return //g.test(s) \n"},
		{"javascript", "a / b; c() / 'd' // e\n", "a / b; c() / 'd' \n", "a / b; c() / '' \n"},
		{"javascript", "<b>{x}</b>; f() // e\n", "<b>{x}</b>; f() \n", "<b>{x}</b>; f() \n"},
		{"javascript", "x = /never closed\nf()\n", "x = /never closed\nf()\n", "x = /never closed\nf()\n"},
	} {
		text, code := readCode([]byte(tc.in), tc.language)
		if string(text) != tc.text || string(code) != tc.code {
			t.Errorf("%s %q:\n text %q, want %q\n code %q, want %q", tc.language, tc.in, text, tc.text, code, tc.code)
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
func FuzzReadCode(f *testing.F) {
	for _, s := range []string{"a # b", "'''", "\"\"\"a\"\"\"", "/* a", "`a\\", "'a\\\n'", "= /[/]/", "= /\\"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		for _, language := range []string{"python", "javascript"} {
			text, code := readCode([]byte(s), language)
			lines := strings.Count(s, "\n")
			if len(text) > len(s) || strings.Count(string(text), "\n") != lines || strings.Count(string(code), "\n") != lines {
				t.Fatalf("%s: %q gives %q and %q", language, s, text, code)
			}
		}
	})
}
