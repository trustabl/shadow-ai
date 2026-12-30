package opentelemetry

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connectors/internal/devicekit"
	"github.com/trustabl/shadow-ai/connectors/internal/traces"
	"github.com/trustabl/shadow-ai/internal/servername"
	"github.com/trustabl/shadow-ai/schema"
	"github.com/trustabl/shadow-ai/signatures"
)

// whose tells apart what is reported on its own: one coding agent, as one person
// uses it, on one machine when its records give one.
type whose struct {
	product *signatures.Product
	person  string
	machine string // the machine's key
	// session is set only while no record of it names somebody: an older one still can.
	session sessionID
}

// runner is who runs a session, and on which machine: own is the address in one of
// its records, and given the one a company put on the whole program, which counts when
// there is no other.
type runner struct{ own, given, machine string }

// nameSet holds each name once.
type nameSet map[string]bool

func (s *nameSet) add(name string) {
	if *s == nil {
		*s = nameSet{}
	}
	(*s)[name] = true
}

// use is what all the records and the traces of one of them say.
type use struct {
	seen    nanos  // the newest of them
	logged  bool   // there is a log record among them
	host    string // the machine's name, as the record at hostAt gives it
	hostAt  nanos
	servers nameSet // the MCP servers in its log records
	// tools and connectors are what it used by its traces, as a report has them.
	tools, connectors nameSet
	// named and unnamed are the last time it had an MCP server with a name, and one
	// whose name was left out.
	named, unnamed nanos
	// approvalsOff and sandboxOff are the last time each was off, or 0.
	approvalsOff, sandboxOff nanos
	// refused is true when a server is left out: the report does not take its name, or
	// there are too many.
	refused bool
	// namesOne is true when an agent that a company built names a person.
	namesOne bool
}

func (u *use) addHost(name string, at nanos) {
	if name != "" && (at > u.hostAt || at == u.hostAt && name > u.host) {
		u.host, u.hostAt = name, at
	}
}

// add takes in what another use says.
func (u *use) add(o *use) {
	u.seen, u.logged = max(u.seen, o.seen), u.logged || o.logged
	u.addHost(o.host, o.hostAt)
	for name := range o.servers {
		u.servers.add(name)
	}
	u.named, u.unnamed = max(u.named, o.named), max(u.unnamed, o.unnamed)
	u.approvalsOff, u.sandboxOff = max(u.approvalsOff, o.approvalsOff), max(u.sandboxOff, o.sandboxOff)
	u.refused = u.refused || o.refused
}

// addTraces takes in what the spans of one session say.
func (u *use) addTraces(s traces.Session) {
	u.seen = max(u.seen, nanos(s.Seen))
	for _, name := range s.Tools {
		u.tools.add(name)
	}
	for _, name := range s.Connectors {
		u.connectors.add(name)
	}
}

// people are who uses the coding agents whose log records were read, and how. A file
// can hold millions of records, so none is kept: only one use for each person and
// machine, and the sessions, which count once however many records they have.
type people struct {
	limits  limits
	records int
	uses    map[whose]*use
	// sessions has every session, with who runs it as far as its records were read.
	sessions map[sessionID]runner
	// agents are what the agents say that companies built with a coding agent, and order
	// has each in the order they were met. built counts their log records.
	agents map[traces.Program]*use
	order  []traces.Program
	built  int
	// names has each server's name once. entries counts everything else that is kept.
	names   map[string]string
	entries int
}

func newPeople(l limits) *people {
	return &people{limits: l, uses: map[whose]*use{}, sessions: map[sessionID]runner{}, agents: map[traces.Program]*use{}, names: map[string]string{}}
}

// add takes in the records of one line of a file that was written last at written,
// the newest line first. It returns false when no more fit.
func (p *people) add(records []logRecord, written time.Time) bool {
	for _, r := range slices.Backward(records) {
		if !p.one(r, nanos(written.UnixNano())) {
			return false
		}
	}
	return true
}

func (p *people) one(r logRecord, written nanos) bool {
	u := p.useOf(r)
	if u == nil {
		return false
	}

	// A record with no time is no newer than its file.
	at := r.at
	if at == 0 {
		at = max(1, written)
	}
	u.seen = max(u.seen, at)
	u.addHost(r.host, at)
	if r.unnamed {
		u.unnamed = max(u.unnamed, at)
	}
	if r.approvalsOff {
		u.approvalsOff = max(u.approvalsOff, at)
	}
	if r.sandboxOff {
		u.sandboxOff = max(u.sandboxOff, at)
	}
	u.refused = u.refused || r.more
	for _, name := range r.servers {
		u.named = max(u.named, at)
		if !p.server(u, name) {
			return false
		}
	}
	return true
}

// useOf is where what a record says is kept, or nil when no more fit.
func (p *people) useOf(r logRecord) *use {
	if r.agent != nil {
		u := p.agents[*r.agent]
		if u == nil {
			if len(p.agents) >= p.limits.sayings || !p.room() {
				return nil
			}
			u = &use{}
			p.agents[*r.agent], p.order = u, append(p.order, *r.agent)
		}
		p.built++
		u.namesOne = u.namesOne || r.namesOne
		return u
	}

	if r.session == (sessionID{}) {
		r.person = cmp.Or(r.person, r.given) // no other record can say more
	} else {
		by, met := p.sessions[r.session]
		if !met && !p.room() {
			return nil
		}
		by = runner{own: cmp.Or(by.own, r.person), given: cmp.Or(by.given, r.given), machine: cmp.Or(by.machine, r.machine)}
		p.sessions[r.session] = by
		r.person = cmp.Or(r.person, by.own)
	}
	id := whose{product: r.product, person: r.person, machine: r.machine}
	if id.person == "" {
		id.session = r.session
	}
	u := p.uses[id]
	if u == nil {
		if !p.room() {
			return nil
		}
		u = &use{logged: true}
		p.uses[id] = u
	}
	p.records++
	return u
}

func (p *people) room() bool {
	if p.entries >= p.limits.spans {
		return false
	}
	p.entries++
	return true
}

// server notes an MCP server by its name. A name that is left out costs no more than
// that name: who uses the program is read on.
func (p *people) server(u *use, name string) bool {
	token := ""
	if len(name) <= maxLogText {
		token = servername.Token(name)
	}
	if u.servers[token] {
		return true
	}
	kept, known := p.names[token]
	if token == "" || len(u.servers) >= maxNames || !known && len(p.names) >= p.limits.sayings {
		u.refused = true
		return true
	}
	if !p.room() {
		return false
	}
	if !known {
		// The text it was cut from can be far longer.
		kept = strings.Clone(token)
		p.names[kept] = kept
	}
	u.servers.add(kept)
	return true
}

// addAgents gives the agents that companies built to the traces, where the same ones can
// be.
func (p *people) addAgents(to *traces.Spans) {
	for _, agent := range p.order {
		u := p.agents[agent]
		to.AddRun(agent, int64(u.seen), slices.Sorted(maps.Keys(u.servers)))
	}
}

// What a person can do about two of the gaps.
const (
	noteServerNames = "a coding agent leaves out the names of its MCP servers. Claude Code sends them with OTEL_LOG_TOOL_DETAILS=1, which also sends commands and tool inputs to the Collector."
	notePeople      = "some log records of coding agents do not say who uses them. Add enduser.id with the person's address to the resource attributes of each person's program, such as in OTEL_RESOURCE_ATTRIBUTES."
)

// report puts the coding agents into out, each with who uses it, and what is not known
// of them. traced are the sessions that are in the traces. With no coding agent in
// either it adds nothing.
func (p *people) report(out *connector.Output, traced []traces.Session, now time.Time) {
	out.Read += p.built
	if p.built > 0 {
		out.Counts = append(out.Counts, connector.Count{What: "log records of agents built with a coding agent", N: p.built})
	}
	for _, u := range p.agents {
		noServerNames(out, u)
		if u.refused {
			out.AddGap(connector.GapValuesLeftOut, connector.CodeValuesLeftOut)
		}
		if u.namesOne {
			out.AddGap(GapPeopleNotListed, connector.CodeNotVisible)
		}
	}
	if p.records == 0 && len(traced) == 0 {
		return
	}
	out.Read += p.records
	if p.records > 0 {
		out.Counts = append(out.Counts, connector.Count{What: "log records of coding agents", N: p.records})
	}

	uses, sessions := map[whose]*use{}, len(p.sessions)
	of := func(id whose) *use {
		if uses[id] == nil {
			uses[id] = &use{}
		}
		return uses[id]
	}
	for id, u := range p.uses {
		if id.person == "" {
			by := p.sessions[id.session]
			id.person, id.session = cmp.Or(by.own, by.given), sessionID{}
		}
		of(id).add(u)
	}
	for _, s := range traced {
		by, met := p.sessions[s.ID]
		if !met && s.ID != (sessionID{}) {
			sessions++
		}
		of(whose{product: s.Program, person: cmp.Or(by.own, by.given), machine: by.machine}).addTraces(s)
	}
	out.Counts = append(out.Counts, connector.Count{What: "sessions of coding agents", N: sessions})

	ids := slices.SortedFunc(maps.Keys(uses), func(a, b whose) int {
		return cmp.Or(cmp.Compare(uses[b].seen, uses[a].seen), cmp.Compare(a.product.ID, b.product.ID),
			cmp.Compare(a.person, b.person), cmp.Compare(a.machine, b.machine))
	})
	if len(ids) > p.limits.agents {
		ids = ids[:p.limits.agents]
		out.AddGap(GapAgentsLeftOut, connector.CodeLimitReached)
	}

	out.AddGap(GapAgentParts, connector.CodeNotVisible)
	for _, id := range ids {
		u := uses[id]
		switch {
		case id.person != "":
		case !u.logged:
			out.AddGap(GapWithoutPerson, connector.CodeNotVisible)
		case !slices.Contains(out.Notes, notePeople):
			out.AddGap(GapPeopleNotNamed, connector.CodeNotVisible)
			out.Notes = append(out.Notes, notePeople)
		}
		if id.machine == "" {
			out.AddGap(GapWithoutMachine, connector.CodeNotVisible)
		}
		noServerNames(out, u)
		observed, leftOut := observe(id, u, now)
		out.Observations = append(out.Observations, observed...)
		if leftOut {
			out.AddGap(connector.GapValuesLeftOut, connector.CodeValuesLeftOut)
		}
	}
}

// noServerNames says so when the newest MCP server in some log records has no name.
func noServerNames(out *connector.Output, u *use) {
	if u.unnamed > u.named && !slices.Contains(out.Notes, noteServerNames) {
		out.AddGap(GapServerNamesOff, connector.CodeNotVisible)
		out.Notes = append(out.Notes, noteServerNames)
	}
}

// observe is one coding agent and, for each safety that was off, the settings its
// sessions ran with. leftOut is true when a value is missing in them.
//
// With a machine's key it is the program that a scan of that machine finds, and the
// person only the one who is signed in there. With none it is the person's own use of
// it. A machine's name alone is not told, because it would make two machines of one
// name one machine.
func observe(id whose, u *use, now time.Time) (out []schema.Observation, leftOut bool) {
	leftOut = u.refused
	when := func(at nanos) string {
		seen := time.Unix(0, int64(at))
		switch {
		case at < earliest:
			seen, leftOut = now, true
		case seen.After(now):
			seen = now
		}
		return seen.UTC().Format("2006-01-02T15:04:05Z")
	}
	agent := id.product.ID
	if id.machine != "" {
		agent += "/machine/" + shortHash(id.machine)
	}
	switch {
	case id.person != "":
		agent += "/person/" + shortHash(id.person)
	case id.machine == "":
		agent += "/no-person"
	}
	record := func() schema.Evidence {
		return schema.Evidence{"kind": "platform_record", "platform": ID, "agent_id": agent}
	}

	fingerprint, source, evidence := "platform:"+ID+":"+agent, "service:"+id.product.ID, record()
	keys := []string{fingerprint}
	switch {
	case id.machine != "":
		// The fingerprint every source gives the program on a machine.
		fingerprint, keys = "process:"+id.product.ID, []string{id.machine}
		if u.host != "" {
			source, keys = "device:"+u.host, devicekit.Keys(id.machine, "device-name:"+u.host)
		}
	case id.person != "":
		evidence["person_roles"] = []string{"device-owner"}
	}
	var connectors, called []string // called are the servers that its traces name
	for name := range u.connectors {
		if server, ok := strings.CutPrefix(name, "mcp:"); ok {
			called = append(called, server)
		} else {
			connectors = append(connectors, name)
		}
	}
	logged := slices.Collect(maps.Keys(u.servers))
	for _, name := range append(servername.Without(called, logged), logged...) {
		connectors = append(connectors, "mcp:"+name)
	}
	for field, names := range map[string][]string{"tools": slices.Collect(maps.Keys(u.tools)), "connectors": connectors} {
		kept, over := schema.KeepEvidenceValues("platform_record", field, names)
		if len(kept) > 0 {
			evidence[field] = kept
		}
		leftOut = leftOut || over > 0
	}

	out = append(out, schema.Observation{
		Kind: schema.KindAgent, Role: schema.RoleFound, Source: source, ObservedAt: when(u.seen),
		Layer: id.product.Layer, AgentType: id.product.AgentType, Name: id.product.Name,
		Fingerprint: fingerprint, Confidence: id.product.Confidence, Evidence: evidence, Person: id.person, Keys: keys,
	})
	for _, off := range []struct {
		flag string
		at   nanos
	}{{"approvals_off", u.approvalsOff}, {"sandbox_off", u.sandboxOff}} {
		if off.at == 0 {
			continue
		}
		out = append(out, schema.Observation{
			Kind: schema.KindPart, Role: schema.RoleFound, Source: source, ObservedAt: when(off.at),
			Confidence: id.product.Confidence, Evidence: record(), Keys: slices.Clone(keys),
			Attributes: schema.Attributes{"part_type": "settings", "client": id.product.ID, "scope": "user", "name": partSessions, "flags": []string{off.flag}},
		})
	}
	return out, leftOut
}

// partSessions is the name of the settings that sessions ran with. The page knows by
// it that they are no file on a machine.
const partSessions = "sessions"

// shortHash stands for a person or a machine in an id.
func shortHash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:8])
}
