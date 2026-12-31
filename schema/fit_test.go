package schema

import (
	"testing"
	"time"
)

var fitNow = time.Date(2026, time.December, 15, 12, 0, 0, 0, time.UTC)

func fitAgent() Observation {
	return Observation{
		SchemaVersion: "2", Kind: KindAgent, Collector: "discover-endpoint", Connector: "endpoint",
		Role: RoleFound, Source: "device:dev-0142", ObservedAt: "2026-12-15T10:00:00Z",
		Layer: 2, AgentType: "code_agent", Name: "Codex", Fingerprint: "process:codex", Confidence: 90,
		Evidence: Evidence{"kind": "process", "process": "codex", "path": "/home/olduser/x"},
		Keys:     []string{"device-name:dev-0142"},
	}
}

func TestFit(t *testing.T) {
	got, removed, ok := Fit(fitAgent(), "dev-0142", fitNow)
	if !ok || removed != 1 {
		t.Fatalf("ok %v removed %d", ok, removed)
	}
	if _, has := got.Evidence["path"]; has || got.Evidence["process"] != "codex" {
		t.Errorf("evidence %v", got.Evidence)
	}

	part := Observation{
		SchemaVersion: "2", Kind: KindPart, Collector: "discover-endpoint", Connector: "endpoint",
		Role: RoleFound, Source: "device:dev-0142", ObservedAt: "2026-12-15T10:00:00Z", Confidence: 90,
		Evidence:   Evidence{"kind": "file", "path": "~/.claude/settings.json"},
		Attributes: Attributes{"part_type": "skill", "client": "claude", "scope": "skill", "name": "bad<name"},
	}
	if _, _, ok := Fit(part, "dev-0142", fitNow); ok {
		t.Error("a part with a refused name was kept")
	}

	part.Attributes["name"] = "fine"
	part.Attributes["model"] = "bad<model"
	got, removed, ok = Fit(part, "dev-0142", fitNow)
	if !ok || removed != 1 {
		t.Fatalf("optional attribute: ok %v removed %d", ok, removed)
	}
	if _, has := got.Attributes["model"]; has {
		t.Error("model kept")
	}

	lead := fitAgent()
	lead.Kind = KindLead
	if _, _, ok := Fit(lead, "dev-0142", fitNow); ok {
		t.Error("a lead without a person was kept")
	}
}
