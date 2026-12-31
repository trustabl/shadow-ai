// Package cli holds the discover command tree.
package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"
)

// Exit codes. 1 is never used, so a wrapper can tell these codes from its
// shell's.
const (
	ExitOK    = 0
	ExitError = 2
)

// NewRootCommand builds a fresh command tree on every call.
func NewRootCommand() *cobra.Command {
	return newRootCommand(time.Now)
}

// newRootCommand builds the command tree with an injected clock, so the age of
// the signatures does not depend on today's date in tests.
func newRootCommand(now func() time.Time) *cobra.Command {
	return newRootWith(now, defaultDeps())
}

// newRootWith builds the command tree with injected dependencies, so tests
// replace the registry, machine, keychain, terminal and state folder.
func newRootWith(now func() time.Time, d deps) *cobra.Command {
	var flags discoverFlags
	root := &cobra.Command{
		Use:   "discover",
		Short: "Find the AI agents a company runs",
		Long: "Trustabl Discover finds the AI agents a company runs.\n\n" +
			"With no command it does one run: it finds the sources this machine can reach, reads them\n" +
			"and the local repos, scans this machine, joins what it found into agents with owners and\n" +
			"a risk score, says which are new, changed or gone since the last run, and writes the\n" +
			"report files. It makes read-only calls only. With --push it then sends the report to a\n" +
			"Trustabl Console.\n\n" +
			"Exit codes: 0 the report was written and a source was read in full, 2 bad flags or an\n" +
			"internal error, 4 --fail-on was met, 5 the report was written but no source was read in full\n" +
			"(or, with --base, the code scan was not read in full), 6 the push failed.",
		// Cobra's own check for a root command with subcommands rejects an
		// unknown command and names the closest one.
		Args:          rootArgs,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			showVersion, err := cmd.Flags().GetBool("version")
			if err != nil {
				return err
			}
			if showVersion {
				return printVersion(cmd, now())
			}
			return withNames(cmd, d, func(n *names) error {
				return runDiscovery(cmd, &flags, now, d, n)
			})
		},
	}
	addDiscoverFlags(root, &flags)
	// This hides the completion command. Cobra's hidden __complete commands
	// stay: they only print suggestions and return success.
	root.CompletionOptions.DisableDefaultCmd = true
	root.Flags().Bool("version", false, "print the version and exit")
	root.PersistentFlags().String("signatures", "", "use a newer signatures bundle from `FILE`, checked like a release")
	root.PersistentFlags().String("state-dir", "", "keep state in `DIR` (default: trustabl-discover in your user config folder)")
	root.SetHelpCommand(newHelpCommand(root))
	root.AddCommand(newVersionCommand(now))
	root.AddCommand(newDoctorCommand(now, d))
	root.AddCommand(newConnectionsCommand(now, d))
	root.AddCommand(newConnectCommand(now, d))
	root.AddCommand(newDisconnectCommand(d))
	root.AddCommand(newCodeCommand(now, d))
	root.AddCommand(newEndpointCommand(now, d))
	root.AddCommand(newSourcesCommand(d))
	root.AddCommand(newFeedbackCommand(now, d))
	root.AddCommand(newPushCommand(now))
	root.AddCommand(newMCPCommand(now, d))
	return root
}

// newHelpCommand replaces cobra's default help command. The default reports
// an unknown topic on stdout with a success code, and it calls os.Exit(1)
// when it cannot write.
func newHelpCommand(root *cobra.Command) *cobra.Command {
	return &cobra.Command{
		Use:   "help [command]",
		Short: "Help about any command",
		RunE: func(_ *cobra.Command, args []string) error {
			target, _, err := root.Find(args)
			if err != nil || target == nil || (len(args) > 0 && target == root) {
				return fmt.Errorf("unknown help topic %q", strings.Join(args, " "))
			}
			target.InitDefaultHelpFlag()
			return target.Help()
		},
	}
}

// Run executes the command line and returns the exit code. It does not call
// os.Exit and changes no global state.
//
// Cobra itself exits with code 1 when a Windows program is started by a
// double-click, unless cobra.MousetrapHelpText is empty. The
// discover command clears it in its main function. A program that
// calls Run decides this for itself.
func Run(args []string, stdout, stderr io.Writer) int {
	// Ctrl-C or SIGTERM cancels the run's context, so the run stops and its
	// deferred cleanup (the folder of a base tree) still runs.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// After the first signal the default comes back, so a second one ends a
	// slow cleanup at once.
	go func() {
		<-ctx.Done()
		stop()
	}()
	return runWithContext(ctx, args, stdout, stderr, time.Now, defaultDeps())
}

func run(args []string, stdout, stderr io.Writer, now func() time.Time) int {
	return runWith(args, stdout, stderr, now, defaultDeps())
}

// runWith is run with injected dependencies.
func runWith(args []string, stdout, stderr io.Writer, now func() time.Time, d deps) int {
	return runWithContext(context.Background(), args, stdout, stderr, now, d)
}

// runWithContext is runWith under a context that ends the run when it is done.
func runWithContext(ctx context.Context, args []string, stdout, stderr io.Writer, now func() time.Time, d deps) int {
	root := newRootWith(now, d)
	root.SetArgs(args)
	root.SetOut(stdout)
	root.SetErr(stderr)
	if d.stdin != nil {
		root.SetIn(d.stdin)
	}
	if err := root.ExecuteContext(ctx); err != nil {
		var ee *exitError
		if errors.As(err, &ee) {
			if ee.msg != "" {
				fmt.Fprintf(stderr, "discover: %s\n", ee.msg)
			}
			return ee.code
		}
		if ctx.Err() != nil && errors.Is(err, ctx.Err()) {
			fmt.Fprintln(stderr, "discover: stopped")
			return ExitError
		}
		fmt.Fprintf(stderr, "discover: %v\n", err)
		fmt.Fprintln(stderr, `Run "discover --help" for usage.`)
		return ExitError
	}
	return ExitOK
}

// rootArgs takes no arguments. The root command has subcommands, so a word
// that is not a flag is a command that does not exist, and the error names
// the closest ones, as cobra's own check does when a command has no Args.
func rootArgs(cmd *cobra.Command, args []string) error {
	if len(args) == 0 {
		return nil
	}
	msg := fmt.Sprintf("unknown command %q for %q", args[0], cmd.CommandPath())
	// Cobra's own check uses its default distance of 2 when none is set.
	if cmd.SuggestionsMinimumDistance <= 0 {
		cmd.SuggestionsMinimumDistance = 2
	}
	if sugg := cmd.SuggestionsFor(args[0]); len(sugg) > 0 {
		msg += "\n\nDid you mean this?\n"
		for _, s := range sugg {
			msg += "\t" + s + "\n"
		}
	}
	return errors.New(msg)
}
