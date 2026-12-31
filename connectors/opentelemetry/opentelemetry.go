// Package opentelemetry reads the files an OpenTelemetry Collector writes. From
// traces it records what each instrumented agent did: the tools, MCP servers, models
// and data sources it used, and when it last ran. From the log records that coding
// agents send about themselves it records who uses each, its MCP servers, and when
// it last ran without asking or outside of its sandbox. A coding agent can send both,
// and the traces of a session are of the person that its log records name. An agent that
// a company builds with a coding agent sends the same records, and is one of the
// company's agents, as in traces.
//
// The files are the output of the Collector's file exporter: lines of OTLP JSON,
// one export each, in one file or a folder of them. Nothing is received over a
// network, and nothing is asked of a Collector.
//
// Both hold prompts, answers, and what tools were given and gave back. Only names
// and ids are read. What is read of a span, and how its agent is found, is in
// connectors/internal/traces, which the sources that read a trace store use too.
// What is read of a log record is in records.go.
package opentelemetry

import (
	"context"
	"slices"
	"strings"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connectors/internal/traces"
)

// ID is the connector's id.
const ID = "opentelemetry"

// The gaps this connector names. Those that every source of traces can have are
// explained in the traces package.
const (
	// Always named.
	GapNotInstrumented = traces.GapNotInstrumented
	GapSampledOut      = traces.GapSampledOut
	GapLogOnlyTools    = traces.GapLogOnlyTools
	GapServersNotNamed = traces.GapServersNotNamed

	GapNoSpans          = traces.GapNoSpans
	GapNotRecognized    = traces.GapNotRecognized
	GapWithoutAgent     = traces.GapWithoutAgent
	GapServicesNotNamed = traces.GapServicesNotNamed
	GapOlderTraces      = traces.GapOlderTraces
	GapAgentsLeftOut    = traces.GapAgentsLeftOut
	GapNotJoined        = traces.GapNotJoined

	// Named when a coding agent was in the traces or the log records. They are about
	// what neither says, so a source with only these was read in full.
	GapAgentParts     = traces.GapAgentParts
	GapWithoutMachine = traces.GapWithoutMachine
	GapWithoutPerson  = traces.GapWithoutPerson
	// GapServerNamesOff: a coding agent has an MCP server and was told to leave out
	// its name.
	GapServerNamesOff = "mcp-server-names-off"
	// GapPeopleNotNamed: some log records do not say who uses the coding agent.
	GapPeopleNotNamed = "people-not-named"
	// GapPeopleNotListed: an agent that a company built names whom it worked for, which
	// can be a customer. Nothing is to be changed, so it is read in full.
	GapPeopleNotListed = "people-not-listed"

	// GapOtherLines: metrics, profiles or log records of other programs were in the
	// files.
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
)

// defaultLimits are the limits of a run.
var defaultLimits = limits{
	bytes:   4 << 30,
	block:   16 << 20,
	line:    64 << 20,
	values:  traces.MaxValues,
	entries: 100_000,
	spans:   traces.DefaultLimits.Spans,
	sayings: traces.DefaultLimits.Sayings,
	agents:  traces.DefaultLimits.Agents,
}

// Connector reads the files of an OpenTelemetry Collector.
type Connector struct{ limits limits }

// New returns the connector.
func New() *Connector { return &Connector{limits: defaultLimits} }

// Info describes the connector.
func (*Connector) Info() connector.Info {
	return connector.Info{
		ID:       ID,
		Name:     "OpenTelemetry",
		Roles:    []connector.Role{connector.RoleFound, connector.RoleAccess},
		Category: connector.CategoryTelemetry,
		Mode:     connector.ModeSnapshot,
		Tested:   connector.Tested{Date: "2026-12-30", Tenant: connector.TenantSelfHosted},
		Spec: connector.Spec{
			Settings:     []connector.Field{{Name: "path", Required: true, Check: checkPath}},
			Requirements: []string{"Files of traces or log records written by an OpenTelemetry Collector's file exporter, as JSON with no compression"},
			Permissions:  []string{"Read access to those files"},
		},
		Gaps:     []string{GapNotInstrumented, GapSampledOut, GapLogOnlyTools, GapServersNotNamed},
		SideGaps: append(slices.Clone(traces.CodingAgentGaps), GapPeopleNotListed),
	}
}

// Detect finds nothing by itself: where the files are is the user's to say.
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

// Sync reads the files and gives the agents in them.
func (c *Connector) Sync(ctx context.Context, in connector.Input) (*connector.Output, error) {
	out, _ := pass(ctx, in, c.limits)
	return out, nil
}

// Try reads the end of the newest files, and no more (connector.Trier). A pass counts a
// folder that it could list as read. To a person who tries the path, one that holds no
// file that can be read does not work.
func (c *Connector) Try(ctx context.Context, in connector.Input) (*connector.Output, error) {
	few := c.limits
	few.bytes = few.block
	out, files := pass(ctx, in, few)
	switch {
	case ctx.Err() != nil:
		return nil, ctx.Err()
	case files.done > 0:
		return out, nil
	case len(files.refused) == 0:
		return nil, connector.Problemf(connector.CodeProviderError, "the folder that the path names holds no file yet")
	}
	code := connector.CodeProviderError
	for _, g := range out.Gaps {
		if g.Reason == connector.CodeMissingPermission {
			code = connector.CodeMissingPermission
		}
	}
	return nil, connector.Problemf(code, "%s", strings.Join(out.Notes, " "))
}

// pass reads the files within the limits.
func pass(ctx context.Context, in connector.Input, limits limits) (*connector.Output, *reader) {
	out := &connector.Output{}
	spans := traces.New(traces.Limits{Spans: limits.spans, Sayings: limits.sayings, Agents: limits.agents}, in.Signatures)
	spans.BySession = true
	users := newPeople(limits)
	files := &reader{limits: limits, out: out, bundle: in.Signatures, spans: spans.Add, logs: users.add}
	files.read(ctx, strings.TrimSpace(in.Settings["path"]))
	out.Notes = files.notes()
	users.addAgents(spans)
	sessions := spans.Report(out, ID, in.Now)
	users.report(out, sessions, in.Now)
	if users.records+users.built > 0 {
		// Every run says that an agent which sends no traces is not seen. With log
		// records alone the files were read all the same.
		out.Gaps = slices.DeleteFunc(out.Gaps, func(g connector.Gap) bool { return g.Name == GapNoSpans })
	}
	if files.cut > 0 {
		out.Counts = append(out.Counts, connector.Count{What: "last lines cut off, in files still being written", N: files.cut})
	}
	if files.other > 0 {
		out.AddGap(GapOtherLines, connector.CodeNotVisible)
	}
	return out, files
}
