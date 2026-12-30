package report

import (
	"cmp"
	"slices"
	"strings"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/schema"
)

// maxRecommended is how many connectors one recommendation may list.
const maxRecommended = 64

type column struct {
	name string
	role connector.Role
}

// columns are the result columns that can be recommended, in order.
var columns = []column{
	{"found", connector.RoleFound},
	{"owner", connector.RoleIdentity},
	{"touches", connector.RoleAccess},
	{"risks", connector.RoleRisk},
}

// Recommend says, for each column of the result that is blank for many
// agents, which catalog connectors would fill it. A blank cell is unknown,
// never clean. A column is recommended when at least one agent is blank in
// it and at least a quarter of all agents are. Agents that no entry names
// count in every column but name no connector. A connector is named for a
// column only when it can fill that column for at least one listed agent
// that is blank in it (see fills). It is left out when its source was used in
// this run, or when it can read nothing (connector.GapNoPublicAPI), and control
// connectors are never recommended. With no agent at all, one found
// recommendation lists where to look. The input is not changed.
func Recommend(r *schema.Report, catalog []connector.Info) []schema.Recommendation {
	if r == nil {
		return nil
	}
	unlisted := len(Unlisted(r))
	total := len(r.Agents) + unlisted
	used := map[string]bool{}
	for _, s := range r.Sources {
		if s.Status == "used" {
			used[s.ID] = true
		}
	}
	counts := map[string]int{}
	blank := map[string][]schema.Agent{}
	mark := func(col string, a schema.Agent) {
		counts[col]++
		blank[col] = append(blank[col], a)
	}
	for _, a := range r.Agents {
		if a.ThirdPartyOnly {
			mark("found", a)
		}
		if slices.Contains(a.NotChecked, "owner") || (a.Owner != nil && a.Owner.Strength == "weak") {
			mark("owner", a)
		}
		if slices.Contains(a.NotChecked, "touches") {
			mark("touches", a)
		}
		if slices.Contains(a.NotChecked, "risks") {
			mark("risks", a)
		}
	}
	for _, c := range columns {
		counts[c.name] += unlisted
	}
	var out []schema.Recommendation
	for _, c := range columns {
		n := counts[c.name]
		if total == 0 {
			if c.name != "found" {
				continue
			}
		} else if n < 1 || n*4 < total {
			continue
		}
		conns := candidates(catalog, c, blank[c.name], total == 0, used)
		if len(conns) == 0 {
			continue
		}
		out = append(out, schema.Recommendation{Column: c.name, Agents: n, Connectors: conns})
	}
	return out
}

// candidates lists the ids of connectors with the column's role that were
// not used and can fill the column for one of the blank agents (with no agent
// at all, every such connector is listed). The list is capped at
// maxRecommended with free ones kept first, then sorted by id.
func candidates(catalog []connector.Info, col column, blank []schema.Agent, noAgents bool, used map[string]bool) []string {
	var list []connector.Info
	for _, info := range catalog {
		if used[info.ID] || !slices.Contains(info.Roles, col.role) || slices.Contains(info.Gaps, connector.GapNoPublicAPI) {
			continue
		}
		if !noAgents && !fillsAny(info, col.name, blank) {
			continue
		}
		list = append(list, info)
	}
	slices.SortStableFunc(list, func(a, b connector.Info) int {
		if a.Free != b.Free {
			if a.Free {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.ID, b.ID)
	})
	if len(list) > maxRecommended {
		list = list[:maxRecommended]
	}
	ids := make([]string, len(list))
	for i, info := range list {
		ids[i] = info.ID
	}
	return sortedStrings(ids)
}

// fillsAny reports whether the connector can fill the column for one agent.
func fillsAny(info connector.Info, column string, agents []schema.Agent) bool {
	for _, a := range agents {
		if fills(info, column, a) {
			return true
		}
	}
	return false
}

// fills reports whether the connector can fill the column for the agent. A
// code source reads the owner and the risks of agents in code, the machine scan
// reads agents on a machine, and any other source reads only the agents it listed itself: a
// builder platform and a gateway their touches, an identity source a personal
// agent's. A source of machines reads no grants, so it never fills touches.
func fills(info connector.Info, column string, a schema.Agent) bool {
	switch info.Category {
	case connector.CategoryCode:
		// An agent in code is listed only when its code or its workflow file was read, and
		// reading that again says no more of what it touches. Only GitHub says whether a
		// key was leaked in the repo of a workflow.
		switch {
		case column == "found" || column == "touches":
			return false
		case column == "risks" && inWorkflow(a) && info.ID != "github":
			return false
		}
		return readsRepoOf(info.ID, a)
	case connector.CategoryEndpoint:
		switch column {
		case "found", "owner":
			return len(a.Devices) > 0
		case "touches":
			return len(a.Devices) > 0 && a.AgentType == "coding_agent"
		}
		return false
	}
	if !slices.Contains(a.Sources, info.ID) {
		return false
	}
	if column == "touches" {
		return a.AgentType == "personal_agent" && info.Category != connector.CategoryDevice || builtThere(info, a)
	}
	return column == "owner"
}

// builtThere reports whether the connector's platform lists what the agent is
// built to use, or what it may use there: every agent of a builder platform or of
// LiteLLM, an MCP server of ContextForge, and an AgentCore gateway. What an agent
// that ContextForge calls uses is not in ContextForge, and an AgentCore runtime's
// tools are in its code, which no platform lists.
func builtThere(info connector.Info, a schema.Agent) bool {
	switch {
	case info.ID == "contextforge":
		return a.AgentType == "mcp_server"
	case info.Category == connector.CategoryBuilder || info.Category == connector.CategoryGateway:
		return true
	}
	return slices.ContainsFunc(a.Keys, func(k string) bool {
		return strings.Contains(k, ":"+info.ID+":") && strings.Contains(k, ":gateway/")
	})
}

// repoHosts are the public hosts of the code sources that read a provider.
var repoHosts = map[string]string{
	"github.com": "github", "gitlab.com": "gitlab", "bitbucket.org": "bitbucket",
	"dev.azure.com": "azure-devops", "visualstudio.com": "azure-devops",
}

// readsRepoOf reports whether the code source can read a repo that holds the agent. The
// local scan reads any repo, and a provider only those on its own host. A repo on any
// other host is on a company's own server, and only GitHub and GitLab have one that
// Discover reads.
func readsRepoOf(id string, a schema.Agent) bool {
	for _, k := range a.Keys {
		if form, ok := schema.ParseKey(k); !ok || form != schema.KeyRepo {
			continue
		}
		host, _, _ := strings.Cut(strings.TrimPrefix(k, schema.KeyRepo+":"), "/")
		provider := ""
		for h, p := range repoHosts {
			if host == h || strings.HasSuffix(host, "."+h) {
				provider = p
			}
		}
		if id == "code" || id == provider || provider == "" && (id == "github" || id == "gitlab") {
			return true
		}
	}
	return false
}

// inWorkflow reports whether the agent is a step of a GitHub workflow.
func inWorkflow(a schema.Agent) bool {
	return slices.ContainsFunc(a.Keys, func(k string) bool {
		form, ok := schema.ParseKey(k)
		return ok && form == schema.KeyRepo && strings.Contains(k, ":.github/workflows/")
	})
}
