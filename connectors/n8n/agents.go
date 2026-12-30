package n8n

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/trustabl/shadow-ai/connector"
)

const (
	// agentPageSize is the agents per listing page. A listing entry holds no config.
	agentPageSize = 100
)

// errNoAgentsAPI says the instance has no Agents API: its listing is not found.
var errNoAgentsAPI = errors.New("n8n: no Agents API")

// listedAgent is an entry of the agent listing.
type listedAgent struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	IsArchived      bool   `json:"isArchived"`
	AvailableInMCP  bool   `json:"availableInMCP"`
	VersionID       string `json:"versionId"`
	ActiveVersionID string `json:"activeVersionId"`
}

// agentVersion is one version of an agent: its config and its custom tools by id.
type agentVersion struct {
	Config agentConfig `json:"config"`
	Tools  map[string]struct {
		Descriptor struct {
			Name string `json:"name"`
		} `json:"descriptor"`
	} `json:"tools"`
}

type modelRef struct {
	Model string `json:"model"`
}

type configTool struct {
	Type     string `json:"type"`
	ID       string `json:"id"`
	Name     string `json:"name"`
	Workflow string `json:"workflow"`
	Enabled  *bool  `json:"enabled"`
	Node     *struct {
		NodeType       string                     `json:"nodeType"`
		NodeParameters map[string]json.RawMessage `json:"nodeParameters"`
		Credentials    map[string]json.RawMessage `json:"credentials"`
	} `json:"node"`
}

// agentConfig holds only what is kept of an agent's config: never its instructions,
// description or skills, never a tool's code.
type agentConfig struct {
	Model      string       `json:"model"`
	Tools      []configTool `json:"tools"`
	MCPServers []struct {
		Name string `json:"name"`
		URL  string `json:"url"`
	} `json:"mcpServers"`
	VectorStores []struct {
		Name      string    `json:"name"`
		Embedding *modelRef `json:"embedding"`
	} `json:"vectorStores"`
	Integrations []struct {
		Type string `json:"type"`
	} `json:"integrations"`
	ProviderTools map[string]json.RawMessage `json:"providerTools"`
	SubAgents     *struct {
		Agents []struct {
			AgentID string `json:"agentId"`
			Enabled *bool  `json:"enabled"`
		} `json:"agents"`
		ModelsByDifficulty map[string]modelRef `json:"modelsByDifficulty"`
	} `json:"subAgents"`
	Memory *struct {
		Observational *struct {
			ObserverModel  *modelRef `json:"observerModel"`
			ReflectorModel *modelRef `json:"reflectorModel"`
		} `json:"observationalMemory"`
		Episodic *struct {
			ReflectorModel *modelRef `json:"reflectorModel"`
		} `json:"episodicMemory"`
	} `json:"memory"`
	Config *struct {
		WebSearch *struct {
			Enabled bool `json:"enabled"`
		} `json:"webSearch"`
	} `json:"config"`
}

// fromConfig adds what an agent config says: its tools by name, the model providers
// it uses, the hosts its tools reach, its knowledge and its channels. A config with
// no model cannot run, and nothing is added. A tool type n8n adds later is skipped.
func (a *agent) fromConfig(c agentConfig, customNames map[string]string, gaps map[string]bool) bool {
	if strings.TrimSpace(c.Model) == "" {
		return false
	}
	model := func(m string) {
		if p := providerOf(m); p != "" {
			a.connectors = append(a.connectors, "model:"+p)
		}
	}
	ref := func(m *modelRef) {
		if m != nil {
			model(m.Model)
		}
	}
	model(c.Model)
	for _, t := range c.Tools {
		if t.Enabled != nil && !*t.Enabled {
			continue
		}
		switch t.Type {
		case "custom":
			name := customNames[t.ID]
			if name == "" {
				name = t.ID
			}
			a.addTool(name)
		case "workflow":
			name := t.Name
			if name == "" {
				name = t.Workflow
			}
			a.addTool(name)
			gaps[GapSubWorkflows] = true
		case "node":
			a.addTool(t.Name)
			if t.Node != nil {
				n := node{Type: t.Node.NodeType, Parameters: t.Node.NodeParameters, Credentials: t.Node.Credentials}
				a.connectors = append(a.connectors, credentialsOf(n)...)
				a.reach(n, gaps)
			}
		}
	}
	for _, s := range c.MCPServers {
		a.addTool(s.Name)
		a.addHost("mcp", s.URL, gaps)
	}
	for _, v := range c.VectorStores {
		if v.Name != "" {
			a.addTool("search_" + strings.ReplaceAll(v.Name, "-", "_"))
		}
		a.knowledge = append(a.knowledge, "vector-store")
		ref(v.Embedding)
	}
	if c.Config != nil && c.Config.WebSearch != nil && c.Config.WebSearch.Enabled {
		a.addTool("web_search")
	}
	for name := range c.ProviderTools {
		a.addTool(name)
	}
	if c.SubAgents != nil {
		for _, s := range c.SubAgents.Agents {
			if s.AgentID != "" && (s.Enabled == nil || *s.Enabled) {
				a.connectors = append(a.connectors, "n8n-agent:"+s.AgentID)
			}
		}
		for _, m := range c.SubAgents.ModelsByDifficulty {
			model(m.Model)
		}
	}
	if c.Memory != nil {
		if o := c.Memory.Observational; o != nil {
			ref(o.ObserverModel)
			ref(o.ReflectorModel)
		}
		if e := c.Memory.Episodic; e != nil {
			ref(e.ReflectorModel)
		}
	}
	for _, i := range c.Integrations {
		if i.Type != "" {
			a.channels = append(a.channels, strings.ToLower(strings.ReplaceAll(i.Type, "_", "-")))
		}
	}
	return true
}

func (a *agent) addTool(name string) {
	if name != "" {
		a.tools = append(a.tools, name)
	}
}

type agentPage struct {
	Data       []listedAgent `json:"data"`
	NextCursor string        `json:"nextCursor"`
}

// standalone hands each of the instance's standalone agents to each, a page at a
// time, with the version it runs: the published one when there is one, else the
// draft. The version is nil for an archived agent, one with no version, or one whose
// version was not found (deleted after the listing, say): that agent is skipped and
// the not found error is returned at the end. Any other error stops the reads at
// once, since it would repeat. It reports whether the listing was read to its end. A
// 404 on the first page is an instance with no Agents API.
func standalone(ctx context.Context, client *connector.Client, base *url.URL, key string, each func(listedAgent, *agentVersion)) (bool, error) {
	header := http.Header{"X-N8N-API-KEY": {key}}
	var notFound error
	cursor := ""
	used := map[string]bool{}
	for range maxPages {
		u := *base
		u.Path = base.Path + "/api/v1/agents"
		q := url.Values{"limit": {strconv.Itoa(agentPageSize)}}
		if cursor != "" {
			q.Set("cursor", cursor)
		}
		u.RawQuery = q.Encode()
		var p agentPage
		_, err := client.GetJSON(ctx, connector.Request{
			URL:      u.String(),
			Template: "/api/v1/agents",
			API:      api,
			Header:   header,
		}, &p)
		if err != nil {
			if cursor == "" && connector.IsStatus(err, http.StatusNotFound) {
				return false, errNoAgentsAPI
			}
			return false, err
		}
		for _, la := range p.Data {
			var v *agentVersion
			versionID := la.ActiveVersionID
			if versionID == "" {
				versionID = la.VersionID
			}
			if !la.IsArchived && la.ID != "" && versionID != "" {
				vu := *base
				vu.Path = base.Path + "/api/v1/agents/" + la.ID + "/versions/" + versionID
				vu.RawPath = base.EscapedPath() + "/api/v1/agents/" + url.PathEscape(la.ID) + "/versions/" + url.PathEscape(versionID)
				var got agentVersion
				_, err := client.GetJSON(ctx, connector.Request{
					URL:      vu.String(),
					Template: "/api/v1/agents/{agentId}/versions/{versionId}",
					API:      api,
					Header:   header,
				}, &got)
				switch {
				case err == nil:
					v = &got
				case connector.IsStatus(err, http.StatusNotFound):
					if notFound == nil {
						notFound = err
					}
				default:
					return false, err
				}
			}
			each(la, v)
		}
		if p.NextCursor == "" {
			return true, notFound
		}
		// A cursor already used would page forever: the listing is cut short.
		if used[p.NextCursor] {
			return false, notFound
		}
		used[p.NextCursor] = true
		cursor = p.NextCursor
	}
	return false, notFound
}
