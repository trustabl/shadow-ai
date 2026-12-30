package endpoint

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/trustabl/shadow-ai/endpoint/internal/winreg"
	"github.com/trustabl/shadow-ai/schema"
)

func distribution(name, folder string) map[string]string {
	return map[string]string{"DistributionName": name, "BasePath": folder}
}

func TestWSL_NamesEachDistribution(t *testing.T) {
	const disk = `C:\Users\dana\AppData\Local\wsl\`
	list := `HKU\` + danaSID + wslKey + `\`
	s := windowsScanner(t, map[string]map[string]string{
		list + "{1}":                distribution("Ubuntu-22.04", disk+"one"),
		list + "{2}":                distribution("docker-desktop", `\\?\`+disk+"two"),
		list + "{3}":                distribution("Removed", disk+"gone"), // its folder is gone
		list + "{4}":                distribution("My <b>Linux</b>", disk+"one"),
		list + "{5}":                distribution("Shared", `\\files.corp.test\wsl`),    // cannot be checked
		list + "{6}":                distribution("a1b2c3d4e5f6a7b8c9d0e1", disk+"one"), // could be a secret
		list + "{7}":                distribution(strings.Repeat("long", 16), disk+"one"),
		list + "AppxInstallerCache": {"Note": "not a distribution"},
	}, disk+"one", disk+"two")
	s.wslDistributions()
	want := map[string]int{"wsl.ubuntu-22.04": 1, "wsl.docker-desktop": 1, "wsl.shared": 1, "wsl": 3}
	if got := s.fs.Gaps(); !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	for code := range s.fs.Gaps() {
		if !schema.ValidGap(code) {
			t.Errorf("a report with the gap %q is refused", code)
		}
	}
}

// A person can add any number of entries to their own list. The report has
// room for 64 gaps in all.
func TestWSL_ManyDistributions(t *testing.T) {
	keys := map[string]map[string]string{}
	for i := range maxWSLNames + 3 {
		keys[fmt.Sprintf(`HKU\%s%s\{%02d}`, danaSID, wslKey, i)] = distribution(fmt.Sprintf("d%02d", i), `C:\wsl`)
	}
	keys[`HKU\`+leeSID+wslKey+`\{1}`] = distribution("d00", `C:\wsl`)
	s := windowsScanner(t, keys, `C:\wsl`)
	s.wslDistributions()
	got := s.fs.Gaps()
	if len(got) != maxWSLNames+1 || got["wsl"] != 3 || got["wsl.d00"] != 2 {
		t.Errorf("got %v", got)
	}
}

func TestWSL_ListNotRead(t *testing.T) {
	s := windowsScanner(t, map[string]map[string]string{`HKU\` + danaSID + wslKey + `\{1}`: distribution("Ubuntu", `C:\wsl`)}, `C:\wsl`)
	s.env.Registry = failingRegistry{s.env.Registry, `HKU\` + danaSID + wslKey, winreg.ErrCap}
	s.wslDistributions()
	if got := s.fs.Gaps(); !reflect.DeepEqual(got, map[string]int{schema.GapSkippedCap: 1}) {
		t.Errorf("got %v", got)
	}
}

func TestWSL_OtherSystems(t *testing.T) {
	env, _ := testEnv(t, "linux")
	env.Registry = nil
	s := newTestScanner(t, env)
	s.homes = danaHome()
	s.apps()
	if got := s.fs.Gaps(); len(got) != 0 {
		t.Errorf("got %v", got)
	}
}
