package yamlite

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

func mustDoc(t *testing.T, s string) *Doc {
	t.Helper()
	d, err := ParseDoc([]byte(s))
	if err != nil {
		t.Fatalf("ParseDoc: %v\n%s", err, s)
	}
	return d
}

func TestParseDoc_AnchorsAndAliases(t *testing.T) {
	for _, tc := range []struct {
		name, in string
		want     any
	}{
		{"a plain value", "a: &v actions/checkout@v4\nb: *v\n", map[string]any{"a": "actions/checkout@v4", "b": "actions/checkout@v4"}},
		{"a quoted value and comments", "a: &v \"x y\" # one\nb: *v # two\n", map[string]any{"a": "x y", "b": "x y"}},
		{"a mapping on the lines below", "a: &m # shared\n  k: v\nb: *m\n", map[string]any{"a": map[string]any{"k": "v"}, "b": map[string]any{"k": "v"}}},
		{"a sequence at the key's indent", "a: &s\n- x\n- y\nb: *s\n", map[string]any{"a": []any{"x", "y"}, "b": []any{"x", "y"}}},
		{"a flow mapping", "a: &m {k: v}\nb: *m\n", map[string]any{"a": map[string]any{"k": "v"}, "b": map[string]any{"k": "v"}}},
		{"a block scalar", "a: &t |\n  one\n  two\nb: *t\n", map[string]any{"a": "one\ntwo\n", "b": "one\ntwo\n"}},
		{"an empty value", "a: &e\nb: *e\n", map[string]any{"a": nil, "b": nil}},
		{"sequence items", "s:\n  - &one\n    k: v\n  - &two x\n  - *one\n  - *two\n", map[string]any{"s": []any{
			map[string]any{"k": "v"}, "x", map[string]any{"k": "v"}, "x"}}},
		{"the last anchor of a name wins", "a: &v 1\nb: &v 2\nc: *v\n", map[string]any{"a": "1", "b": "2", "c": "2"}},
		{"an anchor inside an anchored value", "a: &m\n  k: &v x\n  l: *v\nb: *m\nc: *v\n", map[string]any{
			"a": map[string]any{"k": "x", "l": "x"}, "b": map[string]any{"k": "x", "l": "x"}, "c": "x"}},
		{"signs inside a value", "a: x & y\nb: \"*c\"\nc: 2*3\n", map[string]any{"a": "x & y", "b": "*c", "c": "2*3"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := mustDoc(t, tc.in).Root; !reflect.DeepEqual(got, tc.want) {
				t.Errorf("got %#v\nwant %#v", got, tc.want)
			}
		})
	}
}

func TestParseDoc_Refusals(t *testing.T) {
	for name, in := range map[string]string{
		"an alias with no anchor":          "a: *x\n",
		"an alias above its anchor":        "a: *x\nb: &x 1\n",
		"a value that holds itself":        "a: &x\n  b: *x\n",
		"a sequence that holds itself":     "a: &x\n  - *x\n",
		"an anchor with no name":           "a: & v\n",
		"an alias with no name":            "a: *\n",
		"two anchors":                      "a: &x &y v\n",
		"an anchor on an alias":            "a: &x 1\nb: &y *x\n",
		"an anchor on a key":               "&x a: 1\n",
		"an anchor on an item's first key": "- &x a: 1\n",
		"an alias as a key":                "a: &x k\n*x : 1\n",
		"text after an alias":              "a: &x 1\nb: *x y\n",
		"an alias inside a flow list":      "a: &x 1\nb: [*x]\n",
		"an anchor inside a flow list":     "a: [&x 1]\n",
		"an anchor on its own line":        "a:\n  &x\n  b: 1\n",
		"a merge key":                      "a: &x\n  k: v\nb:\n  <<: *x\n",
		"a tag":                            "a: !x 1\n",
	} {
		if d, err := ParseDoc([]byte(in)); err == nil {
			t.Errorf("%s: want an error, got %#v", name, d.Root)
		}
	}
}

func TestParse_StillRefusesAnchors(t *testing.T) {
	for _, in := range []string{"a: &x 1\n", "a: &x 1\nb: *x\n", "- &x 1\n", "- *x\n"} {
		if v, err := Parse([]byte(in)); err == nil {
			t.Errorf("%q: want an error, got %#v", in, v)
		}
	}
}

func TestParseDoc_Lines(t *testing.T) {
	d := mustDoc(t, strings.Join([]string{
		"# a comment",                    // 1
		"name: x",                        // 2
		"jobs:",                          // 3
		"  one:",                         // 4
		"    steps: &steps",              // 5
		"      - name: first",            // 6
		"        uses: a/b@v1",           // 7
		"",                               // 8
		"      # between",                // 9
		"      -",                        // 10
		"        uses: c/d@v1",           // 11
		"      - {uses: e/f@v1}",         // 12
		"      - &shared",                // 13
		"        uses: g/h@v1",           // 14
		"      - [x, {",                  // 15
		"          k: v}, {l: w}]",       // 16
		"  two:",                         // 17
		"    steps: *steps",              // 18
		"  three:",                       // 19
		"    steps: [ {uses: i/j@v1} ] ", // 20
	}, "\n"))
	root := d.Root.(map[string]any)
	jobs := root["jobs"].(map[string]any)
	one := jobs["one"].(map[string]any)
	steps := one["steps"].([]any)
	flow := steps[4].([]any)
	for _, tc := range []struct {
		what string
		m    any
		want int
	}{
		{"the document", root, 2},
		{"the jobs", jobs, 4},
		{"a job", one, 5},
		{"a step", steps[0], 6},
		{"a step under a bare dash", steps[1], 11},
		{"a flow step", steps[2], 12},
		{"an anchored step", steps[3], 14},
		{"a mapping opened late on a line", flow[1], 15},
		{"a mapping on a flow list's second line", flow[2], 16},
		{"a step reached through an alias", jobs["two"].(map[string]any)["steps"].([]any)[0], 6},
		{"a flow step in a flow list", jobs["three"].(map[string]any)["steps"].([]any)[0], 20},
		{"a mapping of another document", map[string]any{}, 0},
	} {
		if got := d.Line(tc.m.(map[string]any)); got != tc.want {
			t.Errorf("%s: line %d, want %d", tc.what, got, tc.want)
		}
	}
	if d := mustDoc(t, `{"a": {"b": "c"}}`); d.Line(d.Root.(map[string]any)) != 0 {
		t.Error("a mapping read from JSON has a line")
	}
}

// TestParseDoc_SharesAliasedValues holds that a small file cannot make the
// reader build a large tree: a value used many times is built once.
func TestParseDoc_SharesAliasedValues(t *testing.T) {
	var b strings.Builder
	b.WriteString("a0: &a0 [x, x, x, x, x, x, x, x, x]\n")
	for i := 1; i <= 40; i++ {
		fmt.Fprintf(&b, "a%d: &a%d\n", i, i)
		for range 9 {
			fmt.Fprintf(&b, "  - *a%d\n", i-1)
		}
	}
	start := time.Now()
	d := mustDoc(t, b.String())
	if took := time.Since(start); took > 5*time.Second {
		t.Errorf("took %v", took)
	}
	top := d.Root.(map[string]any)["a40"].([]any)
	if len(top) != 9 || reflect.ValueOf(top[0]).Pointer() != reflect.ValueOf(top[8]).Pointer() {
		t.Error("an aliased value was copied")
	}
}

func TestParseDoc_ErrorsDoNotEchoValues(t *testing.T) {
	const secret = "s3cr3t-value"
	for _, in := range []string{
		"a: *" + secret + "\n",
		"a: &" + secret + " &b 1\n",
		"a: &x 1\nb: *x " + secret + "\n",
		"a: &x{" + secret + " 1\n",
	} {
		if _, err := ParseDoc([]byte(in)); err == nil || strings.Contains(err.Error(), secret) {
			t.Errorf("%q: error %v", in, err)
		}
	}
}
