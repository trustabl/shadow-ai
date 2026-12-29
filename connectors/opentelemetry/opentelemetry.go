// Package opentelemetry reads the trace files an OpenTelemetry Collector writes,
// and records what each instrumented agent in them did: the tools, MCP servers,
// models and data sources it used, and when it last ran.
//
// The files are the output of the Collector's file exporter: lines of OTLP JSON,
// one export each, in one file or a folder of them. Nothing is received over a
// network, and nothing is asked of a Collector.
//
// Traces of agents hold prompts, answers, and what tools were given and gave
// back. The attributes in attributes.go are the only ones read, all of them names
// and ids. The rest is dropped while a line is parsed, and so are span names,
// events, links and statuses.
//
// A span often does not say which agent it belongs to, so the agent is looked for
// up the trace, across services and files. An agent is its service and its name.
// It is tied to an agent of another source by a key both have, such as a
// Kubernetes workload, and never by a service's name.
package opentelemetry

import (
	"context"
	"slices"
	"strings"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/schema"
)

// ID is the connector's id.
const ID = "opentelemetry"

// The gaps this connector names.
const (
	// GapNotInstrumented: an agent that sends no traces is not in them. Always
	// named.
	GapNotInstrumented = "agents-not-instrumented"
	// GapSampledOut: a sampler can drop a trace before it is written, and the
	// file does not say so. Always named.
	GapSampledOut = "spans-sampled-out"
	// GapLogOnlyTools: some coding tools send what they do as log records, which
	// are not read. Always named.
	GapLogOnlyTools = "log-only-tools"
	// GapServersNotNamed: the conventions have no attribute for an MCP server's
	// name, so one started on the same machine is not known. Always named.
	GapServersNotNamed = "mcp-servers-not-named"

	// GapNoSpans: there was no span to read, so no agent in the report says
	// nothing about whether there is one.
	GapNoSpans = "no-spans"
	// GapNotRecognized: spans were read, and none is written by an
	// instrumentation this connector knows.
	GapNotRecognized = "spans-not-recognized"
	// GapWithoutAgent: some calls to a model, a tool or a data source belong to
	// no agent the traces name, or an agent ran that they do not name.
	GapWithoutAgent = "spans-without-agent"
	// GapServicesNotNamed: a program sent no name of its own, so its agents
	// cannot be told from those of the same name in another such program.
	GapServicesNotNamed = "services-not-named"
	// GapOtherLines: logs, metrics or profiles were in the files.
	GapOtherLines = "log-and-metric-lines"
	// GapFilesCompressed, GapFilesProtobuf, GapFilesNotTraces and
	// GapFilesUnreadable: files that were not read, by the reason.
	GapFilesCompressed = "files-compressed"
	GapFilesProtobuf   = "files-protobuf"
	GapFilesNotTraces  = "files-not-traces"
	GapFilesUnreadable = "files-unreadable"
	// GapFilesOverLimit: the path holds more files than one run lists.
	GapFilesOverLimit = "files-over-limit"
	// GapLinks: a link under the path is not followed.
	GapLinks = "links-not-followed"
	// GapLinesTooLong and GapLinesUnreadable: lines that were passed over.
	GapLinesTooLong    = "lines-too-long"
	GapLinesUnreadable = "lines-unreadable"
	// GapOlderTraces: the files hold more than one run reads, so the oldest
	// traces were left out.
	GapOlderTraces = "older-traces-not-read"
	// GapAgentsLeftOut: there are more agents than one report takes. Those seen
	// last are in it.
	GapAgentsLeftOut = "agents-left-out"
	// GapNotJoined: several agents run in one workload or give one id, so none
	// of them could be tied to what another source says about it.
	GapNotJoined = "workloads-not-joined"
)

// defaultLimits are the limits of a run.
var defaultLimits = limits{
	bytes:   4 << 30,
	block:   16 << 20,
	line:    64 << 20,
	values:  2_000_000,
	entries: 100_000,
	spans:   1_000_000,
	sayings: 100_000,
	agents:  2_000,
}

// Connector reads OpenTelemetry trace files.
type Connector struct{ limits limits }

// New returns the connector.
func New() *Connector { return &Connector{limits: defaultLimits} }

// Info describes the connector.
func (*Connector) Info() connector.Info {
	return connector.Info{
		ID:       ID,
		Name:     "OpenTelemetry traces",
		Roles:    []connector.Role{connector.RoleFound, connector.RoleAccess},
		Category: connector.CategoryTelemetry,
		Mode:     connector.ModeSnapshot,
		Spec: connector.Spec{
			Settings:     []connector.Field{{Name: "path", Required: true, Check: checkPath}},
			Requirements: []string{"Trace files written by an OpenTelemetry Collector's file exporter, as JSON with no compression"},
			Permissions:  []string{"Read access to those files"},
		},
		Gaps: []string{GapNotInstrumented, GapSampledOut, GapLogOnlyTools, GapServersNotNamed},
	}
}

// Detect finds nothing by itself: where trace files are is the user's to say.
func (*Connector) Detect(context.Context, connector.Env) (connector.Availability, error) {
	return connector.Availability{}, nil
}

func checkPath(path string) string {
	switch {
	case strings.TrimSpace(path) == "":
		return "is empty"
	case strings.Contains(path, "://"):
		return "must be a file or a folder on this machine, not an address"
	case strings.ContainsRune(path, 0):
		return "holds a character no path can have"
	}
	return ""
}

// Sync reads the trace files and gives the agents in them.
func (c *Connector) Sync(ctx context.Context, in connector.Input) (*connector.Output, error) {
	out := &connector.Output{}
	spans := &store{limits: c.limits}
	files := &reader{limits: c.limits, out: out, take: spans.add}
	files.read(ctx, strings.TrimSpace(in.Settings["path"]))
	out.Notes = files.notes()

	all, count := spans.agents()
	out.Read += count.read
	out.Unattributed = count.lost
	out.Counts = []connector.Count{
		{What: "spans read", N: count.read},
		{What: "spans tied to an agent", N: count.tied},
		{What: "spans that name no agent", N: count.untied},
		{What: "spans not recognized", N: count.unknown},
	}
	if files.cut > 0 {
		out.Counts = append(out.Counts, connector.Count{What: "last lines cut off, in files still being written", N: files.cut})
	}
	switch {
	case count.read == 0:
		out.AddGap(GapNoSpans, connector.CodeNotVisible)
	case count.unknown == count.read:
		out.AddGap(GapNotRecognized, connector.CodeNotVisible)
	}
	if count.lost > 0 {
		out.AddGap(GapWithoutAgent, connector.CodePartial)
	}
	if files.other > 0 {
		out.AddGap(GapOtherLines, connector.CodeNotVisible)
	}

	keys, refused := joins(all)
	if refused {
		out.AddGap(GapNotJoined, connector.CodePartial)
	}
	all, more := newest(all, c.limits.agents)
	if more {
		out.AddGap(GapAgentsLeftOut, connector.CodeLimitReached)
	}
	leftOut := 0
	for _, a := range all {
		o, left := observe(a, spans.resources.all[a.resource], keys[a], in.Now)
		leftOut += left
		out.Observations = append(out.Observations, o)
		if a.service == "" && a.place == "" {
			out.AddGap(GapServicesNotNamed, connector.CodeNotVisible)
		}
	}
	if leftOut > 0 {
		out.AddGap(connector.GapValuesLeftOut, connector.CodeValuesLeftOut)
	}
	slices.SortFunc(out.Observations, func(a, b schema.Observation) int {
		return strings.Compare(a.Fingerprint, b.Fingerprint)
	})
	return out, nil
}
