package litellm

import (
	"slices"
	"strings"

	"github.com/trustabl/shadow-ai/schema"
)

// The words LiteLLM reserves in a list of models or of MCP servers.
const (
	allModels     = "all-proxy-models"
	teamModels    = "all-team-models"
	noModels      = "no-default-models"
	noServers     = "no-mcp-servers"
	allServers    = "all-proxy-mcpservers"
	everyTool     = "*"
	roleAdmin     = "proxy_admin"
	roleViewer    = "proxy_admin_viewer"
	builtInAdmin  = "default_user_id" // who the master key acts as
	dashboardTeam = "litellm-dashboard"
)

// finite reports whether a list of models leaves some out. An empty list is every
// model, and so is one with a word or a pattern for all of them.
func finite(models []string) bool {
	return len(models) > 0 && !slices.ContainsFunc(models, func(m string) bool {
		return strings.Trim(m, "*/") == "" || m == allModels || m == teamModels
	})
}

// seesAll reports whether the person's role lifts what a list set on them allows.
func (u user) seesAll() bool { return u.Role == roleAdmin || u.Role == roleViewer }

// limited reports whether LiteLLM holds this person's keys that are on no team to a
// limit set on the person. The built-in admin is held to none. Of an admin's own
// only a budget is counted.
func (u user) limited() bool {
	switch {
	case u.ID == "" || u.ID == builtInAdmin:
		return false
	case u.Role == roleAdmin:
		return bool(u.MaxBudget) || bool(u.Budgets)
	}
	return u.set() || !u.seesAll() && finite(u.Models)
}

// registry is the gateway's MCP servers, found by id or by any of their names.
type registry struct {
	byID   map[string]server
	byName map[string][]string // ids by alias and by name
	groups map[string][]string // ids by access group
	// whole is false when the gateway may have left servers, tools or groups out.
	whole bool
}

func newRegistry(servers []server, whole bool) *registry {
	r := &registry{byID: map[string]server{}, byName: map[string][]string{}, groups: map[string][]string{}, whole: whole}
	for _, s := range servers {
		r.byID[s.ID] = s
		if !s.inUse() {
			continue
		}
		for _, name := range []string{s.Alias, s.Name} {
			if name != "" && !slices.Contains(r.byName[name], s.ID) {
				r.byName[name] = append(r.byName[name], s.ID)
			}
		}
		for _, g := range s.Groups {
			r.groups[g] = append(r.groups[g], s.ID)
		}
	}
	return r
}

// ids are the servers an entry of a grant names. LiteLLM takes an id, an alias or
// a name, and a name two servers share means both. One it does not know stays as
// it is.
func (r *registry) ids(entry string) []string {
	if _, known := r.byID[entry]; known {
		return []string{entry}
	}
	if ids := r.byName[entry]; len(ids) > 0 {
		return ids
	}
	return []string{entry}
}

// served is every server the gateway serves, by id.
func (r *registry) served() map[string]bool {
	ids := map[string]bool{}
	for id, s := range r.byID {
		if s.inUse() {
			ids[id] = true
		}
	}
	return ids
}

// label names a server the way people do: its alias, else its name, else its id,
// the first of them a report can hold.
func (r *registry) label(id string) string {
	s := r.byID[id]
	for _, name := range []string{s.Alias, s.Name} {
		if name == "" {
			continue
		}
		if kept, _ := schema.KeepEvidenceValues("platform_record", "connectors", []string{"mcp:" + name}); len(kept) > 0 {
			return name
		}
	}
	return id
}

// level is what one level (a key, its team or an agent) says about MCP.
type level struct {
	servers map[string]bool     // the servers it grants, by id
	tools   map[string][]string // the tools it allows on a server that it limits
	bound   bool                // it names servers, so the next level cannot add any
	unread  bool                // it grants some through what no listing spells out
	none    bool                // it refuses every server
}

// levelOf reads a permission. A group no server is in grants nothing, and still
// binds, unless the servers in it may have been left out. The word for every
// server counts on a team only.
func (r *registry) levelOf(p *permission, isTeam bool) level {
	l := level{servers: map[string]bool{}, tools: map[string][]string{}}
	if p == nil {
		return l
	}
	for _, entry := range p.Servers {
		switch {
		case entry == noServers:
			l.none = true
		case entry == allServers && isTeam:
			l.servers = r.served()
		case entry != allServers:
			for _, id := range r.ids(entry) {
				l.servers[id] = true
			}
		}
	}
	for _, g := range p.Groups {
		l.unread = l.unread || len(r.groups[g]) == 0 && !r.whole
		for _, id := range r.groups[g] {
			l.servers[id] = true
		}
	}
	for entry, tools := range p.Tools {
		for _, id := range r.ids(entry) {
			l.servers[id] = true
			l.tools[id] = append(l.tools[id], tools...)
		}
	}
	l.unread = l.unread || len(p.Toolsets) > 0
	l.bound = len(p.Servers)+len(p.Groups)+len(p.Tools)+len(p.Toolsets) > 0
	return l
}

// reach is the MCP servers one key or agent may use, by id, each with the tools it
// is limited to there, or nil for every tool. unread says that it may use more,
// through an access group or a toolset. whole is false when something else that was
// not read may add servers.
type reach struct {
	servers map[string][]string
	unread  bool
	whole   bool
}

// keyReach works out the MCP servers a key may use the way LiteLLM does: what the
// key and its team grant, both of them when both name servers; then only what the
// agent's own list also has; then every server that is open to all keys. A key with
// no list of its own also uses the servers its holder submitted, and every server
// when it is on no team and its holder is an admin or a viewer.
func (r *registry) keyReach(k virtualKey, t *team, a *agent, owner user) reach {
	own, shared, ceiling := r.levelOf(k.Permission, false), level{}, level{}
	if own.none {
		return reach{}
	}
	if t != nil {
		shared = r.levelOf(t.Permission, true)
		shared.unread = shared.unread || len(t.AccessGroups) > 0
	}
	if a != nil {
		ceiling = r.levelOf(a.Permission, false)
		ceiling.unread = ceiling.unread || len(a.AccessGroups) > 0
	}
	noList := k.Permission == nil || k.Permission.Servers == nil
	everything := noList && k.TeamID == "" && owner.seesAll()
	var ids map[string]bool
	switch {
	case everything:
		ids = r.served()
	case own.bound && shared.bound && !shared.unread:
		ids = both(own.servers, shared.servers)
	case own.bound:
		ids = own.servers
	default:
		ids = shared.servers
	}
	if ceiling.bound && !ceiling.unread && !everything {
		ids = both(ids, ceiling.servers)
	}
	open := map[string]bool{}
	for id := range ids {
		open[id] = true
	}
	for id := range r.served() {
		s := r.byID[id]
		if s.OpenToAll || noList && s.SubmittedBy != "" && s.SubmittedBy == k.UserID {
			open[id] = true
		}
	}
	return reach{
		servers: r.withTools(open, own, shared, ceiling),
		unread:  own.unread || shared.unread || ceiling.unread || len(k.AccessGroups) > 0,
		whole:   r.whole && allKnown(k, t, owner, own.bound),
	}
}

// allKnown reports whether keyReach had all it takes to find every server a key may
// use. Some versions let an admin or a viewer use every server whatever the key
// says. A key that names no servers has those of its team, and a person's key on no
// team may have those of all the person's teams: that is a setting of the gateway,
// which no listing shows.
func allKnown(k virtualKey, t *team, owner user, named bool) bool {
	switch {
	case k.UserID != "" && (owner.ID == "" || owner.seesAll()):
		return false
	case named:
		return true
	case k.TeamID != "":
		return t != nil && (t.PermissionID == "" || t.Permission != nil)
	}
	return k.UserID == ""
}

// managedReach is what an agent with an identity of its own may use: its own
// grants and nothing more, with or without a key.
func (r *registry) managedReach(a agent) reach {
	own := r.levelOf(a.Permission, false)
	if own.none {
		return reach{}
	}
	return reach{servers: r.withTools(own.servers, own), unread: own.unread || len(a.AccessGroups) > 0, whole: r.whole}
}

// withTools adds to each server the tools its own record and every level leave. A
// server the gateway does not serve is left out, unless its record may only have
// been hidden.
func (r *registry) withTools(ids map[string]bool, levels ...level) map[string][]string {
	out := map[string][]string{}
	for id := range ids {
		s, known := r.byID[id]
		if known && !s.inUse() || !known && r.whole {
			continue
		}
		tools := s.AllowedTools
		if len(tools) == 0 || slices.Contains(tools, everyTool) {
			tools = nil
		}
		for _, l := range levels {
			allowed, limited := l.tools[id]
			switch {
			case !limited || slices.Contains(allowed, everyTool):
			case tools == nil:
				tools = append([]string{}, allowed...)
			default:
				tools = slices.DeleteFunc(slices.Clone(tools), func(t string) bool { return !slices.Contains(allowed, t) })
			}
		}
		out[id] = tools
	}
	return out
}

func both(a, b map[string]bool) map[string]bool {
	out := map[string]bool{}
	for id := range a {
		if b[id] {
			out[id] = true
		}
	}
	return out
}

// toolsLimited reports whether every server in reach has a list of tools that
// leaves some out. A list with no tool in it does not count: some versions take
// it as no limit.
func (x reach) toolsLimited() bool {
	if x.unread || !x.whole || len(x.servers) == 0 {
		return false
	}
	for _, tools := range x.servers {
		if len(tools) == 0 {
			return false
		}
	}
	return true
}

// modelsOf is the models a key may call, as entries of a report. A key whose own
// list leaves none out is held to its team's, or to its holder's when it has no
// team. Nothing is listed when the row that would say could not be read.
func modelsOf(k virtualKey, t *team, owner user) []string {
	list := k.Models
	switch {
	case finite(list):
	case t != nil:
		list = t.Models
	case k.TeamID != "" || k.UserID != "" && owner.ID == "":
		return nil
	case owner.seesAll():
		list = nil
	default:
		list = owner.Models
	}
	if !finite(list) {
		return []string{"model:" + allModels}
	}
	return modelEntries(list)
}

// modelEntries writes models as entries of a report: openai/* is every model of
// one provider, so it is written openai.
func modelEntries(models []string) []string {
	var out []string
	for _, m := range models {
		if m != noModels {
			out = append(out, "model:"+strings.TrimSuffix(m, "/*"))
		}
	}
	return out
}

// limitOf is the path of the listing that shows a limit on the key, or "" when
// nothing that was read limits it. A budget, a rate or a list of models counts,
// from the key, its team, or its holder when it has no team. So does a list of
// tools on every MCP server it may use. An access group can add any model, so a
// list of models next to one does not count.
func limitOf(k virtualKey, t *team, owner user, x reach) string {
	switch {
	case k.set() || k.Budget.set() || finite(k.Models) && len(k.AccessGroups) == 0:
		return pathKeys
	case t != nil && (t.set() || finite(t.Models) && len(t.AccessGroups) == 0):
		return t.readFrom
	case k.TeamID == "" && owner.limited():
		return pathUsers
	case x.toolsLimited():
		return pathServers
	}
	return ""
}
