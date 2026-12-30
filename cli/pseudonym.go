package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/user"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/detect"
	"github.com/trustabl/shadow-ai/endpoint"
	"github.com/trustabl/shadow-ai/pseudonym"
	"github.com/trustabl/shadow-ai/report"
	discover "github.com/trustabl/shadow-ai/run"
	"github.com/trustabl/shadow-ai/schema"
	"github.com/trustabl/shadow-ai/signatures"
	"github.com/trustabl/shadow-ai/state"
)

const (
	pseudonymFlag  = "pseudonymize"
	pseudonymUsage = "put a stand-in in place of the name of each person, account and machine (docs/pseudonymize.md)"

	// The key of the stand-ins in the OS keychain: the id of its item, the
	// name of its field, and what the key file says when the key is there.
	keyItem       = "pseudonym-key"
	keyField      = "key"
	keyInKeychain = "in the OS keychain"

	// notOthers ends a note about a run whose key no other run has.
	notOthers = "so the stand-ins in this report are not those of any other run. " +
		"Set " + pseudonym.KeyVariable + " to a secret of your own to get the same ones every time"
)

// names puts stand-ins in the place of names in what a command prints, writes
// and sends. A nil one changes nothing: a command without --pseudonymize takes
// the same way through it.
type names struct {
	r *pseudonym.Replacer
	// out is stdout as the command got it. A report that is printed goes there:
	// its names are replaced already.
	out io.Writer
	// keyed is true when the key was given, so none is looked for.
	keyed bool
	// here is the people and the accounts of the machine that was scanned.
	here []string
}

// withNames runs a command. With --pseudonymize, everything the command prints
// from the start has the names in it replaced, and so has the error it ends with.
func withNames(cmd *cobra.Command, d deps, run func(n *names) error) error {
	on, err := cmd.Flags().GetBool(pseudonymFlag)
	if err != nil {
		return err
	}
	if !on {
		return run(nil)
	}
	n := &names{r: pseudonym.New(), out: cmd.OutOrStdout()}
	m := d.machine()
	n.learnUser(m.Home)
	cmd.SetOut(n.r.Writer(n.out))
	cmd.SetErr(n.r.Writer(cmd.ErrOrStderr()))
	if m.Getenv != nil {
		if text, set := m.Getenv(pseudonym.KeyVariable); set {
			key, err := pseudonym.ParseKey(text)
			if err != nil {
				return usageError("%s: %v. One way to make a key: openssl rand -hex 32", pseudonym.KeyVariable, err)
			}
			n.r.UseKey(key)
			n.keyed = true
		}
	}
	return n.err(run(n))
}

// learnUser learns who runs the command and on what, since paths and errors
// name them before anything is read.
func (n *names) learnUser(homes ...string) {
	var accounts, machines []string
	if u, err := user.Current(); err == nil {
		accounts = append(accounts, u.Username)
		homes = append(homes, u.HomeDir)
	}
	if home, err := os.UserHomeDir(); err == nil {
		homes = append(homes, home)
	}
	if host, err := os.Hostname(); err == nil {
		machines = append(machines, host)
	}
	slices.Sort(homes)
	for _, home := range slices.Compact(homes) {
		n.r.LearnHome(home)
	}
	n.r.Learn(nil, accounts, machines)
}

// learnEnv learns the machine that is scanned.
func (n *names) learnEnv(env endpoint.Env) {
	if n != nil {
		n.r.LearnHome(env.Current.Path)
		n.r.Learn(nil, []string{env.Current.Account}, []string{env.Hostname})
	}
}

// learnHomes learns the accounts of the machine that was scanned, also those
// with nothing in the report: an agent can be called after any of them.
func (n *names) learnHomes(res *endpoint.Result) {
	if n == nil || res == nil {
		return
	}
	var people, accounts []string
	for _, h := range res.Homes {
		people = append(people, h.Owner.Person)
		accounts = append(accounts, h.Account)
	}
	n.r.Learn(people, accounts, nil)
	n.here = slices.Concat(people, accounts)
}

// learnRun learns from what a run read, and not only from what it reports.
func (n *names) learnRun(res *discover.Result) {
	if n == nil {
		return
	}
	n.learnHomes(res.Machine)
	for _, pass := range res.Passes {
		if pass.Output != nil {
			n.r.LearnFrom(pass.Output.Observations)
		}
	}
}

// keep says which names are products', so that nobody's name takes them out.
func (n *names) keep(b *signatures.Bundle, catalog []connector.Info) {
	if n == nil {
		return
	}
	out := []string{"Trustabl"} // in the names of this tool, the Analyzer and their files
	for _, info := range catalog {
		out = append(out, info.ID, info.Name)
	}
	for _, p := range b.Products {
		out = append(out, p.ID, p.Name, p.Vendor, p.Publisher)
	}
	for _, p := range b.PersonalAgents {
		out = append(out, p.ID, p.Name, p.Vendor)
	}
	for _, p := range b.Frameworks {
		out = append(out, p.ID, p.Name, p.Vendor)
	}
	for _, p := range b.EnforcementPrograms {
		out = append(out, p.ID, p.Name, p.Vendor)
	}
	for _, p := range b.WorkflowActions {
		out = append(out, p.ID, p.Name, p.Vendor)
	}
	for _, p := range b.PolicyToolkits {
		out = append(out, p.Mechanism)
	}
	n.r.Keep(out...)
}

// prepare readies n for a command that opens no state of its own.
func (n *names) prepare(cmd *cobra.Command, d deps, b *signatures.Bundle) error {
	if n == nil {
		return nil
	}
	reg, err := d.registry()
	if err != nil {
		return err
	}
	n.keep(b, catalog(reg))
	dir, err := stateFolder(cmd, d)
	if err != nil {
		dir = "" // a keychain or a key of this run's own does without one
	}
	return n.findKey(cmd.ErrOrStderr(), d.keyring(false), dir, nil)
}

// findKey takes the key that earlier runs used, or makes one and keeps it: in
// the OS keychain, or else in a file in the state folder dir that only its owner
// can read. st is the state when the command has it open; if it has not, it is
// opened for a new key alone. dir is "" when no state folder can be used. What the
// person has to know goes to stderr, and the key never does.
func (n *names) findKey(stderr io.Writer, ring detect.Keyring, dir string, st *state.State) error {
	if n == nil || n.keyed {
		return nil
	}
	key, found := storedKey(ring, dir)
	if (found == keyNone || found == keyGone) && st == nil && dir != "" {
		opened, err := state.Open(dir)
		if errors.Is(err, state.ErrLocked) {
			return lockedError(dir)
		}
		if err == nil {
			defer opened.Close()
			st = opened
			key, found = storedKey(ring, dir) // another run may have made one by now
		}
	}
	switch found {
	case keyStored:
		noteKeychain(dir, st)
	case keyUnreadable:
		fmt.Fprintf(stderr, "note: the key of the stand-ins cannot be read here, %s\n", notOthers)
		return nil // the Replacer has a key of its own
	case keyNone, keyGone:
		where := ""
		if key, where = keepNewKey(ring, st); where == "" {
			fmt.Fprintf(stderr, "note: the key of the stand-ins could not be kept, %s\n", notOthers)
			return nil
		}
		if found == keyGone {
			fmt.Fprintln(stderr, "note: the key of the stand-ins is gone from the OS keychain")
		}
		fmt.Fprintf(stderr, "note: this run made a key for the stand-ins and kept it in %s. A report made with another key has other stand-ins\n", where)
	}
	n.r.UseKey(key)
	return nil
}

// keyFound is what became of looking for the key.
type keyFound int

const (
	keyStored     keyFound = iota
	keyNone                // no run has kept one
	keyGone                // it was in the keychain, and is not any more
	keyUnreadable          // it is there, and this run cannot read it
)

// storedKey looks for the key an earlier run kept. The state folder says when it
// is in a keychain that this run cannot open: a run from cron then uses a key of
// its own and says so, and never makes a second one that is kept.
func storedKey(ring detect.Keyring, dir string) (pseudonym.Key, keyFound) {
	parse := func(text string) (pseudonym.Key, keyFound) {
		key, err := pseudonym.ParseKey(text)
		if err != nil {
			return pseudonym.Key{}, keyUnreadable
		}
		return key, keyStored
	}
	item, chainErr := ring.Get(keyItem)
	if chainErr == nil {
		return parse(item.Credential[keyField])
	}
	var text string
	var err error
	if dir != "" {
		text, err = state.PseudonymKey(dir)
	}
	switch {
	case errors.Is(chainErr, detect.ErrItemDamaged), err != nil:
		return pseudonym.Key{}, keyUnreadable
	case text == "":
		return pseudonym.Key{}, keyNone
	case text == keyInKeychain && errors.Is(chainErr, detect.ErrNotStored):
		return pseudonym.Key{}, keyGone
	case text == keyInKeychain:
		return pseudonym.Key{}, keyUnreadable
	}
	return parse(text)
}

// keepNewKey makes a key and keeps it. It says where, or "" when it could not. st
// is nil when there is no state folder.
func keepNewKey(ring detect.Keyring, st *state.State) (key pseudonym.Key, where string) {
	key = pseudonym.NewKey()
	err := ring.Set(keyItem, detect.Item{Form: keyField, Credential: detect.Secret{keyField: key.Reveal()}})
	switch {
	case err == nil && st != nil:
		_ = st.SetPseudonymKey(keyInKeychain) // for a run that cannot open the keychain
		return key, "the OS keychain"
	case err == nil:
		return key, "the OS keychain"
	case st != nil && st.SetPseudonymKey(key.Reveal()) == nil:
		return key, "the state folder"
	}
	return key, ""
}

// noteKeychain leaves a note in a state folder that says nothing of the key yet:
// the key is in the keychain. A later run that finds the keychain locked then does
// not make a second one in this folder. The run does without the note when it
// cannot leave it.
func noteKeychain(dir string, st *state.State) {
	silent := func() bool {
		text, err := state.PseudonymKey(dir)
		return err == nil && text == ""
	}
	if dir == "" || !silent() {
		return
	}
	if st == nil {
		opened, err := state.Open(dir)
		if err != nil {
			return
		}
		defer opened.Close()
		if st = opened; !silent() {
			return // another run wrote there by now
		}
	}
	_ = st.SetPseudonymKey(keyInKeychain)
}

// report is r with stand-ins in it, in order.
func (n *names) report(r *schema.Report) *schema.Report {
	if n == nil {
		return r
	}
	return report.Sorted(n.r.Report(r))
}

// stdout is where a command prints the report itself.
func (n *names) stdout(cmd *cobra.Command) io.Writer {
	if n == nil {
		return cmd.OutOrStdout()
	}
	return n.out
}

// page is the page data with stand-ins in it. It comes after report.
func (n *names) page(p report.Page) report.Page {
	if n == nil {
		return p
	}
	// Only the part before the @: the page takes the rest for the company's.
	p.RunBy, _, _ = strings.Cut(n.r.Person(p.RunBy), "@")
	if p.Push != nil {
		p.Push = &report.PagePush{To: n.r.Text(p.Push.To), Outcome: p.Push.Outcome}
	}
	sources := make(map[string]report.PageSource, len(p.Sources))
	for id, s := range p.Sources {
		s.Where, s.Setup = n.r.Text(s.Where), n.r.Text(s.Setup)
		sources[id] = s
	}
	p.Sources = sources
	aliases := make(map[string][]string, len(p.DeviceAliases))
	for id, machines := range p.DeviceAliases {
		aliases[n.r.ID(id)] = replaced(machines, n.r.Machine)
	}
	p.DeviceAliases = aliases
	p.Apps = slices.Clone(p.Apps)
	for i := range p.Apps {
		p.Apps[i].Servers = replaced(p.Apps[i].Servers, func(s string) string { return n.r.NamedBy(n.here, s) })
	}
	p.Setups = slices.Clone(p.Setups)
	for i, s := range p.Setups {
		p.Setups[i].Repo = n.r.Repo(s.Repo)
		p.Setups[i].Servers = replaced(s.Servers, func(name string) string { return n.r.InRepo(s.Repo, name) })
	}
	return p
}

// replaced is the list with what in gives for each entry, as a sorted set.
func replaced(list []string, in func(string) string) []string {
	var out []string
	for _, s := range list {
		out = append(out, in(s))
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// agents are the agents the gate prints, with the ids and the names they have in
// the replaced report.
func (n *names) agents(list []schema.Agent, r *schema.Report) []schema.Agent {
	if n == nil {
		return list
	}
	nameOf := map[string]string{}
	for _, a := range r.Agents {
		nameOf[a.ID] = a.Name
	}
	out := slices.Clone(list)
	for i, a := range out {
		out[i].ID = n.r.ID(a.ID)
		if name, ok := nameOf[out[i].ID]; ok {
			out[i].Name = name
		}
	}
	slices.SortStableFunc(out, func(a, b schema.Agent) int { return strings.Compare(a.ID, b.ID) })
	return out
}

// err is an error with the names in its text replaced and the same exit code.
func (n *names) err(err error) error {
	var ee *exitError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &ee):
		return &exitError{code: ee.code, msg: n.r.Text(ee.msg)}
	}
	return errors.New(n.r.Text(err.Error()))
}
