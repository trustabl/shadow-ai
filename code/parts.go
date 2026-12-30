package code

import (
	"path"
	"slices"
	"sort"

	"github.com/trustabl/shadow-ai/internal/servername"
	"github.com/trustabl/shadow-ai/schema"
	"github.com/trustabl/shadow-ai/signatures"
)

// analyzerClient is the one client whose parts the Analyzer's JSON covers.
const analyzerClient = "claude"

// RuleCounts is how many allow, ask and deny rules a settings file holds.
type RuleCounts struct{ Allow, Ask, Deny int }

// RepoPart is one part of a repo's coding-agent setup.
type RepoPart struct {
	Client, Path string
	Part         schema.Part
	Model        string
	DefaultMode  string
	Rules        *RuleCounts
}

// RepoSetup is the setup of one coding-agent client in a repo.
type RepoSetup struct {
	Client    string
	Files     []string
	Parts     []RepoPart
	Findings  schema.Findings
	PartsRead bool
}

// repoSetups builds one setup per client the finder saw. Parts and finding
// counts need the Analyzer's facts; without them (a == nil) only the files are
// listed.
func repoSetups(f *Finding, a *analysis, b *signatures.Bundle) []RepoSetup {
	var out []RepoSetup
	for _, sf := range f.Setups {
		s := RepoSetup{Client: sf.Client, Files: append([]string(nil), sf.Paths...)}
		if a != nil {
			seen := map[string]bool{}
			add := func(p string) {
				if seen[p] {
					return
				}
				seen[p] = true
				c := a.FileFindings[p]
				s.Findings.Low += c.Low
				s.Findings.Medium += c.Medium
				s.Findings.High += c.High
				s.Findings.Critical += c.Critical
			}
			for _, p := range sf.Paths {
				add(p)
			}
			if sf.Client == analyzerClient {
				s.Parts = claudeParts(sf.Client, a, layoutPaths(b, sf.Client))
				s.PartsRead = true
				for _, p := range s.Parts {
					add(p.Path)
				}
			}
		}
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Client < out[j].Client })
	return out
}

// SeenSetup is what the finder saw of a repo's setup for one coding-agent client.
// It needs no Analyzer, so it says nothing of what is in the parts.
type SeenSetup struct {
	Client string
	// Files is how many files the repo has of each kind of part, such as a skill.
	Files map[string]int
	// Servers are the MCP servers in its settings files, by the name a report shows.
	Servers []string
	// Unread is true when there can be more servers: a file was not read in full, or a
	// name in it cannot be shown.
	Unread bool
}

// SeenSetups gives one setup per client the finder saw, by client.
func (f *Finding) SeenSetups(b *signatures.Bundle) []SeenSetup {
	var out []SeenSetup
	for _, sf := range f.Setups {
		s := SeenSetup{Client: sf.Client, Files: map[string]int{}}
		for part, patterns := range layoutPaths(b, sf.Client) {
			for _, p := range sf.Paths {
				if matchesAny(patterns, p) {
					s.Files[part]++
				}
			}
		}
		for _, m := range f.MCPConfigs {
			if m.Client != sf.Client {
				continue
			}
			s.Unread = s.Unread || !m.ServersRead
			for _, name := range m.Servers {
				if name = servername.Token(name); name == "" {
					s.Unread = true
					continue
				}
				s.Servers = append(s.Servers, name)
			}
		}
		slices.Sort(s.Servers)
		s.Servers = slices.Compact(s.Servers)
		out = append(out, s)
	}
	return out
}

// layoutPaths gives a client's project and local file layouts, by part.
func layoutPaths(b *signatures.Bundle, client string) map[string][]string {
	m := map[string][]string{}
	for _, p := range b.Products {
		if p.ID != client {
			continue
		}
		for _, l := range p.Layouts {
			if l.Kind != "file" || (l.Scope != "project" && l.Scope != "local") {
				continue
			}
			m[l.Part] = append(m[l.Part], l.Path)
		}
	}
	return m
}

func matchesAny(patterns []string, p string) bool {
	for _, pat := range patterns {
		if ok, err := path.Match(pat, p); err == nil && ok {
			return true
		}
	}
	return false
}

func claudeParts(client string, a *analysis, layouts map[string][]string) []RepoPart {
	var parts []RepoPart
	// A bare Bash deny or ask in any settings file cancels shell_any on all.
	denied := false
	for _, s := range a.Settings {
		if matchesAny(layouts["settings"], s.Path) && s.ShellDenyOrAsk {
			denied = true
		}
	}
	for _, s := range a.Settings {
		if !matchesAny(layouts["settings"], s.Path) {
			continue
		}
		p := RepoPart{Client: client, Path: s.Path, DefaultMode: s.DefaultMode,
			Part:  schema.Part{Type: "settings", Name: s.Path, Scope: "project"},
			Rules: &RuleCounts{Allow: s.Allow, Ask: s.Ask, Deny: s.Deny}}
		if s.ShellAllow && !denied {
			p.Part.Flags = []string{"shell_any"}
		}
		parts = append(parts, p)
	}
	for _, s := range a.Skills {
		if s.Name == "" || !matchesAny(layouts["skill"], s.Path) {
			continue
		}
		p := RepoPart{Client: client, Path: s.Path,
			Part: schema.Part{Type: "skill", Name: s.Name, Scope: "project", Tools: s.Tools}}
		if s.ShellAny {
			p.Part.Flags = []string{"shell_any"}
		}
		parts = append(parts, p)
	}
	for _, s := range a.Subagents {
		if s.Name == "" || !matchesAny(layouts["subagent"], s.Path) {
			continue
		}
		parts = append(parts, RepoPart{Client: client, Path: s.Path, Model: s.Model,
			Part: schema.Part{Type: "subagent", Name: s.Name, Scope: "project", Tools: s.Tools}})
	}
	sort.SliceStable(parts, func(i, j int) bool {
		if parts[i].Part.Type != parts[j].Part.Type {
			return parts[i].Part.Type < parts[j].Part.Type
		}
		return parts[i].Part.Name < parts[j].Part.Name
	})
	return parts
}
