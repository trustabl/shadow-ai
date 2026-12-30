package report

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	"github.com/trustabl/shadow-ai/schema"
)

// changesIn is what the summary says of c: the lines after the agents, up to the next
// one that is about something else.
func changesIn(t *testing.T, r *schema.Report, c *schema.Changes) string {
	t.Helper()
	r.Changes = c
	got := summaryOf(t, r, Written{})
	_, after, ok := strings.Cut(got, "  Low confidence, no id: 1\n")
	block, _, more := strings.Cut(after, "Not checked: owner")
	if !ok || !more {
		t.Fatalf("the summary has other lines:\n%s", got)
	}
	return block
}

func TestSummary_Changes(t *testing.T) {
	const since = "2026-12-14T09:00:00Z"
	support, claude, bot := "dsc_00000000000000a1", "dsc_00000000000000b2", "dsc_00000000000000c3"
	compared := func(change func(*schema.Changes)) *schema.Changes {
		c := &schema.Changes{Status: schema.ChangesCompared, Since: since}
		change(c)
		return c
	}
	for name, tc := range map[string]struct {
		changes *schema.Changes
		want    string
	}{
		"a report that says nothing of it": {nil, ""},
		"the first run": {&schema.Changes{Status: schema.ChangesFirstRun},
			"Since the last run: nothing to compare with yet. The next run says which agents are new, changed or gone.\n"},
		"switched off": {&schema.Changes{Status: schema.ChangesOff},
			"Since the last run: not compared, and nothing is kept to compare with (--no-compare).\n"},
		"no change": {compared(func(*schema.Changes) {}),
			"Since the last run (2026-12-14 09:00 UTC): no agent is new, changed or gone.\n"},
		"no change where it could look": {compared(func(c *schema.Changes) {
			c.NotChecked = []schema.NotCompared{{Source: "okta", Why: schema.WhyFailed, Agents: 1}}
		}), "Since the last run (2026-12-14 09:00 UTC): no agent is new, changed or gone in what could be compared.\n" +
			"  Not checked: 1 agent that earlier runs saw is not in this report and may still be there: okta failed (1).\n"},
		"all of it": {compared(func(c *schema.Changes) {
			c.New = []string{bot, support}
			c.Changed = []schema.ChangedAgent{{ID: claude, Facts: []schema.ChangedFact{
				{Fact: "owner", Was: "sam@corp.test", Now: "dana@corp.test"},
				{Fact: "band", Was: "low", Now: "medium"},
				{Fact: "stage", Was: "observed", Now: "unconstrained"},
				{Fact: "platform", Added: []string{"fleet", "jamf"}, Removed: []string{"okta"}},
				{Fact: "tool", Added: []string{"a", "b", "c", "d", "e"}, Removed: []string{"mail"}},
				{Fact: "mcp_server", Added: []string{"docs"}},
				{Fact: "oauth_scope", Removed: []string{"repo", "user"}},
			}}}
			c.Gone = []schema.GoneAgent{
				{ID: "dsc_00000000000000d4", Name: "Old bot", AgentType: "builder_agent", Band: "low", Sources: []string{"n8n"}, LastSeen: since},
				{ID: "dsc_00000000000000e5", Name: "Codex", AgentType: "coding_agent", Band: "high", Devices: []string{"ws-0142"}, Sources: []string{"endpoint", "fleet"}, LastSeen: "2026-12-01T09:00:00Z"},
			}
			c.NotChecked = []schema.NotCompared{
				{Source: "endpoint", Why: schema.WhyPartial, Agents: 2, Changes: 1},
				{Source: "okta", Why: schema.WhyFailed, Agents: 1},
				{Source: "slack", Why: schema.WhyNoAccount, Agents: 3},
				{Source: "github", Why: schema.WhyNotRead, Changes: 1},
			}
			c.FirstRead = []schema.FirstRead{{Source: "entra", Agents: 2}, {Source: "endpoint", OtherVersion: true, Agents: 1}, {Source: "github", Agents: 1}}
			c.Oldest = "2026-12-02T09:00:00Z"
		}), `Since the last run (2026-12-14 09:00 UTC): 2 new, 1 changed, 2 gone.
  New: dsc_00000000000000a1 support (code_agent), High
  New: dsc_00000000000000c3 Support Bot (builder_agent), Low
  Changed: dsc_00000000000000b2 Claude Code (coding_agent): owner is now dana@corp.test, was sam@corp.test; score is now Medium, was Low; stage is now Unconstrained, was Observed; now also listed by fleet, jamf; no longer listed by okta; tools added: a, b, c and 2 more; tool removed: mail; MCP server added: docs; OAuth scopes removed: repo, user
  Gone: dsc_00000000000000e5 Codex (coding_agent), High, last seen by endpoint, fleet on 2026-12-01
  Gone: dsc_00000000000000d4 Old bot (builder_agent), Low, last seen by n8n on 2026-12-14
  Not checked: 6 agents that earlier runs saw are not in this report and may still be there: endpoint was only partly read (2), okta failed (1), slack does not say which account it read (3).
  Not checked: what changed of 2 agents: endpoint was only partly read (1), github was not read this time (1).
  Not called new: 3 agents, in what no earlier run had read: entra (2), github (1).
  Not called new: 1 agent that was first found after an update and may have been there before: endpoint (1).
  A source that the last run did not read is compared with what it said before, back to 2026-12-02 09:00 UTC.
`},
		"after an update": {compared(func(c *schema.Changes) {
			c.OtherVersion = true
			c.NotChecked = []schema.NotCompared{{Source: "endpoint", Why: schema.WhyOtherVersion, Agents: 1}}
			c.FirstRead = []schema.FirstRead{{Source: "endpoint", OtherVersion: true, Agents: 2}}
		}), `Since the last run (2026-12-14 09:00 UTC): this is the first run after an update, so it cannot say which agents are new, changed or gone. The next run can.
  Not checked: 1 agent that earlier runs saw is not in this report and may still be there: endpoint was last read by another version (1).
  Not called new: 2 agents that were first found after an update and may have been there before: endpoint (2).
`},
		"an owner who came and one who went": {compared(func(c *schema.Changes) {
			c.Changed = []schema.ChangedAgent{
				{ID: claude, Facts: []schema.ChangedFact{{Fact: "owner", Was: "sam@corp.test"}}},
				{ID: support, Facts: []schema.ChangedFact{{Fact: "owner", Now: "dana@corp.test"}}},
			}
		}), `Since the last run (2026-12-14 09:00 UTC): 0 new, 2 changed, 0 gone.
  Changed: dsc_00000000000000a1 support (code_agent): owner is now dana@corp.test, and was not known
  Changed: dsc_00000000000000b2 Claude Code (coding_agent): no owner is known now, was sam@corp.test
`},
	} {
		t.Run(name, func(t *testing.T) {
			if got := changesIn(t, sampleReport(), tc.changes); got != tc.want {
				t.Errorf("got:\n%s--- want ---\n%s", got, tc.want)
			}
		})
	}
}

// Every reason has its words.
func TestSummary_WhyNotCompared(t *testing.T) {
	seen := map[string]bool{}
	for _, why := range schema.ChangeWhys {
		got := changesIn(t, sampleReport(), &schema.Changes{Status: schema.ChangesCompared, Since: "2026-12-14T09:00:00Z",
			NotChecked: []schema.NotCompared{{Source: "okta", Why: why, Agents: 1}}})
		if strings.Contains(got, why+" ") && why != schema.WhyFailed || seen[got] {
			t.Errorf("%s:\n%s", why, got)
		}
		seen[got] = true
	}
}

// The terminal lists the worst ten of each kind. The report has them all.
func TestSummary_ManyChanges(t *testing.T) {
	r := sampleReport()
	c := &schema.Changes{Status: schema.ChangesCompared, Since: "2026-12-14T09:00:00Z"}
	like := r.Agents[2]
	for i := range 12 {
		a := like
		a.ID, a.Name = fmt.Sprintf("dsc_%016x", 100+i), fmt.Sprintf("Bot %02d", i)
		if i == 11 {
			a.Band = "high"
		}
		r.Agents = append(r.Agents, a)
		c.New = append(c.New, a.ID)
		c.Changed = append(c.Changed, schema.ChangedAgent{ID: a.ID, Facts: []schema.ChangedFact{{Fact: "tool", Added: []string{"mail"}}}})
		c.Gone = append(c.Gone, schema.GoneAgent{ID: fmt.Sprintf("dsc_%016x", 200+i), Name: "Gone\x1b[2J", AgentType: "builder_agent", Sources: []string{"n8n"}, LastSeen: c.Since})
	}
	got := changesIn(t, r, c)
	noControl(t, got)
	lines := strings.Split(got, "\n")
	if len(lines) != 1+3*11+1 || !strings.Contains(lines[1], "Bot 11") || !strings.Contains(lines[2], "Bot 00") {
		t.Errorf("the worst is not first, or there are other lines:\n%s", got)
	}
	for i, kind := range []string{"New", "Changed", "Gone"} {
		if want := "  " + kind + ": 2 more in the report"; lines[11*(i+1)] != want {
			t.Errorf("line %q, want %q", lines[11*(i+1)], want)
		}
	}
	// A gone agent whose score was not known.
	if !strings.Contains(got, "Gone?[2J (builder_agent), last seen by n8n on 2026-12-14\n") {
		t.Errorf("a gone agent with no band:\n%s", got)
	}
}

// With --new-only the gate says what it counted, and why an agent counts that may not
// be new.
func TestGate_NewOnly(t *testing.T) {
	a := sampleReport().Agents[0]
	for name, tc := range map[string]struct {
		met   []schema.Agent
		scope GateScope
		want  string
	}{
		"every agent":     {nil, GateScope{}, ""},
		"none":            {nil, GateScope{NewOnly: true}, "Counted: agents that no earlier run saw (--new-only).\n"},
		"with a base":     {nil, GateScope{NewOnly: true, Base: true}, "Counted: agents in the local repos by --base, and others that no earlier run saw (--new-only).\n"},
		"the first run":   {nil, GateScope{NewOnly: true, FirstRun: true}, "Counted: every agent, because there is no earlier run to compare with (--new-only).\n"},
		"first with base": {nil, GateScope{NewOnly: true, Base: true, FirstRun: true}, "Counted: agents in the local repos by --base, and every other one, because there is no earlier run to compare with (--new-only).\n"},
		"not surely new": {[]schema.Agent{a, a, a, a}, GateScope{NewOnly: true, FirstRead: 1, Updated: 2},
			"Counted: agents that no earlier run saw (--new-only).\n" +
				"  1 of them may not be new: no earlier run had looked where it is.\n" +
				"  2 of them may not be new: they were first found after an update.\n"},
		"the other numbers": {[]schema.Agent{a, a, a}, GateScope{NewOnly: true, FirstRead: 2, Updated: 1},
			"Counted: agents that no earlier run saw (--new-only).\n" +
				"  2 of them may not be new: no earlier run had looked where they are.\n" +
				"  1 of them may not be new: it was first found after an update.\n"},
	} {
		t.Run(name, func(t *testing.T) {
			var plain, b bytes.Buffer
			if err := Gate(&plain, "high", tc.met, GateScope{}); err != nil {
				t.Fatal(err)
			}
			if err := Gate(&b, "high", tc.met, tc.scope); err != nil {
				t.Fatal(err)
			}
			if got, ok := strings.CutPrefix(b.String(), plain.String()); !ok || got != tc.want {
				t.Errorf("got:\n%s--- want at the end ---\n%s", b.String(), tc.want)
			}
		})
	}
}
