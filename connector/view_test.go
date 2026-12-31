package connector

import (
	"testing"

	"github.com/trustabl/shadow-ai/schema"
)

func agentObs(fingerprint string, keys ...string) schema.Observation {
	return schema.Observation{Kind: schema.KindAgent, Fingerprint: fingerprint, Keys: keys}
}

// hostObs is a whole record, for the runner keeps no other.
func hostObs(host string) schema.Observation {
	return schema.Observation{Kind: schema.KindAgent, Role: schema.RoleFound, Source: "idp:okta", ObservedAt: "2026-12-10T09:00:00Z",
		Layer: 3, AgentType: "workload", Name: host, Fingerprint: "process:agent", Confidence: 70,
		Evidence: schema.Evidence{"kind": "network_connection", "host": host}}
}

func connectorsObs(items any) schema.Observation {
	return schema.Observation{Kind: schema.KindAgent, Evidence: schema.Evidence{"kind": "platform_record", "connectors": items}}
}

func source(id, category, status string, obs ...schema.Observation) viewSource {
	return viewSource{ID: id, Category: category, Status: status, Observations: obs}
}

func TestView_ReposWithAgents(t *testing.T) {
	v := newView([]viewSource{
		source("a", CategoryCode, StatusUsed,
			agentObs("repo:github.com/acme/agents:src/bot.py#main"),
			agentObs("", "repo:github.com/acme/tools:agent.py#helper", "repo:github.com/acme/maybe", "email:dana@corp.test"),
			agentObs("repo:github.com/acme/agents:src/other.py"),
			agentObs("process:acme-cli"),
			schema.Observation{Kind: schema.KindLead, Fingerprint: "repo:github.com/acme/lead:x.py"},
			// An agent that a workflow starts runs in CI. No image holds it.
			agentObs("repo:github.com/acme/site:.github/workflows/review.yml#agt_0a1b2c3d"),
		),
	}, nil, []string{"github.com/acme/scanned", "github.com/acme/agents"})
	wantStrings(t, v.ReposWithAgents(), []string{"github.com/acme/agents", "github.com/acme/scanned", "github.com/acme/tools"})
}

func TestView_PlatformIDs(t *testing.T) {
	v := newView([]viewSource{
		source("a", CategoryBuilder, StatusUsed,
			agentObs("platform:copilot-studio:bot-2"),
			agentObs("", "platform:copilot-studio:bot-1", "platform:other:x-1"),
			agentObs("platform:copilot-studio:bot-1"),
		),
	}, nil, nil)
	wantStrings(t, v.PlatformIDs("copilot-studio"), []string{"bot-1", "bot-2"})
	wantStrings(t, v.PlatformIDs("other"), []string{"x-1"})
	wantStrings(t, v.PlatformIDs("none"), nil)
}

func TestView_HostsSeen(t *testing.T) {
	all := func(category string) viewSource {
		return source("s-"+category, category, StatusUsed,
			hostObs("Agents.Corp.Test"),
			connectorsObs([]string{"mcp:tools.corp.test", "http:api.corp.test:8443/v1", "oauth:thing", "mcp:localhost"}),
		)
	}
	v := newView([]viewSource{
		all(CategoryIdentity), all(CategoryBuilder), all(CategoryCloud),
		all(CategoryCode), all(CategoryEndpoint), all(CategoryDevice), all(CategorySaaS), all(CategorySecurity), all(CategoryTelemetry),
		all(CategoryGateway),
	}, nil, nil)
	wantStrings(t, v.HostsSeen(), []string{"agents.corp.test", "api.corp.test", "tools.corp.test"})

	onlyCode := newView([]viewSource{all(CategoryCode), all(CategoryEndpoint)}, nil, nil)
	wantStrings(t, onlyCode.HostsSeen(), nil)

	listed := newView([]viewSource{
		source("a", CategoryCloud, StatusUsed, connectorsObs([]any{"mcp:x.corp.test", 7})),
	}, []string{
		"https://Agents.Corp.Test:8443/x", "localhost", "not a host", "10.1.2.3", "[::1]:443",
		"db.corp.test.", "  Web.Corp.Test  ", "host.corp.test:99", "-bad.corp.test",
	}, nil)
	wantStrings(t, listed.HostsSeen(), []string{"10.1.2.3", "::1", "agents.corp.test", "db.corp.test", "host.corp.test", "web.corp.test", "x.corp.test"})
}

func TestView_Synced(t *testing.T) {
	v := newView([]viewSource{
		source("used", CategoryCode, StatusUsed),
		source("part", CategoryCode, StatusPartial),
		source("bad", CategoryCode, StatusFailed),
		source("none", CategoryCode, StatusNotConnected),
	}, nil, nil)
	for id, want := range map[string]bool{"used": true, "part": true, "bad": false, "none": false, "other": false} {
		if got := v.Synced(id); got != want {
			t.Errorf("Synced(%s) = %v, want %v", id, got, want)
		}
	}
}

func TestView_ReturnsCopies(t *testing.T) {
	v := newView([]viewSource{
		source("a", CategoryIdentity, StatusUsed,
			agentObs("repo:github.com/acme/agents:bot.py#main"),
			agentObs("platform:acme:one"),
			hostObs("a.corp.test"),
		),
	}, nil, nil)
	for name, list := range map[string]func() []string{
		"repos":    v.ReposWithAgents,
		"hosts":    v.HostsSeen,
		"platform": func() []string { return v.PlatformIDs("acme") },
	} {
		first := list()
		if len(first) != 1 {
			t.Fatalf("%s: got %q", name, first)
		}
		first[0] = "changed"
		if again := list(); again[0] == "changed" {
			t.Errorf("%s: the view handed out its own list", name)
		}
	}
}

func TestView_FailedPassesAddNothing(t *testing.T) {
	obs := []schema.Observation{
		agentObs("repo:github.com/acme/agents:bot.py#main"),
		agentObs("platform:acme:one"),
		hostObs("a.corp.test"),
	}
	v := newView([]viewSource{
		source("a", CategoryIdentity, StatusFailed, obs...),
		source("b", CategoryIdentity, StatusNotConnected, obs...),
	}, nil, nil)
	wantStrings(t, v.ReposWithAgents(), nil)
	wantStrings(t, v.HostsSeen(), nil)
	wantStrings(t, v.PlatformIDs("acme"), nil)
}

func TestView_EvidenceHostsDropPrivateAddresses(t *testing.T) {
	obs := []schema.Observation{
		hostObs("169.254.169.254"), hostObs("127.0.0.1"), hostObs("api.corp.test"),
		connectorsObs([]string{"mcp:10.0.0.5", "http:169.254.169.254/latest", "mcp:tools.corp.test"}),
	}
	v := newView([]viewSource{source("a", CategoryCloud, StatusUsed, obs...)}, []string{"10.1.2.3"}, nil)
	wantStrings(t, v.HostsSeen(), []string{"10.1.2.3", "api.corp.test", "tools.corp.test"})
}
