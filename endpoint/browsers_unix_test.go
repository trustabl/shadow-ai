//go:build unix

package endpoint

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// A browser folder the scan may not read is a gap, and the scan is not
// complete: it never says that no extension was found.
func TestBrowserExtensions_DeniedIsAGap(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads everything")
	}
	for name, dir := range map[string]string{
		"a browser's data folder": "home/dana/.config/google-chrome",
		"a profile's extensions":  "home/dana/.config/google-chrome/Default/Extensions",
		"one extension":           "home/dana/.config/google-chrome/Default/Extensions/" + claudeExt,
	} {
		t.Run(name, func(t *testing.T) {
			env, root := testEnv(t, "linux")
			writeTree(t, root, map[string]string{
				"home/dana/.config/google-chrome/Default/Extensions/" + claudeExt + "/1.0.1_0/": "",
			})
			p := filepath.Join(root, dir)
			if err := os.Chmod(p, 0); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { os.Chmod(p, 0o755) })
			res, err := Scan(context.Background(), scanOpts(t, env))
			if err != nil {
				t.Fatal(err)
			}
			if hasFinding(res.Findings, "claude-chrome") {
				t.Error("found in a folder that could not be read")
			}
			if res.Gaps["read_denied."+browserClass] != 1 || res.Complete {
				t.Errorf("gaps %v, complete %v", res.Gaps, res.Complete)
			}
		})
	}
}

// Firefox's add-on list is a file a person controls: a link in its place is
// not followed, and a pipe is not opened.
func TestBrowserExtensions_FirefoxListMustBeAFile(t *testing.T) {
	s, root := browserScanner(t, "linux", map[string]string{
		"elsewhere/extensions.json":     `{"addons":[{"id":"browser-agent@kilo.ai","type":"extension","version":"0.3.0","active":true}]}`,
		"home/dana/.mozilla/firefox/a/": "",
	})
	if err := os.Symlink(filepath.Join(root, "elsewhere", "extensions.json"),
		filepath.Join(root, "home/dana/.mozilla/firefox/a/extensions.json")); err != nil {
		t.Fatal(err)
	}
	wantExtensions(t, s)
	wantGaps(t, s, map[string]int{"skipped_link": 1})
}
