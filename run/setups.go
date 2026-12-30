package run

import (
	"cmp"
	"slices"
	"strings"

	"github.com/trustabl/shadow-ai/code"
	"github.com/trustabl/shadow-ai/report"
	"github.com/trustabl/shadow-ai/signatures"
)

// setupsSeen are the setups for coding agents in the repos the code scans read, by repo
// and client. The report holds a setup only when the Analyzer ran, and never the MCP
// servers in it. A repo that was read here and at its provider is one, with the servers of
// both. One with no name is left out, as it is from the report: noName is how many of those
// set up a coding agent.
func setupsSeen(scans []*code.Result, b *signatures.Bundle) (out []report.PageSetup, noName int) {
	at := map[[2]string]int{}
	for _, res := range scans {
		if res == nil {
			continue
		}
		for _, rr := range res.Repos {
			if rr.Finding == nil {
				continue
			}
			setups := rr.Finding.SeenSetups(b)
			if rr.Name == "" {
				if len(setups) > 0 {
					noName++
				}
				continue
			}
			for _, s := range setups {
				key := [2]string{rr.Name, s.Client}
				i, twice := at[key]
				if !twice {
					at[key] = len(out)
					out = append(out, report.PageSetup{Repo: rr.Name, Client: s.Client, Files: s.Files, Servers: s.Servers, Unread: s.Unread})
					continue
				}
				had := &out[i]
				had.Servers = slices.Concat(had.Servers, s.Servers)
				slices.Sort(had.Servers)
				had.Servers = slices.Compact(had.Servers)
				had.Unread = had.Unread || s.Unread
				for part, n := range s.Files {
					had.Files[part] = max(had.Files[part], n)
				}
			}
		}
	}
	slices.SortFunc(out, func(x, y report.PageSetup) int {
		return cmp.Or(strings.Compare(x.Repo, y.Repo), strings.Compare(x.Client, y.Client))
	})
	return out, noName
}
