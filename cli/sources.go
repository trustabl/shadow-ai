package cli

import (
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/trustabl/shadow-ai/connector"
)

// docsRepo is the public repo that holds the setup pages.
const docsRepo = "https://github.com/trustabl/shadow-ai"

var (
	// releaseVersion is a version cut from a release tag, as the release
	// preflight accepts it, without the v.
	releaseVersion = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$`)
	// pseudoVersion ends a Go pseudo-version, which names a commit, not a
	// tag.
	pseudoVersion = regexp.MustCompile(`[0-9]{14}-[0-9a-f]{12}$`)
)

// untestedLine closes any list that holds an untested source.
const untestedLine = connector.UntestedLabel + ": an untested source has never run against a real account. " +
	"Tell us how one went: discover feedback ID\n"

func newSourcesCommand(d deps) *cobra.Command {
	return &cobra.Command{
		Use:   "sources",
		Short: "List every source, what it fills, its test status and its setup page",
		Long: "List every source this build knows, with what it fills, whether it has been\n" +
			"tested against a real account and the page that says how to set it up.\n" +
			"It reads nothing on this machine and makes no network call.",
		// A fixed message: cobra's NoArgs error would echo the argument.
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) > 0 {
				return errors.New("sources takes no arguments")
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, _ []string) error {
			reg, err := d.registry()
			if err != nil {
				return err
			}
			return printSources(cmd.OutOrStdout(), catalog(reg), currentBuildInfo().Version)
		},
	}
}

func printSources(w io.Writer, infos []connector.Info, version string) error {
	var sb strings.Builder
	tw := tabwriter.NewWriter(&sb, 0, 8, 2, ' ', 0)
	fmt.Fprintln(tw, "SOURCE\tNAME\tFILLS\tTESTED\tSETUP")
	untested := false
	for _, info := range infos {
		untested = untested || !info.Tested.Live()
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", info.ID, info.Name, rolesCell(info.Roles),
			info.Tested.Describe(), docsPage(info.ID))
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	fmt.Fprintf(&sb, "\nSetup pages: %s\n", docsBase(version))
	if untested {
		sb.WriteString(untestedLine)
	}
	_, err := fmt.Fprint(w, sb.String())
	return err
}

func rolesCell(roles []connector.Role) string {
	parts := make([]string, len(roles))
	for i, r := range roles {
		parts[i] = string(r)
	}
	return strings.Join(parts, ", ")
}

// docsPage is a source's setup page, from the top of the repo.
func docsPage(id string) string { return "docs/connectors/" + id + ".md" }

// docsRef is the git ref whose docs match this build: the release tag for a
// release, else main.
func docsRef(version string) string {
	if releaseVersion.MatchString(version) && !pseudoVersion.MatchString(version) {
		return "v" + version
	}
	return "main"
}

// docsBase is the folder of setup pages that matches this build.
func docsBase(version string) string {
	return docsRepo + "/tree/" + docsRef(version) + "/docs/connectors"
}

// docsFile is the web address of a file in the repo, path from the top of
// the repo, as it stands for this build.
func docsFile(version, path string) string {
	return docsRepo + "/blob/" + docsRef(version) + "/" + path
}
