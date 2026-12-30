package e2e

import (
	"slices"
	"testing"

	"github.com/trustabl/shadow-ai/schema"
)

// checkAppUse: what 1Password lists is tied to the machine and the person the
// other sources know. Cursor on sam's machine is one agent, from Fleet and
// 1Password, with the MCP servers only 1Password reads. Use in a browser is the
// person's, on no machine, and is not sent to a sandbox.
func checkAppUse(t *testing.T, r *schema.Report) {
	t.Helper()
	servers := func(a schema.Agent) (names []string) {
		for _, x := range a.Touches {
			if x.Kind == "mcp_server" {
				names = append(names, x.Value)
			}
		}
		return names
	}
	owned := func(a schema.Agent, person string) bool {
		return a.Owner != nil && a.Owner.Person == person && a.Owner.Via == "device_owner"
	}
	cursor := agentNamed(t, r, "Cursor")
	if !slices.Equal(cursor.Sources, []string{"fleet", "onepassword"}) || !owned(cursor, "sam@corp.test") ||
		!slices.Equal(servers(cursor), []string{"acme/tickets", "github"}) {
		t.Errorf("Cursor: sources %v, owner %+v, MCP servers %v", cursor.Sources, cursor.Owner, servers(cursor))
	}
	listed := map[string]schema.Agent{}
	extensions := 0
	for _, a := range r.Agents {
		if slices.Equal(a.Sources, []string{"onepassword"}) {
			listed[a.Name] = a
		}
		// Chrome lists an extension on sam's machine and names no one. 1Password
		// knows whose machine it is.
		if slices.Equal(a.Sources, []string{"chrome-enterprise"}) && slices.Equal(a.Devices, cursor.Devices) {
			if extensions++; !owned(a, "sam@corp.test") {
				t.Errorf("%s on sam's machine: owner %+v", a.Name, a.Owner)
			}
		}
	}
	if extensions != 1 {
		t.Errorf("%d extensions on sam's machine, want 1", extensions)
	}
	for name, want := range map[string]struct {
		agentType, person string
		machine           bool
		servers           []string
	}{
		"Claude desktop app": {"personal_agent", "sam@corp.test", true, []string{"Google-Drive"}},
		"Claude Code":        {"coding_agent", "dana@corp.test", true, []string{"github"}},
		"Claude":             {"personal_agent", "dana@corp.test", false, nil},
		"Granola":            {"personal_agent", "dana@corp.test", false, nil},
		"ChatGPT":            {"personal_agent", "lee@corp.test", false, nil},
	} {
		a, ok := listed[name]
		if !ok {
			t.Errorf("1Password's %s is not in the report", name)
			continue
		}
		if a.AgentType != want.agentType || !owned(a, want.person) || (len(a.Devices) > 0) != want.machine || !slices.Equal(servers(a), want.servers) {
			t.Errorf("%s: %s of %+v on %v with %v", name, a.AgentType, a.Owner, a.Devices, servers(a))
		}
		if a.Action != "move_to_constrain" {
			t.Errorf("%s: next step %q, want move_to_constrain", name, a.Action)
		}
		if got := slices.Contains(a.NotChecked, "touches"); got != (want.servers == nil) {
			t.Errorf("%s: touches not checked is %v", name, got)
		}
	}
}
