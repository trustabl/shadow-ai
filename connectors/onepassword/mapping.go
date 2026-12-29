package onepassword

import (
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connectors/internal/devicekit"
	"github.com/trustabl/shadow-ai/connectors/internal/idkit"
	"github.com/trustabl/shadow-ai/schema"
	"github.com/trustabl/shadow-ai/signatures"
)

const (
	// statusIgnored marks an app the company left out of AI Insights.
	statusIgnored = "ignored"
	// roleDeviceOwner is what 1Password knows a person by: the machine
	// registered to them.
	roleDeviceOwner = "device-owner"
	// machineConfidence is how sure a device record makes a machine.
	machineConfidence = 90
)

// marks are the marks a company gives an app, the one that asks for the most
// attention last.
var marks = []string{statusIgnored, "accepted", "discovered", "rejected"}

// place is a machine that MCP connections name.
type place struct {
	record machine
	name   string   // blank when the machine cannot be named
	key    string   // the key only 1Password knows it by
	keys   []string // all of its keys
	owner  ident    // who it is registered to, or blank
}

// sighting is an app, or a tool found inside one, on a machine, in a person's
// use, or in use by no one 1Password names.
type sighting struct {
	id      string // names it among 1Password's records
	is      target
	status  string // the company's mark on the app
	on      *place // nil when no machine is named
	by      ident  // the person, or blank
	servers map[string]bool
	ways    map[string]bool
	times   []string
}

// writer turns what a pass read into observations.
type writer struct {
	p       *pass
	acc     *account
	bundle  *signatures.Bundle
	match   *matcher
	apps    map[ident]app
	places  map[ident]*place
	found   map[string]*sighting
	covered map[string]bool // what a person has on a machine of theirs, by both ids
	placed  map[ident]bool  // the apps a person or a machine is known for
}

// write adds the observations of a pass to its output.
func (p *pass) write(acc *account, b *signatures.Bundle) {
	w := &writer{
		p: p, acc: acc, bundle: b, match: newMatcher(b),
		apps: map[ident]app{}, places: map[ident]*place{}, found: map[string]*sighting{},
		covered: map[string]bool{}, placed: map[ident]bool{},
	}
	for _, a := range acc.apps {
		w.apps[a.Slug] = a
	}
	for _, c := range acc.connections {
		w.connection(c)
	}
	for _, a := range acc.apps {
		for _, u := range acc.usages[a.Slug] {
			w.usage(a, u)
		}
	}
	for _, a := range acc.apps {
		w.unplaced(a)
	}
	w.emit()
}

// connection adds an MCP server to the app that connects to it, on the machine
// it is set up on.
func (w *writer) connection(c connection) {
	a, ok := w.apps[c.AppSlug]
	if !ok {
		a = app{Slug: c.AppSlug, Name: c.AppName, Status: c.AppStatus}
	}
	w.placed[a.Slug] = true
	at := w.place(c)
	way := wayOf(c.Surface)
	var s *sighting
	if way == byBrowser {
		// A website is no install: its servers are the person's.
		s = w.sight(a, w.match.visited(a.Name), nil, at.owner)
	} else {
		t := w.match.installed(a.Name, c.Surface, "")
		s = w.sight(a, t, at, at.owner)
		if at.owner != "" {
			w.covered[string(at.owner)+"\n"+stem(a, t)] = true
		}
	}
	s.servers[c.Server] = true
	s.saw(way, c.LastDetected)
}

// place is the machine of a connection.
func (w *writer) place(c connection) *place {
	id := c.Device.ID
	if at := w.places[id]; at != nil {
		return at
	}
	at := &place{record: w.acc.machines[id], owner: c.Person.ID, key: "device-mdm:" + ID + ":" + opaque(string(id))}
	at.record.ID = id
	if at.record.Owner.ID != "" {
		at.owner = at.record.Owner.ID
	}
	nameKey := ""
	if name, ok := devicekit.Name(at.record.Name); ok {
		at.name, nameKey = name, "device-name:"+name
	}
	at.keys = devicekit.Keys(nameKey, at.key,
		devicekit.SerialKey(w.bundle, at.record.Serial), devicekit.UUIDKey(w.bundle, at.record.UUID))
	w.places[id] = at
	return at
}

// usage adds one person's use of an app: the app itself, and each tool the
// person used it through that is a program of its own. No machine is named. A
// tool the person already has on a machine of theirs is left out, so one use is
// not two records.
func (w *writer) usage(a app, u usage) {
	w.placed[a.Slug] = true
	who := u.Person.ID
	var programs []surface
	site := false
	for _, s := range u.Surfaces {
		if s.Type == byBrowser {
			site = true
		} else {
			programs = append(programs, s)
		}
	}
	// Only the ten surfaces used most are listed, so the counts have the last
	// word. Use that nothing tells the way of is still use.
	site = site || some(u.Visits)
	if len(programs) == 0 && (some(u.Outside) || !site) {
		programs = append(programs, surface{})
	}
	if site {
		w.sight(a, w.match.visited(a.Name), nil, who).saw(byBrowser, u.LastUsed)
	}
	for _, s := range programs {
		t := w.match.installed(a.Name, s.Name, s.Type)
		if w.covered[string(who)+"\n"+stem(a, t)] && (t.tool || !site) {
			continue
		}
		if !t.tool {
			t = w.match.visited(a.Name)
		}
		w.sight(a, t, nil, who).saw(s.Type, u.LastUsed)
	}
}

// unplaced adds an app in use that no person and no machine is known for, so it
// is still listed: as the use of no one named, from the app's own counts.
func (w *writer) unplaced(a app) {
	if w.placed[a.Slug] || none(a.People) && none(a.Uses) {
		return
	}
	w.usage(a, usage{Visits: a.Visits, Outside: a.Outside, LastUsed: a.LastUsed})
}

// stem names an app, or a tool found inside one. A tool the bundle knows is
// named by its product, so it is one tool whichever app it was found in.
func stem(a app, t target) string {
	switch {
	case !t.tool:
		return "app/" + opaque(string(a.Slug))
	case t.signature != "":
		return "tool/" + t.signature
	}
	return "tool/" + opaque(string(a.Slug))
}

// sight is the sighting of a target in one place, made when it is new.
func (w *writer) sight(a app, t target, on *place, by ident) *sighting {
	id := stem(a, t)
	switch {
	case on != nil:
		id += "/device/" + opaque(string(on.record.ID))
	case by != "":
		id += "/person/" + opaque(string(by))
	}
	s := w.found[id]
	if s == nil {
		s = &sighting{id: id, status: a.Status, on: on, by: by, servers: map[string]bool{}, ways: map[string]bool{}}
		w.found[id] = s
	}
	// Two apps can hold one tool, such as Claude and Claude Code. The mark that
	// asks for the most attention is the one to show.
	if slices.Index(marks, a.Status) > slices.Index(marks, s.status) {
		s.status = a.Status
	}
	// The desktop app of an agent says more than the agent alone.
	if s.is.name == "" || s.is.signature == "" && t.signature != "" {
		t.name = schema.NameOr("AI app", t.name, opaque(string(a.Slug)))
		s.is = t
	}
	return s
}

// saw adds a way of use and when it was seen.
func (s *sighting) saw(way, at string) {
	if slug := surfaceSlug(way); slug != "" {
		s.ways[slug] = true
	}
	s.times = append(s.times, at)
}

// address is a person's address in the form the report takes, or blank.
func (w *writer) address(who ident) string {
	v := strings.ToLower(strings.TrimSpace(w.acc.people[who].Email))
	if who == "" || !schema.ValidAddress(v) {
		return ""
	}
	return v
}

// emit writes the machines, then the agents, then the people.
func (w *writer) emit() {
	out, now := w.p.out, w.p.in.Now
	order := slices.Sorted(maps.Keys(w.found))
	listed := map[*place]bool{}
	for _, id := range order {
		if at := w.found[id].on; at != nil && at.name != "" && !listed[at] {
			listed[at] = true
			out.Observations = append(out.Observations, w.machine(at, now))
		}
	}
	leftOut := 0
	seen := map[string][]string{} // when each person was seen, by address
	ids := map[string]ident{}
	for _, id := range order {
		s := w.found[id]
		obs, left := w.agent(s, now)
		out.Observations = append(out.Observations, obs)
		leftOut += left
		if obs.Person != "" {
			seen[obs.Person] = append(seen[obs.Person], obs.ObservedAt)
			if known, ok := ids[obs.Person]; !ok || s.by < known {
				ids[obs.Person] = s.by
			}
			continue
		}
		// An owner who has no address, and use 1Password ties to no one, are not
		// read. A machine registered to no one has no owner.
		switch {
		case s.on == nil:
			out.OwnerNotRead = append(out.OwnerNotRead, obs.Fingerprint)
		case s.by != "":
			out.OwnerNotRead = append(out.OwnerNotRead, s.on.key)
		}
	}
	slices.Sort(out.OwnerNotRead)
	out.OwnerNotRead = slices.Compact(out.OwnerNotRead)
	for _, address := range slices.Sorted(maps.Keys(seen)) {
		out.Observations = append(out.Observations, principal(address, ids[address], slices.Max(seen[address])))
	}
	if leftOut > 0 {
		idkit.Gap(out, w.p.in.Log, connector.GapValuesLeftOut, connector.CodeValuesLeftOut,
			"Some MCP servers have a name the report does not take, so they are left out.")
	}
}

// machine is the observation of a machine.
func (w *writer) machine(at *place, now time.Time) schema.Observation {
	attrs := schema.Attributes{"device": at.name, "managed_by": ID}
	if os := osOf(at.record.Type); os != "" {
		attrs["os"] = os
	}
	if v := devicekit.OSVersion(at.record.OS); v != "" {
		attrs["os_version"] = v
	}
	if owner := w.address(at.owner); owner != "" {
		attrs["owner"] = owner
	}
	return schema.Observation{
		Kind:       schema.KindDevice,
		Role:       schema.RoleFound,
		Source:     "device:" + at.name,
		ObservedAt: devicekit.ObservedAt(now, at.record.LastSeen),
		Confidence: machineConfidence,
		Evidence:   cite("/devices", at.record.ID),
		Keys:       slices.Clone(at.keys),
		Attributes: attrs,
	}
}

// agent is the observation of a sighting, with how many of its MCP servers have
// a name the report does not take.
func (w *writer) agent(s *sighting, now time.Time) (schema.Observation, int) {
	fingerprint, source := "platform:"+ID+":"+s.id, "saas:"+ID
	keys := []string{fingerprint}
	if s.on != nil {
		keys = slices.Clone(s.on.keys)
		if s.on.name != "" {
			source = "device:" + s.on.name
			if s.is.signature != "" {
				// The fingerprint every source gives the product on a machine.
				fingerprint = "process:" + s.is.signature
			}
		}
	}
	ev := schema.Evidence{"kind": "platform_record", "platform": ID, "agent_id": s.id}
	if schema.KeepEvidenceValue("platform_record", "status", s.status) {
		ev["status"] = s.status
	}
	if len(s.ways) > 0 {
		ev["channels"] = slices.Sorted(maps.Keys(s.ways))
	}
	var servers []string
	leftOut := 0
	for name := range s.servers {
		if token := serverToken(name); token != "" {
			servers = append(servers, "mcp:"+token)
		} else {
			leftOut++
		}
	}
	kept, over := schema.KeepEvidenceValues("platform_record", "connectors", servers)
	if len(kept) > 0 {
		ev["connectors"] = kept
	}
	person := w.address(s.by)
	if person != "" {
		ev["person_roles"] = []string{roleDeviceOwner}
	}
	return schema.Observation{
		Kind:        schema.KindAgent,
		Role:        schema.RoleFound,
		Source:      source,
		ObservedAt:  devicekit.ObservedAt(now, latest(s.times)),
		Layer:       s.is.layer,
		AgentType:   s.is.agentType,
		Name:        s.is.name,
		Fingerprint: fingerprint,
		Confidence:  s.is.confidence,
		Evidence:    ev,
		Person:      person,
		Keys:        keys,
	}, leftOut + over
}

// principal is the observation of a person.
func principal(address string, id ident, at string) schema.Observation {
	return schema.Observation{
		Kind:       schema.KindPrincipal,
		Role:       schema.RoleIdentity,
		Source:     "saas:" + ID,
		ObservedAt: at,
		Confidence: idkit.PrincipalConfidence,
		Evidence:   cite("/people", id),
		Keys:       []string{"email:" + address},
		Attributes: schema.Attributes{"address": address, "principal_type": "person", "provider": ID},
	}
}

// cite is the evidence that one record of the API is.
func cite(endpoint string, id ident) schema.Evidence {
	return schema.Evidence{"kind": "api_record", "provider": ID, "endpoint": endpoint, "record_id": opaque(string(id))}
}

// osOf is the operating system of a device type, or blank for a phone or
// anything else.
func osOf(deviceType string) string {
	switch strings.ToLower(strings.TrimSpace(deviceType)) {
	case "mac":
		return "darwin"
	case "windows":
		return "windows"
	case "linux":
		return "linux"
	}
	return ""
}

// onDisk finds a path on a machine: a slash that no name comes before, as in a
// path from the root, a drive, a home folder or the current folder; the folder
// that holds the home folders; or a program file two folders down. A name of two
// parts that ends the same way, such as acme/next.js, is a repository.
var onDisk = regexp.MustCompile(`(?i)(?:^|[^\pL\pN_-])/|(?:^|/)(?:users|home)/|/.*/[^/]*\.(?:[cm]?[jt]s|py|rb|jar|sh|ps1|bat|cmd|exe|json)$`)

// serverToken is an MCP server's name as a touch holds it, or blank when none
// fits. People name servers, so a name can be an address, of which only the host
// is kept, or a path on a machine, which is not used at all. It can hold spaces,
// which a touch does not take: each run of what it does not take becomes a hyphen.
func serverToken(name string) string {
	const marks = "._:/@+-"
	name = strings.ReplaceAll(strings.TrimSpace(name), "\u2019", "'")
	if strings.Contains(name, "://") {
		u, err := url.Parse(name)
		// An @ in the path is a password with a slash in it, so what looks like the
		// host is a part of that.
		if err != nil || u.Scheme == "file" || strings.Contains(u.Path, "@") {
			return ""
		}
		name = strings.ToLower(u.Hostname())
	}
	if onDisk.MatchString(name) {
		return ""
	}
	fits := func(v string) bool {
		_, leftOut := schema.KeepEvidenceValues("platform_record", "connectors", []string{"mcp:" + v})
		return leftOut == 0 && schema.KeepTouch("mcp_server", v)
	}
	if fits(name) {
		return name
	}
	if !schema.KeepTouch("tool", name) {
		return ""
	}
	clean := strings.Join(strings.FieldsFunc(name, func(r rune) bool { return !plain(r) && !strings.ContainsRune(marks, r) }), "-")
	if clean = strings.TrimLeft(clean, marks); !fits(clean) {
		return ""
	}
	return clean
}

// opaque is an id in the form the report's keys take.
func opaque(id string) string {
	id = strings.Map(func(r rune) rune {
		if plain(r) || strings.ContainsRune("._-", r) {
			return r
		}
		return '-'
	}, id)
	return strings.TrimLeft(id, ".-")
}

// plain reports whether r is a letter or a digit of ASCII.
func plain(r rune) bool {
	return r <= unicode.MaxASCII && (unicode.IsLetter(r) || unicode.IsDigit(r))
}

// latest is the last of some times, as 1Password wrote it, or blank.
func latest(raws []string) string {
	var (
		best time.Time
		last string
	)
	for _, raw := range raws {
		if t, err := time.Parse(time.RFC3339, raw); err == nil && t.After(best) {
			best, last = t, raw
		}
	}
	return last
}
