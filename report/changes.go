package report

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/trustabl/shadow-ai/schema"
)

// maxListed is how many agents of each kind the terminal lists, and maxValues how many
// tools and the like of one agent. The report has them all.
const (
	maxListed = 10
	maxValues = 3
)

// changeLines say what is new, changed or gone since the last run, and what could not
// be told.
func changeLines(r *schema.Report) []string {
	c := r.Changes
	if c == nil {
		return nil
	}
	switch c.Status {
	case schema.ChangesFirstRun:
		return []string{"Since the last run: nothing to compare with yet. The next run says which agents are new, changed or gone."}
	case schema.ChangesOff:
		return []string{"Since the last run: not compared, and nothing is kept to compare with (--no-compare)."}
	}
	var out []string
	line := func(format string, args ...any) { out = append(out, fmt.Sprintf(format, args...)) }
	head := fmt.Sprintf("Since the last run (%s): ", minute(c.Since))
	switch {
	case c.OtherVersion:
		line("%sthis is the first run after an update, so it cannot say which agents are new, changed or gone. The next run can.", head)
	case len(c.New)+len(c.Changed)+len(c.Gone) > 0:
		line("%s%d new, %d changed, %d gone.", head, len(c.New), len(c.Changed), len(c.Gone))
	case len(c.NotChecked)+len(c.FirstRead) > 0:
		line("%sno agent is new, changed or gone in what could be compared.", head)
	default:
		line("%sno agent is new, changed or gone.", head)
	}

	agents := map[string]schema.Agent{}
	for _, a := range r.Agents {
		agents[a.ID] = a
	}
	facts := map[string][]schema.ChangedFact{}
	var changed []string
	for _, a := range c.Changed {
		facts[a.ID] = a.Facts
		changed = append(changed, a.ID)
	}
	// The worst first, whatever kind it is.
	list := func(kind string, found []schema.Agent, text func(schema.Agent) string) {
		slices.SortFunc(found, func(a, b schema.Agent) int {
			return cmp.Or(cmp.Compare(bandRank(b.Band), bandRank(a.Band)), cmp.Compare(a.Name, b.Name), cmp.Compare(a.ID, b.ID))
		})
		for _, a := range found[:min(len(found), maxListed)] {
			line("  %s: %s %s (%s)%s", kind, clean(a.ID), clean(a.Name), clean(a.AgentType), text(a))
		}
		if more := len(found) - maxListed; more > 0 {
			line("  %s: %d more in the report", kind, more)
		}
	}
	of := func(ids []string) []schema.Agent {
		var found []schema.Agent
		for _, id := range ids {
			a := agents[id]
			a.ID = id
			found = append(found, a)
		}
		return found
	}
	list("New", of(c.New), func(a schema.Agent) string { return ", " + bandWord(a.Band) })
	list("Changed", of(changed), func(a schema.Agent) string {
		var said []string
		for _, f := range facts[a.ID] {
			said = append(said, factWords(f)...)
		}
		return ": " + strings.Join(said, "; ")
	})
	var gone []schema.Agent
	last := map[string]schema.GoneAgent{}
	for _, g := range c.Gone {
		gone = append(gone, schema.Agent{ID: g.ID, Name: g.Name, AgentType: g.AgentType, Band: g.Band})
		last[g.ID] = g
	}
	list("Gone", gone, func(a schema.Agent) string {
		band := ""
		if a.Band != "" {
			band = ", " + bandWord(a.Band)
		}
		day, _, _ := strings.Cut(last[a.ID].LastSeen, "T")
		return fmt.Sprintf("%s, last seen by %s on %s", band, clean(strings.Join(last[a.ID].Sources, ", ")), clean(day))
	})

	// What could not be told, and why.
	bySource := func(count func(schema.NotCompared) int) (int, string) {
		total, parts := 0, []string{}
		for _, n := range c.NotChecked {
			if k := count(n); k > 0 {
				total += k
				parts = append(parts, fmt.Sprintf("%s %s (%d)", clean(n.Source), whyWords(n.Why), k))
			}
		}
		return total, strings.Join(parts, ", ")
	}
	if n, why := bySource(func(n schema.NotCompared) int { return n.Agents }); n > 0 {
		line("  Not checked: %d %s that earlier runs saw %s not in this report and may still be there: %s.",
			n, plural(n, "agent", "agents"), plural(n, "is", "are"), why)
	}
	if n, why := bySource(func(n schema.NotCompared) int { return n.Changes }); n > 0 {
		line("  Not checked: what changed of %d %s: %s.", n, plural(n, "agent", "agents"), why)
	}
	for _, updated := range []bool{false, true} {
		total, parts := 0, []string{}
		for _, f := range c.FirstRead {
			if f.OtherVersion == updated {
				total += f.Agents
				parts = append(parts, fmt.Sprintf("%s (%d)", clean(f.Source), f.Agents))
			}
		}
		where := ", in what no earlier run had read"
		if updated {
			where = " that " + plural(total, "was", "were") + " first found after an update and may have been there before"
		}
		if total > 0 {
			line("  Not called new: %d %s%s: %s.", total, plural(total, "agent", "agents"), where, strings.Join(parts, ", "))
		}
	}
	if c.Oldest != "" {
		line("  A source that the last run did not read is compared with what it said before, back to %s.", minute(c.Oldest))
	}
	return out
}

// minute is a time of the report as a person reads it.
func minute(stamp string) string {
	at, err := time.Parse(time.RFC3339, stamp)
	if err != nil {
		return clean(stamp)
	}
	return at.UTC().Format("2006-01-02 15:04 UTC")
}

// factWords say what changed of an agent.
func factWords(f schema.ChangedFact) []string {
	now, was := clean(f.Now), clean(f.Was)
	switch f.Fact {
	case schema.FactOwner:
		switch {
		case f.Now == "":
			return []string{"no owner is known now, was " + was}
		case f.Was == "":
			return []string{"owner is now " + now + ", and was not known"}
		}
		return []string{"owner is now " + now + ", was " + was}
	case schema.FactBand:
		return []string{"score is now " + bandWord(f.Now) + ", was " + bandWord(f.Was)}
	case schema.FactStage:
		return []string{"stage is now " + capital(now) + ", was " + capital(was)}
	}
	var out []string
	say := func(values []string, listed, touched string) {
		if len(values) == 0 {
			return
		}
		text := clean(strings.Join(values[:min(len(values), maxValues)], ", "))
		if more := len(values) - maxValues; more > 0 {
			text += fmt.Sprintf(" and %d more", more)
		}
		if f.Fact == schema.FactPlatform {
			out = append(out, listed+" "+text)
			return
		}
		out = append(out, touchWords(f.Fact, len(values))+" "+touched+": "+text)
	}
	say(f.Added, "now also listed by", "added")
	say(f.Removed, "no longer listed by", "removed")
	return out
}

func touchWords(kind string, n int) string {
	switch kind {
	case "tool":
		return plural(n, "tool", "tools")
	case "mcp_server":
		return plural(n, "MCP server", "MCP servers")
	case "oauth_scope":
		return plural(n, "OAuth scope", "OAuth scopes")
	case "cloud_resource":
		return plural(n, "cloud resource", "cloud resources")
	case "host":
		return plural(n, "host", "hosts")
	case "credential":
		return plural(n, "credential", "credentials")
	}
	return clean(kind)
}

func capital(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// whyWords say of a source why what it had seen could not be compared.
func whyWords(why string) string {
	switch why {
	case schema.WhyFailed:
		return "failed"
	case schema.WhyNotConnected:
		return "is not connected"
	case schema.WhyPartial:
		return "was only partly read"
	case schema.WhyNotRead:
		return "was not read this time"
	case schema.WhyOtherPlace:
		return "was read in another place"
	case schema.WhyNoAccount:
		return "does not say which account it read"
	case schema.WhyUseOnly:
		return "only shows agents while they are used"
	case schema.WhyNotNamed:
		return "does not name every tool or permission"
	case schema.WhyOtherVersion:
		return "was last read by another version"
	case schema.WhyFirstRead:
		return "had not been read before"
	}
	return clean(why)
}

// GateScope says which agents --fail-on counted. The zero value is every agent.
type GateScope struct {
	NewOnly  bool // only those that no earlier run saw
	Base     bool // --base decides for the local repos
	FirstRun bool // there is no earlier run
	// Of the agents that met it, how many may have been there before: no earlier run
	// had looked where they are, or one had, before an update.
	FirstRead, Updated int
}

func (s GateScope) lines() []string {
	if !s.NewOnly {
		return nil
	}
	what := "agents that no earlier run saw"
	switch {
	case s.Base && s.FirstRun:
		what = "agents in the local repos by --base, and every other one, because there is no earlier run to compare with"
	case s.Base:
		what = "agents in the local repos by --base, and others that no earlier run saw"
	case s.FirstRun:
		what = "every agent, because there is no earlier run to compare with"
	}
	out := []string{"Counted: " + what + " (--new-only)."}
	if n := s.FirstRead; n > 0 {
		out = append(out, fmt.Sprintf("  %d of them may not be new: no earlier run had looked where %s.", n, plural(n, "it is", "they are")))
	}
	if n := s.Updated; n > 0 {
		out = append(out, fmt.Sprintf("  %d of them may not be new: %s first found after an update.", n, plural(n, "it was", "they were")))
	}
	return out
}
