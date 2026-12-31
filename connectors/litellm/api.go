package litellm

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/trustabl/shadow-ai/connector"
)

const (
	api      = "litellm"
	pageSize = 100
	maxPages = 1000
)

// The paths this connector reads, all with GET. Each is also what the evidence of
// a limit names.
const (
	pathOwnKey  = "/key/info"
	pathUsers   = "/user/list"
	pathKeys    = "/key/list"
	pathTeams   = "/v2/team/list"
	pathTeam    = "/team/info"
	pathAgents  = "/v1/agents"
	pathServers = "/v1/mcp/server"
)

// gateway is one LiteLLM proxy and the key it is read with.
type gateway struct {
	client *connector.Client
	base   *url.URL
	key    string
}

// get reads one path. The template is what an error and the log name.
func (g *gateway) get(ctx context.Context, path, template string, query url.Values, out any) error {
	u := *g.base
	u.Path = g.base.Path + path
	u.RawQuery = query.Encode()
	_, err := g.client.GetJSON(ctx, connector.Request{
		URL:      u.String(),
		Template: template,
		API:      api,
		SignIn:   path == pathOwnKey,
		Header:   http.Header{"Authorization": {"Bearer " + g.key}},
	}, out)
	return err
}

// listing is one of the gateway's numbered listings.
type listing struct {
	path  string
	size  string // the name of the page size parameter
	rows  string // the field that holds the rows
	total string // the field that says how many rows there are
	query url.Values
}

var (
	listUsers = listing{path: pathUsers, size: "page_size", rows: "users", total: "total"}
	listKeys  = listing{path: pathKeys, size: "size", rows: "keys", total: "total_count",
		query: url.Values{"return_full_object": {"true"}}}
	listTeams = listing{path: pathTeams, size: "page_size", rows: "teams", total: "total"}
)

// result is what one listing gave. cut is why it is not whole, a gap's reason, or
// "" when it was read to its end.
type result[T any] struct {
	rows []T
	cut  string
	err  error
}

// whole reports whether every row of the listing was read.
func (r result[T]) whole() bool { return r.err == nil && r.cut == "" }

// pages reads a listing to its end, each row once. idOf names a row, "" for one
// that has no id. A row that does not have the shape LiteLLM documents is left
// out and the listing is cut. So is a listing whose total shrinks while it is
// read, since a row can slip to a page already read, and one that ends or starts
// to repeat before its total. An error keeps the rows of the pages before it.
func pages[T any](ctx context.Context, g *gateway, l listing, idOf func(row T, raw json.RawMessage) string) result[T] {
	var r result[T]
	seen := map[string]bool{}
	last, odd, shrank := 0, false, false
	for page := 1; page <= maxPages; page++ {
		query := url.Values{"page": {strconv.Itoa(page)}, l.size: {strconv.Itoa(pageSize)}}
		for k, v := range l.query {
			query[k] = v
		}
		var body map[string]json.RawMessage
		if r.err = g.get(ctx, l.path, l.path, query, &body); r.err != nil {
			return r
		}
		var raws []json.RawMessage
		if json.Unmarshal(body[l.rows], &raws) != nil || raws == nil {
			r.err = connector.Problemf(connector.CodeProviderError, "the provider's answer was not the JSON its API documents")
			return r
		}
		var count *int
		counted := json.Unmarshal(body[l.total], &count) == nil && count != nil
		total := last
		if counted {
			total = *count
		}
		shrank = shrank || total < last
		last = total
		fresh := false
		for _, raw := range raws {
			var row T
			id := ""
			if json.Unmarshal(raw, &row) == nil {
				id = idOf(row, raw)
			}
			name := id
			if id == "" {
				odd, name = true, "odd:"+hashOf(raw)
			}
			if seen[name] {
				continue
			}
			seen[name], fresh = true, true
			if id != "" {
				r.rows = append(r.rows, row)
			}
		}
		if counted && len(seen) >= total || !fresh {
			if odd || shrank || len(seen) < total || len(raws) > 0 && !counted {
				r.cut = connector.CodePartial
			}
			return r
		}
	}
	r.cut = connector.CodeLimitReached
	return r
}

// hashOf tells one value from another without keeping it.
func hashOf(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// amount is whether a limit is set. How much it is stays in the gateway. LiteLLM
// takes a missing or null amount as no limit and zero as a limit that lets nothing
// through; a negative one, or one that is not a number, is not a limit it holds
// anyone to.
type amount bool

// UnmarshalJSON never fails, so that an odd amount costs no row.
func (a *amount) UnmarshalJSON(raw []byte) error {
	var n *float64
	*a = amount(json.Unmarshal(raw, &n) == nil && n != nil && *n >= 0)
	return nil
}

// windows is whether any of a list of budgets, each for a length of time, is set.
type windows bool

// UnmarshalJSON never fails, as for amount.
func (w *windows) UnmarshalJSON(raw []byte) error {
	var list []struct {
		MaxBudget amount `json:"max_budget"`
	}
	*w = false
	if json.Unmarshal(raw, &list) == nil {
		for _, budget := range list {
			*w = *w || windows(budget.MaxBudget)
		}
	}
	return nil
}

// limits is which amounts are set on a key, a budget, a team or a person. A soft
// budget only sends an alert, and a budget for one model leaves the others free,
// so neither is here.
type limits struct {
	MaxBudget amount  `json:"max_budget"`
	Budgets   windows `json:"budget_limits"`
	TPM       amount  `json:"tpm_limit"`
	RPM       amount  `json:"rpm_limit"`
	TPD       amount  `json:"tpd_limit"`
	Parallel  amount  `json:"max_parallel_requests"`
}

func (l limits) set() bool {
	return bool(l.MaxBudget || l.TPM || l.RPM || l.TPD || l.Parallel) || bool(l.Budgets)
}

// digest tells one key from another. LiteLLM lists a key by its hash, and this is
// a hash of that hash: nothing of a key is kept.
type digest string

// UnmarshalJSON reads any value but null and "", which name no key.
func (d *digest) UnmarshalJSON(raw []byte) error {
	*d = ""
	if s := string(raw); s != "null" && s != `""` {
		*d = digest(hashOf(raw))
	}
	return nil
}

// ownDigest is the digest of the key the gateway is read with, as a listing of
// keys gives it.
func (g *gateway) ownDigest() digest {
	return digest(hashOf([]byte(`"` + hashOf([]byte(g.key)) + `"`)))
}

// moment is when a key stops working. It is zero for a key that never does, and
// for a time that cannot be read, so that an odd one never hides a key.
type moment struct{ time.Time }

// momentShapes are how LiteLLM writes a time. One with no zone is UTC.
var momentShapes = []string{time.RFC3339Nano, "2006-01-02T15:04:05.999999999", "2006-01-02"}

// UnmarshalJSON never fails, as for amount.
func (m *moment) UnmarshalJSON(raw []byte) error {
	m.Time = time.Time{}
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return nil
	}
	s = strings.Replace(s, " ", "T", 1)
	for _, shape := range momentShapes {
		if t, err := time.Parse(shape, s); err == nil {
			m.Time = t
			return nil
		}
	}
	return nil
}

// toolGrants are the tools a permission allows on a server, by the server's id,
// alias or name. Some versions write the object as text.
type toolGrants map[string][]string

func (t *toolGrants) UnmarshalJSON(raw []byte) error {
	var text string
	if json.Unmarshal(raw, &text) == nil && text != "" {
		raw = []byte(text)
	}
	*t = nil
	if len(bytes.TrimSpace(raw)) == 0 || string(raw) == `""` {
		return nil
	}
	return json.Unmarshal(raw, (*map[string][]string)(t))
}

// permission is what a key, a team or an agent is granted of MCP. Models counts
// only for an agent with an identity of its own.
type permission struct {
	Servers  []string   `json:"mcp_servers"`
	Groups   []string   `json:"mcp_access_groups"`
	Tools    toolGrants `json:"mcp_tool_permissions"`
	Toolsets []string   `json:"mcp_toolsets"`
	Models   []string   `json:"models"`
}

// caller is what the gateway says about the key it is read with.
type caller struct {
	UserID        string      `json:"user_id"`
	TeamID        string      `json:"team_id"`
	AllowedRoutes []string    `json:"allowed_routes"`
	Permission    *permission `json:"object_permission"`
}

// narrowed reports whether the key's own scope makes LiteLLM cut the MCP servers
// it lists, or blank their tools and groups.
func (c caller) narrowed() bool {
	return c.TeamID != "" && c.TeamID != dashboardTeam || len(c.AllowedRoutes) > 0 ||
		c.Permission != nil && c.Permission.Servers != nil
}

func (g *gateway) self(ctx context.Context) (caller, error) {
	var body struct {
		Info *caller `json:"info"`
	}
	if err := g.get(ctx, pathOwnKey, pathOwnKey, nil, &body); err != nil {
		return caller{}, err
	}
	if body.Info == nil {
		return caller{}, connector.Problemf(connector.CodeProviderError, "the provider's answer was not the JSON its API documents")
	}
	return *body.Info, nil
}

// user is someone who can hold a key. OwnRules is the id of rules set on the
// person, which this listing does not spell out. They only ever narrow.
type user struct {
	limits
	ID       string   `json:"user_id"`
	Email    string   `json:"user_email"`
	Role     string   `json:"user_role"`
	Models   []string `json:"models"`
	OwnRules string   `json:"object_permission_id"`
}

func (g *gateway) users(ctx context.Context) result[user] {
	return pages(ctx, g, listUsers, func(u user, _ json.RawMessage) string { return u.ID })
}

// user is one person's row, or an empty one when it cannot be read. LiteLLM also
// gives the people whose id only has this one in it.
func (g *gateway) user(ctx context.Context, id string) user {
	if id == "" {
		return user{}
	}
	one := listUsers
	one.query = url.Values{"user_ids": {id}}
	for _, u := range pages(ctx, g, one, func(u user, _ json.RawMessage) string { return u.ID }).rows {
		if u.ID == id {
			return u
		}
	}
	return user{}
}

// virtualKey is one key. Nothing that could open the gateway, and no alias or
// metadata, is decoded.
type virtualKey struct {
	limits
	Token        digest      `json:"token"`
	UserID       string      `json:"user_id"`
	TeamID       string      `json:"team_id"`
	AgentID      string      `json:"agent_id"`
	Models       []string    `json:"models"`
	Blocked      bool        `json:"blocked"`
	Expires      moment      `json:"expires"`
	Budget       limits      `json:"litellm_budget_table"`
	Permission   *permission `json:"object_permission"`
	AccessGroups []string    `json:"access_group_ids"`
}

func (g *gateway) keys(ctx context.Context) result[virtualKey] {
	return pages(ctx, g, listKeys, func(k virtualKey, raw json.RawMessage) string {
		if k.Token != "" {
			return string(k.Token)
		}
		return hashOf(raw)
	})
}

// team is a team keys belong to. readFrom is the path its limits were read from.
type team struct {
	limits
	ID           string      `json:"team_id"`
	Alias        string      `json:"team_alias"`
	Models       []string    `json:"models"`
	Blocked      bool        `json:"blocked"`
	AccessGroups []string    `json:"access_group_ids"`
	PermissionID string      `json:"object_permission_id"`
	Permission   *permission `json:"object_permission"`

	readFrom string
}

func (g *gateway) teams(ctx context.Context) result[team] {
	return pages(ctx, g, listTeams, func(t team, _ json.RawMessage) string { return t.ID })
}

// team reads one team with what it is granted, which the listing leaves out. It
// asks for as few of the team's keys and members as LiteLLM gives.
func (g *gateway) team(ctx context.Context, id string) (team, error) {
	var body struct {
		Team *team `json:"team_info"`
	}
	query := url.Values{"team_id": {id}, "key_limit": {"1"}, "include_members": {"false"}}
	if err := g.get(ctx, pathTeam, pathTeam, query, &body); err != nil {
		return team{}, err
	}
	if body.Team == nil {
		return team{}, connector.Problemf(connector.CodeProviderError, "the provider's answer was not the JSON its API documents")
	}
	body.Team.ID, body.Team.readFrom = id, pathTeam
	return *body.Team, nil
}

// agent is an agent registered in the gateway. Managed is one with an identity of
// its own: it uses its own grants and needs no key.
type agent struct {
	ID           string      `json:"agent_id"`
	Name         string      `json:"agent_name"`
	Enabled      *bool       `json:"enabled"`
	Managed      bool        `json:"identity_managed"`
	Permission   *permission `json:"object_permission"`
	AccessGroups []string    `json:"access_group_ids"`
	TPM          amount      `json:"tpm_limit"`
	RPM          amount      `json:"rpm_limit"`
}

// off reports whether the agent is turned off. LiteLLM then takes no call from one
// with an identity of its own. The keys of any other agent still work.
func (a agent) off() bool { return a.Enabled != nil && !*a.Enabled }

// limited reports whether the agent's own record limits it, whatever key it uses.
// Its rates for one session are not read: they hold only calls that name a session,
// and an agent can leave that out.
func (a agent) limited() bool {
	return bool(a.TPM || a.RPM) ||
		a.Managed && a.Permission != nil && finite(a.Permission.Models) && len(a.AccessGroups) == 0
}

// agents lists the agents this key may see. It never asks for a health check,
// which would make the gateway call them.
func (g *gateway) agents(ctx context.Context) result[agent] {
	return bare(ctx, g, pathAgents, func(a agent) string { return a.ID })
}

// agentIDShape is an id that is safe to ask for: it cannot lead to another path.
var agentIDShape = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]{0,254}$`)

func (g *gateway) agent(ctx context.Context, id string) (agent, error) {
	if !agentIDShape.MatchString(id) {
		return agent{}, connector.Problemf(connector.CodeProviderError, "an agent's id is not one that can be asked for")
	}
	var a agent
	err := g.get(ctx, pathAgents+"/"+id, pathAgents+"/{agent_id}", nil, &a)
	if err == nil && a.ID != id {
		err = connector.Problemf(connector.CodeProviderError, "the provider's answer was not the JSON its API documents")
	}
	return a, err
}

// server is an MCP server behind the gateway: its names and what its record says
// about who may use it. Its address, headers and credentials are not decoded.
type server struct {
	ID           string   `json:"server_id"`
	Name         string   `json:"server_name"`
	Alias        string   `json:"alias"`
	AllowedTools []string `json:"allowed_tools"`
	Groups       []string `json:"mcp_access_groups"`
	OpenToAll    bool     `json:"allow_all_keys"`
	SubmittedBy  string   `json:"submitted_by"`
	Approval     string   `json:"approval_status"`
}

// inUse reports whether the gateway serves it: one that waits for a review, or was
// refused, is not served.
func (s server) inUse() bool {
	return s.Approval == "" || s.Approval == "active" || s.Approval == "approved"
}

func (g *gateway) servers(ctx context.Context) result[server] {
	return bare(ctx, g, pathServers, func(s server) string { return s.ID })
}

// bare reads a listing that comes as one list, with no pages. A row with no id, or
// with a shape LiteLLM does not document, is left out and cuts the listing.
func bare[T any](ctx context.Context, g *gateway, path string, idOf func(T) string) result[T] {
	var r result[T]
	var raws []json.RawMessage
	if r.err = g.get(ctx, path, path, nil, &raws); r.err != nil {
		return r
	}
	seen := map[string]bool{}
	for _, raw := range raws {
		var row T
		if json.Unmarshal(raw, &row) != nil || idOf(row) == "" {
			r.cut = connector.CodePartial
			continue
		}
		if id := idOf(row); !seen[id] {
			seen[id] = true
			r.rows = append(r.rows, row)
		}
	}
	return r
}
