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
	// What the source says of a known agent the first time is no change of it.
	is := bot(1).at("github", acct, orgA).at("endpoint", acct).owned("dana@corp.test", "endpoint").tool("shell", "endpoint").band("high").stage("observed")
	same(t, after(t, run(0, r0, a), run(1, append(r0, in("endpoint")), is)), want(0))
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
		"more than the report lists": {r, plain.tool("mail", "github"), r, func() Agent { a := plain.tool("shell", "github"); a.Cut = true; return a }(), nil},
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
	// A source that is read for the first time in between moved it: no change of the agent.
	more := run(1, reads(in("github"), in("endpoint").as("failed"), in("okta")), bot(1, "github", "okta").band("high"))
	same(t, after(t, run(0, reads(in("github"), in("endpoint")), plain), more, run(2, reads(in("github"), in("endpoint"), in("okta")), bot(1, "github", "endpoint", "okta").band("high"))), want(1, old))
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
	same(t, after(t, run(0, r, was, bot(2, "github")), first, both), want(1, old))
	same(t, after(t, run(0, r, was, bot(2, "github")), first, both, upgraded(run(3, r, is.tool("shell", "github"), bot(2, "github").tool("Shell", "github")))),
		want(2, changed(id(1), added("tool", "shell"))))
	same(t, after(t, run(0, r, was, bot(2, "github")), first, upgraded(run(2, r, is, bot(3, "github"), bot(4, "github", "endpoint")))),
		want(1, old, isNew(id(4)), open("github", schema.WhyOtherVersion, 1, 0), firstFound("github", 1)))

	// So is every organization.
	org := func(o ...Place) []Read { return reads(in("github", append(o, acct)...)) }
	one, two, three, four := bot(1).at("github", acct, orgA), bot(2).at("github", acct, orgB), bot(3).at("github", acct, orgB), bot(4).at("github", acct, orgB)
	runs = []Run{run(0, org(orgA, orgB), one, two, three), upgraded(run(1, org(orgA), one)), upgraded(run(2, org(orgB), two, four))}
	other := open("github", schema.WhyOtherPlace, 1, 0)
	same(t, after(t, runs[:2]...), want(0, version, open("github", schema.WhyOtherPlace, 2, 0)))
	same(t, after(t, runs...), want(1, old, other, open("github", schema.WhyOtherVersion, 1, 0), firstFound("github", 1)))
	same(t, after(t, append(runs, upgraded(run(3, org(orgB), two, four)))...), want(2, other, isGone(goneBot(3, 0, "github"))))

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
		want(0, isNew(id(4)), isGone(goneBot(5, 0, "okta")), open("code", schema.WhyOtherVersion, 1, 0), firstFound("code", 1)))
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

	// So does one of the sources that saw an agent. The others decide from then on.
	both := bot(1, "endpoint", "github")
	seen := []Run{run(0, r, both), run(60, noHub, bot(1, "endpoint")), run(95, noHub, bot(1, "endpoint"))}
	same(t, after(t, seen...), want(60, open("github", schema.WhyNotRead, 0, 1)))
	same(t, after(t, append(seen, run(96, noHub, bot(1, "endpoint")))...), want(95))
	same(t, after(t, append(seen, run(96, noHub))...), want(95, isGone(goneBot(1, 95, "endpoint"))))
	unread := reads(in("endpoint").as("failed"))
	same(t, after(t, run(0, r, both), run(60, noHub, bot(1, "endpoint")), run(95, unread), run(96, noHub)),
		want(95, isGone(goneBot(1, 60, "endpoint")), func(c *schema.Changes) { c.Oldest = stamp(60) }))

	// A tool that a source could not confirm for 90 days goes the same way.
	gap := Way("aaaaaaaaaaaa")
	partly := func(n int) Run { return run(n, reads(in("github").partly(gap)), a.way(gap)) }
	same(t, after(t, run(0, r, a.tool("mail", "github")), partly(50), partly(95)), want(50, open("github", schema.WhyPartial, 0, 1)))
	same(t, after(t, run(0, r, a.tool("mail", "github")), partly(50), partly(95), partly(96)), want(95))
	// And so does the band from before the source got worse.
	worse := func(n int) Run { return run(n, reads(in("github").partly(gap)), a.way(gap).band("high")) }
	same(t, after(t, run(0, r, a), worse(50), worse(95)), want(50, open("github", schema.WhyPartial, 0, 1)))
	same(t, after(t, run(0, r, a), worse(50), worse(95), worse(96)), want(95))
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
	a := &truth{listed: map[string]bool{w.pick(w.sources): true}, owner: map[string]string{}, tools: map[string]map[string]bool{}}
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
	switch w.IntN(4) {
	case 0:
		if a.listed[s] = !a.listed[s]; !a.listed[s] {
			a.owner[s], a.tools[s] = "", map[string]bool{}
		}
	case 1:
		if a.listed[s] {
			a.owner[s] = w.pick([]string{"", "dana@corp.test", "kim@corp.test", "lee@corp.test"})
		}
	default:
		if a.listed[s] {
			tool := w.pick([]string{"mail", "search", "shell", "files"})
			a.tools[s][tool] = !a.tools[s][tool]
		}
	}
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
		a := Agent{ID: id(k), Name: "Bot", Type: "code_agent"}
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
		a.Base = []string{"low", "medium", "high"}[min(len(tools), 2)]
		a.Band, a.Stage = a.Base, "unconstrained"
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
	owner, band string
	platforms   []string
	tools       []string
}

func factsOf(a Agent) facts {
	f := facts{owner: a.Owner, band: a.Band}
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
	case "platform":
		k.platforms = list(k.platforms)
	case "tool":
		k.tools = list(k.tools)
	}
}

// With sources that are only partly read, some changes cannot be told. What is said
// is true all the same: nothing is called gone or removed while a source that ever
// showed it still has it.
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
