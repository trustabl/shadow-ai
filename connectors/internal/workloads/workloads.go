// Package workloads is what the cluster and cloud connectors share: which signs
// say a running container is an agent, and how one becomes an observation, by
// its image's digest.
//
// A container is reported when its owner says it is an agent (the annotation or
// label trustabl.ai/agent), when its image was built from a repo the run found
// agents in, or when it is handed a model provider's key by name. The key's
// value is never read: a name is enough to say the workload calls a model.
package workloads

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/trustabl/shadow-ai/connectors/internal/ociimage"
	"github.com/trustabl/shadow-ai/schema"
)

// The marks a workload's owner sets: on a pod's annotations, or a container's
// labels in a task definition.
const (
	// AgentMark is "true", or the names of the containers that are agents, comma
	// separated.
	AgentMark = "trustabl.ai/agent"
	// AgentTypeMark is workload (the default) or mcp_server.
	AgentTypeMark = "trustabl.ai/agent-type"
)

// The confidence of each sign: an owner's word, a repo the run found agents
// in, and a model provider's key alone.
const (
	confidenceDeclared = 100
	confidenceRepo     = 90
	confidenceKey      = 70
)

// The gaps the connectors here name.
const (
	// GapUnsignedAgents: a workload that runs an agent but carries none of the
	// signs is not seen. Always named.
	GapUnsignedAgents = "agents-without-signs"
	// GapImageLabelsUnread: the registries setting names registries, and an
	// image's registry is not one of them (or its labels could not be read, or
	// its container has not started), so whether a repo built it is not known.
	// Labels are read only from named registries: with none named, none are read
	// and this gap is not raised.
	GapImageLabelsUnread = "image-labels-unread"
	// GapImagesWithoutDigest: a container runs an image with no digest to name
	// it, or one that shows a sign of an agent has not started.
	GapImagesWithoutDigest = "images-without-digest"
)

// providerKeys are the names model providers' SDKs read their key from.
var providerKeys = map[string]bool{
	"OPENAI_API_KEY": true, "AZURE_OPENAI_API_KEY": true, "ANTHROPIC_API_KEY": true, "GEMINI_API_KEY": true,
	"GOOGLE_GENERATIVE_AI_API_KEY": true, "MISTRAL_API_KEY": true, "COHERE_API_KEY": true, "CO_API_KEY": true,
	"GROQ_API_KEY": true, "XAI_API_KEY": true, "DEEPSEEK_API_KEY": true, "OPENROUTER_API_KEY": true,
	"TOGETHER_API_KEY": true, "FIREWORKS_API_KEY": true, "PERPLEXITY_API_KEY": true,
}

// ProviderKey reports whether an environment variable's name is a model
// provider's key.
func ProviderKey(name string) bool { return providerKeys[name] }

// sidecars are containers a mesh or a platform adds beside the workload's own:
// "true" on a pod means its own containers, not these.
var sidecars = map[string]bool{
	"istio-proxy": true, "istio-init": true, "linkerd-proxy": true, "linkerd-init": true, "envoy": true,
	"vault-agent": true, "vault-agent-init": true, "cloud-sql-proxy": true, "datadog-agent": true,
	"otel-collector": true, "aws-otel-collector": true, "fluent-bit": true,
}

// Declared reports whether a mark's value declares container an agent.
func Declared(value, container string) bool {
	value = strings.TrimSpace(value)
	if strings.EqualFold(value, "true") {
		return !sidecars[container]
	}
	for _, name := range strings.Split(value, ",") {
		if strings.TrimSpace(name) == container && container != "" {
			return true
		}
	}
	return false
}

// maxName is the longest name of a workload or a cluster the schema takes.
const maxName = 128

// Clip keeps the name of a workload or a cluster inside the schema's 128
// characters: a longer one is cut and given the start of its own SHA-256, so it
// stays one spelling. ECS takes 255 for a cluster and for a service.
func Clip(name string) string {
	if len(name) <= maxName {
		return name
	}
	sum := sha256.Sum256([]byte(name))
	return name[:maxName-9] + "-" + hex.EncodeToString(sum[:])[:8]
}

// AgentType is the agent type a mark asks for.
func AgentType(value string) string {
	if strings.TrimSpace(value) == "mcp_server" {
		return "mcp_server"
	}
	return "workload"
}

// Signs are what says a container is an agent.
type Signs struct {
	Declared bool
	// ProviderKey is set when the container is handed a model provider's key.
	ProviderKey bool
	// RepoWithAgents is set when its image was built from a repo with agents.
	RepoWithAgents bool
}

// Agent reports whether any sign says so, and how sure it is.
func (s Signs) Agent() (bool, int) {
	switch {
	case s.Declared:
		return true, confidenceDeclared
	case s.RepoWithAgents:
		return true, confidenceRepo
	case s.ProviderKey:
		return true, confidenceKey
	}
	return false, 0
}

// NotStarted names the gap a container leaves that has not started, so has no
// digest to name it by: the container itself when it shows a sign of an agent,
// its image's labels when registries are named, or none, "".
func NotStarted(signs Signs, registriesNamed bool) string {
	if agent, _ := signs.Agent(); agent {
		return GapImagesWithoutDigest
	}
	if registriesNamed {
		return GapImageLabelsUnread
	}
	return ""
}

// Sighting is one container a workload runs, as an agent.
type Sighting struct {
	Source                                        string
	Cluster, Namespace, Workload, Name, Container string
	// Resource is the agent's own id, as Resource makes it: the container
	// that runs the agent, in its workload. It names the agent, so a new
	// image for that container is the same agent.
	Resource string
	Image    ociimage.Ref
	// SourceRepo is the repo its labels name, as host/path, or "".
	SourceRepo string
	AgentType  string
	Confidence int
}

// Resource is a workload agent's own id, for its resource key: the provider,
// then the names that place its container, from the widest, joined by
// slashes.
func Resource(provider string, names ...string) string {
	return provider + ":" + strings.Join(names, "/")
}

// Keys are the sighting's keys: its own resource, which names the agent, the
// image by digest, which links it to its code, and the repo its labels name as
// a candidate (a link only), in byte order as a report reads them back. A key
// the schema does not take is left out and counted in leftOut, for the
// values-left-out gap: with no resource key the agent has no key that names
// it, and the report lists it as unnamed.
func (s Sighting) Keys() (keys []string, leftOut int) {
	var candidates []string
	if s.Resource != "" {
		candidates = append(candidates, "resource:"+s.Resource)
	}
	candidates = append(candidates, "image:"+s.Image.Digest)
	if s.SourceRepo != "" {
		candidates = append(candidates, "repo:"+s.SourceRepo)
	}
	for _, k := range candidates {
		if _, ok := schema.ParseKey(k); ok {
			keys = append(keys, k)
		} else {
			leftOut++
		}
	}
	slices.Sort(keys)
	return keys, leftOut
}

// Observations are the sightings in an order that does not depend on the
// platform's, with how many keys were left out. Where a workload runs more than
// one agent, the container's name is added to each name, to tell them apart, or
// stands alone where the two together are no name the schema takes.
func Observations(sightings []Sighting, now time.Time) (observations []schema.Observation, leftOut int) {
	workload := func(s Sighting) string { return s.Source + s.Cluster + "/" + s.Namespace + "/" + s.Workload }
	containers := map[string]map[string]bool{}
	for _, s := range sightings {
		if containers[workload(s)] == nil {
			containers[workload(s)] = map[string]bool{}
		}
		containers[workload(s)][s.Container] = true
	}
	sort.Slice(sightings, func(i, j int) bool {
		a, b := sightings[i], sightings[j]
		return workload(a)+"/"+a.Image.Digest+"/"+a.Container < workload(b)+"/"+b.Image.Digest+"/"+b.Container
	})
	for _, s := range sightings {
		o := s.Observation(now)
		if len(containers[workload(s)]) > 1 {
			o.Name = schema.NameOr(o.Name, s.Name+"/"+s.Container, s.Container)
		}
		_, dropped := s.Keys()
		leftOut += dropped
		observations = append(observations, o)
	}
	return observations, leftOut
}

// Observation is the sighting as the schema's object, at layer 2: what runs.
// The runner sets the schema version and the connector, and the report writer
// the collector.
func (s Sighting) Observation(now time.Time) schema.Observation {
	evidence := schema.Evidence{"kind": "workload", "workload": Clip(s.Workload), "image": s.Image.String()}
	if s.Cluster != "" {
		evidence["cluster"] = Clip(s.Cluster)
	}
	if s.Namespace != "" {
		evidence["namespace"] = s.Namespace
	}
	if s.SourceRepo != "" {
		evidence["source"] = s.SourceRepo
	}
	keys, _ := s.Keys()
	return schema.Observation{
		Kind:        schema.KindAgent,
		Source:      s.Source,
		ObservedAt:  now.UTC().Format(time.RFC3339),
		Layer:       2,
		AgentType:   s.AgentType,
		Name:        schema.NameOr(Clip(s.Workload), s.Name),
		Fingerprint: "image:" + s.Image.Digest,
		Confidence:  s.Confidence,
		Evidence:    evidence,
		Role:        schema.RoleFound,
		Keys:        keys,
	}
}
