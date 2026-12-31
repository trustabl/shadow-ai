package cli

import (
	"bytes"
	"strings"
	"testing"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/schema"
)

// systems are the values of runtime.GOOS the endpoint scan tells apart: the
// three it has run on, and one it has not.
var systems = []string{"windows", "linux", "darwin", "freebsd"}

// useOS makes the scans read as if this program ran on goos, for the rest of
// the test. The tests start on Linux (see TestMain), so no expected output
// depends on the system that runs them.
func useOS(t *testing.T, goos string) {
	t.Helper()
	old := hostOS
	hostOS = goos
	t.Cleanup(func() { hostOS = old })
}

// eachSystem runs fn once for each of systems, as a subtest of its own.
func eachSystem(t *testing.T, fn func(t *testing.T, goos string)) {
	t.Helper()
	for _, goos := range systems {
		t.Run(goos, func(t *testing.T) {
			useOS(t, goos)
			fn(t, goos)
		})
	}
}

func TestCatalog_ScansPassCheckInfo(t *testing.T) {
	eachSystem(t, func(t *testing.T, _ string) {
		for _, info := range []connector.Info{codeScanInfo(), endpointScanInfo()} {
			if err := connector.CheckInfo(info); err != nil {
				t.Errorf("%s: %v", info.ID, err)
			}
		}
	})
}

// The code scan has run over real repos, on every system.
func TestCatalog_CodeScanIsLive(t *testing.T) {
	want := connector.Tested{Date: "2026-12-17", Tenant: connector.TenantOwn}
	eachSystem(t, func(t *testing.T, goos string) {
		if got := codeScanInfo().Tested; got != want {
			t.Errorf("on %s the code scan is tested %+v, want %+v", goos, got, want)
		}
	})
}

// The endpoint scan has run on Windows, on Linux and, later, on a Mac. No other
// system is one it has run on.
func TestEndpointTested(t *testing.T) {
	live := connector.Tested{Date: "2026-12-16", Tenant: connector.TenantOwn}
	for goos, want := range map[string]connector.Tested{
		"windows": live,
		"linux":   live,
		"darwin":  {Date: "2026-12-31", Tenant: connector.TenantOwn},
		"freebsd": {},
		"":        {},
	} {
		if got := endpointTested(goos); got != want {
			t.Errorf("endpointTested(%q) = %+v, want %+v", goos, got, want)
		}
	}
}

// endpointScanInfo takes the status from the system the program runs on.
func TestCatalog_EndpointScanFollowsTheSystem(t *testing.T) {
	for goos, want := range map[string]string{
		"windows": "live 2026-12-16, own",
		"linux":   "live 2026-12-16, own",
		"darwin":  "live 2026-12-31, own",
		"freebsd": "untested",
	} {
		t.Run(goos, func(t *testing.T) {
			useOS(t, goos)
			if got := endpointScanInfo().Tested.Describe(); got != want {
				t.Errorf("the endpoint scan reads %q, want %q", got, want)
			}
		})
	}
}

func TestCatalog_ScanIDsMatchReports(t *testing.T) {
	if codeScanInfo().ID != "code" || endpointScanInfo().ID != "endpoint" {
		t.Errorf("ids %q %q", codeScanInfo().ID, endpointScanInfo().ID)
	}
}

func TestCatalog_SortedWithRegistry(t *testing.T) {
	reg := registryOf(t, fakeSource("zeta"), fakeSource("alpha"))
	var ids []string
	for _, info := range catalog(reg) {
		ids = append(ids, info.ID)
	}
	if got := strings.Join(ids, " "); got != "alpha code endpoint zeta" {
		t.Errorf("catalog order %q", got)
	}
	if got := len(catalog(nil)); got != 2 {
		t.Errorf("a nil registry gives %d entries, want the 2 scans", got)
	}
}

func TestUntestedNotice(t *testing.T) {
	var b bytes.Buffer
	untestedNotice(&b, fakeSource("okta").Info())
	want := "okta: Untested, use at your own risk. Tell us how it went: trustabl-discover feedback okta\n"
	if b.String() != want {
		t.Errorf("notice %q, want %q", b.String(), want)
	}

	b.Reset()
	live := fakeSource("slack")
	live.Meta.Tested = connector.Tested{Date: "2026-11-01", Tenant: connector.TenantTrial}
	untestedNotice(&b, live.Info())
	if b.Len() != 0 {
		t.Errorf("a live source printed %q", b.String())
	}
}

// The code scan has run over real repos, so a run does not call it untested
// and its report entry says live.
func TestCode_RunsLive(t *testing.T) {
	dir := codeFixture(t)
	code, out, errOut := runCLI("code", "--repo", dir, "--no-analyze")
	if code != 0 {
		t.Fatalf("exit %d, stderr %q", code, errOut)
	}
	if strings.Contains(errOut, connector.UntestedLabel) {
		t.Errorf("stderr holds the untested label: %q", errOut)
	}
	if r := parseCodeReport(t, out); len(r.Sources) != 1 || r.Sources[0].Tested != "live" {
		t.Errorf("sources %+v", r.Sources)
	}
}

// The endpoint scan calls itself untested only on a system it has not run on.
func TestEndpoint_LabelFollowsTheSystem(t *testing.T) {
	const notice = "endpoint: Untested, use at your own risk. Tell us how it went: trustabl-discover feedback endpoint\n"
	for _, c := range []struct{ goos, tested string }{
		{"windows", "live"},
		{"linux", "live"},
		{"darwin", "live"},
		{"freebsd", "untested"},
	} {
		t.Run(c.goos, func(t *testing.T) {
			useOS(t, c.goos)
			useEnv(t, linuxFixtureEnv(t, fixtureDir()))
			now := bundleNow(t)
			code, out, errOut := runAt(now, "endpoint", "--person-domain", "corp.test")
			if code != 0 {
				t.Fatalf("exit %d, stderr %q", code, errOut)
			}
			if got := strings.Contains(errOut, notice); got != (c.tested == "untested") {
				t.Errorf("the notice is printed: %v, stderr %q", got, errOut)
			}
			if !strings.HasPrefix(lastLine(errOut), "endpoint: ") || strings.Contains(lastLine(errOut), "Untested") {
				t.Errorf("the summary is no longer the last stderr line: %q", lastLine(errOut))
			}
			rep, refused := schema.ParseReport([]byte(out), now)
			if len(refused) != 0 {
				t.Fatalf("refusals %+v", refused)
			}
			if len(rep.Sources) != 1 || rep.Sources[0].Tested != c.tested {
				t.Errorf("sources %+v, want tested %q", rep.Sources, c.tested)
			}
		})
	}
}
