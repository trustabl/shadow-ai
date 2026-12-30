package compare

import (
	"bytes"
	"encoding/json"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// full is a set with a value in every field.
func full(t *testing.T) *Set {
	t.Helper()
	r := reads(in("github", acct, orgA).partly("aaaaaaaaaaaa"), in("traces", UnknownAccount), in("endpoint", acct, Every("home")))
	r[0].Tool = "0.1.13"
	a := bot(1, "endpoint", "traces").inUse("traces").at("github", acct, orgA).also("okta").owned("dana@corp.test", "endpoint").tool("mail", "github")
	a.Aliases, a.Repo, a.Devices, a.Cut = []string{id(9)}, "github.com/acme/agents", []string{"lp-0142"}, false
	b := bot(2).at("github", acct, orgA).tool("shell", "github")
	b.Cut = true
	_, _, set := Compare(nil, run(0, r, a, b))
	later := reads(in("github", acct, orgA).partly(Flaky), in("endpoint").as("failed"), in("slack"))
	_, _, set = Compare(set, run(1, later, bot(1, "slack").at("github", acct, orgA).way(Flaky, "github").owned("lee@corp.test", "slack")))
	for i := range set.file.Agents[0].Seen {
		if s := &set.file.Agents[0].Seen[i]; s.Source == "traces" {
			s.Lapsed = true // that takes 90 days
		}
	}
	return set
}

func encoded(t *testing.T, s *Set) []byte {
	t.Helper()
	data, err := s.Encode()
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestSet_ReadsBack(t *testing.T) {
	data := encoded(t, full(t))
	for _, field := range []string{"aliases", "repo", "devices", "band", "base", "stage", "owner", "seen", "also", "touches", "kept", "cut", "instead", "basis", "latest", "use", "lapsed", "apart", "way", "full", "tools"} {
		if !bytes.Contains(data, []byte(`"`+field+`"`)) {
			t.Errorf("the set of this test has no %s", field)
		}
	}
	back, err := Decode(data)
	if err != nil {
		t.Fatal(err)
	}
	if again := encoded(t, back); !bytes.Equal(again, data) {
		t.Errorf("read back and written again:\n got %s\nwant %s", again, data)
	}
	if !back.At().Equal(day(1)) {
		t.Errorf("at = %s", back.At())
	}
	// A run with nothing in it is kept too: the next one can say what is new.
	_, _, empty := Compare(nil, run(0, reads(in("github"))))
	if _, err := Decode(encoded(t, empty)); err != nil {
		t.Error(err)
	}
}

// A file that is damaged, or changed by hand, is refused whole. The error never
// holds what is in it.
func TestDecode_Refuses(t *testing.T) {
	good := encoded(t, full(t))
	const plant = "zebra\\u0007stripe"
	edit := func(f func(doc map[string]any)) string {
		var doc map[string]any
		if err := json.Unmarshal(good, &doc); err != nil {
			t.Fatal(err)
		}
		f(doc)
		out, err := json.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		return string(out)
	}
	agent := func(doc map[string]any, i int) map[string]any { return doc["agents"].([]any)[i].(map[string]any) }
	first := func(v any) map[string]any { return v.([]any)[0].(map[string]any) }
	set := func(name string, v any, at ...func(doc map[string]any) map[string]any) string {
		return edit(func(doc map[string]any) {
			if len(at) > 0 {
				doc = at[0](doc)
			}
			doc[name] = v
		})
	}
	one := func(doc map[string]any) map[string]any { return agent(doc, 0) }
	seen := func(doc map[string]any) map[string]any { return first(one(doc)["seen"]) }
	touch := func(doc map[string]any) map[string]any { return first(one(doc)["touches"]) }
	read := func(doc map[string]any) map[string]any { return first(doc["reads"]) }
	zebra := "zebra\astripe"
	for name, data := range map[string]string{
		"nothing":                 "",
		"no JSON":                 "zebra",
		"a list":                  "[]",
		"cut short":               string(good[:len(good)/2]),
		"more after it":           string(good) + "{}",
		"a newer version":         set("version", 2),
		"no version":              set("version", 0),
		"a field nobody knows":    set("zebra", 1),
		"a time":                  set("at", "2026-12-02T09:00:00+01:00"),
		"no time":                 set("at", ""),
		"what it was made by":     set("rules", zebra),
		"what a source needs":     set("tools", map[string]string{"github": zebra}),
		"whose tool it is":        set("tools", map[string]string{"Zebra Stripe": "0.1.13"}),
		"an agent's id":           set("id", "dsc_zebra", one),
		"an alias":                set("aliases", []string{"zebra"}, one),
		"an id twice":             set("aliases", []string{id(2)}, one),
		"a name":                  set("name", zebra, one),
		"no name":                 set("name", "", one),
		"a type":                  set("type", zebra, one),
		"a repo":                  set("repo", zebra, one),
		"a machine":               set("devices", []string{zebra}, one),
		"a band":                  set("band", "zebra", one),
		"a band without time":     set("base", "zebra", one),
		"a stage":                 set("stage", "zebra", one),
		"no agent":                set("agents", []any{nil}),
		"nobody saw it":           set("seen", []any{}, one),
		"who had a say":           set("also", []any{map[string]any{"source": "okta"}}, one),
		"an owner":                set("owner", map[string]any{"value": "dana@corp.test", "from": []string{"zebra"}}, one),
		"a source":                set("source", "Zebra Stripe", seen),
		"a place":                 set("places", []string{"org:zebra"}, seen),
		"no place":                set("places", []string{}, seen),
		"when it was seen":        set("last", "yesterday", seen),
		"how it was read":         set("way", "zebra", seen),
		"when it was read better": set("basis", "zebra", seen),
		"how it was read last":    set("latest", "zebra", seen),
		"why it is apart":         set("apart", "zebra", seen),
		"who it named instead":    set("instead", []any{map[string]any{"value": zebra, "source": "okta", "why": "partial"}}, one),
		"what named that one":     set("instead", []any{map[string]any{"value": "kim@corp.test", "source": "Zebra Stripe", "why": "partial"}}, one),
		"why that is no news":     set("instead", []any{map[string]any{"value": "kim@corp.test", "source": "okta", "why": "zebra"}}, one),
		"no reason why":           set("instead", []any{map[string]any{"value": "kim@corp.test", "source": "okta", "why": ""}}, one),
		"a kind of touch":         set("kind", "zebra", touch),
		"a touch":                 set("value", zebra, touch),
		"who says it":             set("from", []string{"zebra"}, touch),
		"nobody says it":          set("from", []string{}, touch),
		"who said it once":        set("kept", map[string]string{"zebra": "2026-12-01T09:00:00Z"}, touch),
		"a source read":           set("source", "Zebra Stripe", read),
		"a place read":            set("places", []string{"zebra"}, read),
		"when it was read":        set("full", "zebra", read),
	} {
		t.Run(name, func(t *testing.T) {
			got, err := Decode([]byte(data))
			if err == nil {
				t.Fatalf("it is taken: %+v", got)
			}
			if text := err.Error(); strings.Contains(strings.ToLower(text), "zebra") || strings.Contains(text, plant) {
				t.Errorf("the error holds what is in the file: %s", text)
			}
			if newer := strings.Contains(err.Error(), "newer version"); newer != (name == "a newer version") {
				t.Errorf("error: %v", err)
			}
		})
	}
}

// A file can hold a great many parts that say nothing. It is refused at the first of
// them, and not after all of them took their memory.
func TestDecode_StopsAtTheFirstBadPart(t *testing.T) {
	many := strings.TrimSuffix(strings.Repeat("{},", 50_000), ",")
	head := `{"version":1,"at":"2026-12-01T09:00:00Z","rules":"x",`
	sight := `{"source":"github","places":["account:?"],"last":"2026-12-01T09:00:00Z"}`
	agent := `{"id":"dsc_0000000000000001","name":"Bot","type":"code_agent","seen":[` + sight + `]`
	for name, data := range map[string]string{
		"reads":   head + `"agents":[],"reads":[` + many + `]}`,
		"agents":  head + `"reads":[],"agents":[` + many + `]}`,
		"seen":    head + `"reads":[],"agents":[{"id":"dsc_0000000000000001","name":"Bot","type":"code_agent","seen":[` + many + `]}]}`,
		"also":    head + `"reads":[],"agents":[` + agent + `,"also":[` + many + `]}]}`,
		"touches": head + `"reads":[],"agents":[` + agent + `,"touches":[` + many + `]}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			_, err := Decode([]byte(data))
			runtime.ReadMemStats(&after)
			if err == nil {
				t.Fatal("it is taken")
			}
			if took := after.TotalAlloc - before.TotalAlloc; took > 10*uint64(len(data)) {
				t.Errorf("it took %d bytes to refuse %d", took, len(data))
			}
		})
	}
	if _, err := Decode([]byte(head + `"reads":[],"agents":[` + agent + `}]}`)); err != nil {
		t.Errorf("one with every part right: %v", err)
	}
}

// A place says what kind it is and nothing else, and no two are taken for one.
func TestPlaceOf(t *testing.T) {
	a := PlaceOf("org", "github.com", "acme")
	if !strings.HasPrefix(string(a), "org:") || strings.Contains(string(a), "acme") || len(a) != len("org:")+12 {
		t.Errorf("place = %q", a)
	}
	seen := []Place{a}
	for _, p := range []Place{PlaceOf("org", "github.comacme"), PlaceOf("org", "github.com", "acm", "e"), PlaceOf("org", "github.com", "Acme"), PlaceOf("org"), PlaceOf("org", ""), PlaceOf("repo", "github.com", "acme")} {
		if slices.Contains(seen, p) {
			t.Errorf("%s stands for two places", p)
		}
		seen = append(seen, p)
	}
	if PlaceOf("org", "github.com", "acme") != a {
		t.Error("the same place twice gives two")
	}
}

func TestWayOf(t *testing.T) {
	if WayOf() != Full {
		t.Error("with nothing left out it was read in full")
	}
	a := WayOf("no-licence", "too-large")
	if a == Full || a == Flaky || a != WayOf("too-large", "no-licence", "too-large") || a == WayOf("too-large") {
		t.Errorf("way = %q", a)
	}
}
