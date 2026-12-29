package chromeenterprise

import (
	"context"
	"fmt"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connectors/internal/devicekit"
	"github.com/trustabl/shadow-ai/connectors/internal/googleauth"
	"github.com/trustabl/shadow-ai/connectors/internal/idkit"
	"github.com/trustabl/shadow-ai/signatures"
)

const (
	// ID is the connector's id, and the platform its records name.
	ID = "chrome-enterprise"
	// API names the Chrome Management API in a pass's endpoints and budgets.
	API = "chrome-management"

	defaultURL = "https://chromemanagement.googleapis.com"
	// apiTitle is the API as Google names it.
	apiTitle = "Chrome Management API"

	scopeBrowsers = "https://www.googleapis.com/auth/chrome.management.browsers.readonly"
	scopeProfiles = "https://www.googleapis.com/auth/chrome.management.profiles.readonly"
)

// What a pass did not read, as the report lists it.
const (
	// GapBrowsers is the list of enrolled machines, not read or not to its end.
	GapBrowsers = "chrome-browsers"
	// GapProfiles is the list of managed profiles, not read or not to its end.
	GapProfiles = "chrome-profiles"
	// GapUnreported is a machine or a profile that lists no extensions. Google
	// does not say whether it has none or Chrome sent none.
	GapUnreported = "chrome-extensions-unreported"
	// GapNotListed is a machine whose extensions Google counts and does not list.
	GapNotListed = "chrome-extensions-not-listed"
	// GapSerials is a machine with no serial number, which nothing joins to the
	// same machine in another source.
	GapSerials = "chrome-serials"
	// GapUnnamed is a machine with no name, or an AI extension in a managed
	// profile with no address. The report needs one or the other, so they are
	// left out.
	GapUnnamed = "chrome-unnamed"
	// GapShared is a record that may stand for several machines.
	GapShared = "chrome-shared-machines"
	// GapUnmanaged is what the API does not cover: other browsers, and Chrome
	// that the company does not manage.
	GapUnmanaged = "chrome-unmanaged"
)

// Connector reads a company's managed Chrome.
type Connector struct{}

// New returns the connector.
func New() *Connector { return &Connector{} }

var scopesRead = []string{scopeBrowsers, scopeProfiles}

// Info describes the connector.
func (*Connector) Info() connector.Info {
	return connector.Info{
		ID:       ID,
		Name:     "Chrome Enterprise",
		Roles:    []connector.Role{connector.RoleFound, connector.RoleIdentity},
		Category: connector.CategoryDevice,
		Free:     true,
		Mode:     connector.ModeSnapshot,
		Spec: connector.Spec{
			Settings:    googleauth.Settings(),
			Credentials: googleauth.Credentials(),
			Requirements: []string{
				"A service account with a JSON key, in a Google Cloud project with the Chrome Management API enabled, granted domain-wide delegation of chrome.management.browsers.readonly and chrome.management.profiles.readonly in the Google Admin console, and an admin for it to act as who may read managed browsers and managed profiles.",
				"Chrome sends which extensions it has only where reporting is on: managed browser reporting for enrolled machines, managed profile reporting for profiles. Both are off until an admin turns them on.",
			},
			Permissions: append([]string(nil), scopesRead...),
		},
		Probes: []connector.Probe{
			{Kind: connector.ProbeFile, Name: "/etc/opt/chrome/policies/enrollment/CloudManagementEnrollmentToken", OS: "linux"},
			{Kind: connector.ProbeFile, Name: "/Library/Google/Chrome/CloudManagementEnrollmentToken", OS: "darwin"},
			{Kind: connector.ProbeEnv, Name: "TRUSTABL_CHROME_ENTERPRISE_ADMIN_EMAIL"},
		},
		Gaps:    []string{GapUnmanaged},
		Budgets: []connector.Budget{{API: googleauth.API, Requests: 10}, {API: API, Requests: 3000}},
	}
}

// Detect finds a service account key where Google's own tooling keeps one, and
// checks it with the connector's read scopes.
func (*Connector) Detect(ctx context.Context, env connector.Env) (connector.Availability, error) {
	return googleauth.Detect(ctx, env, scopesRead)
}

// pass is the state of one Sync.
type pass struct {
	in             connector.Input
	base, customer string
	signIn         *googleauth.SignIn
	bundle         *signatures.Bundle
	out            *connector.Output

	// machines holds each enrolled machine by its keys, byID the same by
	// Chrome's id for it, and byPerson by its name and a person signed in there.
	machines, byID, byPerson map[string]*machineSeen

	// silent counts the managed profiles on none of these machines that list no
	// extensions.
	silent, noSerial, unnamed, shared, leftOut int
}

// Sync does one pass over both lists. A list that cannot be read this time is a
// gap, and the other is still read; only a refused credential fails the pass.
func (*Connector) Sync(ctx context.Context, in connector.Input) (*connector.Output, error) {
	signIn, err := googleauth.New(in)
	if err != nil {
		return nil, err
	}
	bundle, err := idkit.Bundle(in)
	if err != nil {
		return nil, err
	}
	base, err := in.Client.BaseURL(in.Endpoint(API, defaultURL))
	if err != nil {
		return nil, err
	}
	p := &pass{
		in: in, base: base.String(), customer: googleauth.Customer(in), signIn: signIn, bundle: bundle, out: &connector.Output{},
		machines: map[string]*machineSeen{}, byID: map[string]*machineSeen{}, byPerson: map[string]*machineSeen{},
	}
	// The machines come first: a managed profile is then put on its machine.
	for _, l := range []struct {
		list
		read func(context.Context, list) error
	}{
		{browserList, func(ctx context.Context, l list) error { return read(ctx, p, l, p.addMachine) }},
		{profileList, func(ctx context.Context, l list) error { return read(ctx, p, l, p.addProfile) }},
	} {
		err := l.read(ctx, l.list)
		if cerr := ctx.Err(); cerr != nil {
			return nil, cerr
		}
		if err := googleauth.Failed(p.out, in.Log, l.gap, err); err != nil {
			return nil, err
		}
	}
	p.addGaps()
	// One extension in two profiles, or on a machine enrolled twice, can give
	// the same record twice.
	p.out.Observations = devicekit.Dedupe(p.out.Observations)
	return p.out, nil
}

// addGaps names what the records themselves say is missing. The counts go to
// the log only: a gap in the report is a name and a reason.
func (p *pass) addGaps() {
	silent, notListed := p.silent, 0
	for _, m := range p.machines {
		listed := 0
		for _, s := range m.people {
			silent += s.unreported()
			listed += s.listed
		}
		if m.counted && listed == 0 {
			notListed++
		}
	}
	gap := func(name, code string, n int, sentence string) {
		if n > 0 {
			idkit.Gap(p.out, p.in.Log, name, code, fmt.Sprintf("%d %s", n, sentence))
		}
	}
	gap(GapUnreported, connector.CodeNotVisible, silent,
		"Chrome profiles or machines list no extensions. Chrome sends them only where browser or profile reporting is on, and only for a profile in use, so this is not the same as having none.")
	gap(GapNotListed, connector.CodePartial, notListed,
		"machines have extensions that Google counts and does not list.")
	gap(GapSerials, connector.CodeNotVisible, p.noSerial,
		"machines have no serial number. Chrome sends none from Linux. One that another source lists too shows twice.")
	gap(GapUnnamed, connector.CodePartial, p.unnamed,
		"machines with no name, or AI extensions in a profile with no address, were left out.")
	gap(GapShared, connector.CodePartial, p.shared,
		"machine records may stand for several machines each, as Google marks them. Machines copied from one image look like this.")
	gap(connector.GapValuesLeftOut, connector.CodeValuesLeftOut, p.leftOut,
		"values were left out because the report does not take them.")
}
