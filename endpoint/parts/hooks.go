package parts

import "strings"

// ReadHooks reads the value of a "hooks" key: event names mapping to matcher
// groups ({matcher, hooks: [...]}), or to a flat list of handlers. Only
// command, http, mcp_tool, prompt and agent handlers are kept. A command
// (with its args) is passed to program and dropped.
func ReadHooks(v any, program ProgramFunc) []Hook {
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
		for _, g := range groups {
			gm := asMap(g)
			if gm == nil {
				continue
			}
			if inner, ok := gm["hooks"].([]any); ok {
				matcher := str(gm["matcher"])
				for _, h := range inner {
					if hook, ok := handlerHook(event, matcher, asMap(h), program); ok {
						out = append(out, hook)
					}
				}
				continue
			}
			if hook, ok := handlerHook(event, "", gm, program); ok {
				out = append(out, hook)
			}
		}
	}
	return out
}

func handlerHook(event, matcher string, h map[string]any, program ProgramFunc) (Hook, bool) {
	if h == nil {
		return Hook{}, false
	}
	typ := str(h["type"])
	if typ == "" {
		if _, ok := h["command"]; ok {
			typ = "command"
		}
	}
	hook := Hook{Event: event, Handler: typ, Matcher: matcher}
	switch typ {
	case "command":
		cmd := str(h["command"])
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
	doc, err := decodeObject(data)
	if err != nil {
		return nil, err
	}
	return ReadHooks(doc["hooks"], program), nil
}
