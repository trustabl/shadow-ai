package tomlish

import (
	"math"
	"reflect"
	"strings"
	"testing"
)

const codexConfig = `
approval_policy = "never"
sandbox_mode = "danger-full-access"

[mcp_servers.fetch]
command = "uvx"
args = ["mcp-server-fetch"]
env = { KEY = "planted-value-never-printed" }

[mcp_servers.docs]
url = "https://mcp.acme.test/sse"
`

func TestParse_CodexConfig(t *testing.T) {
	doc, err := Parse([]byte(codexConfig))
	if err != nil {
		t.Fatal(err)
	}
	if doc["approval_policy"] != "never" || doc["sandbox_mode"] != "danger-full-access" {
		t.Fatalf("top level: %#v", doc)
	}
	servers := doc["mcp_servers"].(map[string]any)
	fetch := servers["fetch"].(map[string]any)
	if fetch["command"] != "uvx" {
		t.Fatalf("command: %v", fetch["command"])
	}
	if !reflect.DeepEqual(fetch["args"], []any{"mcp-server-fetch"}) {
		t.Fatalf("args: %v", fetch["args"])
	}
	if fetch["env"].(map[string]any)["KEY"] != "planted-value-never-printed" {
		t.Fatalf("env: %v", fetch["env"])
	}
	if servers["docs"].(map[string]any)["url"] != "https://mcp.acme.test/sse" {
		t.Fatalf("docs: %v", servers["docs"])
	}
}

func TestParse_Requirements(t *testing.T) {
	doc, err := Parse([]byte(`allowed_approval_policies = ["untrusted", "on-request"]`))
	if err != nil {
		t.Fatal(err)
	}
	want := []any{"untrusted", "on-request"}
	if !reflect.DeepEqual(doc["allowed_approval_policies"], want) {
		t.Fatalf("got %#v", doc["allowed_approval_policies"])
	}
}

func TestParse_Values(t *testing.T) {
	cases := []struct {
		name, in string
		want     any
	}{
		{"underscore int", `v = 1_000`, int64(1000)},
		{"hex", `v = 0xff`, int64(255)},
		{"octal", `v = 0o17`, int64(15)},
		{"binary", `v = 0b101`, int64(5)},
		{"negative", `v = -7`, int64(-7)},
		{"plus", `v = +7`, int64(7)},
		{"exponent", `v = 1e3`, 1000.0},
		{"fraction", `v = 3.14`, 3.14},
		{"inf", `v = inf`, math.Inf(1)},
		{"true", `v = true`, true},
		{"false", `v = false`, false},
		{"datetime", `v = 1979-05-27T07:32:00Z`, "1979-05-27T07:32:00Z"},
		{"datetime space", `v = 1979-05-27 07:32:00`, "1979-05-27 07:32:00"},
		{"date", `v = 1979-05-27`, "1979-05-27"},
		{"time", `v = 07:32:00`, "07:32:00"},
		{"raw multi", "v = '''raw\n'''", "raw\n"},
		{"raw multi keeps backslash", "v = '''a\\nb'''", `a\nb`},
		{"multi line ending backslash", "v = \"\"\"a\\\n   b\"\"\"", "ab"},
		{"multi first newline trimmed", "v = \"\"\"\nx\"\"\"", "x"},
		{"multi quote before close", `v = """a"""" `, `a"`},
		{"unicode", `v = "\u00e9"`, "\u00e9"},
		{"big unicode", `v = "\U0001F600"`, "\U0001F600"},
		{"escapes", `v = "a\tb\n\"\\"`, "a\tb\n\"\\"},
		{"literal", `v = 'C:\x'`, `C:\x`},
		{"inline table", `v = { a = 1, b.c = "x" }`, map[string]any{"a": int64(1), "b": map[string]any{"c": "x"}}},
		{"empty inline", `v = {}`, map[string]any{}},
		{"empty inline over lines", "v = { # none\n}", map[string]any{}},
		{"inline over lines", "v = {\n  a = 1, # one\r\n  b = { c = 2\n  },\n}", map[string]any{"a": int64(1), "b": map[string]any{"c": int64(2)}}},
		{"inline trailing comma", `v = { a = 1, }`, map[string]any{"a": int64(1)}},
		{"datetime without seconds", `v = 2010-02-03 14:15`, "2010-02-03 14:15"},
		{"datetime without seconds, zone", `v = 2010-02-03T14:15+08:00`, "2010-02-03T14:15+08:00"},
		{"time without seconds", `v = 14:15`, "14:15"},
		{"short escapes", `v = "\e[\x61"`, "\x1b[a"},
		{"multi-line array", "v = [\n  1, # one\n  2,\n]", []any{int64(1), int64(2)}},
		{"nested array", `v = [[1], ["a"]]`, []any{[]any{int64(1)}, []any{"a"}}},
		{"comment after value", "v = 1 # c", int64(1)},
		{"crlf", "v = 1\r\nw = 2\r\n", int64(1)},
		{"bom", "\xEF\xBB\xBFv = 1", int64(1)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			doc, err := Parse([]byte(tc.in))
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(doc["v"], tc.want) {
				t.Fatalf("got %#v, want %#v", doc["v"], tc.want)
			}
		})
	}
}

func TestParse_Keys(t *testing.T) {
	doc, err := Parse([]byte("a.b.c = 1\n\"x y\" = 2\n'q.r' = 3\n\"\" = 4\n[t.u]\nk = 5\n[t.v]\nk = 6\n"))
	if err != nil {
		t.Fatal(err)
	}
	if doc["a"].(map[string]any)["b"].(map[string]any)["c"] != int64(1) {
		t.Fatalf("dotted: %#v", doc["a"])
	}
	if doc["x y"] != int64(2) || doc["q.r"] != int64(3) || doc[""] != int64(4) {
		t.Fatalf("quoted: %#v", doc)
	}
	tt := doc["t"].(map[string]any)
	if tt["u"].(map[string]any)["k"] != int64(5) || tt["v"].(map[string]any)["k"] != int64(6) {
		t.Fatalf("tables: %#v", tt)
	}
}

func TestParse_ImplicitThenExplicit(t *testing.T) {
	doc, err := Parse([]byte("[a.b]\nx = 1\n[a]\ny = 2\n"))
	if err != nil {
		t.Fatal(err)
	}
	a := doc["a"].(map[string]any)
	if a["y"] != int64(2) || a["b"].(map[string]any)["x"] != int64(1) {
		t.Fatalf("got %#v", a)
	}
}

func TestParse_ArrayOfTables(t *testing.T) {
	doc, err := Parse([]byte("[[p]]\nn = 1\n[p.sub]\ns = 1\n[[p]]\nn = 2\n"))
	if err != nil {
		t.Fatal(err)
	}
	p := doc["p"].([]any)
	if len(p) != 2 {
		t.Fatalf("want 2 items, got %#v", p)
	}
	first := p[0].(map[string]any)
	if first["n"] != int64(1) || first["sub"].(map[string]any)["s"] != int64(1) {
		t.Fatalf("first: %#v", first)
	}
	if p[1].(map[string]any)["n"] != int64(2) {
		t.Fatalf("second: %#v", p[1])
	}
}

func TestParse_NaN(t *testing.T) {
	doc, err := Parse([]byte(`v = nan`))
	if err != nil || !math.IsNaN(doc["v"].(float64)) {
		t.Fatalf("%v %v", doc, err)
	}
}

func TestParse_Errors(t *testing.T) {
	cases := map[string]string{
		"duplicate key":           "a = 1\na = 2",
		"duplicate dotted":        "a.b = 1\na.b = 2",
		"duplicate table":         "[t]\n[t]",
		"table after value":       "t = 1\n[t]",
		"aot after table":         "[t]\n[[t]]",
		"table after aot":         "[[t]]\n[t]",
		"dotted then header":      "[a]\nb.c = 1\n[a.b]",
		"extend inline":           "a = {x = 1}\n[a.y]",
		"extend inline by key":    "a = {x = 1}\na.y = 2",
		"unterminated string":     `a = "abc`,
		"unterminated multi":      `a = """abc`,
		"newline in string":       "a = \"ab\ncd\"",
		"no value":                "a = ",
		"no value newline":        "a =\nb = 1",
		"no equals":               "a 1",
		"two on a line":           "a = 1 b = 2",
		"bad escape":              `a = "\q"`,
		"surrogate escape":        `a = "\ud800"`,
		"short unicode":           `a = "\u00"`,
		"bad int":                 `a = 1__0`,
		"leading zero":            `a = 01`,
		"trailing underscore":     `a = 1_`,
		"bad hex":                 `a = 0x`,
		"bad float":               `a = 1.`,
		"bare word":               `a = hello`,
		"unterminated array":      `a = [1, 2`,
		"missing comma":           `a = [1 2]`,
		"unterminated inline":     `a = { b = 1`,
		"inline comma alone":      `a = { , }`,
		"inline two commas":       `a = { b = 1,, c = 2 }`,
		"inline without a comma":  "a = { b = 1\n c = 2 }",
		"inline cut after comma":  "a = { b = 1,\n",
		"short hex escape":        `a = "\x6"`,
		"time of one part":        `a = 14:`,
		"header unterminated":     `[a`,
		"aot header unterminated": `[[a]`,
		"empty header":            `[]`,
		"bad key":                 `a! = 1`,
		"not utf8":                "a = \"\xff\"",
		"control in string":       "a = \"x\x01y\"",
		"bare cr":                 "a = 1\rb = 2",
		"too many quotes":         `a = """x""""""`,
		"65 nested arrays":        "a = " + strings.Repeat("[", 65) + strings.Repeat("]", 65),
		"65 nested inline":        "a = " + strings.Repeat("{a=", 65) + "1" + strings.Repeat("}", 65),
	}
	for name, in := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := Parse([]byte(in)); err == nil {
				t.Fatalf("want an error for %q", in)
			}
		})
	}
}

func TestParse_DepthLimitEdge(t *testing.T) {
	in := "a = " + strings.Repeat("[", 64) + strings.Repeat("]", 64)
	if _, err := Parse([]byte(in)); err != nil {
		t.Fatalf("64 levels: %v", err)
	}
	huge := "a = " + strings.Repeat("[", 1<<20)
	if _, err := Parse([]byte(huge)); err == nil {
		t.Fatal("deep input must be refused")
	}
}

func FuzzParse(f *testing.F) {
	f.Add([]byte(codexConfig))
	f.Add([]byte(`allowed_approval_policies = ["untrusted", "on-request"]`))
	f.Add([]byte("[[p]]\nn = 1\n[p.sub]\n[[p]]\n"))
	f.Add([]byte("v = 1979-05-27 07:32:00\nw = '''x'''\nz = \"\"\"a\\\n b\"\"\"\n"))
	f.Add([]byte("a.b.c = { d = [1, 2.5, 0xff, inf] }\n"))
	f.Add([]byte("a = {\n  b = 14:15, # c\n  d = \"\\e\\x61\",\n}\n"))
	f.Fuzz(func(t *testing.T, data []byte) {
		_, _ = Parse(data)
	})
}
