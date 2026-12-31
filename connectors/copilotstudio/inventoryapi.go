package copilotstudio

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/trustabl/shadow-ai/connector"
)

// The Power Platform inventory API (generally available Feb 2026): one query
// over the tenant's Azure Resource Graph table of Power Platform resources.
//
//	POST {api}/resourcequery/resources/query?api-version=2024-10-01
//
// It takes only a person's delegated token, from someone holding Power
// Platform administrator, Dynamics 365 administrator, Global reader, AI
// administrator or AI reader; an app's own token is refused with 403. It lists
// V2 agents only, not the classic chatbots of Power Virtual Agents, shows
// drafts and published agents but not a published agent's changes that are not
// published yet, and shows a change within 15 to 20 minutes of it being made.
const (
	inventoryAPIVersion = "2024-10-01"
	inventoryScope      = "https://api.powerplatform.com/.default"
	agentResourceType   = "microsoft.copilotstudio/agents"
	inventoryPageSize   = 1000
	// maxInventoryPages bounds one read at a quarter of a million agents.
	maxInventoryPages = 250
	apiPowerPlatform  = "power-platform"
)

type queryClause struct {
	Type      string   `json:"$type"`
	FieldName string   `json:"FieldName,omitempty"`
	Operator  string   `json:"Operator,omitempty"`
	Values    []string `json:"Values,omitempty"`
}

type queryOptions struct {
	Top       int    `json:"Top"`
	SkipToken string `json:"SkipToken,omitempty"`
}

type queryRequest struct {
	TableName string        `json:"TableName"`
	Clauses   []queryClause `json:"Clauses"`
	Options   queryOptions  `json:"Options"`
}

type queryResponse struct {
	TotalRecords int64          `json:"totalRecords"`
	Count        int64          `json:"count"`
	SkipToken    string         `json:"skipToken"`
	Data         []inventoryRow `json:"data"`
}

// inventoryRow is one agent as the inventory lists it: the fields of
// Microsoft's agent schema the connector reads.
type inventoryRow struct {
	Name       string `json:"name"`
	Type       string `json:"type"`
	TenantID   string `json:"tenantId"`
	Properties struct {
		DisplayName string `json:"displayName"`
		// Name is the agent's id in its Dataverse environment: bot.botid.
		Name                    string `json:"name"`
		BotID                   string `json:"botId"`
		SchemaName              string `json:"schemaName"`
		CreatedIn               string `json:"createdIn"`
		EnvironmentID           string `json:"environmentId"`
		PowerPlatformConnectors []struct {
			ConnectorID string `json:"connectorId"`
			Operations  []struct {
				OperationID string `json:"operationId"`
				UsedAs      string `json:"usedAs"`
				IsEnabled   *bool  `json:"isEnabled"`
			} `json:"operations"`
		} `json:"powerPlatformConnectors"`
		IsWebSearchEnabledForKnowledge *bool `json:"isWebSearchEnabledForKnowledge"`
		// CapabilitiesCounts holds the true numbers, past what the lists hold.
		CapabilitiesCounts struct {
			Connectors *int `json:"distinctPowerPlatformConnectors"`
			Operations *int `json:"distinctPowerPlatformConnectorsOperations"`
		} `json:"capabilitiesCounts"`
	} `json:"properties"`
}

// cut reports whether a list of the row may be short: it holds as many as the
// inventory lists, and the count is higher or missing.
func (r inventoryRow) cut() bool {
	operations := 0
	for _, c := range r.Properties.PowerPlatformConnectors {
		operations += len(c.Operations)
	}
	short := func(listed int, count *int) bool { return listed >= inventoryCap && (count == nil || *count > listed) }
	counts := r.Properties.CapabilitiesCounts
	return short(len(r.Properties.PowerPlatformConnectors), counts.Connectors) || short(operations, counts.Operations)
}

// botID is the agent's Dataverse id, from whichever field the row fills.
func (r inventoryRow) botID() string {
	if r.Properties.BotID != "" {
		return r.Properties.BotID
	}
	return r.Properties.Name
}

// inventoryClient reads the inventory API.
type inventoryClient struct {
	http  *connector.Client
	base  *url.URL
	token tokenSource
	tally *tally
}

// errTooManyPages is a read the client stopped rather than run on without end.
var errTooManyPages = errors.New("the inventory has more pages than one read takes, or repeats a page")

// agents lists every Copilot Studio agent the inventory holds.
func (c *inventoryClient) agents(ctx context.Context) ([]inventoryRow, error) {
	u := *c.base
	u.Path = c.base.Path + "/resourcequery/resources/query"
	u.RawQuery = url.Values{"api-version": {inventoryAPIVersion}}.Encode()
	target := u.String()
	q := queryRequest{
		TableName: "PowerPlatformResources",
		Clauses: []queryClause{{
			Type: "where", FieldName: "type", Operator: "==",
			// A string literal is written quoted inside the value, as KQL reads it.
			Values: []string{"'" + agentResourceType + "'"},
		}},
		Options: queryOptions{Top: inventoryPageSize},
	}
	var rows []inventoryRow
	seen := map[string]bool{}
	for page := 0; page < maxInventoryPages; page++ {
		token, err := c.token.Token(ctx)
		if err != nil {
			return nil, err
		}
		body, err := json.Marshal(q)
		if err != nil {
			return nil, err
		}
		var res queryResponse
		if _, err := c.http.GetJSON(ctx, connector.Request{
			Method: http.MethodPost, URL: target, Template: "/resourcequery/resources/query", API: apiPowerPlatform,
			Header: http.Header{"Authorization": {"Bearer " + token}},
			JSON:   body,
		}, &res); err != nil {
			return nil, err
		}
		for _, row := range res.Data {
			c.tally.records++
			// The query asks for agents only; anything else is not this connector's.
			if strings.EqualFold(row.Type, agentResourceType) {
				rows = append(rows, row)
			}
		}
		if res.SkipToken == "" {
			c.tally.listings++
			return rows, nil
		}
		if seen[res.SkipToken] {
			return nil, errTooManyPages
		}
		seen[res.SkipToken] = true
		q.Options.SkipToken = res.SkipToken
	}
	return nil, errTooManyPages
}
