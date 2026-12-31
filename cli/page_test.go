package cli

import (
	"errors"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/trustabl/shadow-ai/code"
	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connectors/all"
	"github.com/trustabl/shadow-ai/connectors/ecs"
	"github.com/trustabl/shadow-ai/detect"
	"github.com/trustabl/shadow-ai/detect/detecttest"
	"github.com/trustabl/shadow-ai/report"
	"github.com/trustabl/shadow-ai/repos"
	discover "github.com/trustabl/shadow-ai/run"
	"github.com/trustabl/shadow-ai/schema"
	"github.com/trustabl/shadow-ai/signatures"
)

// The page names where a source's credential goes, but never a local path.
func TestWhereOf(t *testing.T) {
	info := connector.Info{Spec: connector.Spec{AddressSettings: []string{"host", "tenant", "token_file", "region", "url"}}}
	got := whereOf(info, map[string]string{
		"host":       "https://acme.my.salesforce.com/services",
		"tenant":     "corp.test",
		"token_file": `D:\keys\token`,
		"region":     "us-east-1",
		"url":        "https://acme.my.salesforce.com",
	})
	if want := "acme.my.salesforce.com, corp.test, us-east-1"; got != want {
		t.Errorf("whereOf = %q, want %q", got, want)
	}
	if got := whereOf(info, map[string]string{"token_file": "/var/run/secrets/token"}); got != "" {
		t.Errorf("a file path gave %q", got)
	}
	// A value that is not a plain name may hold a secret: a query, a user
	// name, words.
	if got := whereOf(info, map[string]string{"host": "corp.test?key=abc", "tenant": "dana@corp.test", "region": "us east 1"}); got != "" {
		t.Errorf("values that are not plain names gave %q", got)
	}
}

func TestPushHost(t *testing.T) {
	for in, want := range map[string]string{
		"https://console.corp.test/api":     "console.corp.test",
		"http://127.0.0.1:8080":             "127.0.0.1:8080",
		"https://user:pw@console.corp.test": "console.corp.test",
		"not a url":                         "",
	} {
		if got := pushHost(in); got != want {
			t.Errorf("pushHost(%q) = %q, want %q", in, got, want)
		}
	}
}

// The page names a control the way it names a hook's program: by its name, not
// its id. A mechanism the signatures do not name keeps its id.
func TestNamesOf_Mechanism(t *testing.T) {
	b, err := signatures.Embedded()
	if err != nil {
		t.Fatal(err)
	}
	control := func(mechanism string) schema.Observation {
		return schema.Observation{Kind: schema.KindControl, Attributes: schema.Attributes{"mechanism": mechanism}}
	}
	got := namesOf(&schema.Report{Observations: []schema.Observation{control("agt"), control("mcp-gateway")}}, nil, b)
	if want := map[string]string{"agt": "Microsoft Agent Governance Toolkit (AGT)"}; !maps.Equal(got, want) {
		t.Errorf("names %v, want %v", got, want)
	}
	// So is a coding agent that a repo is set up for, also when only the scan saw it.
	got = namesOf(&schema.Report{Setups: []schema.Setup{{Client: "claude"}}}, []report.PageSetup{{Client: "claude"}, {Client: "cursor"}}, b)
	if want := map[string]string{"claude": "Claude Code", "cursor": "Cursor"}; !maps.Equal(got, want) {
		t.Errorf("names %v, want %v", got, want)
	}
}

// The page gets the hook events that can stop a call for the coding agents whose
// parts the report holds, and for no other.
func TestBlockingEvents(t *testing.T) {
	b, err := signatures.Embedded()
	if err != nil {
		t.Fatal(err)
	}
	part := func(client string) schema.Observation {
		return schema.Observation{Kind: schema.KindPart, Attributes: schema.Attributes{"client": client, "part_type": "hook"}}
	}
	if got := blockingEvents(&schema.Report{Observations: []schema.Observation{part("gemini-cli")}}, b); len(got) != 0 {
		t.Errorf("events %v for a coding agent with none in the signatures", got)
	}
	got := blockingEvents(&schema.Report{Observations: []schema.Observation{part("claude"), part("claude")}}, b)
	if len(got) != 1 || !slices.Contains(got["claude"], "PreToolUse") || slices.Contains(got["claude"], "SessionStart") {
		t.Errorf("events %v", got)
	}
	if got := blockingEvents(nil, b); got != nil {
		t.Errorf("events %v without a report", got)
	}
}

// The page gives its commands for PowerShell when the command ran on Windows, unless it ran
// from Git Bash.
func TestPage_PowerShell(t *testing.T) {
	for _, c := range []struct {
		goos string
		vars map[string]string
		want any
	}{
		{"windows", nil, true},
		{"windows", map[string]string{"MSYSTEM": "MINGW64"}, nil},
		{"linux", nil, nil},
		{"darwin", nil, nil},
	} {
		dir := filepath.Join(t.TempDir(), "r")
		d := testDeps(t, registryOf(t), detecttest.Machine{GOOS: c.goos, Home: t.TempDir(), Vars: c.vars})
		if code, _, errOut := runDeps(d, "--no-endpoint", "--yes", "--out", dir); code != 5 {
			t.Fatalf("%s: exit %d: %s", c.goos, code, errOut)
		}
		if got := pageData(t, dir)["powershell"]; got != c.want {
			t.Errorf("%s with %v: powershell is %v, want %v", c.goos, c.vars, got, c.want)
		}
	}
}

// The page gets how many repositories were read, since the report names only those in which
// something was found.
func TestPage_Repos(t *testing.T) {
	empty, other := t.TempDir(), t.TempDir()
	for _, c := range []struct {
		args []string
		want any
	}{
		{nil, nil},
		{[]string{"--repo", empty}, 1.},
		{[]string{"--repo", empty, "--repo", other}, 2.},
	} {
		dir := filepath.Join(t.TempDir(), "r")
		d := testDeps(t, registryOf(t), detecttest.Machine{GOOS: "linux", Home: t.TempDir()})
		if code, _, errOut := runDeps(d, append(c.args, "--no-endpoint", "--no-analyze", "--yes", "--out", dir)...); code != 5 {
			t.Fatalf("%v: exit %d: %s", c.args, code, errOut)
		}
		if got := pageData(t, dir)["repos"]; got != c.want {
			t.Errorf("%v: repos is %v, want %v", c.args, got, c.want)
		}
	}
}

// Where the OS keychain cannot be used, as in a container, connect stores
// nothing, so the page names the variables of a source that is not set up.
func TestPage_NoKeychainNamesTheVariables(t *testing.T) {
	reg, err := all.Registry()
	if err != nil {
		t.Fatal(err)
	}
	setupOf := func(t *testing.T, keychain func() detect.Keyring) func(id string) any {
		d := testDeps(t, reg, container(nil))
		if keychain != nil {
			kr := keychain()
			d.keyring = func(bool) detect.Keyring { return kr }
		}
		dir := filepath.Join(t.TempDir(), "r")
		if code, _, errOut := runDeps(d, "--no-endpoint", "--yes", "--out", dir); code != 5 {
			t.Fatalf("exit %d: %s", code, errOut)
		}
		sources, _ := pageData(t, dir)["sources"].(map[string]any)
		return func(id string) any {
			src, ok := sources[id].(map[string]any)
			if !ok {
				t.Fatalf("the page has no source %s", id)
			}
			return src["setup"]
		}
	}

	const none = "The OS keychain cannot be used here, so set "
	without := setupOf(t, func() detect.Keyring { return detecttest.BrokenKeyring(t, errors.New("no keychain")) })
	for id, want := range map[string]any{
		"okta":          none + "TRUSTABL_OKTA_DOMAIN, TRUSTABL_OKTA_CLIENT_ID and TRUSTABL_OKTA_PRIVATE_KEY.",
		"fleet":         none + "TRUSTABL_FLEET_URL and TRUSTABL_FLEET_TOKEN.",
		"slack":         none + "TRUSTABL_SLACK_TOKEN.",
		ecs.ID:          "It reads with the AWS default credential chain: set TRUSTABL_CLOUD_ECS_REGIONS.",
		"jaeger":        "It reads with the open access of a store with no sign-in: set TRUSTABL_JAEGER_URL.",
		"github":        nil, // --org sets it up
		"a2a-cards":     nil, // takes no credential, and the page has its command
		"opentelemetry": nil,
		// Takes none either, and there is more than one way to set it up.
		"cluster-kubernetes": "Set TRUSTABL_CLUSTER_KUBERNETES_API_URL and TRUSTABL_CLUSTER_KUBERNETES_TOKEN_FILE, or TRUSTABL_CLUSTER_KUBERNETES_KUBECONFIG.",
	} {
		if got := without(id); got != want {
			t.Errorf("%s: setup %v, want %v", id, got, want)
		}
	}
	for _, info := range catalog(reg) {
		setup, _ := without(info.ID).(string)
		needs := len(info.Spec.Credentials) > 0 && info.Category != connector.CategoryCode
		if names := strings.Contains(setup, "set "+detect.VarPrefix(info.ID)); names != needs {
			t.Errorf("%s: takes a credential %v, setup %q", info.ID, needs, setup)
		}
	}

	// What is stored and locked away is no source that nobody set up.
	locked := setupOf(t, func() detect.Keyring { return detecttest.LockedKeyring("okta") })
	for id, want := range map[string]any{"okta": sentence(storedIsLocked), "slack": without("slack"), ecs.ID: without(ecs.ID)} {
		if got := locked(id); got != want {
			t.Errorf("%s with the keychain locked: setup %v, want %v", id, got, want)
		}
	}

	with := setupOf(t, nil)
	for _, info := range catalog(reg) {
		var want any
		if len(info.Spec.Ways) > 0 {
			want = without(info.ID)
		}
		if got := with(info.ID); got != want {
			t.Errorf("%s with a keychain: setup %v, want %v", info.ID, got, want)
		}
	}
}

// The page tells what a source can never see from what a run left out.
func TestPage_StandingGaps(t *testing.T) {
	info := connector.Info{ID: "x", Name: "X", Gaps: []string{"never-seen"}, SideGaps: []string{"seldom-said"}}
	src := schema.SourceEntry{ID: "x", Status: connector.StatusPartial, Gaps: []string{"left-out", "never-seen", "seldom-said"}}
	p := pageFacts{catalog: []connector.Info{info}, res: &discover.Result{Report: &schema.Report{Sources: []schema.SourceEntry{src}}}}.page()
	if got, want := p.Sources["x"].Standing, []string{"never-seen", "seldom-said"}; !slices.Equal(got, want) {
		t.Errorf("standing gaps %v, want %v", got, want)
	}
}

// The code scan's row says how many agents of test files are not listed.
func TestPage_AgentsInTests(t *testing.T) {
	for n, want := range map[int][]connector.Count{0: nil, 3: {{What: repos.CountInTests, N: 3}}} {
		res := &discover.Result{
			Code:   &code.Result{Repos: []code.RepoResult{{InTests: n}, {}}},
			Report: &schema.Report{Sources: []schema.SourceEntry{{ID: code.ConnectorID, Status: connector.StatusUsed}}},
		}
		if got := (pageFacts{res: res}).page().Sources[code.ConnectorID].Counts; !slices.Equal(got, want) {
			t.Errorf("%d left out: counts %+v, want %+v", n, got, want)
		}
	}
}

// A source that a flag left out may well be set up, so the page names the flag. It
// still says how Okta is set up here: without a keychain the page must not offer to
// store a credential, whatever the run left out.
func TestPage_NamesTheFlagThatLeftASourceOut(t *testing.T) {
	reg, err := all.Registry()
	if err != nil {
		t.Fatal(err)
	}
	const only, skip, noEndpoint = "not named with --only", "left out with --skip", "left out with --no-endpoint"
	for args, want := range map[string]map[string]string{
		"--no-endpoint":                     {endpointID: noEndpoint, code.ConnectorID: "", "okta": "", "fleet": ""},
		"--no-endpoint --only okta":         {endpointID: noEndpoint, code.ConnectorID: "", "okta": "", "fleet": only},
		"--only code":                       {endpointID: only, code.ConnectorID: "", "okta": only, "fleet": only},
		"--skip okta,endpoint,code":         {endpointID: skip, code.ConnectorID: skip, "okta": skip, "fleet": ""},
		"--no-endpoint --skip fleet,github": {endpointID: noEndpoint, "github": skip, "okta": "", "fleet": skip},
	} {
		d := testDeps(t, reg, container(nil))
		kr := detecttest.BrokenKeyring(t, errors.New("no keychain"))
		d.keyring = func(bool) detect.Keyring { return kr }
		dir := filepath.Join(t.TempDir(), "r")
		if exit, _, errOut := runDeps(d, append(strings.Fields(args), "--yes", "--out", dir)...); exit != 5 {
			t.Fatalf("%s: exit %d: %s", args, exit, errOut)
		}
		sources, _ := pageData(t, dir)["sources"].(map[string]any)
		for id, why := range want {
			src, ok := sources[id].(map[string]any)
			if !ok {
				t.Fatalf("%s: the page has no source %s", args, id)
			}
			got, _ := src["left_out"].(string)
			if got != why {
				t.Errorf("%s: %s is left out by %q, want %q", args, id, got, why)
			}
		}
		if okta, _ := sources["okta"].(map[string]any); okta["setup"] == nil {
			t.Errorf("%s: the page does not know that nothing can be stored here", args)
		}
	}
}
