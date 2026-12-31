package cli

import (
	"slices"

	"github.com/spf13/cobra"

	"github.com/trustabl/shadow-ai/code"
)

// sourceFlags are the flags that choose which sources a survey or a run uses.
type sourceFlags struct {
	yes        bool
	only, skip []string
}

func addSourceFlags(cmd *cobra.Command, f *sourceFlags) {
	cmd.Flags().BoolVar(&f.yes, "yes", false, "no prompts; a borrowed credential is used only for a source named with --only")
	cmd.Flags().StringSliceVar(&f.only, "only", nil, "use only these sources, named by `IDS`; naming code or endpoint limits the two scans too")
	cmd.Flags().StringSliceVar(&f.skip, "skip", nil, "leave out these sources, named by `IDS`")
}

// endpointID is the source id of the scan of this machine.
const endpointID = "endpoint"

// scanIDs are the scans built into this program. They are not connectors,
// but --only and --skip name them as they name connectors, and sources lists
// them.
var scanIDs = []string{code.ConnectorID, endpointID}

// scanLeftOut says why --only or --skip leaves a scan out, in the words the
// survey uses for a connector, or is empty when the scan runs. A scan named
// with --skip never runs. Once --only names a scan, a scan it does not name
// does not run; an --only list that names no scan limits connectors only.
func (f sourceFlags) scanLeftOut(id string) string {
	switch {
	case slices.Contains(f.skip, id):
		return "left out with --skip"
	case slices.ContainsFunc(f.only, func(s string) bool { return slices.Contains(scanIDs, s) }) &&
		!slices.Contains(f.only, id):
		return "not named with --only"
	}
	return ""
}
