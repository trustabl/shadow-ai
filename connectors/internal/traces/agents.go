package traces

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/trustabl/shadow-ai/connectors/internal/workloads"
	"github.com/trustabl/shadow-ai/schema"
	"github.com/trustabl/shadow-ai/signatures"
)

// resource is what a batch says about the program that sent its spans.
type resource struct {
	service, namespace string
	mainAgent          string
	environment        string
	// place is the key of the workload or the runtime it runs in, or "". Other
	// sources give their agents the same key.
	place string
	// deployed is true for a program that runs in a cluster or a runtime, and not on a
	// person's machine. It can say so without all that a place needs.
	deployed bool
	image    string // the key of its image, or ""
	repo     string // the key of its repository, or ""
	// maker is the coding agent that gives its service this name, or nil, as it is for a
	// program that is deployed. program is the same one when its own tracer wrote the
	// spans, and session the session they are of when sessions are told apart.
	maker, program *signatures.Product
	session        SessionID
}

// SessionID tells the sessions of all coding agents apart. It is a hash, and the zero
// one is of a session that has no id.
type SessionID [16]byte

// SessionOf is the session that a coding agent gives this id, in its spans and in its
// log records.
func SessionOf(p *signatures.Product, id string) (s SessionID) {
	if id != "" {
		sum := sha256.Sum256([]byte(p.ID + "\x00" + id))
		copy(s[:], sum[:])
	}
	return s
}

// unknownService is what an SDK calls a service nobody named, with the name of
// the program after it at times. It names nothing.
const unknownService = "unknown_service"

// agentCoreRuntime finds an Amazon Bedrock AgentCore runtime's ARN at the start
// of a resource's id. An endpoint of the runtime can follow it.
var agentCoreRuntime = regexp.MustCompile(`^arn:aws[a-z-]*:bedrock-agentcore:[a-z0-9-]+:[0-9]{12}:runtime/[A-Za-z0-9_-]+`)

var imageDigest = regexp.MustCompile(`@(sha256:[0-9a-f]{64})$`)

func readResource(a attributes, b *signatures.Bundle) resource {
	r := resource{
		service:     a.one(resService),
		namespace:   a.one(resNamespace),
		mainAgent:   a.one(resMainAgent),
		environment: a.first(resEnvironment, resEnvironment0),
		place:       agentCoreRuntime.FindString(a.one(resCloudID)),
	}
	if strings.HasPrefix(r.service, unknownService) {
		r.service = ""
	}
	if r.place == "" {
		cluster, namespace, container := a.one(resCluster), a.one(resK8sNamespace), a.one(resContainer)
		for _, w := range workloadKinds {
			if name := a.one(w.attr); name != "" && cluster != "" && namespace != "" && container != "" {
				r.place = "resource:" + workloads.Resource("kubernetes", cluster, namespace, w.kind, name, container)
				break
			}
		}
	}
	r.deployed = r.place != "" || a.first(inCluster...) != ""
	if _, ok := schema.ParseKey(r.place); !ok {
		r.place = ""
	}
	for _, image := range a[resImages] {
		if m := imageDigest.FindStringSubmatch(image); m != nil {
			r.image = "image:" + m[1]
			break
		}
	}
	if repo, ok := schema.RepoName(a.one(resRepo)); ok {
		r.repo = "repo:" + repo
	}
	if !r.deployed {
		r.maker, _ = b.MatchService(r.service)
	}
	return r
}

// Program is a program that sent something else than spans, as its resource describes
// it.
type Program struct{ about resource }

// ProgramOf reads the attributes of a resource as OTLP JSON has them, those on the
// allowlist for spans.
func ProgramOf(resource []byte, b *signatures.Bundle) Program {
	var a attributes
	_ = a.UnmarshalJSON(resource) // it returns none
	return Program{readResource(a, b)}
}

// Is tells whether the program is the coding agent p as people use it. An agent that a
// company builds with p has a name of its own or is deployed.
func (a Program) Is(p *signatures.Product, b *signatures.Bundle) bool {
	return !a.about.deployed && (a.about.service == "" || b.OwnService(p, a.about.service))
}

// span as it is kept: what ties it to other spans, and what it said.
type kept struct {
	parent   spanID
	hasAbove bool
	resource int32 // an index into Spans.resources
	said     int32 // an index into Spans.sayings
	end      int64 // in nanoseconds since 1970, or 0
}

// Spans holds the spans of a run. Spans repeat what they say and where they come
// from, so each of those is kept once.
type Spans struct {
	// BySession tells the sessions of coding agents apart, for a source that can know
	// whose each is. Without it a coding agent is one agent, whoever ran it.
	BySession bool

	limits    Limits
	bundle    *signatures.Bundle
	spans     []kept
	index     map[spanID]int32
	resources distinct[resource]
	sayings   distinct[said]
	told      []told
}

// told is a run of a program that something else than its spans tells of.
type told struct {
	about   resource
	seen    int64 // in nanoseconds since 1970
	servers []string
}

// distinct holds each value once and numbers it.
type distinct[T comparable] struct {
	all   []T
	index map[T]int32
}

func (d *distinct[T]) of(v T) int32 {
	i, ok := d.index[v]
	if !ok {
		if d.index == nil {
			d.index = map[T]int32{}
		}
		i = int32(len(d.all))
		d.all = append(d.all, v)
		d.index[v] = i
	}
	return i
}

// New returns an empty holder with the limits. The bundle has the tracers of coding
// agents.
func New(l Limits, b *signatures.Bundle) *Spans { return &Spans{limits: l, bundle: b} }

// Add keeps the spans of one batch that was written last at written, the newest
// batch first. A span that is there already is not kept again: an export can be
// tried twice, a rotated file can be copied, and a store gives a trace for each
// service in it. It returns false when no more fit.
func (s *Spans) Add(batches []ResourceSpans, written time.Time) bool {
	if s.index == nil {
		s.index = map[spanID]int32{}
	}
	for _, b := range batches {
		sender := readResource(b.Resource.Attributes, s.bundle)
		for _, scope := range b.Scopes {
			from, r := unset, sender
			if r.maker != nil {
				r.program, _ = s.bundle.MatchTracer(scope.Scope.Name, r.service)
			}
			for _, sp := range scope.Spans {
				id := idOf(sp.TraceID, sp.ID)
				if _, twice := s.index[id]; twice {
					continue
				}
				if len(s.spans) >= s.limits.Spans || len(s.sayings.all)+len(s.resources.all) >= s.limits.Sayings {
					return false
				}
				if r.program != nil && s.BySession {
					id := cmp.Or(sp.Attributes.first(sessionID, genConversation), b.Resource.Attributes.one(sessionID))
					r.session, from = SessionOf(r.program, id), unset
				}
				if from == unset {
					from = s.resources.of(r)
				}
				end := max(sp.End.int(), sp.Start.int())
				if end < earliest.UnixNano() {
					end = written.UnixNano() // no usable time, and what it came in is no older than its spans
				}
				s.index[id] = int32(len(s.spans))
				s.spans = append(s.spans, kept{
					parent:   idOf(sp.TraceID, sp.ParentID),
					hasAbove: sp.ParentID != "",
					resource: from,
					said:     s.sayings.of(read(sp.Attributes, sp.Kind)),
					end:      end,
				})
			}
		}
	}
	return true
}

// AddRun adds a run of a program that something else than its spans tells of: when it
// was last seen, in nanoseconds since 1970, and the MCP servers it has. Its agent is
// the one that the spans show, so with both there is one.
func (s *Spans) AddRun(p Program, seen int64, servers []string) {
	s.told = append(s.told, told{p.about, seen, servers})
}

// identity tells agents apart: where they run when the traces say it, their
// service and their name. A coding agent has those of its program instead, whatever
// its spans call it, and its session.
type identity struct {
	place, namespace, service, name string
	program                         *signatures.Product
	session                         SessionID
}

type agent struct {
	identity
	// named is false for a run whose spans do not name the agent, which then
	// has its service's name, and for a coding agent.
	named bool
	// top is true when the agent was seen working for no other agent of the
	// same place.
	top bool
	// works is true when its own service shows it at work, and not only calls to it.
	// Without that the agent can run elsewhere.
	works    bool
	arn      string // the newest that its own spans give as its id
	spans    int    // how many of its spans say something
	resource int32  // the newest of its service that sent one
	seen     int64  // the newest end of one
	uses     [useKinds]map[string]bool
	told     map[string]bool // the MCP servers in its log records
}

func (a *agent) in(r resource) bool {
	if a.program != nil {
		return a.program == r.maker
	}
	return a.place == r.place && a.namespace == r.namespace && a.service == r.service
}

func (a *agent) idle() bool {
	for _, u := range a.uses {
		if len(u) > 0 {
			return false
		}
	}
	return true
}

// tie is the agent a span belongs to and, for a span of none, the only agent of
// the workflow it is in. Each is an index of an agent, or one of these.
type tie struct{ owner, around int32 }

const (
	none    = int32(-1)
	unset   = int32(-2)
	several = int32(-3) // a workflow has the runs of more than one agent
)

// tally counts spans. Each span is in one of tied, untied and unknown. The lost are
// the untied that say something the report does not: that something was used, or
// that an agent ran.
type tally struct{ read, tied, untied, unknown, lost int }

// agents ties each span to its agent, and gives the agents with what their spans
// used.
func (s *Spans) agents() ([]*agent, tally) {
	var all []*agent
	numbers := map[identity]int32{}
	type handover struct {
		from identity
		to   int32
	}
	handovers := map[handover]bool{}
	find := func(id identity, named bool, sp kept, above int32) int32 {
		n, ok := numbers[id]
		if !ok {
			n = int32(len(all))
			numbers[id] = n
			all = append(all, &agent{identity: id, resource: sp.resource})
		}
		a := all[n]
		a.named = a.named || named
		if above != none && all[above].named && all[above].place == a.place {
			return n
		}
		if after := s.sayings.all[sp.said].after; after != "" {
			from := id
			from.name = after
			handovers[handover{from, n}] = true
		} else {
			a.top = true
		}
		return n
	}

	// inside gives a workflow the agent whose runs are in it, or several. A
	// workflow is a span that is no agent's, with the run of an agent under it.
	inside := map[int32]int32{}

	// tieOf ties a span, given the tie of the span above it. Its agent is the one
	// it names, else the nearest above. Another service's agent stands above it
	// too, unless the span's own service says which agent it is.
	tieOf := func(i int32, above tie) tie {
		sp, over := s.spans[i], above.owner
		what, from := s.sayings.all[sp.said], s.resources.all[sp.resource]
		id := identity{place: from.place, namespace: from.namespace, service: from.service, name: what.agent}
		switch {
		// Below a run of its own program a span is that run's, whichever tracer wrote it
		// and whatever it calls itself.
		case over != none && all[over].program != nil && all[over].in(from) && (from.session == all[over].session || from.session == SessionID{}):
			return above
		// A coding agent, unless another agent runs it: that one is built with its SDK,
		// or uses it as a tool, and its spans are read as those of any program.
		case from.program != nil && (over == none || all[over].program != nil):
			id = identity{service: from.program.ID, name: from.program.Name, program: from.program, session: from.session}
			return tie{find(id, false, sp, over), none}
		case what.agent != "":
			if over != none && all[over].identity == id {
				return above
			}
			return tie{find(id, true, sp, over), none}
		case over != none && all[over].in(from):
			return above
		case from.mainAgent != "":
			id.name = from.mainAgent
			return tie{find(id, true, sp, over), none}
		case what.run && from.service != "":
			id.name = from.service
			return tie{find(id, false, sp, over), none}
		case over != none:
			return above
		}
		if only, ok := inside[i]; ok {
			above.around = only
		} else if what.run {
			above.around = none // the run of another agent, which nothing names
		}
		// LangGraph puts an agent's tools beside its runs, under the graph. So a
		// tool called there is the agent's, when the graph has no other. A model
		// or data used there is the graph's own: the agent's are in its runs.
		if above.around >= 0 && (what.uses[useTool] != "" || what.uses[useServer] != "") {
			above.owner = above.around
		}
		return above
	}

	ties := slices.Repeat([]tie{{unset, none}}, len(s.spans))
	var path []int32
	walk := func() {
		for i := range s.spans {
			// Up to the first span that is tied, then back down. A loop of
			// parents ends where it began.
			path = path[:0]
			at, ok := int32(i), true
			for ok && ties[at].owner == unset {
				ties[at].owner = none
				path = append(path, at)
				at, ok = s.above(at)
			}
			t := tie{none, none}
			if ok {
				t = ties[at]
			}
			for _, n := range slices.Backward(path) {
				t = tieOf(n, t)
				ties[n] = t
			}
		}
	}
	walk()

	for i, t := range ties {
		n := t.owner
		if n == none {
			continue
		}
		for at, ok := s.above(int32(i)); ok && ties[at].owner == none && s.sayings.all[s.spans[at].said].known &&
			all[n].in(s.resources.all[s.spans[at].resource]); at, ok = s.above(at) {
			if held, some := inside[at]; !some {
				inside[at] = n
			} else if held == n || held == several {
				break // and so is each workflow above
			} else {
				inside[at] = several
			}
		}
	}
	if len(inside) > 0 {
		for i := range ties {
			if ties[i].owner == none {
				ties[i].owner = unset
			}
		}
		walk()
	}

	// The OpenAI Agents SDK runs the agent that takes over beside the one that
	// handed over, which stands above it all the same when it is known here.
	for h := range handovers {
		if _, known := numbers[h.from]; !known {
			all[h.to].top = true
		}
	}

	var count tally
	for i, sp := range s.spans {
		what, n := s.sayings.all[sp.said], ties[i].owner
		count.read++
		ofProgram := n != none && all[n].program != nil && all[n].in(s.resources.all[sp.resource])
		switch {
		case !what.known && !ofProgram:
			count.unknown++
			continue
		case n == none:
			used := what.uses != [useKinds]string{}
			if !used && ties[i].around >= 0 {
				count.tied++ // a step of the workflow around one agent
				continue
			}
			count.untied++
			if _, wraps := inside[int32(i)]; used || what.run && !wraps {
				count.lost++
			}
			continue
		}
		count.tied++
		s.credit(all[n], int32(i), what)
	}

	// A run with no name around the runs of named agents is no agent of its own:
	// OpenInference writes one around each trace of the OpenAI Agents SDK.
	hasNamed := map[identity]bool{}
	for _, a := range all {
		if a.named {
			hasNamed[identity{place: a.place, namespace: a.namespace, service: a.service}] = true
		}
	}
	all = slices.DeleteFunc(all, func(a *agent) bool {
		return a.spans == 0 || !a.named && a.program == nil && a.idle() &&
			hasNamed[identity{place: a.place, namespace: a.namespace, service: a.service}]
	})
	all, nameless := s.addTold(all)
	count.lost += nameless
	return all, count
}

// addTold gives each told run to its agent, after those that the spans show. The second
// result counts the runs of an agent that has no name.
//
// A told run does not say which agent it is of. It is the one with the name of its
// program, else the one that the spans show in its workload or, when it does not say
// where it runs, in its service. Where they show several, it is the one that works for
// no other. When that is not one agent, the run is an agent of its own, so that its MCP
// servers are in the report.
func (s *Spans) addTold(all []*agent) ([]*agent, int) {
	type home struct{ place, namespace, service string }
	named := map[identity]*agent{}
	// only has the agent of each home and first the one there that works for no other,
	// or nil where there are several.
	only, first := map[home]*agent{}, map[home]*agent{}
	add := func(to map[home]*agent, h home, a *agent) {
		if _, some := to[h]; some {
			a = nil
		}
		to[h] = a
	}
	for _, a := range all {
		named[a.identity] = a
		if a.program != nil {
			continue
		}
		for _, h := range []home{{place: a.place}, {namespace: a.namespace, service: a.service}} {
			add(only, h, a)
			if a.top {
				add(first, h, a)
			}
		}
	}

	nameless := 0
	for _, run := range s.told {
		from := run.about
		id := identity{place: from.place, namespace: from.namespace, service: from.service, name: cmp.Or(from.mainAgent, from.service)}
		a, others := named[id], false
		if a == nil && (from.place != "" || from.service != "") {
			h := home{place: from.place}
			if from.place == "" {
				h = home{namespace: from.namespace, service: from.service}
			}
			a = cmp.Or(only[h], first[h])
			_, others = only[h]
		}
		switch {
		case a != nil:
		case others && len(run.servers) == 0:
			continue // it is one of them, and says nothing else
		case id.name == "":
			nameless++
			continue
		default:
			// It is not top: what the spans show there keeps the key of the place.
			a = &agent{identity: id, resource: s.resources.of(from), works: true}
			all, named[id] = append(all, a), a
		}
		// The spans say more of where the agent runs, so theirs is kept.
		if a.spans == 0 && run.seen > a.seen {
			a.resource = s.resources.of(from)
		}
		a.seen = max(a.seen, run.seen)
		if a.told == nil {
			a.told = map[string]bool{}
		}
		for _, name := range run.servers {
			a.told[name] = true
		}
	}
	return all, nameless
}

// above is the span above a span, when it is here.
func (s *Spans) above(i int32) (int32, bool) {
	if !s.spans[i].hasAbove {
		return 0, false
	}
	at, ok := s.index[s.spans[i].parent]
	return at, ok
}

// saysServer tells whether the call that an MCP server's span answers says which
// server it went to. Spans of the connection can stand between the two.
func (s *Spans) saysServer(i int32) bool {
	for range 10 {
		at, ok := s.above(i)
		if !ok {
			return false
		}
		if what := s.sayings.all[s.spans[at].said]; what.known {
			return what.uses[useServer] != "" && what.uses[useServer] != unusable
		}
		i = at
	}
	return false
}

// credit adds what its span i says to an agent.
func (s *Spans) credit(a *agent, i int32, what said) {
	sp := s.spans[i]
	from := s.resources.all[sp.resource]
	// Another service's span says what the agent used, not where it runs.
	if a.in(from) && sp.end > a.seen {
		a.resource = sp.resource
	}
	a.works = a.works || a.in(from) && !what.called
	a.spans++
	a.seen = max(a.seen, sp.end)
	if a.arn == "" && what.agent == a.name && a.in(from) {
		a.arn = what.arn // the first is the newest
	}
	// One server has one name: its service's only when the call gives none.
	if what.served && what.uses[useServer] == "" && !a.in(from) && !s.saysServer(i) {
		what.uses[useServer] = from.service
	}
	for kind, name := range what.uses {
		if name != "" {
			a.use(kind, name)
		}
	}
}

func (a *agent) use(kind int, name string) {
	if a.uses[kind] == nil {
		a.uses[kind] = map[string]bool{}
	}
	a.uses[kind][name] = true
}

// newest keeps the agents seen last, up to most, and tells whether any was left
// out.
func newest(all []*agent, most int) ([]*agent, bool) {
	slices.SortFunc(all, func(a, b *agent) int {
		return cmp.Or(cmp.Compare(b.seen, a.seen), a.compare(b.identity))
	})
	if len(all) <= most {
		return all, false
	}
	return all[:most], true
}

func (id identity) compare(other identity) int {
	return cmp.Or(cmp.Compare(id.place, other.place), cmp.Compare(id.namespace, other.namespace),
		cmp.Compare(id.service, other.service), cmp.Compare(id.name, other.name), bytes.Compare(id.session[:], other.session[:]))
}
