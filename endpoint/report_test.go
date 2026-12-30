package endpoint

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/endpoint/parts"
	"github.com/trustabl/shadow-ai/schema"
	"github.com/trustabl/shadow-ai/signatures"
)

var reportNow = time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)

func reportOpts() ReportOptions {
	return ReportOptions{
		At: reportNow, Now: reportNow,
		Tool: schema.Tool{Name: "trustabl-discover", Version: "0.1.0", Signatures: "2026-12-01"},
	}
}

func product(t *testing.T, id string) *signatures.Product {
	t.Helper()
	b := testBundle(t)
	for i := range b.Products {
		if b.Products[i].ID == id {
			return &b.Products[i]
		}
	}
	t.Fatalf("no product %q", id)
	return nil
}

func hex64(c string) string { return strings.Repeat(c, 64) }

func baseResult() *Result {
	return &Result{
		Machine: Machine{Name: "dev-0142", OS: "linux", OSVersion: "24.04", EvidencePath: "/etc/os-release",
			SerialKey: "device-serial:" + hex64("a"), UUIDKey: "device-uuid:" + hex64("b")},
		Complete:       true,
		PersonAccounts: 1,
		Gaps:           map[string]int{},
	}
}

func codexFinding(t *testing.T, h *Home) Finding {
	return Finding{Product: product(t, "codex"), Version: "0.40.0", Home: h,
		Evidence: schema.Evidence{"kind": "npm_package", "package": "@openai/codex", "version": "0.40.0",
			"path": "/usr/lib/node_modules/@openai/codex"}}
}

func settingsPart(h *Home) Part {
	return Part{Client: "claude", Home: h, Evidence: "~/.claude/settings.json",
		Attrs: newAttrs("claude", "settings", "user", "settings")}
}

func twoHomes(via string) []Home {
	mk := func(acct, addr string) Home {
		c := OwnerClaim{Via: via, Account: acct, Person: addr, OwnerLooked: true}
		return Home{Account: acct, Path: "/home/" + acct, Person: true, Owner: c}
	}
	switch via {
	case "person_domain":
		return []Home{mk("dana", "dana@corp.test"), mk("lee", "lee@corp.test")}
	}
	return []Home{mk("dana", "dana@corp.test"), mk("lee", "")}
}

func byName(out Output, kind, name string) []int {
	var idx []int
	for i, o := range out.Report.Observations {
		if o.Kind == kind && (name == "" || o.Name == name) {
			idx = append(idx, i)
		}
	}
	return idx
}

func TestReport_PersonRules(t *testing.T) {
	// One person account.
	res := baseResult()
	res.Person = "p@corp.test"
	res.Homes = []Home{{Account: "dana", Path: "/home/dana", Person: true,
		Owner: OwnerClaim{Via: "home_account", Account: "dana", OwnerLooked: true}}}
	res.Findings = []Finding{codexFinding(t, &res.Homes[0]), codexFinding(t, nil)}
	res.Findings[1].Evidence = schema.Evidence{"kind": "npm_package", "package": "@openai/codex", "version": "0.40.0", "path": "/opt/codex"}
	out, err := BuildReport(res, reportOpts())
	if err != nil {
		t.Fatal(err)
	}
	if got := out.Report.Observations[0].Attributes["owner"]; got != "p@corp.test" {
		t.Errorf("owner %v", got)
	}
	agents := byName(out, schema.KindAgent, "")
	if len(agents) != 2 {
		t.Fatalf("agents %d", len(agents))
	}
	for _, i := range agents {
		if p := out.Report.Observations[i].Person; p != "p@corp.test" {
			t.Errorf("person %q", p)
		}
	}

	// Two accounts, home_account claims, --person set.
	res = baseResult()
	res.PersonAccounts = 2
	res.Person = "p@corp.test"
	res.Homes = twoHomes("home_account")
	res.Findings = []Finding{codexFinding(t, &res.Homes[0]), codexFinding(t, &res.Homes[1]), codexFinding(t, nil)}
	res.Findings[1].Evidence = schema.Evidence{"kind": "npm_package", "package": "@openai/codex", "version": "0.40.0", "path": "/opt/a"}
	res.Findings[2].Evidence = schema.Evidence{"kind": "npm_package", "package": "@openai/codex", "version": "0.40.0", "path": "/opt/b"}
	out, err = BuildReport(res, reportOpts())
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := out.Report.Observations[0].Attributes["owner"]; ok {
		t.Error("device has an owner with two accounts")
	}
	got := map[string]string{}
	for i, o := range out.Report.Observations {
		if o.Kind == schema.KindAgent {
			got[out.Owners[i].Account] = o.Person
		}
	}
	if got["dana"] != "dana@corp.test" || got["lee"] != "" || got[""] != "p@corp.test" {
		t.Errorf("persons %v", got)
	}

	// Two accounts, person_domain claims, no --person.
	res = baseResult()
	res.PersonAccounts = 2
	res.Homes = twoHomes("person_domain")
	res.Findings = []Finding{codexFinding(t, &res.Homes[0]), codexFinding(t, &res.Homes[1]), codexFinding(t, nil)}
	res.Findings[1].Evidence = schema.Evidence{"kind": "npm_package", "package": "@openai/codex", "version": "0.40.0", "path": "/opt/a"}
	res.Findings[2].Evidence = schema.Evidence{"kind": "npm_package", "package": "@openai/codex", "version": "0.40.0", "path": "/opt/b"}
	out, err = BuildReport(res, reportOpts())
	if err != nil {
		t.Fatal(err)
	}
	got = map[string]string{}
	for i, o := range out.Report.Observations {
		if o.Kind == schema.KindAgent {
			got[out.Owners[i].Account] = o.Person
		}
	}
	if got["dana"] != "dana@corp.test" || got["lee"] != "lee@corp.test" || got[""] != "" {
		t.Errorf("persons %v", got)
	}

	// A lead with no person is dropped.
	res.Findings = append(res.Findings, Finding{Product: product(t, "claude-desktop"),
		Evidence: schema.Evidence{"kind": "installed_app", "app": "Claude"}})
	out, err = BuildReport(res, reportOpts())
	if err != nil {
		t.Fatal(err)
	}
	if n := len(byName(out, schema.KindLead, "")); n != 0 {
		t.Errorf("leads %d", n)
	}
	if out.Summary.Gaps[GapLeadNoPerson] != 1 {
		t.Errorf("gaps %v", out.Summary.Gaps)
	}
}

func TestReport_OwnersAligned(t *testing.T) {
	res := baseResult()
	res.PersonAccounts = 2
	res.Homes = twoHomes("home_account")
	res.Homes[1].Owner.Person = ""
	res.Findings = []Finding{codexFinding(t, &res.Homes[0])}
	res.Parts = []Part{settingsPart(&res.Homes[0]), settingsPart(&res.Homes[1])}
	res.Controls = []Control{{Client: "claude", Mechanism: "vendor-policy", Target: "process-name:claude",
		Evidence: "/etc/claude-code/managed-settings.json", Strength: 2}}
	out, err := BuildReport(res, reportOpts())
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Owners) != len(out.Report.Observations) {
		t.Fatalf("owners %d observations %d", len(out.Owners), len(out.Report.Observations))
	}
	parts := map[string]int{}
	for i, o := range out.Report.Observations {
		switch o.Kind {
		case schema.KindDevice, schema.KindControl:
			if out.Owners[i] != (OwnerClaim{}) {
				t.Errorf("%s claim %+v", o.Kind, out.Owners[i])
			}
		case schema.KindAgent:
			if out.Owners[i].Account != "dana" {
				t.Errorf("agent claim %+v", out.Owners[i])
			}
		case schema.KindPart:
			parts[out.Owners[i].Account]++
		}
	}
	if parts["dana"] != 1 || parts["lee"] != 1 {
		t.Errorf("parts by claim %v", parts)
	}
}

func TestReport_DeviceKeysEverywhere(t *testing.T) {
	res := baseResult()
	res.Homes = []Home{{Account: "dana", Path: "/home/dana", Person: true}}
	res.Findings = []Finding{codexFinding(t, &res.Homes[0])}
	res.Parts = []Part{settingsPart(&res.Homes[0])}
	res.Controls = []Control{{Client: "claude", Mechanism: "vendor-policy", Target: "process-name:claude",
		Evidence: "/etc/claude-code/managed-settings.json", Strength: 2}}
	out, err := BuildReport(res, reportOpts())
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Report.Observations) != 4 {
		t.Fatalf("observations %d", len(out.Report.Observations))
	}
	for _, o := range out.Report.Observations {
		have := strings.Join(o.Keys, " ")
		for _, k := range []string{"device-name:dev-0142", "device-serial:" + hex64("a"), "device-uuid:" + hex64("b")} {
			if !strings.Contains(have, k) {
				t.Errorf("%s lacks %s: %v", o.Kind, k, o.Keys)
			}
		}
		if o.Kind == schema.KindAgent && !strings.Contains(have, "process-name:codex") {
			t.Errorf("agent keys %v", o.Keys)
		}
	}
}

func TestReport_Tested(t *testing.T) {
	res := baseResult()
	res.Homes = []Home{{Account: "dana", Path: "/home/dana", Person: true}}
	for opt, want := range map[string]string{"": "untested", "untested": "untested", "live": "live", "LIVE": "untested"} {
		o := reportOpts()
		o.Tested = opt
		out, err := BuildReport(res, o)
		if err != nil {
			t.Fatal(err)
		}
		if got := out.Report.Sources[0].Tested; got != want {
			t.Errorf("option %q: tested %q, want %q", opt, got, want)
		}
	}
}

func TestReport_ValidAgainstSchema(t *testing.T) {
	res := baseResult()
	res.Homes = []Home{{Account: "dana", Path: "/home/dana", Person: true}}
	res.Findings = []Finding{codexFinding(t, &res.Homes[0])}
	res.Parts = []Part{settingsPart(&res.Homes[0])}
	res.Controls = []Control{{Client: "claude", Mechanism: "vendor-policy", Target: "process-name:claude",
		Evidence: "/etc/claude-code/managed-settings.json", Strength: 2}}
	out, err := BuildReport(res, reportOpts())
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(out.Report)
	if err != nil {
		t.Fatal(err)
	}
	rep, refusals := schema.ParseReport(raw, reportNow)
	if len(refusals) != 0 {
		t.Fatalf("refusals %+v", refusals)
	}
	if rep.Sources[0].Status != "used" {
		t.Errorf("status %q", rep.Sources[0].Status)
	}
	if got := strings.Join(rep.Sources[0].Roles, ","); got != "control,found" {
		t.Errorf("roles %s", got)
	}
	nc := strings.Join(*rep.NotCovered, ",")
	if !strings.Contains(nc, "jetbrains_bundled") || !strings.Contains(nc, "parts.cursor-run-mode") {
		t.Errorf("not_covered %s", nc)
	}
	// A clean build names no count it never made.
	if strings.Contains(nc, GapLabel) || strings.Contains(nc, GapInvalid) {
		t.Errorf("not_covered names an empty count: %s", nc)
	}
	for code, n := range out.Summary.Gaps {
		if n == 0 {
			t.Errorf("summary holds %s=0", code)
		}
	}
	if out.Report.Observations[0].Kind != schema.KindDevice {
		t.Errorf("first is %s", out.Report.Observations[0].Kind)
	}
}

func TestReport_Partial(t *testing.T) {
	res := baseResult()
	res.Complete = false
	res.Gaps = map[string]int{"scan_deadline": 1}
	out, err := BuildReport(res, reportOpts())
	if err != nil {
		t.Fatal(err)
	}
	if out.Report.Sources[0].Status != "partial" || out.Summary.Complete {
		t.Errorf("status %q complete %v", out.Report.Sources[0].Status, out.Summary.Complete)
	}
}

func TestReport_ServerManagedPolicy(t *testing.T) {
	res := baseResult()
	res.Findings = []Finding{{Product: product(t, "claude"),
		Evidence: schema.Evidence{"kind": "npm_package", "package": "x", "path": "/opt/x"}}}
	res.Setups = []Setup{{Client: "claude", Claude: &parts.Effective{PolicyNotVisible: true}}}
	out, err := BuildReport(res, reportOpts())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(out.Summary.Static, ","), GapServerPolicy) {
		t.Errorf("static %v", out.Summary.Static)
	}
	res.Setups = []Setup{{Client: "claude", NoLocalPolicy: true}}
	if out, _ = BuildReport(res, reportOpts()); !strings.Contains(strings.Join(out.Summary.Static, ","), GapServerPolicy) {
		t.Errorf("static %v", out.Summary.Static)
	}
	res.Findings = nil
	out, _ = BuildReport(res, reportOpts())
	if strings.Contains(strings.Join(out.Summary.Static, ","), GapServerPolicy) {
		t.Errorf("named without the client: %v", out.Summary.Static)
	}
}

func TestReport_Cap(t *testing.T) {
	res := baseResult()
	for i := 0; i < 1200; i++ {
		res.Parts = append(res.Parts, Part{Client: "claude", Evidence: "~/.claude/plugins/installed_plugins.json",
			Attrs: newAttrs("claude", "skill", "skill", fmt.Sprintf("skill-%04d", i))})
	}
	out, err := BuildReport(res, reportOpts())
	if err != nil {
		t.Fatal(err)
	}
	if n := len(out.Report.Observations); n != schema.MaxObservations {
		t.Fatalf("observations %d", n)
	}
	if out.Report.Observations[0].Kind != schema.KindDevice {
		t.Errorf("first is %s", out.Report.Observations[0].Kind)
	}
	if out.Summary.Gaps[schema.GapSkippedCap] != 201 {
		t.Errorf("gaps %v", out.Summary.Gaps)
	}
	if out.Summary.Complete {
		t.Error("a report that dropped observations is not complete")
	}
	if st := out.Report.Sources[0].Status; st != "partial" {
		t.Errorf("source status %q", st)
	}
}

func TestReport_DuplicatesOnce(t *testing.T) {
	res := baseResult()
	f := codexFinding(t, nil)
	res.Findings = []Finding{f, f}
	out, err := BuildReport(res, reportOpts())
	if err != nil {
		t.Fatal(err)
	}
	if n := len(byName(out, schema.KindAgent, "")); n != 1 {
		t.Errorf("agents %d", n)
	}
}

func TestSummaryLine(t *testing.T) {
	s := Summary{Observations: 12, Homes: 2, OtherAccounts: 1,
		Gaps:   map[string]int{"read_denied.config": 2, "skipped_link": 1},
		Static: []string{"jetbrains_bundled", "wsl"}}
	want := "endpoint: 12 observations, 2 homes read, 1 other account not read; not covered: jetbrains_bundled, read_denied.config=2, skipped_link=1, wsl"
	if got := s.Line(); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}
