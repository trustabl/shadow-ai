package cli

import (
	"fmt"
	"io"
	"time"

	"github.com/spf13/cobra"

	"github.com/trustabl/shadow-ai/signatures"
)

// loadSignatures returns the bundle a run uses: the built-in one, or the file
// named by --signatures when it is newer. A file that is not newer is not an
// error, since a recipe may pin last month's bundle after the binary is
// upgraded; the run goes on with the built-in bundle and says so on stderr. A
// file that cannot be trusted is an error.
func loadSignatures(cmd *cobra.Command) (*signatures.Bundle, error) {
	builtin, err := signatures.Embedded()
	if err != nil {
		return nil, err
	}
	path, err := cmd.Flags().GetString("signatures")
	if err != nil || path == "" {
		return builtin, err
	}
	file, err := signatures.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if !file.NewerThan(builtin) {
		fmt.Fprintf(cmd.ErrOrStderr(), "note: %s holds signatures %s, not newer than the built-in %s; using the built-in signatures\n",
			path, file.Version, builtin.Version)
		return builtin, nil
	}
	return file, nil
}

// signaturesLine is the line the version output ends with.
func signaturesLine(b *signatures.Bundle, now time.Time) string {
	return fmt.Sprintf("signatures: %s (%s)\n", b.Version, ageOf(b, now))
}

// ageOf is how old the detection data is.
func ageOf(b *signatures.Bundle, now time.Time) string {
	if n := b.AgeDays(now); n != 1 {
		return fmt.Sprintf("%d days old", n)
	}
	return "1 day old"
}

// warnIfStale tells the user, on stderr, that the detection data is old.
func warnIfStale(w io.Writer, b *signatures.Bundle, now time.Time) {
	if !b.Stale(now) {
		return
	}
	fmt.Fprintf(w, "warning: the detection data is %d days old (signatures %s). Update Discover, or pass --signatures with a newer bundle.\n",
		b.AgeDays(now), b.Version)
}
