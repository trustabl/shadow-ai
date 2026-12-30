package jsonc

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

var decode5Cases = []struct {
	name string
	in   string
	want any
}{
	{"names and quotes", `{a: 'x', 'b': "y", $c_1: 'say "hi"', "d": 'don\'t', "e": "it's"}`,
		map[string]any{"a": "x", "b": "y", "$c_1": `say "hi"`, "d": "don't", "e": "it's"}},
	{"a list of servers", `// settings
{
  mcp: {
    servers: {
      docs: { url: 'https://mcp.corp.test/a', enabled: true, }, // remote
      'my files': { command: "npx", args: ['-y', "@acme/files",], },
    },
  },
}`, map[string]any{"mcp": map[string]any{"servers": map[string]any{
		"docs":     map[string]any{"url": "https://mcp.corp.test/a", "enabled": true},
		"my files": map[string]any{"command": "npx", "args": []any{"-y", "@acme/files"}},
	}}}},
	{"comment markers in a string", `{u: 'http://x/*y*/', /* c */ v /* d */ : null}`, map[string]any{"u": "http://x/*y*/", "v": nil}},
	{"numbers", `[12, 1e3, -0.5, +1, .5, 5., 0xFF, -Infinity, NaN, 1e999]`,
		[]any{12.0, 1000.0, -0.5, "+1", ".5", "5.", "0xFF", "-Infinity", "NaN", "1e999"}},
	{"words as names", `{true: 1, null: 2, 3: 4, NaN: 5}`, map[string]any{"true": 1.0, "null": 2.0, "3": 4.0, "NaN": 5.0}},
	{"a string over two lines", "['a\\\nb', \"c\\\r\nd\", 'e\\\rf', 'g\\\u2028h', 'i\\\u2029j']", []any{"ab", "cd", "ef", "gh", "ij"}},
	{"escapes", `['\x41\v\0\q\u0042\t\\', '\é']`, []any{"A\v\x00qB\t\\", "é"}},
	{"control characters", "['\t\f\v\x01\\\t', 'a\u2028b']", []any{"\t\f\v\x01\t", "a\u2028b"}},
	{"white space", "\ufeff{\u00a0a:\u20031,\v\u2028\u3000b\f:\u202f2}", map[string]any{"a": 1.0, "b": 2.0}},
	{"ends of a comment", "// a\r{a: 1, // b\r b: 2, // c\u2028 c: 3, /* d */ // e\n}", map[string]any{"a": 1.0, "b": 2.0, "c": 3.0}},
}

func TestDecode5(t *testing.T) {
	cases := append(decodeCases[:len(decodeCases):len(decodeCases)], decode5Cases...)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Decode5([]byte(tc.in))
			if err != nil {
				t.Fatalf("Decode5: %v", err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %#v, want %#v", got, tc.want)
			}
		})
	}
}

func TestDecode5_Invalid(t *testing.T) {
	for _, in := range []string{``, `{a: b}`, `{a 1}`, `{a: 1`, `{a: 1,,}`, `{: 1}`, `'open`, `{a: 'x\`, `{a\: 1}`, `/* open`, `{a /* open`, "['a\nb']", `['\xZZ']`, `[1 2]`, `[1/2]`, `[--1]`, `{url: http://x}`} {
		if v, err := Decode5([]byte(in)); err == nil {
			t.Errorf("%q gave %#v, want an error", in, v)
		}
	}
	for _, in := range []string{strings.Repeat("[", 65) + strings.Repeat("]", 65), strings.Repeat("{a:", 1<<18)} {
		if _, err := Decode5([]byte(in)); err == nil {
			t.Error("deep input must be refused")
		}
	}
}

// JSON5 holds all of JSON, so a JSON document reads the same either way.
func FuzzDecode5(f *testing.F) {
	for _, tc := range decodeCases {
		f.Add([]byte(tc.in))
	}
	for _, tc := range decode5Cases {
		f.Add([]byte(tc.in))
	}
	f.Add([]byte(`{"a":"\"\\\/\b\f\n\r\t\u00e9'","b":[-1.5e-3,true,null]}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		got, err := Decode5(data)
		var want any
		if json.Unmarshal(data, &want) != nil {
			return
		}
		if _, tooDeep := dropTrailingCommas(data); tooDeep != nil {
			return
		}
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%q gave %#v, %v, want %#v", data, got, err, want)
		}
	})
}
