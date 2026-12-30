// Package tempo is the connector for Grafana Tempo: it reads the traces one server
// keeps and reports each instrumented agent in them, with the tools, MCP servers,
// models and data sources it was seen using, and when it last ran.
//
// It asks Tempo which services have agents and what those are called, and then looks
// for the newest traces of each agent by itself. So an agent that rarely runs is not
// lost among the traces of a busy one. What is read of a trace, and how the agent of a
// span is found, is in connectors/internal/traces, as for trace files.
package tempo

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connectors/internal/traces"
	"github.com/trustabl/shadow-ai/connectors/internal/tracestore"
)

// ID names this connector.
const ID = "tempo"

const api = "tempo"

const (
	// GapNoAgentNotRead: only the traces in which a service names an agent, or
	// marks an agent's run, are asked for. A call to a model that belongs to no
	// agent is not seen. Always named.
	GapNoAgentNotRead = "traces-without-agent-not-read"
	// GapNotLookedFor: the store has agents that were not looked for, because there
	// are too many, because their names were not given, or because the run came to
	// another limit before them.
	GapNotLookedFor = "agents-not-looked-for"
	// GapNoTraces: the store lists an agent, or a service with an agent's run, and its
	// search gave no trace of it. So it is not in the report.
	GapNoTraces = "agents-without-traces"
)

// limits bound one run.
type limits struct {
	traces.Limits
	asks   int // the services with agents that are asked for names, and the agents looked for
	each   int // the traces of one agent. Tempo gives as many when it is asked for no number
	traces int // in all
}

var defaultLimits = limits{Limits: traces.DefaultLimits, asks: 500, each: 20, traces: 1000}

// Connector is the Tempo connector.
type Connector struct{ limits limits }

// New returns the connector.
func New() *Connector { return &Connector{limits: defaultLimits} }

// Info describes the connector.
func (*Connector) Info() connector.Info {
	return connector.Info{
		ID:       ID,
		Name:     "Grafana Tempo",
		Roles:    []connector.Role{connector.RoleFound, connector.RoleAccess},
		Category: connector.CategoryTelemetry,
		Free:     true,
		Mode:     connector.ModeSnapshot,
		Tested:   connector.Tested{Date: "2026-12-30", Tenant: connector.TenantSelfHosted},
		Spec: tracestore.Spec("Grafana Tempo 2.6 or later, with the address of its HTTP API",
			"A sign-in that may read traces, when something in front of the server wants one. Tempo itself has none",
			connector.Field{Name: "tenant", Check: checkTenant}),
		Gaps: []string{traces.GapNotInstrumented, traces.GapSampledOut, traces.GapLogOnlyTools, traces.GapServersNotNamed,
			tracestore.GapBeforeWindow, GapNoAgentNotRead},
		SideGaps: traces.CodingAgentGaps,
		Budgets:  []connector.Budget{{API: api, Requests: 5000}},
	}
}

// tenantID is what Tempo takes as the id of a tenant.
var tenantID = regexp.MustCompile(`^[A-Za-z0-9!_.*'()-]{1,150}$`)

func checkTenant(v string) string {
	for _, id := range strings.Split(strings.TrimSpace(v), "|") {
		if !tenantID.MatchString(id) || id == "." || id == ".." {
			return "must be the id of a tenant, or several joined by |"
		}
	}
	return ""
}

// Detect finds nothing by itself: which server keeps the traces is the user's to say.
func (*Connector) Detect(context.Context, connector.Env) (connector.Availability, error) {
	return connector.Availability{}, nil
}

// Sync reads the newest traces of each agent. It fails only when it read none and
// something kept it from that.
func (c *Connector) Sync(ctx context.Context, in connector.Input) (*connector.Output, error) {
	header := http.Header{}
	if tenant := strings.TrimSpace(in.Settings["tenant"]); tenant != "" {
		header.Set("X-Scope-OrgID", tenant)
	}
	server, err := tracestore.Open(in, api, header)
	if err != nil {
		return nil, err
	}
	server.Explain = explain
	p := &pass{server: server, limits: c.limits, from: tracestore.Since(in), to: in.Now,
		spans: traces.New(c.limits.Limits, in.Signatures), out: &connector.Output{}, asked: map[string]bool{}}
	p.run(ctx)
	if p.read == 0 && p.failed != nil {
		return nil, p.failed
	}
	if server.Odd {
		p.out.AddGap(tracestore.GapUnreadable, connector.CodePartial)
	}
	p.spans.Report(p.out, ID, in.Now)
	return p.out, nil
}

// pass is one reading of a server.
type pass struct {
	server   *tracestore.Server
	limits   limits
	from, to time.Time
	spans    *traces.Spans
	out      *connector.Output
	asked    map[string]bool // the ids of the traces that were asked for
	read     int             // how many of them were given
	// failed is the first question that was not answered, and misses is how many
	// were not in a row.
	failed error
	misses int
	// over is why nothing more is asked, once there is a reason.
	over string
}

const maxMisses = 3

// run reads the newest trace of each agent before the second of any, so when the pass
// ends early the most agents are in the report.
func (p *pass) run(ctx context.Context) {
	questions := p.questions(ctx)
	named := map[string]bool{} // the agents, by name, that have a trace
	for _, q := range questions {
		if p.over != "" {
			tracestore.AddGap(ctx, p.out, GapNotLookedFor, p.over)
			break
		}
		p.find(ctx, q)
		if q.agent != "" && len(q.found) > 0 {
			named[q.agent] = true
		}
		p.next(ctx, q)
	}
	missing := func(q *question) bool { return q.none && len(q.where) > 0 && !(q.loose && named[q.agent]) }
	if slices.ContainsFunc(questions, missing) {
		p.out.AddGap(GapNoTraces, connector.CodePartial)
	}
	for range p.limits.each {
		for _, q := range questions {
			p.next(ctx, q)
		}
	}
	if slices.ContainsFunc(questions, func(q *question) bool { return q.more || len(q.found) > 0 }) {
		p.out.AddGap(traces.GapOlderTraces, connector.CodeLimitReached)
	}
}

// miss notes a question with no answer, and the gap that it leaves. A server that is in
// trouble, or that wants other settings, is asked nothing more.
func (p *pass) miss(ctx context.Context, gap string, err error) {
	p.failed = cmp.Or(p.failed, err)
	if !errors.Is(err, tracestore.ErrTooMuch) { // which says nothing of the next one
		p.misses++
	}
	if tracestore.Ends(ctx, err) || p.misses >= maxMisses || errors.Is(err, errNoAPI) ||
		connector.ProblemOf(err).Code == connector.CodeNotConnected {
		p.over = tracestore.Reason(err)
	}
	tracestore.AddGap(ctx, p.out, gap, tracestore.Reason(err))
}

// next reads the newest trace of a question that was not asked for yet.
func (p *pass) next(ctx context.Context, q *question) {
	for p.over == "" && len(q.found) > 0 {
		id := q.found[0].id
		if p.asked[id] {
			q.found = q.found[1:]
			continue
		}
		if len(p.asked) >= p.limits.traces {
			p.over = connector.CodeLimitReached
			return
		}
		q.found = q.found[1:]
		p.asked[id] = true
		p.trace(ctx, id)
		return
	}
}

// errNoTrace is a trace that a search found and that is not there when it is asked
// for.
var errNoTrace = connector.Problemf(connector.CodeProviderError, "the server gave none of the traces it found. This needs Tempo 2.6 or later")

func (p *pass) trace(ctx context.Context, id string) {
	var answer struct {
		Trace  traces.Batch `json:"trace"`
		Status string       `json:"status"`
	}
	err := p.server.Get(ctx, strings.Replace(pathTrace, "{id}", id, 1), pathTrace, nil, &answer)
	if err != nil && !connector.IsStatus(err, http.StatusNotFound) {
		p.miss(ctx, tracestore.GapUnreadable, err)
		return
	}
	p.misses = 0
	if traces.Count(answer.Trace.Spans) == 0 {
		// One may be gone since the search. When the first ones all are, the
		// server does not know the question.
		p.failed = cmp.Or(p.failed, error(errNoTrace))
		if p.read == 0 && len(p.asked) >= maxMisses {
			p.over = errNoTrace.Code
		}
		p.out.AddGap(tracestore.GapUnreadable, connector.CodePartial)
		return
	}
	p.read++
	if answer.Status == "PARTIAL" {
		p.out.AddGap(tracestore.GapUnreadable, connector.CodePartial)
	}
	traces.Sort(answer.Trace.Spans)
	if !p.spans.Add(answer.Trace.Spans, p.to) {
		p.over = connector.CodeLimitReached
		p.out.AddGap(traces.GapOlderTraces, connector.CodeLimitReached)
	}
}
