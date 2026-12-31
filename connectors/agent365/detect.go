package agent365

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/internal/azurecloud"
)

// detectTimeout bounds the az CLI's answer with a token.
const detectTimeout = 20 * time.Second

// Detect reads the Microsoft Entra variables shared with the Copilot Studio
// connector (TRUSTABL_ENTRA_TENANT_ID, TRUSTABL_ENTRA_CLIENT_ID and
// TRUSTABL_ENTRA_CLIENT_SECRET), which win when all three are set, and else the
// az CLI's session: a Microsoft Graph access token and its tenant. It reads no
// variable of the connector's own, which the detection layer reads, and it
// never calls Microsoft. A missing or signed-out az, or an answer in a shape
// this does not know, gives no credential and no error. So does an az that is set
// up for another cloud than Microsoft's public one, with a note that says so.
func (c *Connector) Detect(ctx context.Context, env connector.Env) (connector.Availability, error) {
	tenant, _ := env.Getenv("TRUSTABL_ENTRA_TENANT_ID")
	client, _ := env.Getenv("TRUSTABL_ENTRA_CLIENT_ID")
	secret, _ := env.Getenv("TRUSTABL_ENTRA_CLIENT_SECRET")
	tenant, client, secret = strings.TrimSpace(tenant), strings.TrimSpace(client), strings.TrimSpace(secret)
	if tenant != "" && client != "" && secret != "" && checkGUID(tenant) == "" {
		return connector.Availability{
			Detected:   true,
			Credential: map[string]string{"client_secret": secret},
			From:       "TRUSTABL_ENTRA_CLIENT_SECRET",
			Settings:   map[string]string{"tenant_id": tenant, "client_id": client},
		}, nil
	}
	tctx, cancel := context.WithTimeout(ctx, detectTimeout)
	defer cancel()
	raw, err := env.Command(tctx, "az", "account", "get-access-token", "--resource", DefaultGraphURL, "--output", "json")
	if err != nil {
		return connector.Availability{}, nil
	}
	var res struct {
		AccessToken string `json:"accessToken"`
		Tenant      string `json:"tenant"`
	}
	if json.Unmarshal(raw, &res) != nil || strings.TrimSpace(res.AccessToken) == "" {
		return connector.Availability{}, nil
	}
	if note := azurecloud.CLI(ctx, env); note != "" {
		return connector.Availability{Note: note}, nil
	}
	a := connector.Availability{
		Detected:   true,
		Credential: map[string]string{"access_token": strings.TrimSpace(res.AccessToken)},
		From:       "az account get-access-token",
	}
	if t := strings.TrimSpace(res.Tenant); checkGUID(t) == "" {
		a.Settings = map[string]string{"tenant_id": t}
	}
	return a, nil
}
