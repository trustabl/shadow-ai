package litellm

import (
	"encoding/json"
	"reflect"
	"slices"
	"testing"
	"time"
)

// decode reads a row the way a listing does.
func decode[T any](t *testing.T, raw string) T {
	t.Helper()
	var row T
	if err := json.Unmarshal([]byte(raw), &row); err != nil {
		t.Fatalf("%s: %v", raw, err)
	}
	return row
}

// servers are six: github and tickets are in the group "work", status is open to
// every key, github limits its tools, dana submitted one, and one waits for a review.
func servers(whole bool) *registry {
	return newRegistry([]server{
		{ID: "s-git", Alias: "github", Name: "github_mcp", Groups: []string{"work"}, AllowedTools: []string{"read", "write"}},
		{ID: "s-tick", Name: "tickets", Groups: []string{"work"}},
		{ID: "s-files", Name: "files"},
		{ID: "s-status", Name: "status", OpenToAll: true},
		{ID: "s-mine", Name: "mine", SubmittedBy: "dana"},
		{ID: "s-draft", Name: "draft", Groups: []string{"work", "drafts"}, Approval: "pending_review", OpenToAll: true, SubmittedBy: "dana"},
	}, whole)
}

func TestKeyReach(t *testing.T) {
	const (
		viewer = `{"user_id": "u", "user_role": "proxy_admin_viewer"}`
		admin  = `{"user_id": "u", "user_role": "proxy_admin"}`
	)
	all := []string{"s-files", "s-git", "s-mine", "s-status", "s-tick"}
	for _, c := range []struct {
		name, key, team, agent, user string
		want                         []string
		unread                       bool
	}{
		{name: "nothing granted: only what is open to all", key: `{}`, want: []string{"s-status"}},
		{name: "by id, alias and name", key: `{"object_permission": {"mcp_servers": ["s-tick", "github", "github_mcp"]}}`, want: []string{"s-git", "s-status", "s-tick"}},
		{name: "by group, without the one in review", key: `{"object_permission": {"mcp_access_groups": ["work"]}}`, want: []string{"s-git", "s-status", "s-tick"}},
		{name: "by its tools", key: `{"object_permission": {"mcp_tool_permissions": "{\"files\": [\"read\"]}"}}`, want: []string{"s-files", "s-status"}},
		{name: "none at all", key: `{"object_permission": {"mcp_servers": ["no-mcp-servers", "s-git"]}}`, team: `{}`},
		{name: "the word for all means nothing on a key", key: `{"object_permission": {"mcp_servers": ["all-proxy-mcpservers"]}}`, want: []string{"s-status"}},
		{name: "a server that is gone", key: `{"object_permission": {"mcp_servers": ["s-old"]}}`, want: []string{"s-status"}},
		{name: "a toolset", key: `{"object_permission": {"mcp_toolsets": ["ts-1"]}}`, want: []string{"s-status"}, unread: true},
		{name: "an access group of the key", key: `{"access_group_ids": ["g"]}`, want: []string{"s-status"}, unread: true},

		{name: "its team's", key: `{"team_id": "t"}`, team: `{"object_permission": {"mcp_servers": ["github"]}}`, want: []string{"s-git", "s-status"}},
		{name: "every server, from its team", key: `{"team_id": "t"}`, team: `{"object_permission": {"mcp_servers": ["all-proxy-mcpservers"]}}`, want: all},
		{name: "what both grant", key: `{"team_id": "t", "object_permission": {"mcp_servers": ["github", "files"]}}`,
			team: `{"object_permission": {"mcp_servers": ["github", "tickets"]}}`, want: []string{"s-git", "s-status"}},
		{name: "a team that grants nothing does not narrow", key: `{"team_id": "t", "object_permission": {"mcp_servers": ["files"]}}`,
			team: `{"object_permission": {"mcp_servers": []}}`, want: []string{"s-files", "s-status"}},
		{name: "a group with no server binds", key: `{"team_id": "t", "object_permission": {"mcp_access_groups": ["drafts"]}}`,
			team: `{"object_permission": {"mcp_servers": ["github"]}}`, want: []string{"s-status"}},
		{name: "a team's own access group", key: `{"team_id": "t"}`, team: `{"access_group_ids": ["g"]}`, want: []string{"s-status"}, unread: true},

		{name: "its agent narrows", key: `{"object_permission": {"mcp_servers": ["github", "files"]}}`,
			agent: `{"object_permission": {"mcp_servers": ["files", "tickets"]}}`, want: []string{"s-files", "s-status"}},
		{name: "its agent adds nothing", key: `{}`, agent: `{"object_permission": {"mcp_servers": ["files"]}}`, want: []string{"s-status"}},

		{name: "a viewer's key with no scope", key: `{"user_id": "u"}`, user: viewer, want: all},
		{name: "a viewer's key with an empty scope", key: `{"user_id": "u", "object_permission": {"mcp_servers": []}}`, user: viewer, want: []string{"s-status"}},
		{name: "a viewer's key on a team", key: `{"user_id": "u", "team_id": "t"}`, team: `{}`, user: viewer, want: []string{"s-status"}},
		{name: "a viewer with rules of their own, which only narrow", key: `{"user_id": "u"}`, user: `{"user_id": "u", "user_role": "proxy_admin_viewer", "object_permission_id": "op"}`, want: all},
		{name: "an admin's key, whatever its agent's list says", key: `{"user_id": "u"}`, user: admin, agent: `{"object_permission": {"mcp_servers": ["files"]}}`, want: all},
		{name: "an admin's key with a list of its own", key: `{"user_id": "u", "object_permission": {"mcp_servers": ["github", "files"]}}`, user: admin,
			agent: `{"object_permission": {"mcp_servers": ["files"]}}`, want: []string{"s-files", "s-status"}},
		{name: "a plain user's key", key: `{"user_id": "u"}`, user: `{"user_id": "u", "user_role": "internal_user"}`, want: []string{"s-status"}},
		{name: "a server its holder submitted", key: `{"user_id": "dana", "team_id": "t"}`, team: `{}`, want: []string{"s-mine", "s-status"}},
		{name: "a server its holder submitted, with a list of its own", key: `{"user_id": "dana", "object_permission": {"mcp_servers": []}}`, want: []string{"s-status"}},
	} {
		var (
			tm *team
			ag *agent
			u  user
		)
		if c.team != "" {
			row := decode[team](t, c.team)
			tm = &row
		}
		if c.agent != "" {
			row := decode[agent](t, c.agent)
			ag = &row
		}
		if c.user != "" {
			u = decode[user](t, c.user)
		}
		got := servers(true).keyReach(decode[virtualKey](t, c.key), tm, ag, u)
		var ids []string
		for id := range got.servers {
			ids = append(ids, id)
		}
		slices.Sort(ids)
		if !slices.Equal(ids, c.want) || got.unread != c.unread {
			t.Errorf("%s: %v, unread %v; want %v, unread %v", c.name, ids, got.unread, c.want, c.unread)
		}
	}
}

// A server the listing may have left out stays in reach by the name the grant uses,
// and a group with no server may have some.
func TestKeyReach_WithServersHidden(t *testing.T) {
	r := servers(false)
	x := r.keyReach(decode[virtualKey](t, `{"object_permission": {"mcp_servers": ["crm"], "mcp_access_groups": ["sales"]}}`), nil, nil, user{})
	if _, ok := x.servers["crm"]; !ok || !x.unread || r.label("crm") != "crm" {
		t.Errorf("reach = %+v", x)
	}
}

func TestToolsOfAServer(t *testing.T) {
	for _, c := range []struct {
		name, key, agent string
		want             map[string][]string
		limited          bool
	}{
		{name: "the server's own list", key: `{"object_permission": {"mcp_servers": ["github"]}}`,
			want: map[string][]string{"s-git": {"read", "write"}, "s-status": nil}},
		{name: "a level with the star does not limit", key: `{"object_permission": {"mcp_tool_permissions": {"s-git": ["*"], "files": ["*"]}}}`,
			want: map[string][]string{"s-git": {"read", "write"}, "s-files": nil, "s-status": nil}},
		{name: "every list must hold a tool", key: `{"object_permission": {"mcp_tool_permissions": {"github": ["read", "delete"]}}}`,
			want: map[string][]string{"s-git": {"read"}, "s-status": nil}},
		{name: "a list with no tool is no limit", key: `{"object_permission": {"mcp_tool_permissions": {"status": []}}}`,
			want: map[string][]string{"s-status": {}}},
		{name: "limited on every server", key: `{"object_permission": {"mcp_tool_permissions": {"files": ["read"], "status": ["get"]}}}`,
			want: map[string][]string{"s-files": {"read"}, "s-status": {"get"}}, limited: true},
		{name: "the agent's list too", key: `{"object_permission": {"mcp_tool_permissions": {"files": ["read", "write"], "status": ["get"]}}}`,
			agent: `{"object_permission": {"mcp_tool_permissions": {"files": ["read"]}}}`,
			want:  map[string][]string{"s-files": {"read"}, "s-status": {"get"}}, limited: true},
	} {
		var ag *agent
		if c.agent != "" {
			row := decode[agent](t, c.agent)
			ag = &row
		}
		x := servers(true).keyReach(decode[virtualKey](t, c.key), nil, ag, user{})
		if !reflect.DeepEqual(x.servers, c.want) || x.toolsLimited() != c.limited {
			t.Errorf("%s: %v, limited %v", c.name, x.servers, x.toolsLimited())
		}
		x.whole = false
		if x.toolsLimited() {
			t.Errorf("%s: limited, with servers that may be hidden", c.name)
		}
	}
}

// A list of tools on every server in reach is a limit only when no other server can be
// in reach.
func TestToolLists_NeedEveryServerKnown(t *testing.T) {
	r := newRegistry([]server{{ID: "s-status", OpenToAll: true, AllowedTools: []string{"get"}}}, true)
	const named = `"object_permission": {"mcp_servers": ["s-status"]}`
	person := user{ID: "u"}
	for _, c := range []struct {
		name, key, team string
		owner           user
		want            bool
	}{
		{name: "nobody's key", key: `{}`, want: true},
		{name: "a team's key", key: `{"team_id": "t"}`, team: `{}`, want: true},
		{name: "a team that was not read", key: `{"team_id": "t"}`},
		{name: "a team whose grants were not read", key: `{"team_id": "t"}`, team: `{"object_permission_id": "op"}`},
		{name: "servers of its own, and a team that was not read", key: `{"team_id": "t", ` + named + `}`, want: true},
		{name: "a person's key on a team", key: `{"user_id": "u", "team_id": "t"}`, team: `{}`, owner: person, want: true},
		{name: "a person's key on no team", key: `{"user_id": "u"}`, owner: person},
		{name: "a person's key with servers of its own", key: `{"user_id": "u", ` + named + `}`, owner: person, want: true},
		{name: "a holder who was not read", key: `{"user_id": "u", ` + named + `}`},
		{name: "an admin's key", key: `{"user_id": "u", ` + named + `}`, owner: user{ID: "u", Role: roleAdmin}},
	} {
		var tm *team
		if c.team != "" {
			row := decode[team](t, c.team)
			tm = &row
		}
		if x := r.keyReach(decode[virtualKey](t, c.key), tm, nil, c.owner); x.toolsLimited() != c.want || len(x.servers) != 1 {
			t.Errorf("%s: limited %v, want %v, by %v", c.name, x.toolsLimited(), c.want, x.servers)
		}
	}
}

func TestManagedReach(t *testing.T) {
	r := servers(true)
	a := decode[agent](t, `{"identity_managed": true, "object_permission": {"mcp_servers": ["github"], "mcp_tool_permissions": {"files": ["read"]}}}`)
	if x := r.managedReach(a); len(x.servers) != 2 || x.servers["s-status"] != nil || !x.toolsLimited() {
		t.Errorf("reach = %+v", x)
	}
	if x := r.managedReach(agent{}); len(x.servers) != 0 || x.toolsLimited() {
		t.Errorf("with no grant: %+v", x)
	}
}

func TestModelsOf(t *testing.T) {
	every := []string{"model:all-proxy-models"}
	for _, c := range []struct {
		name, key, team, user string
		want                  []string
	}{
		{name: "no list", key: `{}`, want: every},
		{name: "its own", key: `{"models": ["gpt-5", "openai/*"]}`, want: []string{"model:gpt-5", "model:openai"}},
		{name: "a star", key: `{"models": ["gpt-5", "*"]}`, want: every},
		{name: "the word for all", key: `{"models": ["all-proxy-models"]}`, want: every},
		{name: "none but the team's", key: `{"models": ["no-default-models"]}`},
		{name: "its team's", key: `{"team_id": "t", "models": ["all-team-models"]}`, team: `{"models": ["gpt-5"]}`, want: []string{"model:gpt-5"}},
		{name: "every model of a team with a list", key: `{"team_id": "t", "models": ["all-proxy-models"]}`, team: `{"models": ["gpt-5"]}`, want: []string{"model:gpt-5"}},
		{name: "a team that was not read", key: `{"team_id": "t"}`},
		{name: "its holder's", key: `{"user_id": "u", "models": ["*"]}`, user: `{"user_id": "u", "models": ["gpt-5"]}`, want: []string{"model:gpt-5"}},
		{name: "a viewer's own list binds nobody", key: `{"user_id": "u"}`, user: `{"user_id": "u", "user_role": "proxy_admin_viewer", "models": ["gpt-5"]}`, want: every},
		{name: "a holder who was not read", key: `{"user_id": "u"}`},
	} {
		var tm *team
		if c.team != "" {
			row := decode[team](t, c.team)
			tm = &row
		}
		var u user
		if c.user != "" {
			u = decode[user](t, c.user)
		}
		if got := modelsOf(decode[virtualKey](t, c.key), tm, u); !slices.Equal(got, c.want) {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

// Only an amount LiteLLM holds a key to is a limit: zero is one, null, a negative
// number, a soft budget and a list for all are not.
func TestLimitOf(t *testing.T) {
	const person = `{"user_id": "u", "max_budget": 5}`
	for _, c := range []struct {
		name, key, team, user, want string
	}{
		{name: "nothing", key: `{"max_budget": null, "models": []}`},
		{name: "a budget", key: `{"max_budget": 10.5}`, want: pathKeys},
		{name: "a budget of zero", key: `{"max_budget": 0}`, want: pathKeys},
		{name: "a rate of zero", key: `{"rpm_limit": 0}`, want: pathKeys},
		{name: "a negative budget", key: `{"max_budget": -1}`},
		{name: "a budget that is text", key: `{"max_budget": "10"}`},
		{name: "tokens a day", key: `{"tpd_limit": 1000}`, want: pathKeys},
		{name: "requests at once", key: `{"max_parallel_requests": 2}`, want: pathKeys},
		{name: "a budget for a day", key: `{"budget_limits": [{"budget_duration": "24h", "max_budget": 5}]}`, want: pathKeys},
		{name: "a window with no budget", key: `{"budget_limits": [{"budget_duration": "24h", "max_budget": null}]}`},
		{name: "a linked budget", key: `{"litellm_budget_table": {"tpm_limit": 100}}`, want: pathKeys},
		{name: "a soft budget only", key: `{"soft_budget": 5, "litellm_budget_table": {"soft_budget": 5}}`},
		{name: "a budget for one model", key: `{"model_max_budget": {"gpt-5": {"max_budget": 1}}}`},
		{name: "a list of models", key: `{"models": ["gpt-5"]}`, want: pathKeys},
		{name: "a list of every model", key: `{"models": ["all-proxy-models"]}`},
		{name: "a list with a star", key: `{"models": ["gpt-5", "*"]}`},
		{name: "a list with an access group next to it", key: `{"models": ["gpt-5"], "access_group_ids": ["g"]}`},
		{name: "a grant of servers", key: `{"object_permission": {"mcp_servers": ["github"]}}`},
		{name: "its team's budget", key: `{"team_id": "t"}`, team: `{"max_budget": 100}`, want: pathTeams},
		{name: "its team's soft budget", key: `{"team_id": "t"}`, team: `{"soft_budget": 100}`},
		{name: "its team's models", key: `{"team_id": "t"}`, team: `{"models": ["gpt-5"]}`, want: pathTeams},
		{name: "its team's models and an access group", key: `{"team_id": "t"}`, team: `{"models": ["gpt-5"], "access_group_ids": ["g"]}`},
		{name: "its holder's budget", key: `{"user_id": "u"}`, user: person, want: pathUsers},
		{name: "its holder's budget, on a team", key: `{"user_id": "u", "team_id": "t"}`, team: `{}`, user: person},
		{name: "its holder's budget, on a team that was not read", key: `{"user_id": "u", "team_id": "t"}`, user: person},
		{name: "its holder's models", key: `{"user_id": "u"}`, user: `{"user_id": "u", "models": ["gpt-5"]}`, want: pathUsers},
		{name: "a viewer's own models", key: `{"user_id": "u"}`, user: `{"user_id": "u", "user_role": "proxy_admin_viewer", "models": ["gpt-5"]}`},
		{name: "an admin's own budget", key: `{"user_id": "u"}`, user: `{"user_id": "u", "user_role": "proxy_admin", "max_budget": 5}`, want: pathUsers},
		{name: "an admin's own rate", key: `{"user_id": "u"}`, user: `{"user_id": "u", "user_role": "proxy_admin", "rpm_limit": 5}`},
		{name: "the built-in admin's budget", key: `{"user_id": "default_user_id"}`, user: `{"user_id": "default_user_id", "user_role": "proxy_admin", "max_budget": 5}`},
	} {
		var tm *team
		if c.team != "" {
			row := decode[team](t, c.team)
			row.readFrom, tm = pathTeams, &row
		}
		var u user
		if c.user != "" {
			u = decode[user](t, c.user)
		}
		if got := limitOf(decode[virtualKey](t, c.key), tm, u, reach{}); got != c.want {
			t.Errorf("%s: limit from %q, want %q", c.name, got, c.want)
		}
	}
	tools := reach{servers: map[string][]string{"s-git": {"read"}}, whole: true}
	if got := limitOf(virtualKey{}, nil, user{}, tools); got != pathServers {
		t.Errorf("a list of tools on every server: %q", got)
	}
}

func TestMoment(t *testing.T) {
	want := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	for _, raw := range []string{`"2026-03-01T12:00:00Z"`, `"2026-03-01T12:00:00"`, `"2026-03-01 12:00:00+00:00"`, `"2026-03-01T13:00:00.000+01:00"`} {
		if got := decode[moment](t, raw); !got.Equal(want) {
			t.Errorf("%s = %v", raw, got)
		}
	}
	for _, raw := range []string{`null`, `""`, `"soon"`, `17`} {
		if got := decode[moment](t, raw); !got.IsZero() {
			t.Errorf("%s = %v", raw, got)
		}
	}
}

// The gateway's own key is known by the hash LiteLLM lists it under, and a key by a
// hash of that, so that nothing listed is kept.
func TestDigest(t *testing.T) {
	g := &gateway{key: "sk-1"}
	listed := hashOf([]byte("sk-1"))
	if got := decode[virtualKey](t, `{"token": "`+listed+`"}`); got.Token != g.ownDigest() || string(got.Token) == listed {
		t.Errorf("token = %q", got.Token)
	}
	if got := decode[virtualKey](t, `{"token": null}`); got.Token != "" {
		t.Errorf("no token = %q", got.Token)
	}
}
