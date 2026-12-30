package e2e

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/e2e/fakeorg"
	"github.com/trustabl/shadow-ai/report/pushtest"
	"github.com/trustabl/shadow-ai/schema"
)

// These tests run the fixture org more than once with one state folder. Between two
// runs an agent comes, goes or changes in what a source answers, at the same address.

// without takes these values, and the records that hold one of them, out of every list of
// an answer, as when somebody deleted them.
func without(values ...string) func([]byte) []byte {
	var walk func(v any) any
	walk = func(v any) any {
		switch v := v.(type) {
		case map[string]any:
			for k := range v {
				v[k] = walk(v[k])
			}
		case []any:
			kept := []any{}
			for _, e := range v {
				m, _ := e.(map[string]any)
				s, _ := e.(string)
				gone := slices.Contains(values, s)
				for _, field := range m {
					s, ok := field.(string)
					gone = gone || ok && slices.Contains(values, s)
				}
				if !gone {
					kept = append(kept, walk(e))
				}
			}
			return kept
		}
		return v
	}
	return func(body []byte) []byte {
		if !slices.ContainsFunc(values, func(s string) bool { return bytes.Contains(body, []byte(s)) }) {
			return body
		}
		dec := json.NewDecoder(bytes.NewReader(body))
		dec.UseNumber()
		var doc any
		if dec.Decode(&doc) != nil {
			return body
		}
		out, err := json.Marshal(walk(doc))
		if err != nil {
			return body
		}
		return out
	}
}

// whole is a run over every source of the fixture org, a machine and a repo.
func whole(t *testing.T) (org, *fakeorg.Org) {
	t.Helper()
	o, fake := base(t)
	o.machine = machineAt(t, hostname)
	o.repos, o.analyzer = []string{copyRepo(t)}, useFakeAnalyzer(t)
	o.stateDir = t.TempDir()
	return o, fake
}

// allBut is the jobs of one run over the fixture org, but for the sources named.
func allBut(fake *fakeorg.Org, ids ...string) []connector.Job {
	var keep []string
	for _, j := range fake.Jobs {
		if id := j.Connector.Info().ID; !slices.Contains(ids, id) {
			keep = append(keep, id)
		}
	}
	return pick(fake, keep...)
}

// onDay is the run n days on.
func (o org) onDay(n int) org {
	o.now = o.now.AddDate(0, 0, n)
	return o
}

// changed is the report's changes, with the names of the agents that are new and of
// those that changed.
func changed(t *testing.T, r *schema.Report) (c *schema.Changes, added, facts []string) {
	t.Helper()
	if r.Changes == nil {
		t.Fatal("the report has no changes block")
	}
	name := map[string]string{}
	for _, a := range r.Agents {
		name[a.ID] = a.Name
	}
	for _, id := range r.Changes.New {
		added = append(added, name[id])
	}
	for _, a := range r.Changes.Changed {
		facts = append(facts, name[a.ID])
	}
	slices.Sort(added)
	slices.Sort(facts)
	return r.Changes, added, facts
}

func goneNames(c *schema.Changes) []string {
	var out []string
	for _, g := range c.Gone {
		out = append(out, g.Name)
	}
	slices.Sort(out)
	return out
}

// wantChanges fails the test unless these agents, and no others, are new, changed and
// gone.
func wantChanges(t *testing.T, r *schema.Report, added, facts, gone []string) {
	t.Helper()
	c, gotAdded, gotFacts := changed(t, r)
	if c.Status != schema.ChangesCompared || !slices.Equal(gotAdded, added) || !slices.Equal(gotFacts, facts) || !slices.Equal(goneNames(c), gone) {
		t.Errorf("%s: new %q, changed %q, gone %q; want new %q, changed %q, gone %q", c.Status, gotAdded, gotFacts, goneNames(c), added, facts, gone)
	}
}

// The whole org a day later, with one agent more, one less and one that changed.
func TestChanges_FixtureOrg(t *testing.T) {
	o, fake := whole(t)
	now := o.now
	console := pushtest.New(t, pushtest.Options{
		Tokens: map[string]string{runCollector: collectorToken},
		Now:    func() time.Time { return now },
	})
	o.push, o.token = console.URL, collectorToken
	run := func(o org, more ...string) (outcome, [][]byte) {
		t.Helper()
		before := len(console.Requests())
		now, o.jobs = o.now, allBut(fake)
		o.args = append(slices.Clone(o.args), more...)
		out := discover(t, o)
		if out.exit != 0 {
			t.Fatalf("exit %d\n%s", out.exit, out.stderr)
		}
		var sent [][]byte
		for _, req := range console.Requests()[before:] {
			sent = append(sent, req.Body)
		}
		return out, sent
	}
	o.heard = without("Policy checker")
	first, _ := run(o)
	if c, _, _ := changed(t, first.report); c.Status != schema.ChangesFirstRun || len(c.New) > 0 {
		t.Errorf("the first run says %+v", c)
	}
	kept := func() string { return copyTree(t, o.stateDir) }
	same, off := kept(), kept()

	next := o.onDay(1)
	next.heard = without("Supervisor", "Get weather")
	second, sent := run(next)
	// An agent that is alone in its workflow is called after the workflow. So the new
	// one has the name of the one that is gone, and they are still two agents.
	wantChanges(t, second.report, []string{"Expense triage"}, []string{"Customer support agent"}, []string{"Expense triage"})
	for _, g := range second.report.Changes.Gone {
		if slices.Contains(second.report.Changes.New, g.ID) || !slices.Equal(g.Sources, []string{"n8n"}) || g.LastSeen != o.now.Format(time.RFC3339) {
			t.Errorf("gone: %+v", g)
		}
	}
	raw, err := json.Marshal(second.report.Changes.Changed)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`{"fact":"tool","removed":["Get weather"]}`, `{"fact":"host","removed":["api.weather.gov"]}`} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("what changed does not say %s: %s", want, raw)
		}
	}
	if !strings.Contains(second.summary, ": 1 new, 1 changed, 1 gone.\n") || !strings.Contains(second.summary, " Expense triage (builder_agent), Medium, last seen by n8n on ") {
		t.Errorf("the summary says:\n%s", second.summary)
	}

	t.Run("the same run over the same state gives the same bytes", func(t *testing.T) {
		o := next
		o.stateDir = same
		again, _ := run(o)
		for _, ext := range []string{".json", ".sarif", ".html"} {
			// The page says how long the run took.
			if !bytes.Equal(took.ReplaceAll(readWritten(t, second.written, ext), nil), took.ReplaceAll(readWritten(t, again.written, ext), nil)) {
				t.Errorf("the %s reports differ", ext)
			}
		}
		a, err := os.ReadFile(filepath.Join(next.stateDir, seenFile))
		if err != nil {
			t.Fatal(err)
		}
		if b, err := os.ReadFile(filepath.Join(same, seenFile)); err != nil || !bytes.Equal(a, b) {
			t.Errorf("what is kept for the next run differs (%v)", err)
		}
	})
	t.Run("the Console gets what it got without a comparison", func(t *testing.T) {
		o := next
		o.stateDir = off
		out, plain := run(o, "--no-compare")
		if c := out.report.Changes; c == nil || c.Status != schema.ChangesOff {
			t.Errorf("the run with --no-compare says %+v", c)
		}
		if len(plain) != len(sent) || len(sent) == 0 {
			t.Fatalf("%d requests, and %d without a comparison", len(sent), len(plain))
		}
		for i := range sent {
			if !bytes.Equal(sent[i], plain[i]) || bytes.Contains(sent[i], []byte(`"changes"`)) {
				t.Errorf("request %d is another one", i+1)
			}
		}
		// The ids, the keys and the first-seen dates stay. What a source said does not.
		holds := func(dir string) (files []string) {
			for _, f := range filesIn(t, dir, "state") {
				if strings.Contains(f.name, seenFile) || bytes.Contains(f.data, []byte("Look up order")) {
					files = append(files, f.name)
				}
			}
			return files
		}
		if with, without := holds(next.stateDir), holds(off); len(with) != 1 || len(without) > 0 {
			t.Errorf("a tool of an agent is in %v, and with --no-compare in %v", with, without)
		}
	})
}

// seenFile is where the state keeps what each source saw.
const seenFile = "seen.json.gz"

var took = regexp.MustCompile(`"ms":[0-9]+`)

// An agent is gone only when every source that saw it was read in full. Here one source
// fails, one is left out with a flag, one has no sign-in any more, and one that is always
// read in part lists an agent less.
func TestChanges_WhatCouldNotBeRead(t *testing.T) {
	o, fake := whole(t)
	o.jobs = allBut(fake)
	first := discover(t, o)
	alone := func(id string) (n int) {
		for _, a := range first.report.Agents {
			if slices.Equal(a.Sources, []string{id}) {
				n++
			}
		}
		return n
	}

	next := o.onDay(1)
	next.jobs = append(allBut(fake, "n8n", "okta"), revoked(pick(fake, "n8n"))...)
	next.heard = without("Researcher")
	next.args = []string{"--skip", "copilot-studio"}
	second := discover(t, next)
	wantChanges(t, second.report, nil, nil, nil)
	got := map[string]int{}
	for _, n := range second.report.Changes.NotChecked {
		if n.Agents > 0 {
			got[n.Source+" "+n.Why] = n.Agents
		}
	}
	want := map[string]int{
		"agent-365 partial": 1, "copilot-studio not_read": alone("copilot-studio"),
		"n8n failed": alone("n8n"), "okta not_read": alone("okta"),
	}
	for k, n := range want {
		if n == 0 || got[k] != n {
			t.Errorf("not checked: %s for %d agents, want %d", k, got[k], n)
		}
	}
	if len(got) != len(want) {
		t.Errorf("not checked: %v, want %v", got, want)
	}
	if !strings.Contains(second.summary, "no agent is new, changed or gone in what could be compared.") || !strings.Contains(second.summary, "n8n failed (3)") {
		t.Errorf("the summary says:\n%s", second.summary)
	}

	// None of it was lost: everything is there again, and nothing is news. And what is
	// deleted later is gone, also from the source that had failed.
	next = o.onDay(2)
	next.jobs = allBut(fake)
	wantChanges(t, discover(t, next).report, nil, nil, nil)
	next = o.onDay(3)
	next.jobs, next.heard = allBut(fake), without("Policy checker")
	third := discover(t, next)
	if c := third.report.Changes; !slices.Equal(goneNames(c), []string{"Expense triage / Policy checker"}) || len(c.New) > 0 {
		t.Errorf("new %v, gone %v", c.New, goneNames(c))
	}
}

// Two repos in turn, with one state folder: each run reads the code source in full, and
// neither says a word against the agents of the other repo.
func TestChanges_TwoRepos(t *testing.T) {
	o, _ := base(t)
	o.stateDir, o.analyzer = t.TempDir(), useFakeAnalyzer(t)
	one, two := copyRepo(t), copyRepo(t)
	git(t, two, "remote", "set-url", "origin", "https://github.com/acme/billing-agents.git")
	run := func(day int, dir string, analyzer string) *schema.Report {
		t.Helper()
		o := o.onDay(day)
		o.repos, o.analyzer = []string{dir}, analyzer
		return discover(t, o).report
	}
	first := run(0, one, o.analyzer)
	other := run(1, two, o.analyzer)
	wantChanges(t, other, nil, nil, nil)
	n := len(first.Agents)
	if c := other.Changes; n < 2 || len(c.FirstRead) != 1 || c.FirstRead[0].Agents != n ||
		!slices.Equal(c.NotChecked, []schema.NotCompared{{Source: "code", Why: schema.WhyOtherPlace, Agents: n}}) {
		t.Errorf("%d agents in the first repo; first read %+v, not checked %+v", n, c.FirstRead, c.NotChecked)
	}
	wantChanges(t, run(2, one, o.analyzer), nil, nil, nil)

	// Without the Analyzer the repo is read in part, and an agent it does not find is
	// not gone.
	wantChanges(t, run(3, one, ""), nil, nil, nil)
	setAnalyzer(t, one, analyzerFile(t, []string{"support_agent"}, false))
	last := run(4, one, o.analyzer)
	if gone := goneNames(last.Changes); !slices.Equal(gone, []string{"triage_agent"}) || len(last.Changes.New) > 0 {
		t.Errorf("gone %v, new %v; want triage_agent gone", gone, last.Changes.New)
	}
	for _, g := range last.Changes.Gone {
		if g.Repo != "github.com/acme/support-agents" {
			t.Errorf("the repo of %s is %q", g.Name, g.Repo)
		}
	}
}

// The code of an agent can stop naming its tools, as when it makes the list while it runs.
// The report then has none to show, and that is not news: no tool is removed and the score
// is not better. It is counted once. When the code names them again, they are compared with
// the ones it named before.
func TestChanges_ToolsThatTheCodeDoesNotName(t *testing.T) {
	o, _ := base(t)
	o.stateDir, o.analyzer = t.TempDir(), useFakeAnalyzer(t)
	dir := copyRepo(t)
	o.repos = []string{dir}
	run := func(day int, opaque bool, tools ...string) (*schema.Report, schema.Agent) {
		t.Helper()
		var doc map[string]any
		if err := json.Unmarshal(analyzerFile(t, []string{"support_agent"}, false), &doc); err != nil {
			t.Fatal(err)
		}
		// The list has a hosted shell too, and is held in a variable when it is opaque.
		refs, items := []any{}, []any{map[string]any{"kind": "call", "text": "ShellTool()"}}
		for _, name := range tools {
			kind := "name_ref"
			if strings.HasPrefix(name, "*") {
				kind = "unknown"
			}
			refs, items = append(refs, map[string]any{"name": name}), append(items, map[string]any{"kind": kind, "text": name})
		}
		agent := doc["agents"].([]any)[0].(map[string]any)
		list := map[string]any{"kind": "list", "list": items}
		if opaque {
			agent["hosted_tool_refs"], list = nil, map[string]any{"kind": "name_ref", "text": "TOOLS"}
		}
		agent["tool_refs"], agent["opaque"] = refs, opaque
		agent["kwargs"].(map[string]any)["children"].(map[string]any)["tools"] = map[string]any{"value": list}
		b, err := json.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		setAnalyzer(t, dir, b)
		r := discover(t, o.onDay(day)).report
		return r, agentNamed(t, r, "support_agent")
	}
	const shell = "ShellTool"
	_, first := run(0, false, "lookup_order", "refund")
	if len(first.Touches) != 3 {
		t.Fatalf("touches %+v", first.Touches)
	}
	notNamed := []schema.NotCompared{{Source: "code", Why: schema.WhyNotNamed, Changes: 1}}

	r, agent := run(1, true)
	if len(agent.Touches) > 0 || !slices.Contains(agent.NotChecked, "touches") || agent.Band == first.Band {
		t.Fatalf("touches %+v, not checked %v, band %s after %s", agent.Touches, agent.NotChecked, agent.Band, first.Band)
	}
	wantChanges(t, r, nil, nil, nil)
	if got := r.Changes.NotChecked; !slices.Equal(got, notNamed) {
		t.Errorf("not checked %+v", got)
	}
	r, _ = run(2, true)
	wantChanges(t, r, nil, nil, nil)
	if got := r.Changes.NotChecked; len(got) > 0 {
		t.Errorf("the next time it still says %+v", got)
	}

	r, _ = run(3, false, "lookup_order")
	wantChanges(t, r, nil, []string{"support_agent"}, nil)
	if want := []schema.ChangedFact{{Fact: "tool", Removed: []string{"refund"}}}; !reflect.DeepEqual(r.Changes.Changed[0].Facts, want) {
		t.Errorf("changed %+v, want %+v (and nothing of %s)", r.Changes.Changed[0].Facts, want, shell)
	}

	// One entry of the list is enough, such as another list.
	r, _ = run(4, false, "*more")
	wantChanges(t, r, nil, nil, nil)
	if got := r.Changes.NotChecked; !slices.Equal(got, notNamed) {
		t.Errorf("not checked %+v", got)
	}
}

// With both, --base decides for the agents in the local repos, whether or not an
// earlier run saw them, and --new-only for all others.
func TestGate_NewOnlyWithBase(t *testing.T) {
	o, fake := base(t)
	o.stateDir = t.TempDir()
	o.jobs, o.heard = pick(fake, "n8n"), without("Policy checker")
	discover(t, o)

	dir := copyRepo(t)
	git(t, dir, "rm", "-q", "CODEOWNERS")
	setAnalyzer(t, dir, analyzerFile(t, []string{"support_agent"}, true))
	git(t, dir, "add", "-A")
	commit(t, dir, "the base")
	baseCommit := git(t, dir, "rev-parse", "HEAD")
	setAnalyzer(t, dir, analyzerFile(t, []string{"support_agent", "triage_agent"}, true))
	gate := func(day int, args ...string) string {
		t.Helper()
		o := o.onDay(day)
		o.jobs, o.heard = pick(fake, "n8n"), nil
		o.repos, o.analyzer = []string{dir}, useFakeAnalyzer(t)
		o.args = append([]string{"--fail-on", "medium"}, args...)
		out := discover(t, o)
		if out.exit != 4 {
			t.Errorf("exit %d, want 4\n%s", out.exit, out.stdout)
		}
		return gateSection(t, out.stdout)
	}
	names := []string{"support_agent", "triage_agent", "Expense triage / Policy checker", "Expense triage / Supervisor", "Customer support agent"}
	counted := func(gate string) (out []string) {
		for _, n := range names {
			if strings.Contains(gate, " "+n+" (") {
				out = append(out, n)
			}
		}
		return out
	}
	said := gate(1, "--new-only", "--base", baseCommit)
	if got := counted(said); !slices.Equal(got, names[1:3]) {
		t.Errorf("counted %q, want %q\n%s", got, names[1:3], said)
	}
	if !strings.Contains(said, "Counted: agents in the local repos by --base, and others that no earlier run saw (--new-only).") || strings.Contains(said, "may not be new") {
		t.Errorf("the gate says:\n%s", said)
	}
	// Now every agent was seen before. What the change adds still counts.
	if got := counted(gate(2, "--new-only", "--base", baseCommit)); !slices.Equal(got, names[1:2]) {
		t.Errorf("a day later: counted %q, want %q", got, names[1:2])
	}
	if got := counted(gate(3)); !slices.Equal(got, names) {
		t.Errorf("with neither: counted %q, want every one", got)
	}
}
