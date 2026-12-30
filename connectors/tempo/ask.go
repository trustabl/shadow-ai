package tempo

import (
	"cmp"
	"context"
	"errors"
	"iter"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connectors/internal/traces"
	"github.com/trustabl/shadow-ai/connectors/internal/tracestore"
)

// The paths this connector reads, all with GET.
const (
	pathValues = "/api/v2/search/tag/{tag}/values"
	pathSearch = "/api/search"
	pathTrace  = "/api/v2/traces/{id}"
)

// oneQuestion is the longest time a question may cover, unless Tempo is set up
// otherwise.
const oneQuestion = 7 * 24 * time.Hour

var errNoAPI = connector.Problemf(connector.CodeProviderError, "there is no Tempo API at the url setting. "+
	"Check its host and path, and that Tempo is version 2.6 or later")

// explain words what Tempo refuses because of a setting.
func explain(status int, answer string) *connector.Problem {
	switch {
	case strings.Contains(answer, "no org id"):
		return connector.Problemf(connector.CodeNotConnected, "the server keeps traces by tenant and none is set. Give its id in the tenant setting")
	case status == http.StatusBadRequest && strings.Contains(answer, "range specified by start and end exceeds"):
		return connector.Problemf(connector.CodeNotConnected, "the server does not let a question cover this many days. Give a smaller number in the days setting")
	}
	return nil
}

const serviceName = "service.name"

func equals(attribute, value string) string { return attribute + " = " + strconv.Quote(value) }

// question asks for the traces of one agent in one service, or of the runs in a
// service that need not have a name.
type question struct {
	where []string // what a span must meet, all of it
	agent string   // the agent's name, unless it is about any run
	loose bool     // the name may be of an agent in another service: see values
	turn  int      // its place among the questions about its service
	found []found  // the traces to read, the newest first
	more  bool     // there are others
	none  bool     // the server was asked, and gave no trace
}

// found is a trace that a search gave.
type found struct {
	id   string
	last time.Time // when it ended, as far as the search knows
}

// questions are one for each agent, by its service and its name. When nothing in the
// store names an agent, there is one for any trace, which tells an empty store from
// one with no agents.
func (p *pass) questions(ctx context.Context) []*question {
	var all []*question
	services := 0
	for _, sign := range traces.Signs {
		scope, attributes := "span.", sign.Names
		if sign.Resource {
			scope = "resource."
		}
		is := scope + sign.Attribute + ` =~ ".+"`
		if sign.Value != "" {
			is = equals(scope+sign.Attribute, sign.Value)
		} else {
			attributes = []string{sign.Attribute}
		}
		for _, service := range p.values(ctx, "resource.", serviceName, is) {
			if services++; services > p.limits.asks {
				p.out.AddGap(GapNotLookedFor, connector.CodeLimitReached)
				break
			}
			where := []string{equals("resource."+serviceName, service)}
			if sign.Value != "" {
				where = append(where, is)
			}
			var names []string
			for _, attribute := range attributes {
				for _, name := range p.values(ctx, scope, attribute, where...) {
					if slices.Contains(names, name) {
						continue // the question about any run finds what only this attribute names
					}
					all = append(all, &question{where: slices.Concat(where, []string{equals(scope+attribute, name)}), agent: name,
						loose: strings.ContainsAny(service, unread), turn: len(names)})
					names = append(names, name)
				}
			}
			if sign.Value != "" {
				all = append(all, &question{where: where, turn: len(names)})
			}
			all = p.first(all)
		}
	}
	if len(all) == 0 {
		return []*question{{}}
	}
	return all
}

// first are the questions that one run asks. The first of each service come first, so a
// service with many does not keep those of another out.
func (p *pass) first(all []*question) []*question {
	slices.SortStableFunc(all, func(a, b *question) int { return cmp.Compare(a.turn, b.turn) })
	if len(all) > p.limits.asks {
		all = all[:p.limits.asks]
		p.out.AddGap(GapNotLookedFor, connector.CodeLimitReached)
	}
	return all
}

// stretches cuts the time to read into pieces, the newest first. They are as long as
// those given, and after that as long as a question may be.
func (p *pass) stretches(long ...time.Duration) iter.Seq2[time.Time, time.Time] {
	return func(yield func(from, to time.Time) bool) {
		for to := p.to; to.After(p.from); {
			long = append(long, oneQuestion)
			from := to.Add(-long[0])
			if long = long[1:]; from.Before(p.from) {
				from = p.from
			}
			if !yield(from, to) {
				return
			}
			to = from
		}
	}
}

func about(where []string, from, to time.Time) url.Values {
	return url.Values{
		"q":     {"{ " + strings.Join(where, " && ") + " }"},
		"start": {strconv.FormatInt(from.Unix(), 10)},
		"end":   {strconv.FormatInt(to.Unix(), 10)},
	}
}

// fullList is close to what one list of values holds at most, in bytes, unless Tempo is
// set up otherwise: 1 MB of values and their types. It leaves out the rest and does not
// say so.
const fullList = 990_000

// unread are the characters in a value that can keep Tempo from reading a condition of a
// list. Older versions pass over one with a space.
const unread = " |{}"

// values lists the names that an attribute holds on the spans that meet the conditions,
// and stops at one more than a run can look for. Tempo gives what the attribute holds on
// any span when it cannot read the conditions, so a name in the list may be of none.
func (p *pass) values(ctx context.Context, scope, attribute string, where ...string) []string {
	var all []string
	for from, to := range p.stretches() {
		if p.over != "" || len(all) > p.limits.asks {
			break
		}
		type value struct {
			Value string `json:"value"`
		}
		var answer struct {
			Values []value `json:"tagValues"`
		}
		err := p.server.Get(ctx, strings.Replace(pathValues, "{tag}", scope+attribute, 1), pathValues, about(where, from, to), &answer)
		if p.out.Read == 0 && (errors.Is(err, tracestore.ErrNotJSON) || connector.IsStatus(err, http.StatusNotFound)) {
			err = errNoAPI
		}
		if err != nil {
			p.miss(ctx, GapNotLookedFor, err)
			break
		}
		p.misses = 0
		p.out.Read++
		slices.SortFunc(answer.Values, func(a, b value) int { return strings.Compare(a.Value, b.Value) })
		size := 0
		for _, v := range answer.Values {
			size += len("string") + len(v.Value)
			switch {
			case len(v.Value) > traces.MaxText:
				p.out.AddGap(connector.GapValuesLeftOut, connector.CodeValuesLeftOut)
			case len(all) <= p.limits.asks && traces.CanName(attribute, v.Value) && !slices.Contains(all, v.Value):
				all = append(all, v.Value)
			}
		}
		if size >= fullList {
			p.out.AddGap(GapNotLookedFor, connector.CodeLimitReached)
		}
	}
	return all
}

// find looks for the newest traces of a question. Tempo gives the first ones it comes
// upon, which need not be the newest. So the last hour is searched first, then the last
// day, then the last week, and then the rest, until there are enough. Tempo files a trace
// that was sent late under the time it came, so a question about the last day or week is
// about all of it: one that left the last hour out would not find what came in that hour.
func (p *pass) find(ctx context.Context, q *question) {
	answered := true
	for from, to := range p.stretches(time.Hour, 23*time.Hour, oneQuestion-24*time.Hour) {
		known, until := len(q.found), to
		if p.to.Sub(from) <= oneQuestion {
			until = p.to
		}
		most := p.limits.each + known // which may be given once more
		n, ok := p.search(ctx, q, most, from, until)
		if !ok {
			answered = false
			break
		}
		if n >= most {
			q.more = true
			if known == 0 {
				p.narrow(ctx, q, from, to, until)
			}
			break
		}
		if len(q.found) >= p.limits.each {
			q.more = from.After(p.from)
			break
		}
	}
	if len(q.found) > p.limits.each {
		q.found, q.more = q.found[:p.limits.each], true
	}
	q.none = answered && len(q.found) == 0
}

// narrow looks for the newest trace when there are more between two times than Tempo
// gives. It asks for the newer half of what is left, until the newest one it has is
// off by an hour at most, or by a tenth of how long ago it was. Each question still ends
// at until, because a trace that was sent late is filed under a later time than its own.
func (p *pass) narrow(ctx context.Context, q *question, from, to, until time.Time) {
	for {
		if len(q.found) > 0 && q.found[0].last.After(from) {
			from = q.found[0].last
		}
		if to.Sub(from) <= max(time.Hour, p.to.Sub(from)/10) {
			return
		}
		half := from.Add(to.Sub(from) / 2)
		switch n, ok := p.search(ctx, q, p.limits.each, half, until); {
		case !ok:
			return
		case n == 0:
			to = half
		case n < p.limits.each:
			return // these are all there are, so the newest is one of them
		default:
			from = half
		}
	}
}

// traceID is an id as Tempo writes it, which is without the zeros it starts with.
var traceID = regexp.MustCompile(`^[0-9a-fA-F]{1,32}$`)

// search adds the traces that it finds between two times to those of the question, and
// tells how many Tempo gave. It asks for most of them.
func (p *pass) search(ctx context.Context, q *question, most int, from, to time.Time) (n int, ok bool) {
	if p.over != "" {
		return 0, false
	}
	query := about(q.where, from, to)
	query.Set("limit", strconv.Itoa(most))
	query.Set("spss", "1") // the spans to show of each, which are not read
	var answer struct {
		Traces []struct {
			ID       string `json:"traceID"`
			Start    string `json:"startTimeUnixNano"`
			Duration int64  `json:"durationMs"`
		} `json:"traces"`
	}
	if err := p.server.Get(ctx, pathSearch, pathSearch, query, &answer); err != nil {
		p.miss(ctx, tracestore.GapUnreadable, err)
		return 0, false
	}
	p.misses = 0
	for _, t := range answer.Traces {
		if !traceID.MatchString(t.ID) {
			p.out.AddGap(tracestore.GapUnreadable, connector.CodePartial)
			continue
		}
		start, _ := strconv.ParseInt(t.Start, 10, 64)
		last := time.Unix(0, start).Add(time.Duration(t.Duration) * time.Millisecond)
		if i := slices.IndexFunc(q.found, func(f found) bool { return f.id == t.ID }); i < 0 {
			q.found = append(q.found, found{id: t.ID, last: last})
		} else if last.After(q.found[i].last) {
			q.found[i].last = last
		}
	}
	slices.SortStableFunc(q.found, func(a, b found) int { return b.last.Compare(a.last) })
	return len(answer.Traces), true
}
