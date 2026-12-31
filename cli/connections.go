package cli

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/detect"
	"github.com/trustabl/shadow-ai/repos"
)

// newConnectionsCommand tries the credential of each source that is set up here, or of
// those that are named. It reads with what a run would read with, keeps nothing, and
// leaves the state folder alone, so it can work beside a run.
func newConnectionsCommand(now func() time.Time, d deps) *cobra.Command {
	var orgs []string
	cmd := &cobra.Command{
		Use:   "connections [ID...]",
		Short: "Try the credential of each source that is set up here",
		Long: "Try the credential of each source that is set up here, or of the sources you name,\n" +
			"with a few read-only requests. A credential is never shown. Borrowed means that it\n" +
			"belongs to another program on this machine.\n\n" +
			"Exit codes: 0 every credential works, 2 bad arguments or an internal error, 5 one does\n" +
			"not work, or a source you named is not set up here.",
		RunE: func(cmd *cobra.Command, args []string) error {
			return runConnections(cmd, args, orgs, now, d)
		},
	}
	cmd.Flags().StringArrayVar(&orgs, "org", nil, "an organization that a run will read, as `PROVIDER:NAME` such as github:acme (repeatable)")
	return cmd
}

func runConnections(cmd *cobra.Command, args, orgFlag []string, now func() time.Time, d deps) error {
	stdout, stderr := cmd.OutOrStdout(), cmd.ErrOrStderr()
	bundle, err := loadSignatures(cmd)
	if err != nil {
		return err
	}
	reg, err := d.registry()
	if err != nil {
		return err
	}
	orgs, orgIDs, err := parseOrgs(orgFlag)
	if err != nil {
		return err
	}
	var named, scans []string
	for _, id := range args {
		if line := scanUse(id); line != "" {
			scans = append(scans, line)
			continue
		}
		if _, ok := reg.Get(id); !ok {
			// It is not echoed: it may be a token pasted by mistake.
			return errors.New(unknownSource(reg))
		}
		named = append(named, id)
	}
	for _, line := range scans {
		fmt.Fprintln(stdout, line)
	}
	// As in a run, --org names its code host.
	for _, id := range orgIDs {
		if !slices.Contains(named, id) {
			named = append(named, id)
		}
	}
	only := named
	switch {
	case len(args) == 0:
		only = nil // every source that is set up
	case len(named) == 0:
		return nil
	}
	plan, err := detect.Survey(cmd.Context(), detect.Options{
		Registry: reg,
		Machine:  withOrgs(d.machine(), orgs),
		Keyring:  d.keyring(d.terminal(stderr).Interactive()),
		Only:     only,
		Named:    named,
		Client:   connector.NewClient(d.clientOptions()),
	})
	if err != nil {
		return err
	}
	conns, others := connectionsOf(plan, len(only) > 0)
	if line := tryingLine(conns); line != "" {
		fmt.Fprintf(stderr, "%s\n\n", line)
	}
	if err := tryAll(cmd.Context(), trialRunner(d, bundle, now), reg, conns); err != nil {
		return err
	}
	if _, err := fmt.Fprint(stdout, connectionsText(plan, conns, others)); err != nil {
		return err
	}
	if slices.ContainsFunc(conns, func(c *connection) bool { return c.row && !c.works }) {
		return &exitError{code: ExitPartial}
	}
	return nil
}

// connection is one source that is set up here, or that something here gives away.
type connection struct {
	detect.Source
	keychain bool
	// row is true for a source with something to use, or that was named. Any other has
	// only a line that says what it still needs.
	row bool
	// tried is true for one whose credential was sent to its service, by detection or by
	// this command, and pending until this command did.
	tried, pending bool
	works          bool
	result         string
	lines          []string
}

func (c *connection) say(line string) {
	if line != "" {
		c.lines = append(c.lines, line)
	}
}

// connectionsOf picks the sources of a plan that have something to say, and counts the
// others. When some were named, the plan holds only those, and each has a row.
func connectionsOf(plan *detect.Plan, named bool) (conns []*connection, others int) {
	for _, s := range plan.Sources {
		if s.Status == detect.StatusLeftOut {
			continue
		}
		c := &connection{Source: s, keychain: plan.Keychain}
		// A run also gives such a source the hosts that others find. Here it has its own.
		hostless := slices.Contains(s.Info.Needs, connector.NeedHosts) && len(connector.SplitList(s.Settings[connector.NeedHosts])) == 0
		switch {
		case !named && (hostless || s.Status == detect.StatusNotDetected && !s.Asked):
			others++
			continue
		case hostless:
			c.unset("list the hosts to read in " + detect.VarName(s.ID, connector.NeedHosts) + ".")
		case s.Status == detect.StatusReady:
			c.row, c.tried, c.pending = true, true, true
		case s.Problem != nil && s.From != "":
			c.tried = true
			c.settle(s.Problem)
		case s.Validated && c.needsOrg():
			// Its service took the credential while it was looked for. What is missing
			// is what to read with it.
			c.tried = true
			c.settle(nil)
			c.say("name the organization to read: discover --org " + s.ID + ":NAME")
		case named || s.Asked || s.Unusable || s.Status == detect.StatusNotAllowed:
			switch why := whyNot(s); {
			case c.needsOrg():
				c.unset(why + ", or name the organization with --org " + s.ID + ":NAME")
			case s.Status == detect.StatusMissing && c.keychain && len(s.Notes) == 0:
				c.unset(why + ", or store a credential: discover connect " + s.ID)
			default:
				c.unset(why + ".")
			}
		case s.Status == detect.StatusFailed:
			c.say(whyNot(s) + ".")
		default:
			c.say(c.notYet(plan))
		}
		conns = append(conns, c)
	}
	return conns, others
}

// unset makes the row of a source that cannot be tried.
func (c *connection) unset(why string) {
	c.row, c.result = true, notConnected
	if c.Locked {
		c.result = "locked"
	}
	c.say(why)
}

// settle makes the row of a source from how its credential did.
func (c *connection) settle(p *connector.Problem) {
	c.row, c.works, c.result = true, p == nil, resultOf(p, c.Access)
	if c.Status == detect.StatusReady && c.Borrowed() {
		// Such as why it is not the stored one.
		if why := whyNot(c.Source); why != "" {
			c.say(why + ".")
		}
	}
	switch {
	case p != nil && credentialOf(c) == noneNeeded && len(c.Info.Spec.Credentials) > 0 && (p.Code == connector.CodeCredentialRefused || p.Code == connector.CodeMissingPermission):
		c.say(serviceName(c.Info) + " refused a request that had no credential. Add one: " + c.ownOne())
	case p != nil && p.Code == connector.CodeCredentialRefused:
		c.say(reasonFor(c.Info, c.Settings, p) + " " + c.renew())
	case p != nil:
		c.say(reasonFor(c.Info, c.Settings, p))
	case mayAlso(c.Access) != "":
		c.say("this credential " + mayAlso(c.Access) + ". Discover only reads, but a read-only one is safer: " + c.ownOne())
	}
}

// ownOne says how to give Discover a credential of its own for the source.
func (c *connection) ownOne() string {
	forms := c.Info.Spec.Credentials
	if c.keychain || len(forms) == 0 {
		return "discover connect " + c.ID
	}
	return "set " + detect.FormVars(c.ID, c.Info.Spec, forms[0], c.Settings)
}

// renew says where the credential in use is renewed.
func (c *connection) renew() string {
	switch {
	case c.Origin == detect.OriginEnv:
		return "Set a new one in " + c.From + "."
	case c.Origin == detect.OriginKeychain:
		return "Store a new one: discover connect " + c.ID
	case c.From == c.Info.Spec.Ambient:
		return "It comes from the " + c.From + "."
	case len(c.Info.Spec.Credentials) == 0:
		return "It comes from " + c.From + "."
	}
	owner, program := lender(c.From)
	how := "Set a new one in " + owner
	if program {
		how = "Sign in to " + owner + " again"
	}
	return how + ", or give Discover one of its own: " + c.ownOne()
}

// lender is whom a borrowed credential belongs to: a program, such as gh for "gh auth
// token", or else the variable or the file that holds it.
func lender(from string) (name string, program bool) {
	name, _, _ = strings.Cut(from, " ")
	return name, name != strings.ToUpper(name) && !strings.HasPrefix(name, "~")
}

// needsOrg is true for a code host with a credential and no organization to read.
func (c *connection) needsOrg() bool {
	return c.Info.Category == connector.CategoryCode && c.From != "" && strings.TrimSpace(c.Settings[repos.OrgsSetting]) == ""
}

// notYet says what a source that nobody set up still needs, and how it was noticed.
func (c *connection) notYet(plan *detect.Plan) string {
	why, owner := whyNot(c.Source), ""
	if c.From != "" {
		owner, _ = lender(c.From)
	}
	switch {
	case c.Status == detect.StatusNotNamed:
		return "in CI (" + plan.CI + "), a run uses the credential of " + owner + " only for a source you name. To try it: discover connections " + c.ID
	case owner != "":
		return owner + " has a credential for it, but more is needed: " + why + "."
	case len(c.Notes) > 0:
		return why + "."
	case len(c.Info.Spec.Credentials) > 0 && c.Info.Spec.Ambient == "":
		return c.sign() + ", but there is no credential yet. Add one: " + c.ownOne()
	}
	return strings.TrimSpace(c.sign() + ", but it is not set up. " + sentence(why))
}

// sign says how a source was noticed on this machine.
func (c *connection) sign() string {
	if len(c.Signals) == 0 {
		return "it was found on this machine"
	}
	switch p := c.Signals[0]; p.Kind {
	case connector.ProbeApp:
		return "its app is on this machine"
	case connector.ProbeEnv:
		return p.Name + " is set here"
	case connector.ProbeProcess:
		return p.Name + " is running here"
	default:
		return p.Name + " is on this machine"
	}
}

// tryingLine says how much is about to be asked, or "" when that is nothing.
func tryingLine(conns []*connection) string {
	n, what := 0, "credential"
	for _, c := range conns {
		if c.tried {
			n++
			if credentialOf(c) == noneNeeded {
				what = "source"
			}
		}
	}
	switch n {
	case 0:
		return ""
	case 1:
		return "Trying 1 " + what + " with read-only requests."
	}
	return fmt.Sprintf("Trying %d %ss with read-only requests.", n, what)
}

// tryAll tries what is pending, a few at a time.
func tryAll(ctx context.Context, r *connector.Runner, reg *connector.Registry, conns []*connection) error {
	var wg sync.WaitGroup
	sem := make(chan struct{}, connector.DefaultConcurrency)
	for _, c := range conns {
		if !c.pending {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			source, _ := reg.Get(c.ID)
			c.settle(connector.ProblemOf(r.Try(ctx, jobFor(source, c.Settings, c.Credential))))
			c.pending = false
		}()
	}
	wg.Wait()
	return ctx.Err()
}

const noneNeeded = "none needed"

// credentialOf names the credential of a source by where it comes from, never by a value.
func credentialOf(c *connection) string {
	spec := c.Info.Spec
	open := c.From != "" && c.From == spec.Ambient && c.Info.Category == connector.CategoryTelemetry
	switch {
	case open, c.From == "" && c.Status == detect.StatusReady:
		return noneNeeded
	case c.From == "" && c.Locked:
		return "OS keychain"
	case c.From == "":
		return "none"
	case c.From == spec.Ambient:
		return c.From
	case strings.Contains(c.From, ", "):
		return detect.VarPrefix(c.ID) + "* variables"
	case len(spec.Credentials) > 0 && c.Borrowed():
		owner, _ := lender(c.From)
		return owner + " (borrowed)"
	}
	return c.From
}

func connectionsText(plan *detect.Plan, conns []*connection, others int) string {
	var sb strings.Builder
	rows := slices.ContainsFunc(conns, func(c *connection) bool { return c.row })
	if rows {
		tw := tabwriter.NewWriter(&sb, 0, 8, 2, ' ', 0)
		fmt.Fprintln(tw, "SOURCE\tCREDENTIAL\tRESULT")
		for _, c := range conns {
			if c.row {
				fmt.Fprintf(tw, "%s\t%s\t%s\n", c.ID, credentialOf(c), c.result)
			}
		}
		_ = tw.Flush() // a Builder takes every write
	} else {
		sb.WriteString("No source is set up here, so there is nothing to try.\n")
	}
	var lines []string
	for _, c := range conns {
		for _, line := range c.lines {
			lines = append(lines, c.ID+": "+line)
		}
	}
	if !plan.Keychain && !slices.ContainsFunc(conns, func(c *connection) bool { return c.Locked }) {
		lines = append(lines, "The OS keychain cannot be used here ("+plan.KeychainWhy+"), so a credential that is stored in it is missing above.")
	}
	if plan.Elevated {
		lines = append(lines, "Discover runs as an administrator here, so it asks no other program for its login.")
	}
	if len(lines) > 0 {
		sb.WriteString("\n" + strings.Join(lines, "\n") + "\n")
	}
	switch {
	case !rows:
		sb.WriteString("\nSee every source: discover sources\n")
	case others == 1:
		sb.WriteString("\nThe other source is not set up here. See them all: discover sources\n")
	case others > 1:
		fmt.Fprintf(&sb, "\nThe other %d sources are not set up here. See them all: discover sources\n", others)
	}
	return sb.String()
}
