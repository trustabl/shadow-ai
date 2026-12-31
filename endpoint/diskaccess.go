package endpoint

import (
	"slices"
	"strings"
	"time"

	"github.com/trustabl/shadow-ai/endpoint/internal/safefs"
	"github.com/trustabl/shadow-ai/schema"
	"github.com/trustabl/shadow-ai/signatures"
)

// browserCheckTime is how long BrowsersKept may read.
const browserCheckTime = 20 * time.Second

// BrowsersKept names the browsers of a Mac whose folders in home macOS keeps from this
// program, because the app that runs it has no Full Disk Access. It reads those folders
// the way a scan does. there is false when home has no folder of a browser, so nothing
// shows whether the app has that access.
func BrowsersKept(home string) (kept []string, there bool) {
	b, err := signatures.Embedded()
	if err != nil {
		return nil, false
	}
	s := &scanner{fs: safefs.New("", safefs.Limits{}, time.Now().Add(browserCheckTime), nil), bundle: b}
	h := Home{Path: home}
	s.fs.Account("", home)
	look := func(browser, dir string, read func(string) map[string]browserFind) {
		dir = s.homePath(h, dir)
		if _, err := s.fs.Stat(dir); err != nil {
			return
		}
		there = true
		before := s.fs.Gaps()[schema.GapNoFullDiskAccess]
		read(dir)
		if name := browserName(browser); s.fs.Gaps()[schema.GapNoFullDiskAccess] > before && !slices.Contains(kept, name) {
			kept = append(kept, name)
		}
	}
	for _, r := range chromiumRoots {
		if r.os == "darwin" {
			look(r.browser, r.dir, s.chromiumFinds)
		}
	}
	for _, r := range firefoxRoots {
		if r.os == "darwin" {
			look("firefox", r.dir, s.firefoxFinds)
		}
	}
	return kept, there
}

// browserName is what people call a browser, whichever of its channels it is: chrome_beta
// is Chrome. The one with os in its name ends in OS.
func browserName(id string) string {
	name, channel, _ := strings.Cut(id, "_")
	name = strings.ToUpper(name[:1]) + name[1:]
	if strings.HasPrefix(channel, "os") {
		name += "OS"
	}
	return name
}
