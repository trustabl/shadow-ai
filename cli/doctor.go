package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/trustabl/shadow-ai/code"
	"github.com/trustabl/shadow-ai/detect"
	"github.com/trustabl/shadow-ai/internal/owneronly"
	"github.com/trustabl/shadow-ai/report"
	"github.com/trustabl/shadow-ai/repos"
	"github.com/trustabl/shadow-ai/state"
)

// analyzerPage is where the open-source Analyzer is.
const analyzerPage = "https://github.com/trustabl/agent-reliability-analyzer"

// newDoctorCommand checks Discover itself. It asks no service and tries no login, which
// connections does.
func newDoctorCommand(now func() time.Time, d deps) *cobra.Command {
	return &cobra.Command{
		Use:   "doctor",
		Short: "Check Discover itself: its data, its folders and the programs it uses",
		Long: "Check Discover itself: its detection data, the folders it writes to and what it uses on\n" +
			"this machine. It sends nothing, and it checks no login: discover connections does that.\n\n" +
			"Exit codes: 0 a run can work, 2 it cannot, such as when a folder cannot be written.",
		// A fixed message: cobra's NoArgs error would echo the argument.
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) > 0 {
				return errors.New("doctor takes no arguments")
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, _ []string) error {
			checks := examine(cmd, d, now())
			if err := cmd.Context().Err(); err != nil {
				return err
			}
			text, works := doctorText(checks)
			fmt.Fprint(cmd.OutOrStdout(), text)
			if !works {
				return &exitError{code: ExitError}
			}
			return nil
		},
	}
}

// What a check says of a thing that is as it should be.
const checkOK = "ok"

// check is one thing that a run needs or uses.
type check struct {
	what, result, detail string
	// fix says what to do when the result is not ok.
	fix string
	// stops is true when no run works until that is done, and without when a run goes on
	// without the thing and its report says so.
	stops, without bool
}

func examine(cmd *cobra.Command, d deps, now time.Time) []check {
	m := d.machine()
	checks := []check{
		checkData(cmd, now),
		checkState(cmd, d, m.Home),
		checkReportFolder(m.Home),
		checkKeychain(d.keyring(false)),
		checkGit(cmd.Context(), d),
		checkAnalyzer(cmd.Context(), d),
	}
	if c, ok := checkDiskAccess(d, m); ok {
		checks = append(checks, c)
	}
	return checks
}

func checkData(cmd *cobra.Command, now time.Time) check {
	c := check{what: "detection data", result: checkOK}
	b, err := loadSignatures(cmd)
	if err != nil {
		c.result, c.detail, c.stops = "failed", "the file named with --signatures cannot be used", true
		c.fix = asked(err)
		return c
	}
	c.detail = b.Version + ", " + ageOf(b, now)
	if b.Stale(now) {
		c.result, c.fix = "old", "update Discover, or pass --signatures with a newer bundle."
	}
	return c
}

// checkState opens the state folder as a run does. One that is not there yet is left for
// the first run to make.
func checkState(cmd *cobra.Command, d deps, home string) check {
	c := check{what: "state folder", result: checkOK, detail: "cannot be used"}
	dir, err := stateFolder(cmd, d)
	if err == nil {
		c.detail = underHome(dir, home)
		if _, err = os.Stat(dir); err != nil {
			if err = owneronly.TryWrite(dir); err != nil {
				err = fmt.Errorf("it cannot be made (%w). Pass --state-dir with another folder", err)
			}
		} else {
			var st *state.State
			if st, err = state.Open(dir); err == nil {
				_, err = loadSeen(st, dir, false)
				err = errors.Join(err, st.Close())
			}
		}
	}
	if err != nil {
		c.result, c.stops = "failed", true
		if errors.Is(err, state.ErrLocked) {
			c.result = "in use"
		}
		c.fix = asked(stateError(err, dir))
	}
	return c
}

// asked is an error as something to act on, without the name of the package it is from.
func asked(err error) string {
	text := strings.TrimSuffix(err.Error(), ".")
	for _, from := range []string{"state: ", "report: ", "signatures: "} {
		text = strings.TrimPrefix(text, from)
	}
	return text + "."
}

// checkReportFolder looks at the folder that a run started here writes its report to.
func checkReportFolder(home string) check {
	c := check{what: "report folder", result: checkOK}
	dir, err := filepath.Abs(report.DefaultDir)
	if err == nil {
		c.detail = underHome(dir, home)
		err = report.CheckFolder(dir)
	}
	if err != nil {
		c.result, c.stops = "failed", true
		c.fix = asked(err) + " Start the run in another folder, or pass it --out with one."
	}
	return c
}

func checkKeychain(kr detect.Keyring) check {
	up, why := kr.Available()
	if up {
		return check{what: "keychain", result: checkOK, detail: "open"}
	}
	c := check{what: "keychain", result: "missing", detail: "credentials come from environment variables only", fix: why + ".", without: true}
	if kr.Locked() {
		c.result = "locked"
	}
	return c
}

func checkGit(ctx context.Context, d deps) check {
	c := check{what: "git", result: checkOK, without: true}
	switch g := d.findGit(ctx); {
	case !g.Found:
		c.result, c.detail = "missing", "the agents in code are not listed"
		c.fix = "install it from https://git-scm.com/downloads"
	case g.Version == "":
		c.result, c.detail = "failed", "it did not tell its version, so repos on a code host are not read"
		c.fix = "run \"git --version\" to see why."
	case g.TooOld:
		c.result, c.detail = "old", g.Version+", so repos on a code host are not read"
		c.fix = "update it to " + repos.MinGit + " or later."
	default:
		c.detail, c.without = g.Version, false
	}
	return c
}

func checkAnalyzer(ctx context.Context, d deps) check {
	const lost = "repos with agents are listed, but not the agents in them"
	c := check{what: "Trustabl Analyzer", result: "failed", detail: lost, without: true}
	version, gap := d.checkAnalyzer(ctx, d.analyzer)
	switch gap {
	case "":
		c.result, c.detail, c.without = checkOK, version, false
	case code.GapAnalyzerNotInstalled:
		c.result, c.fix = "missing", "install it from "+analyzerPage
	case code.GapAnalyzerTooOld:
		c.result, c.fix = "old", "this is "+version+". Update it to "+code.MinAnalyzerVersion+" or later, from "+analyzerPage
	case code.GapAnalyzerVersionUnknown:
		c.fix = "the trustabl program on PATH did not tell its version. Check that it is the open-source Analyzer, from " + analyzerPage
	case code.GapAnalyzerWrongBinary:
		c.fix = "the trustabl program on PATH is not the open-source Analyzer. That one is at " + analyzerPage
	case code.GapAnalyzerRulesNotCached:
		c.result, c.fix = "no rules", "get its rules once: trustabl rules pull"
	case code.GapAnalyzerRulesStale:
		c.result, c.detail, c.without = "old", version+", with rules that are past their date", false
		c.fix = "get the current rules: trustabl rules pull"
	case code.GapAnalyzerRulesSkipped:
		c.result, c.detail, c.without = "old", version+", older than its rules, so some of them do not run", false
		c.fix = "update it, from " + analyzerPage
	default:
		c.fix = "it could not read an empty folder. Run \"trustabl scan .\" in one to see why."
	}
	return c
}

// checkDiskAccess looks at the folders that macOS keeps from a program. There is nothing
// to say on another system, or where no browser has a folder.
func checkDiskAccess(d deps, m detect.Machine) (check, bool) {
	if m.GOOS != "darwin" {
		return check{}, false
	}
	kept, there := d.browsersKept(m.Home)
	if len(kept) == 0 {
		return check{what: "Full Disk Access", result: checkOK, detail: "on"}, there
	}
	app := "the app that you run Discover in"
	if m.Getenv != nil {
		switch name, _ := m.Getenv("TERM_PROGRAM"); name {
		case "Apple_Terminal":
			app = "Terminal"
		case "iTerm.app":
			app = "iTerm"
		}
	}
	return check{
		what: "Full Disk Access", result: "off", without: true,
		detail: "macOS keeps the folders of " + listed(kept) + " from the scan",
		fix:    "turn on " + app + " under System Settings, Privacy & Security, Full Disk Access.",
	}, true
}

// doctorText is the table, what to do and whether a run can work.
func doctorText(checks []check) (text string, works bool) {
	var sb strings.Builder
	sb.WriteString("Trustabl Discover " + currentBuildInfo().Version + "\n\n")
	tw := tabwriter.NewWriter(&sb, 0, 8, 2, ' ', 0)
	fmt.Fprintln(tw, "CHECK\tRESULT\tDETAIL")
	for _, c := range checks {
		fmt.Fprintf(tw, "%s\t%s\t%s\n", c.what, c.result, c.detail)
	}
	_ = tw.Flush() // a Builder takes every write
	sb.WriteString("\n")

	fixes, without, stops := 0, 0, 0
	for _, c := range checks {
		if c.result == checkOK {
			continue
		}
		sb.WriteString(c.what + ": " + c.fix + "\n")
		fixes++
		if c.without {
			without++
		}
		if c.stops {
			stops++
		}
	}
	const says = ", and its report says what it could not check.\n"
	switch {
	case fixes == 0:
	case stops > 0:
		sb.WriteString("\nA run cannot work until this is fixed.\n")
	case without < fixes:
		sb.WriteString("\nDiscover still runs.\n")
	case without == 1:
		sb.WriteString("\nDiscover runs without it" + says)
	default:
		sb.WriteString("\nDiscover runs without these " + []string{"two", "three", "four"}[without-2] + says)
	}
	sb.WriteString("To check your logins: discover connections\n")
	return sb.String(), stops == 0
}

// underHome writes a path in the home folder the short way.
func underHome(path, home string) string {
	if home == "" {
		return path
	}
	if rest, err := filepath.Rel(home, path); err == nil && filepath.IsLocal(rest) {
		if rest == "." {
			return "~"
		}
		return "~" + string(filepath.Separator) + rest
	}
	return path
}

// listed joins names for a sentence.
func listed(names []string) string {
	if n := len(names); n > 1 {
		return strings.Join(names[:n-1], ", ") + " and " + names[n-1]
	}
	return strings.Join(names, "")
}
