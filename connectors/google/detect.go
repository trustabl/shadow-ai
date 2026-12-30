package google

import (
	"context"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connectors/internal/googleauth"
)

// Detect finds a service account key where Google's own tooling keeps one, and
// checks it with the connector's read scopes.
func (*Connector) Detect(ctx context.Context, env connector.Env) (connector.Availability, error) {
	return googleauth.Detect(ctx, env, scopesRead)
}
