package endpoint

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/endpoint/internal/safefs"
	"github.com/trustabl/shadow-ai/endpoint/internal/winreg"
	"github.com/trustabl/shadow-ai/signatures"
)

// writeTree writes files under root. A key ending in "/" makes a folder.
func writeTree(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for p, content := range files {
		full := filepath.Join(root, filepath.FromSlash(p))
		if strings.HasSuffix(p, "/") {
			if err := os.MkdirAll(full, 0o755); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// testEnv builds an elevated Env for os over a fresh root folder.
func testEnv(t *testing.T, osName string) (Env, string) {
	t.Helper()
	root := t.TempDir()
	reg, err := winreg.LoadFake([]byte("{}"))
	if err != nil {
		t.Fatal(err)
	}
	env := Env{OS: osName, Root: root, Elevated: true, Hostname: "dev-0142", Registry: reg}
	switch osName {
	case "darwin":
		env.Current = Home{Account: "dana", Path: "/Users/dana", Person: true}
	case "windows":
		env.SystemDrive = "C:"
		env.ProgramFiles = "C:/Program Files"
		env.ProgramData = "C:/ProgramData"
		env.Current = Home{Account: "dana", Path: "C:/Users/dana", Person: true}
	default:
		env.Current = Home{Account: "dana", Path: "/home/dana", Person: true}
	}
	return env, root
}

func testBundle(t *testing.T) *signatures.Bundle {
	t.Helper()
	b, err := signatures.Embedded()
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func newTestFS(env Env) *safefs.Reader {
	return safefs.New(env.Root, safefs.DefaultLimits(), time.Time{}, nil)
}

func newTestScanner(t *testing.T, env Env) *scanner {
	t.Helper()
	return &scanner{env: env, fs: newTestFS(env), bundle: testBundle(t), limits: defaultPartLimits, found: map[string]bool{}, macApps: map[string]bool{}}
}
