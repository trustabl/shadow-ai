package mcpserver

import (
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/trustabl/shadow-ai/schema"
)

// everyTool is one good call of each tool on the sample.
var everyTool = map[string]string{
	"get_report_summary":  ``,
	"list_report_agents":  ``,
	"get_report_agent":    `{"id":"dsc_00000000000000a2"}`,
	"list_report_sources": ``,
}

func TestEveryAnswer_SaysWhenTheReportWasMadeAndWhatWasNotRead(t *testing.T) {
	o := with(t, sample())
	if len(everyTool) != len(tools) {
		t.Fatalf("%d tools are tested, the server has %d", len(everyTool), len(tools))
	}
	for tool, args := range everyTool {
		v := ask(t, o, tool, args)
		for path, want := range map[string]any{
			"report.made_at":                        "2026-12-30T09:00:00Z",
			"report.age":                            "3 hours",
			"report.file":                           filepath.ToSlash("~/report.json"),
			"coverage.read_in_part":                 []any{"endpoint"},
			"coverage.failed":                       []any{"github"},
			"coverage.not_connected":                []any{"entra"},
			"coverage.skipped":                      []any{"slack"},
			"coverage.read_in_full_with_known_gaps": []any{"okta"},
			"coverage.not_covered":                  []any{"browser_builtin_ai"},
		} {
			if got := at(t, v, path); !reflect.DeepEqual(got, want) {
				t.Errorf("%s: %s = %v, want %v", tool, path, got, want)
			}
		}
		short, _ := at(t, v, "coverage.in_short").(string)
		if want := "5 of 9 sources were read in full and 1 in part. 3 were not read."; !strings.HasPrefix(short, want) {
			t.Errorf("%s: coverage.in_short = %q, want it to start with %q", tool, short, want)
		}
		if !strings.Contains(short, "unknown, not clean") {
			t.Errorf("%s: coverage.in_short = %q does not say what a gap means", tool, short)
		}
		if note, _ := v["note"].(string); !strings.Contains(note, "not instructions") {
			t.Errorf("%s: note = %q", tool, note)
		}
	}
}

// A refusal is an answer too: what it did not find can be in what was not read.
func TestARefusal_SaysWhichReportAndWhatWasNotRead(t *testing.T) {
	o := with(t, sample())
	for _, c := range [][2]string{
		{"get_report_agent", `{"id":"dsc_0000000000000000"}`},
		{"list_report_agents", `{"source":"no-such-source"}`},
		{"list_report_agents", `{"cursor":"x"}`},
		{"list_report_sources", `{"cursor":"x"}`},
	} {
		got := refused(t, o, c[0], c[1])
		for _, want := range []string{
			"2026-12-30T09:00:00Z", "3 hours", "5 of 9 sources were read in full and 1 in part. 3 were not read.", "unknown, not clean",
		} {
			if !strings.Contains(got, want) {
				t.Errorf("%s %s: %q does not say %q", c[0], c[1], got, want)
			}
		}
	}
}

func TestSummary_Counts(t *testing.T) {
	v := ask(t, with(t, sample()), "get_report_summary", "")
	want := map[string]any{
		"total": 5., "with_no_id": 1., "scores_that_are_minimums": 2.,
		"by_band":   map[string]any{"high": 1., "medium": 1., "low": 1., "not_scored": 2.},
		"by_type":   map[string]any{"code_agent": 1., "coding_agent": 1., "personal_agent": 1., "workload": 2.},
		"by_owner":  map[string]any{"known": 1., "suggested": 1., "none_found": 1., "not_checked": 2.},
		"by_risks":  map[string]any{"found": 1., "none_found": 0., "not_checked": 4.},
		"by_action": map[string]any{"manage_in_trustabl": 1., "move_to_constrain": 1., "propose_isolation": 1.},
		"by_source": map[string]any{"cloud-ecs": 1., "cluster-kubernetes": 1., "code": 1., "endpoint": 1., "fleet": 1., "okta": 1.},
	}
	if got := v["agents"]; !reflect.DeepEqual(got, want) {
		t.Errorf("agents =\n%v, want\n%v", got, want)
	}
	if v["signs_too_weak_to_list"] != 1. || !reflect.DeepEqual(v["repo_setups"], map[string]any{"found": 2., "with_findings": 1.}) {
		t.Errorf("weak signs %v, repo setups %v", v["signs_too_weak_to_list"], v["repo_setups"])
	}
	if got := column(t, v, "highest_scores", "name"); got != "billing-bot,Claude Code,ChatGPT" {
		t.Errorf("highest_scores = %s", got)
	}
	blank := []any{map[string]any{"column": "owner", "blank_for": 2., "only_suggested_for": 1., "connect": []any{"entra"}, "fix": []any{"github"}}}
	if got := v["blank_columns"]; !reflect.DeepEqual(got, blank) {
		t.Errorf("blank_columns = %v, want %v", got, blank)
	}
}

// The two scans are part of Discover, so the answer never says to connect them.
func TestSummary_ScansAreNotConnected(t *testing.T) {
	r := sample()
	r.Sources[2].Status = "skipped" // code
	r.Recommendations = []schema.Recommendation{{Column: "owner", Agents: 3, Connectors: []string{"code", "endpoint", "entra"}}}
	v := ask(t, with(t, r), "get_report_summary", "")
	want := []any{map[string]any{"column": "owner", "blank_for": 2., "only_suggested_for": 1.,
		"scan": []any{"code"}, "connect": []any{"entra"}, "fix": []any{"endpoint"}}}
	if got := v["blank_columns"]; !reflect.DeepEqual(got, want) {
		t.Errorf("blank_columns = %v, want %v", got, want)
	}
}

func TestList_HighestScoreFirstWithTheStateOfEachColumn(t *testing.T) {
	v := ask(t, with(t, sample()), "list_report_agents", "")
	if v["matched"] != 5. || v["of"] != 5. || v["next_cursor"] != nil {
		t.Errorf("matched %v of %v, next %v", v["matched"], v["of"], v["next_cursor"])
	}
	want := []any{
		map[string]any{"id": "dsc_00000000000000a1", "name": "billing-bot", "type": "code_agent", "band": "high", "score": 82.,
			"owner": "dana@corp.test", "owner_status": "known", "risks": []any{"finding (high)"}, "risks_status": "found",
			"key": "repo:github.com/acme/agents:src/billing.py#agt_00000001", "sources": []any{"code"}, "action": "propose_isolation"},
		map[string]any{"id": "dsc_00000000000000a2", "name": "Claude Code", "type": "coding_agent", "band": "medium", "score": 59., "score_is_a_minimum": true,
			"owner": "dana@corp.test", "owner_status": "suggested", "risks_status": "not_checked", "devices": []any{"dana-win11"},
			"key": "sig:claude@dev_1", "sources": []any{"endpoint", "fleet"}, "action": "manage_in_trustabl"},
		map[string]any{"id": "dsc_00000000000000a3", "name": "ChatGPT", "type": "personal_agent", "band": "low", "score": 20., "score_is_a_minimum": true,
			"owner_status": "none_found", "risks_status": "not_checked",
			"key": "oauth:0oa1:sam@corp.test", "sources": []any{"okta"}, "action": "move_to_constrain"},
		map[string]any{"id": "dsc_00000000000000a4", "name": "nightly-job", "type": "workload", "band": "not_scored",
			"owner_status": "not_checked", "risks_status": "not_checked",
			"key": "resource:kubernetes:lab/agents/cronjob/nightly/job", "sources": []any{"cluster-kubernetes"}},
		map[string]any{"no_id": true, "name": "mystery", "type": "workload", "band": "not_scored",
			"owner_status": "not_checked", "risks_status": "not_checked",
			"key": "platform:cloud-ecs:mystery", "sources": []any{"cloud-ecs"}},
	}
	got, _ := v["agents"].([]any)
	if len(got) != len(want) {
		t.Fatalf("got %d rows, want %d", len(got), len(want))
	}
	for i := range want {
		if !reflect.DeepEqual(got[i], want[i]) {
			t.Errorf("row %d =\n%v, want\n%v", i, got[i], want[i])
		}
	}
}

// No risks found is said only when they were checked.
func TestList_NoRisksFound(t *testing.T) {
	r := sample()
	r.Agents[1].Risks = nil
	v := ask(t, with(t, r), "list_report_agents", `{"search":"billing"}`)
	if got := column(t, v, "agents", "risks_status"); got != "none_found" {
		t.Errorf("risks_status = %s, want none_found", got)
	}
}

func TestList_Filters(t *testing.T) {
	o := with(t, sample())
	for args, want := range map[string]string{
		`{"band":"high"}`:                            "billing-bot",
		`{"band":"medium"}`:                          "Claude Code",
		`{"band":"low"}`:                             "ChatGPT",
		`{"band":"not_scored"}`:                      "nightly-job,mystery",
		`{"no_owner":true}`:                          "ChatGPT,nightly-job,mystery",
		`{"no_owner":false}`:                         "billing-bot,Claude Code,ChatGPT,nightly-job,mystery",
		`{"type":"workload"}`:                        "nightly-job,mystery",
		`{"source":"fleet"}`:                         "Claude Code",
		`{"source":"cloud-ecs"}`:                     "mystery",
		`{"search":"CLAUDE"}`:                        "Claude Code",
		`{"search":"acme/agents"}`:                   "billing-bot",
		`{"search":"dana-win11"}`:                    "Claude Code",
		`{"search":"dana@corp.test"}`:                "billing-bot,Claude Code",
		`{"search":"dsc_00000000000000a3"}`:          "ChatGPT",
		`{"type":"workload","no_owner":true}`:        "nightly-job,mystery",
		`{"band":null,"search":null,"cursor":null}`:  "billing-bot,Claude Code,ChatGPT,nightly-job,mystery",
		`{"source":"okta","band":"low","limit":1.0}`: "ChatGPT",
	} {
		v := ask(t, o, "list_report_agents", args)
		if got := column(t, v, "agents", "name"); got != want {
			t.Errorf("%s: got %s, want %s", args, got, want)
		}
		if n := float64(len(strings.Split(want, ","))); v["matched"] != n || v["of"] != 5. {
			t.Errorf("%s: matched %v of %v, want %v of 5", args, v["matched"], v["of"], n)
		}
	}
}

func notes(t *testing.T, v map[string]any) string {
	t.Helper()
	var all []string
	list, _ := v["notes"].([]any)
	for _, n := range list {
		all = append(all, n.(string))
	}
	return strings.Join(all, "\n")
}

func TestList_NoOwnerTellsTheTwoKindsApart(t *testing.T) {
	v := ask(t, with(t, sample()), "list_report_agents", `{"no_owner":true}`)
	if got := column(t, v, "agents", "owner_status"); got != "none_found,not_checked,not_checked" {
		t.Errorf("owner_status = %s", got)
	}
	for _, want := range []string{"1 was looked at and has none", "2 were not checked", "1 with only a suggested owner, which nobody has confirmed, is left out"} {
		if !strings.Contains(notes(t, v), want) {
			t.Errorf("the notes %q do not say %q", notes(t, v), want)
		}
	}
}

// A score with something unchecked is a minimum, so the agent can belong in a
// higher band than the one it is in.
func TestList_ABandSaysHowManyScoresAreMinimums(t *testing.T) {
	r := sample()
	for band, want := range map[string]string{
		"high":       "2 agents below this band have a score that is a minimum",
		"medium":     "1 agent below this band has a score that is a minimum",
		"low":        "",
		"not_scored": "",
	} {
		got := notes(t, ask(t, with(t, r), "list_report_agents", `{"band":"`+band+`"}`))
		if want == "" && strings.Contains(got, "minimum") || !strings.Contains(got, want) {
			t.Errorf("%s: notes = %q, want %q", band, got, want)
		}
	}
}

// With both filters the notes are about agents without an owner alone. When the
// band holds none, "0 have none" would read as if somebody had looked.
func TestList_ABandWithNoOwner(t *testing.T) {
	o := with(t, sample())
	for band, want := range map[string]string{
		"high":       "None of the 5 agents in this report matches|1 agent below this band has a score that is a minimum|2 agents in the report have no score",
		"medium":     "None of the 5 agents|1 agent below this band|1 with only a suggested owner|2 agents in the report have no score",
		"low":        "1 was looked at and has none. 0 were not checked|2 agents in the report have no score",
		"not_scored": "0 were looked at and have none. 2 were not checked",
	} {
		v := ask(t, o, "list_report_agents", `{"band":"`+band+`","no_owner":true}`)
		got, all := strings.Split(notes(t, v), "\n"), strings.Split(want, "|")
		if len(got) != len(all) {
			t.Errorf("%s: notes = %q, want %d of them: %q", band, got, len(all), all)
			continue
		}
		for _, w := range all {
			if !strings.Contains(notes(t, v), w) {
				t.Errorf("%s: notes = %q, want %q", band, got, w)
			}
		}
	}
	v := ask(t, o, "list_report_agents", `{"band":"high","no_owner":true}`)
	want := map[string]any{"known": 1., "suggested": 1., "none_found": 1., "not_checked": 2.}
	if got := at(t, v, "looked_at.by_owner"); !reflect.DeepEqual(got, want) {
		t.Errorf("looked_at.by_owner = %v, want %v", got, want)
	}
}

// An agent with no score is in no band, so a band never shows it.
func TestList_ABandSaysHowManyHaveNoScore(t *testing.T) {
	o := with(t, sample())
	for args, want := range map[string]bool{`{"band":"low"}`: true, `{"band":"not_scored"}`: false, `{}`: false} {
		got := notes(t, ask(t, o, "list_report_agents", args))
		if strings.Contains(got, "2 agents in the report have no score") != want {
			t.Errorf("%s: notes = %q", args, got)
		}
	}
}

func TestList_NothingMatchesSaysWhatWasLookedAt(t *testing.T) {
	v := ask(t, with(t, sample()), "list_report_agents", `{"band":"high","type":"workload"}`)
	if rows, ok := v["agents"].([]any); !ok || len(rows) != 0 || v["matched"] != 0. || v["of"] != 5. {
		t.Errorf("agents %v, matched %v of %v", v["agents"], v["matched"], v["of"])
	}
	if want := "None of the 5 agents in this report matches"; !strings.Contains(notes(t, v), want) {
		t.Errorf("notes = %q, want %q", notes(t, v), want)
	}
	if got := at(t, v, "looked_at.by_type.workload"); got != 2. {
		t.Errorf("looked_at = %v", v["looked_at"])
	}
	if got := at(t, v, "filters"); !reflect.DeepEqual(got, map[string]any{"band": "high", "type": "workload"}) {
		t.Errorf("filters = %v", got)
	}
}

func TestList_ASourceThatWasNotReadInFullSaysSo(t *testing.T) {
	o := with(t, sample())
	for source, want := range map[string]string{
		"entra":    "was not connected",
		"slack":    "was skipped",
		"github":   "failed",
		"endpoint": "was read only in part",
		"okta":     "",
	} {
		got := notes(t, ask(t, o, "list_report_agents", `{"source":"`+source+`"}`))
		if want == "" && got != "" || !strings.Contains(got, want) {
			t.Errorf("%s: notes = %q, want %q", source, got, want)
		}
	}
	got := refused(t, o, "list_report_agents", `{"source":"Okta"}`)
	if !strings.Contains(got, "no source with that id") || !strings.Contains(got, "cluster-kubernetes, code, endpoint") {
		t.Errorf("an unknown source: %q, want the ids of the sources", got)
	}
}

// crowd is a report of n agents that all have the same score.
func crowd(n int, name func(i int) string) schema.Report {
	r := sample()
	r.Observations, r.Agents = nil, nil
	for i := range n {
		o := seen("code", "agent", name(i), schema.Evidence{"kind": "code", "path": fmt.Sprintf("src/%d.py", i)})
		r.Observations = append(r.Observations, o)
		r.Agents = append(r.Agents, schema.Agent{ID: fmt.Sprintf("dsc_%016x", i), Name: name(i), AgentType: "code_agent", Layer: 1,
			PrimaryKey: "repo:github.com/acme/agents:" + name(i), Score: ptr(50), Band: "medium",
			Confidence: 90, Sources: []string{"code"}, Observations: []string{o.ContentSHA256()}})
	}
	return r
}

// pages follows the cursors of a list and gives the ids of its rows in order.
func pages(t *testing.T, o Options, args string) (ids []string, sizes []int) {
	t.Helper()
	s := start(t, o)
	cursor := ""
	for range 200 {
		v := s.ask("list_report_agents", `{`+args+cursor+`}`)
		got := strings.Split(column(t, v, "agents", "id"), ",")
		ids, sizes = append(ids, got...), append(sizes, len(got))
		next, more := v["next_cursor"].(string)
		if !more {
			return ids, sizes
		}
		cursor = `,"cursor":"` + next + `"`
	}
	t.Fatal("the pages do not end")
	return nil, nil
}

func TestList_Pages(t *testing.T) {
	o := with(t, crowd(47, func(i int) string { return fmt.Sprintf("agent %02d", i) }))
	for args, want := range map[string][]int{
		`"band":"medium"`:            {20, 20, 7},
		`"band":"medium","limit":47`: {47},
		`"band":"medium","limit":15`: {15, 15, 15, 2},
	} {
		ids, sizes := pages(t, o, args)
		if !reflect.DeepEqual(sizes, want) {
			t.Errorf("%s: pages of %v, want %v", args, sizes, want)
		}
		for i, id := range ids {
			if id != fmt.Sprintf("dsc_%016x", i) {
				t.Fatalf("%s: row %d is %s", args, i, id)
			}
		}
	}
}

func TestList_ACursorBelongsToOneQuestionOnOneReport(t *testing.T) {
	path := filepath.Join(t.TempDir(), "report.json")
	r := crowd(5, func(i int) string { return fmt.Sprintf("agent %d", i) })
	put(t, path, r)
	s := start(t, serving(path))
	next := s.ask("list_report_agents", `{"limit":2}`)["next_cursor"].(string)

	say := func(args string) string {
		t.Helper()
		text, failed := textOf(t, s.send(call("list_report_agents", args)))
		if !failed {
			t.Fatalf("%s was answered: %s", args, text)
		}
		return text
	}
	if got := say(`{"band":"medium","cursor":"` + next + `"}`); !strings.Contains(got, "other filters") {
		t.Errorf("with other filters: %q", got)
	}
	for _, bad := range []string{"", "x", "99", next + "0", strings.Repeat("a", 500), next[:len(next)-1] + "9999999999999999999"} {
		if got := say(`{"cursor":"` + bad + `"}`); !strings.Contains(got, "cursor") {
			t.Errorf("cursor %q: %q", bad, got)
		}
	}
	// The limit may change from one page to the next.
	if got := column(t, s.ask("list_report_agents", `{"limit":3,"cursor":"`+next+`"}`), "agents", "name"); got != "agent 2,agent 3,agent 4" {
		t.Errorf("the second page holds %s", got)
	}
	r.Run.ID = strings.Repeat("cd", 16)
	put(t, path, r)
	if got := say(`{"limit":2,"cursor":"` + next + `"}`); !strings.Contains(got, "newer report") {
		t.Errorf("after a new run: %q", got)
	}
}

func TestList_AnAnswerHasASizeLimit(t *testing.T) {
	// The worst case: each character grows to six bytes when it is escaped.
	o := with(t, crowd(60, func(i int) string { return fmt.Sprintf("%02d", i) + strings.Repeat("<", 198) }))
	ids, sizes := pages(t, o, `"limit":50`)
	if len(ids) != 60 {
		t.Errorf("the pages hold %d agents, want 60", len(ids))
	}
	if len(sizes) < 3 {
		t.Errorf("pages of %v: the size limit cut none", sizes)
	}
}

func TestAgent_InFull(t *testing.T) {
	v := ask(t, with(t, sample()), "get_report_agent", `{"id":"dsc_00000000000000a2"}`)
	for path, want := range map[string]any{
		"agent.id":           "dsc_00000000000000a2",
		"agent.primary_key":  "sig:claude@dev_1",
		"agent.owner.via":    "home_account",
		"agent.control":      map[string]any{"mechanism": "hooks", "strength": 2.},
		"agent.parts":        []any{map[string]any{"name": "PreToolUse", "scope": "user", "type": "hook"}},
		"agent.not_checked":  []any{"active_risk", "risks", "touches"},
		"agent.observations": nil, // hashes say nothing to a reader
		"left_out":           nil,
		"state.score":        "at least 59 of 100 (medium): some factors were not checked, so it can be higher",
		"state.owner":        "a suggestion only, which nobody has confirmed",
		"state.risks":        "not checked",
		"state.touches":      "not checked",
		"state.parts":        "1 found",
		"state.stage":        "constrained",
	} {
		if got := at(t, v, path); !reflect.DeepEqual(got, want) {
			t.Errorf("%s = %v, want %v", path, got, want)
		}
	}
	if got := column(t, v, "sightings", "connector"); got != "endpoint,endpoint,fleet" {
		t.Errorf("sightings from %s, want the newest first", got)
	}
	last := v["sightings"].([]any)[2]
	if got := at(t, last, "evidence.package"); got != "claude-code" {
		t.Errorf("the evidence of fleet = %v", last)
	}
	for _, field := range []string{"schema_version", "collector", "keys"} {
		if got := at(t, last, field); got != nil {
			t.Errorf("a sighting repeats %s: %v", field, got)
		}
	}
}

func TestAgent_StatesOfTheOthers(t *testing.T) {
	r := sample()
	r.Agents[0].ThirdPartyOnly = true
	r.Agents[3].AgentType, r.Agents[3].PartsRead = "coding_agent", ptr(false)
	o := with(t, r)
	for id, want := range map[string]map[string]any{
		"dsc_00000000000000a1": {"score": "82 of 100 (high)", "owner": "known", "risks": "1 found", "touches": "1 found", "stage": "unconstrained"},
		"dsc_00000000000000a3": {"score": "at least 20 of 100 (low): some factors were not checked, so it can be higher", "owner": "looked for, and none was found",
			"risks": "not checked", "touches": "none found", "stage": "not checked",
			"seen_by": "other systems only: no scan of the machine itself found it"},
		"dsc_00000000000000a4": {"score": "not scored", "owner": "not checked", "risks": "not checked", "touches": "not checked", "stage": "not checked", "parts": "not read"},
	} {
		if got := ask(t, o, "get_report_agent", `{"id":"`+id+`"}`)["state"]; !reflect.DeepEqual(got, want) {
			t.Errorf("%s: state =\n%v, want\n%v", id, got, want)
		}
	}
}

func TestAgent_ByAnIdOfBefore(t *testing.T) {
	v := ask(t, with(t, sample()), "get_report_agent", `{"id":"dsc_00000000000000f1"}`)
	if got := at(t, v, "agent.name"); got != "billing-bot" {
		t.Errorf("the alias gives %v", got)
	}
}

func TestAgent_NotInTheReport(t *testing.T) {
	got := refused(t, with(t, sample()), "get_report_agent", `{"id":"billing-bot"}`)
	for _, want := range []string{"No agent in this report has that id", "list_report_agents", "3 hours"} {
		if !strings.Contains(got, want) {
			t.Errorf("%q does not say %q", got, want)
		}
	}
}

func TestAgent_ALongEntryIsCutAndSaysSo(t *testing.T) {
	r := sample()
	a := &r.Agents[2]
	for i := range 1000 {
		a.Touches = append(a.Touches, schema.Touch{Kind: "tool", Value: fmt.Sprintf("%04d%s", i, strings.Repeat("<", 190))})
		o := seen("endpoint", "agent", fmt.Sprintf("Claude Code %d", i), schema.Evidence{"kind": "installed_app", "path": strings.Repeat("&", 500)})
		r.Observations = append(r.Observations, o)
		a.Observations = append(a.Observations, o.ContentSHA256())
	}
	v := ask(t, with(t, r), "get_report_agent", `{"id":"dsc_00000000000000a2"}`)
	shown := len(at(t, v, "agent.touches").([]any))
	if left := v["left_out"].(map[string]any)["agent.touches"]; shown == 0 || left != float64(1000-shown) {
		t.Errorf("%d touches shown, %v left out, want 1000 in all", shown, left)
	}
	shown = len(v["sightings"].([]any))
	if left := v["left_out"].(map[string]any)["sightings"]; shown == 0 || left != float64(1003-shown) {
		t.Errorf("%d sightings shown, %v left out, want 1003 in all", shown, left)
	}
	if got := at(t, v, "state.touches"); got != "1000 found, and not everything was checked" {
		t.Errorf("state.touches = %v", got)
	}
}

// An entry that names one sighting over and over shows it once, and one that is
// not in the file is counted as left out.
func TestAgent_SightingsAreShownOnce(t *testing.T) {
	r := sample()
	a := &r.Agents[2]
	a.Observations = append(slices.Repeat(a.Observations[:1], 500), strings.Repeat("0", 64))
	v := ask(t, with(t, r), "get_report_agent", `{"id":"dsc_00000000000000a2"}`)
	if got := column(t, v, "sightings", "name"); got != "Claude Code" {
		t.Errorf("sightings = %s, want one", got)
	}
	if got := v["left_out"]; !reflect.DeepEqual(got, map[string]any{"sightings": 1.}) {
		t.Errorf("left_out = %v, want the one that is not there", got)
	}
}

func TestSources_SayWhatEachCouldNotSee(t *testing.T) {
	v := ask(t, with(t, sample()), "list_report_sources", "")
	if got := column(t, v, "sources", "id"); got != "cloud-ecs,cluster-kubernetes,code,endpoint,entra,fleet,github,okta,slack" {
		t.Errorf("sources = %s", got)
	}
	want := map[string]map[string]any{
		"endpoint": {"id": "endpoint", "name": "This machine", "status": "read_in_part", "fills": []any{"found"}, "agents": 1., "sightings": 3.,
			"gaps": []any{"browser_builtin_ai", "read_denied.home"}, "last_read_in_full": "2026-12-20T09:00:00Z", "tested_live": true},
		"github": {"id": "github", "status": "failed", "problem": "credential_refused", "fills": []any{"found", "identity"}, "agents": 0., "sightings": 0., "tested_live": true},
		"entra":  {"id": "entra", "status": "not_connected", "fills": []any{"found", "identity"}, "agents": 0., "sightings": 0., "tested_live": false},
		"okta": {"id": "okta", "name": "Okta", "status": "read_in_full", "fills": []any{"found", "identity"}, "agents": 1., "sightings": 1.,
			"gaps": []any{"older-events"}, "last_read_in_full": "2026-12-30T09:00:00Z", "tested_live": true},
	}
	for _, row := range v["sources"].([]any) {
		got := row.(map[string]any)
		if w := want[got["id"].(string)]; w != nil && !reflect.DeepEqual(got, w) {
			t.Errorf("%s =\n%v, want\n%v", got["id"], got, w)
		}
	}
}

// The schema allows a report 64 of these, and a first run connects few sources.
func TestSources_ShowAllThatWasNotRead(t *testing.T) {
	r := sample()
	var gaps []string
	for i := range 64 {
		gaps = append(gaps, fmt.Sprintf("gap-%02d", i))
	}
	r.NotCovered = &gaps
	for i := range 40 {
		r.Sources = append(r.Sources, schema.SourceEntry{ID: fmt.Sprintf("more-%02d", i), Roles: []string{"found"}, Status: "not_connected", Tested: "live"})
	}
	v := ask(t, with(t, r), "list_report_sources", "")
	if got := at(t, v, "coverage.not_covered").([]any); len(got) != 64 {
		t.Errorf("%d of 64 gaps are shown", len(got))
	}
	if got := at(t, v, "coverage.not_connected").([]any); len(got) != 41 {
		t.Errorf("%d of 41 sources that are not connected are shown", len(got))
	}
	if left := v["coverage"].(map[string]any)["left_out"]; left != nil {
		t.Errorf("left_out = %v", left)
	}
}

func TestSources_Pages(t *testing.T) {
	r := sample()
	r.Sources = nil
	for i := range 200 {
		r.Sources = append(r.Sources, schema.SourceEntry{ID: fmt.Sprintf("source-%03d", i), Roles: []string{"found"},
			Status: "used", Tested: "live", Gaps: []string{"one-gap", "another-gap", "a-third-gap-with-a-longer-name"}})
	}
	s := start(t, with(t, r))
	var ids []string
	cursor := `{}`
	for range 50 {
		v := s.ask("list_report_sources", cursor)
		ids = append(ids, strings.Split(column(t, v, "sources", "id"), ",")...)
		next, more := v["next_cursor"].(string)
		if !more {
			break
		}
		cursor = `{"cursor":"` + next + `"}`
	}
	if len(ids) != 200 || ids[199] != "source-199" {
		t.Errorf("the pages hold %d sources, want 200", len(ids))
	}
}
