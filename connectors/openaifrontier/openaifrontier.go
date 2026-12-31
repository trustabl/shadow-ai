// Package openaifrontier names OpenAI Frontier as a source that cannot be
// read: it publishes no API that lists its agents, so there is nothing to
// connect, and the report says so with the gap no-public-api.
package openaifrontier

import (
	"context"

	"github.com/trustabl/shadow-ai/connector"
)

// ID is the connector's id.
const ID = "openai-frontier"

// Connector stands for OpenAI Frontier.
type Connector struct{}

// New returns the connector.
func New() *Connector { return &Connector{} }

// Info describes the connector.
func (c *Connector) Info() connector.Info {
	return connector.Info{
		ID:       ID,
		Name:     "OpenAI Frontier",
		Roles:    []connector.Role{connector.RoleFound},
		Category: connector.CategoryBuilder,
		Mode:     connector.ModeSnapshot,
		Gaps:     []string{connector.GapNoPublicAPI},
	}
}

// Detect never detects: there is no local sign of a source to read.
func (c *Connector) Detect(context.Context, connector.Env) (connector.Availability, error) {
	return connector.Availability{}, nil
}

var errNoAPI = connector.Problemf(connector.CodeNotConnected, "OpenAI Frontier publishes no API that lists its agents")

// Check says that there is nothing to read, to who names the source.
func (c *Connector) Check(connector.Input) error { return errNoAPI }

// Sync reads nothing, because there is nothing to read.
func (c *Connector) Sync(context.Context, connector.Input) (*connector.Output, error) {
	return nil, errNoAPI
}
