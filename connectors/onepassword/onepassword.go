package onepassword

import (
	"context"
	"net/http"
	"regexp"
	"strings"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connectors/internal/idkit"
)

// ID is the connector's id. Its records and people name it as their platform
// and provider.
const ID = "onepassword"

// EndpointName is the endpoint override this connector reads.
const EndpointName = "onepassword"

const (
	defaultURL = "https://api.kolide.com"
	// apiVersion is the version of the API the connector was built from. Without
	// it the API answers with its latest one.
	apiVersion = "2026-04-07"
)

// The gaps a pass names when a part could not be read.
const (
	GapRefused     = "ai-insights-refused"
	GapOff         = "ai-insights-off"
	GapApps        = "ai-apps"
	GapAppPeople   = "ai-app-people"
	GapServers     = "ai-mcp-servers"
	GapConnections = "ai-mcp-connections"
	GapPeople      = "registered-people"
	GapMachines    = "registered-machines"
)

// What 1Password never shows, in any pass.
const (
	GapNotCollected = "use-not-collected"
	GapNoMachine    = "app-use-names-no-machine"
	GapIgnored      = "ignored-apps"
	GapTopTen       = "surfaces-past-ten"
)

// The APIs of the request budgets. 1Password allows 270 requests a minute, so a
// pass of ten minutes has room for about 2,700. People and machines have their
// own share, so that what is found can always be named.
const (
	apiApps     = "onepassword-apps"
	apiServers  = "onepassword-mcp"
	apiPeople   = "onepassword-people"
	apiMachines = "onepassword-machines"
)

// Connector reads one 1Password Device Trust account.
type Connector struct{}

// New returns the connector.
func New() *Connector { return &Connector{} }

// keyShape takes a prefix, a version and a secret. 1Password says what the
// prefix is today and that the form is stable, so the prefix is left open.
var keyShape = regexp.MustCompile(`^[a-z][a-z0-9]{1,15}_v[0-9]{1,4}_[A-Za-z0-9]{16,128}$`)

func checkKey(v string) string {
	if !keyShape.MatchString(v) {
		return "must be a Device Trust API key, such as k2sk_v1_ and letters and digits"
	}
	return ""
}

// Info describes the connector.
func (*Connector) Info() connector.Info {
	return connector.Info{
		ID:       ID,
		Name:     "1Password",
		Roles:    []connector.Role{connector.RoleFound, connector.RoleIdentity, connector.RoleAccess},
		Category: connector.CategoryDevice,
		Free:     false,
		Mode:     connector.ModeSnapshot,
		Spec: connector.Spec{
			Credentials: []connector.CredentialForm{
				{Name: "api_key", Fields: []connector.Field{{Name: "api_key", Required: true, Check: checkKey}}},
			},
			Requirements: []string{
				"1Password Device Trust on a plan with AI Insights (Device Trust Connect or Unified Access Pro), with AI tool insights turned on.",
			},
			Permissions: []string{"A Device Trust API key with no write permission. A key reads and nothing more unless a write permission is added to it."},
		},
		Probes: []connector.Probe{
			// Device Trust's agent, as Windows lists it. The 1Password app is no
			// sign of Device Trust: most people who have it use it for passwords.
			{Kind: connector.ProbeApp, Name: "Kolide"},
			{Kind: connector.ProbeEnv, Name: "TRUSTABL_ONEPASSWORD_API_KEY"},
		},
		Gaps: []string{GapNotCollected, GapNoMachine, GapIgnored, GapTopTen},
		Budgets: []connector.Budget{
			{API: apiApps, Requests: 1000},
			{API: apiServers, Requests: 1000},
			{API: apiPeople, Requests: 300},
			{API: apiMachines, Requests: 300},
		},
	}
}

// Detect finds nothing of its own: no variable or tool of 1Password's holds a
// Device Trust key, and TRUSTABL_ONEPASSWORD_API_KEY is read by the detect
// package.
func (*Connector) Detect(context.Context, connector.Env) (connector.Availability, error) {
	return connector.Availability{}, nil
}

// pass is one read of an account.
type pass struct {
	in     connector.Input
	base   string
	header http.Header
	out    *connector.Output
}

// Sync reads the account. What it could not read is a gap, and the pass goes on
// with the rest. Only a refused key fails the pass.
func (*Connector) Sync(ctx context.Context, in connector.Input) (*connector.Output, error) {
	bundle, err := idkit.Bundle(in)
	if err != nil {
		return nil, err
	}
	base, err := in.Client.BaseURL(in.Endpoint(EndpointName, defaultURL))
	if err != nil {
		return nil, err
	}
	p := &pass{
		in:   in,
		base: base.String(),
		header: http.Header{
			"Authorization":        {"Bearer " + strings.TrimSpace(in.Credential["api_key"])},
			"X-Kolide-Api-Version": {apiVersion},
		},
		out: &connector.Output{},
	}
	found, err := p.read(ctx)
	if err != nil {
		return nil, err
	}
	p.write(found, bundle)
	return p.out, nil
}
