package compare

import (
	"cmp"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/trustabl/shadow-ai/internal/servername"
	"github.com/trustabl/shadow-ai/schema"
)

// The words of Read.Status that say something was read, and two that say why
// nothing was. Any other means that the source was left out.
const (
	used         = "used"
	partial      = "partial"
	failed       = "failed"
	notConnected = "not_connected"
)

// Unseen says what is known of an agent that no earlier run saw.
type Unseen string

const (
	New       Unseen = "new"           // a run of this version had looked where it is
	FirstRun  Unseen = "first_run"     // there is no earlier run
	FirstRead Unseen = "first_read"    // no earlier run had looked where it is
	Updated   Unseen = "other_version" // one had, of another version, which may not know it
)

// Compare says what changed between what earlier runs saw and this one, and gives
// the set to keep for the next run. old is nil when nothing is kept. It also gives
// what is known of each agent that no earlier run saw, by its id: the ones that are
// New are those that it calls new. old itself does not change.
func Compare(old *Set, now Run) (*schema.Changes, map[string]Unseen, *Set) {
	c := newComparer(old, now)
	agents := make([]*agent, len(now.Agents))
	for i, a := range now.Agents {
		agents[i] = c.stored(a)
	}
	slices.SortFunc(agents, func(a, b *agent) int { return cmp.Compare(a.ID, b.ID) })

	next := &Set{file: file{Version: setVersion, At: c.at, Rules: now.Rules, Tools: c.tools, Reads: c.nextReads(), Agents: []*agent{}}}
	unseen := map[string]Unseen{}
	if old == nil {
		for _, a := range agents {
			unseen[a.ID] = FirstRun
		}
		next.file.Agents = append(next.file.Agents, agents...)
		return &schema.Changes{Status: schema.ChangesFirstRun}, unseen, next
	}

	out := &schema.Changes{Status: schema.ChangesCompared, Since: min(c.was.At, c.at), OtherVersion: c.upgraded}
	if first := c.oldest(); first < out.Since {
		out.Oldest = first
	}
	firstRead := map[schema.FirstRead]int{} // how many agents, by the rest of the entry
	links := link(c.was.Agents, agents)
	for i, a := range agents {
		if len(links.of[i]) > 0 {
			kept, facts, open := c.pair(merge(links.heirOf(i)), a, !links.alone(i))
			kept.Aliases = sorted(slices.Concat(kept.Aliases, links.freed[i]))
			next.file.Agents = append(next.file.Agents, kept)
			if len(facts) > 0 {
				out.Changed = append(out.Changed, schema.ChangedAgent{ID: a.ID, Facts: facts})
			}
			if len(open) > 0 {
				c.count(top(open)).Changes++
			}
			continue
		}
		next.file.Agents = append(next.file.Agents, a)
		first := c.firstRead(a.Seen)
		switch {
		case first.Source == "":
			unseen[a.ID] = New
			out.New = append(out.New, a.ID)
			continue
		case first.OtherVersion:
			unseen[a.ID] = Updated
		default:
			unseen[a.ID] = FirstRead
		}
		firstRead[first]++
	}
	for i, a := range c.was.Agents {
		if links.found[i] {
			continue
		}
		open := c.unproven(a)
		if len(open) == 0 {
			out.Gone = append(out.Gone, c.goneAgent(a))
			continue
		}
		c.count(top(open)).Agents++
		if slices.ContainsFunc(a.Seen, func(s sighting) bool { return !c.lapsed(s.Last) }) {
			next.file.Agents = append(next.file.Agents, a)
		}
	}
	slices.SortFunc(next.file.Agents, func(a, b *agent) int { return cmp.Compare(a.ID, b.ID) })
	for f, n := range firstRead {
		f.Agents = n
		out.FirstRead = append(out.FirstRead, f)
	}
	slices.SortFunc(out.FirstRead, func(a, b schema.FirstRead) int {
		return cmp.Or(cmp.Compare(a.Source, b.Source), cmp.Compare(strconv.FormatBool(a.OtherVersion), strconv.FormatBool(b.OtherVersion)))
	})
	out.NotChecked = c.notChecked()
	return out, unseen, next
}

// comparer is one comparison.
type comparer struct {
	at string
	// limit is Keep before at.
	limit string
	was   file
	// upgraded: another version made the last run.
	upgraded bool
	// tools is the version of the program that each source was last read with.
	tools map[string]string
	// reads is what this run read, by source, and status how each of its sources
	// ended.
	reads  map[string]read
	status map[string]string
	counts map[reason]*schema.NotCompared
}

// reason is why something of a source could not be compared. Its use says that the
// source only shows use, which is not worth a word on its own.
type reason struct {
	source, why string
	use         bool
}

func newComparer(old *Set, now Run) *comparer {
	c := &comparer{
		at: stampOf(now.At), limit: stampOf(now.At.Add(-Keep)),
		reads: map[string]read{}, status: map[string]string{}, counts: map[reason]*schema.NotCompared{}, tools: map[string]string{},
	}
	if old != nil {
		maps.Copy(c.tools, old.file.Tools)
	}
	other := map[string]bool{} // the sources read with another version of their program
	for _, r := range now.Reads {
		c.status[r.Source] = r.Status
		if r.Tool != "" {
			other[r.Source] = c.tools[r.Source] != "" && c.tools[r.Source] != r.Tool
			c.tools[r.Source] = r.Tool
		}
		if r.Status != used && r.Status != partial || len(r.Places) == 0 {
			continue
		}
		out := read{Source: r.Source, Places: sorted(r.Places), Way: r.Way, Last: c.at}
		switch {
		case r.Way != Full:
		case r.Status == used:
			out.Full = c.at
		default: // it was only partly read, and nothing says how
			out.Way = Flaky
		}
		c.reads[r.Source] = out
	}
	if old == nil {
		return c
	}
	c.upgraded = old.file.Rules != now.Rules
	c.was = byOtherVersion(old.file, func(source string) bool { return c.upgraded || other[source] })
	return c
}

// byOtherVersion is f with the reads of some sources marked as another version's:
// it still says which agents there were, and no longer what is news of them.
func byOtherVersion(f file, is func(source string) bool) file {
	f.Reads = slices.Clone(f.Reads)
	for i := range f.Reads {
		if r := &f.Reads[i]; is(r.Source) {
			r.Way, r.Full = r.Way.asOther(), ""
		}
	}
	mark := func(list []sighting) []sighting {
		if !slices.ContainsFunc(list, func(s sighting) bool { return is(s.Source) }) {
			return list
		}
		list = slices.Clone(list)
		for i := range list {
			if s := &list[i]; is(s.Source) {
				s.renew()
				s.Way = s.Way.asOther()
			}
		}
		return list
	}
	f.Agents = slices.Clone(f.Agents)
	for i, a := range f.Agents {
		marked := *a
		marked.Seen, marked.Also = mark(a.Seen), mark(a.Also)
		f.Agents[i] = &marked
	}
	return f
}

// stored is an agent of this run as the set holds it. What none of its sources is
// said to say, all of them say.
func (c *comparer) stored(a Agent) *agent {
	out := &agent{
		ID: a.ID, Aliases: sorted(a.Aliases), Name: a.Name, Type: a.Type, Repo: a.Repo, Devices: sorted(a.Devices),
		Band: a.Band, Base: a.Base, Stage: a.Stage, Seen: c.sightings(a.Seen), Also: c.sightings(a.Also), Cut: a.Cut,
	}
	from := func(list []string) []string {
		if list = slices.DeleteFunc(sorted(list), func(s string) bool { return !out.names(s) }); len(list) > 0 {
			return list
		}
		return sourcesOf(out.Seen)
	}
	if a.Owner != "" {
		out.Owner = &fact{Value: a.Owner, From: from(a.OwnerFrom)}
	}
	for _, t := range a.Touches {
		out.Touches = append(out.Touches, fact{Kind: t.Kind, Value: t.Value, From: from(t.From)})
	}
	slices.SortFunc(out.Touches, byFact)
	return out
}

func (c *comparer) sightings(list []Sighting) []sighting {
	var out []sighting
	for _, s := range list {
		way := s.Way
		if c.status[s.Source] == used { // what the read passed over can be of any agent
			way = cmp.Or(way, c.reads[s.Source].Way)
		}
		out = append(out, sighting{Source: s.Source, Places: sorted(s.Places), Way: way, Last: c.at, Use: s.Use, More: s.More})
	}
	slices.SortFunc(out, bySighting)
	return out
}

// at is where a list has the sighting of the same source at the same places, or
// -1.
func at(list []sighting, s sighting) int {
	return slices.IndexFunc(list, func(o sighting) bool { return bySighting(o, s) == 0 })
}

// live is the sightings whose word is still kept.
func live(list []sighting) []sighting {
	return slices.DeleteFunc(slices.Clone(list), func(s sighting) bool { return s.Lapsed })
}

func sourcesOf(list []sighting) []string {
	var out []string
	for _, s := range list {
		out = append(out, s.Source)
	}
	return sorted(out)
}

// links are the agents of two runs that are the same: they share an id. An agent
// can turn out to be two that were known, or two to be one.
type links struct {
	was []*agent
	// of is what each agent of this run was, and heir which agent of this run
	// each of those lives on in.
	of   [][]int
	heir map[int]int
	// found says which of the known agents are there, and many which of them are
	// more than one agent now.
	found, many map[int]bool
	// freed are the ids of known agents that no agent of this run has. They stay
	// with the heir.
	freed map[int][]string
}

func link(was, now []*agent) *links {
	l := &links{was: was, of: make([][]int, len(now)), heir: map[int]int{}, found: map[int]bool{}, many: map[int]bool{}, freed: map[int][]string{}}
	idsOf := func(a *agent) []string { return append([]string{a.ID}, a.Aliases...) }
	known := map[string]int{}
	for i, a := range was {
		for _, id := range idsOf(a) {
			known[id] = i
		}
	}
	taken := map[string]bool{}
	// An agent lives on in the one that has its id, else in the first that has it
	// among its other ids.
	for _, sure := range []bool{true, false} {
		for j, a := range now {
			for _, id := range idsOf(a) {
				taken[id] = true
				i, ok := known[id]
				if !ok {
					continue
				}
				if _, has := l.heir[i]; !has && (!sure || id == was[i].ID && id == a.ID) {
					l.heir[i] = j
				}
				if !slices.Contains(l.of[j], i) {
					l.many[i] = l.many[i] || l.found[i]
					l.found[i] = true
					l.of[j] = append(l.of[j], i)
				}
			}
		}
	}
	for i, j := range l.heir {
		for _, id := range idsOf(was[i]) {
			if !taken[id] {
				l.freed[j] = append(l.freed[j], id)
			}
		}
	}
	return l
}

// alone reports whether agent j of this run is one known agent, and all of it.
func (l *links) alone(j int) bool { return len(l.of[j]) == 1 && !l.many[l.of[j][0]] }

// heirOf is the known agents that live on in agent j of this run.
func (l *links) heirOf(j int) []*agent {
	var out []*agent
	for _, i := range l.of[j] {
		if l.heir[i] == j {
			out = append(out, l.was[i])
		}
	}
	return out
}

// merge is what is known of several agents as if they were one.
func merge(list []*agent) *agent {
	switch len(list) {
	case 0:
		return &agent{}
	case 1:
		return list[0]
	}
	out := &agent{}
	sightings := func(into, more []sighting) []sighting {
		for _, s := range more {
			if i := at(into, s); i < 0 {
				into = append(into, s)
			} else if into[i].Last < s.Last {
				into[i] = s
			}
		}
		return into
	}
	for _, a := range list {
		out.Seen, out.Also = sightings(out.Seen, a.Seen), sightings(out.Also, a.Also)
		if out.Owner == nil {
			out.Owner = a.Owner
		}
		out.Repo = cmp.Or(out.Repo, a.Repo)
		if out.Devices == nil {
			out.Devices = a.Devices
		}
		for _, f := range a.Touches {
			i := slices.IndexFunc(out.Touches, func(o fact) bool { return byFact(o, f) == 0 })
			if i < 0 {
				out.Touches = append(out.Touches, f)
				continue
			}
			o := &out.Touches[i]
			kept := map[string]string{}
			for _, s := range slices.Concat(o.From, f.From) {
				if last := max(o.Kept[s], f.Kept[s]); last != "" {
					kept[s] = last
				}
			}
			o.From, o.Kept, o.Unnamed = sorted(slices.Concat(o.From, f.From)), kept, o.Unnamed && f.Unnamed
		}
		out.Cut = out.Cut || a.Cut
	}
	return out
}

// holds reports whether places has every place of these. An account that is not
// known can be any.
func holds(places, these []Place) bool {
	return !slices.ContainsFunc(these, func(p Place) bool {
		return !has(places, p) && !(isAccount(p) && (p == UnknownAccount || slices.Contains(places, UnknownAccount)))
	})
}

// has reports whether p is one of these places, or one of a kind that they are
// every place of.
func has(places []Place, p Place) bool {
	kind, _, _ := strings.Cut(string(p), ":")
	return slices.Contains(places, p) || slices.Contains(places, Every(kind))
}

func isAccount(p Place) bool { return strings.HasPrefix(string(p), accountKind) }

// why is why this run cannot tell that what a source said before is not so any
// more: its source did not read all of the same places in full, or passed over
// something that it had read then. It is "" when it can. there says that the source
// says something of the agent now, which settles whose account it read. kept is
// fact.Kept of the source, and "" for the agent itself.
func (c *comparer) why(s sighting, there bool, kept string) string {
	switch c.status[s.Source] {
	case used, partial:
	case failed:
		return schema.WhyFailed
	case notConnected:
		return schema.WhyNotConnected
	default:
		return schema.WhyNotRead
	}
	places, way := c.reads[s.Source].Places, c.reads[s.Source].Way
	unknown, part := false, c.status[s.Source] == partial || way == Flaky || way != Full && !slices.Contains(s.ways(kept), way)
	for _, p := range s.Places {
		switch {
		case p != UnknownAccount && has(places, p):
		case isAccount(p) && (p == UnknownAccount || slices.Contains(places, UnknownAccount)):
			unknown = true
		case strings.HasPrefix(string(p), partKind):
			part = true
		default:
			return schema.WhyOtherPlace
		}
	}
	switch {
	case part:
		return schema.WhyPartial
	case unknown && !there:
		return schema.WhyNoAccount
	}
	return ""
}

// stands is why what a source said in f can still be so, although the source does not say
// it now. It is "" when it is not so any more.
func (c *comparer) stands(s sighting, f fact, now *agent) string {
	why := c.why(s, now != nil && now.names(s.Source), f.Kept[s.Source])
	if why == "" && f.Kind != "" && now != nil && now.has(func(n sighting) bool { return n.Source == s.Source && n.More }) {
		return schema.WhyNotNamed
	}
	return why
}

// unproven is why an agent that is not in this run cannot be called gone, if
// something stands in the way. When it was last seen by another version, this one
// may only not know it, so that takes a second look in the same place.
func (c *comparer) unproven(a *agent) []reason {
	_, _, open := c.verdict(a.Seen, fact{From: sourcesOf(a.Seen)}, nil)
	for _, s := range a.Seen {
		if _, alike := c.readBefore(s); s.Way.byOther() && !alike {
			open = append(open, reason{s.Source, schema.WhyOtherVersion, s.Use})
		}
	}
	return open
}

// verdict is whether something that sources said of an agent, and none of them
// says now, is no more. That is news unless another version said it. If it is not
// proven, open is what stands in the way. was is where the agent was seen, and now
// is nil when it is not in this run.
func (c *comparer) verdict(was []sighting, f fact, now *agent) (gone, news bool, open []reason) {
	lasting := false
	news = true
	for _, s := range was {
		if !slices.Contains(f.From, s.Source) {
			continue
		}
		lasting = lasting || !s.Use
		news = news && !s.Way.byOther()
		if why := c.stands(s, f, now); why != "" {
			open = append(open, reason{s.Source, why, s.Use})
		}
	}
	// What was only ever seen in use can be there and not be used.
	if len(open) == 0 && !lasting {
		for _, s := range f.From {
			open = append(open, reason{s, schema.WhyUseOnly, true})
		}
	}
	return len(open) == 0, news, open
}

// chance is whether a source that says something of an agent now could have said
// it before.
type chance int

const (
	never   chance = iota // it had never been read there
	older                 // only another version had read it there
	unsure                // it was read in another way
	unnamed               // it did not name all that the agent reached
	sure
)

// doubts are the reasons that go with a chance: what the source says now may have been
// so before.
var doubts = map[chance]string{never: schema.WhyFirstRead, older: schema.WhyOtherVersion, unsure: schema.WhyPartial, unnamed: schema.WhyNotNamed}

// readBefore reports whether a run before this one read the places where a source
// lists an agent, and whether one of this version did.
func (c *comparer) readBefore(s sighting) (read, alike bool) {
	for _, r := range c.was.Reads {
		if r.Source == s.Source && holds(r.Places, s.Places) {
			read, alike = true, alike || !r.Way.byOther()
		}
	}
	return read, alike
}

// firstRead says which source to count an agent under that nobody saw before, when
// no run of this version had looked for it in any of the places it is in. It names
// no source when one had, which makes the agent new.
func (c *comparer) firstRead(seen []sighting) schema.FirstRead {
	first := schema.FirstRead{Source: seen[0].Source}
	for _, s := range seen {
		read, alike := c.readBefore(s)
		if alike {
			return schema.FirstRead{}
		}
		if read && !first.OtherVersion {
			first = schema.FirstRead{Source: s.Source, OtherVersion: true}
		}
	}
	return first
}

// chanceAt is the chance a source had at one place, where it says something of
// the agent now.
func (c *comparer) chanceAt(was []sighting, s sighting) chance {
	of := func(before, now Way) chance {
		switch {
		case before.byOther():
			return older
		case before == Full || before == now && now != Flaky:
			return sure
		}
		return unsure
	}
	most := sure
	if i := at(was, s); i >= 0 {
		if !was[i].Lapsed {
			return of(was[i].Way, s.Way)
		}
		most = unsure // it did say something of the agent once
	}
	whole := slices.DeleteFunc(slices.Clone(s.Places), func(p Place) bool { return strings.HasPrefix(string(p), partKind) })
	best := never
	for _, r := range c.was.Reads {
		if r.Source != s.Source || !holds(r.Places, whole) {
			continue
		}
		got := of(r.Way, c.reads[s.Source].Way)
		if r.Full != "" {
			got = sure
		}
		if !holds(r.Places, s.Places) { // it was read there, but not all sides of it
			got = min(got, unsure)
		}
		best = max(best, got)
	}
	return min(best, most)
}

// chancesOf is the best and the worst chance that the sources of f had to say it of the
// agent before, each as the reason that it is no news then. The reason is empty for one
// that had. What a source says can come from any place where it knows the agent, so the
// place with the worst chance decides for it.
func (c *comparer) chancesOf(was []sighting, now *agent, f fact) (best, worst reason) {
	most, least := never, sure
	for i, source := range f.From {
		had := sure
		for _, s := range slices.Concat(now.Seen, now.Also) {
			if s.Source != source {
				continue
			}
			had = min(had, c.chanceAt(was, s))
			if before := at(was, s); f.Kind != "" && before >= 0 && was[before].More && !s.More {
				had = min(had, unnamed)
			}
		}
		if i == 0 || had > most {
			most, best = had, reason{source, doubts[had], false}
		}
		if i == 0 || had < least {
			least, worst = had, reason{source, doubts[had], false}
		}
	}
	return best, worst
}

// lapsed reports whether something was last confirmed so long ago that it is
// dropped. The run after that always gets to compare with it.
func (c *comparer) lapsed(last string) bool { return last < c.limit && last < c.was.At }

// pair brings what is known of an agent up to date with what this run saw of it.
// It says what changed, and what kept something from being compared. quiet says
// that it is not one and the same agent, so nothing of it is news.
//
// What is another now than what is known is either said or left open, with one
// exception: what only shows use is not worth a word when it is not used.
func (c *comparer) pair(was, now *agent, quiet bool) (next *agent, facts []schema.ChangedFact, open []reason) {
	p := &pairing{comparer: c, was: was, now: now, quiet: quiet, known: slices.Concat(was.Seen, was.Also), seen: live(was.Seen)}
	p.all = live(p.known)
	kept := *now
	p.next = &kept
	kept.Seen = p.sightings(was.Seen, now.Seen)
	// A source that only said something of it can list it now.
	kept.Also = p.sightings(slices.DeleteFunc(slices.Clone(was.Also), func(s sighting) bool { return at(now.Seen, s) >= 0 }), now.Also)
	p.platforms()
	p.owner()
	p.touches()
	if p.held || p.worse {
		p.next.Repo = cmp.Or(p.next.Repo, was.Repo)
		if len(p.next.Devices) == 0 {
			p.next.Devices = was.Devices
		}
	}
	p.rating()
	p.next.prune()
	if quiet || c.upgraded {
		return p.next, nil, nil
	}
	slices.SortStableFunc(p.facts, func(a, b schema.ChangedFact) int {
		return cmp.Compare(slices.Index(schema.ChangeFacts, a.Fact), slices.Index(schema.ChangeFacts, b.Fact))
	})
	return p.next, p.facts, p.missing
}

// pairing is one agent that was known and is in this run.
type pairing struct {
	*comparer
	was, now, next *agent
	quiet          bool
	// seen is where it was seen, and all is that and where something was said of it.
	// known is also where that is too long ago.
	seen, all, known []sighting
	facts            []schema.ChangedFact
	// missing keeps something of the agent from being compared. maybe is what else than
	// a change can make its band or its stage differ, and matters only if one does.
	missing, maybe []reason
	// came: something is named now that the last run did not name, and that can have been
	// there. went: something is not named any more, and can still be there.
	came, went bool
	// held: something that the band and the stage were worked out from cannot be seen
	// now. worse: a source was read worse than then, and shows all of it that it did.
	// dropped: nobody could check something that they were worked out from for too long.
	held, worse, dropped bool
}

// lack notes what stands in the way of saying that something is no more.
func (p *pairing) lack(open []reason) {
	for _, r := range open {
		if r.use {
			p.maybe = append(p.maybe, r)
		} else {
			p.missing = append(p.missing, r)
		}
	}
}

// sightings is where the agent is seen now, and where it was seen that this run
// could not check.
func (p *pairing) sightings(was, now []sighting) []sighting {
	next := slices.Clone(now)
	for i := range next {
		s := &next[i]
		if at(was, *s) >= 0 && !was[at(was, *s)].Lapsed {
			continue
		}
		why := doubts[p.chanceAt(p.known, *s)]
		if o := at(p.all, *s); why == "" && o >= 0 {
			why = p.all[o].Apart
		}
		p.apart(s, why)
	}
	for _, s := range was {
		if i := at(now, s); i >= 0 {
			if !s.Lapsed {
				p.again(s, &next[i])
			}
			continue
		}
		gone, _, open := p.verdict([]sighting{s}, fact{From: []string{s.Source}}, p.now)
		if gone {
			continue
		}
		if s.Apart != schema.WhyFirstRead { // the band and the stage have its word
			p.maybe = append(p.maybe, open...)
			p.held = true
			p.dropped = p.dropped || p.lapsed(s.Last)
		}
		switch {
		case p.lapsed(s.Last):
			s.Lapsed = true
		case s.Basis != "" && p.lapsed(s.Basis): // what it said then is dropped, and not what it said since
			s.renew()
			if s.Apart == "" || s.Apart == schema.WhyNotNamed { // which says nothing of the stage
				s.Apart = schema.WhyPartial
			}
		}
		next = append(next, s)
	}
	slices.SortFunc(next, bySighting)
	return next
}

// apart notes why a source that says something of the agent can move its band and its
// stage without a change.
func (p *pairing) apart(s *sighting, why string) {
	if s.Apart = why; why != "" {
		p.maybe = append(p.maybe, reason{s.Source, why, false})
	}
}

// again takes a source that lists the agent as before. When it was read worse than
// then, what it said then can still be what the next run is compared with.
func (p *pairing) again(was sighting, now *sighting) {
	switch {
	case was.Way.byOther():
		p.apart(now, schema.WhyOtherVersion)
		return
	case was.Way == now.Way && now.Way != Flaky:
		why := was.Apart
		if was.More != now.More {
			why = cmp.Or(why, schema.WhyNotNamed)
		}
		p.apart(now, why)
		return
	}
	basis := cmp.Or(was.Basis, was.Last)
	worse := was.Way != Flaky && now.Way != Full && (was.Way == Full || now.Way == Flaky)
	p.apart(now, schema.WhyPartial)
	if worse && !p.quiet && !p.lapsed(basis) {
		p.held, p.worse = p.held || now.Way == Flaky, true
		now.Basis, now.Latest, now.LatestMore = basis, now.Way, now.More
		now.Way, now.More, now.Apart = was.Way, was.More, was.Apart
	}
}

// platforms compares which sources list the agent. That one does that was never read
// before is not worth a word.
func (p *pairing) platforms() {
	was, now := sourcesOf(p.seen), sourcesOf(p.now.Seen)
	f := schema.ChangedFact{Fact: schema.FactPlatform}
	for _, source := range now {
		if slices.Contains(was, source) {
			continue
		}
		best := never
		for _, s := range p.now.Seen {
			if s.Source == source {
				best = max(best, p.chanceAt(p.known, s))
			}
		}
		switch best {
		case never:
		case sure:
			f.Added = append(f.Added, source)
		default:
			p.missing = append(p.missing, reason{source, doubts[best], false})
		}
	}
	for _, source := range was {
		if slices.Contains(now, source) {
			continue
		}
		switch gone, news, open := p.verdict(p.seen, fact{From: []string{source}}, p.now); {
		case !gone:
			p.lack(open)
		case !news:
			p.missing = append(p.missing, reason{source, schema.WhyOtherVersion, false})
		default:
			f.Removed = append(f.Removed, source)
		}
	}
	if len(f.Added)+len(f.Removed) > 0 {
		p.facts = append(p.facts, f)
	}
}

// owner compares the one that the report names. While the old one may still be so, it
// stays the one to compare with.
func (p *pairing) owner() {
	was, now := p.was.Owner, p.now.Owner
	var doubt reason // why the new one can be no news
	for _, o := range p.was.Instead {
		gone, _, _ := p.verdict(p.all, fact{From: []string{o.Source}}, p.now)
		switch {
		case now != nil && (o.Value == now.Value || o.Value == ""):
			doubt = reason{o.Source, o.Why, false}
		case o.Value == "" || !gone && p.next.names(o.Source):
			p.next.Instead = append(p.next.Instead, o)
		}
	}
	if was == nil && now == nil {
		return
	}
	if was != nil && now != nil && was.Value == now.Value {
		p.next.Owner = p.hold(*now, *was)
		return
	}
	f := schema.ChangedFact{Fact: schema.FactOwner}
	news := true
	if now != nil {
		p.next.Owner = p.hold(*now, fact{})
		// Any of those that name it can be the one that decides.
		if _, worst := p.chancesOf(p.known, p.now, *now); worst.why != "" {
			doubt = worst
		}
	}
	also := func(o instead) {
		others := slices.DeleteFunc(p.next.Instead, func(k instead) bool { return k.Source == o.Source })
		p.next.Instead = append(others, o)
	}
	if was != nil {
		f.Was = was.Value
		gone, same, open := p.verdict(p.all, *was, p.now)
		if !gone {
			switch held := p.keep(*was, open); {
			case held != nil:
				p.next.Owner = held
				if doubt.why != "" {
					also(instead{now.Value, doubt.source, doubt.why})
				}
			case now == nil:
				also(instead{"", open[0].source, open[0].why})
			}
			return
		}
		if news = same; !news {
			p.missing = append(p.missing, reason{was.From[0], schema.WhyOtherVersion, false})
		}
	}
	if now != nil {
		f.Now = now.Value
		if doubt.why != "" {
			news = false
			p.missing = append(p.missing, doubt)
		}
	}
	if news {
		p.facts = append(p.facts, f)
	}
}

// keep holds on to something that no source says now and that may still be so. It is
// nil when nobody could check it for too long. That a source does not name it is noted
// once, when it begins.
func (p *pairing) keep(f fact, open []reason) *fact {
	held := p.hold(fact{Kind: f.Kind, Value: f.Value, Unnamed: f.Unnamed}, f)
	if f.Unnamed {
		return held
	}
	p.lack(open)
	switch {
	case !slices.ContainsFunc(open, func(r reason) bool { return r.why != schema.WhyNotNamed }):
		for _, r := range open {
			p.namesOther(r.source)
		}
		p.went = true
		if held != nil {
			held.Unnamed = true
		}
	case held != nil:
		p.held = p.held || slices.ContainsFunc(held.From, p.now.names)
	default:
		p.maybe, p.dropped = append(p.maybe, open...), true
	}
	return held
}

// namesOther notes that a source names something that it did not name in the last run, or
// the other way round, and that the agent may have reached it all the time. That can move
// the band without a change.
func (p *pairing) namesOther(source string) {
	for _, list := range [][]sighting{p.next.Seen, p.next.Also} {
		for i := range list {
			if s := &list[i]; s.Source == source && s.Last == p.at {
				s.Apart = cmp.Or(s.Apart, schema.WhyNotNamed)
			}
		}
	}
	p.maybe = append(p.maybe, reason{source, schema.WhyNotNamed, false})
}

// hold is f with the sources of was that do not say it now, and cannot be said to
// have changed their word. It is nil when no source is left.
func (p *pairing) hold(f, was fact) *fact {
	from, kept := slices.Clone(f.From), map[string]string{}
	for _, source := range f.From {
		// Only a read that was cut short showed it, and not the one before that.
		if slices.ContainsFunc(slices.Concat(p.next.Seen, p.next.Also), func(s sighting) bool {
			said := slices.Contains(was.From, source) && (was.Kept[source] == "" || was.Kept[source] == s.Basis)
			return s.Source == source && s.Last == p.at && s.Basis != "" && s.Way != Full && !said
		}) {
			kept[source] = p.at
		}
	}
	for _, source := range was.From {
		if slices.Contains(from, source) {
			continue
		}
		if gone, _, _ := p.verdict(p.all, fact{Kind: was.Kind, From: []string{source}, Kept: was.Kept}, p.now); gone {
			continue
		}
		last := ""
		for _, s := range p.all {
			if s.Source == source && (s.Use || p.stands(s, was, p.now) != "") {
				last = max(last, s.Last)
			}
		}
		if was.Kept[source] != "" {
			last = min(last, was.Kept[source])
		}
		if p.lapsed(last) {
			continue
		}
		from = append(from, source)
		if p.now.names(source) || was.Kept[source] != "" {
			kept[source] = last
		}
	}
	if len(from) == 0 {
		return nil
	}
	slices.Sort(from)
	f.From, f.Kept = from, nil
	if len(kept) > 0 {
		f.Kept = kept
	}
	return &f
}

// touches compares what the agent reaches. When a list is only the first part of what
// it reaches, something can be in one and not in the other without a change.
func (p *pairing) touches() {
	added, removed := map[string][]string{}, map[string][]string{}
	cut := p.was.Cut || p.now.Cut
	known := inFormsOf(p.was.Touches, p.now.Touches)
	p.next.Touches = nil
	for _, f := range p.now.Touches {
		if i, there := slices.BinarySearchFunc(known, f, byFact); there {
			was := known[i]
			if was.Unnamed {
				for _, source := range was.From {
					p.namesOther(source)
				}
			}
			p.came = p.came || !slices.ContainsFunc(was.From, func(s string) bool { return was.Kept[s] == "" })
			f = *p.hold(f, was)
		} else {
			best, _ := p.chancesOf(p.known, p.now, f)
			if cut {
				best.why = cmp.Or(best.why, schema.WhyPartial)
			}
			if best.why == "" {
				added[f.Kind] = append(added[f.Kind], f.Value)
			} else {
				p.missing, p.came = append(p.missing, best), true
			}
			f = *p.hold(f, fact{})
		}
		p.next.Touches = append(p.next.Touches, f)
	}
	for _, f := range known {
		if _, there := slices.BinarySearchFunc(p.now.Touches, f, byFact); there {
			continue
		}
		switch gone, news, open := p.verdict(p.all, f, p.now); {
		case !gone:
			if held := p.keep(f, open); held != nil {
				p.next.Touches = append(p.next.Touches, *held)
			}
		case !news:
			p.missing = append(p.missing, reason{f.From[0], schema.WhyOtherVersion, false})
		case cut:
			p.missing = append(p.missing, reason{f.From[0], schema.WhyPartial, false})
		default:
			removed[f.Kind] = append(removed[f.Kind], f.Value)
		}
	}
	slices.SortFunc(p.next.Touches, byFact)
	for _, kind := range touchKinds {
		if len(added[kind])+len(removed[kind]) > 0 {
			p.facts = append(p.facts, schema.ChangedFact{Fact: kind, Added: added[kind], Removed: removed[kind]})
		}
	}
}

// inFormsOf is was with the name of each MCP server in the form that now has. Traces write
// a name in their own way, and the report takes the form of a source that has it as people
// wrote it, so the form depends on which sources a run reads. Two servers that a run lists
// side by side are two, however alike their names are, and so are two names of which
// neither is how traces write the other.
func inFormsOf(was, now []fact) []fact {
	// only gives the servers that list has and other does not, by how their names read.
	only := func(list, other []fact) map[string][]int {
		by := map[string][]int{}
		for i, f := range list {
			if _, both := slices.BinarySearchFunc(other, f, byFact); f.Kind == "mcp_server" && !both {
				words := servername.Words(f.Value)
				by[words] = append(by[words], i)
			}
		}
		return by
	}
	came := only(now, was)
	if len(came) == 0 {
		return was
	}
	out := slices.Clone(was)
	for words, went := range only(was, now) {
		for _, w := range went {
			n := slices.IndexFunc(came[words], func(c int) bool { return servername.TwoForms(was[w].Value, now[c].Value) })
			if n >= 0 {
				out[w].Value = now[came[words][n]].Value
				came[words] = slices.Delete(came[words], n, n+1)
			}
		}
	}
	slices.SortFunc(out, byFact)
	return out
}

// rating compares the band and the stage. Everything known of the agent goes into them,
// and a source that is missing, or that says something for the first time, can move them
// either way. So they are news only when all else is as it was. A stage is an exception:
// more sources can only raise it, so one that fell did fall. And what the sources do not
// name has no part in it.
//
// When a source was read worse than before and all of the agent is as it was, that read
// is as good as the one before it, and the next run is compared with it.
func (p *pairing) rating() {
	was, now := p.was, p.now
	differ := func(a, b string) bool { return a != "" && b != "" && a != b }
	band, stage := differ(was.Base, now.Base), differ(was.Stage, now.Stage)
	stays := !p.quiet && !p.dropped && (p.held || p.worse && (band || stage))
	band = band && was.Band != now.Band
	ofStage := slices.DeleteFunc(slices.Clone(p.maybe), func(r reason) bool { return r.why == schema.WhyNotNamed })
	ofBand := p.maybe
	if rose := slices.Index(bands, now.Base) > slices.Index(bands, was.Base); p.fresh() && !(rose && p.came || !rose && p.went) {
		ofBand = ofStage // what is named can only raise it
	}
	if stays {
		p.next.Band, p.next.Base, p.next.Stage = was.Band, was.Base, was.Stage
	} else {
		p.renewed()
		if band && len(ofBand) == 0 {
			p.facts, band = append(p.facts, schema.ChangedFact{Fact: schema.FactBand, Was: was.Band, Now: now.Band}), false
		}
		fell := slices.Index(stages, now.Stage) < slices.Index(stages, was.Stage) &&
			!slices.ContainsFunc(ofStage, func(r reason) bool { return r.why != schema.WhyFirstRead })
		if stage && (fell || len(ofStage) == 0) {
			p.facts, stage = append(p.facts, schema.ChangedFact{Fact: schema.FactStage, Was: was.Stage, Now: now.Stage}), false
		}
		p.next.Stage = cmp.Or(now.Stage, was.Stage)
	}
	if len(p.missing) > 0 {
		return
	}
	if band {
		p.missing = ofBand
	}
	if stage {
		p.missing = slices.Concat(p.missing, ofStage)
	}
}

// fresh reports whether the band that is known was worked out in the last run, from all
// that is known of the agent.
func (p *pairing) fresh() bool {
	return !slices.ContainsFunc(p.known, func(s sighting) bool {
		return s.Last != p.comparer.was.At || s.Lapsed || s.Basis != "" || s.Apart != ""
	})
}

// renewed notes that the band and the stage that are kept are the ones of this run, so
// they are worked out from what is seen now, as it was read now, and from nothing else.
func (p *pairing) renewed() {
	mark := func(list, now []sighting) {
		for i := range list {
			s := &list[i]
			if at(now, *s) < 0 {
				s.Apart = schema.WhyFirstRead
				continue
			}
			s.renew()
			s.Apart = ""
		}
	}
	mark(p.next.Seen, p.now.Seen)
	mark(p.next.Also, p.now.Also)
}

// prune leaves out what only sources say that no longer know the agent.
func (a *agent) prune() {
	left := func(f fact) *fact {
		f.From = slices.DeleteFunc(slices.Clone(f.From), func(s string) bool { return !a.names(s) })
		if len(f.From) == 0 {
			return nil
		}
		if f.Kept != nil {
			f.Kept = maps.Clone(f.Kept)
			maps.DeleteFunc(f.Kept, func(s, _ string) bool { return !slices.Contains(f.From, s) })
		}
		return &f
	}
	if a.Owner != nil {
		a.Owner = left(*a.Owner)
	}
	var touches []fact
	for _, f := range a.Touches {
		if f := left(f); f != nil {
			touches = append(touches, *f)
		}
	}
	a.Touches = touches
}

func (c *comparer) goneAgent(a *agent) schema.GoneAgent {
	g := schema.GoneAgent{ID: a.ID, Name: a.Name, AgentType: a.Type, Devices: a.Devices, Repo: a.Repo, Band: a.Band, Sources: sourcesOf(a.Seen)}
	if a.Owner != nil {
		g.Owner = a.Owner.Value
	}
	for _, s := range a.Seen {
		g.LastSeen = max(g.LastSeen, s.Last)
	}
	g.LastSeen = min(g.LastSeen, c.at)
	return g
}

// top is the reason a person can do most about.
func top(open []reason) reason {
	return slices.MinFunc(open, func(a, b reason) int {
		return cmp.Or(cmp.Compare(slices.Index(schema.ChangeWhys, a.why), slices.Index(schema.ChangeWhys, b.why)), cmp.Compare(a.source, b.source))
	})
}

func (c *comparer) count(r reason) *schema.NotCompared {
	r.use = false
	if c.counts[r] == nil {
		c.counts[r] = &schema.NotCompared{Source: r.source, Why: r.why}
	}
	return c.counts[r]
}

// notChecked is the counts, by source, and for each the reasons a person can do
// most about first.
func (c *comparer) notChecked() []schema.NotCompared {
	var out []schema.NotCompared
	for _, n := range c.counts {
		out = append(out, *n)
	}
	slices.SortFunc(out, func(a, b schema.NotCompared) int {
		return cmp.Or(cmp.Compare(a.Source, b.Source), cmp.Compare(slices.Index(schema.ChangeWhys, a.Why), slices.Index(schema.ChangeWhys, b.Why)))
	})
	return out
}

// oldest is the last time that one of the places this run read was read, the one
// that is longest ago. It is this run's own time when none was read before.
func (c *comparer) oldest() string {
	first := c.at
	for source, r := range c.reads {
		for _, p := range r.Places {
			last := ""
			for _, o := range c.was.Reads {
				if o.Source == source && slices.Contains(o.Places, p) {
					last = max(last, o.Last)
				}
			}
			if last != "" {
				first = min(first, last)
			}
		}
	}
	return first
}

// nextReads is every read to keep: this run's, and the ones before it that say
// more than this run's of what they read. The last time that something was read in full
// is forgotten with the agents that were seen then.
func (c *comparer) nextReads() []read {
	out := []read{}
	for _, r := range c.reads {
		out = append(out, r)
	}
	all := func(places, these []Place) bool {
		return !slices.ContainsFunc(these, func(p Place) bool { return !has(places, p) })
	}
	for _, o := range c.was.Reads {
		if c.lapsed(o.Full) {
			o.Full = ""
		}
		i := slices.IndexFunc(out, func(r read) bool { return r.Source == o.Source && r.Last == c.at && all(r.Places, o.Places) })
		switch {
		case i >= 0 && all(o.Places, out[i].Places):
			out[i].Full = max(out[i].Full, o.Full)
		case i >= 0 && (out[i].Full != "" || o.Full == ""), c.lapsed(o.Last):
		default:
			out = append(out, o)
		}
	}
	slices.SortFunc(out, func(a, b read) int {
		return cmp.Or(cmp.Compare(a.Source, b.Source), slices.Compare(a.Places, b.Places))
	})
	return out
}
