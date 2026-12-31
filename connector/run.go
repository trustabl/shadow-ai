package connector

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/trustabl/shadow-ai/schema"
	"github.com/trustabl/shadow-ai/signatures"
)

// Run limits.
const (
	// DefaultConcurrency is how many passes run at once.
	DefaultConcurrency = 4
	// DefaultTimeout is how long one pass may run.
	DefaultTimeout = 10 * time.Minute
)

// How a pass ended. They are the words of a report's sources block.
const (
	StatusUsed         = "used"
	StatusPartial      = "partial"
	StatusFailed       = "failed"
	StatusNotConnected = "not_connected"
)

// gapPassTimeout is the gap a pass carries when it ran past its deadline.
const gapPassTimeout = "pass-timeout"

// gapUnnamed stands in for a gap name the report would refuse.
const gapUnnamed = "unnamed-gap"

// Job is one connector to sync, with what it is given.
type Job struct {
	Connector  Connector
	Settings   map[string]string
	Credential map[string]string
	Cursor     string
}

// Runner syncs jobs in two phases. Phase 1 runs every connector that needs
// nothing from another, and phase 2 runs the rest with a view of what phase 1
// found.
type Runner struct {
	// Concurrency is how many passes run at once. Zero means DefaultConcurrency.
	Concurrency int
	// Timeout is how long one pass may run. Zero means DefaultTimeout.
	Timeout time.Duration
	// Client sets up the client of each pass. Its Budgets and Log are replaced.
	Client ClientOptions
	// Endpoints replaces vendors' base URLs, for tests against a stand-in server.
	Endpoints map[string]string
	// Hosts are hosts known before any pass runs, added to what phase 2 sees.
	Hosts []string
	// Repos are the repos with an agent in their code that are known before any pass
	// runs, added to what phase 2 sees.
	Repos []string
	// Signatures is given to every pass.
	Signatures *signatures.Bundle
	Log        *slog.Logger
	// Now tells the time. Nil is time.Now.
	Now func() time.Time
}

// Result is how one job ended.
type Result struct {
	ID     string
	Phase  int
	Status string
	Output *Output
	// Gaps is what the pass could not read: the connector's known gaps and
	// the pass's own, one for each name, in name order.
	Gaps    []Gap
	Problem *Problem
	// Duration is how long the pass ran.
	Duration time.Duration
	// Interactions is what the pass's client sent. It is nil for a pass that
	// never reached Sync.
	Interactions *InteractionLog
}

// Run syncs the jobs and returns one Result for each, in job order. A job that
// cannot be run at all (no connector, a bad Info, an id used twice) is refused
// before anything runs. When ctx ends, Run returns its error with the results.
func (r *Runner) Run(ctx context.Context, jobs []Job) ([]Result, error) {
	infos := make([]Info, len(jobs))
	seen := map[string]bool{}
	// A refused list is returned with no credential left in the caller's hands.
	refuse := func(err error) ([]Result, error) {
		for _, j := range jobs {
			clear(j.Credential)
		}
		return nil, err
	}
	for i, j := range jobs {
		if j.Connector == nil {
			return refuse(fmt.Errorf("connector: job %d has no connector", i))
		}
		infos[i] = j.Connector.Info()
		if err := CheckInfo(infos[i]); err != nil {
			return refuse(fmt.Errorf("connector: job %d: %w", i, err))
		}
		if seen[infos[i].ID] {
			return refuse(fmt.Errorf("connector: job %d repeats the id %s", i, infos[i].ID))
		}
		seen[infos[i].ID] = true
	}

	results := make([]Result, len(jobs))
	var one, two []int
	for i, info := range infos {
		if len(info.Needs) == 0 {
			one = append(one, i)
		} else {
			two = append(two, i)
		}
	}
	r.phase(ctx, 1, one, jobs, infos, results, &view{})

	var sources []viewSource
	for _, i := range one {
		sources = append(sources, viewSource{ID: infos[i].ID, Category: infos[i].Category, Status: results[i].Status})
		if results[i].Output != nil {
			sources[len(sources)-1].Observations = results[i].Output.Observations
		}
	}
	r.phase(ctx, 2, two, jobs, infos, results, newView(sources, r.Hosts, r.Repos))
	return results, ctx.Err()
}

// phase runs the jobs at the indexes, at most Concurrency at once.
func (r *Runner) phase(ctx context.Context, n int, idx []int, jobs []Job, infos []Info, results []Result, run RunView) {
	limit := r.Concurrency
	if limit <= 0 {
		limit = DefaultConcurrency
	}
	sem := make(chan struct{}, limit)
	var wg sync.WaitGroup
	for _, i := range idx {
		// Take a place here, so passes start in job order.
		got := false
		select {
		case sem <- struct{}{}:
			got = true
		case <-ctx.Done():
		}
		if ctx.Err() != nil {
			clear(jobs[i].Credential)
			results[i] = Result{
				ID: infos[i].ID, Phase: n, Status: StatusFailed,
				Problem: Problemf(CodeTimeout, "the run was stopped before this source was read"),
				Gaps:    mergeGaps(infos[i], nil),
			}
			if got {
				<-sem
			}
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			results[i] = r.pass(ctx, n, jobs[i], infos[i], run)
		}()
	}
	wg.Wait()
}

// pass runs one job.
func (r *Runner) pass(ctx context.Context, phase int, job Job, info Info, run RunView) (res Result) {
	start := time.Now()
	res = Result{ID: info.ID, Phase: phase}
	defer func() { res.Duration = time.Since(start) }()
	defer clear(job.Credential)

	log := r.Log
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	log = log.With("connector", info.ID)

	// A missing credential is not "kept" here: nothing is stored for a pass to
	// fall back on, so it is checked as an empty one.
	given := job.Credential
	if given == nil && len(info.Spec.Credentials) > 0 {
		given = map[string]string{}
	}
	if field, reason := CheckSettings(info.Spec, job.Settings, given); field != "" {
		res.Status = StatusNotConnected
		res.Problem = Problemf(CodeNotConnected, "%s %s", field, reason)
		res.Gaps = mergeGaps(info, nil)
		return res
	}

	opts := r.Client
	opts.Budgets = info.Budgets
	opts.Log = log
	if opts.Now == nil {
		opts.Now = r.Now
	}
	client := NewClient(opts)
	res.Interactions = client.Interactions()

	passCtx, cancel := context.WithTimeout(ctx, r.timeout())
	defer cancel()
	now := time.Now
	if r.Now != nil {
		now = r.Now
	}
	in := Input{
		Settings:   job.Settings,
		Credential: job.Credential,
		Cursor:     job.Cursor,
		Now:        now().UTC().Truncate(time.Second),
		Client:     client,
		Endpoints:  r.Endpoints,
		Signatures: r.Signatures,
		Run:        run,
		Log:        log,
	}

	out, err := safeSync(passCtx, job.Connector, in, log)
	clear(job.Credential)
	ended := passCtx.Err() != nil

	var own []Gap
	if err == nil && out != nil {
		res.Output = out
		for i := range out.Observations {
			out.Observations[i].Connector = info.ID
			out.Observations[i].SchemaVersion = schema.Version2
		}
		// A long run meets records newer than its own start.
		at := now()
		if t := time.Now(); t.After(at) {
			at = t
		}
		out.fit(at)
		own = cleanGaps(out.SortedGaps())
		// The output keeps the cleaned gaps too, so no raw name reaches a report.
		out.Gaps = own
		if hasGap(own, GapRecordsLeftOut) {
			out.Counts = append(out.Counts, Count{What: "records of agents that name no usable person or machine", N: out.Unattributed})
		}
		out.Counts = cleanCounts(out.Counts)
		out.Notes = cleanNotes(out.Notes)
	}
	if ended && err == nil && out != nil && out.Read > 0 {
		own = append(own, Gap{Name: gapPassTimeout, Reason: CodeTimeout})
	}
	res.Gaps = mergeGaps(info, own)

	switch {
	case err != nil:
		res.Status = StatusFailed
		if ended {
			res.Problem = ProblemOf(passCtx.Err())
		} else {
			res.Problem = ProblemOf(err)
			// A source that finds, while reading, that it has no credential
			// or settings to use is not connected rather than failed.
			if res.Problem != nil && res.Problem.Code == CodeNotConnected {
				res.Status = StatusNotConnected
			}
		}
	case out == nil:
		res.Status = StatusFailed
		res.Problem = Problemf(CodeProviderError, "the connector returned nothing")
	case out.Read == 0:
		// A gap that names why wins. Else a pass that ran out of time read
		// nothing because of it.
		res.Status = StatusFailed
		res.Problem = Problemf(CodeProviderError, readNothing)
		if ended {
			res.Problem = Problemf(CodeTimeout, "the pass ran out of time before anything was read")
		}
		for _, g := range res.Gaps {
			if IsProblemCode(g.Reason) {
				res.Problem = Problemf(g.Reason, readNothing)
				break
			}
		}
	default:
		res.Status = StatusUsed
		if ended || hasOwnGap(info, own) {
			res.Status = StatusPartial
		}
	}
	return res
}

// readNothing is all that a pass says of itself when each of its reads left a gap.
const readNothing = "nothing could be read"

func (r *Runner) timeout() time.Duration {
	if r.Timeout > 0 {
		return r.Timeout
	}
	return DefaultTimeout
}

// safeSync runs Sync and turns a panic into a Problem. Only the panic value's
// type is logged, because its value could hold a URL or a token.
func safeSync(ctx context.Context, c Connector, in Input, log *slog.Logger) (out *Output, err error) {
	defer func() {
		if v := recover(); v != nil {
			log.Error("the connector panicked", "type", fmt.Sprintf("%T", v))
			out = nil
			err = Problemf(CodeProviderError, "the connector failed while reading")
		}
	}()
	return c.Sync(ctx, in)
}

// checkedAs stands in for the run's collector while a record is checked: a
// connector leaves its own blank.
const checkedAs = "discover"

// fit makes every observation one that a strict reader of the report takes, for
// whatever a provider sent. An optional value the report refuses is left out of
// its record (values-left-out), and a record that is none without it is left out
// whole (records-invalid). Most passes have nothing to leave out, so a report's
// worth of them is checked at once, and only what that refuses is checked alone.
func (o *Output) fit(now time.Time) {
	kept := o.Observations[:0]
	for part := range slices.Chunk(o.Observations, schema.MaxObservations) {
		refused := refusedOf(part, now)
		for i, obs := range part {
			if refused[i] {
				obs.Collector = checkedAs
				fitted, removed, ok := schema.Fit(obs, "", now)
				if !ok {
					o.AddGap(GapRecordsInvalid, CodePartial)
					continue
				}
				if removed > 0 {
					o.AddGap(GapValuesLeftOut, CodeValuesLeftOut)
				}
				fitted.Collector = ""
				obs = fitted
			}
			kept = append(kept, obs)
		}
	}
	clear(o.Observations[len(kept):])
	o.Observations = kept
}

// refusedOf says which of part a strict reader may refuse: all of them when the
// part cannot be read as one report.
func refusedOf(part []schema.Observation, now time.Time) []bool {
	refused := make([]bool, len(part))
	rep := schema.Report{SchemaVersion: schema.Version2, Collector: checkedAs, ReportedAt: now.UTC().Format("2006-01-02T15:04:05Z"),
		Observations: slices.Clone(part)}
	for i := range rep.Observations {
		rep.Observations[i].Collector = checkedAs
	}
	raw, err := json.Marshal(rep)
	var refusals []schema.Refusal
	if err == nil {
		_, refusals = schema.ParseReport(raw, now)
	}
	whole := err != nil
	for _, r := range refusals {
		if r.Index < 0 || r.Index >= len(part) || r.Block != "" {
			whole = true
			continue
		}
		refused[r.Index] = true
	}
	if whole {
		for i := range refused {
			refused[i] = true
		}
	}
	return refused
}

func hasGap(gaps []Gap, name string) bool {
	return slices.ContainsFunc(gaps, func(g Gap) bool { return g.Name == name })
}

// hasOwnGap reports whether the pass named a gap its Info does not list.
func hasOwnGap(info Info, own []Gap) bool {
	return slices.ContainsFunc(own, func(g Gap) bool {
		return !slices.Contains(info.Gaps, g.Name) && !slices.Contains(info.SideGaps, g.Name)
	})
}

// cleanGaps makes the pass's own gaps fit the report: a name that is not a
// gap name, or looks like a credential, becomes unnamed-gap, and a reason that
// is not a code becomes partial.
func cleanGaps(gaps []Gap) []Gap {
	out := make([]Gap, len(gaps))
	for i, g := range gaps {
		if !ValidGapName(g.Name) || looksLikeCredential(g.Name) {
			g.Name = gapUnnamed
		}
		if !ValidCode(g.Reason) {
			g.Reason = CodePartial
		}
		out[i] = g
	}
	return out
}

// countWords is what a count's words may be: fixed text, never a value.
var countWords = regexp.MustCompile(`^[a-z][a-z ,()-]{0,79}$`)

// ValidCount reports whether c can be shown: plain words, and a number of zero
// or more.
func ValidCount(c Count) bool { return c.N >= 0 && countWords.MatchString(c.What) }

// cleanCounts keeps the counts that can be shown.
func cleanCounts(counts []Count) []Count {
	var out []Count
	for _, c := range counts {
		if ValidCount(c) {
			out = append(out, c)
		}
	}
	return out
}

const (
	maxNotes   = 20
	maxNoteLen = 300 // characters
)

// cleanNotes makes the pass's notes safe to print: no control character, which
// a file's name can hold, and a bounded length and number.
func cleanNotes(notes []string) []string {
	var out []string
	for _, n := range notes {
		if n == "" {
			continue
		}
		if len(out) == maxNotes {
			break
		}
		n = strings.Map(func(r rune) rune {
			if !unicode.IsPrint(r) {
				return '?'
			}
			return r
		}, n)
		if runes := []rune(n); len(runes) > maxNoteLen {
			n = string(runes[:maxNoteLen])
		}
		out = append(out, n)
	}
	return out
}

// mergeGaps lists the connector's known gaps, with reason not_visible, and the
// pass's own, one for each name and in name order. The pass's reason wins.
func mergeGaps(info Info, own []Gap) []Gap {
	reasons := map[string]string{}
	for _, name := range info.Gaps {
		reasons[name] = CodeNotVisible
	}
	for _, g := range own {
		reasons[g.Name] = g.Reason
	}
	gaps := make([]Gap, 0, len(reasons))
	for name, reason := range reasons {
		gaps = append(gaps, Gap{Name: name, Reason: reason})
	}
	sort.Slice(gaps, func(i, j int) bool { return gaps[i].Name < gaps[j].Name })
	return gaps
}
