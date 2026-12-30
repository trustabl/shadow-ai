package run

import (
	"context"
	"slices"
	"sync/atomic"
	"time"

	"github.com/trustabl/shadow-ai/connector"
)

// gapPassTimeout is the gap a pass carries when it ran past its limit. It
// is the name the connector runner uses for its own deadline.
const gapPassTimeout = "pass-timeout"

// errNoHosts is what a connector that reads hosts gets back when there is no
// host to read: it is never called.
var errNoHosts = connector.Problemf(connector.CodeNotConnected, "there is no host to read")

// limited wraps a connector so its own pass ends at a limit shorter than the
// runner's, and reports exactly as the runner reports its own deadline. It
// also skips a connector that reads hosts when no host is known.
type limited struct {
	connector.Connector
	d time.Duration
	// noHosts is set when Sync was refused because no host was known.
	noHosts atomic.Bool
	// seen is what the run told the pass of the sources read before it.
	seen atomic.Pointer[seenRun]
}

// limit wraps c so its pass ends after d.
func limit(c connector.Connector, d time.Duration) *limited {
	return &limited{Connector: c, d: d}
}

// Sync runs the connector under its limit.
func (l *limited) Sync(ctx context.Context, in connector.Input) (*connector.Output, error) {
	if slices.Contains(l.Info().Needs, connector.NeedHosts) &&
		len(in.List("hosts")) == 0 && (in.Run == nil || len(in.Run.HostsSeen()) == 0) {
		l.noHosts.Store(true)
		return nil, errNoHosts
	}
	if in.Run != nil {
		l.seen.Store(&seenRun{repos: in.Run.ReposWithAgents(), studio: in.Run.Synced(studioID)})
	}
	inner, cancel := context.WithTimeout(ctx, l.d)
	defer cancel()
	out, err := l.Connector.Sync(inner, in)
	// Only the inner limit ended: the runner's own deadline, or the caller
	// ending the run, is the runner's to report.
	ended := inner.Err() != nil && ctx.Err() == nil
	if !ended {
		return out, err
	}
	switch {
	case err != nil:
		return nil, connector.Problemf(connector.CodeTimeout, "the pass ran out of time")
	case out != nil && out.Read > 0:
		out.AddGap(gapPassTimeout, connector.CodeTimeout)
	case out != nil:
		return nil, connector.Problemf(connector.CodeTimeout, "the pass ran out of time before anything was read")
	}
	return out, nil
}
