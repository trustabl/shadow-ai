package contextforge

import (
	"cmp"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connectors/internal/platform"
	"github.com/trustabl/shadow-ai/schema"
)

// registered is the confidence that a record of the gateway is what it says.
const registered = 100

// directProxy is the mode of an upstream server whose calls the gateway passes on
// without keeping a list of its tools.
const directProxy = "direct_proxy"

// pass is what one pass read, and what it writes.
type pass struct {
	instance  string
	now       time.Time
	out       *connector.Output
	leftOut   int
	servers   []server
	tools     []tool
	upstreams []upstream
	agents    []agent
	// agentsOff is true when the gateway serves no agent at all.
	agentsOff bool
}

// reach is what a record of the gateway leads to: tools by name, and the MCP servers
// and agents behind them as entries of an evidence's connectors.
type reach struct {
	tools, connectors []string
}

func (u upstream) entry() string { return "mcp:" + cmp.Or(u.Slug, u.ID) }

func (a agent) entry() string { return "a2a-agent:" + cmp.Or(a.Slug, a.ID) }

// write makes the observations of the agents, the virtual servers, the gateway and
// the teams.
func (p *pass) write() {
	agents := map[string]*agent{}
	for i := range p.agents {
		agents[p.agents[i].ID] = &p.agents[i]
	}
	tools := map[string]tool{}
	// everything is what the gateway itself serves, at its own MCP address.
	var everything reach
	owners := teams{}
	for _, t := range p.tools {
		tools[t.ID] = t
		team := owners.of(t.item)
		if t.on() {
			p.addTool(&everything, t, agents)
			team.tools = append(team.tools, t.Name)
		}
	}
	for _, u := range p.upstreams {
		team := owners.of(u.item)
		if !u.on() {
			continue
		}
		everything.connectors = append(everything.connectors, u.entry())
		team.connectors = append(team.connectors, u.entry())
		if u.Mode == directProxy {
			p.out.AddGap(GapTools, connector.CodeNotVisible)
		}
	}
	for _, a := range sortedBy(p.agents) {
		team := owners.of(a.item)
		if a.on() {
			everything.connectors = append(everything.connectors, a.entry())
			team.connectors = append(team.connectors, a.entry())
		}
		p.agent("a2a/"+a.ID, a.item, 2, "workload", schema.NameOr("ContextForge agent", a.Name, "ContextForge agent "+a.ID), reach{})
	}
	for _, s := range sortedBy(p.servers) {
		owners.of(s.item)
		p.agent("server/"+s.ID, s.item, 3, "mcp_server", schema.NameOr("ContextForge server", s.Name, "ContextForge server "+s.ID),
			p.serverReach(s, tools, agents))
	}
	if len(everything.tools)+len(everything.connectors) > 0 {
		if key, ok := p.agent("mcp", item{}, 3, "mcp_server", schema.NameOr("ContextForge", "ContextForge at "+p.instance), everything); ok {
			// Nobody is named as the owner of the gateway itself.
			p.out.OwnerNotRead = append(p.out.OwnerNotRead, key)
		}
	}
	for _, id := range slices.Sorted(maps.Keys(owners)) {
		p.team(id, owners[id])
	}
	if p.leftOut > 0 {
		p.out.AddGap(connector.GapValuesLeftOut, connector.CodeValuesLeftOut)
	}
}

// addTool adds a tool that is turned on to what a record leads to, and where its calls
// go: the MCP server it comes from, or the agent that ContextForge made it of.
func (p *pass) addTool(r *reach, t tool, agents map[string]*agent) {
	r.tools = append(r.tools, t.Name)
	if from := cmp.Or(t.UpstreamSlug, t.UpstreamID); from != "" {
		r.connectors = append(r.connectors, "mcp:"+from)
	}
	if id := t.agentID(); id != "" {
		p.addAgent(r, agents[id])
	}
}

// addAgent adds an agent that is turned on. One the token does not show is nil. A
// gateway that serves no agent leads to none.
func (p *pass) addAgent(r *reach, a *agent) {
	switch {
	case p.agentsOff:
	case a == nil:
		p.out.AddGap(GapAgents, connector.CodeNotVisible)
	case a.on():
		r.connectors = append(r.connectors, a.entry())
	}
}

// serverReach is what a virtual server offers. Its list has tools that are turned
// off too, and tools of other teams, which the token does not show: those keep their
// name, and whether they are on and where they lead is not known. Older versions
// list the agents of other teams as well.
func (p *pass) serverReach(s server, tools map[string]tool, agents map[string]*agent) reach {
	var r reach
	for i, name := range s.Tools {
		var t tool
		known := false
		if i < len(s.ToolIDs) {
			t, known = tools[s.ToolIDs[i]]
		}
		switch {
		case !known:
			r.tools = append(r.tools, name)
			p.out.AddGap(GapTools, connector.CodeNotVisible)
		case t.on():
			p.addTool(&r, t, agents)
		}
	}
	for _, id := range s.Agents {
		p.addAgent(&r, agents[id])
	}
	return r
}

// agent reports one record that a client can reach, with its owner, and returns its
// fingerprint.
func (p *pass) agent(id string, i item, layer int, agentType, name string, r reach) (string, bool) {
	o, ok := p.record(id, i, r)
	if !ok {
		return "", false
	}
	o.Kind, o.Role, o.Confidence = schema.KindAgent, string(connector.RoleFound), registered
	o.Layer, o.AgentType, o.Name = layer, agentType, name
	if !i.on() {
		o.Evidence["status"] = "disabled"
	}
	switch address := strings.ToLower(strings.TrimSpace(i.Owner)); {
	case address == "":
	case schema.ValidPerson(address):
		o.Person, o.Evidence["person_roles"] = address, []string{"owner"}
	default:
		// The gateway names an owner, and the report cannot.
		p.leftOut++
		p.out.OwnerNotRead = append(p.out.OwnerNotRead, o.Fingerprint)
	}
	p.out.Observations = append(p.out.Observations, o)
	return o.Fingerprint, true
}

// team reports a team that owns something in the gateway, with the tools, the MCP
// servers and the agents it owns that are turned on.
func (p *pass) team(id string, t *team) {
	o, ok := p.record("team/"+id, item{TeamID: id, Team: t.name}, t.reach)
	if !ok {
		return
	}
	o.Kind, o.Role, o.Confidence, o.Fingerprint = schema.KindPrincipal, string(connector.RoleIdentity), registered, ""
	o.Attributes = schema.Attributes{"principal_id": p.instance + "/team/" + id, "principal_type": "application", "provider": ID}
	p.out.Observations = append(p.out.Observations, o)
}

// record is what every observation of an id on this gateway has in common. The team
// that owns the record is written after the gateway's address.
func (p *pass) record(id string, i item, r reach) (schema.Observation, bool) {
	o, left, ok := platform.Record(ID, p.instance, id, platform.Place(p.instance, i.Team, i.TeamID), p.now,
		map[string][]string{"tools": r.tools, "connectors": r.connectors})
	p.leftOut += left
	return o, ok
}

// team is a team and what it owns in the gateway.
type team struct {
	name string
	reach
}

// teams is every team that owns a record, by id.
type teams map[string]*team

// of is the team that owns a record. A record with no team gives one that is not
// kept.
func (ts teams) of(i item) *team {
	if i.TeamID == "" {
		return &team{}
	}
	t := ts[i.TeamID]
	if t == nil {
		t = &team{}
		ts[i.TeamID] = t
	}
	t.name = cmp.Or(t.name, i.Team)
	return t
}

// sortedBy is rows by id, so that a report does not depend on the gateway's order.
func sortedBy[T row](rows []T) []T {
	return slices.SortedFunc(slices.Values(rows), func(a, b T) int { return cmp.Compare(a.key(), b.key()) })
}
