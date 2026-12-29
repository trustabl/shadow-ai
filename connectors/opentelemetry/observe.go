package opentelemetry

import (
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/trustabl/shadow-ai/connector"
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

// places gives the key of each workload or runtime to the agent that runs in it:
// the one that worked for no other there. With several, the key would make them
// one agent, so none gets it, and the second result is true.
func places(all []*agent) (map[string]*agent, bool) {
	top := map[string][]*agent{}
	seen := map[string]bool{}
	for _, a := range all {
		if a.place == "" {
			continue
		}
		seen[a.place] = true
		if a.top {
			top[a.place] = append(top[a.place], a)
		}
	}
	owner := map[string]*agent{}
	for place, agents := range top {
		if len(agents) == 1 {
			owner[place] = agents[0]
		}
	}
	return owner, len(owner) < len(seen)
}

// observe is an agent as the schema's object, and how many values it left out.
// Last seen is the end of its newest span.
func observe(a *agent, from resource, ownsPlace bool, now time.Time) (schema.Observation, int) {
	id, leftOut := agentID(a.identity), 0
	evidence := schema.Evidence{"kind": "platform_record", "platform": ID, "agent_id": id}
	if from.environment != "" {
		if schema.KeepEvidenceValue("platform_record", "environment", from.environment) {
			evidence["environment"] = from.environment
		} else {
			leftOut++
		}
	}
	var tools, connectors []string
	for name := range a.uses[useTool] {
		tools = append(tools, name)
	}
	for kind, prefix := range map[int]string{useServer: "mcp:", useModel: "model:", useData: "data-source:"} {
		for name := range a.uses[kind] {
			connectors = append(connectors, prefix+name)
		}
	}
	for field, values := range map[string][]string{"tools": tools, "connectors": connectors} {
		kept, left := schema.KeepEvidenceValues("platform_record", field, values)
		leftOut += left
		if len(kept) > 0 {
			evidence[field] = kept
		}
	}

	name := schema.NameOr(id, a.name)
	if name == id {
		leftOut++
	}
	fingerprint := "platform:" + ID + ":" + id
	keys := []string{fingerprint}
	for _, key := range []string{a.arn, from.image, from.repo} {
		if key != "" {
			keys = append(keys, key)
		}
	}
	if ownsPlace {
		keys = append(keys, a.place)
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
		Keys:        slices.Compact(keys),
	}, leftOut
}

func serviceOf(id identity) string {
	if id.service == "" {
		return unknownService
	}
	return id.service
}

// agentID is an agent's id in the report: its service and its name, with a mark
// for the place it runs in, because the same agent can run in two.
func agentID(id identity) string {
	parts := []string{idPart(serviceOf(id)), idPart(id.name)}
	if id.namespace != "" {
		parts = slices.Insert(parts, 0, idPart(id.namespace))
	}
	out := strings.Join(parts, "/")
	if id.place != "" {
		out += "@" + digest(id.place)[:8]
	}
	if _, ok := schema.ParseFingerprint("platform:" + ID + ":" + out); !ok {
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
