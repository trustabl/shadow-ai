package compare

import (
	"bytes"
	"fmt"
	"maps"
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/schema"
)

// The places of the tests: one account, and two organizations in it.
var (
	acct  = PlaceOf("account", "https://github.com")
	other = PlaceOf("account", "https://github.corp.test")
	orgA  = PlaceOf("org", "acme")
	orgB  = PlaceOf("org", "acme-labs")
)

// day is 2026-12-01T09:00:00Z plus n days.
func day(n int) time.Time { return time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC).AddDate(0, 0, n) }

func stamp(n int) string { return day(n).Format("2006-01-02T15:04:05Z") }

// id is the id of agent n.
func id(n int) string { return fmt.Sprintf("dsc_%016x", n) }

// in is a source that read its places in full: github=used.
func in(source string, places ...Place) Read {
	if len(places) == 0 {
		places = []Place{acct}
	}
	return Read{Source: source, Status: "used", Places: places}
}

func (r Read) as(status string) Read {
	r.Status = status
	if status != "used" && status != "partial" {
		r.Places = nil
	}
	return r
}

func (r Read) partly(way Way) Read {
	r.Status, r.Way = "partial", way
	return r
}

func run(n int, reads []Read, agents ...Agent) Run {
	return Run{At: day(n), Rules: "1.0.0 2026.12.1", Reads: reads, Agents: agents}
}

func reads(r ...Read) []Read { return r }

// bot is an agent as each source sees it.
func bot(n int, sources ...string) Agent {
	a := Agent{ID: id(n), Name: fmt.Sprintf("Bot %d", n), Type: "code_agent", Band: "medium", Base: "medium", Stage: "unconstrained"}
	for _, s := range sources {
		a.Seen = append(a.Seen, Sighting{Source: s, Places: []Place{acct}})
	}
	return a
}

func (a Agent) at(source string, places ...Place) Agent {
	a.Seen = slices.Clone(a.Seen)
	a.Seen = append(a.Seen, Sighting{Source: source, Places: places})
	return a
}

// way sets how the sources read the agent.
func (a Agent) way(w Way, sources ...string) Agent {
	a.Seen, a.Also = slices.Clone(a.Seen), slices.Clone(a.Also)
	for _, list := range [][]Sighting{a.Seen, a.Also} {
		for i := range list {
			if len(sources) == 0 || slices.Contains(sources, list[i].Source) {
				list[i].Way = w
			}
		}
	}
	return a
}

// inUse says that these sources only saw the agent being used.
func (a Agent) inUse(sources ...string) Agent {
	a.Seen = slices.Clone(a.Seen)
	for i := range a.Seen {
		a.Seen[i].Use = a.Seen[i].Use || slices.Contains(sources, a.Seen[i].Source)
	}
	return a
}

// more says that the agent reaches more than these sources can name.
func (a Agent) more(sources ...string) Agent {
	a.Seen = slices.Clone(a.Seen)
	for i := range a.Seen {
		a.Seen[i].More = a.Seen[i].More || slices.Contains(sources, a.Seen[i].Source)
	}
	return a
}

func (a Agent) also(source string, places ...Place) Agent {
	if len(places) == 0 {
		places = []Place{acct}
	}
	a.Also = append(slices.Clone(a.Also), Sighting{Source: source, Places: places})
	return a
}

func (a Agent) owned(by string, from ...string) Agent {
	a.Owner, a.OwnerFrom = by, from
	return a
}

func (a Agent) tool(name string, from ...string) Agent {
	a.Touches = append(slices.Clone(a.Touches), Touch{Kind: "tool", Value: name, From: from})
	return a
}

func (a Agent) band(b string) Agent {
	a.Band, a.Base = b, b
	return a
}

func (a Agent) stage(s string) Agent {
	a.Stage = s
	return a
}

// after makes the runs one after the other and gives what the last one says.
func after(t *testing.T, runs ...Run) *schema.Changes {
	t.Helper()
	out, _, _ := chain(t, runs...)
	return out
}

func chain(t *testing.T, runs ...Run) (*schema.Changes, map[string]Unseen, *Set) {
	t.Helper()
	var set *Set
	var out *schema.Changes
	var unseen map[string]Unseen
	for i, r := range runs {
		out, unseen, set = Compare(set, r)
		// What is kept goes through a file between two runs.
		data, err := set.Encode()
		if err != nil {
			t.Fatalf("run %d: %v", i, err)
		}
		if set, err = Decode(data); err != nil {
			t.Fatalf("run %d is kept in a form that does not read back: %v\n%s", i, err, data)
		}
	}
	return out, unseen, set
}

// want is a block that says what changed since day n.
func want(n int, more ...func(*schema.Changes)) *schema.Changes {
	c := &schema.Changes{Status: schema.ChangesCompared, Since: stamp(n)}
	for _, f := range more {
		f(c)
	}
	return c
}

func isNew(ids ...string) func(*schema.Changes) {
	return func(c *schema.Changes) { c.New = ids }
}

func isGone(agents ...schema.GoneAgent) func(*schema.Changes) {
	return func(c *schema.Changes) { c.Gone = agents }
}

func changed(id string, facts ...schema.ChangedFact) func(*schema.Changes) {
	return func(c *schema.Changes) { c.Changed = append(c.Changed, schema.ChangedAgent{ID: id, Facts: facts}) }
}

func open(source, why string, agents, changes int) func(*schema.Changes) {
	return func(c *schema.Changes) {
		c.NotChecked = append(c.NotChecked, schema.NotCompared{Source: source, Why: why, Agents: agents, Changes: changes})
	}
}

func firstRead(source string, agents int) func(*schema.Changes) {
	return func(c *schema.Changes) {
		c.FirstRead = append(c.FirstRead, schema.FirstRead{Source: source, Agents: agents})
	}
}

// firstFound is firstRead where a run of another version had looked.
func firstFound(source string, agents int) func(*schema.Changes) {
	return func(c *schema.Changes) {
		c.FirstRead = append(c.FirstRead, schema.FirstRead{Source: source, OtherVersion: true, Agents: agents})
	}
}

func turned(name, was, now string) schema.ChangedFact {
	return schema.ChangedFact{Fact: name, Was: was, Now: now}
}

func added(name string, values ...string) schema.ChangedFact {
	return schema.ChangedFact{Fact: name, Added: values}
}

func removed(name string, values ...string) schema.ChangedFact {
	return schema.ChangedFact{Fact: name, Removed: values}
}

// goneBot is what is said of bot(n) once it is gone.
func goneBot(n int, last int, sources ...string) schema.GoneAgent {
	return schema.GoneAgent{ID: id(n), Name: fmt.Sprintf("Bot %d", n), AgentType: "code_agent", Band: "medium", Sources: sources, LastSeen: stamp(last)}
}

func same(t *testing.T, got, want *schema.Changes) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("changes:\n got %+v\nwant %+v", got, want)
	}
}

// With nothing kept there is nothing to compare with, so nothing is new. But no
// earlier run saw any of it.
func TestCompare_FirstRun(t *testing.T) {
	got, unseen, _ := chain(t, run(0, reads(in("github")), bot(2, "github"), bot(1, "github")))
	same(t, got, &schema.Changes{Status: schema.ChangesFirstRun})
	if !maps.Equal(unseen, map[string]Unseen{id(1): FirstRun, id(2): FirstRun}) {
		t.Errorf("what no earlier run saw: %v", unseen)
	}
}

// Time alone changes nothing: the points for it can move the band.
func TestCompare_SameTwice(t *testing.T) {
	a := bot(1, "github", "endpoint").owned("dana@corp.test", "github").tool("search", "github")
	older := a
	older.Band = "high"
	r := reads(in("github"), in("endpoint"))
	got, unseen, _ := chain(t, run(0, r, a), run(7, r, older), run(14, r, older))
	same(t, got, want(7))
	if len(unseen) != 0 {
		t.Errorf("what no earlier run saw: %v", unseen)
	}
}

func TestCompare_NewGoneAndChanged(t *testing.T) {
	r := reads(in("github"), in("endpoint"))
	was := bot(1, "github").owned("dana@corp.test", "github").tool("search", "github").tool("mail", "github")
	is := bot(1, "github", "endpoint").owned("kim@corp.test", "endpoint").tool("search", "github").tool("shell", "github").band("high").stage("observed")
	left := bot(2, "github").owned("dana@corp.test", "github")
	left.Repo, left.Devices = "github.com/acme/agents", []string{"lp-0142"}
	gone := goneBot(2, 0, "github")
	gone.Owner, gone.Repo, gone.Devices = "dana@corp.test", "github.com/acme/agents", []string{"lp-0142"}

	got, unseen, _ := chain(t, run(0, r, was, left), run(1, r, is, bot(3, "github")))
	same(t, got, want(0, isNew(id(3)), isGone(gone), changed(id(1),
		turned("owner", "dana@corp.test", "kim@corp.test"),
		turned("band", "medium", "high"),
		turned("stage", "unconstrained", "observed"),
		added("platform", "endpoint"),
		schema.ChangedFact{Fact: "tool", Added: []string{"shell"}, Removed: []string{"mail"}})))
	if !maps.Equal(unseen, map[string]Unseen{id(3): New}) {
		t.Errorf("what no earlier run saw: %v", unseen)
	}
}

// An agent is gone only when the source that saw it read the same places again,
// in full. Otherwise it was not checked, with the reason.
func TestCompare_GoneNeedsProof(t *testing.T) {
	for name, tc := range map[string]struct {
		was Agent
		now []Read
		why string
	}{
		"failed":               {bot(1, "github"), reads(in("github").as("failed")), schema.WhyFailed},
		"no sign-in":           {bot(1, "github"), reads(in("github").as("not_connected")), schema.WhyNotConnected},
		"partly read":          {bot(1, "github"), reads(in("github").partly("aaaaaaaaaaaa")), schema.WhyPartial},
		"left out with a flag": {bot(1, "github"), reads(in("github").as("skipped")), schema.WhyNotRead},
		"not in the run":       {bot(1, "github"), reads(in("endpoint")), schema.WhyNotRead},
		"another organization": {bot(1).at("github", acct, orgA), reads(in("github", acct, orgB)), schema.WhyOtherPlace},
		"another account":      {bot(1, "github"), reads(in("github", other)), schema.WhyOtherPlace},
		"a part of the source": {bot(1).at("github", acct, "part:0123456789ab"), reads(in("github", acct)), schema.WhyPartial},
		"which account?":       {bot(1).at("slack", UnknownAccount), reads(in("slack", UnknownAccount)), schema.WhyNoAccount},
		"the account not said": {bot(1, "aws"), reads(in("aws", UnknownAccount)), schema.WhyNoAccount},
		"seen only in use":     {bot(1, "traces").inUse("traces"), reads(in("traces")), schema.WhyUseOnly},
	} {
		t.Run(name, func(t *testing.T) {
			source := tc.was.Seen[0].Source
			first := run(0, reads(in(source, tc.was.Seen[0].Places...)), tc.was)
			missing := run(1, tc.now)
			same(t, after(t, first, missing), want(0, open(source, tc.why, 1, 0)))
			// It is there again, and that is no news.
			first.At = day(2)
			same(t, after(t, run(0, first.Reads, tc.was), missing, first), want(1, func(c *schema.Changes) { c.Oldest = oldest(tc.now, first.Reads[0]) }))
		})
	}
}

// oldest is when a source was last read, when the run in between did not read it.
func oldest(between []Read, r Read) string {
	for _, b := range between {
		if b.Source == r.Source && len(b.Places) > 0 && !slices.ContainsFunc(r.Places, func(p Place) bool { return !slices.Contains(b.Places, p) }) {
			return ""
		}
	}
	return stamp(0)
}

// Every source that saw it has to be read in full, all in one run.
func TestCompare_GoneNeedsEverySource(t *testing.T) {
	both := bot(1, "endpoint", "github")
	all, noHub, noScan := reads(in("endpoint"), in("github")), reads(in("endpoint")), reads(in("github"))
	same(t, after(t, run(0, all, both), run(1, noHub)), want(0, open("github", schema.WhyNotRead, 1, 0)))
	same(t, after(t, run(0, all, both), run(1, noHub), run(2, noScan)), want(1, open("endpoint", schema.WhyNotRead, 1, 0), func(c *schema.Changes) { c.Oldest = stamp(0) }))
	same(t, after(t, run(0, all, both), run(1, noHub, bot(1, "endpoint")), run(2, all)),
		want(1, isGone(goneBot(1, 1, "endpoint", "github")), func(c *schema.Changes) { c.Oldest = stamp(0) }))
}

// What only shows use proves nothing on its own. Beside a source that lists the
// agent it has to be read too, and has to be silent.
func TestCompare_GoneAndUse(t *testing.T) {
	a := bot(1, "github", "traces").inUse("traces")
	all := reads(in("github"), in("traces"))
	same(t, after(t, run(0, all, a), run(1, all)), want(0, isGone(goneBot(1, 0, "github", "traces"))))
	same(t, after(t, run(0, all, a), run(1, reads(in("github")))), want(0, open("traces", schema.WhyNotRead, 1, 0)))
	same(t, after(t, run(0, all, a), run(1, all, bot(1, "traces").inUse("traces"))), want(0, changed(id(1), removed("platform", "github"))))
}

// An agent counts once, under the reason a person can do most about.
func TestCompare_OneReasonForEach(t *testing.T) {
	a := bot(1, "endpoint", "github", "slack")
	now := reads(in("endpoint").as("skipped"), in("github").as("failed"), in("slack").as("failed"))
	same(t, after(t, run(0, reads(in("endpoint"), in("github"), in("slack")), a), run(1, now)), want(0, open("github", schema.WhyFailed, 1, 0)))
}

// Nobody had looked there before: what is found is not new.
func TestCompare_FirstRead(t *testing.T) {
	r0 := reads(in("github", acct, orgA))
	a, b := bot(1).at("github", acct, orgA), bot(2).at("github", acct, orgB)

	got, unseen, _ := chain(t, run(0, r0, a), run(1, append(r0, in("endpoint")), a, bot(3, "endpoint")))
	same(t, got, want(0, firstRead("endpoint", 1)))
	if !maps.Equal(unseen, map[string]Unseen{id(3): FirstRead}) {
		t.Errorf("what no earlier run saw: %v", unseen)
	}
	// Another organization, account or repo of a source that was read.
	same(t, after(t, run(0, r0, a), run(1, reads(in("github", acct, orgA, orgB)), a, b)), want(0, firstRead("github", 1)))
	// It had a chance to show in a source that was read.
	same(t, after(t, run(0, r0, a), run(1, append(r0, in("endpoint")), a, bot(3).at("github", acct, orgA).at("endpoint", acct))), want(0, isNew(id(3))))
	// A source that failed until now was not read.
	same(t, after(t, run(0, append(r0, in("endpoint").as("failed")), a), run(1, append(r0, in("endpoint")), a, bot(3, "endpoint"))), want(0, firstRead("endpoint", 1)))
	// What the source says of a known agent the first time is no change of it. It is
	// counted, because the report says other things of the agent than the last one.
	is := bot(1).at("github", acct, orgA).at("endpoint", acct).owned("dana@corp.test", "endpoint").tool("shell", "endpoint").band("high").stage("observed")
	same(t, after(t, run(0, r0, a), run(1, append(r0, in("endpoint")), is)), want(0, open("endpoint", schema.WhyFirstRead, 0, 1)))
	// Nor in the run after it.
	same(t, after(t, run(0, r0, a), run(1, append(r0, in("endpoint")), is), run(2, append(r0, in("endpoint")), is)), want(1))
}

// Two repos with one state folder: each is compared with its own last run.
func TestCompare_PlacesInTurn(t *testing.T) {
	repoA, repoB := PlaceOf("repo", "github.com/acme/a"), PlaceOf("repo", "github.com/acme/b")
	a1, a2, b1 := bot(1).at("code", repoA), bot(2).at("code", repoA), bot(3).at("code", repoB)
	runA, runB := reads(in("code", repoA)), reads(in("code", repoB))
	old := func(n int) func(*schema.Changes) { return func(c *schema.Changes) { c.Oldest = stamp(n) } }
	same(t, after(t, run(0, runA, a1), run(1, runB, b1)), want(0, open("code", schema.WhyOtherPlace, 1, 0), firstRead("code", 1)))
	same(t, after(t, run(0, runA, a1), run(1, runB, b1), run(2, runA, a1, a2)), want(1, old(0), isNew(id(2)), open("code", schema.WhyOtherPlace, 1, 0)))
	same(t, after(t, run(0, runA, a1), run(1, runB, b1), run(2, runA, a1, a2), run(3, runB)),
		want(2, old(1), isGone(goneBot(3, 1, "code")), open("code", schema.WhyOtherPlace, 2, 0)))
}

func TestCompare_Owner(t *testing.T) {
	r := reads(in("github"), in("endpoint"))
	dana, kim := "dana@corp.test", "kim@corp.test"
	plain := bot(1, "github", "endpoint")
	for name, tc := range map[string]struct {
		was  Agent
		now  []Read
		is   Agent
		want []func(*schema.Changes)
	}{
		"another":                      {plain.owned(dana, "github"), r, plain.owned(kim, "github"), []func(*schema.Changes){changed(id(1), turned("owner", dana, kim))}},
		"first":                        {plain, r, plain.owned(kim, "github"), []func(*schema.Changes){changed(id(1), turned("owner", "", kim))}},
		"nobody any more":              {plain.owned(dana, "github"), r, plain, []func(*schema.Changes){changed(id(1), turned("owner", dana, ""))}},
		"the same from another source": {plain.owned(dana, "github"), r, plain.owned(dana, "endpoint"), nil},
		"its source failed": {plain.owned(dana, "github"), reads(in("github").as("failed"), in("endpoint")), bot(1, "endpoint").owned(kim, "endpoint"),
			[]func(*schema.Changes){open("github", schema.WhyFailed, 0, 1)}},
		"its source does not list the agent": {bot(1, "github").also("endpoint").owned(dana, "endpoint"), reads(in("github")), bot(1, "github"),
			[]func(*schema.Changes){open("endpoint", schema.WhyNotRead, 0, 1)}},
		"its source was partly read": {plain.owned(dana, "github"), reads(in("github").partly("aaaaaaaaaaaa"), in("endpoint")), plain.way("aaaaaaaaaaaa", "github"),
			[]func(*schema.Changes){open("github", schema.WhyPartial, 0, 1)}},
		"named by use alone": {plain.owned(dana, "github").inUse("github"), r, plain.inUse("github").owned(kim, "endpoint"), nil},
	} {
		t.Run(name, func(t *testing.T) {
			same(t, after(t, run(0, r, tc.was), run(1, tc.now, tc.is)), want(0, tc.want...))
		})
	}
	// The owner a failed source named is compared once it is read again.
	failed := run(1, reads(in("github").as("failed"), in("endpoint")), bot(1, "endpoint").owned(kim, "endpoint"))
	old := func(c *schema.Changes) { c.Oldest = stamp(0) }
	same(t, after(t, run(0, r, plain.owned(dana, "github")), failed, run(2, r, plain.owned(dana, "github"))), want(1, old))
	same(t, after(t, run(0, r, plain.owned(dana, "github")), failed, run(2, r, plain.owned(kim, "endpoint"))), want(1, old, changed(id(1), turned("owner", dana, kim))))
}

func TestCompare_Touches(t *testing.T) {
	r := reads(in("github"), in("traces"))
	plain := bot(1, "github", "traces").inUse("traces")
	gap, lessGap := Way("aaaaaaaaaaaa"), Way("bbbbbbbbbbbb")
	partly := func(w Way) []Read { return reads(in("github").partly(w), in("traces")) }
	for name, tc := range map[string]struct {
		before []Read
		was    Agent
		now    []Read
		is     Agent
		want   []func(*schema.Changes)
	}{
		"added":   {r, plain, r, plain.tool("mail", "github"), []func(*schema.Changes){changed(id(1), added("tool", "mail"))}},
		"removed": {r, plain.tool("mail", "github"), r, plain, []func(*schema.Changes){changed(id(1), removed("tool", "mail"))}},
		// A source that is partly read adds, and never takes away.
		"added in a part":            {r, plain, partly(gap), plain.way(gap, "github").tool("mail", "github"), []func(*schema.Changes){changed(id(1), added("tool", "mail"))}},
		"not in a part":              {r, plain.tool("mail", "github"), partly(gap), plain.way(gap, "github"), []func(*schema.Changes){open("github", schema.WhyPartial, 0, 1)}},
		"added with the same gap":    {partly(gap), plain.way(gap, "github"), partly(gap), plain.way(gap, "github").tool("mail", "github"), []func(*schema.Changes){changed(id(1), added("tool", "mail"))}},
		"the gap could have hid it":  {partly(gap), plain.way(gap, "github"), r, plain.tool("mail", "github"), []func(*schema.Changes){open("github", schema.WhyPartial, 0, 1)}},
		"another gap":                {partly(gap), plain.way(gap, "github"), partly(lessGap), plain.way(lessGap, "github").tool("mail", "github"), []func(*schema.Changes){open("github", schema.WhyPartial, 0, 1)}},
		"cut short twice":            {partly(Flaky), plain.way(Flaky, "github"), partly(Flaky), plain.way(Flaky, "github").tool("mail", "github"), []func(*schema.Changes){open("github", schema.WhyPartial, 0, 1)}},
		"used for the first time":    {r, plain, r, plain.tool("mail", "traces"), []func(*schema.Changes){changed(id(1), added("tool", "mail"))}},
		"not used this time":         {r, plain.tool("mail", "traces"), r, plain, nil},
		"removed and not used":       {r, plain.tool("mail", "github", "traces"), r, plain, []func(*schema.Changes){changed(id(1), removed("tool", "mail"))}},
		"removed and maybe used":     {r, plain.tool("mail", "github", "traces"), reads(in("github")), bot(1, "github"), nil},
		"still used":                 {r, plain.tool("mail", "github", "traces"), r, plain.tool("mail", "traces"), nil},
		"more than the report lists": {r, plain.tool("mail", "github"), r, func() Agent { a := plain.tool("shell", "github"); a.Cut = true; return a }(), []func(*schema.Changes){open("github", schema.WhyPartial, 0, 1)}},
	} {
		t.Run(name, func(t *testing.T) {
			same(t, after(t, run(0, tc.before, tc.was), run(1, tc.now, tc.is)), want(0, tc.want...))
		})
	}
	// What a part did not show is still known when the source is read in full.
	hidden := run(1, partly(gap), plain.way(gap, "github"))
	same(t, after(t, run(0, r, plain.tool("mail", "github")), hidden, run(2, r, plain.tool("mail", "github"))), want(1))
	same(t, after(t, run(0, r, plain.tool("mail", "github")), hidden, run(2, r, plain)), want(1, changed(id(1), removed("tool", "mail"))))
	// Used in one week and not in the next, and then again: no news either time.
	quiet := run(1, r, plain)
	same(t, after(t, run(0, r, plain.tool("mail", "traces")), quiet, run(2, r, plain.tool("mail", "traces"))), want(1))
}

// Traces write the name of an MCP server in their own way, and the report takes the form
// of a source that has it as people write it. So the form depends on what a run reads.
func TestCompare_ServerInTwoForms(t *testing.T) {
	r, traces := reads(in("vault"), in("traces")), reads(in("traces"))
	servers := func(a Agent, from string, names ...string) Agent {
		for _, name := range names {
			a.Touches = append(slices.Clone(a.Touches), Touch{Kind: "mcp_server", Value: name, From: strings.Fields(from)})
		}
		return a
	}
	plain, alone := bot(1, "vault", "traces").inUse("traces"), bot(1, "traces").inUse("traces")
	good, own, other := servers(plain, "vault traces", "Team-notes.v2"), servers(plain, "traces", "Team_notes_v2"), servers(alone, "", "Team_notes_v2")
	for name, tc := range map[string]struct {
		runs []Run
		want []func(*schema.Changes)
	}{
		"the vault is not read":         {[]Run{run(0, r, good), run(1, traces, other)}, []func(*schema.Changes){open("vault", schema.WhyNotRead, 0, 1)}},
		"and is read again":             {[]Run{run(0, r, good), run(1, traces, other), run(2, r, good)}, nil},
		"and does not name it any more": {[]Run{run(0, r, good), run(1, traces, other), run(2, r, own)}, nil},
		"the vault stops naming it":     {[]Run{run(0, r, good), run(1, r, own)}, nil},
		"and names it again":            {[]Run{run(0, r, good), run(1, r, own), run(2, r, good)}, nil},
		"the vault begins to name it":   {[]Run{run(0, r, own), run(1, r, good)}, nil},
		"and stops":                     {[]Run{run(0, r, own), run(1, r, good), run(2, r, own)}, nil},
		"nothing names it any more":     {[]Run{run(0, r, good), run(1, r, plain)}, []func(*schema.Changes){changed(id(1), removed("mcp_server", "Team-notes.v2"))}},
		// Two that one run lists are two.
		"a second one": {[]Run{run(0, r, servers(plain, "vault", "orders-db")), run(1, r, servers(plain, "vault", "orders-db", "orders_db"))},
			[]func(*schema.Changes){changed(id(1), added("mcp_server", "orders_db"))}},
		"one of two": {[]Run{run(0, r, servers(plain, "vault", "orders-db", "orders_db")), run(1, r, servers(plain, "vault", "orders-db"))},
			[]func(*schema.Changes){changed(id(1), removed("mcp_server", "orders_db"))}},
		"one for two": {[]Run{run(0, r, servers(plain, "vault", "orders-db", "orders.db")), run(1, r, servers(plain, "vault", "orders_db"))},
			[]func(*schema.Changes){changed(id(1), removed("mcp_server", "orders.db"))}},
		"two for one": {[]Run{run(0, r, servers(plain, "vault", "orders_db")), run(1, r, servers(plain, "vault", "orders-db", "orders.db"))},
			[]func(*schema.Changes){changed(id(1), added("mcp_server", "orders.db"))}},
		// Traces write an underscore for a mark, and never a hyphen for a dot.
		"other marks": {[]Run{run(0, r, servers(plain, "vault", "api-internal.corp.test")), run(1, r, servers(plain, "vault", "api.internal.corp.test"))},
			[]func(*schema.Changes){changed(id(1), schema.ChangedFact{Fact: "mcp_server", Added: []string{"api.internal.corp.test"}, Removed: []string{"api-internal.corp.test"}})}},
		"other marks, and its form in traces": {[]Run{run(0, r, servers(plain, "vault", "orders-db", "orders.db")), run(1, r, servers(servers(plain, "vault", "orders db"), "traces", "orders_db"))},
			[]func(*schema.Changes){changed(id(1), schema.ChangedFact{Fact: "mcp_server", Added: []string{"orders db"}, Removed: []string{"orders.db"}})}},
		"another word": {[]Run{run(0, r, servers(plain, "vault", "orders-db")), run(1, r, servers(plain, "vault", "order-db"))},
			[]func(*schema.Changes){changed(id(1), schema.ChangedFact{Fact: "mcp_server", Added: []string{"order-db"}, Removed: []string{"orders-db"}})}},
		"a tool has one form": {[]Run{run(0, r, plain.tool("send mail", "vault")), run(1, r, plain.tool("send_mail", "vault"))},
			[]func(*schema.Changes){changed(id(1), schema.ChangedFact{Fact: "tool", Added: []string{"send_mail"}, Removed: []string{"send mail"}})}},
	} {
		t.Run(name, func(t *testing.T) {
			got := after(t, tc.runs...)
			got.Oldest = "" // the vault can have been read longer ago
			same(t, got, want(len(tc.runs)-2, tc.want...))
		})
	}
}

// The machine and the repo of an agent stay known while the source that names them
// cannot be read.
func TestCompare_GoneWithoutItsMachine(t *testing.T) {
	r := reads(in("endpoint"), in("github"))
	a := bot(1, "endpoint", "github")
	a.Devices, a.Repo = []string{"lp-0142"}, "github.com/acme/agents"
	gone := goneBot(1, 1, "endpoint", "github")
	gone.Devices, gone.Repo = a.Devices, a.Repo
	same(t, after(t, run(0, r, a), run(1, reads(in("endpoint").as("failed"), in("github")), bot(1, "github")), run(2, r)),
		want(1, isGone(gone), func(c *schema.Changes) { c.Oldest = stamp(0) }))
}

// A source that only said something of an agent can list it one day, and the other
// way round.
func TestCompare_ListedAndNot(t *testing.T) {
	r := reads(in("endpoint"), in("github"))
	says, lists := bot(1, "endpoint").also("github"), bot(1, "endpoint", "github")
	same(t, after(t, run(0, r, says), run(1, r, lists)), want(0, changed(id(1), added("platform", "github"))))
	same(t, after(t, run(0, r, lists), run(1, r, says)), want(0, changed(id(1), removed("platform", "github"))))
	gap := Way("aaaaaaaaaaaa")
	partly := reads(in("endpoint"), in("github").partly(gap))
	same(t, after(t, run(0, partly, says.way(gap, "github")), run(1, partly, lists.way(gap, "github")), run(2, partly, lists.way(gap, "github").band("high"))),
		want(1, changed(id(1), turned("band", "medium", "high"))))
}

// A caller that does not say how a source was partly read, or who says something,
// gets no news from it that could be wrong.
func TestCompare_NotSaid(t *testing.T) {
	r := reads(in("github").partly(Full))
	same(t, after(t, run(0, r, bot(1, "github").way(Flaky)), run(1, r, bot(1, "github").way(Flaky).tool("mail"))), want(0, open("github", schema.WhyPartial, 0, 1)))
	r = reads(in("github"), in("endpoint"))
	same(t, after(t, run(0, r, bot(1, "github", "endpoint").tool("mail", "slack").owned("dana@corp.test")), run(1, reads(in("github")), bot(1, "github"))),
		want(0, open("endpoint", schema.WhyNotRead, 0, 1)))
}

// The band and the stage come from everything known of an agent. They count when
// nothing behind them is open.
func TestCompare_BandAndStage(t *testing.T) {
	r := reads(in("github"), in("endpoint"), in("traces"))
	plain := bot(1, "github", "endpoint")
	gap := Way("aaaaaaaaaaaa")
	up := []func(*schema.Changes){changed(id(1), turned("band", "medium", "high"))}
	for name, tc := range map[string]struct {
		before []Read
		was    Agent
		now    []Read
		is     Agent
		want   []func(*schema.Changes)
	}{
		"up":            {r, plain, r, plain.band("high"), up},
		"down":          {r, plain.band("high"), r, plain.band("low"), []func(*schema.Changes){changed(id(1), turned("band", "high", "low"))}},
		"stage":         {r, plain, r, plain.stage("constrained"), []func(*schema.Changes){changed(id(1), turned("stage", "unconstrained", "constrained"))}},
		"unknown stage": {r, plain.stage(""), r, plain, nil},
		// The points for time hid it: both reports say high.
		"no change to see": {r, func() Agent { a := plain; a.Band = "high"; return a }(), r, plain.band("high"), nil},
		"a source failed": {r, plain, reads(in("github"), in("endpoint").as("failed")), bot(1, "github").band("high"),
			[]func(*schema.Changes){open("endpoint", schema.WhyFailed, 0, 1)}},
		"read worse than before": {r, plain, reads(in("github").partly(gap), in("endpoint")), plain.way(gap, "github").band("high"),
			[]func(*schema.Changes){open("github", schema.WhyPartial, 0, 1)}},
		"read better than before": {reads(in("github").partly(gap), in("endpoint")), plain.way(gap, "github"), r, plain.band("high"),
			[]func(*schema.Changes){open("github", schema.WhyPartial, 0, 1)}},
		"read as before": {reads(in("github").partly(gap), in("endpoint")), plain.way(gap, "github"), reads(in("github").partly(gap), in("endpoint")), plain.way(gap, "github").band("high"), up},
		"a tool that a part does not show": {reads(in("github").partly(gap)), bot(1, "github").way(gap).tool("mail", "github").band("high"), reads(in("github").partly(gap)), bot(1, "github").way(gap),
			[]func(*schema.Changes){open("github", schema.WhyPartial, 0, 1)}},
		"only not in use": {r, bot(1, "github", "traces").inUse("traces").band("high"), r, bot(1, "github"), []func(*schema.Changes){open("traces", schema.WhyUseOnly, 0, 1)}},
	} {
		t.Run(name, func(t *testing.T) {
			same(t, after(t, run(0, tc.before, tc.was), run(1, tc.now, tc.is)), want(0, tc.want...))
		})
	}
	// The band of the last run that could read everything is the one to compare with.
	old := func(c *schema.Changes) { c.Oldest = stamp(0) }
	failed := run(1, reads(in("github"), in("endpoint").as("failed"), in("traces")), bot(1, "github").band("high").stage(""))
	same(t, after(t, run(0, r, plain), failed, run(2, r, plain)), want(1, old))
	same(t, after(t, run(0, r, plain), failed, run(2, r, plain.band("high").stage("observed"))),
		want(1, old, changed(id(1), turned("band", "medium", "high"), turned("stage", "unconstrained", "observed"))))
	// A source that is read for the first time in between can have moved it.
	more := run(1, reads(in("github"), in("endpoint").as("failed"), in("okta")), bot(1, "github", "okta").band("high"))
	all := reads(in("github"), in("endpoint"), in("okta"))
	every := bot(1, "github", "endpoint", "okta")
	same(t, after(t, run(0, reads(in("github"), in("endpoint")), plain), more, run(2, all, every.band("high"))), want(1, old, open("okta", schema.WhyFirstRead, 0, 1)))
	// A source that had been read before and did not list the agent is part of what changed.
	same(t, after(t, run(0, all, plain), more, run(2, all, every.band("high"))), want(1, old, changed(id(1), turned("band", "medium", "high"))))
	// One that is missing now was not in the old band either.
	same(t, after(t, run(0, reads(in("github"), in("endpoint")), plain), more, run(2, reads(in("github"), in("endpoint"), in("okta").as("failed")), plain.band("high"))),
		want(1, old, changed(id(1), turned("band", "medium", "high")), open("okta", schema.WhyFailed, 0, 1)))
}

// More sources can only raise a stage. So one that is lower now did fall, whatever was
// read for the first time meanwhile: a control that is no more is never lost.
func TestCompare_StageThatFell(t *testing.T) {
	two, three := reads(in("github"), in("endpoint")), reads(in("github"), in("endpoint"), in("slack"))
	fell := changed(id(1), turned("stage", "constrained", "unconstrained"))
	before := run(0, two, bot(1, "github", "endpoint").stage("constrained"))
	same(t, after(t, before, run(1, three, bot(1, "github", "endpoint", "slack").band("high"))), want(0, fell, open("slack", schema.WhyFirstRead, 0, 1)))

	between := run(1, reads(in("github").as("failed"), in("endpoint"), in("slack")), bot(1, "endpoint", "slack").stage("constrained"))
	same(t, after(t, before, between, run(2, three, bot(1, "github", "endpoint", "slack").band("high"))),
		want(1, func(c *schema.Changes) { c.Oldest = stamp(0) }, fell, open("slack", schema.WhyFirstRead, 0, 1)))

	// One that rose can be the word of the new source, and one that a missing source
	// had spoken for proves nothing.
	same(t, after(t, run(0, two, bot(1, "github", "endpoint")), run(1, three, bot(1, "github", "endpoint", "slack").stage("observed"))), want(0, open("slack", schema.WhyFirstRead, 0, 1)))
	same(t, after(t, before, run(1, reads(in("github").as("failed"), in("endpoint")), bot(1, "endpoint"))), want(0, open("github", schema.WhyFailed, 0, 1)))
}

// Another version finds other things. What it is the first to find may have been
// there all along, and what it does not find may still be there. So the first time
// it reads a place, nothing there is new, gone or changed.
func TestCompare_AnotherVersion(t *testing.T) {
	r := reads(in("endpoint"), in("github"))
	was := bot(1, "endpoint", "github").owned("dana@corp.test", "github").tool("mail", "github")
	is := bot(1, "endpoint", "github").tool("Mail", "github").band("high")
	upgraded := func(r Run) Run { r.Rules = "1.1.0 2026.12.9"; return r }
	version := func(c *schema.Changes) { c.OtherVersion = true }
	old := func(c *schema.Changes) { c.Oldest = stamp(0) }

	runs := []Run{run(0, r, was, bot(2, "github")), upgraded(run(1, r, is, bot(3, "github")))}
	got, unseen, _ := chain(t, runs...)
	same(t, got, want(0, version, open("github", schema.WhyOtherVersion, 1, 0), firstFound("github", 1)))
	if !maps.Equal(unseen, map[string]Unseen{id(3): Updated}) {
		t.Errorf("no earlier run saw %v, want only %s", unseen, id(3))
	}
	same(t, after(t, append(runs, upgraded(run(2, r, is, bot(4, "github"))))...),
		want(1, isNew(id(4)), isGone(goneBot(2, 0, "github"), goneBot(3, 1, "github"))))
	same(t, after(t, run(0, r, was), upgraded(run(1, r, is)), upgraded(run(2, r, is))), want(1))

	// A source that the first run of the new version did not read is compared from its
	// second read on.
	noHub := reads(in("endpoint"), in("github").as("failed"))
	first := upgraded(run(1, noHub, bot(1, "endpoint").band("high")))
	same(t, after(t, run(0, r, was, bot(2, "github")), first), want(0, version, open("github", schema.WhyFailed, 1, 0)))
	both := upgraded(run(2, r, is, bot(2, "github").tool("Shell", "github")))
	same(t, after(t, run(0, r, was, bot(2, "github")), first, both), want(1, old, open("github", schema.WhyOtherVersion, 0, 2)))
	same(t, after(t, run(0, r, was, bot(2, "github")), first, both, upgraded(run(3, r, is.tool("shell", "github"), bot(2, "github").tool("Shell", "github")))),
		want(2, changed(id(1), added("tool", "shell"))))
	same(t, after(t, run(0, r, was, bot(2, "github")), first, upgraded(run(2, r, is, bot(3, "github"), bot(4, "github", "endpoint")))),
		want(1, old, isNew(id(4)), open("github", schema.WhyOtherVersion, 1, 1), firstFound("github", 1)))

	// So is every organization.
	org := func(o ...Place) []Read { return reads(in("github", append(o, acct)...)) }
	one, two, three, four := bot(1).at("github", acct, orgA), bot(2).at("github", acct, orgB), bot(3).at("github", acct, orgB), bot(4).at("github", acct, orgB)
	runs = []Run{run(0, org(orgA, orgB), one, two, three), upgraded(run(1, org(orgA), one)), upgraded(run(2, org(orgB), two, four))}
	other := open("github", schema.WhyOtherPlace, 1, 0)
	same(t, after(t, runs[:2]...), want(0, version, open("github", schema.WhyOtherPlace, 2, 0)))
	same(t, after(t, runs...), want(1, old, other, open("github", schema.WhyOtherVersion, 1, 0), firstFound("github", 1)))
	same(t, after(t, append(runs, upgraded(run(3, org(orgB), two, four)))...), want(2, other, isGone(goneBot(3, 0, "github"))))

	// What is another there than the old version saw is counted, in the run that reads it.
	x, y := bot(1).at("github", acct, orgA), bot(2).at("github", acct, orgB).tool("search", "github").stage("constrained")
	is = bot(2).at("github", acct, orgB).tool("search", "github").tool("shell", "github").band("high")
	runs = []Run{run(0, org(orgA), x), run(1, org(orgB), y), upgraded(run(2, org(orgA), x))}
	same(t, after(t, append(runs, upgraded(run(3, org(orgB), is)))...),
		want(2, func(c *schema.Changes) { c.Oldest = stamp(1) }, other, open("github", schema.WhyOtherVersion, 0, 1)))
	same(t, after(t, append(runs, upgraded(run(3, org(orgB), y)))...), want(2, func(c *schema.Changes) { c.Oldest = stamp(1) }, other))
	same(t, after(t, append(runs, upgraded(run(3, org(orgB), is)), upgraded(run(4, org(orgB), y)))...),
		want(3, other, changed(id(2), turned("band", "high", "medium"), turned("stage", "unconstrained", "constrained"), removed("tool", "shell"))))
	is = bot(1, "endpoint", "github").tool("Mail", "github").band("high")

	// Where nobody looked before is another matter, and the source that somebody did
	// read is the one to name.
	more := append(reads(in("okta")), r...)
	same(t, after(t, run(0, r, was), upgraded(run(1, more, is, bot(3, "okta"), bot(4, "okta", "github")))),
		want(0, version, firstFound("github", 1), firstRead("okta", 1)))
}

// A source can be read with another program. When that one changes, it finds other
// things in its source, and in no other.
func TestCompare_AnotherTool(t *testing.T) {
	r := func(tool string) []Read {
		code := in("code")
		code.Tool = tool
		return reads(code, in("okta"))
	}
	was := run(0, r("0.1.13"), bot(1, "code").tool("mail", "code"), bot(2, "code"), bot(5, "okta"))
	is := []Agent{bot(1, "code").tool("Mail", "code").band("high"), bot(3, "code"), bot(4, "okta")}
	same(t, after(t, was, run(1, r("0.2.0"), is...)),
		want(0, isNew(id(4)), isGone(goneBot(5, 0, "okta")), open("code", schema.WhyOtherVersion, 1, 1), firstFound("code", 1)))
	same(t, after(t, was, run(1, r("0.2.0"), is...), run(2, r("0.2.0"), is[:1]...)),
		want(1, isGone(goneBot(2, 0, "code"), goneBot(3, 1, "code"), goneBot(4, 1, "okta"))))

	// A run that had no use for it does not hide that it changed, and says nothing
	// itself.
	same(t, after(t, was, run(1, r(""), was.Agents...), run(2, r("0.1.13"), was.Agents[1:]...)), want(1, isGone(goneBot(1, 1, "code"))))
	same(t, after(t, was, run(1, r(""), was.Agents...), run(2, r("0.2.0"), was.Agents[1:]...)), want(1, open("code", schema.WhyOtherVersion, 1, 0)))
	same(t, after(t, run(0, r("")), run(1, r("0.1.13"), bot(1, "code"))), want(0, isNew(id(1))))
}

// An administrator's scan of a machine reads every home there is, so a home that is
// no more was looked for too.
func TestCompare_EveryPlaceOfAKind(t *testing.T) {
	host := PlaceOf("machine", "m1")
	dana, lee, kim := PlaceOf("home", "/home/dana"), PlaceOf("home", "/home/lee"), PlaceOf("home", "/home/kim")
	all := func(homes ...Place) []Read { return reads(in("endpoint", append(homes, host, Every("home"))...)) }
	own := func(home Place) []Read { return reads(in("endpoint", host, home)) }
	one, two, three := bot(1).at("endpoint", host, dana), bot(2).at("endpoint", host, lee), bot(3).at("endpoint", host, kim)

	same(t, after(t, run(0, all(dana, lee), one, two), run(1, all(dana), one)), want(0, isGone(goneBot(2, 0, "endpoint"))))
	same(t, after(t, run(0, all(dana, lee), one, two), run(1, own(dana), one)), want(0, open("endpoint", schema.WhyOtherPlace, 1, 0)))
	same(t, after(t, run(0, all(dana), one), run(1, all(dana, kim), one, three)), want(0, isNew(id(3))))
	same(t, after(t, run(0, own(dana), one), run(1, all(dana, kim), one, three)), want(0, firstRead("endpoint", 1)))

	both := bot(1).at("endpoint", host, dana, kim).tool("shell", "endpoint").band("high")
	same(t, after(t, run(0, all(dana), one), run(1, all(dana, kim), both)), want(0, changed(id(1), turned("band", "medium", "high"), added("tool", "shell"))))
	same(t, after(t, run(0, all(dana, kim), both), run(1, all(dana), one)), want(0, changed(id(1), turned("band", "high", "medium"), removed("tool", "shell"))))

	// One home that was read in full says nothing of every other one.
	some, okta := all(), in("okta")
	some[0] = some[0].partly("aaaaaaaaaaaa")
	same(t, after(t, run(0, append(own(lee), okta), bot(4, "okta")), run(1, append(some, okta), bot(4, "okta")),
		run(2, append(all(kim), okta), bot(4, "okta").at("endpoint", host, kim))), want(1, open("endpoint", schema.WhyPartial, 0, 1)))

	// What an older read says is not kept once a newer one covers it.
	_, _, set := chain(t, run(0, all(dana, lee, kim), one), run(1, all(dana), one))
	if len(set.file.Reads) != 1 {
		t.Errorf("%d reads are kept, want the last one alone: %+v", len(set.file.Reads), set.file.Reads)
	}
}

// A source can count as read in full and still say that it passed something over, such
// as a file that it could not understand. What it does not show then may be in there,
// unless as much was passed over when it was last seen.
func TestCompare_PassedOver(t *testing.T) {
	one, two := Way("aaaaaaaaaaaa"), Way("bbbbbbbbbbbb")
	scan := func(w Way) []Read {
		r := in("endpoint")
		r.Way = w
		return reads(r)
	}
	a := bot(1, "endpoint").tool("mail", "endpoint")
	left := func(n int) func(*schema.Changes) { return isGone(goneBot(1, n, "endpoint")) }
	partly := func(agents, changes int) func(*schema.Changes) {
		return open("endpoint", schema.WhyPartial, agents, changes)
	}

	same(t, after(t, run(0, scan(Full), a), run(1, scan(one))), want(0, partly(1, 0)))
	same(t, after(t, run(0, scan(Full), a), run(1, scan(one)), run(2, scan(one))), want(1, partly(1, 0)))
	same(t, after(t, run(0, scan(Full), a), run(1, scan(one)), run(2, scan(Full))), want(1, left(0)))
	same(t, after(t, run(0, scan(one), a), run(1, scan(one))), want(0, left(0)))
	same(t, after(t, run(0, scan(one), a), run(1, scan(Full))), want(0, left(0)))
	same(t, after(t, run(0, scan(one), a), run(1, scan(two))), want(0, partly(1, 0)))

	same(t, after(t, run(0, scan(Full), a), run(1, scan(one), bot(1, "endpoint").way(one))), want(0, partly(0, 1)))
	same(t, after(t, run(0, scan(Full), a), run(1, scan(one), bot(1, "endpoint").way(one)), run(2, scan(one), bot(1, "endpoint").way(one))), want(1, partly(0, 1)))
	same(t, after(t, run(0, scan(one), a.way(one)), run(1, scan(one), bot(1, "endpoint").way(one))), want(0, changed(id(1), removed("tool", "mail"))))
	same(t, after(t, run(0, scan(one), a.way(one)), run(1, scan(one), a.way(one).tool("shell", "endpoint"))), want(0, changed(id(1), added("tool", "shell"))))
	same(t, after(t, run(0, scan(one), a.way(one)), run(1, scan(Full), a.tool("shell", "endpoint"))), want(0, partly(0, 1)))

	// When it still shows the same of an agent, what it passes over is of others. From
	// then on that is the read to compare with.
	none := bot(1, "endpoint").way(one)
	kept := []Run{run(0, scan(Full), a), run(1, scan(one), a.way(one))}
	then := func(more ...Run) []Run { return append(slices.Clone(kept), more...) }
	up, down := changed(id(1), turned("band", "medium", "high")), changed(id(1), turned("band", "high", "medium"))
	same(t, after(t, kept...), want(0))
	same(t, after(t, then(run(2, scan(one), none))...), want(1, changed(id(1), removed("tool", "mail"))))
	same(t, after(t, then(run(2, scan(one), a.way(one).band("high")))...), want(1, up))
	same(t, after(t, then(run(2, scan(one), a.way(one).band("high")), run(3, scan(one), a.way(one)))...), want(2, down))
	same(t, after(t, then(run(2, scan(one), a.way(one).band("high")), run(3, scan(Full), a))...), want(2, partly(0, 1)))
	same(t, after(t, then(run(2, scan(two), a.way(two).band("high")))...), want(1, partly(0, 1)))
	same(t, after(t, then(run(2, scan(two), none.way(two)))...), want(1, partly(0, 1)))
	moved := []Run{kept[0], run(1, scan(one), a.way(one).band("high"))}
	same(t, after(t, moved...), want(0, partly(0, 1)))
	same(t, after(t, append(moved, run(2, scan(one), a.way(one).band("low")))...), want(1, partly(0, 1)))
	same(t, after(t, append(moved, run(2, scan(Full), a.band("high")))...), want(1, up))

	// A read that was cut short can show by chance what the others pass over.
	short := func(n int) Run { return run(n, reads(in("endpoint").partly(Flaky)), a.way(Flaky)) }
	same(t, after(t, run(0, scan(one), none), short(1)), want(0, partly(0, 1)))
	same(t, after(t, run(0, scan(one), none), short(1), run(2, scan(one), none)), want(1, partly(0, 1)))
	same(t, after(t, run(0, scan(one), none), short(1), short(2), run(3, scan(one), none)), want(2, partly(0, 1)))
	same(t, after(t, run(0, scan(one), none), short(1), run(2, scan(Full), bot(1, "endpoint"))), want(1, changed(id(1), removed("tool", "mail"))))
	same(t, after(t, run(0, scan(one), none), short(1), run(2, scan(one), a.way(one)), run(3, scan(one), none)), want(2, changed(id(1), removed("tool", "mail"))))
	same(t, after(t, run(0, scan(one), a.way(one)), short(1), run(2, scan(one), none)), want(1, changed(id(1), removed("tool", "mail"))))
	same(t, after(t, run(0, scan(one), a.way(one)), short(1), run(2, scan(one))), want(1, left(1)))

	// So it is after an update: the second look of the new version decides.
	upgraded := func(r Run) Run { r.Rules = "1.1.0 2026.12.9"; return r }
	runs := []Run{run(0, scan(one), a.way(one)), upgraded(run(1, scan(one)))}
	same(t, after(t, runs...), want(0, func(c *schema.Changes) { c.OtherVersion = true }, open("endpoint", schema.WhyOtherVersion, 1, 0)))
	same(t, after(t, append(runs, upgraded(run(2, scan(one))))...), want(1, left(0)))
}

// A source can be read in full and say that an agent reaches more than it names. What it
// named before can still be so then, and what it names from then on may be old. Each is
// counted once, in the run where it starts.
func TestCompare_NotNamed(t *testing.T) {
	r := reads(in("github"), in("n8n"))
	code := func(tools ...string) Agent {
		a := bot(1, "github")
		for _, tool := range tools {
			a = a.tool(tool, "github")
		}
		return a
	}
	some := func(tools ...string) Agent { return code(tools...).more("github") }
	counted := open("github", schema.WhyNotNamed, 0, 1)
	list := func(agents ...Agent) []Agent { return agents }
	says := func(days []Agent, more ...func(*schema.Changes)) {
		t.Helper()
		var runs []Run
		for n, a := range days {
			runs = append(runs, run(n, r, a))
		}
		same(t, after(t, runs...), want(len(days)-2, more...))
	}

	says(list(code("mail", "shell"), some()), counted)
	says(list(code("mail", "shell"), some("mail")), counted)
	says(list(code("mail"), some(), some()))
	says(list(code("mail"), some("mail")))
	// It named them all, so another one is news.
	says(list(code("mail"), some("mail", "shell")), changed(id(1), added("tool", "shell")))
	// When it names them all again, what it had named is there or not.
	says(list(code("mail", "shell"), some(), code("mail")), changed(id(1), removed("tool", "shell")))
	says(list(code("mail", "shell"), some(), some(), code("mail", "shell")))
	says(list(some(), code("mail")), counted)
	says(list(code("mail"), some(), code("mail", "shell")), counted)
	// As long as there is more than it names, one can be added to those that it names. One
	// that it does not name any more can be among the others.
	says(list(some("mail"), some("mail", "shell")), changed(id(1), added("tool", "shell")))
	says(list(some("mail"), some("shell")), changed(id(1), added("tool", "shell")), counted)
	says(list(some("mail"), some(), some()))
	says(list(some("mail"), some(), some("mail")))
	says(list(some("mail"), some(), code()), changed(id(1), removed("tool", "mail")))

	// The band comes from what is named too, and that can only raise it. One that fell with
	// a name that is left out, or rose with one that was, is not told.
	says(list(code("mail").band("high"), some().band("low")), counted)
	says(list(some("mail").band("high"), some().band("low")), counted)
	says(list(some().band("low"), code("mail").band("high")), counted)
	rose, fell := changed(id(1), turned("band", "low", "high")), changed(id(1), turned("band", "high", "low"))
	says(list(code("mail").band("low"), some().band("high")), rose, counted)
	says(list(some().band("high"), code("mail").band("low")), fell, counted)
	// No name came or went, so what moved it is something else.
	says(list(code("mail").band("low"), some("mail").band("high")), rose)
	says(list(code("mail").band("high"), some("mail").band("low")), fell)
	says(list(some("mail").band("low"), code("mail").band("high")), rose)
	says(list(some("mail").band("high"), code("mail").band("low")), fell)
	// The stage comes from what holds the agent, and from no name.
	free := changed(id(1), turned("stage", "constrained", "unconstrained"))
	says(list(code("mail").stage("constrained"), some("mail")), free)
	says(list(code("mail").stage("constrained"), some()), free, counted)
	says(list(some().stage("constrained"), code("mail")), free, counted)
	says(list(some(), some("mail").stage("constrained")), changed(id(1), turned("stage", "unconstrained", "constrained"), added("tool", "mail")))
	says(list(some("mail").band("high"), some().band("low"), some("mail").band("high")), counted)
	says(list(code("mail").band("high"), some().band("low"), some().band("low")))
	says(list(code("mail").band("high"), some().band("low"), some().band("medium")), changed(id(1), turned("band", "low", "medium")))
	says(list(some("mail"), some("mail", "shell").band("high")), changed(id(1), turned("band", "medium", "high"), added("tool", "shell")))
	// The owner does not, and neither does whether the agent is there.
	says(list(code("mail").owned("dana@corp.test", "github"), some("mail").owned("lee@corp.test", "github")), changed(id(1), turned("owner", "dana@corp.test", "lee@corp.test")))
	same(t, after(t, run(0, r, code("mail")), run(1, r, some()), run(2, r)), want(1, isGone(goneBot(1, 1, "github"))))

	// What another source names as well is there while that one names it, and is not
	// known when it does not.
	two := func(tools map[string][]string) Agent {
		a := bot(1, "github", "n8n")
		for tool, from := range tools {
			a = a.tool(tool, from...)
		}
		return a
	}
	both, one, none := two(map[string][]string{"mail": {"github", "n8n"}}), two(map[string][]string{"mail": {"n8n"}}).more("github"), two(nil).more("github")
	says(list(both, one))
	says(list(both, one, one, none), counted)
	says(list(both, one, one, none, none))
	says(list(both, one, two(nil)), changed(id(1), removed("tool", "mail")))
	says(list(two(map[string][]string{"mail": {"n8n"}}), two(nil).more("github")), changed(id(1), removed("tool", "mail")))

	// A source that failed in between changes nothing of that.
	away := reads(in("github").as("failed"), in("n8n"))
	left := bot(1, "n8n")
	first := two(map[string][]string{"mail": {"github"}})
	from := func(day int) func(*schema.Changes) { return func(c *schema.Changes) { c.Oldest = stamp(day) } }
	same(t, after(t, run(0, r, first), run(1, away, left), run(2, r, none)), want(1, from(0), counted))
	same(t, after(t, run(0, r, first), run(1, r, none), run(2, away, left), run(3, r, none)), want(2, from(1)))
	same(t, after(t, run(0, r, first), run(1, r, none), run(2, away, left), run(3, r, two(nil))), want(2, from(1), changed(id(1), removed("tool", "mail"))))
	// The band of the run before that one is kept meanwhile, and that had come from more.
	other := reads(in("github"), in("n8n").as("failed"))
	same(t, after(t, run(0, r, first.more("github").band("high")), run(1, other, some().band("low")), run(2, r, none.band("low"))), want(1, from(0), counted))
	// Neither does one that was read worse: what it had named in full is what counts.
	gap := Way("aaaaaaaaaaaa")
	worse := func(n int, a Agent) Run {
		return run(n, reads(in("github").partly(gap), in("n8n")), a.way(gap, "github"))
	}
	same(t, after(t, run(0, r, code("mail")), worse(1, some()), run(2, r, some())), want(1, counted))
	same(t, after(t, run(0, r, code("mail")), worse(1, some()), run(2, r, code("shell"))), want(1, changed(id(1), schema.ChangedFact{Fact: "tool", Added: []string{"shell"}, Removed: []string{"mail"}})))
	// One that passes over the same file in every run is as good as one that does not.
	passed := in("github")
	passed.Way = gap
	always := func(n int, a Agent) Run { return run(n, reads(passed), a.way(gap)) }
	same(t, after(t, always(0, code("mail")), always(1, some())), want(0, counted))
	same(t, after(t, always(0, code("mail")), always(1, some()), always(2, some())), want(1))
	same(t, after(t, always(0, code("mail")), always(1, some()), always(2, code("mail"))), want(1))
	// One that only a read that was cut short showed was not named in the read before that,
	// and can have moved the band since.
	short := run(1, reads(in("github").partly(Flaky), in("n8n")), code("mail").band("high").way(Flaky))
	same(t, after(t, run(0, r, some()), short, run(2, r, some())), want(1, counted))
	same(t, after(t, run(0, r, some()), short, run(2, r, code())), want(1, changed(id(1), removed("tool", "mail"))))
	same(t, after(t, run(0, r, some()), short, run(2, r, code("mail").band("high"))), want(1, counted))
	same(t, after(t, always(0, some()), short, always(2, code("mail").band("high"))), want(1, counted))

	// What holds the agent can be out of sight for another reason in the same run, or before.
	// Then its stage is not told.
	half := func(n int, a Agent) Run {
		return run(n, reads(in("github"), in("n8n").partly(Flaky)), a.way(Flaky, "n8n"))
	}
	pair := bot(1, "github", "n8n")
	partly := open("n8n", schema.WhyPartial, 0, 1)
	same(t, after(t, half(0, pair), worse(1, pair.stage("isolated")), run(2, r, pair.more("n8n").stage("isolated"))), want(1, partly))
	held := bot(1, "github").tool("mail", "github").band("high").stage("constrained")
	seen := two(map[string][]string{"mail": {"github"}}).band("high")
	same(t, after(t, run(0, r, pair.more("github").stage("constrained")), run(1, other, held), worse(50, seen), run(95, away, left), worse(96, seen)),
		want(95, from(50), open("github", schema.WhyPartial, 0, 1)))

	// It is kept as long as anything that no run can check, and does not go without a word.
	same(t, after(t, run(0, r, code("mail")), run(1, r, some()), run(89, r, some()), run(90, r, code())), want(89, changed(id(1), removed("tool", "mail"))))
	same(t, after(t, run(0, r, code("mail")), run(1, r, some()), run(95, r, some())), want(1))
	same(t, after(t, run(0, r, code("mail")), run(1, r, some()), run(95, r, some()), run(96, r, code("mail"))), want(95, counted))
	both, one = both.more("github"), two(map[string][]string{"mail": {"n8n"}}).more("github")
	same(t, after(t, run(0, r, both), run(1, r, one), run(50, r, one), run(95, r, none)), want(50, counted))
	// When what it had named in full is dropped, the read after that is the one that counts.
	skipped := run(92, reads(in("github").as("skipped"), in("n8n")), left)
	passes := func(n int, a Agent) Run { return run(n, reads(passed, in("n8n")), a.way(gap, "github")) }
	same(t, after(t, run(0, r, first), passes(1, none), skipped, passes(93, first)), want(92, from(1), counted))
}

// The report names one owner. While that one cannot be checked it can name another, that
// a source may have named before. Then neither of the two is news in the run after that.
func TestCompare_OwnerInItsPlace(t *testing.T) {
	r := reads(in("github"), in("okta"))
	hers, theirs := bot(1, "github").owned("dana@corp.test", "github"), bot(1, "github", "okta").owned("lee@corp.test", "okta")
	gap := Way("aaaaaaaaaaaa")
	worse := reads(in("github").partly(gap), in("okta"))
	between := run(1, worse, theirs.way(gap, "github"))
	same(t, after(t, run(0, reads(in("github")), hers), between), want(0, open("github", schema.WhyPartial, 0, 1)))
	notNews := want(1, open("okta", schema.WhyFirstRead, 0, 1))
	same(t, after(t, run(0, reads(in("github")), hers), between, run(2, r, theirs)), notNews)
	same(t, after(t, run(0, reads(in("github")), hers), between, run(2, worse, theirs.way(gap, "github")), run(3, r, theirs)), func() *schema.Changes { c := *notNews; c.Since = stamp(2); return &c }())
	same(t, after(t, run(0, reads(in("github")), hers), between, run(2, r, theirs), run(3, r, theirs)), want(2))
	same(t, after(t, run(0, reads(in("github")), hers), between, run(2, r, bot(1, "github", "okta").owned("dana@corp.test", "github"))), want(1))
	same(t, after(t, run(0, reads(in("github")), hers), between, run(2, r, bot(1, "github", "okta").owned("kim@corp.test", "okta"))),
		want(1, changed(id(1), turned("owner", "dana@corp.test", "kim@corp.test"))))
	// It is not forgotten while its own source cannot be read.
	away := run(2, reads(in("github"), in("okta").as("failed")), hers)
	same(t, after(t, run(0, reads(in("github")), hers), between, away, run(3, r, theirs)),
		want(2, func(c *schema.Changes) { c.Oldest = stamp(1) }, open("okta", schema.WhyFirstRead, 0, 1)))
	silent := run(2, r, bot(1, "github", "okta").owned("dana@corp.test", "github"))
	same(t, after(t, run(0, reads(in("github")), hers), between, silent, run(3, r, theirs)), want(2, changed(id(1), turned("owner", "dana@corp.test", "lee@corp.test"))))
	// The one that decides can agree with one that was not named before.
	agreed := bot(1, "endpoint", "github", "okta").owned("lee@corp.test", "endpoint", "okta")
	known := reads(in("endpoint"), in("github"))
	all := reads(in("endpoint"), in("github"), in("okta"))
	same(t, after(t, run(0, known, bot(1, "endpoint", "github").owned("dana@corp.test", "github")), run(1, all, agreed)), want(0, open("okta", schema.WhyFirstRead, 0, 1)))
	same(t, after(t, run(0, known, bot(1, "endpoint", "github").owned("dana@corp.test", "github")), run(1, all, agreed), run(2, all, agreed)), want(1))
	// When the source had not named one before, it is told as soon as it can be.
	listed := bot(1, "github", "okta").owned("dana@corp.test", "github")
	same(t, after(t, run(0, r, listed), between, run(2, r, theirs)), want(1, changed(id(1), turned("owner", "dana@corp.test", "lee@corp.test"))))
}

// The report lists only so many of the things that an agent reaches. When the list is
// cut, what is another in it is counted and not told.
func TestCompare_CutList(t *testing.T) {
	r := reads(in("github"))
	cut := func(a Agent) Agent { a.Cut = true; return a }
	a, b := bot(1, "github").tool("mail", "github"), bot(1, "github").tool("shell", "github")
	same(t, after(t, run(0, r, cut(a)), run(1, r, cut(a))), want(0))
	same(t, after(t, run(0, r, cut(a)), run(1, r, cut(b))), want(0, open("github", schema.WhyPartial, 0, 1)))
	same(t, after(t, run(0, r, a), run(1, r, cut(b))), want(0, open("github", schema.WhyPartial, 0, 1)))
}

// A source can be read and have no place to show for it: none of the hosts it tried
// had a card.
func TestCompare_ReadNothing(t *testing.T) {
	host := PlaceOf("host", "agents.corp.test")
	nothing, something := reads(Read{Source: "a2a-cards", Status: "used"}), reads(in("a2a-cards", host))
	one := bot(1).at("a2a-cards", host)
	same(t, after(t, run(0, nothing), run(1, something, one)), want(0, firstRead("a2a-cards", 1)))
	same(t, after(t, run(0, something, one), run(1, nothing)), want(0, open("a2a-cards", schema.WhyOtherPlace, 1, 0)))
}

// Two agents turn out to be one, or one to be two. Neither is news.
func TestCompare_JoinedAndParted(t *testing.T) {
	r := reads(in("github"), in("endpoint"))
	one, two := bot(1, "github").tool("mail", "github"), bot(2, "endpoint")
	joined := bot(1, "github", "endpoint").band("high")
	joined.Aliases = []string{id(2)}
	got, unseen, _ := chain(t, run(0, r, one, two), run(1, r, joined))
	same(t, got, want(0))
	if len(unseen) != 0 {
		t.Errorf("what no earlier run saw: %v", unseen)
	}
	got, unseen, _ = chain(t, run(0, r, joined), run(1, r, one, two))
	same(t, got, want(0))
	if len(unseen) != 0 {
		t.Errorf("what no earlier run saw: %v", unseen)
	}
	// An id that a run did not see is still known in the next one.
	alone := bot(1, "github")
	same(t, after(t, run(0, r, joined), run(1, reads(in("github")), alone), run(2, r, one, two)), want(1, func(c *schema.Changes) { c.Oldest = stamp(0) }))
	// What one of them was last seen by is not lost.
	same(t, after(t, run(0, r, one, two), run(1, reads(in("github")), func() Agent { a := bot(1, "github"); a.Aliases = []string{id(2)}; return a }()), run(2, reads(in("github")))),
		want(1, open("endpoint", schema.WhyNotRead, 1, 0)))
}

// What two agents have in common they still have as one, and what one of them had
// alone is not lost.
func TestCompare_JoinedWithTheSame(t *testing.T) {
	r, noScan := reads(in("github"), in("endpoint")), reads(in("github"))
	one := bot(1, "github", "endpoint").tool("mail", "endpoint", "github").tool("shell", "endpoint").owned("dana@corp.test", "endpoint")
	two := bot(2, "github", "endpoint").tool("mail", "endpoint").tool("files", "github")
	one.Devices, two.Repo = []string{"lp-0142"}, "github.com/acme/agents"
	joined := bot(1, "github").tool("mail", "github").tool("files", "github")
	joined.Aliases = []string{id(2)}
	old := func(c *schema.Changes) { c.Oldest = stamp(0) }
	runs := []Run{run(0, r, one, two), run(1, noScan, joined)}
	same(t, after(t, runs...), want(0))
	is := bot(1, "github", "endpoint").tool("mail", "github").tool("files", "github")
	same(t, after(t, append(runs, run(2, r, is))...), want(1, old, changed(id(1), turned("owner", "dana@corp.test", ""), removed("tool", "shell"))))
	gone := goneBot(1, 1, "endpoint", "github")
	gone.Owner, gone.Devices, gone.Repo = "dana@corp.test", one.Devices, two.Repo
	same(t, after(t, append(runs, run(2, r))...), want(1, old, isGone(gone)))
}

// What no run could check for 90 days is dropped without a word. A run that comes
// after a longer time still compares.
func TestCompare_Keep(t *testing.T) {
	r := reads(in("github"), in("endpoint"))
	noHub := reads(in("endpoint"))
	a := bot(1, "github")
	still := bot(2, "endpoint")
	got, _, set := chain(t, run(0, r, a, still), run(60, noHub, still), run(91, noHub, still))
	same(t, got, want(60, open("github", schema.WhyNotRead, 1, 0)))
	if data, _ := set.Encode(); strings.Contains(string(data), id(1)) || strings.Contains(string(data), "github") {
		t.Errorf("it is still kept: %s", data)
	}
	same(t, after(t, run(0, r, a, still), run(60, noHub, still), run(91, noHub, still), run(92, r, a, still)), want(91, firstRead("github", 1)))

	same(t, after(t, run(0, r, a, still), run(120, r, still)), want(0, isGone(goneBot(1, 0, "github"))))
	// One failed read after a long time costs nothing.
	failed := run(120, reads(in("github").as("failed"), in("endpoint")), still)
	same(t, after(t, run(0, r, a, still), failed, run(121, r, still)), want(120, isGone(goneBot(1, 0, "github")), func(c *schema.Changes) { c.Oldest = stamp(0) }))

	// What one of the sources said of an agent goes the same way. That it had seen the
	// agent does not: while nobody can look there, the agent is not gone.
	both := bot(1, "endpoint", "github").tool("mail", "github")
	seen := []Run{run(0, r, both), run(60, noHub, bot(1, "endpoint")), run(95, noHub, bot(1, "endpoint"))}
	same(t, after(t, seen...), want(60, open("github", schema.WhyNotRead, 0, 1)))
	got, _, set = chain(t, append(seen, run(96, noHub, bot(1, "endpoint")))...)
	same(t, got, want(95))
	if data, _ := set.Encode(); strings.Contains(string(data), "mail") {
		t.Errorf("what it said is still kept: %s", data)
	}
	same(t, after(t, append(seen, run(96, noHub))...), want(95, open("github", schema.WhyNotRead, 1, 0)))
	same(t, after(t, append(seen, run(96, r))...), want(95, isGone(goneBot(1, 95, "endpoint", "github"))))
	same(t, after(t, append(seen, run(96, noHub), run(97, r))...), want(96, isGone(goneBot(1, 95, "endpoint", "github"))))
	same(t, after(t, append(seen, run(96, r, bot(1, "endpoint")), run(97, noHub))...), want(96, isGone(goneBot(1, 96, "endpoint"))))
	// When it says something again, nothing is left to compare with.
	same(t, after(t, append(seen, run(96, r, both.tool("shell", "github").band("high")))...), want(95, open("github", schema.WhyFirstRead, 0, 1)))
	// The agent itself is dropped when nobody saw it for that long.
	got, _, set = chain(t, append(seen, run(96, noHub), run(150, noHub), run(186, noHub))...)
	same(t, got, want(150, open("github", schema.WhyNotRead, 1, 0)))
	if len(set.file.Agents) != 0 {
		t.Errorf("it is still kept: %+v", set.file.Agents[0])
	}
	unread := reads(in("endpoint").as("failed"))
	same(t, after(t, run(0, r, both), run(60, noHub, bot(1, "endpoint")), run(95, unread), run(96, noHub)),
		want(95, open("github", schema.WhyNotRead, 1, 0), func(c *schema.Changes) { c.Oldest = stamp(60) }))

	// A stage that it had spoken for is dropped with it, whatever else was read worse.
	scan := in("endpoint")
	scan.Way = "bbbbbbbbbbbb"
	alone := bot(1, "endpoint")
	spoken := []Run{run(0, r, bot(1, "endpoint", "github").stage("observed")), run(60, noHub, alone), run(95, reads(scan), alone.way(scan.Way))}
	same(t, after(t, spoken...), want(60, open("github", schema.WhyNotRead, 0, 1)))
	same(t, after(t, append(spoken, run(96, r, bot(1, "endpoint", "github")))...), want(95))

	// That a source was once read in full counts as long as the agents of that day are
	// kept, and no longer.
	short := reads(in("github").partly(Flaky))
	dropped := []Run{run(0, reads(in("github")), a), run(50, short), run(95, short), run(96, reads(in("github").partly(Flaky), in("okta")), bot(1, "okta"))}
	same(t, after(t, dropped...), want(95, firstRead("okta", 1)))
	same(t, after(t, append(dropped, run(97, reads(in("github"), in("okta")), bot(1, "github", "okta")))...), want(96, open("github", schema.WhyPartial, 0, 1)))

	// An owner that is dropped is not known then, which is not the same as nobody.
	owned := bot(1, "endpoint", "github").owned("dana@corp.test", "github")
	lost := []Run{run(0, r, owned), run(60, noHub, bot(1, "endpoint")), run(95, noHub, bot(1, "endpoint")), run(96, noHub, bot(1, "endpoint"))}
	same(t, after(t, lost...), want(95))
	same(t, after(t, append(lost, run(97, noHub, bot(1, "endpoint").owned("kim@corp.test", "endpoint")))...), want(96, open("github", schema.WhyNotRead, 0, 1)))
	same(t, after(t, append(lost, run(97, noHub, bot(1, "endpoint").owned("kim@corp.test", "endpoint")), run(98, noHub, bot(1, "endpoint")))...),
		want(97, changed(id(1), turned("owner", "kim@corp.test", ""))))

	// A tool that a source could not confirm for 90 days goes the same way.
	gap := Way("aaaaaaaaaaaa")
	partly := func(n int) Run { return run(n, reads(in("github").partly(gap)), a.way(gap)) }
	same(t, after(t, run(0, r, a.tool("mail", "github")), partly(50), partly(95)), want(50, open("github", schema.WhyPartial, 0, 1)))
	same(t, after(t, run(0, r, a.tool("mail", "github")), partly(50), partly(95), partly(96)), want(95))
	// The band that came with it is no news then: the tool may still be there.
	same(t, after(t, run(0, r, a.tool("mail", "github").band("high")), partly(50), partly(95)), want(50, open("github", schema.WhyPartial, 0, 1)))
	same(t, after(t, run(0, reads(in("github").partly(gap)), a.way(gap).tool("mail", "github").band("high")), partly(50), partly(95)), want(50, open("github", schema.WhyPartial, 0, 1)))
	// And so does the band from before the source got worse.
	worse := func(n int) Run { return run(n, reads(in("github").partly(gap)), a.way(gap).band("high")) }
	same(t, after(t, run(0, r, a), worse(50), worse(95)), want(50, open("github", schema.WhyPartial, 0, 1)))
	same(t, after(t, run(0, r, a), worse(50), worse(95), worse(96)), want(95))

	// It is dropped by place: that one is read says nothing of the other.
	oneOrg, other := reads(in("github", acct, orgA)), reads(in("github", acct, orgB))
	there := bot(1).at("github", acct, orgB)
	moved := []Run{run(0, oneOrg, bot(1).at("github", acct, orgA).tool("mail", "github")), run(50, other, there), run(95, other, there)}
	same(t, after(t, moved...), want(50, open("github", schema.WhyOtherPlace, 0, 1)))
	same(t, after(t, append(moved, run(96, other, there))...), want(95))
	same(t, after(t, append(moved, run(96, other))...), want(95, open("github", schema.WhyOtherPlace, 1, 0)))
}

// A clock that was set back gives no time in the future.
func TestCompare_ClockSetBack(t *testing.T) {
	r := reads(in("github"))
	got := after(t, run(5, r, bot(1, "github")), run(2, r))
	same(t, got, want(2, isGone(goneBot(1, 2, "github"))))
}

// The order things come in changes nothing, and neither does comparing twice.
func TestCompare_OrderDoesNotMatter(t *testing.T) {
	w := newWorld(7)
	first, second := w.run(0, w.statuses("used", "partial", "failed")), Run{}
	w.change()
	second = w.run(1, w.statuses("used", "partial", "failed"))
	_, _, set := Compare(nil, first)
	before, _ := set.Encode()
	c1, u1, s1 := Compare(set, second)
	again, _ := set.Encode()
	if !bytes.Equal(before, again) {
		t.Error("comparing changed the set it compared with")
	}
	b1, _ := s1.Encode()
	for range 5 {
		w.shuffle(&first)
		w.shuffle(&second)
		_, _, set := Compare(nil, first)
		c2, u2, s2 := Compare(set, second)
		b2, _ := s2.Encode()
		if !reflect.DeepEqual(c1, c2) || !maps.Equal(u1, u2) || !bytes.Equal(b1, b2) {
			t.Fatal("another order gives another result")
		}
	}
}

// world is a made-up company whose agents change from run to run. It knows the
// truth, and each source shows its own part of it.
type world struct {
	*rand.Rand
	sources []string
	agents  map[int]*truth
	next    int
}

// truth is what each source would say of an agent when it is read.
type truth struct {
	listed map[string]bool
	owner  map[string]string
	tools  map[string]map[string]bool
	held   map[string]int // how well it is held, from 0 to 3
}

func newWorld(seed uint64) *world {
	w := &world{Rand: rand.New(rand.NewPCG(seed, 1)), sources: []string{"endpoint", "github", "okta"}, agents: map[int]*truth{}}
	for range 12 {
		w.add()
	}
	return w
}

func (w *world) pick(list []string) string { return list[w.IntN(len(list))] }

func (w *world) add() {
	w.next++
	a := &truth{listed: map[string]bool{w.pick(w.sources): true}, owner: map[string]string{}, tools: map[string]map[string]bool{}, held: map[string]int{}}
	for _, s := range w.sources {
		a.tools[s] = map[string]bool{}
	}
	w.agents[w.next] = a
	for range 6 {
		w.touch(a)
	}
}

// touch changes one thing of an agent.
func (w *world) touch(a *truth) {
	s := w.pick(w.sources)
	switch w.IntN(5) {
	case 0:
		if a.listed[s] = !a.listed[s]; !a.listed[s] {
			a.owner[s], a.tools[s], a.held[s] = "", map[string]bool{}, 0
		}
	case 1:
		if a.listed[s] {
			a.owner[s] = w.pick([]string{"", "dana@corp.test", "kim@corp.test", "lee@corp.test"})
		}
	case 2:
		if a.listed[s] {
			a.held[s] = w.IntN(4)
		}
	default:
		if a.listed[s] {
			tool := w.pick([]string{"mail", "search", "shell", "files"})
			a.tools[s][tool] = !a.tools[s][tool]
		}
	}
}

// rate gives an agent its band and its stage, as far as a run can work them out. One name
// more, and nobody known to own it, can only raise the band. What holds it is the stage,
// and lowers the band.
func (a *Agent) rate(held int) {
	points := len(a.Touches)
	if a.Owner == "" {
		points++
	}
	if held > 1 {
		points--
	}
	a.Base = []string{"low", "medium", "high"}[min(max(points-1, 0), 2)]
	a.Band, a.Stage = a.Base, stages[1+held]
}

func (w *world) change() {
	for range 6 {
		switch n := w.IntN(10); {
		case n == 0:
			w.add()
		case n == 1:
			delete(w.agents, 1+w.IntN(w.next))
		default:
			if a := w.agents[1+w.IntN(w.next)]; a != nil {
				w.touch(a)
			}
		}
	}
}

func (w *world) statuses(from ...string) map[string]string {
	out := map[string]string{}
	for _, s := range w.sources {
		out[s] = w.pick(from)
	}
	return out
}

// run is what a run sees when its sources end in these statuses. A source that is
// partly read leaves out things by chance.
func (w *world) run(n int, status map[string]string) Run {
	r := run(n, nil)
	sees := func(s string) bool { return status[s] == "used" || status[s] == "partial" && w.IntN(3) > 0 }
	for _, s := range w.sources {
		x := in(s).as(status[s])
		if status[s] == "partial" {
			x.Way = Flaky
		}
		r.Reads = append(r.Reads, x)
	}
	for k := range w.next + 1 {
		t := w.agents[k]
		if t == nil {
			continue
		}
		a, held := Agent{ID: id(k), Name: "Bot", Type: "code_agent"}, 0
		tools, owners := map[string][]string{}, map[string][]string{}
		for _, s := range w.sources {
			if !t.listed[s] || !sees(s) {
				continue
			}
			way := Full
			if status[s] == "partial" {
				way = Flaky
			}
			a.Seen = append(a.Seen, Sighting{Source: s, Places: []Place{acct}, Way: way})
			if o := t.owner[s]; o != "" && sees(s) { // the last source that names one decides
				a.Owner = o
				owners[o] = append(owners[o], s)
			}
			if sees(s) {
				held = max(held, t.held[s])
			}
			for tool, has := range t.tools[s] {
				if has && sees(s) {
					tools[tool] = append(tools[tool], s)
				}
			}
		}
		if len(a.Seen) == 0 {
			continue
		}
		a.OwnerFrom = owners[a.Owner]
		for tool, from := range tools {
			a.Touches = append(a.Touches, Touch{Kind: "tool", Value: tool, From: from})
		}
		a.rate(held)
		r.Agents = append(r.Agents, a)
	}
	return r
}

func (w *world) shuffle(r *Run) {
	w.Shuffle(len(r.Reads), reflect.Swapper(r.Reads))
	w.Shuffle(len(r.Agents), reflect.Swapper(r.Agents))
	for _, a := range r.Agents {
		w.Shuffle(len(a.Seen), reflect.Swapper(a.Seen))
		w.Shuffle(len(a.Touches), reflect.Swapper(a.Touches))
		w.Shuffle(len(a.OwnerFrom), reflect.Swapper(a.OwnerFrom))
	}
}

// facts is what a reader of the reports knows of an agent.
type facts struct {
	owner, band, stage string
	platforms          []string
	tools              []string
}

func factsOf(a Agent) facts {
	f := facts{owner: a.Owner, band: a.Band, stage: a.Stage}
	for _, s := range a.Seen {
		f.platforms = append(f.platforms, s.Source)
	}
	for _, t := range a.Touches {
		f.tools = append(f.tools, t.Value)
	}
	slices.Sort(f.platforms)
	slices.Sort(f.tools)
	return f
}

// Somebody who reads only what changed knows the truth whenever everything could
// be read, however many runs in between failed. So nothing is lost and nothing is
// made up.
func TestCompare_ReadingOnlyTheChanges(t *testing.T) {
	for seed := range uint64(150) {
		w := newWorld(seed)
		all := map[string]string{"endpoint": "used", "github": "used", "okta": "used"}
		first := w.run(0, all)
		_, _, set := Compare(nil, first)
		known := map[string]facts{}
		for _, a := range first.Agents {
			known[a.ID] = factsOf(a)
		}
		for n := 1; n < 25; n++ {
			w.change()
			status := w.statuses("used", "used", "failed", "skipped")
			if n%4 == 0 {
				status = all
			}
			now := w.run(n, status)
			var c *schema.Changes
			c, _, set = Compare(set, now)
			byID := map[string]Agent{}
			for _, a := range now.Agents {
				byID[a.ID] = a
			}
			for _, id := range c.New {
				if _, there := known[id]; there {
					t.Fatalf("seed %d, run %d: %s is called new, and was known", seed, n, id)
				}
				known[id] = factsOf(byID[id])
			}
			for _, g := range c.Gone {
				if _, there := known[g.ID]; !there {
					t.Fatalf("seed %d, run %d: %s is called gone, and was not known", seed, n, g.ID)
				}
				delete(known, g.ID)
			}
			for _, a := range c.Changed {
				k := known[a.ID]
				for _, f := range a.Facts {
					apply(t, &k, f)
				}
				known[a.ID] = k
			}
			if n%4 != 0 {
				continue
			}
			if len(c.NotChecked) != 0 {
				t.Fatalf("seed %d, run %d: everything was read, and this was not checked: %v", seed, n, c.NotChecked)
			}
			truth := map[string]facts{}
			for _, a := range now.Agents {
				truth[a.ID] = factsOf(a)
			}
			if !reflect.DeepEqual(known, truth) {
				for id := range truth {
					if !reflect.DeepEqual(known[id], truth[id]) {
						t.Errorf("%s: known %+v, true %+v", id, known[id], truth[id])
					}
				}
				t.Fatalf("seed %d, run %d: known %d agents, true %d", seed, n, len(known), len(truth))
			}
		}
	}
}

// The form of a server's name says nothing. With the names as one source or the others
// write them, a run says the same as with one form for all.
func TestCompare_FormsOfServers(t *testing.T) {
	const own = "okta" // the source that writes them in its own way
	named := func(r Run, form func(name string, from []string) string) Run {
		r.Agents = slices.Clone(r.Agents)
		for i := range r.Agents {
			a := &r.Agents[i]
			a.Touches = slices.Clone(a.Touches)
			for j, f := range a.Touches {
				a.Touches[j].Kind, a.Touches[j].Value = "mcp_server", form(f.Value, f.From)
			}
		}
		return r
	}
	one := func(name string, _ []string) string { return "my-" + name }
	each := func(name string, from []string) string {
		if len(from) == 1 && from[0] == own {
			return "my_" + name
		}
		return "my-" + name
	}
	told := 0
	for seed := range uint64(150) {
		w := newWorld(seed)
		var set, inForms *Set
		for n := range 25 {
			now := w.run(n, w.statuses("used", "used", "partial", "failed"))
			var want, got *schema.Changes
			want, _, set = Compare(set, named(now, one))
			got, _, inForms = Compare(inForms, named(now, each))
			for i := range got.Changed {
				for j := range got.Changed[i].Facts {
					f := &got.Changed[i].Facts[j]
					for _, list := range [][]string{f.Added, f.Removed} {
						for k, name := range list {
							list[k] = strings.ReplaceAll(name, "_", "-")
							told++
						}
						slices.Sort(list)
					}
				}
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("seed %d, run %d:\n got %+v\nwant %+v", seed, n, got, want)
			}
			w.change()
		}
	}
	if told < 1000 {
		t.Errorf("only %d names were told", told)
	}
}

func apply(t *testing.T, k *facts, f schema.ChangedFact) {
	t.Helper()
	list := func(has []string) []string {
		for _, v := range f.Added {
			if slices.Contains(has, v) {
				t.Fatalf("%s %s is called added, and was known", f.Fact, v)
			}
			has = append(slices.Clone(has), v)
		}
		has = slices.DeleteFunc(slices.Clone(has), func(v string) bool { return slices.Contains(f.Removed, v) })
		slices.Sort(has)
		return slices.Clip(append([]string(nil), has...))
	}
	switch f.Fact {
	case "owner":
		if k.owner != f.Was {
			t.Fatalf("the owner is said to have been %q, and %q was known", f.Was, k.owner)
		}
		k.owner = f.Now
	case "band":
		if k.band != f.Was {
			t.Fatalf("the band is said to have been %q, and %q was known", f.Was, k.band)
		}
		k.band = f.Now
	case "stage":
		if k.stage != f.Was {
			t.Fatalf("the stage is said to have been %q, and %q was known", f.Was, k.stage)
		}
		k.stage = f.Now
	case "platform":
		k.platforms = list(k.platforms)
	case "tool":
		k.tools = list(k.tools)
	}
}

// With sources that are only partly read, some changes cannot be told. What is said
// is true all the same: nothing is called gone or removed while a source still has it
// that showed it when it was last read in full, or since.
func TestCompare_WhatIsSaidIsTrue(t *testing.T) {
	said := 0
	for seed := range uint64(150) {
		w := newWorld(seed)
		var set *Set
		seen := map[string]bool{}
		shown := map[[3]string]bool{} // by agent, what it is, and the source
		for n := range 25 {
			if n > 0 {
				w.change()
			}
			now := w.run(n, w.statuses("used", "partial", "partial", "failed"))
			has := func(id, what, source string) bool {
				var k int
				fmt.Sscanf(id, "dsc_%x", &k)
				a := w.agents[k]
				return shown[[3]string{id, what, source}] && a != nil && (what == "" && a.listed[source] || a.tools[source][what])
			}
			there := func(id, what string) bool {
				return slices.ContainsFunc(w.sources, func(s string) bool { return has(id, what, s) })
			}
			var c *schema.Changes
			var unseen map[string]Unseen
			c, unseen, set = Compare(set, now)
			for _, a := range now.Agents {
				if why, ok := unseen[a.ID]; ok == seen[a.ID] || slices.Contains(c.New, a.ID) != (why == New) {
					t.Fatalf("seed %d, run %d: %s was seen before: %v, and counts as %q", seed, n, a.ID, seen[a.ID], why)
				}
				seen[a.ID] = true
			}
			for _, g := range c.Gone {
				delete(seen, g.ID) // it is new when it comes back
				if there(g.ID, "") {
					t.Fatalf("seed %d, run %d: %s is called gone, and is there", seed, n, g.ID)
				}
			}
			for _, a := range c.Changed {
				for _, f := range a.Facts {
					said++
					for _, v := range f.Removed {
						if f.Fact == "tool" && there(a.ID, v) || f.Fact == "platform" && has(a.ID, "", v) {
							t.Fatalf("seed %d, run %d: %s of %s is called removed, and is there", seed, n, v, a.ID)
						}
					}
				}
			}
			for key := range shown {
				if slices.ContainsFunc(now.Reads, func(r Read) bool { return r.Source == key[2] && r.Status == "used" }) {
					delete(shown, key)
				}
			}
			for _, a := range now.Agents {
				for _, s := range a.Seen {
					shown[[3]string{a.ID, "", s.Source}] = true
				}
				for _, touch := range a.Touches {
					for _, s := range touch.From {
						shown[[3]string{a.ID, touch.Value, s}] = true
					}
				}
			}
		}
	}
	if said < 500 {
		t.Errorf("only %d changes were told, so this tried little", said)
	}
}

// lone is a company with one agent, so that what is said is about that one. Its sources
// are read in every way there is, connected late, and by more than one version.
type lone struct {
	*world
	whole     bool           // every run reads every source in full, a day after the last one
	from      map[string]int // the first run that knows of a source
	how       map[string]int // how each source was last read
	version   int
	tool      int
	at        time.Time
	set       *Set
	was, next *agent // what is known of the agent before the last run, and after it
	now       *Agent
	// part are the sources that name all that the agent reaches but for one tool, which
	// is unnamed, and say so.
	part    map[string]bool
	unnamed map[string]string
	// silent are the tools that no source names since a run that counted the agent, or that
	// could compare nothing. nextSilent is the ones for the run after it.
	silent, nextSilent map[string]bool
	// settles are the sources that were read in full now, and name all that they know of.
	settles   map[string]bool
	readUntil map[string]bool // the sources that a run before the last one had read there
	// word is when a source last showed something of the agent, by the source and the
	// tool, or no tool for the agent itself. It stands until a read that would show it
	// does not.
	word map[[2]string]time.Time
}

func newLone(seed uint64) *lone {
	l := &lone{world: newWorld(seed), from: map[string]int{}, how: map[string]int{}, word: map[[2]string]time.Time{}, at: day(0),
		part: map[string]bool{}, unnamed: map[string]string{}, nextSilent: map[string]bool{}}
	for k := range l.agents {
		if k != 1 {
			delete(l.agents, k)
		}
	}
	for _, s := range l.sources {
		l.from[s] = l.IntN(8) - 3
		l.unnamed[s] = l.pick([]string{"mail", "search", "shell", "files"})
	}
	l.from[l.pick(l.sources)] = 0
	return l
}

// run makes a run some time after the last one and compares it.
func (l *lone) run(n int) *schema.Changes {
	if l.whole {
		l.at = l.at.AddDate(0, 0, 1)
	} else {
		l.at = l.at.AddDate(0, 0, 1+l.IntN(3)*l.IntN(30))
		if l.IntN(15) == 0 {
			l.version++
		}
		if l.IntN(15) == 0 {
			l.tool++
		}
	}
	r := run(0, nil)
	r.At, r.Rules = l.at, fmt.Sprint("1.0.", l.version)
	a, held := Agent{ID: id(1), Name: "Bot", Type: "code_agent"}, 0
	l.settles = map[string]bool{}
	tools, owners := map[string][]string{}, map[string][]string{}
	truth := l.agents[1]
	for _, s := range l.sources {
		if n < l.from[s] && !l.whole {
			continue
		}
		read, hides := in(s), ""
		switch {
		case l.whole:
			l.how[s] = 12
		case l.IntN(2) == 0:
			l.how[s] = l.IntN(12)
		}
		switch l.how[s] {
		case 0:
			read = read.as("failed")
		case 1:
			read = read.as("skipped")
		case 2:
			read = in(s, other)
		case 3:
			read = read.partly(Flaky)
		case 4: // the same is hidden each time
			read, hides = read.partly("aaaaaaaaaaaa"), "mail"
		case 5: // it counts as read in full, and passes something over
			read.Way, hides = "bbbbbbbbbbbb", "search"
		case 6:
			read.Way, hides = "cccccccccccc", "files"
		}
		if s == "github" {
			read.Tool = fmt.Sprint(l.tool)
		}
		r.Reads = append(r.Reads, read)
		if l.IntN(8) == 0 {
			l.part[s] = !l.part[s]
		}
		names := func(tool string) bool { return tool != hides && !(l.part[s] && tool == l.unnamed[s]) }
		there := len(read.Places) > 0 && read.Places[0] == acct
		gone := truth == nil || !truth.listed[s]
		l.settles[s] = there && read.Status == "used" && read.Way == Full && (gone || !l.part[s])
		for w := range l.word {
			if w[0] == s && there && read.Status == "used" && read.Way != Flaky && (gone || w[1] == "" || w[1] != hides && !l.part[s]) {
				delete(l.word, w)
			}
		}
		sees := func() bool { return read.Way != Flaky || l.IntN(3) > 0 }
		if gone || !there || !sees() {
			continue
		}
		l.word[[2]string{s, ""}] = l.at
		a.Seen = append(a.Seen, Sighting{Source: s, Places: []Place{acct}, Way: read.Way, More: l.part[s]})
		if o := truth.owner[s]; o != "" && sees() {
			a.Owner = o
			owners[o] = append(owners[o], s)
		}
		if hides != "search" && sees() {
			held = max(held, truth.held[s])
		}
		for _, tool := range slices.Sorted(maps.Keys(truth.tools[s])) {
			if truth.tools[s][tool] && names(tool) && sees() {
				tools[tool] = append(tools[tool], s)
				l.word[[2]string{s, tool}] = l.at
			}
		}
	}
	a.OwnerFrom = owners[a.Owner]
	for tool, from := range tools {
		a.Touches = append(a.Touches, Touch{Kind: "tool", Value: tool, From: from})
	}
	a.rate(held)
	l.was, l.now, l.readUntil = nil, nil, map[string]bool{}
	if l.set != nil {
		for _, known := range l.set.file.Agents {
			l.was = known
		}
		for _, r := range l.set.file.Reads {
			l.readUntil[r.Source] = l.readUntil[r.Source] || holds(r.Places, []Place{acct})
		}
	}
	if len(a.Seen) > 0 {
		r.Agents, l.now = []Agent{a}, &a
	}
	var c *schema.Changes
	c, _, l.set = Compare(l.set, r)
	l.next = nil
	for _, kept := range l.set.file.Agents {
		l.next = kept
	}
	l.silent = maps.Clone(l.nextSilent)
	if l.was != nil && l.now != nil {
		said := c.OtherVersion || slices.ContainsFunc(c.NotChecked, func(x schema.NotCompared) bool { return x.Changes > 0 })
		for _, f := range l.was.Touches {
			l.nextSilent[f.Value] = tools[f.Value] == nil && (l.nextSilent[f.Value] || said)
		}
	}
	return c
}

// stands is the sources that showed something of the agent, and have not been seen
// without it since.
func (l *lone) stands(tool string, sources ...string) []string {
	var out []string
	for _, s := range sources {
		if last, ok := l.word[[2]string{s, tool}]; ok && l.at.Sub(last) < Keep {
			out = append(out, s)
		}
	}
	return out
}

// countedBefore reports whether the agent was counted when a tool was not named any more,
// and not every source that had named it has settled now that it is not there. That is
// said once, and not in every run after it.
func (l *lone) countedBefore(tool string) bool {
	return l.silent[tool] && slices.ContainsFunc(l.was.Touches, func(f fact) bool {
		return f.Value == tool && slices.ContainsFunc(f.From, func(s string) bool { return !l.settles[s] })
	})
}

// When every source is read in full, a name that a source leaves out is all that can be
// left open. What a run must say is plain then, to the last word.
func TestCompare_OnlyNamesAreLeftOpen(t *testing.T) {
	told := map[string]int{}
	for seed := range uint64(400) {
		l := newLone(seed)
		l.whole = true
		var was *Agent
		word := map[[2]string]bool{} // the tools that a source gave the agent, and may still
		has := func(tool string) bool {
			return slices.ContainsFunc(l.sources, func(s string) bool { return word[[2]string{s, tool}] })
		}
		for n := range 40 {
			if l.agents[1] != nil && l.IntN(2) == 0 {
				l.touch(l.agents[1])
			}
			c := l.run(n)
			now := l.now
			from := map[string][]string{} // by tool, the sources that name it
			if now != nil {
				for _, f := range now.Touches {
					from[f.Value] = f.From
				}
			}
			seen := func(a *Agent, source string) (listed, more bool) {
				for _, s := range a.Seen {
					if s.Source == source {
						return true, s.More
					}
				}
				return false, false
			}
			exp := &schema.Changes{Status: c.Status, Since: c.Since}
			var facts []schema.ChangedFact
			add := func(name string, f schema.ChangedFact) {
				if f.Fact = name; f.Was != f.Now || len(f.Added)+len(f.Removed) > 0 {
					facts = append(facts, f)
				}
			}
			left, came, went := false, false, false
			var platforms, tools schema.ChangedFact
			for _, tool := range []string{"files", "mail", "search", "shell"} {
				had, named := has(tool), was != nil && slices.ContainsFunc(was.Touches, func(f Touch) bool { return f.Value == tool })
				for _, s := range l.sources {
					more := false
					if now != nil {
						_, more = seen(now, s)
					}
					if slices.Contains(from[tool], s) {
						word[[2]string{s, tool}] = true
					} else if !more {
						delete(word, [2]string{s, tool})
					}
				}
				if was == nil || now == nil {
					continue
				}
				switch there := from[tool] != nil; {
				case there && !had:
					if slices.ContainsFunc(from[tool], func(s string) bool {
						_, before := seen(was, s)
						_, more := seen(now, s)
						return !before || more
					}) {
						tools.Added = append(tools.Added, tool)
					} else {
						left, came = true, true
					}
				case there && !named:
					came = true
				case !there && had && !has(tool):
					tools.Removed = append(tools.Removed, tool)
				case !there && named:
					left, went = true, true
				}
			}
			switch {
			case was == nil && now != nil && n > 0:
				exp.New = []string{id(1)}
			case was != nil && now == nil:
				exp.Gone = c.Gone
				if len(c.Gone) != 1 {
					t.Fatalf("seed %d, run %d: it is not there, and not called gone: %+v", seed, n, c)
				}
			case was != nil && now != nil:
				if was.Owner != now.Owner {
					add("owner", schema.ChangedFact{Was: was.Owner, Now: now.Owner})
				}
				if rose := slices.Index(bands, now.Band) > slices.Index(bands, was.Band); was.Band != now.Band && (rose && came || !rose && went) {
					left = true
				} else {
					add("band", schema.ChangedFact{Was: was.Band, Now: now.Band})
				}
				add("stage", schema.ChangedFact{Was: was.Stage, Now: now.Stage})
				for _, s := range l.sources {
					before, _ := seen(was, s)
					switch after, _ := seen(now, s); {
					case after && !before:
						platforms.Added = append(platforms.Added, s)
					case before && !after:
						platforms.Removed = append(platforms.Removed, s)
					}
				}
				add("platform", platforms)
				add("tool", tools)
				if len(facts) > 0 {
					exp.Changed = []schema.ChangedAgent{{ID: id(1), Facts: facts}}
				}
			}
			if left {
				exp.NotChecked = []schema.NotCompared{{Source: "", Why: schema.WhyNotNamed, Changes: 1}}
				if len(c.NotChecked) == 1 {
					exp.NotChecked[0].Source = c.NotChecked[0].Source
				}
			}
			if n > 0 && !reflect.DeepEqual(c, exp) {
				t.Fatalf("seed %d, run %d: before %+v\nnow %+v\n got %+v\nwant %+v", seed, n, was, now, c, exp)
			}
			for _, f := range facts {
				told[f.Fact]++
			}
			if left {
				told["left open"]++
			}
			was = now
		}
	}
	for _, name := range []string{"owner", "band", "stage", "platform", "tool", "left open"} {
		if told[name] < 200 {
			t.Errorf("%s: %d times, so this tried little", name, told[name])
		}
	}
}

// Whatever is another in a run than what was known is told, or the agent is counted as
// not checked. Nothing goes without a word, not even out of what is kept. And nothing is
// called removed or gone while the word of a source stands.
func TestCompare_NothingIsDropped(t *testing.T) {
	told, counted := 0, 0
	for seed := range uint64(400) {
		l := newLone(seed)
		for n := range 40 {
			if n > 0 && l.IntN(3) == 0 && l.agents[1] != nil {
				l.touch(l.agents[1])
			}
			c := l.run(n)
			open, unseen := 0, 0
			for _, x := range c.NotChecked {
				open, unseen = open+x.Changes, unseen+x.Agents
			}
			said := map[string]schema.ChangedFact{}
			for _, a := range c.Changed {
				for _, f := range a.Facts {
					said[f.Fact] = f
				}
			}
			for _, tool := range said["tool"].Removed {
				if from := l.stands(tool, l.sources...); len(from) > 0 {
					t.Fatalf("seed %d, run %d: %s is called removed, and %v showed it: %+v", seed, n, tool, from, c)
				}
			}
			for _, source := range said["platform"].Removed {
				if len(l.stands("", source)) > 0 {
					t.Fatalf("seed %d, run %d: %s is called removed, and it listed the agent: %+v", seed, n, source, c)
				}
			}
			if from := l.stands("", l.sources...); len(c.Gone) > 0 && len(from) > 0 {
				t.Fatalf("seed %d, run %d: it is called gone, and %v listed it: %+v", seed, n, from, c)
			}
			if l.was != nil && l.now == nil && len(c.Gone)+unseen == 0 {
				t.Fatalf("seed %d, run %d: it is not in the run, and nothing is said of it: %+v", seed, n, c)
			}
			if l.was == nil || l.now == nil || c.OtherVersion {
				continue
			}
			told, counted = told+len(said), counted+open
			check := func(what, was, now string, known bool) {
				if was != now && !known && open == 0 {
					t.Fatalf("seed %d, run %d: the %s was %q and is %q, and nothing is said of it: %+v", seed, n, what, was, now, c)
				}
			}
			owner := ""
			if l.was.Owner != nil {
				owner = l.was.Owner.Value
			}
			check("owner", owner, l.now.Owner, said["owner"].Fact != "")
			check("band", l.was.Band, l.now.Band, said["band"].Fact != "")
			check("stage", l.was.Stage, l.now.Stage, said["stage"].Fact != "")
			lists := func(what string, was, now []string) {
				for _, v := range was {
					if !slices.Contains(now, v) && !(what == "tool" && l.countedBefore(v)) {
						check(what, v, "", slices.Contains(said[what].Removed, v))
					}
				}
				for _, v := range now {
					if !slices.Contains(was, v) {
						check(what, "", v, slices.Contains(said[what].Added, v))
					}
				}
			}
			var was, now, kept []string
			for _, f := range l.was.Touches {
				was = append(was, f.Value)
			}
			for _, x := range l.now.Touches {
				now = append(now, x.Value)
			}
			for _, f := range l.next.Touches {
				kept = append(kept, f.Value)
			}
			lists("tool", was, now)
			for _, v := range was {
				if !slices.Contains(kept, v) && !l.countedBefore(v) {
					check("tool", v, "", slices.Contains(said["tool"].Removed, v))
				}
			}
			was, now = sourcesOf(live(l.was.Seen)), nil
			for _, s := range l.now.Seen { // one that no run had read is no news
				if l.readUntil[s.Source] || slices.Contains(was, s.Source) {
					now = append(now, s.Source)
				}
			}
			lists("platform", was, now)
		}
	}
	if told < 1000 || counted < 1000 {
		t.Errorf("%d facts were told and %d agents counted, so this tried little", told, counted)
	}
}

// In a company where nothing changes nothing is changed or gone, however its sources are
// read.
func TestCompare_NothingIsMadeUp(t *testing.T) {
	counted := 0
	for seed := range uint64(400) {
		l := newLone(seed)
		for n := range 40 {
			c := l.run(n)
			if len(c.Changed)+len(c.Gone) > 0 {
				t.Fatalf("seed %d, run %d: nothing changed, and it says %+v", seed, n, c)
			}
			for _, x := range c.NotChecked {
				counted += x.Changes
			}
		}
	}
	if counted < 1000 {
		t.Errorf("only %d agents were counted, so this tried little", counted)
	}
}
