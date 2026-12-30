package fleet

import (
	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connectors/internal/platform"
)

const (
	id        = "fleet"
	apiName   = "fleet"
	hostsPath = "/api/v1/fleet/hosts"
)

// fleetConnector reads one Fleet server.
type fleetConnector struct{}

// Info describes the connector.
func (fleetConnector) Info() connector.Info {
	return connector.Info{
		ID:       id,
		Name:     "Fleet",
		Roles:    []connector.Role{connector.RoleFound},
		Category: connector.CategoryDevice,
		Free:     true,
		Mode:     connector.ModeSnapshot,
		Tested:   connector.Tested{Date: "2026-12-17", Tenant: connector.TenantSelfHosted},
		Spec: connector.Spec{
			Settings: []connector.Field{
				{Name: "url", Required: true, Check: platform.CheckURL},
			},
			Credentials: []connector.CredentialForm{{
				Name:   "api_token",
				Fields: []connector.Field{{Name: "token", Required: true, Check: platform.CheckToken}},
			}},
			AddressSettings: []string{"url"},
			Requirements:    []string{"A Fleet server, free or Premium"},
			Permissions:     []string{"An API-only user with the Observer role, global or on a team"},
		},
		Probes: []connector.Probe{
			{Kind: connector.ProbeFile, Name: "~/.fleet/config"},
			{Kind: connector.ProbeCommand, Name: "fleetctl"},
		},
		Gaps:     []string{"agent-parts", "mcp-configs", "processes"},
		SideGaps: []string{connector.GapRecordsLeftOut},
		Budgets:  []connector.Budget{{API: apiName, Requests: 5000}},
	}
}
