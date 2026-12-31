package connector

import (
	"cmp"
	"context"
	"strings"
	"time"
)

// The limits of a trial.
const (
	// TryRequests is the most requests a trial sends to one server, beside those that sign
	// in. It reaches every listing that a pass cannot do without.
	TryRequests = 5
	// MaxServers is how many servers of one API it asks that often, such as the regions of
	// a cloud or a list of hosts. One that does not answer then does not speak for the rest.
	MaxServers = 4
	// TryTimeout is how long a trial may take.
	TryTimeout = 20 * time.Second
	// tryRequestTimeout is how long one of its requests may take. It is much shorter than
	// the trial, so a service that does not answer is told from a pass that is slow.
	tryRequestTimeout = 8 * time.Second
)

// Trier is a connector whose Sync does more than ask its service, such as cloning the
// repos it lists. Try is given what Sync would be, and only asks.
type Trier interface {
	Try(ctx context.Context, in Input) (*Output, error)
}

// Try finds out whether the credential of one job works. It begins the job's pass and
// ends it after a few requests to each server, so it asks only what a pass asks, and only
// what the job itself names: no host or repo that the Runner knows is read. What it read
// is dropped. Like Run, it clears the job's credential.
//
// It returns nil when the service took the credential and answered with it. That does not
// mean that a pass reads everything, since a few requests do not reach every part.
// Otherwise the error is a *Problem that says why not, or ctx's own when that ended.
func (r *Runner) Try(ctx context.Context, job Job) error {
	one := *r
	one.Hosts, one.Repos = nil, nil
	one.Timeout = TryTimeout
	one.Client.Timeout = tryRequestTimeout
	one.Client.MaxRequests = TryRequests
	if t, ok := job.Connector.(Trier); ok {
		job.Connector = trying{job.Connector, t}
	}
	res, err := one.Run(ctx, []Job{job})
	if err != nil {
		return err
	}
	if p := tried(res[0]); p != nil {
		return p
	}
	return nil
}

// trying is a connector that only tries when it is synced.
type trying struct {
	Connector
	t Trier
}

func (c trying) Sync(ctx context.Context, in Input) (*Output, error) { return c.t.Try(ctx, in) }

// tried is the Problem of a pass that was cut short on purpose, or nil when the credential
// works. Most passes that work end as cut. Whether a source calls that a failure says
// nothing of the credential, so what the service answered before the cut tells. A refusal
// that did not end the pass, which went on until the cut, does not decide either.
func tried(res Result) *Problem {
	p := res.Problem
	if res.Interactions == nil {
		return p
	}
	spent, silent, worst, login := false, false, 0, 0
	// A source also says itself that it read something. To one that looks for a page on a
	// list of hosts, a host that has none gave its answer too.
	answered := res.Output != nil && res.Output.Read > 0
	for _, e := range res.Interactions.Endpoints() {
		spent = spent || e.Codes[CodeBudgetSpent] > 0
		silent = silent || e.Codes[CodeUnreachable] > 0
		for status := range e.Statuses {
			if e.SignIn {
				login = max(login, status)
				continue
			}
			answered = answered || status >= 200 && status < 300
			worst = max(worst, status)
		}
	}
	late := p != nil && p.Code == CodeTimeout
	vague := p != nil && p.Message == readNothing
	switch {
	case vague && !answered && res.Output != nil && len(res.Output.Notes) > 0:
		// The source says what to do itself, such as about a file it may not open.
		return Problemf(p.Code, "%s", strings.Join(res.Output.Notes, " "))
	case vague && !answered && p.Code == CodeProviderError && max(worst, login) >= 300:
		return (&APIError{Status: cmp.Or(worst, login)}).Problem()
	case !spent && !late:
		return p
	case answered:
		return nil
	case p != nil && !late && p.Code != CodeRateLimited:
		return p
	case silent:
		return Problemf(CodeUnreachable, "the provider did not answer in time")
	case worst > 0:
		return (&APIError{Status: worst}).Problem()
	}
	return p
}
