package litellm

import (
	"maps"
	"slices"
	"time"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connectors/internal/platform"
	"github.com/trustabl/shadow-ai/schema"
)

const (
	source = "platform:" + ID
	// registered is the confidence that a record of the gateway is what it says, and
	// holds that someone who holds a key uses an agent with it.
	registered = 100
	holds      = 50
	// strength is that of a policy a third party enforces in place.
	strength  = 2
	mechanism = "mcp-gateway"
)

// limitPaths orders the listings a limit can come from, so that a control always
// names the same one.
var limitPaths = []string{pathKeys, pathTeams, pathTeam, pathUsers, pathServers}

// use is what a set of keys may use, and what holds every one of them to a limit.
type use struct {
	connectors, tools []string
	// limit is the path of a listing that shows a limit, or "" when a key has none.
	limit string
	// people are the holders of the keys, "" for a key that nobody holds.
	people map[string]bool
}

// useOf adds up what keys may use. The agent is the one they all name, or nil.
func (p *pass) useOf(keys []virtualKey, a *agent) use {
	u := use{people: map[string]bool{}}
	found := map[string]bool{}
	for _, k := range keys {
		t, owner := p.teams[k.TeamID], p.users[k.UserID]
		x := p.servers.keyReach(k, t, a, owner)
		p.addReach(&u, x)
		u.connectors = append(u.connectors, modelsOf(k, t, owner)...)
		found[limitOf(k, t, owner, x)] = true
		u.people[p.addressOf(k.UserID)] = true
	}
	if p.allKeys && !found[""] {
		for _, path := range limitPaths {
			if found[path] {
				u.limit = path
				break
			}
		}
	}
	return u
}

func (p *pass) addReach(u *use, x reach) {
	for id, tools := range x.servers {
		u.connectors = append(u.connectors, "mcp:"+p.servers.label(id))
		u.tools = append(u.tools, tools...)
	}
	if x.unread {
		p.out.AddGap(GapAccessGroups, connector.CodeNotVisible)
	}
}

// write makes the observations of the live keys, the agents and the gateway.
func (p *pass) write(keys []virtualKey) {
	byAgent, byUser, byTeam := map[string][]virtualKey{}, map[string][]virtualKey{}, map[string][]virtualKey{}
	for _, k := range keys {
		switch {
		case k.AgentID != "" && p.agents[k.AgentID] != nil:
			byAgent[k.AgentID] = append(byAgent[k.AgentID], k)
		case k.UserID != "":
			byUser[k.UserID] = append(byUser[k.UserID], k)
		case k.TeamID != "":
			byTeam[k.TeamID] = append(byTeam[k.TeamID], k)
		default:
			p.out.Unattributed++
			p.out.AddGap(GapOtherKeys, connector.CodeNotVisible)
		}
	}
	for _, id := range slices.Sorted(maps.Keys(p.agents)) {
		p.writeAgent(p.agents[id], byAgent[id])
	}
	for _, id := range slices.Sorted(maps.Keys(byUser)) {
		p.writeUser(id, p.useOf(byUser[id], nil))
	}
	for _, id := range slices.Sorted(maps.Keys(byTeam)) {
		p.writeTeam(id, p.useOf(byTeam[id], nil))
	}
	p.writeGateway()
	if p.leftOut > 0 {
		p.out.AddGap(connector.GapValuesLeftOut, connector.CodeValuesLeftOut)
	}
}

// writeAgent reports one agent with what its live keys may use. An agent with an
// identity of its own uses its own grants, with or without a key. The one person
// who holds every key of an agent answers for it.
func (p *pass) writeAgent(a *agent, keys []virtualKey) {
	u := p.useOf(keys, a)
	if a.Managed {
		x := p.servers.managedReach(*a)
		u = use{people: u.people}
		p.addReach(&u, x)
		if a.Permission != nil {
			models := a.Permission.Models
			if len(models) > 0 && !finite(models) {
				models = []string{allModels}
			}
			u.connectors = append(u.connectors, modelEntries(models)...)
		}
		if x.toolsLimited() {
			u.limit = pathServers
		}
	}
	o, ok := p.record(a.ID, p.instance, u)
	if !ok {
		return
	}
	o.Kind, o.Role, o.Confidence = schema.KindAgent, string(connector.RoleFound), registered
	o.Layer, o.AgentType, o.Name = 2, "workload", schema.NameOr("LiteLLM agent", a.Name, "LiteLLM agent "+a.ID)
	if a.Enabled != nil && !*a.Enabled {
		o.Evidence["status"] = "disabled"
	}
	if p.allKeys && len(u.people) == 1 {
		for person := range u.people {
			if person != "" {
				o.Person, o.Evidence["person_roles"] = person, []string{"key-holder"}
			}
		}
	}
	p.out.Observations = append(p.out.Observations, o)
	if a.limited() {
		p.control(o.Fingerprint, pathAgents, a.ID)
	} else {
		p.control(o.Fingerprint, u.limit, "")
	}
}

// writeUser reports who holds keys that name no agent: a person as a lead, since
// someone who holds a key may use an agent with it, and a user with no address as
// a service.
func (p *pass) writeUser(id string, u use) {
	person := p.addressOf(id)
	o, ok := p.record("user/"+id, p.instance, u)
	if !ok && person != "" {
		p.leftOut--
		o, ok = p.record("user/"+person, p.instance, u)
	}
	if !ok {
		return
	}
	if person != "" {
		o.Kind, o.Role, o.Confidence = schema.KindLead, string(connector.RoleFound), holds
		o.Layer, o.AgentType, o.Name = 4, "personal_agent", "LiteLLM keys"
		o.Person, o.Evidence["person_roles"] = person, []string{"key-holder"}
		p.out.Observations = append(p.out.Observations, o)
		p.control(o.Fingerprint, u.limit, "")
		return
	}
	// A user the gateway did not list may well be a person with an address.
	kind := "service_account"
	if _, known := p.users[id]; !known && !p.allUsers {
		kind = "person"
	}
	p.principal(o, "user/"+id, kind, u)
}

// writeTeam reports a team whose keys name neither an agent nor a person. Its name
// is written after the gateway's.
func (p *pass) writeTeam(id string, u use) {
	environment := p.instance
	if t := p.teams[id]; t != nil && t.Alias != "" && schema.KeepEvidenceValue("platform_record", "environment", p.instance+"/"+t.Alias) {
		environment += "/" + t.Alias
	}
	if o, ok := p.record("team/"+id, environment, u); ok {
		p.principal(o, "team/"+id, "application", u)
	}
}

func (p *pass) principal(o schema.Observation, id, kind string, u use) {
	fingerprint := o.Fingerprint
	o.Kind, o.Role, o.Confidence, o.Fingerprint = schema.KindPrincipal, string(connector.RoleAccess), registered, ""
	o.Attributes = schema.Attributes{"principal_id": p.instance + "/" + id, "principal_type": kind, "provider": ID}
	p.out.Observations = append(p.out.Observations, o)
	p.control(fingerprint, u.limit, "")
}

// writeGateway reports the gateway as the MCP server it is to those who use it,
// with every MCP server it serves.
func (p *pass) writeGateway() {
	served := p.servers.served()
	if len(served) == 0 {
		return
	}
	var u use
	for id, tools := range p.servers.withTools(served) {
		u.connectors = append(u.connectors, "mcp:"+p.servers.label(id))
		u.tools = append(u.tools, tools...)
	}
	o, ok := p.record("mcp", p.instance, u)
	if !ok {
		return
	}
	o.Kind, o.Role, o.Confidence = schema.KindAgent, string(connector.RoleFound), registered
	o.Layer, o.AgentType, o.Name = 3, "mcp_server", schema.NameOr("LiteLLM", "LiteLLM at "+p.instance)
	p.out.Observations = append(p.out.Observations, o)
}

// record is what every observation of an id on this gateway has in common. It
// reports false, and counts a value left out, for an id the schema does not take.
func (p *pass) record(id, environment string, u use) (schema.Observation, bool) {
	fingerprint := "platform:" + ID + ":" + p.instance + "/" + id
	if _, ok := schema.ParseKey(fingerprint); !ok || !schema.KeepEvidenceValue("platform_record", "agent_id", id) {
		p.leftOut++
		return schema.Observation{}, false
	}
	evidence, left := platform.Record(ID, id, environment, map[string][]string{"connectors": u.connectors, "tools": u.tools})
	p.leftOut += left
	return schema.Observation{
		Source:      source,
		ObservedAt:  p.in.Now.UTC().Format(time.RFC3339),
		Fingerprint: fingerprint,
		Evidence:    evidence,
		Keys:        []string{fingerprint},
	}, true
}

// control reports a limit the gateway enforces on what has the key: where it was
// read, never how high it is. An empty path is no limit.
func (p *pass) control(key, path, recordID string) {
	if path == "" {
		return
	}
	evidence := schema.Evidence{"kind": "api_record", "provider": ID, "endpoint": path}
	if recordID != "" {
		evidence["record_id"] = recordID
	}
	p.out.Observations = append(p.out.Observations, schema.Observation{
		Kind:       schema.KindControl,
		Role:       string(connector.RoleControl),
		Source:     source,
		ObservedAt: p.in.Now.UTC().Format(time.RFC3339),
		Confidence: registered,
		Evidence:   evidence,
		Keys:       []string{key},
		Attributes: schema.Attributes{"mechanism": mechanism, "strength": strength, "mode": "enforce"},
	})
}
