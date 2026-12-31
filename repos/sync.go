package repos

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/trustabl/shadow-ai/connector"
)

// syncPass is the state of one pass.
type syncPass struct {
	c       *Connector
	in      connector.Input
	h       host
	log     *slog.Logger
	workDir string
	max     int
	out     *connector.Output
	// cloned counts the candidates that were cloned, to hold them to max.
	cloned int
	// inTests counts the agents in test files, which the scans left out.
	inTests int
	// orgsRead counts the organizations whose own records were read or refused.
	orgsRead int
	// listErr is the first listing error.
	listErr error
	// stop is set when the pass must end: the deadline, a refused credential,
	// a spent budget or the repo cap.
	stop bool
	// skip is set when the work on one organization must end and the pass goes
	// on: its login was refused, where a login can belong to one organization.
	skip bool
}

// Sync does one pass: it lists each organization's repos, reads their
// manifests and paths, clones the candidates one at a time, scans each clone
// and deletes it. It returns an error only when nothing could be read.
func (c *Connector) Sync(ctx context.Context, in connector.Input) (*connector.Output, error) {
	if c.scan == nil {
		return nil, connector.Problemf(connector.CodeProviderError, "no code scan is set up for this connector")
	}
	if _, err := c.git.lookPath(); err != nil {
		return nil, connector.Problemf(connector.CodeProviderError, "git is not installed, so no repo can be cloned")
	}
	if _, err := c.git.checkVersion(ctx); err != nil {
		return nil, err
	}
	orgs := in.List(OrgsSetting)
	if len(orgs) == 0 {
		return nil, connector.Problemf(connector.CodeProviderError, "no organization is set")
	}
	maxRepos := defaultMaxRepos
	if v := strings.TrimSpace(in.Settings[MaxReposSetting]); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 1 {
			maxRepos = n
		}
	}
	s := newSession(in, c.p.id, c.now, c.sleep)
	h, err := c.p.open(in, s)
	if err != nil {
		return nil, err
	}
	defer h.forget()

	workDir := c.workDir
	if workDir == "" {
		workDir = os.TempDir()
	}
	sweep(workDir, time.Now())

	p := &syncPass{c: c, in: in, h: h, log: s.log, workDir: workDir, max: maxRepos, out: &connector.Output{}}
	for _, org := range orgs {
		if p.stop {
			break
		}
		if ctx.Err() != nil {
			p.out.AddGap(GapReposNotScanned, connector.CodeTimeout)
			if p.listErr == nil {
				p.listErr = ctx.Err()
			}
			break
		}
		p.org(ctx, org)
	}
	if h, ok := h.(orgReader); ok && p.orgsRead < len(orgs) {
		for _, g := range h.orgGaps() {
			p.out.AddGap(g, connector.CodePartial)
		}
	}
	if p.inTests > 0 {
		p.out.Counts = append(p.out.Counts, connector.Count{What: CountInTests, N: p.inTests})
	}
	if p.out.Read == 0 && p.listErr != nil {
		return nil, p.listErr
	}
	return p.out, nil
}

// syncCode is the short code that stands for an error in a gap. It never
// holds the error's text.
func syncCode(err error) string {
	switch {
	case errors.Is(err, connector.ErrBudgetSpent):
		return connector.CodeBudgetSpent
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return connector.CodeTimeout
	}
	if pr := connector.ProblemOf(err); pr != nil && connector.IsProblemCode(pr.Code) {
		return pr.Code
	}
	return connector.CodeProviderError
}

// end ends what a failed call with this reason ends: the organization when its
// login was refused and can be good for another one, else the pass.
func (p *syncPass) end(code string) {
	if code == connector.CodeCredentialRefused && p.c.p.loginPerOrg {
		p.skip = true
		return
	}
	p.stop = true
}

// org lists one organization and works through its repos.
func (p *syncPass) org(ctx context.Context, org string) {
	p.skip = false
	l, err := p.h.repos(ctx, org)
	p.out.Read += l.Records
	if err == nil {
		p.out.Read++
	} else {
		p.out.AddGap(GapReposNotListed, syncCode(err))
		if p.listErr == nil {
			p.listErr = err
		}
		if fatal(err) {
			p.end(syncCode(err))
		}
	}
	if l.Unnamed > 0 {
		p.out.AddGap(GapReposNotScanned, connector.CodePartial)
	}
	if (p.stop || p.skip) && err != nil {
		return
	}
	// Before the repos, which can take the rest of the pass.
	if h, ok := p.h.(orgReader); ok {
		h.readOrg(ctx, org, l, p.in, p.out)
		p.orgsRead++
	}
	for _, r := range l.Repos {
		if ctx.Err() != nil {
			p.out.AddGap(GapReposNotScanned, connector.CodeTimeout)
			p.stop = true
			return
		}
		p.repo(ctx, r)
		if p.stop || p.skip {
			return
		}
	}
}

// repo pre-filters one repo and, when it is a candidate, scans it.
func (p *syncPass) repo(ctx context.Context, r orgRepo) {
	paths, complete, err := p.h.paths(ctx, r)
	if err != nil {
		if fatal(err) {
			p.fail(r, syncCode(err), "prefilter")
			p.end(syncCode(err))
			return
		}
		paths, complete = nil, false
	}
	v, err := prefilter(ctx, paths, complete, func(ctx context.Context, name string) ([]byte, error) {
		return p.h.file(ctx, r, name)
	}, p.in.Signatures)
	if err != nil {
		p.fail(r, syncCode(err), "prefilter")
		p.end(syncCode(err))
		return
	}
	if !v.Candidate {
		p.log.Debug("repo skipped", "repo", r.Name, "prefilter", v.Why, "result", "skipped")
		return
	}
	if p.cloned >= p.max {
		p.out.AddGap(GapReposOverLimit, connector.CodeLimitReached)
		p.log.Debug("repo over the limit", "repo", r.Name, "prefilter", v.Why, "result", connector.CodeLimitReached)
		p.stop = true
		return
	}
	if r.Bytes > maxRepoBytes {
		p.out.AddGap(GapReposTooLarge, connector.CodeLimitReached)
		p.log.Debug("repo too large", "repo", r.Name, "prefilter", v.Why, "result", connector.CodeLimitReached)
		return
	}
	p.cloned++
	code := p.scanRepo(ctx, r)
	p.log.Debug("repo scanned", "repo", r.Name, "prefilter", v.Why, "result", syncResult(code))
	if code != "" {
		p.out.AddGap(GapReposNotScanned, code)
		switch {
		case ctx.Err() != nil:
			p.stop = true
		case code == connector.CodeCredentialRefused || code == connector.CodeRateLimited || code == connector.CodeBudgetSpent:
			p.end(code)
		}
	}
}

func syncResult(code string) string {
	if code == "" {
		return "scanned"
	}
	return code
}

// fail notes that a repo was not scanned.
func (p *syncPass) fail(r orgRepo, code, stage string) {
	p.out.AddGap(GapReposNotScanned, code)
	p.log.Debug("repo not scanned", "repo", r.Name, "prefilter", stage, "result", code)
}

// syncCloneCode maps a clone failure to a gap reason.
func syncCloneCode(err error) string {
	var ce *cloneError
	if errors.As(err, &ce) {
		switch ce.Code {
		case "refused":
			return connector.CodeMissingPermission
		case "unreachable":
			return connector.CodeUnreachable
		case "timeout":
			return connector.CodeTimeout
		case "too_large":
			return connector.CodeLimitReached
		}
		return connector.CodeProviderError
	}
	return syncCode(err)
}

// scanRepo clones one repo, scans it and deletes the clone. It returns "" when
// the repo was scanned, else the reason it was not.
func (p *syncPass) scanRepo(ctx context.Context, r orgRepo) string {
	auth, err := p.h.gitAuth(ctx, r)
	if err != nil {
		return syncCode(err)
	}
	d, err := newCloneDir(p.workDir)
	if err != nil {
		return connector.CodeProviderError
	}
	defer func() {
		if err := d.remove(); err != nil {
			p.log.Warn("a clone folder could not be removed")
		}
	}()
	if err := p.c.git.clone(ctx, r.Clone, auth, d); err != nil {
		return syncCloneCode(err)
	}
	if _, err := tidy(d.repo, maxRepoBytes); err != nil {
		return syncCloneCode(err)
	}
	found, err := p.runScan(ctx, Target{Dir: d.repo, Repo: r.Name, Signatures: p.in.Signatures, Now: p.in.Now})
	if found != nil {
		p.out.Observations = append(p.out.Observations, found.Observations...)
		p.inTests += found.InTests
		for _, g := range found.Gaps {
			if connector.ValidGapName(g) {
				p.out.AddGap(g, connector.CodePartial)
			}
		}
	}
	if err != nil {
		return syncCode(err)
	}
	return ""
}

// runScan runs the code scan and turns a panic into an error. A panic is
// logged by its type only, since its value could hold anything.
func (p *syncPass) runScan(ctx context.Context, t Target) (found *Found, err error) {
	defer func() {
		if v := recover(); v != nil {
			p.log.Error("the code scan panicked", "type", fmt.Sprintf("%T", v))
			found = nil
			err = errors.New("the code scan failed")
		}
	}()
	return p.c.scan(ctx, t)
}
