package jsonc

import (
	"reflect"
	"strings"
	"testing"
)

var decodeCases = []struct {
	name string
	in   string
	want any
}{
	{"line comment", "{\"a\":1 // c\n}", map[string]any{"a": 1.0}},
	{"block comment and trailing commas", `{/* c */"a":[1,2,],}`, map[string]any{"a": []any{1.0, 2.0}}},
	{"comment markers in string", `{"u":"http://x/*y*/"}`, map[string]any{"u": "http://x/*y*/"}},
	{"bom", "\xEF\xBB\xBF{\"a\":true}", map[string]any{"a": true}},
	{"escaped quote in string", `{"a":"x\"//y"}`, map[string]any{"a": `x"//y`}},
	{"comma then comment then close", "[1, // c\n]", []any{1.0}},
	{"comma in string kept", `{"a":",}"}`, map[string]any{"a": ",}"}},
	{"comment up to a carriage return", "// a\r{\"a\":1, // b\r\"b\":2}", map[string]any{"a": 1.0, "b": 2.0}},
}

func TestDecode(t *testing.T) {
	for _, tc := range decodeCases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Decode([]byte(tc.in))
			if err != nil {
				t.Fatalf("Decode: %v", err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %#v, want %#v", got, tc.want)
			}
		})
	}
}

func TestObject(t *testing.T) {
	m, err := Object([]byte(`{"a": {"b": null}}`))
	if err != nil || m["a"] == nil {
		t.Fatalf("Object: %v %v", m, err)
	}
}

func TestObject_RefusesNonObject(t *testing.T) {
	if _, err := Object([]byte(`[1]`)); err == nil {
		t.Fatal("want error for a top-level array")
	}
}

func TestDecode_Invalid(t *testing.T) {
	for _, in := range []string{`{"a":}`, `{"a":1`, `/* open`, `{"a":"open`, ``, `{"a":1,,}`} {
		if _, err := Decode([]byte(in)); err == nil {
			t.Errorf("want error for %q", in)
		}
	}
}

func TestBlank(t *testing.T) {
	for in, want := range map[string]bool{
		"": true, " \r\n\t": true, "\xEF\xBB\xBF": true, "// a note": true, "\xEF\xBB\xBF\n/* a */ // b\n /* c */\n": true,
		"{}": false, "null": false, ",": false, "/": false, "/* open": false, "/*/": false, "// a\n{": false, "// a\r{": false, "\x00": false,
	} {
		if got := Blank([]byte(in)); got != want {
			t.Errorf("Blank(%q) = %v", in, got)
		}
	}
}

func TestDecode_DepthBounded(t *testing.T) {
	ok := strings.Repeat("[", 64) + strings.Repeat("]", 64)
	if _, err := Decode([]byte(ok)); err != nil {
		t.Fatalf("64 levels: %v", err)
	}
	deep := strings.Repeat("[", 65) + strings.Repeat("]", 65)
	if _, err := Decode([]byte(deep)); err == nil {
		t.Fatal("65 levels must be refused")
	}
	huge := strings.Repeat("[", 1<<20)
	if _, err := Decode([]byte(huge)); err == nil {
		t.Fatal("deep input must be refused")
	}
}

func FuzzDecode(f *testing.F) {
	for _, tc := range decodeCases {
		f.Add([]byte(tc.in))
	}
	f.Add([]byte(`[1]`))
	f.Add([]byte(`{"a":}`))
	f.Add([]byte("/* a */ // b\n"))
	f.Fuzz(func(t *testing.T, data []byte) {
		_, _ = Decode(data)
		_, _ = Object(data)
		if _, err := Decode(data); err == nil && Blank(data) {
			t.Error("a blank document gave a value")
		}
	})
}
