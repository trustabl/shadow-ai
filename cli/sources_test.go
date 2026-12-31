package cli

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connectors/all"
	"github.com/trustabl/shadow-ai/detect"
)

// listOnlyDeps fails the test when anything but the registry is read.
func listOnlyDeps(t *testing.T, reg *connector.Registry) deps {
	t.Helper()
	return deps{
		registry: func() (*connector.Registry, error) { return reg, nil },
		machine: func() detect.Machine {
			t.Error("sources read the machine")
			return detect.Machine{}
		},
		keyring: func(bool) detect.Keyring {
			t.Error("sources opened the keychain")
			return nil
		},
		terminal: func(io.Writer) detect.Terminal {
			t.Error("sources asked the terminal")
			return nil
		},
		stateDir: func() (string, error) {
			t.Error("sources opened the state folder")
			return "", errors.New("no state folder")
		},
	}
}

func TestSources_ListsEveryCatalogEntry(t *testing.T) {
	zeta, alpha := fakeSource("zeta"), fakeSource("alpha")
	zeta.Meta.Name = "Zeta Cloud"
	zeta.Meta.Tested = connector.Tested{Date: "2026-12-20", Tenant: connector.TenantDeveloper}
	code, out, errOut := runDeps(listOnlyDeps(t, registryOf(t, zeta, alpha)), "sources")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	t.Log("\n" + out)
	lines := strings.Split(out, "\n")
	if !strings.HasPrefix(lines[0], "SOURCE") || !strings.Contains(lines[0], "NAME") ||
		!strings.Contains(lines[0], "FILLS") || !strings.Contains(lines[0], "TESTED") || !strings.Contains(lines[0], "SETUP") {
		t.Fatalf("header %q", lines[0])
	}
	for i, want := range []string{"alpha", "code", "endpoint", "zeta"} {
		row := lines[i+1]
		if !strings.HasPrefix(row, want+" ") || !strings.HasSuffix(row, "docs/connectors/"+want+".md") {
			t.Errorf("row %d is %q, want %s with its setup page", i+1, row, want)
		}
	}
	for _, want := range []string{"Zeta Cloud", "live 2026-12-20, developer", "Code scan", "This machine",
		"found, identity, access, risk", "found, identity, access, control",
		"\nSetup pages: https://github.com/trustabl/shadow-ai/tree/main/docs/connectors\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q", want)
		}
	}
	for row, want := range map[int]string{2: "live 2026-12-17, own", 3: "live 2026-12-16, own"} {
		if !strings.Contains(lines[row], want) {
			t.Errorf("row %d is %q, want %q in it", row, lines[row], want)
		}
	}
	if strings.Count(out, untestedFootnote) != 1 {
		t.Errorf("the untested line is not printed exactly once:\n%s", out)
	}
}

// The untested line closes the list only when a listed source is untested. On
// Linux and on a Mac both scans are live, so a list of live sources has none. On
// a system where the endpoint scan has not run, it has one.
func TestSources_UntestedLineFollowsTheStatus(t *testing.T) {
	zeta := fakeSource("zeta")
	zeta.Meta.Tested = connector.Tested{Date: "2026-12-20", Tenant: connector.TenantDeveloper}
	for goos, want := range map[string]int{"linux": 0, "darwin": 0, "freebsd": 1} {
		t.Run(goos, func(t *testing.T) {
			useOS(t, goos)
			code, out, errOut := runDeps(listOnlyDeps(t, registryOf(t, zeta)), "sources")
			if code != 0 {
				t.Fatalf("exit %d: %s", code, errOut)
			}
			if got := strings.Count(out, untestedFootnote); got != want {
				t.Errorf("the untested line is printed %d times, want %d:\n%s", got, want, out)
			}
		})
	}
}

func TestSources_NeverDetectsOrRuns(t *testing.T) {
	f := fakeSource("okta")
	f.DetectFunc = func(context.Context, connector.Env) (connector.Availability, error) {
		t.Error("sources ran detection")
		return connector.Availability{}, nil
	}
	f.SyncFunc = func(context.Context, connector.Input) (*connector.Output, error) {
		t.Error("sources ran a pass")
		return nil, errors.New("no pass")
	}
	if code, _, errOut := runDeps(listOnlyDeps(t, registryOf(t, f)), "sources"); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
}

func TestSources_BuiltInList(t *testing.T) {
	reg, err := all.Registry()
	if err != nil {
		t.Fatal(err)
	}
	code, out, errOut := runDeps(listOnlyDeps(t, reg), "sources")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	for _, info := range catalog(reg) {
		if !strings.Contains(out, "\n"+info.ID+" ") && !strings.HasPrefix(out, info.ID+" ") {
			t.Errorf("no row for %s", info.ID)
		}
	}
}

func TestSources_RejectsArgumentWithoutEchoingIt(t *testing.T) {
	arg := planted()
	code, out, errOut := runDeps(listOnlyDeps(t, registryOf(t)), "sources", arg)
	if code != 2 || !strings.Contains(errOut, "sources takes no arguments") {
		t.Errorf("exit %d: %s", code, errOut)
	}
	if strings.Contains(out+errOut, arg) {
		t.Error("the argument was echoed")
	}
}

func TestDocsBase(t *testing.T) {
	const repo = "https://github.com/trustabl/shadow-ai/tree/"
	for version, ref := range map[string]string{
		"1.0.0":                               "v1.0.0",
		"0.1.0-rc.1":                          "v0.1.0-rc.1",
		"dev":                                 "main",
		"":                                    "main",
		"0.0.0-20261215123456-abcdef123456":   "main",
		"1.2.4-0.20261215123456-abcdef123456": "main",
		"1.0.0+dirty":                         "main",
		"1.0":                                 "main",
		"1.0.0/../../x":                       "main",
	} {
		if got, want := docsBase(version), repo+ref+"/docs/connectors"; got != want {
			t.Errorf("docsBase(%q) = %q, want %q", version, got, want)
		}
	}
	if got := docsPage("okta"); got != "docs/connectors/okta.md" {
		t.Errorf("docsPage = %q", got)
	}
}

func TestDocsFile(t *testing.T) {
	const repo = "https://github.com/trustabl/shadow-ai/blob/"
	for version, ref := range map[string]string{
		"1.0.0":                             "v1.0.0",
		"0.1.0-rc.1":                        "v0.1.0-rc.1",
		"dev":                               "main",
		"":                                  "main",
		"0.0.0-20261215123456-abcdef123456": "main",
		"1.0.0/../../x":                     "main",
	} {
		got := docsFile(version, "docs/deploying-to-employees.md")
		if want := repo + ref + "/docs/deploying-to-employees.md"; got != want {
			t.Errorf("docsFile(%q) = %q, want %q", version, got, want)
		}
	}
}
