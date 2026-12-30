package endpoint

import (
	"regexp"
	"strings"

	"github.com/trustabl/shadow-ai/endpoint/internal/winreg"
)

// This file names the Linux systems (WSL distributions) on a Windows machine.
// Most keep their files in a disk image that only a running distribution can
// open, and the scan never starts one. So nothing inside is read, and each
// distribution is named as a gap. A scan run inside it reads it.
const (
	wslKey      = `\Software\Microsoft\Windows\CurrentVersion\Lxss`
	maxWSLNames = 16
)

// wslName is a distribution's name as a gap code can hold it.
var wslName = regexp.MustCompile(`^[a-z0-9._-]{1,60}$`)

// wslDistributions counts each distribution of each signed-in account, as
// "wsl.<name>", or as "wsl" when its name does not fit.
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
			if n := strings.ToLower(vals["DistributionName"]); wslName.MatchString(n) && (named[n] || len(named) < maxWSLNames) {
				named[n] = true
				code += "." + n
			}
			s.fs.Count(code, 1)
		}
	}
}
