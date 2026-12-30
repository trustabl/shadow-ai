package connectortest

import (
	"strings"
	"testing"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/schema"
)

func goodInfo() connector.Info {
	i := NewFake("acme").Info()
	i.Category = connector.CategoryBuilder
	return i
}

func goodObs(id string) schema.Observation {
	return schema.Observation{
		Kind:        schema.KindAgent,
		Source:      "platform:acme",
		ObservedAt:  "2026-01-15T09:00:00Z",
		Layer:       3,
		AgentType:   "builder_agent",
		Name:        "Expense helper",
		Fingerprint: "platform:acme:" + id,
		Confidence:  90,
		Evidence:    schema.Evidence{"kind": "platform_record", "platform": "acme", "agent_id": id},
		Role:        "found",
	}
}

func goodOut() *connector.Output {
	return &connector.Output{
		Observations: []schema.Observation{goodObs("agt-1"), goodObs("agt-2")},
		Gaps:         []connector.Gap{{Name: "audit-log", Reason: connector.CodeNotVisible}},
		Read:         2,
	}
}

func TestCheckOutput_PassesAGoodOutput(t *testing.T) {
	if got := CheckOutput(goodInfo(), goodOut()); len(got) != 0 {
		t.Fatalf("problems = %v", got)
	}
	Check(t, goodInfo(), goodOut())
	// A set Connector that matches is fine.
	out := goodOut()
	out.Observations[0].Connector = "acme"
	if got := CheckOutput(goodInfo(), out); len(got) != 0 {
		t.Fatalf("problems = %v", got)
	}
}

func TestCheckOutput_FindsEachProblem(t *testing.T) {
	secret := "gh" + "p_" + strings.Repeat("a", 36)
	cases := []struct {
		name   string
		mutate func(*connector.Info, *connector.Output)
		want   string
	}{
		{"bad info", func(i *connector.Info, o *connector.Output) { i.Name = "" }, "info"},
		{"gap name", func(i *connector.Info, o *connector.Output) { o.Gaps[0].Name = "Not Valid" }, "gap 0"},
		{"gap reason", func(i *connector.Info, o *connector.Output) { o.Gaps[0].Reason = "A sentence." }, "gap 0"},
		{"count words", func(i *connector.Info, o *connector.Output) { o.Counts = []connector.Count{{What: "Key: 1", N: 1}} }, "count 0"},
		{"gap twice", func(i *connector.Info, o *connector.Output) {
			o.Gaps = append(o.Gaps, connector.Gap{Name: "audit-log", Reason: connector.CodePartial})
		}, "gap 1"},
		{"records left out and no gap", func(i *connector.Info, o *connector.Output) {
			o.Unattributed, i.Gaps, o.Gaps = 1, []string{"always"}, []connector.Gap{{Name: "always", Reason: connector.CodeNotVisible}}
		}, "unattributed"},
		{"records left out, of a connector that does not list the gap", func(i *connector.Info, o *connector.Output) { o.LeaveOut() }, "records-left-out"},
		{"an app on no machine", func(i *connector.Info, o *connector.Output) {
			o.Apps = []connector.App{{Product: "claude-desktop", Device: "ws-0142"}, {Product: "claude-desktop"}}
		}, "app 1"},
		{"observations with no read", func(i *connector.Info, o *connector.Output) { o.Read = 0 }, "read"},
		{"wrong connector", func(i *connector.Info, o *connector.Output) { o.Observations[1].Connector = "other" }, "observation 1: connector"},
		{"wrong role", func(i *connector.Info, o *connector.Output) { o.Observations[0].Role = "risk" }, "observation 0: role"},
		{"schema refuses an observation", func(i *connector.Info, o *connector.Output) { o.Observations[1].Confidence = 500 }, "observation 1: confidence"},
		{"gap that looks like a credential", func(i *connector.Info, o *connector.Output) { o.Gaps[0].Name = secret }, "sources"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			info, out := goodInfo(), goodOut()
			c.mutate(&info, out)
			got := CheckOutput(info, out)
			if len(got) == 0 {
				t.Fatal("no problem found")
			}
			joined := strings.Join(got, "\n")
			if !strings.Contains(joined, c.want) {
				t.Fatalf("problems %q do not mention %q", joined, c.want)
			}
			if strings.Contains(joined, secret) || strings.Contains(joined, "Not Valid") || strings.Contains(joined, "A sentence.") {
				t.Fatalf("a problem repeats a value: %q", joined)
			}
		})
	}
}

func TestCheckOutput_NilOutput(t *testing.T) {
	if got := CheckOutput(goodInfo(), nil); len(got) == 0 {
		t.Fatal("a nil output is a problem")
	}
}
