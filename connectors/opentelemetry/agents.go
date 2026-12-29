package opentelemetry

import (
	"cmp"
	"regexp"
	"slices"
	"strings"

	"github.com/trustabl/shadow-ai/connectors/internal/workloads"
	"github.com/trustabl/shadow-ai/schema"
)

// resource is what a batch says about the program that sent its spans.
type resource struct {
	service, namespace string
	mainAgent          string
	environment        string
	// place is the key of the workload or the runtime it runs in, or "". Other
	// sources give their agents the same key.
	place string
	image string // the key of its image, or ""
	repo  string // the key of its repository, or ""
}

// unknownService is what an SDK calls a service nobody named, with the name of
// the program after it at times. It names nothing.
const unknownService = "unknown_service"

// agentCoreRuntime finds an Amazon Bedrock AgentCore runtime's ARN at the start
// of a resource's id. An endpoint of the runtime can follow it.
var agentCoreRuntime = regexp.MustCompile(`^arn:aws[a-z-]*:bedrock-agentcore:[a-z0-9-]+:[0-9]{12}:runtime/[A-Za-z0-9_-]+`)

var imageDigest = regexp.MustCompile(`@(sha256:[0-9a-f]{64})$`)

func readResource(a attributes) resource {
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
	return r
}

// span as it is kept: what ties it to other spans, and what it said.
type kept struct {
	parent   spanID
	hasAbove bool
	resource int32 // an index into store.resources
	said     int32 // an index into store.sayings
	end      int64 // in nanoseconds since 1970, or 0
}

// store holds the spans of a run. Spans repeat what they say and where they come
// from, so each of those is kept once.
type store struct {
	limits    limits
	spans     []kept
	index     map[spanID]int32
	resources distinct[resource]
	sayings   distinct[said]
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

// add keeps the spans of one line. A span that is there already is not kept
// again: an export can be tried twice, and a rotated file can be copied. It
// returns false when no more fit.
func (s *store) add(batches []resourceSpans) bool {
	if s.index == nil {
		s.index = map[spanID]int32{}
	}
	for _, b := range batches {
		from := s.resources.of(readResource(b.Resource.Attributes))
		for _, scope := range b.Scopes {
			for _, sp := range scope.Spans {
				id := idOf(sp.TraceID, sp.ID)
				if _, twice := s.index[id]; twice {
					continue
				}
				if len(s.spans) >= s.limits.spans {
					return false
				}
				s.index[id] = int32(len(s.spans))
				s.spans = append(s.spans, kept{
					parent:   idOf(sp.TraceID, sp.ParentID),
					hasAbove: sp.ParentID != "",
					resource: from,
					said:     s.sayings.of(read(sp.Attributes, sp.Kind)),
					end:      max(sp.End.int(), sp.Start.int()),
				})
			}
		}
	}
	return true
}

// identity tells agents apart: where they run when the traces say it, their
// service and their name.
type identity struct{ place, namespace, service, name string }

type agent struct {
	identity
	// named is false for a run whose spans do not name the agent, which then
	// has its service's name.
	named bool
	// top is true when the agent was seen working for no other agent of the
	// same place.
	top      bool
	arn      string
	spans    int   // how many of its spans say something
	resource int32 // the newest of its service that sent one
	seen     int64 // the newest end of one
	uses     [useKinds]map[string]bool
}

func (a *agent) in(r resource) bool {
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

// The owner of a span is an index of an agent, or one of these.
const (
	none    = int32(-1) // it belongs to no agent
	unset   = int32(-2)
	several = int32(-3) // of a workflow with the runs of more than one agent
)

// tally counts spans. Each span is in one of tied, untied and unknown. The lost are
// the untied that say something the report does not: that something was used, or
// that an agent ran.
type tally struct{ read, tied, untied, unknown, lost int }

// agents ties each span to its agent, and gives the agents with what their spans
// used.
func (s *store) agents() ([]*agent, tally) {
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

	// ownerOf is the agent of a span, given the agent of the span above it: the
	// one it names, else the nearest above, else the only one of the workflow it
	// is. Another service's agent stands above it too, unless the span's own
	// service says which agent it is.
	ownerOf := func(i, above int32) int32 {
		sp := s.spans[i]
		what, from := s.sayings.all[sp.said], s.resources.all[sp.resource]
		id := identity{from.place, from.namespace, from.service, what.agent}
		switch {
		case what.agent != "":
			if above != none && all[above].identity == id {
				return above
			}
			return find(id, true, sp, above)
		case above != none && all[above].in(from):
			return above
		case from.mainAgent != "":
			id.name = from.mainAgent
			return find(id, true, sp, above)
		case what.run && from.service != "":
			id.name = from.service
			return find(id, false, sp, above)
		}
		if only, ok := inside[i]; ok && only != several && above == none {
			return only
		}
		return above
	}

	owners := slices.Repeat([]int32{unset}, len(s.spans))
	var path []int32
	walk := func() {
		for i := range s.spans {
			// Up to the first span whose agent is known, then back down. A loop
			// of parents ends where it began.
			path = path[:0]
			at, ok := int32(i), true
			for ok && owners[at] == unset {
				owners[at] = none
				path = append(path, at)
				at, ok = s.above(at)
			}
			owner := none
			if ok {
				owner = owners[at]
			}
			for _, n := range slices.Backward(path) {
				owner = ownerOf(n, owner)
				owners[n] = owner
			}
		}
	}
	walk()

	// LangGraph puts an agent's tools beside its runs, under the graph. So a
	// workflow with one agent in it is that agent's, and so is what is under it.
	for i, n := range owners {
		if n == none {
			continue
		}
		for at, ok := s.above(int32(i)); ok && owners[at] == none && s.sayings.all[s.spans[at].said].known &&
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
		for i, n := range owners {
			if n == none {
				owners[i] = unset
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

	count := tally{read: len(s.spans)}
	for i, sp := range s.spans {
		what := s.sayings.all[sp.said]
		switch {
		case !what.known:
			count.unknown++
			continue
		case owners[i] == none:
			count.untied++
			if _, around := inside[int32(i)]; what.uses != ([useKinds]string{}) || what.run && !around {
				count.lost++
			}
			continue
		}
		count.tied++
		s.credit(all[owners[i]], sp, what)
	}

	// A run with no name around the runs of named agents is no agent of its own:
	// OpenInference writes one around each trace of the OpenAI Agents SDK.
	hasNamed := map[identity]bool{}
	for _, a := range all {
		if a.named {
			hasNamed[identity{a.place, a.namespace, a.service, ""}] = true
		}
	}
	all = slices.DeleteFunc(all, func(a *agent) bool {
		return a.spans == 0 || !a.named && a.idle() && hasNamed[identity{a.place, a.namespace, a.service, ""}]
	})
	return all, count
}

// above is the span above a span, when it is here.
func (s *store) above(i int32) (int32, bool) {
	if !s.spans[i].hasAbove {
		return 0, false
	}
	at, ok := s.index[s.spans[i].parent]
	return at, ok
}

// credit adds what one of its spans says to an agent.
func (s *store) credit(a *agent, sp kept, what said) {
	from := s.resources.all[sp.resource]
	// Another service's span says what the agent used, not where it runs.
	if a.in(from) && sp.end > a.seen {
		a.resource = sp.resource
	}
	a.spans++
	a.seen = max(a.seen, sp.end)
	if what.arn != "" && what.agent == a.name && a.in(from) {
		a.arn = what.arn
	}
	if what.served && what.uses[useServer] == "" && !a.in(from) {
		what.uses[useServer] = from.service
	}
	for kind, name := range what.uses {
		if name == "" {
			continue
		}
		if a.uses[kind] == nil {
			a.uses[kind] = map[string]bool{}
		}
		a.uses[kind][name] = true
	}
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
		cmp.Compare(id.service, other.service), cmp.Compare(id.name, other.name))
}
