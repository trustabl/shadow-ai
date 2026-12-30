package cli

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"

	"github.com/trustabl/shadow-ai/internal/lastreport"
	"github.com/trustabl/shadow-ai/internal/mcpserver"
	"github.com/trustabl/shadow-ai/internal/owneronly"
)

func newMCPCommand(now func() time.Time, d deps) *cobra.Command {
	var file string
	page := docsFile(currentBuildInfo().Version, "docs/mcp-server.md")
	cmd := &cobra.Command{
		Use:   "mcp",
		Short: "Let a coding agent ask about the newest report on this machine",
		Long: "Answer the questions of a coding agent, such as Claude Code, Codex, Cursor or\n" +
			"VS Code, about the newest report on this machine. It speaks the Model Context\n" +
			"Protocol on standard input and output. The coding agent starts this command\n" +
			"itself. The lines for its settings are on this page:\n" + page + "\n\n" +
			"It only reads a finished report. It starts no scan, opens no port, makes no\n" +
			"network call and reads no credential. What it answers becomes part of the\n" +
			"coding agent's conversation, so it goes to the company that runs the model.",
		// A fixed message: cobra's own checks would echo the arguments.
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) > 0 {
				return usageError("mcp takes no arguments; --report FILE names a report")
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runMCP(cmd, now, d, file, page)
		},
	}
	cmd.Flags().StringVar(&file, "report", "", "answer from the JSON report in `FILE` (default: the newest one your own runs on this machine wrote)")
	return cmd
}

func runMCP(cmd *cobra.Command, now func() time.Time, d deps, file, page string) error {
	if cmd.Flags().Changed("report") {
		if file == "" {
			return usageError("--report needs a file")
		}
		var err error
		if file, err = filepath.Abs(file); err != nil {
			return err
		}
	}
	reg, err := d.registry()
	if err != nil {
		return err
	}
	names := map[string]string{}
	for _, info := range catalog(reg) {
		names[info.ID] = info.Name
	}
	home, _ := os.UserHomeDir() // without it, a path is shown in full
	stderr := cmd.ErrOrStderr()
	if d.terminal(stderr).Interactive() {
		fmt.Fprintf(stderr, "A coding agent starts this command and talks to it on standard input and output.\n"+
			"See %s for its settings. Press Ctrl-C to stop.\n", page)
	}
	find := func() (string, error) { return file, nil }
	var own func(fs.FileInfo) bool // nil: the user named the report
	if file == "" {
		find = func() (string, error) { return newestReport(cmd, d) }
		own = owneronly.Own
	}
	return mcpserver.Serve(cmd.Context(), cmd.InOrStdin(), cmd.OutOrStdout(), mcpserver.Options{
		Find:        find,
		Own:         own,
		SourceNames: names,
		Version:     toolVersion(),
		Home:        home,
		Now:         now,
		Notes:       stderr,
	})
}

// newestReport is the report that the last run on this machine wrote.
func newestReport(cmd *cobra.Command, d deps) (string, error) {
	dir, err := stateFolder(cmd, d)
	if err != nil {
		return "", err
	}
	file, err := lastreport.Load(dir)
	if errors.Is(err, lastreport.ErrNone) {
		return "", mcpserver.ErrNoReport
	}
	return file, err
}
