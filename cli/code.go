package cli

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"github.com/trustabl/shadow-ai/code"
	"github.com/trustabl/shadow-ai/schema"
)

const (
	noteMissing = "note: agents in code come from the Analyzer (trustabl), the free open-source scanner; " +
		"without it these repos are listed as candidates. " +
		"Install it and fill its rule cache with \"trustabl rules pull\" to list each agent."
	noteTooOld = "note: agents in code come from the Analyzer (trustabl), and the one on PATH is older than " + code.MinAnalyzerVersion +
		", so these repos are listed as candidates. Update it, then scan again."
	noteNoVersion = "note: the version of the trustabl program on PATH could not be read, so it did not run and these repos are listed as candidates. " +
		"Check that it is the open-source Analyzer, then scan again."
	noteNoAnalyze = "note: --no-analyze was set, so the Analyzer did not run and these repos are listed as candidates. " +
		"Run again without it, so that the Analyzer can list each agent."
	noteInTests    = "note: %s left out. To list those of a folder such as testdata, scan the folder itself with --repo."
	noteRepoUnused = "note: --repo was not used, because --only or --skip leaves out the code scan."

	noteNoRuleCache = "note: the Analyzer has no rule cache; run \"trustabl rules pull\" once, then scan again."
	noteWrongBinary = "note: the trustabl program on PATH is not the open-source Analyzer, so these repos are listed as candidates."
	noteNoRemote    = "note: a repo with no usable origin remote gives no rows; add an origin remote to list its agents."

	// noteRulesSkipped: the Analyzer skips a rule only when the rule needs
	// more than its build reads (a newer rule schema, scope or predicate).
	noteRulesSkipped = "note: the Analyzer is older than its rule pack, so it skipped the rules it cannot read and finding counts may be low; update the Analyzer (trustabl), then scan again."
)

func newCodeCommand(now func() time.Time, d deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "code",
		Short: "Scan local repos for AI agents and print one report",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return withNames(cmd, d, func(n *names) error { return runCode(cmd, now, d, n) })
		},
	}
	cmd.Flags().StringArray("repo", []string{"."}, "local repo to scan (repeatable)")
	cmd.Flags().Bool("no-analyze", false, "do not run the Analyzer; repos are then reported as candidates")
	cmd.Flags().String("collector", "discover", "collector name to put in the report and push under")
	cmd.Flags().Bool(pseudonymFlag, false, pseudonymUsage)
	cmd.Flags().String("push", "", "send the report to the Trustabl Console at `URL` (token in TRUSTABL_COLLECTOR_TOKEN)")
	return cmd
}

func runCode(cmd *cobra.Command, now func() time.Time, d deps, n *names) error {
	paths, err := cmd.Flags().GetStringArray("repo")
	if err != nil {
		return err
	}
	noAnalyze, err := cmd.Flags().GetBool("no-analyze")
	if err != nil {
		return err
	}
	collector, _ := cmd.Flags().GetString("collector")
	if err := checkCollector(collector); err != nil {
		return err
	}
	var target pushTarget
	if cmd.Flags().Changed("push") {
		pushTo, _ := cmd.Flags().GetString("push")
		if target, err = checkPush("--push", pushTo); err != nil {
			return err
		}
	}
	bundle, err := loadSignatures(cmd)
	if err != nil {
		return err
	}
	t := now().UTC().Truncate(time.Second)
	warnIfStale(cmd.ErrOrStderr(), bundle, t)
	info := codeScanInfo()
	if err := n.prepare(cmd, d, bundle); err != nil {
		return err
	}

	repos := make([]code.RepoInput, 0, len(paths))
	for _, p := range paths {
		repos = append(repos, code.RepoInput{Path: p, Local: true})
	}
	opts := code.Options{
		Repos:        repos,
		Bundle:       bundle,
		NoAnalyze:    noAnalyze,
		AnalyzerPath: d.analyzer,
		Now:          t,
	}
	if n != nil {
		opts.Heard = n.r.Hear
	}
	res, err := code.Scan(cmd.Context(), opts)
	if err != nil {
		return err
	}

	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return errors.New("could not make a run id")
	}
	meta := code.ReportMeta{
		Collector:   collector,
		ToolVersion: currentBuildInfo().Version,
		Signatures:  bundle.Version,
		RunID:       hex.EncodeToString(id[:]),
		Now:         t,
		Tested:      info.Tested.Status(),
	}
	if bundle.Stale(t) {
		meta.Gaps = []string{schema.GapSignaturesStale}
	}
	report, err := code.BuildReport(res, meta)
	if err != nil {
		return err
	}
	report = n.report(report)
	raw, err := report.Canonical()
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(n.stdout(cmd), "%s\n", raw); err != nil {
		return err
	}

	untestedNotice(cmd.ErrOrStderr(), info)
	for _, note := range stderrNotes(res, noAnalyze) {
		fmt.Fprintln(cmd.ErrOrStderr(), note)
	}
	if cmd.Flags().Changed("push") {
		line, err := sendReport(cmd, report, target, collector, t)
		if err != nil {
			return &exitError{code: ExitPushFailed, msg: err.Error()}
		}
		fmt.Fprintln(cmd.ErrOrStderr(), line)
	}
	return nil
}

// stderrNotes picks the notes printed after the report, each at most once.
func stderrNotes(res *code.Result, noAnalyze bool) []string {
	var missing, tooOld, noVersion, noCache, rulesSkipped, wrongBinary, noRemote bool
	for _, r := range res.Repos {
		if r.Candidate != nil && (r.Analyzer == code.AnalyzerUnavailable || r.Analyzer == code.AnalyzerSkipped) {
			missing = true
		}
		for _, g := range r.Gaps {
			switch g {
			case code.GapAnalyzerTooOld:
				tooOld = true
			case code.GapAnalyzerVersionUnknown:
				noVersion = true
			case code.GapAnalyzerRulesNotCached:
				noCache = true
			case code.GapAnalyzerRulesSkipped:
				rulesSkipped = true
			case code.GapAnalyzerWrongBinary:
				wrongBinary = true
			case code.GapRepoNoRemote:
				noRemote = true
			}
		}
	}
	var notes []string
	switch n := res.InTests(); {
	case n == 1:
		notes = append(notes, fmt.Sprintf(noteInTests, "1 agent in a test file was"))
	case n > 1:
		notes = append(notes, fmt.Sprintf(noteInTests, fmt.Sprintf("%d agents in test files were", n)))
	}
	switch {
	case !missing:
	case noAnalyze:
		notes = append(notes, noteNoAnalyze)
	case tooOld:
		notes = append(notes, noteTooOld)
	case noVersion:
		notes = append(notes, noteNoVersion)
	default:
		notes = append(notes, noteMissing)
	}
	if noCache {
		notes = append(notes, noteNoRuleCache)
	}
	if rulesSkipped {
		notes = append(notes, noteRulesSkipped)
	}
	if wrongBinary {
		notes = append(notes, noteWrongBinary)
	}
	if noRemote {
		notes = append(notes, noteNoRemote)
	}
	return notes
}
