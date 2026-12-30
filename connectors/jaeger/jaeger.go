// Package jaeger is the connector for Jaeger: it reads the traces one server keeps and
// reports each instrumented agent in them, with the tools, MCP servers, models and
// data sources it was seen using, and when it last ran.
//
// It asks through Jaeger's documented JSON API, /api/v3, for the services and for the
// newest traces of each. What is read of a trace, and how the agent of a span is
// found, is in connectors/internal/traces, as for trace files.
//
// Jaeger cannot be asked which services have agents. So a service with more traces
// than one question takes is asked again for the traces that hold an agent's run, by
// the attributes that mark one. Jaeger looks for attributes since version 2.19, and
// before that it passes over the wish and gives its newest traces again.
//
// With Cassandra as its storage, Jaeger gives fewer traces than it is asked for when they
// are long, and does not say that there are more. So a service with long traces is asked
// about once more, for so many that the answer shows whether it has others.
package jaeger

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connectors/internal/traces"
	"github.com/trustabl/shadow-ai/connectors/internal/tracestore"
)

// ID names this connector.
const ID = "jaeger"

const api = "jaeger"

// The paths this connector reads, both with GET.
const (
	pathServices = "/api/v3/services"
	pathTraces   = "/api/v3/traces"
)

// GapServicesNotRead: the server has services that were not asked about, because there
// are too many, or because the run came to another limit before them.
const GapServicesNotRead = "services-not-read"

const noAPI = "there is no Jaeger query API at the url setting. " +
	"Check its host and path, and that Jaeger is version 1.55 or later"

// limits bound one run.
type limits struct {
	traces.Limits
	services int // that are asked about
	each     int // the traces of a service that one question asks for
	wide     int // the most that one may ask for. Jaeger's own page asks for no more
}

var defaultLimits = limits{Limits: traces.DefaultLimits, services: 1000, each: 100, wide: 1500}

// rowsEach is how many spans of a service Jaeger looks through in Cassandra for each
// trace that it is asked for.
const rowsEach = 3

// Connector is the Jaeger connector.
type Connector struct{ limits limits }

// New returns the connector.
func New() *Connector { return &Connector{limits: defaultLimits} }

// Info describes the connector.
func (*Connector) Info() connector.Info {
	return connector.Info{
		ID:       ID,
		Name:     "Jaeger",
		Roles:    []connector.Role{connector.RoleFound, connector.RoleAccess},
		Category: connector.CategoryTelemetry,
		Free:     true,
		Mode:     connector.ModeSnapshot,
		Tested:   connector.Tested{Date: "2026-12-30", Tenant: connector.TenantSelfHosted},
		Spec: tracestore.Spec("Jaeger 1.55 or later, with the address of its query service",
			"A sign-in that may read traces, when the server has one. Jaeger itself has no narrower one"),
		Gaps: []string{traces.GapNotInstrumented, traces.GapSampledOut, traces.GapLogOnlyTools, traces.GapServersNotNamed,
			tracestore.GapBeforeWindow},
		SideGaps: traces.CodingAgentGaps,
		Budgets:  []connector.Budget{{API: api, Requests: 5000}},
	}
}

// Detect finds nothing by itself: which server keeps the traces is the user's to say.
func (*Connector) Detect(context.Context, connector.Env) (connector.Availability, error) {
	return connector.Availability{}, nil
}

// Sync reads the newest traces of each service. It fails only when no trace could be
// asked for.
func (c *Connector) Sync(ctx context.Context, in connector.Input) (*connector.Output, error) {
	server, err := tracestore.Open(in, api, nil)
	if err != nil {
		return nil, err
	}
	server.Explain = explain
	p := &pass{server: server, limits: c.limits, from: tracestore.Since(in), to: in.Now,
		spans: traces.New(c.limits.Limits, in.Signatures), out: &connector.Output{}}
	services, err := p.services(ctx)
	if err != nil {
		return nil, err
	}
	for _, service := range services {
		if p.over != "" {
			tracestore.AddGap(ctx, p.out, GapServicesNotRead, p.over)
			break
		}
		p.read(ctx, service)
	}
	if p.answers == 0 && p.failed != nil {
		return nil, p.failed
	}
	if server.Odd {
		p.out.AddGap(tracestore.GapUnreadable, connector.CodePartial)
	}
	p.spans.Report(p.out, ID, in.Now)
	return p.out, nil
}

// explain words what Jaeger refuses because it keeps traces by tenant.
func explain(_ int, answer string) *connector.Problem {
	if strings.Contains(answer, "missing tenant header") {
		return connector.Problemf(connector.CodeNotConnected, "the server keeps traces by tenant. This source names no tenant, so it cannot read them")
	}
	return nil
}

// pass is one reading of a server.
type pass struct {
	server   *tracestore.Server
	limits   limits
	from, to time.Time
	spans    *traces.Spans
	out      *connector.Output
	// answers counts the questions for traces that were answered, and failed is the
	// first that was not.
	answers int
	failed  error
	// misses is how many questions for the newest traces went without an answer in a
	// row, and wishes is the same for those with an attribute. At maxMisses no more
	// of them are asked.
	misses, wishes int
	// narrow is true once the server gave no answer to a question for many traces.
	narrow bool
	// over is why nothing more is asked, once there is a reason.
	over string
}

const maxMisses = 3

func (p *pass) services(ctx context.Context) ([]string, error) {
	var answer struct {
		Services []string `json:"services"`
	}
	err := p.server.Get(ctx, pathServices, pathServices, nil, &answer)
	if errors.Is(err, tracestore.ErrNotJSON) || connector.IsStatus(err, http.StatusNotFound) {
		return nil, connector.Problemf(connector.CodeProviderError, noAPI)
	}
	if err != nil {
		return nil, err
	}
	p.out.Read++
	names := slices.DeleteFunc(answer.Services, func(name string) bool { return name == "" })
	slices.Sort(names)
	names = slices.Compact(names)
	if len(names) > p.limits.services {
		names = names[:p.limits.services]
		p.out.AddGap(GapServicesNotRead, connector.CodeLimitReached)
	}
	return names, nil
}

// read reads the newest traces of a service, and when it may have more than that, the
// newest that hold an agent's run.
func (p *pass) read(ctx context.Context, service string) {
	most := p.limits.each
	if more := p.ask(ctx, service, nil, &most); !more {
		return
	}
	p.out.AddGap(traces.GapOlderTraces, connector.CodeLimitReached)
	for _, sign := range traces.Signs {
		// One with no value cannot be asked for.
		if sign.Value != "" && p.wishes < maxMisses && p.over == "" {
			p.ask(ctx, service, &sign, &most)
		}
	}
}

// ask reads the newest traces of a service, or of those the ones with a sign. It asks
// for most of them, and for fewer when the server cannot give that many. It tells
// whether there may be more.
func (p *pass) ask(ctx context.Context, service string, sign *traces.Sign, most *int) (more bool) {
	misses := &p.misses
	if sign != nil {
		misses = &p.wishes
	}
	wide := 0 // what the second question about long traces asks for
	for {
		n := max(*most, wide)
		found, err := p.traces(ctx, service, sign, n)
		switch {
		case err == nil:
			p.answers++
			*misses = 0
			if sign != nil && !traces.AllHave(found, *sign) {
				*misses = maxMisses // this version passes over the wish
			}
			count, own := traces.Count(found), traces.SpansOf(found, service)
			traces.Sort(found)
			if !p.spans.Add(found, p.to) {
				p.out.AddGap(traces.GapOlderTraces, connector.CodeLimitReached)
				p.over = connector.CodeLimitReached
				return true
			}
			if count >= n || own < rowsEach*n {
				return count >= n
			}
			// Fewer traces than it was asked for, with so many spans that Cassandra may
			// have stopped there.
			if sign != nil || wide > 0 || p.narrow {
				return true
			}
			wide = min(p.limits.wide, n*own/(rowsEach*count)+1)
			continue
		case wide > 0 && !tracestore.Ends(ctx, err):
			// The newest ones are read, and whether there are others is not known.
			p.narrow = !errors.Is(err, tracestore.ErrTooMuch)
			return true
		case !tracestore.Ends(ctx, err) && *most >= 4 && fewerMayDo(err):
			*most /= 4
			continue
		}
		if !errors.Is(err, tracestore.ErrTooMuch) { // which says nothing of the next one
			*misses++
		}
		p.failed = cmp.Or(p.failed, err)
		if tracestore.Ends(ctx, err) || p.misses >= maxMisses {
			p.over = tracestore.Reason(err)
		}
		tracestore.AddGap(ctx, p.out, tracestore.GapUnreadable, tracestore.Reason(err))
		return false
	}
}

// fewerMayDo tells whether a question for fewer traces may be answered when this one
// was not: the answer was too large for a run, or too much for the server.
func fewerMayDo(err error) bool {
	if errors.Is(err, tracestore.ErrTooMuch) || connector.IsStatus(err, http.StatusInternalServerError,
		http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout) {
		return true
	}
	code := connector.ProblemOf(err).Code
	return code == connector.CodeUnreachable || code == connector.CodeTimeout
}

func (p *pass) traces(ctx context.Context, service string, sign *traces.Sign, most int) ([]traces.ResourceSpans, error) {
	query := url.Values{
		"query.service_name":   {service},
		"query.start_time_min": {p.from.Format(time.RFC3339Nano)},
		"query.start_time_max": {p.to.Format(time.RFC3339Nano)},
		"query.num_traces":     {strconv.Itoa(most)},
	}
	if sign != nil {
		wish, err := json.Marshal(map[string]string{sign.Attribute: sign.Value})
		if err != nil {
			return nil, err
		}
		query.Set("query.attributes", string(wish))
	}
	var answer struct {
		Result traces.Batch `json:"result"`
	}
	err := p.server.Get(ctx, pathTraces, pathTraces, query, &answer)
	if connector.IsStatus(err, http.StatusNotFound) {
		return nil, nil // Jaeger's word for none
	}
	return answer.Result.Spans, err
}
