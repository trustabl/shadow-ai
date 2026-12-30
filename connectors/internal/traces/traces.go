// Package traces finds the AI agents in OpenTelemetry traces, for the sources that
// read them, and records what each did: the tools, MCP servers, models and data
// sources it used, and when it last ran.
//
// Traces of agents hold prompts, answers, and what tools were given and gave
// back. The attributes in attributes.go are the only ones read, all of them names
// and ids. The rest is dropped while a batch is parsed, and so are span names,
// events, links and statuses.
//
// A span often does not say which agent it belongs to, so the agent is looked for
// up the trace, across services and batches. An agent is its service and its name.
// It is tied to an agent of another source by a key both have, such as a
// Kubernetes workload, and never by a service's name.
//
// A coding agent that a person runs sends traces too, and names itself, its subagents
// and its modes as agents in them. It is known by its tracer, and is one agent.
package traces

import (
	"slices"
	"strings"
	"time"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/schema"
	"github.com/trustabl/shadow-ai/signatures"
)

// The gaps every source of traces has. Each is always named.
const (
	// GapNotInstrumented: an agent that sends no traces is not in them.
	GapNotInstrumented = "agents-not-instrumented"
	// GapSampledOut: a sampler can drop a trace before it is written, and what is
	// left does not say so.
	GapSampledOut = "spans-sampled-out"
	// GapLogOnlyTools: some tools send what they do as log records alone, which a
	// source of traces does not read. The opentelemetry source reads those of the
	// coding agents that the detection data names, and of no other tool.
	GapLogOnlyTools = "log-only-tools"
	// GapServersNotNamed: the conventions have no attribute for an MCP server's
	// name, so one started on the same machine is not known.
	GapServersNotNamed = "mcp-servers-not-named"
)

// The gaps that Report names when a run meets them, and GapOlderTraces, which is
// for the source to name.
const (
	// GapNoSpans: there was no span to read, so no agent in the report says
	// nothing about whether there is one.
	GapNoSpans = "no-spans"
	// GapNotRecognized: spans were read, and none is written by an
	// instrumentation this package knows.
	GapNotRecognized = "spans-not-recognized"
	// GapWithoutAgent: some calls to a model, a tool or a data source belong to
	// no agent the traces name, or an agent ran that they do not name.
	GapWithoutAgent = "spans-without-agent"
	// GapServicesNotNamed: a program sent no name of its own, so its agents
	// cannot be told from those of the same name in another such program.
	GapServicesNotNamed = "services-not-named"
	// GapOlderTraces: there is more than one run reads, so the oldest traces were
	// left out.
	GapOlderTraces = "older-traces-not-read"
	// GapAgentsLeftOut: there are more agents than one report takes. Those seen
	// last are in it.
	GapAgentsLeftOut = "agents-left-out"
	// GapNotJoined: several agents run in one workload or give one id, so none
	// of them could be tied to what another source says about it.
	GapNotJoined = "workloads-not-joined"
)

// The gaps of a run that met a coding agent. They are about what traces never say of
// one, or what is not read of them, so none makes a run partly read.
const (
	// GapAgentParts: the parts of an agent, such as its skills and hooks.
	GapAgentParts = "agent-parts"
	// GapWithoutMachine: the machine it runs on, by a key that another source has. So
	// one coding agent can be listed twice: here, and by its machine there.
	GapWithoutMachine = "coding-agents-without-machine"
	// GapWithoutPerson: who uses it.
	GapWithoutPerson = "coding-agents-without-person"
)

// CodingAgentGaps are all of them.
var CodingAgentGaps = []string{GapAgentParts, GapWithoutMachine, GapWithoutPerson}

// Limits bound what is kept in one run.
type Limits struct {
	Spans   int
	Sayings int // different things that spans say, each of which is kept once
	Agents  int
}

// DefaultLimits are the limits of a run.
var DefaultLimits = Limits{Spans: 1_000_000, Sayings: 100_000, Agents: 2_000}

// Session is what the spans of one session of a coding agent say.
type Session struct {
	Program *signatures.Product
	ID      SessionID
	Seen    int64 // the end of its newest span, in nanoseconds since 1970, or 0
	// Tools are the names of the tools it used, and Connectors those of everything
	// else, each with what it is before it, as a report has them.
	Tools, Connectors []string
}

// Report puts the agents of all the spans into out, with what is known of them and
// what is not. source is the id of the connector that read them. It gives back the
// sessions of coding agents when BySession is set, and those are not in out.
func (s *Spans) Report(out *connector.Output, source string, now time.Time) (sessions []Session) {
	all, count := s.agents()
	out.Read += count.read
	out.Unattributed = count.lost
	out.Counts = append(out.Counts,
		connector.Count{What: "spans read", N: count.read},
		connector.Count{What: "spans tied to an agent", N: count.tied},
		connector.Count{What: "spans that name no agent", N: count.untied},
		connector.Count{What: "spans not recognized", N: count.unknown},
	)
	switch {
	case count.read == 0:
		out.AddGap(GapNoSpans, connector.CodeNotVisible)
	case count.unknown == count.read:
		out.AddGap(GapNotRecognized, connector.CodeNotVisible)
	}
	if count.lost > 0 {
		out.AddGap(GapWithoutAgent, connector.CodePartial)
	}

	if s.BySession {
		all = slices.DeleteFunc(all, func(a *agent) bool {
			if a.program != nil {
				one := Session{Program: a.program, ID: a.session, Seen: a.seen}
				one.Tools, one.Connectors = a.used()
				sessions = append(sessions, one)
			}
			return a.program != nil
		})
	}

	keys, refused := joins(all)
	if refused {
		out.AddGap(GapNotJoined, connector.CodePartial)
	}
	all, more := newest(all, s.limits.Agents)
	if more {
		out.AddGap(GapAgentsLeftOut, connector.CodeLimitReached)
	}
	leftOut := 0
	for _, a := range all {
		from := s.resources.all[a.resource]
		o, left := observe(source, a, from, keys[a], now)
		leftOut += left
		out.Observations = append(out.Observations, o)
		if a.namesRuntime(from) {
			out.RuntimeKnown = append(out.RuntimeKnown, o.Fingerprint)
		}
		if a.service == "" && a.place == "" {
			out.AddGap(GapServicesNotNamed, connector.CodeNotVisible)
		}
		if a.program != nil {
			for _, gap := range CodingAgentGaps {
				out.AddGap(gap, connector.CodeNotVisible)
			}
		}
	}
	if leftOut > 0 {
		out.AddGap(connector.GapValuesLeftOut, connector.CodeValuesLeftOut)
	}
	slices.SortFunc(out.Observations, func(a, b schema.Observation) int {
		return strings.Compare(a.Fingerprint, b.Fingerprint)
	})
	return sessions
}
