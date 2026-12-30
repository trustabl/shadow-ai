package endpoint

import (
	"strings"

	"github.com/trustabl/shadow-ai/endpoint/internal/winreg"
	"github.com/trustabl/shadow-ai/schema"
)

// This file names the Linux systems (WSL distributions) on a Windows machine.
// Most keep their files in a disk image that only a running distribution can
// open, and the scan never starts one. So nothing inside is read, and each
// distribution is named as a gap. A scan run inside it reads it.
const (
	wslKey      = `\Software\Microsoft\Windows\CurrentVersion\Lxss`
	maxWSLNames = 16
)

// wslDistributions counts each distribution of each signed-in account, as
// "wsl.<name>", or as "wsl" when a gap cannot hold its name.
func (s *scanner) wslDistributions() {
	reg := s.env.Registry
	if reg == nil {
		return
	}
	loaded := s.loadedSIDs()
	named := map[string]bool{}
	for i := range s.homes {
		h := &s.homes[i]
		if h.SID == "" || !loaded[strings.ToLower(h.SID)] {
			continue // the uninstall keys count an account whose hive is not loaded
		}
		s.fs.Account(h.Account, h.Path)
		ids, err := reg.SubKeys(winreg.HKU, h.SID+wslKey)
		if err != nil {
			countRegistry(s.fs, err)
			continue
		}
		for _, id := range ids {
			vals, err := reg.Values(winreg.HKU, h.SID+wslKey+`\`+id, "DistributionName", "BasePath")
			if err != nil {
				countRegistry(s.fs, err)
				continue
			}
			if vals["DistributionName"] == "" || s.isGone(vals["BasePath"]) {
				continue // not a distribution, or one that was removed
			}
			code := GapWSL
			if n := GapWSL + "." + strings.ToLower(vals["DistributionName"]); schema.ValidGap(n) && (named[n] || len(named) < maxWSLNames) {
				named[n] = true
				code = n
			}
			s.fs.Count(code, 1)
		}
	}
}
