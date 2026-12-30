package yamlish

import (
	"reflect"
	"strings"
	"testing"
)

func TestFrontmatter(t *testing.T) {
	fm, ok := Frontmatter([]byte("---\nname: deploy\n---\n\nbody"))
	if !ok || string(fm) != "name: deploy\n" {
		t.Fatalf("got %q %v", fm, ok)
	}
	fm, ok = Frontmatter([]byte("---\r\nname: deploy\r\n---\r\n\r\nbody"))
	if !ok || strings.Contains(string(fm), "body") || !strings.HasPrefix(string(fm), "name: deploy") {
		t.Fatalf("crlf: got %q %v", fm, ok)
	}
	if v, err := Parse(fm); err != nil || v.(map[string]any)["name"] != "deploy" {
		t.Fatalf("crlf parse: %v %v", v, err)
	}
	fm, ok = Frontmatter([]byte("---\na: 1\n...\nbody"))
	if !ok || string(fm) != "a: 1\n" {
		t.Fatalf("dots: got %q %v", fm, ok)
	}
	for _, in := range []string{"no front", "---\nname: x\nbody", "---", "", "x\n---\na: 1\n---\n"} {
		if fm, ok := Frontmatter([]byte(in)); ok || fm != nil {
			t.Errorf("%q: want not ok, got %q", in, fm)
		}
	}
}

func TestParse_SkillFrontmatter(t *testing.T) {
	in := "name: deploy\ndescription: Deploy to prod\nallowed-tools: Read Bash(git push *)\ndisable-model-invocation: true\nargument-hint: \"[env]\"\n"
	v, err := Parse([]byte(in))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"name":                     "deploy",
		"description":              "Deploy to prod",
		"allowed-tools":            "Read Bash(git push *)",
		"disable-model-invocation": "true",
		"argument-hint":            "[env]",
	}
	if !reflect.DeepEqual(v, want) {
		t.Fatalf("got %#v", v)
	}
}

func TestParse_Forms(t *testing.T) {
	cases := []struct {
		name, in string
		want     any
	}{
		{"list", "tools:\n  - Read\n  - Grep\n", map[string]any{"tools": []any{"Read", "Grep"}}},
		{"same indent list", "tools:\n- Read\n- Grep\nx: 1\n", map[string]any{"tools": []any{"Read", "Grep"}, "x": "1"}},
		{"flow", "tools: [Read, Grep]\n", map[string]any{"tools": []any{"Read", "Grep"}}},
		{"flow map", "m: {a: 1, 'b c': \"d\"}\n", map[string]any{"m": map[string]any{"a": "1", "b c": "d"}}},
		{"nested", "hooks:\n  PreToolUse:\n    - type: command\n      command: echo hi\n", map[string]any{"hooks": map[string]any{"PreToolUse": []any{map[string]any{"type": "command", "command": "echo hi"}}}}},
		{"literal", "description: |\n  a\n  b\n", map[string]any{"description": "a\nb\n"}},
		{"folded", "description: >-\n  a\n  b\n\n  c\nnext: 1\n", map[string]any{"description": "a b\nc", "next": "1"}},
		{"continue", "mcpServers:\n  - name: SQLite\n    command: npx\n    args:\n      - \"-y\"\n      - mcp-sqlite\n", map[string]any{"mcpServers": []any{map[string]any{"name": "SQLite", "command": "npx", "args": []any{"-y", "mcp-sqlite"}}}}},
		{"comments", "# top\na: b # trailing\nc: 'it''s # not' # real\n", map[string]any{"a": "b", "c": "it's # not"}},
		{"empty value", "a:\nb: x\n", map[string]any{"a": nil, "b": "x"}},
		{"folded plain", "d: one\n  two\n", map[string]any{"d": "one two"}},
		{"multiline flow", "t: [a,\n  b]\n", map[string]any{"t": []any{"a", "b"}}},
		{"escapes", "s: \"a\\tb\\u0041\"\n", map[string]any{"s": "a\tbA"}},
		{"seq of seq", "- - a\n  - b\n- c\n", []any{[]any{"a", "b"}, "c"}},
		{"crlf", "a: 1\r\nb:\r\n  - x\r\n", map[string]any{"a": "1", "b": []any{"x"}}},
		{"empty doc", "# nothing\n", nil},
		{"start marker", "---\na: 1\n", map[string]any{"a": "1"}},
		{"start marker, comments", "# top\n\n--- # the document\na: 1\n", map[string]any{"a": "1"}},
		{"start marker, list", "---\n- a\n- b\n", []any{"a", "b"}},
		{"start marker, crlf", "\xef\xbb\xbf---\r\na: 1\r\n", map[string]any{"a": "1"}},
		{"start marker alone", "---\n", nil},
	}
	for _, c := range cases {
		got, err := Parse([]byte(c.in))
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: got %#v want %#v", c.name, got, c.want)
		}
	}
}

func TestParse_Refuses(t *testing.T) {
	deep := strings.Repeat("[", 70) + strings.Repeat("]", 70)
	var nested strings.Builder
	for i := 0; i < 70; i++ {
		nested.WriteString(strings.Repeat(" ", i) + "k:\n")
	}
	nested.WriteString(strings.Repeat(" ", 70) + "v\n")
	for _, in := range []string{
		"a: &x 1", "b: *x", "c: !!str 1", "a:\n\tb: 1\n", "a: 1\n---\nb: 2\n",
		"---\n---\na: 1\n", "---\na: 1\n---\nb: 2\n", "---\na: 1\n---\n", "--- a: 1\n", "--- text\n", " ---\na: 1\n",
		"a: 1\na: 2\n", "a: [1, 2", "a: \"x", "a: b: c\n", "a:\n  b: 1\n c: 2\n", "x: " + deep + "\n",
		nested.String(), "a: |2\n  x\n", "\xff\xfe", "? a\n: b\n", "a: [&x 1]\n",
	} {
		if v, err := Parse([]byte(in)); err == nil {
			t.Errorf("%q: want error, got %#v", in, v)
		}
	}
}

func FuzzParse(f *testing.F) {
	for _, s := range []string{
		"name: deploy\n", "a:\n  - b\n  - c: d\n    e: [1, {x: y}]\n", "d: |\n  x\n  y\n", "- - a\n- 'b'\n",
		"a: \"x\\u0041\" # c\n", "a: >+\n  x\n\n", "[", "{a: [", "a: &x", "\t", "---\na: 1\n", "---",
	} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		_, _ = Parse(data)
	})
}

func FuzzFrontmatter(f *testing.F) {
	for _, s := range []string{"---\na: 1\n---\nbody", "---\r\na: 1\r\n...\r\n", "---", "x"} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		fm, ok := Frontmatter(data)
		if ok {
			_, _ = Parse(fm)
		} else if fm != nil {
			t.Fatal("fm set when not ok")
		}
	})
}
