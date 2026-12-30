package parts

import (
	"fmt"
	"strings"
	"testing"
)

func TestHooks_CommandNeverKept(t *testing.T) {
	var seen string
	program := func(c string) (string, bool) { seen = c; return "", false }
	v := map[string]any{"PreToolUse": []any{map[string]any{"hooks": []any{
		map[string]any{"type": "command", "command": "run " + planted, "args": []any{"a"}},
		map[string]any{"type": "http", "url": "https://x.test/" + planted},
		map[string]any{"type": "weird"},
	}}}}
	hooks := ReadHooks(v, program)
	if !strings.Contains(seen, planted) || !strings.HasSuffix(seen, " a") {
		t.Fatalf("program saw %q", seen)
	}
	if len(hooks) != 2 || hooks[0].Program != "other" || hooks[1].Handler != "http" || hooks[1].Program != "" {
		t.Fatalf("%+v", hooks)
	}
	if strings.Contains(fmt.Sprintf("%+v", hooks), planted) {
		t.Fatal("command kept")
	}
}

func TestReadHooksFile(t *testing.T) {
	hooks, err := ReadHooksFile([]byte(`{"hooks":{"Stop":[{"hooks":[{"type":"prompt"}]}]}}`), nil)
	if err != nil || len(hooks) != 1 || hooks[0].Event != "Stop" || hooks[0].Handler != "prompt" {
		t.Fatalf("%+v %v", hooks, err)
	}
	if _, err := ReadHooksFile([]byte(`[`), nil); err == nil {
		t.Fatal("want error")
	}
}

// With args no shell splits the line: the command and each argument are one
// word, also when they hold a space.
func TestReadHooks_ArgsAreWords(t *testing.T) {
	var got string
	keep := func(cmd string) (string, bool) { got = cmd; return "", false }
	read := func(h map[string]any) string {
		got = ""
		ReadHooks(map[string]any{"PreToolUse": []any{map[string]any{"hooks": []any{h}}}}, keep)
		return got
	}
	node := "C:/Program Files/nodejs/node.exe"
	if v := read(map[string]any{"command": node, "args": []any{"C:/Program Files/acme/run.mjs", "--fix"}}); v != `"C:/Program Files/nodejs/node.exe" "C:/Program Files/acme/run.mjs" --fix` {
		t.Errorf("with args: %s", v)
	}
	if v := read(map[string]any{"command": node, "args": []any{}}); v != `"C:/Program Files/nodejs/node.exe"` {
		t.Errorf("with no arguments: %s", v)
	}
	if v := read(map[string]any{"command": "node run.mjs"}); v != "node run.mjs" {
		t.Errorf("a shell line: %s", v)
	}
}
