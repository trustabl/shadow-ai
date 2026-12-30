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

// testProgram knows one program, by the first word of a command.
func testProgram(c string) (string, bool) {
	if strings.HasPrefix(c, "guard") {
		return "guard", true
	}
	return "", false
}

// TestHookForms reads the ways other clients write a hook. The program is
// matched on the command the client would run on that system.
func TestHookForms(t *testing.T) {
	flat := func(h map[string]any) map[string]any { return map[string]any{"preToolUse": []any{h}} }
	tests := []struct {
		name string
		form HookForm
		v    map[string]any
		want []Hook
	}{
		{"a flat handler keeps its own matcher", HookForm{},
			flat(map[string]any{"command": "guard check", "matcher": "Shell"}),
			[]Hook{{Event: "preToolUse", Handler: "command", Matcher: "Shell", Program: "guard", Trustabl: true}}},
		{"a matcher that is a command is dropped", HookForm{},
			map[string]any{"beforeShellExecution": []any{map[string]any{"command": "guard check", "matcher": planted}}},
			[]Hook{{Event: "beforeShellExecution", Handler: "command", Program: "guard", Trustabl: true}}},
		{"the first key that is set is the command", HookForm{Commands: []string{"powershell", "command"}},
			flat(map[string]any{"bash": "guard check", "powershell": "log.ps1"}),
			[]Hook{{Event: "preToolUse", Handler: "command", Program: "other"}}},
		{"the fallback key", HookForm{Commands: []string{"powershell", "command"}},
			flat(map[string]any{"bash": "log.sh", "command": "guard check"}),
			[]Hook{{Event: "preToolUse", Handler: "command", Program: "guard", Trustabl: true}}},
		{"a hook with no command for this system", HookForm{Commands: []string{"powershell", "command"}},
			flat(map[string]any{"type": "command", "bash": "guard check"}), nil},
		{"a type the client does not run", HookForm{Runs: []string{"command"}},
			flat(map[string]any{"type": "prompt", "prompt": planted}), nil},
		{"a background hook", HookForm{},
			flat(map[string]any{"command": "guard check", "async": true}),
			[]Hook{{Event: "preToolUse", Handler: "command", Program: "guard", Trustabl: true, Async: true}}},
		{"an entry with no list of hooks", HookForm{Grouped: true}, flat(map[string]any{"command": "guard check"}), nil},
		{"off by its name", HookForm{Off: map[string]bool{"policy": true}},
			flat(map[string]any{"command": "guard check", "name": "policy"}),
			[]Hook{{Event: "preToolUse", Handler: "command", Program: "guard", Trustabl: true, Off: true}}},
		{"off by its command", HookForm{Off: map[string]bool{"guard check": true}},
			flat(map[string]any{"command": "guard check"}),
			[]Hook{{Event: "preToolUse", Handler: "command", Program: "guard", Trustabl: true, Off: true}}},
		{"a named hook is not off by its command", HookForm{Off: map[string]bool{"guard check": true}},
			flat(map[string]any{"command": "guard check", "name": "policy"}),
			[]Hook{{Event: "preToolUse", Handler: "command", Program: "guard", Trustabl: true}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := tt.form.Read(tt.v, testProgram)
			if fmt.Sprintf("%+v", got) != fmt.Sprintf("%+v", tt.want) {
				t.Errorf("got  %+v\nwant %+v", got, tt.want)
			}
		})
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
