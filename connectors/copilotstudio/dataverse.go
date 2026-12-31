package copilotstudio

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"strings"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/internal/yamlite"
)

// Dataverse holds every Copilot Studio agent of an environment, drafts and
// classic chatbots included, with everything it is made of: the bot table has
// the agent, and botcomponent one row per part, whose content column holds the
// part's YAML (the same text Microsoft's VS Code extension writes to
// *.mcs.yml). It takes the app's own token, by client credentials, from an
// application user the environment's admin added with read access to bot,
// botcomponent, botcomponentcollection and connectionreference.
const (
	dataverseAPIPath = "/api/data/v9.2"
	apiDataverse     = "dataverse"
	// dataversePageSize is small because a component's content can be up to
	// 1 MB: a page stays well inside dataverseMaxPage however large the topics
	// are.
	dataversePageSize = 50
	dataverseMaxPage  = 64 << 20
	// maxDataversePages bounds one read of one table.
	maxDataversePages = 2000
	// componentFileAttachment is botcomponent.componenttype for an uploaded
	// file, which is a knowledge source with no YAML.
	componentFileAttachment = 14
)

// dvBot is one row of bot.
type dvBot struct {
	BotID       string `json:"botid"`
	Name        string `json:"name"`
	SchemaName  string `json:"schemaname"`
	PublishedOn string `json:"publishedon"`
}

// dvComponent is one row of botcomponent.
type dvComponent struct {
	ID            string `json:"botcomponentid"`
	Name          string `json:"name"`
	SchemaName    string `json:"schemaname"`
	ComponentType int    `json:"componenttype"`
	Content       string `json:"content"`
	ParentBotID   string `json:"_parentbotid_value"`
	// CollectionID is set in place of ParentBotID for a component of a
	// component collection.
	CollectionID string `json:"_parentbotcomponentcollectionid_value"`
}

// dvBotCollections is one row of bot with the component collections it uses.
type dvBotCollections struct {
	BotID       string `json:"botid"`
	Collections []struct {
		ID string `json:"botcomponentcollectionid"`
	} `json:"bot_botcomponentcollection"`
}

// dvConnectionReference is one row of connectionreference.
type dvConnectionReference struct {
	LogicalName string `json:"connectionreferencelogicalname"`
	ConnectorID string `json:"connectorid"`
}

// componentYAML is the part of a component's YAML the connector reads,
// dispatched on kind: TaskDialog is a tool, KnowledgeSourceConfiguration a
// knowledge source, AgentDialog a child agent the planner can call. Anything
// else (topics, triggers, variables, the agent's own definition) is not read.
type componentYAML struct {
	Kind                string
	DisplayName         string
	ModelDisplayName    string
	ConnectionReference string
	Operation           string
	SourceKind          string
	SourceSite          string
}

// field is the string a key holds in a parsed map, or "". A key that holds a
// list or a map, or nothing, reads as empty.
func field(m map[string]any, key string) string {
	s, _ := m[key].(string)
	return s
}

// sub is the map a key holds, or nil.
func sub(m map[string]any, key string) map[string]any {
	s, _ := m[key].(map[string]any)
	return s
}

// partState says how reading one component went.
type partState int

const (
	// partSkipped is a component of a kind the connector does not read.
	partSkipped partState = iota
	// partRead is a tool, a child agent or a knowledge source, read.
	partRead
	// partUnreadable is a component that should be read but cannot be: its YAML
	// is outside the subset, or a tool or source has no usable name.
	partUnreadable
)

// parseComponent reads a component's YAML. Content that is not YAML is an
// unreadable component, not a failed read: one broken part does not cost the
// agent its record, but the pass names the gap. Empty content, and a kind the
// connector does not read, are skipped.
func parseComponent(content string) (componentYAML, partState) {
	var c componentYAML
	if strings.TrimSpace(content) == "" {
		return c, partSkipped
	}
	doc, err := yamlite.Parse([]byte(content))
	if err != nil {
		return c, partUnreadable
	}
	root, ok := doc.(map[string]any)
	if !ok {
		return c, partUnreadable
	}
	c.Kind = field(root, "kind")
	c.DisplayName = field(root, "displayName")
	c.ModelDisplayName = field(root, "modelDisplayName")
	action := sub(root, "action")
	c.ConnectionReference = field(action, "connectionReference")
	// A connector's operation is on the action, an MCP server's in its details.
	c.Operation = firstNonEmpty(field(action, "operationId"), field(sub(action, "operationDetails"), "operationId"))
	c.SourceKind = field(sub(root, "source"), "kind")
	c.SourceSite = field(sub(root, "source"), "site")
	if c.Kind == "" {
		return c, partSkipped
	}
	return c, partRead
}

// part is what the inventory keeps of one component: the agent or collection it
// belongs to and what it adds, and nothing else of its content. An unreadable
// part keeps only its owner, so the agent's tools are not taken for complete.
type part struct {
	botID      string
	collection string
	tool       string
	connRef    string
	operation  string // of connRef's connector, or "" where the tool is none
	knowledge  string
	unreadable bool
}

// partOf reads one component down to what the inventory keeps, and says
// whether it was read, skipped or unreadable.
func partOf(comp dvComponent) (part, partState) {
	p := part{botID: strings.ToLower(comp.ParentBotID), collection: strings.ToLower(comp.CollectionID)}
	if comp.ComponentType == componentFileAttachment {
		p.knowledge = "files"
		return p, partRead
	}
	y, state := parseComponent(comp.Content)
	if state != partRead {
		p.unreadable = state == partUnreadable
		return p, state
	}
	switch y.Kind {
	case "TaskDialog", "AgentDialog":
		p.tool = firstNonEmpty(y.ModelDisplayName, y.DisplayName, comp.Name, comp.SchemaName)
		if p.tool == "" {
			p.unreadable = true
			return p, partUnreadable
		}
		p.connRef, p.operation = strings.ToLower(y.ConnectionReference), y.Operation
		return p, partRead
	case "KnowledgeSourceConfiguration":
		if strings.TrimSpace(y.SourceKind) == "" && strings.TrimSpace(y.SourceSite) == "" {
			p.unreadable = true
			return p, partUnreadable
		}
		p.knowledge = knowledgeOf(y.SourceKind, y.SourceSite)
		return p, partRead
	}
	return p, partSkipped
}

// dataverseClient reads one environment's Dataverse.
type dataverseClient struct {
	http  *connector.Client
	base  *url.URL
	token tokenSource
	tally *tally
}

// dataverseScope is the scope of an environment's token: its URL and /.default.
func dataverseScope(base *url.URL) string {
	return base.Scheme + "://" + base.Host + "/.default"
}

type odataPage[T any] struct {
	Value    []T    `json:"value"`
	NextLink string `json:"@odata.nextLink"`
}

// each reads every row of a table a page at a time, handing each page to fn,
// and follows the next-page link only on the environment's own host, so the
// token goes nowhere else. A page is dropped once fn has it, so a table of
// large rows is never held whole.
func each[T any](ctx context.Context, c *dataverseClient, table string, query url.Values, fn func([]T)) error {
	u := *c.base
	u.Path = c.base.Path + dataverseAPIPath + "/" + table
	u.RawQuery = strings.ReplaceAll(query.Encode(), "+", "%20")
	target := u.String()
	template := dataverseAPIPath + "/" + table
	seen := map[string]bool{target: true}
	for page := 0; page < maxDataversePages; page++ {
		token, err := c.token.Token(ctx)
		if err != nil {
			return err
		}
		var res odataPage[T]
		if _, err := c.http.GetJSON(ctx, connector.Request{
			URL: target, Template: template, API: apiDataverse, MaxBody: dataverseMaxPage,
			Header: http.Header{
				"Authorization":    {"Bearer " + token},
				"OData-MaxVersion": {"4.0"},
				"OData-Version":    {"4.0"},
				"Prefer":           {fmt.Sprintf("odata.maxpagesize=%d", dataversePageSize)},
			},
		}, &res); err != nil {
			return err
		}
		c.tally.records += len(res.Value)
		fn(res.Value)
		if res.NextLink == "" {
			c.tally.listings++
			return nil
		}
		if !connector.SameOrigin(c.base.String(), res.NextLink) {
			return connector.Problemf(connector.CodeProviderError, "%s: the next page is not on the environment's host", table)
		}
		if seen[res.NextLink] {
			return connector.Problemf(connector.CodeProviderError, "%s: the next page repeats an earlier one", table)
		}
		seen[res.NextLink] = true
		target = res.NextLink
	}
	return connector.Problemf(connector.CodeProviderError, "%s: more pages than one read takes", table)
}

// bots lists the environment's active agents.
func (c *dataverseClient) bots(ctx context.Context) ([]dvBot, error) {
	var out []dvBot
	err := each(ctx, c, "bots", url.Values{
		"$select": {"botid,name,schemaname,publishedon"},
		"$filter": {"statecode eq 0"},
	}, func(rows []dvBot) { out = append(out, rows...) })
	return out, err
}

// parts lists what the inventory keeps of every agent's components, but those
// deleted, reading each page's YAML and keeping none of it. A component that
// cannot be read is kept as an unreadable part.
func (c *dataverseClient) parts(ctx context.Context) ([]part, error) {
	var out []part
	err := each(ctx, c, "botcomponents", url.Values{
		"$select": {"botcomponentid,name,schemaname,componenttype,content,_parentbotid_value,_parentbotcomponentcollectionid_value"},
		"$filter": {"statecode eq 0 and componentstate eq 0"},
	}, func(rows []dvComponent) {
		for _, comp := range rows {
			if p, state := partOf(comp); state != partSkipped {
				out = append(out, p)
			}
		}
	})
	return out, err
}

// collections lists the component collections each active agent uses, by the
// agent's id. The expanded records come whole in each agent's row: Dataverse
// does not page a single $expand.
func (c *dataverseClient) collections(ctx context.Context) (map[string][]string, error) {
	out := map[string][]string{}
	err := each(ctx, c, "bots", url.Values{
		"$select": {"botid"},
		"$filter": {"statecode eq 0"},
		"$expand": {"bot_botcomponentcollection($select=botcomponentcollectionid)"},
	}, func(rows []dvBotCollections) {
		for _, b := range rows {
			bot := strings.ToLower(b.BotID)
			for _, coll := range b.Collections {
				out[bot] = append(out[bot], strings.ToLower(coll.ID))
			}
		}
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// connectors maps each connection reference's logical name to its connector's
// id: connectorid is /providers/Microsoft.PowerApps/apis/shared_office365, and
// the id is its last part.
func (c *dataverseClient) connectors(ctx context.Context) (map[string]string, error) {
	out := map[string]string{}
	err := each(ctx, c, "connectionreferences", url.Values{
		"$select": {"connectionreferencelogicalname,connectorid"},
	}, func(rows []dvConnectionReference) {
		for _, r := range rows {
			if r.LogicalName != "" && r.ConnectorID != "" {
				out[strings.ToLower(r.LogicalName)] = path.Base(strings.TrimRight(r.ConnectorID, "/"))
			}
		}
	})
	return out, err
}
