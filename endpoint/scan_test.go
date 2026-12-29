package endpoint

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/schema"
)

func scanOpts(t *testing.T, env Env) Options {
	t.Helper()
	return Options{Bundle: testBundle(t), Env: env}
}

func hasFinding(fs []Finding, id string) bool {
	for _, f := range fs {
		if f.Product != nil && f.Product.ID == id {
			return true
		}
	}
	return false
}

func TestScan_LinuxTree(t *testing.T) {
	env, root := testEnv(t, "linux")
	writeTree(t, root, map[string]string{
		"usr/lib/node_modules/@openai/codex/package.json": `{"version":"0.40.0"}`,
		"etc/claude-code/managed-settings.json":           `{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"cupcake eval"}]}]},"permissions":{"deny":["WebFetch"]}}`,
		"home/dana/.gitconfig":                            "[user]\n\temail = dana@corp.test\n",
	})
	env.Processes = func() ([]Process, error) {
		return []Process{{Name: "claude", Path: "/home/dana/.local/share/claude/versions/1.2.3"}}, nil
	}
	res, err := Scan(context.Background(), scanOpts(t, env))
	if err != nil {
		t.Fatal(err)
	}
	if !res.Complete {
		t.Errorf("not complete: %v", res.Gaps)
	}
	if !hasFinding(res.Findings, "codex") || !hasFinding(res.Findings, "claude") {
		t.Errorf("findings %+v", res.Findings)
	}
	if len(res.Controls) == 0 {
		t.Errorf("no controls")
	}
	if len(res.Homes) != 1 {
		t.Fatalf("homes %+v", res.Homes)
	}
	want := OwnerClaim{Via: "home_account", Account: "dana", Person: "dana@corp.test", OwnerLooked: true}
	if res.Homes[0].Owner != want {
		t.Errorf("owner %+v", res.Homes[0].Owner)
	}
	if res.Machine.Name != "dev-0142" {
		t.Errorf("machine %q", res.Machine.Name)
	}
}

func TestScan_NoReadableHome(t *testing.T) {
	env, _ := testEnv(t, "linux")
	env.Elevated = false
	env.Current = Home{Account: "dana", Path: "/home/missing", Person: true}
	_, err := Scan(context.Background(), scanOpts(t, env))
	if !errors.Is(err, ErrNoReadableHome) {
		t.Fatalf("err %v", err)
	}
}

func TestScan_Deadline(t *testing.T) {
	env, root := testEnv(t, "linux")
	writeTree(t, root, map[string]string{"home/dana/.codex/config.toml": "x = 1\n"})
	o := scanOpts(t, env)
	o.Deadline = time.Nanosecond
	start := time.Now()
	res, err := Scan(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	if time.Since(start) > time.Second {
		t.Errorf("took %v", time.Since(start))
	}
	if res.Gaps["scan_deadline"] != 1 || res.Complete {
		t.Errorf("gaps %v complete %v", res.Gaps, res.Complete)
	}
}

func TestScan_OtherAccounts(t *testing.T) {
	env, root := testEnv(t, "linux")
	env.Elevated = false
	writeTree(t, root, map[string]string{"home/dana/": "", "home/lee/": ""})
	res, err := Scan(context.Background(), scanOpts(t, env))
	if err != nil {
		t.Fatal(err)
	}
	if res.OtherAccounts != 1 || res.Gaps["other_accounts"] != 1 || !res.Complete {
		t.Errorf("other %d gaps %v complete %v", res.OtherAccounts, res.Gaps, res.Complete)
	}
	if len(res.Homes) != 1 || res.Homes[0].Account != "dana" {
		t.Errorf("homes %+v", res.Homes)
	}
}

func claimsByAccount(res *Result) map[string]OwnerClaim {
	m := map[string]OwnerClaim{}
	for _, h := range res.Homes {
		m[h.Account] = h.Owner
	}
	return m
}

func TestScan_OwnerClaims(t *testing.T) {
	env, root := testEnv(t, "linux")
	writeTree(t, root, map[string]string{
		"home/dana/.gitconfig":         "[user]\n\temail = dana@corp.test\n",
		"home/dana/.codex/config.toml": "model = \"x\"\n",
		"home/lee/.codex/config.toml":  "model = \"x\"\n",
	})
	run := func(o Options) *Result {
		t.Helper()
		res, err := Scan(context.Background(), o)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}

	c := claimsByAccount(run(scanOpts(t, env)))
	if c["dana"] != (OwnerClaim{Via: "home_account", Account: "dana", Person: "dana@corp.test", OwnerLooked: true}) ||
		c["lee"] != (OwnerClaim{Via: "home_account", Account: "lee", OwnerLooked: true}) {
		t.Errorf("plain %+v", c)
	}

	o := scanOpts(t, env)
	o.PersonDomain = "corp.test"
	c = claimsByAccount(run(o))
	if c["dana"].Via != "person_domain" || c["dana"].Person != "dana@corp.test" ||
		c["lee"].Via != "person_domain" || c["lee"].Person != "lee@corp.test" {
		t.Errorf("domain %+v", c)
	}

	o.Person = "p@corp.test"
	res := run(o)
	c = claimsByAccount(res)
	if res.Person != "p@corp.test" || c["dana"].Via != "person_domain" || c["lee"].Person != "lee@corp.test" {
		t.Errorf("person+domain %+v person %q", c, res.Person)
	}

	env1, root1 := testEnv(t, "linux")
	writeTree(t, root1, map[string]string{"home/dana/.gitconfig": "[user]\n\temail = dana@corp.test\n"})
	o = scanOpts(t, env1)
	o.Person, o.PersonDomain = "p@corp.test", "corp.test"
	c = claimsByAccount(run(o))
	if c["dana"].Via != "home_account" || c["dana"].Person != "dana@corp.test" {
		t.Errorf("single account %+v", c)
	}
}

// The files that say who owns a home are read before the browser and JetBrains
// readers run, so a home full of plugins cannot leave them unread.
func TestScan_OwnerBeforePlugins(t *testing.T) {
	env, root := testEnv(t, "linux")
	files := map[string]string{
		"home/dana/.gitconfig": "[user]\n\temail = dana@corp.test\n" + strings.Repeat("# note\n", 400),
	}
	for i := range 40 {
		files[fmt.Sprintf("home/dana/.local/share/JetBrains/GoLand2026.2/p%02d/lib/p.jar", i)] = pluginJar(t, "test.corp.acme", "Acme", "1")
	}
	writeTree(t, root, files)
	o := scanOpts(t, env)
	o.Limits.MaxAccountBytes = 16 << 10
	res, err := Scan(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	if res.Gaps[schema.GapSkippedCap] == 0 {
		t.Fatalf("the plugins did not use up the account's budget: %v", res.Gaps)
	}
	if c := claimsByAccount(res)["dana"]; c.Person != "dana@corp.test" || !c.OwnerLooked {
		t.Errorf("claim %+v", c)
	}
}

// A plain Windows run sees the MSIX Claude desktop that the signed-in
// account runs from Program Files, and reports it as that account's lead.
func TestScan_WindowsRunnerOwnsItsLead(t *testing.T) {
	const danaSID = "S-1-5-21-1-2-3-1001"
	env, root := testEnv(t, "windows")
	env.Elevated = false
	env.Current.SID = danaSID
	writeTree(t, root, map[string]string{"C/Users/dana/": ""})
	env.Processes = func() ([]Process, error) {
		return []Process{{Name: "Claude.exe",
			Path: "C:/Program Files/WindowsApps/Claude_1.2.3.0_x64__abc123/app/Claude.exe", SID: danaSID}}, nil
	}
	o := scanOpts(t, env)
	o.PersonDomain = "corp.test"
	res, err := Scan(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	out, err := BuildReport(res, ReportOptions{
		Tool: schema.Tool{Name: "trustabl-discover", Version: "0.0.0-dev"},
		Now:  time.Now(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if n := out.Summary.Gaps[GapLeadNoPerson]; n != 0 {
		t.Fatalf("lead_without_person = %d", n)
	}
	for _, obs := range out.Report.Observations {
		if obs.Fingerprint == "process:claude-desktop" {
			if obs.Kind != "lead" || obs.Person != "dana@corp.test" {
				t.Fatalf("lead %+v", obs)
			}
			return
		}
	}
	t.Fatal("no claude-desktop lead in the report")
}
