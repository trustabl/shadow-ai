package fleet

import (
	"context"
	"net/http"
	"path/filepath"

	"github.com/trustabl/shadow-ai/connector"
)

const (
	// mePath is the call that tells who a token belongs to. It is only a check
	// that the token works.
	mePath = "/api/v1/fleet/me"
	// maxMeBody is the most the answer to that call may weigh. It is never read.
	maxMeBody = 1 << 20
)

// Detect reads fleetctl's config file for the address and API token of its
// default context, and checks the token with one call to /api/v1/fleet/me. It
// does not read the connector's own TRUSTABL_FLEET_* variables or the keychain;
// the shared detect step does. rootca and tls-skip-verify are not used.
func (fleetConnector) Detect(ctx context.Context, env connector.Env) (connector.Availability, error) {
	if env.Home == "" {
		return connector.Availability{}, nil
	}
	data, err := env.ReadFile(filepath.Join(env.Home, ".fleet", "config"))
	if err != nil {
		return connector.Availability{}, nil
	}
	c, ok := parseConfig(data)["default"]
	if !ok || c.Address == "" || c.Token == "" {
		return connector.Availability{}, nil
	}
	av := connector.Availability{
		Detected:   true,
		Signals:    []connector.Probe{{Kind: connector.ProbeFile, Name: "~/.fleet/config"}},
		Credential: map[string]string{"token": c.Token},
		From:       "fleetctl",
		Settings:   map[string]string{"url": joinBase(c.Address, c.URLPrefix)},
	}
	// A value the connector would refuse is named before anything is sent. The
	// reason never repeats the value.
	spec := fleetConnector{}.Info().Spec
	if field, reason := connector.CheckSettings(spec, av.Settings, av.Credential); field != "" {
		return av, connector.Problemf(connector.CodeNotConnected, "the fleetctl config's %s %s", field, reason)
	}
	if env.Client == nil {
		return av, nil
	}
	if field, _ := env.Client.CheckAddresses(spec, av.Settings); field != "" {
		// Nothing is sent over plain http, and the shared detect step says so.
		return av, nil
	}
	base, err := env.Client.BaseURL(av.Settings["url"])
	if err != nil {
		// The client's reason never repeats the address.
		return av, connector.Problemf(connector.CodeUnreachable, "the Fleet address in the fleetctl config: %v", err)
	}
	header := http.Header{}
	header.Set("Authorization", "Bearer "+c.Token)
	_, err = env.Client.Do(ctx, func() (*connector.Request, error) {
		return &connector.Request{
			URL:      base.String() + mePath,
			Template: mePath,
			API:      apiName,
			Header:   header,
			MaxBody:  maxMeBody,
		}, nil
	})
	if err != nil {
		return av, connector.ProblemOf(err)
	}
	av.Validated = true
	return av, nil
}
