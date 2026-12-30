package parts

import (
	"slices"
	"strings"

	"github.com/trustabl/shadow-ai/endpoint/internal/jsonc"
)

// HookForm is how a client writes its hooks. The zero value is Claude Code's
// form.
type HookForm struct {
	// Commands are the keys that can hold a handler's command, in the order the
	// client looks at them. Empty means "command" alone.
	Commands []string
	// Runs are the handler types the client runs. Empty means all of them.
	Runs []string
	// Grouped is true for a client that drops an entry with no "hooks" list.
	Grouped bool
	// Off holds the hooks a person switched off. A hook goes by its name, or by
	// its command when it has none.
	Off map[string]bool
	// Key is set for a client that knows a hook by its place: the event, the
	// place of the entry under it and the place of the hook in the entry.
	Key func(event string, entry, hook int) string
	// FileSwitch is true for a client whose hooks file can switch its own hooks
	// off, with "disableAllHooks".
	FileSwitch bool
}

// commandEvents are the events whose matcher is compared with the text of a
// command. It can hold a command line, so it is never kept.
var commandEvents = map[string]bool{"beforeShellExecution": true, "afterShellExecution": true}

// ReadHooks reads the value of a "hooks" key in Claude Code's form.
func ReadHooks(v any, program ProgramFunc) []Hook { return HookForm{}.Read(v, program) }

// Read reads the value of a "hooks" key: event names mapping to matcher
// groups ({matcher, hooks: [...]}), or to a flat list of handlers that hold
// their own matcher. Only command, http, mcp_tool, prompt and agent handlers
// are kept. A command (with its args) is passed to program and dropped.
func (f HookForm) Read(v any, program ProgramFunc) []Hook {
	m := asMap(v)
	var out []Hook
	for _, event := range sortedKeys(m) {
		var groups []any
		switch t := m[event].(type) {
		case []any:
			groups = t
		case map[string]any:
			groups = []any{t}
		}
		for i, g := range groups {
			gm := asMap(g)
			if gm == nil {
				continue
			}
			if inner, ok := gm["hooks"].([]any); ok {
				matcher := str(gm["matcher"])
				for j, h := range inner {
					if hook, ok := f.handlerHook(event, matcher, asMap(h), program); ok {
						if f.Key != nil {
							hook.Off = f.Off[f.Key(event, i, j)]
						}
						out = append(out, hook)
					}
				}
				continue
			}
			if f.Grouped {
				continue
			}
			if hook, ok := f.handlerHook(event, str(gm["matcher"]), gm, program); ok {
				out = append(out, hook)
			}
		}
	}
	return out
}

// command is the command a handler runs, by the client's own order of keys.
func (f HookForm) command(h map[string]any) (string, bool) {
	if len(f.Commands) == 0 {
		v, ok := h["command"]
		return str(v), ok
	}
	for _, key := range f.Commands {
		if v, ok := h[key]; ok {
			return str(v), true
		}
	}
	return "", false
}

func (f HookForm) handlerHook(event, matcher string, h map[string]any, program ProgramFunc) (Hook, bool) {
	if h == nil {
		return Hook{}, false
	}
	if commandEvents[event] {
		matcher = ""
	}
	typ := str(h["type"])
	cmd, hasCommand := f.command(h)
	if typ == "" && hasCommand {
		typ = "command"
	}
	if len(f.Runs) > 0 && !slices.Contains(f.Runs, typ) {
		return Hook{}, false
	}
	hook := Hook{Event: event, Handler: typ, Matcher: matcher}
	hook.Async, _ = h["async"].(bool)
	switch typ {
	case "command":
		// A hook written for another system only does nothing here.
		if len(f.Commands) > 0 && !hasCommand {
			return Hook{}, false
		}
		name := str(h["name"])
		if name == "" {
			name = cmd
		}
		hook.Off = f.Off[name]
		if args, ok := h["args"].([]any); ok {
			// With args no shell splits the line: each of them is one word.
			words := []string{word(cmd)}
			for _, a := range stringList(args) {
				words = append(words, word(a))
			}
			cmd = strings.Join(words, " ")
		}
		id, trustabl := "", false
		if program != nil {
			id, trustabl = program(cmd)
		}
		if id == "" {
			id = "other"
		}
		hook.Program, hook.Trustabl = id, trustabl
	case "http", "mcp_tool", "prompt", "agent":
	default:
		return Hook{}, false
	}
	return hook, true
}

// word quotes a value that holds a space, so that a command line keeps it as
// one word.
func word(s string) string {
	if !strings.ContainsAny(s, " \t") {
		return s
	}
	if strings.Contains(s, `"`) {
		return "'" + s + "'"
	}
	return `"` + s + `"`
}

// ReadHooksFile reads a hooks file: {"hooks": {...}}.
func ReadHooksFile(data []byte, program ProgramFunc) ([]Hook, error) {
	return HookForm{}.ReadFile(data, program)
}

// ReadFile reads a hooks file: {"hooks": {...}}. An empty one has no hook.
func (f HookForm) ReadFile(data []byte, program ProgramFunc) ([]Hook, error) {
	if jsonc.Blank(data) {
		return nil, nil
	}
	doc, err := decodeObject(data)
	if err != nil {
		return nil, err
	}
	hooks := f.Read(doc["hooks"], program)
	if off, _ := doc["disableAllHooks"].(bool); off && f.FileSwitch {
		for i := range hooks {
			hooks[i].Off = true
		}
	}
	return hooks, nil
}
