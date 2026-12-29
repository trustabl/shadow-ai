//go:build unix

package endpoint

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/trustabl/shadow-ai/schema"
)

// A jar that is a link is not opened, and neither is a pipe with a jar's name.
func TestJetBrains_JarMustBeAFile(t *testing.T) {
	const lib = "home/dana/.local/share/JetBrains/GoLand2026.2/junie/lib"
	jar := pluginJar(t, "org.jetbrains.junie", "Junie", "263.2")
	s, root := browserScanner(t, "linux", map[string]string{"elsewhere/junie.jar": jar, lib + "/": ""})
	link := filepath.Join(root, lib, "junie.jar")
	if err := os.Symlink(filepath.Join(root, "elsewhere", "junie.jar"), link); err != nil {
		t.Fatal(err)
	}
	wantPlugins(t, s)
	wantGaps(t, s, map[string]int{"skipped_link": 1})

	for _, pipe := range []string{lib + "/junie.jar", "home/dana/.local/share/JetBrains/GoLand2026.2/junie.jar"} {
		s, root = browserScanner(t, "linux", map[string]string{lib + "/": ""})
		if err := syscall.Mkfifo(filepath.Join(root, pipe), 0o644); err != nil {
			t.Fatal(err)
		}
		wantPlugins(t, s)
		wantGaps(t, s, map[string]int{schema.GapSkippedSpecialFile: 1})
	}
}

// A plugin the scan may not read is a gap, and the scan is not complete.
func TestJetBrains_DeniedIsAGap(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads everything")
	}
	const editor = "home/dana/.local/share/JetBrains/GoLand2026.2"
	for name, p := range map[string]string{
		"the JetBrains folder": "home/dana/.local/share/JetBrains",
		"an editor's folder":   editor,
		"a plugin's lib":       editor + "/junie/lib",
		"a jar":                editor + "/junie/lib/junie.jar",
	} {
		t.Run(name, func(t *testing.T) {
			env, root := testEnv(t, "linux")
			writeTree(t, root, map[string]string{editor + "/junie/lib/junie.jar": pluginJar(t, "org.jetbrains.junie", "Junie", "263.2")})
			full := filepath.Join(root, p)
			if err := os.Chmod(full, 0); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { os.Chmod(full, 0o755) })
			res, err := Scan(context.Background(), scanOpts(t, env))
			if err != nil {
				t.Fatal(err)
			}
			if hasFinding(res.Findings, "junie") {
				t.Error("found in a place that could not be read")
			}
			if res.Gaps["read_denied."+jetbrainsClass] != 1 || res.Complete {
				t.Errorf("gaps %v, complete %v", res.Gaps, res.Complete)
			}
		})
	}
}
