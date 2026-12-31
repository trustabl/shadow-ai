package contextforge

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"

	"github.com/trustabl/shadow-ai/connector"
)

const (
	api      = "contextforge"
	pageSize = 100
	maxPages = 1000
)

// The paths this connector reads, all with GET. ContextForge serves them under /v1
// since version 1.0.5.
const (
	pathSelf      = "/v1/auth/email/me"
	pathServers   = "/v1/servers"
	pathTools     = "/v1/tools"
	pathUpstreams = "/v1/gateways"
	pathAgents    = "/v1/a2a"
)

// gateway is one ContextForge and the token it is read with.
type gateway struct {
	client *connector.Client
	base   *url.URL
	token  string
}

func (g *gateway) get(ctx context.Context, path string, query url.Values, out any) error {
	u := *g.base
	u.Path = g.base.Path + path
	u.RawQuery = query.Encode()
	_, err := g.client.GetJSON(ctx, connector.Request{
		URL:      u.String(),
		Template: path,
		API:      api,
		SignIn:   path == pathSelf,
		Header:   http.Header{"Authorization": {"Bearer " + g.token}},
	}, out)
	return err
}

// result is what one listing gave. cut is why it is not whole, a gap's reason, or
// "" when it was read to its end.
type result[T any] struct {
	rows []T
	cut  string
	err  error
}

// row is one record of a listing. Its key is its id.
type row interface{ key() string }

// list reads a listing to its end, each row once. field names the one that holds
// them. A row that does not have the shape ContextForge documents, or has no id, is
// left out and the listing is cut. So is a listing that starts to repeat, since
// ContextForge answers a cursor it cannot read with the first page. An error keeps
// the rows of the pages before it.
func list[T row](ctx context.Context, g *gateway, path, field string) result[T] {
	var r result[T]
	seen := map[string]bool{}
	query := url.Values{"include_pagination": {"true"}, "include_inactive": {"true"}, "limit": {strconv.Itoa(pageSize)}}
	for range maxPages {
		var body map[string]json.RawMessage
		if r.err = g.get(ctx, path, query, &body); r.err != nil {
			return r
		}
		var raws []json.RawMessage
		if json.Unmarshal(body[field], &raws) != nil || raws == nil {
			r.err = connector.Problemf(connector.CodeProviderError, "the provider's answer was not the JSON its API documents")
			return r
		}
		fresh := false
		for _, raw := range raws {
			var one T
			id := ""
			if json.Unmarshal(raw, &one) == nil {
				id = one.key()
			}
			odd := id == ""
			if odd {
				sum := sha256.Sum256(raw)
				id, r.cut = "odd:"+hex.EncodeToString(sum[:]), connector.CodePartial
			}
			if seen[id] {
				continue
			}
			seen[id], fresh = true, true
			if !odd {
				r.rows = append(r.rows, one)
			}
		}
		var next *string
		if raw, ok := body["nextCursor"]; !ok || json.Unmarshal(raw, &next) != nil {
			// Whether there is another page is not known.
			r.cut = connector.CodePartial
			return r
		}
		if next == nil || *next == "" {
			return r
		}
		if !fresh {
			r.cut = connector.CodePartial
			return r
		}
		query.Set("cursor", *next)
	}
	r.cut = connector.CodeLimitReached
	return r
}

// caller is what the gateway says about the token it is read with.
type caller struct {
	IsAdmin  *bool `json:"is_admin"`
	Features struct {
		A2A *bool `json:"a2a"`
	} `json:"features"`
}

func (g *gateway) self(ctx context.Context) (caller, error) {
	var c caller
	err := g.get(ctx, pathSelf, nil, &c)
	if err == nil && c.IsAdmin == nil {
		err = connector.Problemf(connector.CodeProviderError, "the provider's answer was not the JSON its API documents")
	}
	return c, err
}

// item is what every record of the gateway says: whether it is turned on, and the
// person and the team it belongs to.
type item struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Enabled *bool  `json:"enabled"`
	Owner   string `json:"ownerEmail"`
	TeamID  string `json:"teamId"`
	Team    string `json:"team"`
}

// on reports whether the record is turned on. One that does not say is.
func (i item) on() bool { return i.Enabled == nil || *i.Enabled }

func (i item) key() string { return i.ID }

// server is a virtual server: the tools and agents that clients reach at one
// address. ToolIDs are the ids of Tools, in the same order.
type server struct {
	item
	Tools   []string `json:"associatedTools"`
	ToolIDs []string `json:"associatedToolIds"`
	Agents  []string `json:"associatedA2aAgents"`
}

func (g *gateway) servers(ctx context.Context) result[server] {
	return list[server](ctx, g, pathServers, "servers")
}

// tool is one tool the gateway offers. Its upstream is the MCP server it comes
// from, if any. Its address, headers, schemas and description are not decoded.
type tool struct {
	item
	Kind         string `json:"integrationType"`
	UpstreamID   string `json:"gatewayId"`
	UpstreamSlug string `json:"gatewaySlug"`
	Made         madeOf `json:"annotations"`
}

// agentID is the id of the agent that a call of the tool goes to, or "" for a tool
// that ContextForge did not make of an agent.
func (t tool) agentID() string {
	if t.Kind != "A2A" {
		return ""
	}
	return string(t.Made)
}

// madeOf is the one annotation of a tool that is decoded: the id of the agent it was
// made of. An MCP server writes the annotations of its own tools, so an odd one is
// nothing said, not an odd tool.
type madeOf string

func (m *madeOf) UnmarshalJSON(raw []byte) error {
	var annotations struct {
		AgentID string `json:"a2a_agent_id"`
	}
	if json.Unmarshal(raw, &annotations) == nil {
		*m = madeOf(annotations.AgentID)
	}
	return nil
}

func (g *gateway) tools(ctx context.Context) result[tool] {
	return list[tool](ctx, g, pathTools, "tools")
}

// upstream is an MCP server behind the gateway, which ContextForge calls a
// gateway. Its address and its credentials are not decoded.
type upstream struct {
	item
	Slug string `json:"slug"`
	Mode string `json:"gatewayMode"`
}

func (g *gateway) upstreams(ctx context.Context) result[upstream] {
	return list[upstream](ctx, g, pathUpstreams, "gateways")
}

// agent is an A2A agent registered in the gateway. Its address, its card and its
// credentials are not decoded.
type agent struct {
	item
	Slug string `json:"slug"`
}

func (g *gateway) agents(ctx context.Context) result[agent] {
	return list[agent](ctx, g, pathAgents, "agents")
}
