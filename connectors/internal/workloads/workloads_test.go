package workloads

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connector/connectortest"
	"github.com/trustabl/shadow-ai/connectors/internal/ociimage"
	"github.com/trustabl/shadow-ai/schema"
)

// "true" names a pod's own containers, not the mesh's; a list names the
// containers it lists.
func TestDeclared(t *testing.T) {
	for _, c := range []struct {
		value, container string
		want             bool
	}{
		{"true", "agent", true}, {" TRUE ", "agent", true}, {"true", "istio-proxy", false},
		{"agent, tools", "tools", true}, {"agent", "tools", false}, {"", "agent", false}, {"agent,", "", false},
	} {
		if got := Declared(c.value, c.container); got != c.want {
			t.Errorf("Declared(%q, %q) = %v, want %v", c.value, c.container, got, c.want)
		}
	}
}

// A workload's name stays inside the schema, one spelling each.
func TestClip(t *testing.T) {
	if got := Clip("deployment/a"); got != "deployment/a" {
		t.Errorf("Clip = %q", got)
	}
	long := "deployment/" + strings.Repeat("x", 200)
	first := Clip(long)
	if len(first) != 128 || first != Clip(long) || first == Clip(long+"y") {
		t.Error("a long name is not clipped to one 128 character spelling")
	}
}

func TestSigns(t *testing.T) {
	agent, c := Signs{ProviderKey: true, RepoWithAgents: true}.Agent()
	if !agent || c != 90 {
		t.Errorf("repo and key = %v, %d; the repo outranks a key", agent, c)
	}
	if agent, _ = (Signs{}).Agent(); agent {
		t.Error("no signs is an agent")
	}
	if !ProviderKey("OPENAI_API_KEY") || ProviderKey("PATH") {
		t.Error("ProviderKey is wrong")
	}
	if AgentType("mcp_server") != "mcp_server" || AgentType("") != "workload" {
		t.Error("AgentType is wrong")
	}
}

func sighting(repo string) Sighting {
	ref, _ := ociimage.ParseRef("ghcr.io/acme/agent@sha256:" + strings.Repeat("ab", 32))
	return Sighting{Source: "cluster:prod", Cluster: "prod", Namespace: "support", Workload: "deployment/triage", Name: "triage",
		Resource: Resource("kubernetes", "prod", "support", "deployment/triage", "agent"),
		Image:    ref, SourceRepo: repo, AgentType: "workload", Confidence: 90}
}

func TestObservation_KeysAndRole(t *testing.T) {
	s := sighting("github.com/acme/agents")
	o := s.Observation(connectortest.Now)
	if o.Role != schema.RoleFound || o.Kind != schema.KindAgent || o.Layer != 2 {
		t.Errorf("observation = %+v", o)
	}
	if o.SchemaVersion != "" || o.Connector != "" || o.Collector != "" {
		t.Error("the connector must leave the schema version, connector and collector to the runner")
	}
	digest := "sha256:" + strings.Repeat("ab", 32)
	if o.Fingerprint != "image:"+digest {
		t.Errorf("fingerprint = %q", o.Fingerprint)
	}
	want := []string{"image:" + digest, "repo:github.com/acme/agents", "resource:kubernetes:prod/support/deployment/triage/agent"}
	if !slices.Equal(o.Keys, want) {
		t.Errorf("keys = %v, want %v", o.Keys, want)
	}
	for _, k := range o.Keys {
		if _, ok := schema.ParseKey(k); !ok {
			t.Errorf("key %q does not parse", k)
		}
	}
	if o.Evidence["source"] != "github.com/acme/agents" || o.Evidence["cluster"] != "prod" || o.Evidence["namespace"] != "support" {
		t.Errorf("evidence = %v", o.Evidence)
	}
	if o.ObservedAt != connectortest.Now.Format(time.RFC3339) || o.Name != "triage" {
		t.Errorf("observed_at = %q, name = %q", o.ObservedAt, o.Name)
	}
	info := connector.Info{ID: "cluster-kubernetes", Name: "K", Roles: []connector.Role{connector.RoleFound}, Category: connector.CategoryCloud, Mode: connector.ModeSnapshot}
	connectortest.Check(t, info, &connector.Output{Observations: []schema.Observation{o}, Read: 1})

	// No repo label: no repo key, no source evidence.
	o = sighting("").Observation(connectortest.Now)
	if len(o.Keys) != 2 || o.Evidence["source"] != nil {
		t.Errorf("no repo: keys = %v, evidence = %v", o.Keys, o.Evidence)
	}
	// A repo the schema takes no key for is left out and counted.
	keys, left := sighting("not a repo").Keys()
	if len(keys) != 2 || left != 1 {
		t.Errorf("Keys = %v, %d", keys, left)
	}
}

// Agents of one workload are told apart by their container's name, and every
// name is one the schema takes, however long the workload's own is.
func TestObservations_Names(t *testing.T) {
	info := connector.Info{ID: "cluster-kubernetes", Name: "K", Roles: []connector.Role{connector.RoleFound}, Category: connector.CategoryCloud, Mode: connector.ModeSnapshot}
	long, longer := strings.Repeat("ab-", 65)+"c", strings.Repeat("ab-", 83)+"c"
	for _, tc := range []struct {
		workload   string
		containers []string
		want       []string
	}{
		{"triage", []string{"agent"}, []string{"triage"}},
		{"triage", []string{"writer", "planner"}, []string{"triage/planner", "triage/writer"}},
		{long, []string{"agent"}, []string{long}},
		{long, []string{"writer", "planner"}, []string{"planner", "writer"}},
		{longer, []string{"agent"}, []string{Clip("deployment/" + longer)}},
		{longer, []string{"writer", "planner"}, []string{"planner", "writer"}},
	} {
		var sightings []Sighting
		for _, c := range tc.containers {
			s := sighting("")
			s.Workload, s.Name, s.Container = "deployment/"+tc.workload, tc.workload, c
			s.Resource = Resource("kubernetes", "prod", "support", s.Workload, c)
			sightings = append(sightings, s)
		}
		observations, _ := Observations(sightings, connectortest.Now)
		var names []string
		for _, o := range observations {
			names = append(names, o.Name)
		}
		if !slices.Equal(names, tc.want) {
			t.Errorf("a name of %d characters, %d agents: names = %v, want %v", len(tc.workload), len(tc.containers), names, tc.want)
		}
		connectortest.Check(t, info, &connector.Output{Observations: observations, Read: 1})
	}
}

// The resource key is what names a workload agent: the image is a link, and
// the repo a candidate. One the schema does not take is left out and counted,
// so the agent is listed as unnamed rather than named by a bad key.
func TestKeys_ResourceNamesTheAgent(t *testing.T) {
	keys, _ := sighting("").Keys()
	named := false
	for _, k := range keys {
		form, ok := schema.ParseKey(k)
		if !ok {
			t.Errorf("key %q does not parse", k)
		}
		named = named || form == schema.KeyResource
	}
	if !named {
		t.Errorf("keys = %v, want a resource key", keys)
	}

	s := sighting("")
	s.Resource = Resource("kubernetes", "prod", "a namespace with spaces", "pod/x", "agent")
	keys, left := s.Keys()
	if len(keys) != 1 || keys[0] != "image:sha256:"+strings.Repeat("ab", 32) || left != 1 {
		t.Errorf("a resource the schema refuses: Keys = %v, %d", keys, left)
	}
	s.Resource = ""
	if keys, left := s.Keys(); len(keys) != 1 || left != 0 {
		t.Errorf("no resource: Keys = %v, %d", keys, left)
	}
}
