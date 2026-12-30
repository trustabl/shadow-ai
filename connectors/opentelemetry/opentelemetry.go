// Package opentelemetry reads the trace files an OpenTelemetry Collector writes,
// and records what each instrumented agent in them did: the tools, MCP servers,
// models and data sources it used, and when it last ran.
//
// The files are the output of the Collector's file exporter: lines of OTLP JSON,
// one export each, in one file or a folder of them. Nothing is received over a
// network, and nothing is asked of a Collector.
//
// Traces of agents hold prompts, answers, and what tools were given and gave
// back. Only names and ids are read. What is read of a span, and how its agent is
// found, is in connectors/internal/traces, which the sources that read a trace
// store use too.
package opentelemetry

import (
	"context"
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
		Tested:   connector.Tested{Date: "2026-12-30", Tenant: connector.TenantSelfHosted},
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
	spans := traces.New(traces.Limits{Spans: c.limits.spans, Sayings: c.limits.sayings, Agents: c.limits.agents})
	files := &reader{limits: c.limits, out: out, take: spans.Add}
	files.read(ctx, strings.TrimSpace(in.Settings["path"]))
	out.Notes = files.notes()
	spans.Report(out, ID, in.Now)
	if files.cut > 0 {
		out.Counts = append(out.Counts, connector.Count{What: "last lines cut off, in files still being written", N: files.cut})
	}
	if files.other > 0 {
		out.AddGap(GapOtherLines, connector.CodeNotVisible)
	}
	return out, nil
}
