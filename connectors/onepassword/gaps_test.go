package onepassword_test

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connector/connectortest"
	"github.com/trustabl/shadow-ai/connectors/onepassword"
	"github.com/trustabl/shadow-ai/connectors/onepassword/onepasswordtest"
	"github.com/trustabl/shadow-ai/schema"
)

const usagesPath = "/insights/ai/apps/claude/person_usages"

// A machine is registered to a person or to no one. Only a person 1Password
// names without an address is an owner who was not read.
func TestSync_NoOwner(t *testing.T) {
	out := sync(t, newSetup(t, func(f *onepasswordtest.Fake) {
		f.Devices[0]["registered_owner_info"] = nil
		for _, rows := range f.Connections {
			for _, c := range rows {
				if c["device"].(row)["identifier"] == "501" {
					c["person"], c["person_name"] = nil, nil
				}
			}
		}
		f.People[1]["email"] = "" // dana
	}))
	for _, id := range []string{"app/claude/device/501", "tool/cursor/device/501", "tool/claude/device/502", "app/claude/person/32"} {
		if o := find(t, out, id); o.Person != "" || o.Evidence["person_roles"] != nil {
			t.Errorf("%s names %q", id, o.Person)
		}
	}
	if _, has := devices(out)["sam-s-macbook-pro"].Attributes["owner"]; has {
		t.Error("a machine registered to no one has an owner")
	}
	want := []string{"device-mdm:onepassword:502", "platform:onepassword:app/claude/person/32", "platform:onepassword:app/granola/person/32"}
	if !slices.Equal(out.OwnerNotRead, want) {
		t.Errorf("owners not read %v, want %v", out.OwnerNotRead, want)
	}
	// The key that says so is one the agent holds.
	if o := find(t, out, "app/claude/person/32"); !slices.Contains(o.Keys, want[1]) {
		t.Errorf("keys %v", o.Keys)
	}
	// sam still uses both apps, and nothing says it is on that machine.
	for _, id := range []string{"app/claude/person/31", "tool/cursor/person/31"} {
		if o := find(t, out, id); o.Person != "sam@corp.test" {
			t.Errorf("%s names %q, want sam", id, o.Person)
		}
	}
}

// People name MCP servers. A name with spaces is kept in the form a touch
// takes, an address is kept as its host, and a path on a machine is left out and
// counted.
func TestSync_ServerNames(t *testing.T) {
	out := sync(t, newSetup(t, func(f *onepasswordtest.Fake) {
		rows := f.Connections["github"]
		for _, name := range []string{
			"https://mcp.corp.test/" + onepasswordtest.Private + "?key=" + onepasswordtest.Private,
			"/Users/" + onepasswordtest.Private + "/server.js",
		} {
			f.Servers = append(f.Servers, row{"server_name": name, "connections_count": 1})
			f.Connections[name] = rows[1:]
		}
	}))
	if got := gapCodes(out); !maps.Equal(got, map[string]string{connector.GapValuesLeftOut: connector.CodeValuesLeftOut}) {
		t.Errorf("gaps %v", got)
	}
	if got, _ := find(t, out, "tool/claude/device/502").Evidence["connectors"].([]string); !slices.Equal(got, []string{"mcp:github", "mcp:mcp.corp.test"}) {
		t.Errorf("MCP servers %v", got)
	}
	noPrivateValue(t, out)
}

// Two machines with one name are two machines: 1Password's id, the serial and
// the UUID tell them apart.
func TestSync_MachinesWithOneName(t *testing.T) {
	out := sync(t, newSetup(t, func(f *onepasswordtest.Fake) {
		f.Devices[1]["name"] = f.Devices[0]["name"]
		f.Connections["acme/tickets"] = append(f.Connections["acme/tickets"], row{
			"person": row{"identifier": "32"}, "device": row{"identifier": "502"}, "host_app_slug": "cursor", "host_app_name": "Cursor",
			"host_app_status": "discovered", "interaction_surface": "Desktop app", "last_detected": "2026-01-15T08:00:00Z",
		})
	}))
	var owners []string
	for _, a := range correlated(t, map[string]*connector.Output{onepassword.ID: out}).Agents {
		if a.Name == "Cursor" && a.Owner != nil {
			owners = append(owners, a.Owner.Person)
		}
	}
	slices.Sort(owners)
	if !slices.Equal(owners, []string{"dana@corp.test", "sam@corp.test"}) {
		t.Errorf("Cursor is owned by %v, want one on dana's machine and one on sam's", owners)
	}
}

// What is on a machine with no name the report takes, or on one whose record was
// not read, is still listed, each app told by 1Password's id for the machine.
func TestSync_MachineWithNoName(t *testing.T) {
	out := sync(t, newSetup(t, func(f *onepasswordtest.Fake) {
		f.Devices[0]["name"] = "パソコン"
		f.Devices = f.Devices[:1]
	}))
	if got := devices(out); len(got) != 0 {
		t.Errorf("machines %v", got)
	}
	for id, keys := range map[string]int{"tool/cursor/device/501": 3, "app/claude/device/501": 3, "tool/claude/device/502": 1} {
		o := find(t, out, id)
		if o.Source != "saas:onepassword" || o.Fingerprint != "platform:onepassword:"+id || len(o.Keys) != keys {
			t.Errorf("%s: source %s, fingerprint %s, keys %v", id, o.Source, o.Fingerprint, o.Keys)
		}
	}
	found := correlated(t, map[string]*connector.Output{onepassword.ID: out})
	if len(found.Agents) != 6 || len(found.Unlisted) != 0 {
		t.Errorf("%d agents and %d left out, want 6 and none", len(found.Agents), len(found.Unlisted))
	}
}

// A machine and a person that another source also found are one machine and one
// person.
func TestSync_JoinsOtherSources(t *testing.T) {
	out := sync(t, newSetup(t, nil))
	mac := devices(out)["sam-s-macbook-pro"]
	hashed := slices.DeleteFunc(slices.Clone(mac.Keys), func(k string) bool {
		return !strings.HasPrefix(k, "device-serial:") && !strings.HasPrefix(k, "device-uuid:")
	})
	seen := "2026-01-15T08:00:00Z"
	fleet := &connector.Output{Observations: []schema.Observation{
		{Kind: schema.KindDevice, Role: schema.RoleFound, Source: "device:sams-macbook-pro.local", ObservedAt: seen, Confidence: 90,
			Evidence: schema.Evidence{"kind": "api_record", "provider": "fleet", "endpoint": "/hosts", "record_id": "201"},
			Keys:     append(slices.Clone(hashed), "device-name:sams-macbook-pro.local"), Attributes: schema.Attributes{"device": "sams-macbook-pro.local"}},
		{Kind: schema.KindAgent, Role: schema.RoleFound, Source: "device:sams-macbook-pro.local", ObservedAt: seen, Layer: 2,
			AgentType: "coding_agent", Name: "Cursor", Fingerprint: "process:cursor", Confidence: 90,
			Evidence: schema.Evidence{"kind": "process", "process": "cursor"},
			Keys:     append(slices.Clone(hashed), "device-name:sams-macbook-pro.local")},
	}}
	n := 0
	for _, a := range correlated(t, map[string]*connector.Output{onepassword.ID: out, "fleet": fleet}).Agents {
		if a.Name != "Cursor" {
			continue
		}
		n++
		// Each source has its own name for the one machine.
		if !slices.Equal(a.Sources, []string{"fleet", "onepassword"}) || !slices.Equal(a.Devices, []string{"sam-s-macbook-pro", "sams-macbook-pro.local"}) {
			t.Errorf("Cursor: sources %v, machines %v", a.Sources, a.Devices)
		}
		if a.Owner == nil || a.Owner.Person != "sam@corp.test" || a.Owner.Via != "device_owner" {
			t.Errorf("Cursor: owner %+v", a.Owner)
		}
	}
	if n != 1 {
		t.Errorf("%d agents named Cursor, want one from both sources", n)
	}
}

// 1Password lists the ten surfaces used most, so the counts say when there was
// use outside a browser that no surface tells of.
func TestSync_UseOnlyInCounts(t *testing.T) {
	out := sync(t, newSetup(t, func(f *onepasswordtest.Fake) {
		lee := f.Usages["chatgpt"][0]
		lee["desktop_usage_count"] = 4
		dana := f.Usages["granola"][0]
		dana["top_interaction_surfaces"], dana["browser_visits_count"] = []any{}, 2
		sam := f.Usages["cursor"][0]
		sam["top_interaction_surfaces"], sam["desktop_usage_count"] = nil, nil
		f.Connections["acme/tickets"], f.Connections["github"] = nil, f.Connections["github"][1:]
		// Counted, and tied to no person.
		f.Apps = append(f.Apps,
			row{"slug": "poe", "app_name": "Poe", "app_status": "discovered", "people_count": 0, "total_usage_count": 3, "browser_visits_count": 3},
			row{"slug": "windsurf", "app_name": "Windsurf", "app_status": "discovered", "people_count": 0, "total_usage_count": 501, "browser_visits_count": 1, "desktop_usage_count": 500})
	}))
	for id, ways := range map[string][]string{
		"app/chatgpt/person/33": {"browser"}, "app/granola/person/32": {"browser"}, "tool/cursor/person/31": nil, "app/poe": {"browser"},
		// One visit to the website does not hide the program.
		"app/windsurf": {"browser"}, "tool/windsurf": nil,
	} {
		if got, _ := find(t, out, id).Evidence["channels"].([]string); !slices.Equal(got, ways) {
			t.Errorf("%s: used through %v, want %v", id, got, ways)
		}
	}
	if o := find(t, out, "tool/windsurf"); o.AgentType != "coding_agent" {
		t.Errorf("Windsurf is a %s", o.AgentType)
	}
	var unnamed []string
	for _, id := range []string{"app/poe", "app/windsurf", "tool/windsurf"} {
		o := find(t, out, id)
		if unnamed = append(unnamed, o.Fingerprint); o.Person != "" {
			t.Errorf("%s names %q", id, o.Person)
		}
	}
	if !slices.Equal(out.OwnerNotRead, unnamed) {
		t.Errorf("owners not read %v, want %v", out.OwnerNotRead, unnamed)
	}
}

// Claude and Claude Code are two apps and one tool on the command line. The
// mark that asks for the most attention is the tool's, whichever app is listed
// first and whether the tool is on a machine or known from use alone.
func TestSync_TwoAppsOneTool(t *testing.T) {
	for _, tc := range []struct{ claude, code, want string }{
		{"accepted", "rejected", "rejected"},
		{"rejected", "accepted", "rejected"},
		{"accepted", "discovered", "discovered"},
		{"ignored", "accepted", "accepted"},
	} {
		for _, id := range []string{"tool/claude/device/502", "tool/claude/person/32"} {
			out := sync(t, newSetup(t, func(f *onepasswordtest.Fake) {
				f.Apps[0]["app_status"] = tc.claude
				f.Apps = append(f.Apps, row{"slug": "claude-code", "app_name": "Claude Code", "app_status": tc.code, "people_count": 1, "total_usage_count": 7})
				f.Usages["claude-code"] = []map[string]any{f.Usages["claude"][1]}
				rows := f.Connections["github"]
				if id == "tool/claude/person/32" {
					f.Connections["github"] = rows[:1]
					return
				}
				second := maps.Clone(rows[1])
				rows[1]["host_app_status"] = tc.claude
				second["host_app_slug"], second["host_app_name"], second["host_app_status"] = "claude-code", "Claude Code", tc.code
				f.Connections["github"] = append(rows, second)
			}))
			if got := find(t, out, id).Evidence["status"]; got != tc.want {
				t.Errorf("Claude %s, Claude Code %s: %s is %v, want %s", tc.claude, tc.code, id, got, tc.want)
			}
		}
	}
}

// One list that fails costs what it holds and no more, and is named.
func TestSync_OneListFails(t *testing.T) {
	for path, tc := range map[string]struct {
		status      int
		gap, reason string
		agents      []string
		machines    int
		people      int
	}{
		"/insights/ai/apps": {500, onepassword.GapApps, connector.CodeProviderError,
			[]string{"app/claude/device/501", "tool/claude/device/502", "tool/cursor/device/501"}, 2, 2},
		"/insights/ai/integrations": {500, onepassword.GapServers, connector.CodeProviderError,
			[]string{"app/chatgpt/person/33", "app/claude/person/31", "app/claude/person/32", "app/granola/person/32", "tool/claude/person/32", "tool/cursor/person/31"}, 0, 3},
		"/insights/ai/integrations/github/connections": {404, onepassword.GapConnections, connector.CodeProviderError,
			[]string{"app/chatgpt/person/33", "app/claude/device/501", "app/claude/person/32", "app/granola/person/32", "tool/claude/person/32", "tool/cursor/device/501"}, 1, 3},
		usagesPath: {403, onepassword.GapAppPeople, connector.CodeMissingPermission,
			[]string{"app/chatgpt/person/33", "app/claude/device/501", "app/granola/person/32", "tool/claude/device/502", "tool/cursor/device/501"}, 2, 3},
		"/people": {403, onepassword.GapPeople, connector.CodeMissingPermission,
			[]string{"app/chatgpt/person/33", "app/claude/device/501", "app/claude/person/32", "app/granola/person/32", "tool/claude/device/502", "tool/cursor/device/501"}, 2, 0},
		"/devices": {403, onepassword.GapMachines, connector.CodeMissingPermission,
			[]string{"app/chatgpt/person/33", "app/claude/device/501", "app/claude/person/32", "app/granola/person/32", "tool/claude/device/502", "tool/cursor/device/501"}, 0, 3},
	} {
		t.Run(strings.TrimPrefix(path, "/"), func(t *testing.T) {
			out := sync(t, newSetup(t, func(f *onepasswordtest.Fake) {
				if path == "/insights/ai/integrations" || path == "/insights/ai/apps" {
					// Refused itself, with what is below it still answered.
					f.RefuseList = map[string]int{path: tc.status}
					return
				}
				f.Refuse = map[string]int{path: tc.status}
			}))
			if got := gapCodes(out); !maps.Equal(got, map[string]string{tc.gap: tc.reason}) {
				t.Errorf("gaps %v, want %s with %s", got, tc.gap, tc.reason)
			}
			if got := agentIDs(out); !slices.Equal(got, tc.agents) {
				t.Errorf("agents %v, want %v", got, tc.agents)
			}
			if len(devices(out)) != tc.machines || len(addresses(out)) != tc.people {
				t.Errorf("%d machines and %d people, want %d and %d", len(devices(out)), len(addresses(out)), tc.machines, tc.people)
			}
		})
	}
}

// A refusal of AI Insights as a whole is a named gap that fails the pass, never
// a pass that found nothing. A refused key is told from a plan without it.
func TestSync_Refusals(t *testing.T) {
	for name, tc := range map[string]struct {
		refuse      map[string]int
		gap, reason string // blank when the key itself is refused
		problem     string
	}{
		"not in the plan":          {map[string]int{"/insights": 403}, onepassword.GapRefused, connector.CodeNotLicensed, connector.CodeNotLicensed},
		"disabled for the account": {map[string]int{"/insights": 401}, onepassword.GapRefused, connector.CodeNotLicensed, connector.CodeNotLicensed},
		"not turned on":            {map[string]int{"/insights": 400}, onepassword.GapOff, connector.CodeNotLicensed, connector.CodeNotLicensed},
		"the key is refused":       {map[string]int{"/insights": 401, "/whoami": 401}, "", "", connector.CodeCredentialRefused},
		"1Password fails":          {map[string]int{"/insights": 500}, onepassword.GapApps, connector.CodeProviderError, connector.CodeProviderError},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSetup(t, func(f *onepasswordtest.Fake) { f.Refuse = tc.refuse })
			r := connector.Runner{Client: connectortest.Options(), Endpoints: s.in.Endpoints}
			results, err := r.Run(context.Background(), []connector.Job{{Connector: onepassword.New(), Credential: map[string]string{"api_key": key}}})
			if err != nil {
				t.Fatal(err)
			}
			res := results[0]
			if res.Status != connector.StatusFailed || res.Problem == nil || res.Problem.Code != tc.problem {
				t.Fatalf("status %q, problem %+v; want failed with %s", res.Status, res.Problem, tc.problem)
			}
			gaps := map[string]string{}
			for _, g := range res.Gaps {
				gaps[g.Name] = g.Reason
			}
			if tc.gap != "" && gaps[tc.gap] != tc.reason {
				t.Errorf("gaps %v, want %s with %s", gaps, tc.gap, tc.reason)
			}
			if res.Output != nil && len(res.Output.Observations) != 0 {
				t.Errorf("observations %v", res.Output.Observations)
			}
		})
	}
}

// An account with AI Insights on and no AI app in use was read, and found
// nothing: that is not a failure.
func TestSync_NothingInUse(t *testing.T) {
	s := newSetup(t, func(f *onepasswordtest.Fake) { f.Apps, f.Servers = nil, nil })
	out := sync(t, s)
	if len(out.Observations) != 0 || len(out.Gaps) != 0 || out.Read != 2 {
		t.Errorf("%d observations, gaps %v, read %d", len(out.Observations), out.Gaps, out.Read)
	}
	// People and machines are read only to name what was found.
	if got := s.fake.Requests(); len(got) != 2 {
		t.Errorf("requests %v", got)
	}
}

// A pass stops asking when 1Password keeps failing, so it does not spend its
// time on answers that will not come.
func TestSync_StopsAfterFailuresInARow(t *testing.T) {
	s := newSetup(t, func(f *onepasswordtest.Fake) {
		f.Refuse = map[string]int{}
		for i := range 9 {
			slug := "app-" + strconv.Itoa(i)
			f.Apps = append(f.Apps, row{"slug": slug, "app_name": slug, "people_count": 1, "total_usage_count": 1, "desktop_usage_count": 1})
			f.Refuse["/insights/ai/apps/"+slug+"/person_usages"] = 403
		}
	})
	out := sync(t, s)
	if gapCodes(out)[onepassword.GapAppPeople] != connector.CodeMissingPermission {
		t.Errorf("gaps %v", out.Gaps)
	}
	asked := 0
	for _, r := range s.fake.Requests() {
		if strings.HasPrefix(r, "GET /insights/ai/apps/app-") {
			asked++
		}
	}
	if asked != 3 {
		t.Errorf("asked for %d of the 9 that fail, want 3", asked)
	}
	// An app that is in use is listed even when its people could not be read.
	if o := find(t, out, "app/app-8"); o.Confidence != 60 || !slices.Contains(out.OwnerNotRead, o.Fingerprint) {
		t.Errorf("%+v, owners not read %v", o, out.OwnerNotRead)
	}
}

// Only the key fails a pass that is under way. Everything else in an answer
// that the API does not document is named and passed over.
func TestSync_OddAnswers(t *testing.T) {
	demo := onepasswordtest.Demo(key, connectortest.Now)
	for name, tc := range map[string]struct {
		path, body string
		gap        string
	}{
		"no list":            {"/people", `{"error":"maintenance"}`, onepassword.GapPeople},
		"no pages":           {"/people", `{"data":[]}`, onepassword.GapPeople},
		"the same page":      {"/people", `{"data":[],"pagination":{"next_cursor":"again"}}`, onepassword.GapPeople},
		"an odd record":      {"/people", `{"data":[7,{"id":"31","email":"sam@corp.test"}],"pagination":{"next_cursor":""}}`, onepassword.GapPeople},
		"a machine, no id":   {"/devices", `{"data":[{"name":"x"}],"pagination":{"next_cursor":""}}`, onepassword.GapMachines},
		"an app with no id":  {"/insights/ai/apps", `{"data":[{"app_name":"x"}],"pagination":{"next_cursor":""}}`, onepassword.GapApps},
		"numbers for ids":    {"/people", `{"data":[{"id":31,"email":"sam@corp.test"},{"id":32,"email":"dana@corp.test"},{"id":33,"email":"lee@corp.test"}],"pagination":{"next_cursor":""}}`, ""},
		"a cursor of null":   {"/people", `{"data":[],"pagination":{"next_cursor":null}}`, ""},
		"more than is known": {"/people", `{"data":[{"id":"31","email":"sam@corp.test","new":{"a":[1]}}],"pagination":{"next_cursor":"","new":1}}`, ""},
	} {
		t.Run(name, func(t *testing.T) {
			real := demo.Handler()
			s := serve(t, demo, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == tc.path {
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(tc.body))
					return
				}
				real.ServeHTTP(w, r)
			}))
			out := sync(t, s)
			want := map[string]string{}
			if tc.gap != "" {
				want[tc.gap] = connector.CodeProviderError
			}
			if got := gapCodes(out); !maps.Equal(got, want) {
				t.Errorf("gaps %v, want %v", got, want)
			}
			if name == "an odd record" || name == "numbers for ids" {
				if o := find(t, out, "tool/cursor/device/501"); o.Person != "sam@corp.test" {
					t.Errorf("the good record beside it names %q", o.Person)
				}
			}
		})
	}
}

// Local paths, repositories, device notes, usernames, names of people and
// picture addresses are never kept, and neither is the key.
func TestSync_KeepsNoPrivateValues(t *testing.T) {
	noPrivateValue(t, sync(t, newSetup(t, nil)))
}

func noPrivateValue(t *testing.T, out *connector.Output) {
	t.Helper()
	raw, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{onepasswordtest.Private, onepasswordtest.DemoSerial, onepasswordtest.DemoUUID, "/Users/", "images.example.com", key} {
		if strings.Contains(string(raw), v) {
			t.Errorf("the output holds %q", v)
		}
	}
}
