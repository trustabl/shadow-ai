package traces

import (
	"cmp"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/internal/servername"
	"github.com/trustabl/shadow-ai/schema"
)

const (
	// layer 2 is an agent known by what it did, with no repository.
	layer = 2
	// agentType is an agent that runs as a program of its own.
	agentType = "workload"
	// confidence: its own program said it ran an agent. A source that lists the
	// workload itself knows better what it is called.
	confidence = 90
)

// earliest is the first time a report takes.
var earliest = time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)

// joins gives each agent the keys that make it one with another source's record:
// the workload or runtime it runs in, and the ARN it gives as its id. A key makes
// everything that holds it one agent. So when agents of different names hold one,
// it goes to the one that worked for no other of them. When that is not one agent,
// it goes to none, and the second result is true.
func joins(all []*agent) (map[*agent][]string, bool) {
	holders := map[string][]*agent{}
	for _, a := range all {
		if a.place != "" {
			holders[a.place] = append(holders[a.place], a)
		}
		if a.arn != "" && a.arn != a.place {
			holders[a.arn] = append(holders[a.arn], a)
		}
	}
	keys, refused := map[*agent][]string{}, false
	for key, agents := range holders {
		if !oneName(agents) {
			agents = slices.DeleteFunc(agents, func(a *agent) bool { return !a.top })
		}
		if len(agents) == 0 || !oneName(agents) {
			refused = true
			continue
		}
		for _, a := range agents {
			keys[a] = append(keys[a], key)
		}
	}
	return keys, refused
}

func oneName(agents []*agent) bool {
	return !slices.ContainsFunc(agents, func(a *agent) bool { return a.name != agents[0].name })
}

// namesRuntime tells whether the traces name what an agent runs in: a workload or a part
// of one, a runtime, or an image. What one session of a coding agent says of that is not
// true of the others.
func (a *agent) namesRuntime(from resource) bool {
	return a.program == nil && (a.works && (from.deployed || from.image != "") || agentCoreRuntime.MatchString(a.arn))
}

// observe is an agent as the schema's object, with the keys that joins gave it, and
// how many values it left out. Last seen is the end of its newest span. source is
// the id of the connector that read it.
func observe(source string, a *agent, from resource, joined []string, now time.Time) (schema.Observation, int) {
	id, leftOut := agentID(source, a.identity), 0
	layer, agentType, confidence := layer, agentType, confidence
	if p := a.program; p != nil {
		layer, agentType, confidence = p.Layer, p.AgentType, p.Confidence
		from = resource{} // what one session says of its place is not true of the others
	}
	evidence := schema.Evidence{"kind": "platform_record", "platform": source, "agent_id": id}
	if from.environment != "" {
		if schema.KeepEvidenceValue("platform_record", "environment", from.environment) {
			evidence["environment"] = from.environment
		} else {
			leftOut++
		}
	}
	tools, connectors := a.used()
	for field, values := range map[string][]string{"tools": tools, "connectors": connectors} {
		kept, left := schema.KeepEvidenceValues("platform_record", field, values)
		leftOut += left
		if len(kept) > 0 {
			evidence[field] = kept
		}
	}

	name := schema.NameOr("", a.name)
	if name == "" {
		// Its id stands in for a name the report does not take. An id of nothing
		// but hashes is not taken either.
		name = schema.NameOr("agent "+digest(id)[:8], id)
		leftOut++
	}
	fingerprint := "platform:" + source + ":" + id
	keys := append([]string{fingerprint}, joined...)
	for _, key := range []string{from.image, from.repo} {
		if key != "" {
			keys = append(keys, key)
		}
	}
	slices.Sort(keys)

	seen := time.Unix(0, a.seen).UTC()
	switch {
	case seen.Before(earliest):
		seen = now
		leftOut++
	case seen.After(now):
		seen = now
	}
	return schema.Observation{
		Kind:        schema.KindAgent,
		Source:      "service:" + idPart(serviceOf(a.identity)),
		ObservedAt:  seen.UTC().Format("2006-01-02T15:04:05Z"),
		Layer:       layer,
		AgentType:   agentType,
		Name:        name,
		Fingerprint: fingerprint,
		Confidence:  confidence,
		Evidence:    evidence,
		Role:        string(connector.RoleFound),
		Keys:        keys,
	}, leftOut
}

// used are the names of the tools an agent used, and those of everything else, each
// with what it is before it.
func (a *agent) used() (tools, connectors []string) {
	for name := range a.uses[useTool] {
		tools = append(tools, name)
	}
	for kind, prefix := range map[int]string{useModel: "model:", useData: "data-source:"} {
		for name := range a.uses[kind] {
			connectors = append(connectors, prefix+name)
		}
	}
	var servers []string
	for name := range a.uses[useServer] {
		servers = append(servers, cmp.Or(servername.Token(name), unusable))
	}
	told := slices.Collect(maps.Keys(a.told))
	for _, name := range append(servername.Without(servers, told), told...) {
		connectors = append(connectors, "mcp:"+name)
	}
	return tools, connectors
}

func serviceOf(id identity) string {
	if id.service == "" {
		return unknownService
	}
	return id.service
}

// agentID is an agent's id in the report: its service and its name, with a mark
// for the place it runs in, because the same agent can run in two. That of a coding
// agent says that nobody is known to be the one who uses it.
func agentID(source string, id identity) string {
	if id.program != nil {
		return id.program.ID + "/no-person"
	}
	parts := []string{idPart(serviceOf(id)), idPart(id.name)}
	if id.namespace != "" {
		parts = slices.Insert(parts, 0, idPart(id.namespace))
	}
	out := strings.Join(parts, "/")
	if id.place != "" {
		out += "@" + digest(id.place)[:8]
	}
	if _, ok := schema.ParseFingerprint("platform:" + source + ":" + out); !ok {
		return digest(out)
	}
	return out
}

var plainPart = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]{0,99}$`)

// idPart is a name as an id can hold it: the name itself, or a hash of it when it
// has other characters or the report would not show it.
func idPart(name string) string {
	if plainPart.MatchString(name) && schema.NameOr("", name) == name {
		return name
	}
	return digest(name)
}
