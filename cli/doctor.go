package cli

import (
	"errors"
	"fmt"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/detect"
)

const unattendedRule = "No prompts; a borrowed credential is used only for a source named with --only."

// untestedLine closes any list that holds an untested source.
const untestedLine = connector.UntestedLabel + ": an untested source has never run against a real account. " +
	"Tell us how one went: trustabl-discover feedback ID\n"

func newDoctorCommand(now func() time.Time, d deps) *cobra.Command {
	var f sourceFlags
	cmd := &cobra.Command{
		Use:   "doctor",
		Short: "Show which sources are found and which credential each would use",
		// A fixed message: cobra's NoArgs error would echo the argument.
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) > 0 {
				return errors.New("doctor takes no arguments")
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, _ []string) error {
			b, err := loadSignatures(cmd)
			if err != nil {
				return err
			}
			reg, err := d.registry()
			if err != nil {
				return err
			}
			st, err := openState(cmd, d)
			if err != nil {
				return err
			}
			defer st.Close()
			plan, err := detect.Survey(cmd.Context(), detect.Options{
				Registry: reg,
				Machine:  d.machine(),
				Keyring:  d.keyring(false),
				Store:    st,
				Yes:      f.yes,
				Only:     f.only,
				Skip:     f.skip,
				Named:    f.only,
				Builtin:  scanIDs,
				Hosts:    d.hosts,
			})
			if err != nil {
				return err
			}
			if err := printDoctor(cmd, plan, signaturesLine(b, now()), f); err != nil {
				return err
			}
			warnIfStale(cmd.ErrOrStderr(), b, now())
			return nil
		},
	}
	addSourceFlags(cmd, &f)
	return cmd
}

func printDoctor(cmd *cobra.Command, plan *detect.Plan, sigLine string, f sourceFlags) error {
	w := cmd.OutOrStdout()
	var sb strings.Builder
	sb.WriteString("Trustabl Discover doctor\n")
	sb.WriteString(sigLine)
	if plan.Keychain {
		sb.WriteString("keychain: available\n")
	} else {
		fmt.Fprintf(&sb, "keychain: not available (%s). Credentials come from environment variables only.\n", plan.KeychainWhy)
	}
	if plan.CI != "" {
		fmt.Fprintf(&sb, "CI: detected (%s). %s\n", plan.CI, unattendedRule)
	} else {
		sb.WriteString("CI: not detected\n")
	}
	if plan.Elevated {
		sb.WriteString("elevated: yes. Programs on PATH are not run, so CLI sessions are not borrowed.\n")
	}
	if plan.Yes {
		sb.WriteString("--yes: no prompts; a borrowed credential is used only for a source named with --only.\n")
	}
	scans := []connector.Info{codeScanInfo(), endpointScanInfo()}
	untested := false
	for _, info := range scans {
		untested = untested || !info.Tested.Live()
	}
	if len(plan.Sources) == 0 {
		sb.WriteString("\nNo connectors are built into this version.\n")
	} else {
		sb.WriteString("\n")
		tw := tabwriter.NewWriter(&sb, 0, 8, 2, ' ', 0)
		fmt.Fprintln(tw, "SOURCE\tSTATUS\tCREDENTIAL\tDETECTED BY\tFILLS\tTESTED")
		var notes []string
		for _, s := range plan.Sources {
			untested = untested || !s.Info.Tested.Live()
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", s.ID, s.Status, credentialCell(s),
				signalsCell(s.Signals), rolesCell(s.Info.Roles), s.Info.Tested.Describe())
			notes = append(notes, sourceNotes(s, plan.Keychain)...)
		}
		if err := tw.Flush(); err != nil {
			return err
		}
		sb.WriteString("\n")
		for _, n := range notes {
			sb.WriteString(n + "\n")
		}
	}
	sb.WriteString(scansLine(scans, f))
	if untested {
		sb.WriteString(untestedLine)
	}
	_, err := fmt.Fprint(w, sb.String())
	return err
}

// scansLine names the scans built into this program, which need no
// credential, with their test status, and why --only or --skip leaves one out.
func scansLine(scans []connector.Info, f sourceFlags) string {
	parts := make([]string, len(scans))
	for i, info := range scans {
		state := info.Tested.Describe()
		if why := f.scanLeftOut(info.ID); why != "" {
			state += ", " + why
		}
		parts[i] = info.ID + " (" + state + ")"
	}
	return "Built in: " + strings.Join(parts, ", ") + ". They need no credential.\n"
}

func credentialCell(s detect.Source) string {
	switch s.Status {
	case detect.StatusRefused:
		if s.From != "" {
			return s.From + " (refused)"
		}
		return "none"
	case detect.StatusIncomplete:
		return "none"
	}
	if s.From == "" {
		if s.Skipped {
			return "none (prompt skipped)"
		}
		return "none"
	}
	if s.Borrowed() {
		return s.From + " (borrowed)"
	}
	return s.From
}

func signalsCell(signals []connector.Probe) string {
	var parts []string
	for _, p := range signals {
		switch p.Kind {
		case connector.ProbeCommand:
			parts = append(parts, p.Name+" on PATH")
		case connector.ProbeApp:
			parts = append(parts, p.Name+" app")
		case connector.ProbeEnv:
			parts = append(parts, p.Name+" set")
		case connector.ProbeProcess:
			parts = append(parts, p.Name+" running")
		default:
			parts = append(parts, p.Name)
		}
	}
	if len(parts) == 0 {
		return "-"
	}
	return strings.Join(parts, ", ")
}

func rolesCell(roles []connector.Role) string {
	parts := make([]string, len(roles))
	for i, r := range roles {
		parts[i] = string(r)
	}
	return strings.Join(parts, ", ")
}

// sourceNotes are the lines under the table for one source. keychain says
// whether connect can store a credential here.
func sourceNotes(s detect.Source, keychain bool) []string {
	var out []string
	switch {
	case s.Why == "":
	case s.Status == detect.StatusFailed:
		out = append(out, fmt.Sprintf("%s: detection failed (%s)", s.ID, s.Why))
	default:
		out = append(out, fmt.Sprintf("%s: %s", s.ID, s.Why))
	}
	for _, n := range s.Notes {
		out = append(out, fmt.Sprintf("%s: %s", s.ID, n))
	}
	if s.Access != "" || len(s.Scopes) > 0 {
		level, scopes := string(s.Access), "none reported"
		if level == "" {
			level = "unknown"
		}
		if len(s.Scopes) > 0 {
			scopes = strings.Join(s.Scopes, ", ")
		}
		out = append(out, fmt.Sprintf("%s: access: %s, scopes: %s.", s.ID, level, scopes))
		verb := ""
		switch s.Access {
		case connector.AccessWrite:
			verb = "can change data"
		case connector.AccessAdmin:
			verb = "has admin rights"
		}
		if verb != "" {
			how := "trustabl-discover connect " + s.ID
			if forms := s.Info.Spec.Credentials; !keychain && len(forms) > 0 {
				how = "set " + detect.FormVars(s.ID, s.Info.Spec, forms[0], s.Settings)
			}
			out = append(out, fmt.Sprintf("%s: this credential %s. Discover makes read-only calls only, but a read-only credential is safer: %s", s.ID, verb, how))
		}
	}
	if forms := s.Info.Spec.Credentials; s.Status == detect.StatusMissing && len(forms) > 0 {
		switch {
		case keychain:
			out = append(out, fmt.Sprintf(`%s: run "trustabl-discover connect %s" to add a credential`, s.ID, s.ID))
		case s.Why == "" || s.Info.Spec.Ambient != "":
			// Any other Why names the variables already.
			out = append(out, fmt.Sprintf("%s: set %s to add a credential", s.ID, detect.FormVars(s.ID, s.Info.Spec, forms[0], s.Settings)))
		}
	}
	return out
}
