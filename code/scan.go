package code

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/trustabl/shadow-ai/schema"
	"github.com/trustabl/shadow-ai/signatures"
)

// Analyzer states of one repo.
const (
	AnalyzerOK          = "ok"
	AnalyzerNotNeeded   = "not_needed"
	AnalyzerSkipped     = "skipped"
	AnalyzerUnavailable = "unavailable"
	AnalyzerFailed      = "failed"
)

// maxCommitterLookups is how many committer lookups one repo may make.
const maxCommitterLookups = 200

// Options says what Scan reads and how.
type Options struct {
	Repos           []RepoInput
	Bundle          *signatures.Bundle
	NoAnalyze       bool
	AnalyzerPath    string
	AnalyzerTimeout time.Duration
	Limits          Limits
	Now             time.Time
	// Heard, when set, is given whom each repo with agents names, as one JSON
	// text: who wrote its newest commits and who is in CODEOWNERS. A report names
	// fewer.
	Heard func(body []byte)
}

// RepoInput is one repo to scan. Name is any form schema.RepoName reads; Local
// means the history is the user's, so committers are read.
type RepoInput struct {
	Path, Name string
	Local      bool
}

// Candidate is a repo that may hold agents that are not listed: it was not analyzed, or it
// uses an agent framework or holds an A2A card, and the Analyzer lists no agent in it.
type Candidate struct {
	Path, Framework, Language string
	Owner                     OwnerClaim
}

// RepoResult is what the scan found in one repo.
type RepoResult struct {
	Path, Name string
	Finding    *Finding
	Analyzer   string
	Agents     []Agent
	// InTests is how many agents the Analyzer found in test files. They are not in
	// Agents.
	InTests   int
	Setups    []RepoSetup
	Candidate *Candidate
	LinkKeys  []string
	Gaps      []string
}

// Result is what the scan found in all repos. Gaps is the sorted union.
type Result struct {
	Repos           []RepoResult
	AnalyzerVersion string
	Gaps            []string
}

// InTests is how many agents in test files the scan left out.
func (r *Result) InTests() int {
	n := 0
	for _, rr := range r.Repos {
		n += rr.InTests
	}
	return n
}

// analyzerState is the Analyzer, located at most once per scan.
type analyzerState struct {
	tried bool
	a     analyzer
	gap   string
}

// Scan reads each repo with the finder, runs the Analyzer on the repos that
// may hold agents and works out owners. It fails only for a nil bundle, no
// repos, a repo path that is not a readable folder, or a cancelled context.
func Scan(ctx context.Context, opt Options) (*Result, error) {
	if opt.Bundle == nil {
		return nil, errors.New("code scan needs a signatures bundle")
	}
	if len(opt.Repos) == 0 {
		return nil, errors.New("code scan needs at least one repo")
	}
	if opt.Limits == (Limits{}) {
		opt.Limits = DefaultLimits()
	}
	if opt.Now.IsZero() {
		opt.Now = time.Now()
	}
	res := &Result{}
	all := gaps{}
	az := &analyzerState{}
	for _, in := range opt.Repos {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		r, err := scanRepo(ctx, opt, in, az)
		if err != nil {
			return nil, err
		}
		for _, g := range r.Gaps {
			all.add(g)
		}
		res.Repos = append(res.Repos, *r)
	}
	if az.gap == "" && az.tried {
		res.AnalyzerVersion = az.a.version
	}
	res.Gaps = all.list()
	return res, nil
}

// inWorkTree reports whether dir or a parent folder holds a .git entry. It does
// not go where a link leads.
func inWorkTree(dir string) bool {
	for d := dir; ; d = filepath.Dir(d) {
		if _, err := os.Lstat(filepath.Join(d, ".git")); err == nil {
			return true
		}
		if filepath.Dir(d) == d {
			return false
		}
	}
}

func scanRepo(ctx context.Context, opt Options, in RepoInput, az *analyzerState) (*RepoResult, error) {
	abs, err := filepath.Abs(in.Path)
	if err != nil {
		return nil, fmt.Errorf("repo path %q is not usable", in.Path)
	}
	st, err := os.Stat(abs)
	if err != nil || !st.IsDir() {
		return nil, fmt.Errorf("repo path %q is not a readable folder", in.Path)
	}
	if _, err := os.ReadDir(abs); err != nil {
		return nil, fmt.Errorf("repo path %q is not a readable folder", in.Path)
	}
	// The walker does not follow a link at its root, so resolve it once, before
	// git, the finder and the Analyzer use the folder.
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		abs = real
	}
	g := gaps{}
	r := &RepoResult{Path: in.Path}

	useGit := inWorkTree(abs)
	var git *gitRunner
	gitOK := false
	if useGit {
		git, gitOK = lookGit(abs)
		defer git.close()
	}

	// Name.
	if in.Name != "" {
		if n, ok := cleanRemote(in.Name); ok {
			r.Name = n
		}
	}
	if r.Name == "" {
		switch {
		case !useGit:
			g.add(GapRepoNoRemote)
		case !gitOK:
			g.add(GapGitNotInstalled)
		default:
			name, gap := remoteRepoName(ctx, git)
			r.Name = name
			if gap != "" {
				g.add(gap)
			}
		}
	}

	f, err := find(ctx, abs, opt.Bundle, opt.Limits)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("repo path %q could not be read", in.Path)
	}
	r.Finding = f
	r.LinkKeys = append([]string(nil), f.LinkKeys...)
	for _, n := range f.Gaps {
		g.add(n)
	}

	// A repo whose tests alone show an agent framework is read in full without the
	// Analyzer, which then only counts the agents that are left out.
	var a *analysis
	switch {
	case !f.Candidate() && (!f.InTests || opt.NoAnalyze):
		r.Analyzer = AnalyzerNotNeeded
	case opt.NoAnalyze:
		r.Analyzer = AnalyzerSkipped
		g.add(GapAnalyzerSkipped)
	default:
		if !az.tried {
			az.tried = true
			az.a, az.gap = locateAnalyzer(ctx, opt.AnalyzerPath, opt.AnalyzerTimeout)
		}
		if az.gap != "" && !f.Candidate() {
			r.Analyzer = AnalyzerNotNeeded
			break
		}
		if az.gap != "" {
			r.Analyzer = AnalyzerUnavailable
			g.add(az.gap)
			break
		}
		data, gap := az.a.scan(ctx, abs)
		if gap == "" {
			a, err = decodeAnalysis(data)
			if err != nil {
				gap = GapAnalyzerBadOutput
				a = nil
			}
		}
		if gap != "" {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			r.Analyzer = AnalyzerFailed
			g.add(gap)
			break
		}
		r.Analyzer = AnalyzerOK
	}

	if !f.Candidate() && !f.InTests && len(f.WorkflowAgents) == 0 {
		r.Gaps = g.list()
		return r, nil
	}
	own := newOwnerLookup(ctx, opt, in, abs, f, git, useGit, gitOK, g)
	if opt.Heard != nil {
		own.tell(opt.Heard)
	}
	if a != nil {
		// The sample agents of a repo's tests are not agents that a team runs.
		r.Agents = slices.DeleteFunc(slices.Clone(a.Agents), func(x Agent) bool { return inTests(x.Path) })
		r.InTests = len(a.Agents) - len(r.Agents)
		for i := range r.Agents {
			r.Agents[i].Controls = f.controls(r.Agents[i].Path)
			r.Agents[i].RulesRun = a.FilesSkipped == 0 && !a.RulesStale && a.RulesSkipped == 0
		}
		r.Setups = repoSetups(f, a, opt.Bundle)
		if a.FilesSkipped > 0 {
			g.add(GapAnalyzerFilesSkipped)
		}
		if a.RulesStale {
			g.add(GapAnalyzerRulesStale)
		}
		if a.RulesSkipped > 0 {
			g.add(GapAnalyzerRulesSkipped)
		}
		for _, s := range r.Setups {
			if !s.PartsRead {
				g.add(GapSetupPartsNotRead)
			}
		}
	} else if f.Candidate() {
		p, fw, lang := f.candidateFile()
		r.Candidate = &Candidate{Path: p, Framework: fw, Language: lang, Owner: own.claim(p)}
	}
	if a != nil && len(r.Agents) == 0 {
		// The Analyzer does not know every way to make an agent, and says nothing of one it
		// passes over.
		if h, ok := f.agentFramework(); ok {
			r.Candidate = &Candidate{Path: h.Path, Framework: h.ID, Language: h.Language, Owner: own.claim(h.Path)}
		} else if len(f.A2ACards) > 0 {
			r.Candidate = &Candidate{Path: f.A2ACards[0], Owner: own.claim(f.A2ACards[0])}
		}
	}
	if r.InTests > 0 || f.InTests && len(r.Agents) == 0 && r.Candidate == nil {
		g.add(GapTestsLeftOut)
	}
	// The agents of workflow files go last. There can be many, and the owner
	// lookups of one repo are limited.
	r.Agents = append(r.Agents, f.WorkflowAgents...)
	for i := range r.Agents {
		// The agents of one file come one after the other and have one owner.
		if i > 0 && r.Agents[i].Path == r.Agents[i-1].Path {
			r.Agents[i].Owner = r.Agents[i-1].Owner
			continue
		}
		r.Agents[i].Owner = own.claim(r.Agents[i].Path)
	}
	r.Gaps = g.list()
	return r, nil
}

// ownerLookup works out owner claims for the paths of one repo.
type ownerLookup struct {
	ctx       context.Context
	now       time.Time
	git       *gitRunner
	co        codeOwners
	owners    []owner // every person and account in CODEOWNERS
	coRead    bool    // CODEOWNERS was read, or there is none
	committer bool    // committers apply (local repo inside a work tree)
	gitOK     bool
	broken    bool
	lookups   int
	cache     map[string]committerResult
	// rev-parse result, asked once per repo.
	headChecked, head bool
	headErr           error
	g                 gaps
}

func newOwnerLookup(ctx context.Context, opt Options, in RepoInput, abs string, f *Finding, git *gitRunner, useGit, gitOK bool, g gaps) *ownerLookup {
	o := &ownerLookup{ctx: ctx, now: opt.Now, git: git, gitOK: gitOK, g: g,
		committer: in.Local && useGit, coRead: true}
	if f.CodeOwnersPath != "" {
		rfs := newRepoFS(abs, opt.Limits, g)
		if data, ok := rfs.read(f.CodeOwnersPath, opt.Limits.MaxFileBytes); ok {
			o.co = parseCodeOwners(data)
			o.owners = namedOwners(data)
		} else {
			o.coRead = false
		}
	}
	if o.committer && !gitOK {
		g.add(GapGitNotInstalled)
	}
	return o
}

// plainRepoPath reports whether p is a path inside the repo: not absolute and
// without a ".." part. Only such a path gets a committer lookup.
func plainRepoPath(p string) bool {
	if p == "" || strings.HasPrefix(p, "/") || strings.HasPrefix(p, `\`) || filepath.IsAbs(filepath.FromSlash(p)) ||
		(len(p) >= 2 && p[1] == ':') {
		return false
	}
	for _, part := range strings.FieldsFunc(p, func(r rune) bool { return r == '/' || r == '\\' }) {
		if part == ".." {
			return false
		}
	}
	return true
}

// committerResult is one cached committer lookup.
type committerResult struct {
	person string
	looked bool
}

// hasCommits reports whether the repo has a commit, asking git once. Git
// exits 1, with no output, when HEAD names no commit yet; its text is never
// read. The error is non-nil only when git failed some other way.
func (o *ownerLookup) hasCommits() (bool, error) {
	if o.headChecked {
		return o.head, o.headErr
	}
	o.headChecked = true
	_, err := o.git.output(o.ctx, "rev-parse", "--verify", "-q", "HEAD")
	if err != nil {
		var ee *gitExitError
		if errors.As(err, &ee) && ee.Code == 1 {
			return false, nil
		}
		o.headErr = err
		return false, err
	}
	o.head = true
	return true, nil
}

// committerOf gives the committer claim for a path and whether the lookup ran
// (or did not apply). Results are cached by path.
func (o *ownerLookup) committerOf(path string) (string, bool) {
	if r, ok := o.cache[path]; ok {
		return r.person, r.looked
	}
	person, looked := "", false
	switch {
	case !plainRepoPath(path):
		// A path git cannot be asked about is that lookup's failure only.
	case !o.gitOK || o.broken:
	case o.lookups >= maxCommitterLookups:
		o.g.add(schema.GapSkippedCap)
	default:
		o.lookups++
		has, err := o.hasCommits()
		if err == nil && !has {
			// No commits yet: nothing to look up, and not a failure.
			looked = true
			break
		}
		if err == nil {
			person, err = topCommitter(o.ctx, o.git, path, o.now)
		}
		if err != nil {
			o.broken = true
			o.g.add(GapGitFailed)
			person = ""
		} else {
			looked = true
		}
	}
	if o.cache == nil {
		o.cache = map[string]committerResult{}
	}
	o.cache[path] = committerResult{person, looked}
	return person, looked
}

// claim gives the owner claim for a repo path (slash form).
func (o *ownerLookup) claim(path string) OwnerClaim {
	if path != "" {
		if p, ok := o.co.ownerOf(path); ok {
			return OwnerClaim{Via: ViaCodeOwners, Person: p, OwnerLooked: true}
		}
	}
	looked := o.coRead
	if o.committer && path != "" {
		person, ran := o.committerOf(path)
		if person != "" {
			return OwnerClaim{Via: ViaCommitter, Person: person, OwnerLooked: true}
		}
		looked = looked && ran
	}
	return OwnerClaim{OwnerLooked: looked}
}
