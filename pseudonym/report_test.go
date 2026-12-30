package pseudonym

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/schema"
)

var testNow = time.Date(2026, 11, 10, 0, 0, 0, 0, time.UTC)

// goldenReports are the reports of the golden set, one more for each of its valid
// observations, and one with an agent whose owner is an account.
func goldenReports(t testing.TB) map[string][]byte {
	t.Helper()
	set, err := schema.GoldenSet(schema.Version2)
	if err != nil {
		t.Fatal(err)
	}
	read := func(name string) []byte {
		raw, err := fs.ReadFile(set, name)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	out := map[string][]byte{}
	names, err := fs.Glob(set, "report-*.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		out[name] = read(name)
	}
	var valid []struct {
		Name        string         `json:"name"`
		Observation map[string]any `json:"observation"`
	}
	if err := json.Unmarshal(read("valid.json"), &valid); err != nil {
		t.Fatal(err)
	}
	for _, v := range valid {
		out["a "+v.Name] = []byte(mustJSON(t, map[string]any{
			"schema_version": "2", "collector": v.Observation["collector"], "reported_at": "2026-11-09T02:15:00Z", "machine": "lp-0142",
			"expected_machines": []string{"lp-0142", "lp-0143"}, "not_covered": []string{"azure-devops"},
			"run":          map[string]any{"id": "4f1c0e7a9b2d4c6e8a0b1c2d3e4f5a6b", "part": 1, "parts": 1, "interactive": false},
			"observations": []any{v.Observation},
		}))
	}
	var doc map[string]any
	if err := json.Unmarshal(read("report-machine-agents.json"), &doc); err != nil {
		t.Fatal(err)
	}
	doc["agents"].([]any)[0].(map[string]any)["owner"] = map[string]any{"account": "dana", "via": "home_account", "strength": "weak"}
	out["an account that owns an agent"] = []byte(mustJSON(t, doc))
	return out
}

func parsed(t testing.TB, raw []byte) (*schema.Report, []schema.Refusal) {
	t.Helper()
	return schema.ParseReport(raw, testNow)
}

func written(t testing.TB, r *schema.Report) string {
	t.Helper()
	raw, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// readsBack is r after a round trip through the schema, which takes all of it.
func readsBack(t testing.TB, r *schema.Report) *schema.Report {
	t.Helper()
	// The parser wants sets in order, as the command sorts them.
	sorted := *r
	sorted.Agents = slices.SortedFunc(slices.Values(r.Agents), func(a, b schema.Agent) int { return strings.Compare(a.ID, b.ID) })
	raw, err := sorted.Canonical()
	if err != nil {
		t.Fatal(err)
	}
	again, refused := parsed(t, raw)
	if again == nil || len(refused) > 0 {
		t.Fatalf("the replaced report does not read back: %+v\n%s", refused, raw)
	}
	return again
}

func TestReport_Golden(t *testing.T) {
	for name, raw := range goldenReports(t) {
		t.Run(name, func(t *testing.T) {
			in, refused := parsed(t, raw)
			if len(refused) > 0 {
				t.Fatal(refused)
			}
			before := written(t, in)
			r := New()
			r.UseKey(testKey(t))
			out := r.Report(in)
			if written(t, in) != before {
				t.Error("the report given changed")
			}
			if out.Run == nil || !out.Run.Pseudonymized {
				t.Error("the replaced report does not say so")
			}
			back := readsBack(t, out)
			text := written(t, out)
			for _, name := range []string{"dana", "lp-0142", "lp-0143", strings.Repeat("cd", 32), strings.Repeat("ef", 32)} {
				if strings.Contains(strings.ToLower(text), name) {
					t.Errorf("the replaced report holds %q", name)
				}
			}
			ids := map[string]bool{}
			for _, o := range back.Observations {
				ids[o.ContentSHA256()] = true
			}
			for i, a := range back.Agents {
				if a.ID != schema.AgentID(a.PrimaryKey) {
					t.Errorf("agent %s does not have the id its primary key gives", a.Name)
				}
				for _, id := range a.Observations {
					if !ids[id] {
						t.Errorf("agent %s names an observation the report does not hold", a.Name)
					}
				}
				if now := r.ID(in.Agents[i].ID); !slices.ContainsFunc(back.Agents, func(a schema.Agent) bool { return a.ID == now }) {
					t.Errorf("ID says %s for %s, and no agent has it", now, in.Agents[i].ID)
				}
			}
			// The same key gives the same report, whatever order things came in.
			shuffled, _ := parsed(t, raw)
			rnd := rand.New(rand.NewPCG(1, 2))
			rnd.Shuffle(len(shuffled.Observations), func(i, j int) {
				shuffled.Observations[i], shuffled.Observations[j] = shuffled.Observations[j], shuffled.Observations[i]
			})
			rnd.Shuffle(len(shuffled.Agents), func(i, j int) {
				shuffled.Agents[i], shuffled.Agents[j] = shuffled.Agents[j], shuffled.Agents[i]
			})
			next := New()
			next.UseKey(testKey(t))
			if got, want := inIDOrder(t, next.Report(shuffled)), inIDOrder(t, out); got != want {
				t.Errorf("another order gave another report\n got %s\nwant %s", got, want)
			}
		})
	}
}

func inIDOrder(t testing.TB, r *schema.Report) string {
	t.Helper()
	sorted := *r
	sorted.Observations = slices.SortedFunc(slices.Values(r.Observations), func(a, b schema.Observation) int {
		return strings.Compare(a.ContentSHA256(), b.ContentSHA256())
	})
	sorted.Agents = slices.SortedFunc(slices.Values(r.Agents), func(a, b schema.Agent) int { return strings.Compare(a.ID, b.ID) })
	return written(t, &sorted)
}

// ours are the fields that hold a word of this tool's own lists, though the schema
// takes any word there. Nothing that a source or a person wrote gets into them.
var ours = map[string]string{
	"tool.name":                          "the tool's name",
	"tool.version":                       "the tool's version",
	"observations.connector":             "the id of a connector",
	"observations.evidence.provider":     "the id of a vendor",
	"observations.evidence.platform":     "the id of a vendor",
	"observations.evidence.sdk":          "the id of a signature",
	"observations.evidence.language":     "the id of a language",
	"observations.attributes.provider":   "the id of a vendor",
	"observations.attributes.managed_by": "the id of a vendor",
	"observations.attributes.client":     "the id of a signature",
	"sources.id":                         "the id of a connector",
	"recommendations.connectors":         "the id of a connector",
	"agents.sources":                     "the id of a connector",
	"agents.factors.factor":              "the id of a scoring rule",
	"agents.not_checked":                 "the id of a scoring rule",
	"setups.client":                      "the id of a signature",
	"changes.gone.sources":               "the id of a connector",
	"changes.not_checked.source":         "the id of a connector",
	"changes.first_read.source":          "the id of a connector",
}

// TestReport_NoFieldKeepsAName writes a name into every field of the golden
// reports that holds a text, one at a time. Where the schema takes it, the
// replaced report has to be without it and has to read back. A field that is
// added to the schema and to its golden set is tried too.
func TestReport_NoFieldKeepsAName(t *testing.T) {
	plants := []string{"dana.smith", "Dana Smith's notes", "dana.smith@corp.test", "dana-smith", "danasmith", "/Users/dana.smith/notes",
		"~/dana.smith/notes", "github.com/dana.smith/notes", "device:dana-smith-pc", "saas:dana.smith.example.test",
		// Long ones, that a stand-in makes too long for their field.
		strings.Repeat("dana-", 12) + "x", strings.Repeat("dana-", 24)[:119], strings.Repeat("dana/", 40)[:199], strings.Repeat("dana.", 51)[:254]}
	holds := func(s string) bool {
		s = strings.ToLower(s)
		return strings.Contains(s, "dana") || strings.Contains(s, "smith")
	}
	taken := map[string]bool{}
	seen := map[string]bool{}
	tried := map[string]bool{}
	reports := goldenReports(t)
	for _, name := range slices.Sorted(maps.Keys(reports)) {
		var doc map[string]any
		// The people of the golden set are called dana too.
		if err := json.Unmarshal(bytes.ReplaceAll(reports[name], []byte("dana@"), []byte("zoe@")), &doc); err != nil {
			t.Fatal(err)
		}
		var paths []string
		mapJSON(doc, "", func(path, s string) string { paths = append(paths, path); return s })
		for n, path := range paths {
			field := fieldOf(path)
			seen[field] = true
			// Once for each kind of observation that has the field.
			if once := field + kindAt(doc, path); tried[once] {
				continue
			} else {
				tried[once] = true
			}
			for _, plant := range plants {
				for _, form := range []string{"%s", "keep-%s", "keep/%s", "%s@keep"} {
					i := -1
					planted := mapJSON(doc, "", func(_, s string) string {
						if i++; i != n {
							return s
						}
						return strings.NewReplacer("%s", plant, "keep", s).Replace(form)
					})
					in, refused := parsed(t, []byte(mustJSON(t, planted)))
					if in == nil || len(refused) > 0 || !holds(written(t, in)) {
						continue
					}
					taken[field] = true
					if ours[field] != "" {
						continue
					}
					r := New()
					r.UseKey(testKey(t))
					r.Learn([]string{"dana.smith@corp.test"}, nil, nil)
					out := r.Report(in)
					if text := written(t, out); holds(text) {
						t.Errorf("%s: %s keeps the name in %s", name, field, around(text))
					}
					readsBack(t, out)
				}
			}
		}
	}
	t.Logf("%d fields, %d of them take a name", len(seen), len(taken))
	for field := range ours {
		if !taken[field] {
			t.Errorf("%s takes no name: it needs no reason here", field)
		}
	}
	typeFields(reflect.TypeOf(schema.Report{}), "", func(field string) {
		if !seen[field] {
			t.Errorf("no golden report has %s, so nothing was tried in it", field)
		}
	})
	// What stays as it is takes no name, or has a reason.
	for name := range stays {
		part, field, ok := strings.Cut(name, ".")
		kind, field, ok2 := strings.Cut(field, ".")
		if !ok || !ok2 || ours["observations."+part+"."+field] != "" {
			continue
		}
		for _, plant := range append(plants, "Dana Smith") {
			if part == "evidence" && schema.KeepEvidenceValue(kind, field, plant) || part == "attributes" &&
				(schema.KeepAttributeValue(kind, field, plant) || schema.KeepAttributeValue(kind, field, []string{plant})) {
				t.Errorf("%s takes %q and is not searched for names", name, plant)
			}
		}
	}
}

// Some ids hold a plain hash in the place of a name that does not fit: those of agents
// from traces, which are made of names, and one of Agent 365. An agent whose own name
// the report does not take is called by its id, or by a hash of it, also when it is gone
// since the last run. Trying names finds none of them.
func TestReport_NoHashOfAName(t *testing.T) {
	hash := func(s string) string {
		sum := sha256.Sum256([]byte(s))
		return hex.EncodeToString(sum[:8])
	}
	const agent, service, place = "Dana's route helper", "Dana's service", "prod/shop/dana-planner"
	ids := map[string][]string{"agent365": {"package/sha256-" + hash(agent)}}
	for _, source := range []string{"jaeger", "opentelemetry", "tempo"} {
		ids[source] = []string{hash(service) + "/" + hash(agent), "dispatch-api/" + hash(agent) + "@" + hash(place)[:8]}
	}
	for source, ids := range ids {
		for _, id := range ids {
			for _, name := range []string{agent, schema.NameOr("agent "+hash(id)[:8], id)} {
				key := "platform:" + source + ":" + id
				doc := map[string]any{
					"schema_version": "2", "collector": "fleet", "reported_at": "2026-11-09T02:15:00Z", "machine": "lp-0142",
					"run": map[string]any{"id": "4f1c0e7a9b2d4c6e8a0b1c2d3e4f5a6b", "part": 1, "parts": 1, "interactive": false},
					"observations": []any{map[string]any{
						"schema_version": "2", "kind": "agent", "collector": "fleet", "connector": source, "role": "found",
						"source": "service:" + strings.Split(id, "/")[0], "observed_at": "2026-11-09T02:14:00Z", "layer": 2, "agent_type": "workload",
						"name": name, "fingerprint": key, "keys": []string{key}, "confidence": 90,
						"evidence": map[string]any{"kind": "platform_record", "platform": source, "agent_id": id},
					}},
				}
				in, refused := parsed(t, []byte(mustJSON(t, doc)))
				if in == nil || len(refused) > 0 {
					t.Fatalf("%s, %s: %+v", source, name, refused)
				}
				in.Agents = []schema.Agent{{
					ID: schema.AgentID(key), Name: name, AgentType: "workload", Layer: 2, Keys: []string{key}, PrimaryKey: key,
					Confidence: 90, Sources: []string{source}, Observations: []string{in.Observations[0].ContentSHA256()},
				}}
				in.Changes = &schema.Changes{Status: schema.ChangesCompared, Since: "2026-11-08T02:15:00Z", Gone: []schema.GoneAgent{{
					ID: schema.AgentID(key + "/2"), Name: name, AgentType: "workload", Sources: []string{source}, LastSeen: "2026-11-08T02:14:00Z",
				}}}
				r := New()
				r.UseKey(testKey(t))
				out := r.Report(in)
				text := written(t, out)
				for _, of := range []string{agent, service, place, id} {
					if strings.Contains(text, hash(of)[:8]) {
						t.Errorf("%s, %s: the report holds the hash of %q", source, name, of)
					}
				}
				o, a := out.Observations[0], out.Agents[0]
				if name == id && o.Name != o.Evidence["agent_id"] || o.Name != a.Name {
					t.Errorf("%s: the agent is called %q and %q, and its id is %q", source, o.Name, a.Name, o.Evidence["agent_id"])
				}
				if g := out.Changes.Gone[0]; source == "agent365" && name == id && g.Name != a.Name {
					t.Errorf("an agent that is gone is called %q, and one that is not %q", g.Name, a.Name)
				}
				readsBack(t, out)
			}
		}
	}
}

// People, accounts and machines can be called anything, also a word that the
// schema gives a meaning. The replaced report reads back all the same.
func TestReport_PeopleCalledLikeTheSchema(t *testing.T) {
	reports := goldenReports(t)
	r := New()
	r.UseKey(testKey(t))
	for _, raw := range reports {
		var doc any
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatal(err)
		}
		mapJSON(doc, "", func(_, s string) string {
			r.Learn([]string{s + "@corp.test"}, []string{s}, []string{s})
			for _, w := range wordsOf(s) {
				r.Learn([]string{w + "@corp.test"}, []string{w}, []string{w})
			}
			return s
		})
	}
	for name, raw := range reports {
		in, _ := parsed(t, raw)
		back := readsBack(t, r.Report(in))
		if len(back.Observations) != len(in.Observations) || len(back.Agents) != len(in.Agents) {
			t.Errorf("%s: %d observations and %d agents, want %d and %d", name, len(back.Observations), len(back.Agents), len(in.Observations), len(in.Agents))
		}
	}
}

// kindAt is the kind of the observation that a path leads into, and of its
// evidence.
func kindAt(doc map[string]any, path string) string {
	var n int
	if _, err := fmt.Sscanf(path, ".observations[%d]", &n); err != nil {
		return ""
	}
	o := doc["observations"].([]any)[n].(map[string]any)
	return fmt.Sprintf(" of %v by %v", o["kind"], o["evidence"].(map[string]any)["kind"])
}

func mustJSON(t testing.TB, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func around(text string) string {
	low := strings.ToLower(text)
	i := max(strings.Index(low, "dana"), strings.Index(low, "smith"))
	return text[max(0, i-60):min(len(text), i+60)]
}

// mapJSON is a copy of v with f run on every string in it, in the order of the
// keys.
func mapJSON(v any, path string, f func(path, s string) string) any {
	switch v := v.(type) {
	case string:
		return f(path, v)
	case []any:
		out := make([]any, len(v))
		for i, e := range v {
			out[i] = mapJSON(e, fmt.Sprintf("%s[%d]", path, i), f)
		}
		return out
	case map[string]any:
		keys := make([]string, 0, len(v))
		for k := range v {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		out := make(map[string]any, len(v))
		for _, k := range keys {
			out[k] = mapJSON(v[k], path+"."+k, f)
		}
		return out
	}
	return v
}

// fieldOf is a path with no places in lists: agents.owner.person.
func fieldOf(path string) string {
	var b strings.Builder
	in := false
	for _, r := range strings.TrimPrefix(path, ".") {
		switch {
		case r == '[':
			in = true
		case r == ']':
			in = false
		case !in:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// typeFields gives f every field of a type that holds a string. What evidence
// and attributes hold is not in the type.
func typeFields(t reflect.Type, path string, f func(field string)) {
	switch t.Kind() {
	case reflect.String:
		f(strings.TrimPrefix(path, "."))
	case reflect.Pointer, reflect.Slice:
		typeFields(t.Elem(), path, f)
	case reflect.Struct:
		for i := range t.NumField() {
			name, _, _ := strings.Cut(t.Field(i).Tag.Get("json"), ",")
			typeFields(t.Field(i).Type, path+"."+name, f)
		}
	}
}

// What changed since the last run has stand-ins like the rest, and the same ones.
func TestReport_Changes(t *testing.T) {
	raw := goldenReports(t)["report-compared.json"]
	in, refused := parsed(t, raw)
	if in == nil || len(refused) > 0 {
		t.Fatalf("the golden report is refused: %v", refused)
	}
	in.Changes.Changed[0].Facts = append(in.Changes.Changed[0].Facts,
		schema.ChangedFact{Fact: schema.FactStage, Was: "observed", Now: "constrained"},
		schema.ChangedFact{Fact: schema.FactPlatform, Added: []string{"entra"}},
		schema.ChangedFact{Fact: "tool", Removed: []string{"Dana's notes", "Search"}})
	r := New()
	r.UseKey(testKey(t))
	r.Keep("Windsurf")
	out := readsBack(t, r.Report(in))
	c := out.Changes

	idOf := map[string]string{}
	for _, a := range out.Agents {
		idOf[a.Name] = a.ID
	}
	if want := []string{idOf["Cursor"]}; !slices.Equal(c.New, want) {
		t.Errorf("new = %v, want %v, the id the agent has now", c.New, want)
	}
	if got, want := c.Changed[0].ID, idOf["Claude Code"]; got != want {
		t.Errorf("changed = %q, want %q", got, want)
	}
	fact := map[string]schema.ChangedFact{}
	for _, f := range c.Changed[0].Facts {
		fact[f.Fact] = f
	}
	dana := r.Person("dana@corp.test")
	if got := fact[schema.FactOwner]; got.Now != dana || got.Was != "" {
		t.Errorf("owner = %+v, want %s now", got, dana)
	}
	if got := fact[schema.FactBand]; got.Was != "medium" || got.Now != "high" {
		t.Errorf("band = %+v", got)
	}
	if got := fact[schema.FactStage]; got.Was != "observed" || got.Now != "constrained" {
		t.Errorf("stage = %+v", got)
	}
	if got := fact[schema.FactPlatform]; !slices.Equal(got.Added, []string{"entra"}) {
		t.Errorf("platform = %+v", got)
	}
	if got := fact["tool"].Removed; len(got) != 2 || !slices.Contains(got, "Search") || strings.Contains(strings.Join(got, " "), "Dana") {
		t.Errorf("tools removed = %q", got)
	}

	gone := map[string]schema.GoneAgent{}
	for _, g := range c.Gone {
		gone[g.Name] = g
	}
	if g := gone["Windsurf"]; g.Owner != dana || !slices.Equal(g.Devices, []string{r.Machine("lp-0142")}) {
		t.Errorf("the agent that is gone from a machine = %+v", g)
	}
	// Its id could be a hash of a name, and nothing in the report shows it is not.
	for _, g := range in.Changes.Gone {
		if strings.Contains(written(t, out), g.ID) {
			t.Errorf("the id %s of %s is still there", g.ID, g.Name)
		}
	}
	if g := gone["Old Bot"]; g.Repo != "github.com/acme/agents" {
		t.Errorf("the agent that is gone from a repo = %+v", g)
	}
}

// The run that finds an agent gone may not know any more who it was called after:
// they left with it. Every word of its name that could be a person's goes.
func TestReport_GoneAgentsOfPeopleNobodyNames(t *testing.T) {
	raw := goldenReports(t)["report-compared.json"]
	for name, want := range map[string]string{
		"kevin-test-bot":     "%s-test-bot",
		"Smithers":           "%s",
		"Support Bot":        "Support Bot",
		"Acme Support Bot":   "Acme Support Bot",
		"Claude Code":        "Claude Code",
		"Weekly KevinReport": "Weekly %s-Report",
	} {
		in, _ := parsed(t, raw)
		in.Changes.Gone = in.Changes.Gone[1:]
		in.Changes.Gone[0].Name = name
		r := New()
		r.UseKey(testKey(t))
		r.Keep("Claude Code")
		out := readsBack(t, r.Report(in))
		word := "Kevin"
		if name == "Smithers" {
			word = name
		}
		if want = strings.Replace(want, "%s", r.Person(word), 1); out.Changes.Gone[0].Name != want {
			t.Errorf("%q is now %q, want %q", name, out.Changes.Gone[0].Name, want)
		}
	}

	// Nor may the repo it was in, unless the report shows that repo anyway.
	in, _ := parsed(t, raw)
	in.Changes.Gone = in.Changes.Gone[1:]
	in.Changes.Gone[0].Repo = "github.com/acme/kevin-playground"
	r := New()
	r.UseKey(testKey(t))
	if got := readsBack(t, r.Report(in)).Changes.Gone[0].Repo; strings.Contains(got, "kevin") || !strings.HasPrefix(got, "github.com/acme/") {
		t.Errorf("repo = %q", got)
	}
	in.Setups = []schema.Setup{{Repo: "github.com/acme/kevin-playground", Client: "claude-code"}}
	if got := r.Report(in).Changes.Gone[0].Repo; got != "github.com/acme/kevin-playground" {
		t.Errorf("repo = %q, and the report names it in its setups", got)
	}
}

// So it is with what an agent no longer reaches, unless another agent still does: that
// one shows how it is written.
func TestReport_RemovedToolsOfPeopleNobodyNames(t *testing.T) {
	in, _ := parsed(t, goldenReports(t)["report-compared.json"])
	in.Agents[0].Touches = append(in.Agents[0].Touches, schema.Touch{Kind: "tool", Value: "smithers-search"})
	in.Changes.Changed[0].Facts = []schema.ChangedFact{
		{Fact: "tool", Added: []string{"smithers-search"}, Removed: []string{"kevin-mailer", "send_email", "smithers-search"}},
		{Fact: "host", Removed: []string{"api.openai.com", "kevin-box.corp.test"}},
		{Fact: "credential", Removed: []string{"KEVIN_TOKEN"}},
		{Fact: "oauth_scope", Removed: []string{"https://www.googleapis.com/auth/gmail.readonly"}},
		{Fact: "mcp_server", Removed: []string{"filesystem", "github"}},
	}
	r := New()
	r.UseKey(testKey(t))
	r.Keep("OpenAI", "Gmail", "GitHub")
	kevin := r.Person("kevin")
	got := map[string][]string{}
	for _, f := range readsBack(t, r.Report(in)).Changes.Changed[0].Facts {
		got[f.Fact] = f.Removed
	}
	for fact, want := range map[string][]string{
		"tool":        {kevin + "-mailer", "send_email", "smithers-search"},
		"host":        {"api.openai.com", kevin + "-box.corp.test"},
		"credential":  {kevin + "_TOKEN"},
		"oauth_scope": {"https://www.googleapis.com/auth/gmail.readonly"},
		"mcp_server":  {"filesystem", "github"},
	} {
		slices.Sort(want)
		if !slices.Equal(got[fact], want) {
			t.Errorf("%s removed = %q, want %q", fact, got[fact], want)
		}
	}
}
