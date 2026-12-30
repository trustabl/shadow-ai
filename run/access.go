package run

import (
	"cmp"
	"slices"
	"strings"

	"github.com/trustabl/shadow-ai/code"
	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/correlate"
	"github.com/trustabl/shadow-ai/endpoint"
	"github.com/trustabl/shadow-ai/internal/servername"
	"github.com/trustabl/shadow-ai/report"
	"github.com/trustabl/shadow-ai/risk"
	"github.com/trustabl/shadow-ai/schema"
	"github.com/trustabl/shadow-ai/signatures"
)

// maxTouches is how many touches one agent keeps.
const maxTouches = 1000

// view is what one source says about an agent's touches. judged means the
// source read them in full.
type view struct {
	touches     []schema.Touch
	judged      bool
	reach, priv risk.Check
}

// combine joins the views of one agent. Touches are a sorted set. A column
// is found when any view found it, none found only when there is a view and
// every view says so, and not checked otherwise.
func combine(views []view) view {
	var out view
	out.judged = len(views) > 0
	allNone := len(views) > 0
	privNone := len(views) > 0
	for _, v := range views {
		out.touches = append(out.touches, v.touches...)
		if !v.judged {
			out.judged = false
		}
		if v.reach == risk.Found {
			out.reach = risk.Found
		}
		if v.reach != risk.NoneFound {
			allNone = false
		}
		if v.priv == risk.Found {
			out.priv = risk.Found
		}
		if v.priv != risk.NoneFound {
			privNone = false
		}
	}
	if out.reach != risk.Found && allNone {
		out.reach = risk.NoneFound
	}
	if out.priv != risk.Found && privNone {
		out.priv = risk.NoneFound
	}
	out.touches = touchSet(out.touches)
	return out
}

// touchSet is touches as a sorted set, cut to what one agent keeps.
func touchSet(touches []schema.Touch) []schema.Touch {
	slices.SortFunc(touches, func(a, b schema.Touch) int {
		if c := strings.Compare(a.Kind, b.Kind); c != 0 {
			return c
		}
		return strings.Compare(a.Value, b.Value)
	})
	touches = slices.Compact(touches)
	if len(touches) > maxTouches {
		touches = touches[:maxTouches]
	}
	return touches
}

// clientsOf is the signature ids in the sig: keys of an agent, as a sorted
// set.
func clientsOf(keys []string) []string {
	var ids []string
	for _, k := range keys {
		rest, ok := strings.CutPrefix(k, "sig:")
		if !ok {
			continue
		}
		if id, _, ok := strings.Cut(rest, "@dev_"); ok && id != "" {
			ids = append(ids, id)
		}
	}
	return sortedSet(ids)
}

// namedTouches is one touch of this kind per distinct name. Each name is checked
// alone, so one odd name never costs the others. The name of an MCP server is made to
// fit first, as the sources do that hear of servers by name. all is false when a name
// was left out, because the report cannot show it.
func namedTouches(kind string, names []string) (out []schema.Touch, all bool) {
	all = true
	for _, name := range sortedSet(names) {
		if kind == "mcp_server" {
			name = servername.Token(name)
		}
		if !schema.KeepTouch(kind, name) || servername.OnDisk(name) {
			all = false
			continue
		}
		out = append(out, schema.Touch{Kind: kind, Value: name})
	}
	return out, all
}

// scopeTouches is one touch per distinct permission. Each is checked alone, so
// the touches are never cut to the number of scopes one grant may hold.
func scopeTouches(scopes []string) []schema.Touch {
	var out []schema.Touch
	for _, s := range sortedSet(scopes) {
		if kept, _ := schema.ValidScopes([]string{s}); len(kept) == 1 {
			out = append(out, schema.Touch{Kind: "oauth_scope", Value: kept[0]})
		}
	}
	return out
}

// machineView is what the scan of this machine says about the agents of the given
// clients: the MCP servers in their config files and plugins, and what their
// settings switch off. It judges no touches and no reach. An agent also takes
// servers from places the scan does not read, such as a project folder or the
// person's account with the maker, so one with none found can still have some.
func machineView(m *endpoint.Result, clients []string) view {
	v := view{priv: settingsPriv(m.Setups, clients)}
	var names []string
	// A client has one record per machine, so the servers of every home on
	// the machine join that record.
	for _, u := range m.MCP {
		if slices.Contains(clients, u.Client) {
			v.reach = risk.Found
			names = append(names, u.Server.Name)
		}
	}
	v.touches, _ = namedTouches("mcp_server", names)
	return v
}

// appsOf are the apps people sign in to that the scan of this machine found: one entry
// for each, with the servers of every home. The scan reports them as leads, which join no
// record, so an app is among the agents of the report only when another source lists it.
func appsOf(m *endpoint.Result, agents []schema.Agent) []report.PageApp {
	if m == nil {
		return nil
	}
	var out []report.PageApp
	seen := map[string]bool{}
	for _, f := range m.Findings {
		p := f.Product
		if p == nil || p.Kind != schema.KindLead || seen[p.ID] {
			continue
		}
		seen[p.ID] = true
		app := report.PageApp{Name: p.Name}
		for _, t := range machineView(m, []string{p.ID}).touches {
			app.Servers = append(app.Servers, t.Value)
		}
		app.Listed = slices.ContainsFunc(agents, func(a schema.Agent) bool {
			return slices.Contains(a.Fingerprints, "process:"+p.ID) && slices.Contains(a.Devices, m.Machine.Name)
		})
		out = append(out, app)
	}
	slices.SortFunc(out, func(a, b report.PageApp) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// appsElsewhere are the apps people sign in to that a source saw on machines whose person
// it does not know: one entry for each app and source, with the machines counted, the most
// first. The machines on which the report lists the app as an agent, because another source
// does, are an entry of their own. aliases are the other names of an agent's machines.
func appsElsewhere(passes []connector.Result, b *signatures.Bundle, agents []schema.Agent, aliases map[string][]string) []report.PageApp {
	var out []report.PageApp
	for _, pass := range passes {
		if pass.Output == nil {
			continue
		}
		on := map[string]map[string]int{} // how many machines have a name, by product
		for _, app := range pass.Output.Apps {
			if on[app.Product] == nil {
				on[app.Product] = map[string]int{}
			}
			on[app.Product][app.Device]++
		}
		for id, machines := range on {
			p, ok := b.ProductByID(id)
			if !ok {
				continue
			}
			listed := 0
			for _, a := range agents {
				if !slices.Contains(a.Fingerprints, "process:"+id) {
					continue
				}
				for _, name := range slices.Concat(a.Devices, aliases[a.ID]) {
					if machines[name] == 1 { // of two with one name, nobody knows which it is
						delete(machines, name)
						listed++
					}
				}
			}
			rest := 0
			for _, n := range machines {
				rest += n
			}
			if rest > 0 {
				out = append(out, report.PageApp{Name: p.Name, Source: pass.ID, Machines: rest})
			}
			if listed > 0 {
				out = append(out, report.PageApp{Name: p.Name, Source: pass.ID, Machines: listed, Listed: true})
			}
		}
	}
	slices.SortFunc(out, func(a, b report.PageApp) int {
		return cmp.Or(strings.Compare(a.Source, b.Source), cmp.Compare(b.Machines, a.Machines), strings.Compare(a.Name, b.Name), listedLast(a, b))
	})
	return out
}

// listedLast puts an app that the report lists after the same app where it does not.
func listedLast(a, b report.PageApp) int {
	switch {
	case a.Listed == b.Listed:
		return 0
	case a.Listed:
		return 1
	}
	return -1
}

// settingsPriv judges privileged access from the settings of the given
// clients as the client applies them. A plain install is not privileged, but
// a client whose managed settings were not all read, or whose approvals a
// person can set where the scan saw nothing, is not checked unless its settings
// show a flag.
func settingsPriv(setups []endpoint.Setup, clients []string) risk.Check {
	seen, allRead := false, true
	for _, s := range setups {
		if !slices.Contains(clients, s.Client) {
			continue
		}
		seen = true
		if c := s.Claude; c != nil && (c.ShellAny || c.ApprovalsOff) {
			return risk.Found
		}
		if c := s.Codex; c != nil && (c.ApprovalsOff || c.SandboxOff) {
			return risk.Found
		}
		if len(s.Flags) > 0 {
			return risk.Found
		}
		if !s.ManagedRead || s.Unseen {
			allRead = false
		}
	}
	if seen && allRead {
		return risk.NoneFound
	}
	return risk.NotChecked
}

// codeView is what the Analyzer or a workflow file says about agents in code. What it
// found is found, whatever else it could not read. An agent whose code does not show all
// it is given is not judged, and an agent a workflow starts is one: the write permissions
// of its job are touches and privileged access, but a file that gives none does not say
// the agent has none. Neither is one judged with a tool or a server whose name the report
// cannot show.
func codeView(agents []code.Agent) view {
	v := view{judged: true, priv: risk.NoneFound}
	var tools, servers, writes []string
	found := false
	for _, a := range agents {
		tools = append(tools, a.Tools...)
		tools = append(tools, a.HostedTools...)
		servers = append(servers, a.MCPServers...)
		if len(a.MCPServers) > 0 {
			found = true
		}
		if a.Workflow != nil {
			writes = append(writes, a.Workflow.Writes...)
		}
		v.judged = v.judged && a.AllRead
		switch {
		case a.Privileged:
			v.priv = risk.Found
		case !a.AllRead && v.priv == risk.NoneFound:
			v.priv = risk.NotChecked
		}
	}
	toolTouches, allTools := namedTouches("tool", tools)
	serverTouches, allServers := namedTouches("mcp_server", servers)
	v.touches = slices.Concat(toolTouches, serverTouches, scopeTouches(writes))
	v.judged = v.judged && allTools && allServers
	switch {
	case found:
		v.reach = risk.Found
	case v.judged:
		v.reach = risk.NoneFound
	}
	return v
}

// grantView is what the OAuth grants among an agent's observations say. It
// returns false when there is no grant and the source was not judged, so the
// agent gets no view from grants.
func grantView(members []int, observations []schema.Observation, judged bool) (view, bool) {
	var scopes []string
	grant, empty := false, false
	for _, m := range members {
		ev := observations[m].Evidence
		if ev["kind"] != "oauth_grant" {
			continue
		}
		grant = true
		own := stringsOf(ev["scopes"])
		if len(own) == 0 {
			empty = true
		}
		scopes = append(scopes, own...)
	}
	if !grant && !judged {
		return view{}, false
	}
	// A grant's scopes are touches even when its source did not read the
	// agent in full, but only a source that did can say there is nothing more.
	v := view{judged: judged, reach: risk.NoneFound}
	if grant {
		v.reach = risk.Found
		v.touches = scopeTouches(scopes)
	}
	// Any write or admin scope is found, read in full or not. None found needs
	// a source that read the agent in full, a scope list on every grant, and
	// only scopes known to read: a scope this build does not know may write.
	known := !empty
	for _, s := range scopes {
		if risk.PrivilegedScope(s) {
			v.priv = risk.Found
			break
		}
		if !risk.ReadScope(s) {
			known = false
		}
	}
	if v.priv != risk.Found && judged && known {
		v.priv = risk.NoneFound
	}
	return v, true
}

// stringsOf reads an evidence list, which is []string as a source writes it
// and []any once it is read back.
func stringsOf(v any) []string {
	switch l := v.(type) {
	case []string:
		return l
	case []any:
		var out []string
		for _, x := range l {
			if s, ok := x.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

// platformSources are the builder platforms whose records say what an agent is
// built to use. Other sources write platform records that list no tools, except
// for an AgentCore gateway, which isGateway tells.
var platformSources = []string{"agentforce", "copilot-studio", "n8n"}

// isGateway reports whether a platform record is an AgentCore gateway: its key
// holds the ARN of one. An AgentCore runtime's record is not enough, since what
// its code calls is not in the control plane.
func isGateway(source, fingerprint string) bool {
	arn, ok := strings.CutPrefix(fingerprint, "platform:"+source+":")
	return ok && strings.Contains(arn, ":"+source+":") && strings.Contains(arn, ":gateway/")
}

// platformViews is one view for each platform record among an agent's
// observations.
func platformViews(members []int, observations []schema.Observation, from []Source, read map[string][]string) []view {
	var views []view
	for _, m := range members {
		obs, source := observations[m], from[m].ID
		if obs.Evidence["kind"] != "platform_record" || !slices.Contains(platformSources, source) && !isGateway(source, obs.Fingerprint) {
			continue
		}
		views = append(views, platformView(source, obs.Evidence, slices.Contains(read[source], schema.RoleAccess)))
	}
	return views
}

// gatewayViews is one view for each record a gateway gave of an agent. What a
// gateway lists is found, and nothing is judged: an agent can hold another key
// or reach a server without the gateway, so what it does not list is not known.
func gatewayViews(members []int, observations []schema.Observation, from []Source, gateways map[string]bool) []view {
	var views []view
	for _, m := range members {
		if gatewayRecord(observations[m], from[m], gateways) {
			views = append(views, platformView(from[m].ID, observations[m].Evidence, false))
		}
	}
	return views
}

// gatewayRecord reports whether an observation is a gateway's record of an agent.
func gatewayRecord(obs schema.Observation, from Source, gateways map[string]bool) bool {
	return gateways[from.ID] && obs.Kind == schema.KindAgent && obs.Evidence["kind"] == "platform_record"
}

// callsThrough reports whether a gateway's record shows that the agent's own calls
// go through the gateway: it is an MCP server the gateway offers, or there is
// something it may use there. A gateway also lists agents that it only calls, and it
// holds nothing that those do.
func callsThrough(obs schema.Observation) bool {
	return obs.AgentType == "mcp_server" || len(stringsOf(obs.Evidence["connectors"])) > 0 || len(stringsOf(obs.Evidence["tools"])) > 0
}

// platformView is what one platform record says. What it lists is found, read
// in full or not. Touches are judged when the source was read in full and the
// record hides nothing: no entry that no touch can name, and no part of the
// agent that the source leaves out. Reach reads none found only when, on top of
// that, the record lists nothing but models: a platform names a tool, not
// everything the tool calls. Privileged access is never judged, since the kind
// of a credential does not say what it may do.
func platformView(source string, evidence schema.Evidence, full bool) view {
	tools, connections := stringsOf(evidence["tools"]), stringsOf(evidence["connectors"])
	// Copilot Studio's topics, which can call connectors, are not read.
	named := source != "copilot-studio" && len(stringsOf(evidence["knowledge"])) == 0
	onlyModels := len(tools) == 0
	var v view
	add := func(t schema.Touch) {
		if !schema.KeepTouch(t.Kind, t.Value) {
			named = false
			return
		}
		v.touches = append(v.touches, t)
	}
	for _, name := range tools {
		add(schema.Touch{Kind: "tool", Value: name})
	}
	for _, c := range connections {
		if strings.HasPrefix(c, "model:") {
			continue
		}
		onlyModels = false
		t := connectionTouch(source, c)
		if t.Kind == "mcp_server" || t.Kind == "cloud_resource" {
			v.reach = risk.Found
		}
		add(t)
	}
	v.judged = full && named
	if v.judged && onlyModels {
		v.reach = risk.NoneFound
	}
	return v
}

// traceSources are the sources whose records say what an agent was seen using. The
// second also reads the log records that coding agents send about themselves.
var traceSources = []string{"jaeger", "opentelemetry", "tempo"}

func readsTraces(source string) bool { return slices.Contains(traceSources, source) }

// addTraces adds what an agent's traces show to v, what the other sources say of
// it: each tool and MCP server it was seen using. Traces hold only what ran while
// they were recorded, so they judge nothing. What another source read in full, or
// did not find, stays as it says, except that a server that was seen is reach.
// The models and data sources in a trace's record are not touches, as for the
// platforms. A server that another record names as people do has that name.
//
// The log records of a coding agent are read the same way. A session of it that ran
// without asking, or outside of its sandbox, is privileged access, as the settings
// of a machine that turn them off are. One that asked says nothing of the others.
func addTraces(v view, members []int, observations []schema.Observation, from []Source) view {
	add := func(kind, name string) {
		if schema.KeepTouch(kind, name) {
			v.touches = append(v.touches, schema.Touch{Kind: kind, Value: name})
		}
	}
	var servers [][]string // those of each record
	for _, m := range members {
		if !readsTraces(from[m].ID) {
			continue
		}
		var own []string
		for _, name := range stringsOf(observations[m].Evidence["tools"]) {
			add("tool", name)
		}
		for _, c := range stringsOf(observations[m].Evidence["connectors"]) {
			if server, ok := strings.CutPrefix(c, "mcp:"); ok {
				v.reach = risk.Found
				own = append(own, server)
			}
		}
		servers = append(servers, own)
		flags := attrSet(observations[m].Attributes, "flags")
		if slices.Contains(flags, "approvals_off") || slices.Contains(flags, "sandbox_off") {
			v.priv = risk.Found
		}
	}
	given := slices.Concat(servers...)
	for _, t := range v.touches {
		if t.Kind == "mcp_server" {
			given = append(given, t.Value)
		}
	}
	given = sortedSet(given)
	for _, own := range servers {
		for _, name := range servername.Without(own, given) {
			add("mcp_server", name)
		}
	}
	v.touches = touchSet(v.touches)
	return v
}

// usageSource is the source that lists the AI apps people use, and the MCP
// servers set up in each.
const usageSource = "onepassword"

// addServers adds the MCP servers 1Password found set up in an agent to v, what
// the other sources say of it. 1Password reads neither an agent's tools nor what a
// person granted it, so it judges nothing. What another source read in full, or
// did not find, stays as it says, except that a server that was found is reach.
func addServers(v view, members []int, observations []schema.Observation, from []Source) view {
	for _, m := range members {
		if from[m].ID != usageSource {
			continue
		}
		for _, c := range stringsOf(observations[m].Evidence["connectors"]) {
			if server, ok := strings.CutPrefix(c, "mcp:"); ok && schema.KeepTouch("mcp_server", server) {
				v.reach = risk.Found
				v.touches = append(v.touches, schema.Touch{Kind: "mcp_server", Value: server})
			}
		}
	}
	v.touches = touchSet(v.touches)
	return v
}

// connectionTouch is the touch of one connection of a platform record. Its kind
// is empty when the entry names no kind of touch: another agent, a registration
// or only the kind of a target. Its value is empty when the entry has no name.
//
// A Copilot Studio connector is a cloud service the agent acts on through a
// stored connection, so it is a cloud resource. A cloud resource keeps its whole
// entry, whose prefix says which kind it is.
func connectionTouch(source, connection string) schema.Touch {
	if source == "copilot-studio" {
		return schema.Touch{Kind: "cloud_resource", Value: connection}
	}
	prefix, name, _ := strings.Cut(connection, ":")
	switch prefix {
	case "mcp":
		if source == "agentforce" {
			// An action names a server and its tool: zendesk_mcp.create_ticket.
			name, _, _ = strings.Cut(name, ".")
		}
		return schema.Touch{Kind: "mcp_server", Value: name}
	case "http":
		return schema.Touch{Kind: "host", Value: name}
	case "credential", "named-credential":
		return schema.Touch{Kind: "credential", Value: name}
	case "lambda", "agentcore-runtime", "api-gateway":
		return schema.Touch{Kind: "cloud_resource", Value: connection}
	}
	return schema.Touch{}
}

// grantSourceRead reports whether a source that lists grants read this
// personal agent in full: one of its members came from a source whose sources
// entry claims the access role. The machine scan, the code scan and 1Password
// claim it for what an agent is set up with, and read no grants.
func grantSourceRead(rec correlate.Record, from []Source, read map[string][]string) bool {
	for _, m := range rec.Members {
		id := from[m].ID
		if id == "endpoint" || id == code.ConnectorID || id == usageSource {
			continue
		}
		if slices.Contains(read[id], schema.RoleAccess) {
			return true
		}
	}
	return false
}
