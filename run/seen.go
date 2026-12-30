package run

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"maps"
	"slices"

	"github.com/trustabl/shadow-ai/code"
	"github.com/trustabl/shadow-ai/compare"
	"github.com/trustabl/shadow-ai/correlate"
	"github.com/trustabl/shadow-ai/internal/servername"
	"github.com/trustabl/shadow-ai/risk"
	"github.com/trustabl/shadow-ai/schema"
	"github.com/trustabl/shadow-ai/signatures"
)

// rulesOf names what decides which agents a run can find: the version of the program,
// and the detection data by its date and by what is in it.
func rulesOf(version string, b *signatures.Bundle) string {
	data, _ := json.Marshal(b) // plain fields only, so it cannot fail
	sum := sha256.Sum256(data)
	return cmp.Or(version, "unknown") + " " + b.Version + " " + hex.EncodeToString(sum[:])[:12]
}

// readsOf is how each source of the report was read.
func readsOf(sources []schema.SourceEntry, areas map[string]area) []compare.Read {
	var out []compare.Read
	for _, s := range sources {
		a := areas[s.ID]
		out = append(out, compare.Read{Source: s.ID, Status: s.Status, Places: a.places, Way: a.way, Tool: a.tool})
	}
	return out
}

// seen is an agent of the report as the next run compares it: what the report says of
// it, and which source says what. touchesOf is what it reaches as far as these of its
// observations say.
func (g Gathered) seen(rec correlate.Record, a schema.Agent, f agentFacts, touchesOf func(members []int) []schema.Touch) compare.Agent {
	out := compare.Agent{
		ID: a.ID, Aliases: a.Aliases, Name: a.Name, Type: a.AgentType, Repo: rec.Repo, Devices: a.Devices,
		Band: a.Band, Base: risk.AssessForGate(f.facts).Band, Stage: a.Stage, Cut: len(f.touches) >= maxTouches,
	}
	bySource := func(list []int) map[string][]int {
		by := map[string][]int{}
		for _, i := range list {
			by[g.From[i].ID] = append(by[g.From[i].ID], i)
		}
		return by
	}
	members := bySource(rec.Members)
	for _, id := range slices.Sorted(maps.Keys(members)) {
		out.Seen = append(out.Seen, g.sighting(id, members[id]))
	}

	// What is known of it from elsewhere: who named its owner, or looked for one, and
	// where a key was leaked.
	also := func(s compare.Sighting) {
		known := func(o compare.Sighting) bool {
			return o.Source == s.Source && !slices.ContainsFunc(s.Places, func(p compare.Place) bool { return !slices.Contains(o.Places, p) })
		}
		if !slices.ContainsFunc(out.Seen, known) && !slices.ContainsFunc(out.Also, known) {
			out.Also = append(out.Also, s)
		}
	}
	owners := bySource(rec.OwnerFrom)
	for _, id := range slices.Sorted(maps.Keys(owners)) {
		also(g.sighting(id, owners[id]))
	}
	if from, ok := g.LeakedFrom[rec.Repo]; ok && slices.ContainsFunc(rec.Members, func(m int) bool {
		_, inCode := g.InCode[g.Observations[m].Fingerprint]
		return inCode
	}) {
		also(compare.Sighting{Source: from.ID, Places: from.Places, Way: from.Way})
	}

	if o := a.Owner; o != nil {
		out.Owner, out.OwnerFrom = cmp.Or(o.Person, o.Account), slices.Sorted(maps.Keys(owners))
	}
	from := map[schema.Touch][]string{}
	if len(members) > 1 && len(f.touches) > 0 {
		for id, list := range members {
			for _, t := range touchesOf(list) {
				from[t] = append(from[t], id)
			}
		}
	}
	// The report lists a server once, so it can leave out the form in which a source has its
	// name. That source names it too.
	inForms := map[string][]string{}
	for t, sources := range from {
		if t.Kind == "mcp_server" && !slices.Contains(f.touches, t) {
			words := servername.Words(t.Value)
			inForms[words] = append(inForms[words], sources...)
		}
	}
	for _, t := range f.touches {
		say := from[t]
		if t.Kind == "mcp_server" {
			say = append(say, inForms[servername.Words(t.Value)]...)
		}
		out.Touches = append(out.Touches, compare.Touch{Kind: t.Kind, Value: t.Value, From: say})
	}
	return out
}

// namesAll reports whether the report lists all that the code of an agent gives it. It does
// not when the tools, or some of them, are only known while the code runs, or when a
// workflow file leaves the permissions to the settings of the repo.
func namesAll(a code.Agent) bool {
	if a.Workflow != nil {
		return a.Workflow.PermissionsGiven
	}
	_, tools := namedTouches("tool", slices.Concat(a.Tools, a.HostedTools))
	_, servers := namedTouches("mcp_server", a.MCPServers)
	return !a.Unlisted && tools && servers
}

// sighting is where these observations of one source were found, all in all.
func (g Gathered) sighting(id string, list []int) compare.Sighting {
	s := compare.Sighting{Source: id, Use: true}
	var ways []string
	for _, i := range list {
		from := g.From[i]
		s.Places = append(s.Places, from.Places...)
		s.Use = s.Use && inUse(id, g.Observations[i])
		if a, inCode := g.InCode[g.Observations[i].Fingerprint]; inCode && !namesAll(a) {
			s.More = true
		}
		if from.Way != compare.Full {
			ways = append(ways, string(from.Way))
		}
	}
	s.Places = placeSet(s.Places)
	if len(s.Places) == 0 {
		s.Places = []compare.Place{compare.UnknownAccount}
	}
	switch ways = sortedSet(ways); {
	case slices.Contains(ways, string(compare.Flaky)):
		s.Way = compare.Flaky
	case len(ways) == 1:
		s.Way = compare.Way(ways[0])
	default:
		s.Way = compare.WayOf(ways...)
	}
	return s
}
