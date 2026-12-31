// Command discover finds the AI agents a company runs.
package main

import (
	"os"

	"github.com/spf13/cobra"

	"github.com/trustabl/shadow-ai/cli"
)

func main() {
	// Cobra prints a notice and exits with code 1 when a program is started
	// by a double-click on Windows. This tool never uses 1, so that is off.
	cobra.MousetrapHelpText = ""

	os.Exit(cli.Run(os.Args[1:], os.Stdout, os.Stderr))
}
