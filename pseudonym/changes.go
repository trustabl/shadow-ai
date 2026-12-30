package pseudonym

import (
	"slices"
	"strings"

	"github.com/trustabl/shadow-ai/schema"
)

// learnChanges learns the names in what changed since the last run: owners,
// machines and repos that nothing else in the report may name any more.
func (r *Replacer) learnChanges(c *schema.Changes) {
	if c == nil {
		return
	}
	for _, a := range c.Changed {
		for _, f := range a.Facts {
			if f.Fact == schema.FactOwner {
				r.learnAccount(f.Was)
				r.learnAccount(f.Now)
			}
		}
	}
	for _, g := range c.Gone {
		r.learnAccount(g.Owner)
		r.learnRepo(g.Repo)
		for _, d := range g.Devices {
			r.learnMachine(d)
		}
	}
}

// changes is what changed since the last run, with stand-ins. in is the report
// it is a part of, as it was.
func (p *pass) changes(in *schema.Report) *schema.Changes {
	if in.Changes == nil {
		return nil
	}
	c := *in.Changes
	c.New = p.agentIDs(c.New)
	touches := map[schema.Touch]bool{}
	for _, a := range in.Agents {
		for _, t := range a.Touches {
			touches[t] = true
		}
	}
	c.Changed = nil
	for _, a := range in.Changes.Changed {
		if facts := p.facts(a.Facts, in, touches); len(facts) > 0 {
			c.Changed = append(c.Changed, schema.ChangedAgent{ID: p.field("Agent.ID", a.ID), Facts: facts})
		}
	}
	shown := map[string]bool{}
	for _, a := range in.Agents {
		for _, k := range a.Keys {
			if fp, ok := schema.ParseFingerprint(k); ok && fp.Repo != "" {
				shown[fp.Repo] = true
			}
		}
	}
	for _, s := range in.Setups {
		shown[s.Repo] = true
	}
	c.Gone = slices.Clone(c.Gone)
	for i, g := range c.Gone {
		c.Gone[i] = p.gone(g, shown)
	}
	return &c
}

func (p *pass) agentIDs(ids []string) []string {
	if ids == nil {
		return nil
	}
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = p.field("Agent.ID", id)
	}
	return inOrder(out)
}

// facts is what changed of one agent, and shown the touches of all that are in the
// report. A fact that is the same on both sides with the stand-ins in it is left out:
// two spellings of one name.
func (p *pass) facts(in []schema.ChangedFact, report *schema.Report, shown map[schema.Touch]bool) []schema.ChangedFact {
	var out []schema.ChangedFact
	for _, f := range in {
		switch f.Fact {
		case schema.FactBand, schema.FactStage:
		case schema.FactOwner:
			if f.Was, f.Now = p.owner(f.Was), p.owner(f.Now); f.Was == f.Now {
				continue
			}
		default:
			f.Added, f.Removed = p.touched(f.Fact, f.Added, report, shown), p.touched(f.Fact, f.Removed, report, shown)
		}
		out = append(out, f)
	}
	return out
}

// owner is an address, or the name of an account.
func (p *pass) owner(s string) string {
	if s == "" {
		return ""
	}
	return p.r.person(bareAccount(s))
}

// touched is what an agent reaches, or the sources that list it, by name. What no agent
// reaches any more is read like the name of an agent that is gone.
func (p *pass) touched(fact string, values []string, report *schema.Report, shown map[schema.Touch]bool) []string {
	if values == nil {
		return nil
	}
	out := make([]string, len(values))
	for i, v := range values {
		if fact == schema.FactPlatform && slices.ContainsFunc(report.Sources, func(s schema.SourceEntry) bool { return s.ID == v }) {
			out[i] = v
			continue
		}
		out[i] = p.r.sweep(v, reading{})
		if !shown[schema.Touch{Kind: fact, Value: v}] {
			out[i] = p.r.unknown(out[i])
		}
		if out[i] != v && !schema.KeepTouch(fact, out[i]) {
			out[i] = p.r.key.whole(v)
		}
	}
	return inOrder(out)
}

// gone is an agent that is not in the report any more. This run may not know who
// it is called after, since they can have left with it. So every word of its
// name that could be a person's goes, and so it is with a repo that is not shown
// anywhere else. Its id could be a hash of a name, and there are no keys here that
// say it is not.
func (p *pass) gone(g schema.GoneAgent, shown map[string]bool) schema.GoneAgent {
	g.ID = p.r.key.agentID(g.ID)
	own := map[string]bool{}
	p.r.givenOf(bareAccount(g.Owner), own)
	g.Owner = p.owner(g.Owner)
	if !p.r.productNames[squeeze(g.Name)] {
		traced := slices.ContainsFunc(g.Sources, func(s string) bool { return traceSources[s] })
		name := p.hashes(g.Name, traced) // its id is there when its name does not fit
		g.Name = p.fit("Agent.Name", p.r.unknown(p.r.sweep(name, reading{own: own, named: true})))
	}
	if g.Devices != nil {
		devices := make([]string, len(g.Devices))
		for i, d := range g.Devices {
			devices[i] = p.r.key.machine(d)
		}
		g.Devices = inOrder(devices)
	}
	if g.Repo != "" {
		known := shown[g.Repo]
		g.Repo = p.r.repo(g.Repo)
		if at := strings.LastIndex(g.Repo, "/"); at >= 0 && !known {
			g.Repo = p.r.repo(g.Repo[:at+1] + p.r.unknown(g.Repo[at+1:]))
		}
	}
	return g
}

// unknown is s with a stand-in for every word that is not a plain word, a
// product's or the company's.
func (r *Replacer) unknown(s string) string {
	var e edits
	r.shapes(s, &e)
	for _, t := range split(s) {
		if t.letters && len(t.fold) > 1 && !r.ordinary(t.fold) && !r.company[t.fold] && !r.places[t.fold] {
			e.put(t.from, t.to, r.key.name(s[t.from:t.to]))
		}
	}
	return e.apply(s)
}
