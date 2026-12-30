package code

import (
	"encoding/json"
	"regexp"
	"slices"
	"sort"
	"strings"
)

const (
	maxServerNames = 64
	maxServerLabel = 128
)

// mcpServerNames returns the sorted server names an MCP client config holds
// under key. With types, only an entry whose "type" is one of them is a server.
// Only names are read, never commands, arguments or values. read is false when
// the format is not read or the file does not parse.
func mcpServerNames(data []byte, format, key string, types ...string) (names []string, read bool) {
	var raw []string
	switch format {
	case "json", "jsonc":
		if format == "jsonc" {
			data = stripJSONC(data)
		}
		var cur interface{}
		if err := json.Unmarshal(data, &cur); err != nil {
			return nil, false
		}
		nodes, ok := objectsAt(cur, strings.Split(key, "."))
		if !ok {
			return nil, false
		}
		for _, obj := range nodes {
			for n, v := range obj {
				if len(types) > 0 {
					entry, _ := v.(map[string]interface{})
					typ, _ := entry["type"].(string)
					if !slices.Contains(types, typ) {
						continue
					}
				}
				raw = append(raw, n)
			}
		}
	case "toml":
		if prefix, named := strings.CutSuffix(key, "*"); named {
			raw, read = tomlTableNames(string(data), prefix)
		} else {
			raw, read = tomlListNames(string(data), key)
		}
		if !read {
			return nil, false
		}
	default:
		return nil, false
	}
	seen := map[string]bool{}
	for _, n := range raw {
		if validLabel(n, maxServerLabel) && !seen[n] {
			seen[n] = true
			names = append(names, n)
		}
	}
	sort.Strings(names)
	if len(names) > maxServerNames {
		names = names[:maxServerNames]
	}
	return names, true
}

// objectsAt returns the objects at a path of names. A file may write the path as
// nested names or, as editor settings do, as one name with the dots in it. ok
// is false when something other than an object is in the way.
func objectsAt(node interface{}, path []string) (found []map[string]interface{}, ok bool) {
	obj, isObj := node.(map[string]interface{})
	if !isObj {
		return nil, false
	}
	if len(path) == 0 {
		return []map[string]interface{}{obj}, true
	}
	for i := 1; i <= len(path); i++ {
		if next, present := obj[strings.Join(path[:i], ".")]; present {
			more, ok := objectsAt(next, path[i:])
			if !ok {
				return nil, false
			}
			found = append(found, more...)
		}
	}
	return found, true
}

var (
	tomlEmptyList = regexp.MustCompile(`^\[\s*\]\s*(#.*)?$`)
	tomlPlainText = regexp.MustCompile(`^(?:"([^"\\]*)"|'([^']*)')\s*(?:#.*)?$`)
)

// tomlLines returns the lines of a TOML file that start a table or a key. The
// lines in the middle of a value are left out, so that nothing in a value is
// taken for either. whole is false when a value has no end.
func tomlLines(data string) (lines []string, whole bool) {
	var open tomlOpen
	for _, line := range strings.Split(data, "\n") {
		if open == (tomlOpen{}) {
			lines = append(lines, strings.TrimSpace(line))
		}
		open.read(line)
	}
	return lines, open == tomlOpen{}
}

// tomlOpen is what is still open where a line ends: the marks of a text over
// several lines, and the number of brackets.
type tomlOpen struct {
	text     string
	brackets int
}

func (o *tomlOpen) read(line string) {
	for n := 0; line != ""; line = line[n:] {
		n = 1
		switch c := line[0]; {
		case o.text != "" && strings.HasPrefix(line, o.text):
			// Of more than three marks in a row, the last three end the text.
			if len(o.text) == 1 || !strings.HasPrefix(line[3:], o.text[:1]) {
				n, o.text = len(o.text), ""
			}
		case o.text != "":
			if c == '\\' && o.text[0] == '"' {
				n = min(2, len(line)) // the next mark is part of the text
			}
		case c == '#':
			return
		case strings.HasPrefix(line, `"""`), strings.HasPrefix(line, `'''`):
			n, o.text = 3, line[:3]
		case c == '"', c == '\'':
			o.text = line[:1]
		case c == '[', c == '{':
			o.brackets++
		case c == ']', c == '}':
			o.brackets--
		}
	}
	if len(o.text) == 1 {
		o.text = "" // a text in single marks ends with its line
	}
}

// tomlListNames returns the name of every table in a list of tables, where each
// one starts with [[key]]. read is false when a value has no end, and for a list
// written in brackets that is not empty: it is not read.
func tomlListNames(data, key string) (names []string, read bool) {
	lines, whole := tomlLines(data)
	if !whole {
		return nil, false
	}
	top, inList := true, false
	for _, t := range lines {
		if strings.HasPrefix(t, "[") {
			head, _, _ := strings.Cut(strings.TrimPrefix(t, "[["), "]]")
			top, inList = false, strings.HasPrefix(t, "[[") && strings.TrimSpace(head) == key
			continue
		}
		k, v, _ := strings.Cut(t, "=")
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		if top && k == key && !tomlEmptyList.MatchString(v) {
			return nil, false
		}
		if m := tomlPlainText.FindStringSubmatch(v); inList && k == "name" && m != nil {
			names = append(names, m[1]+m[2])
		}
	}
	return names, true
}

// tomlTableNames returns the first name segment after prefix in every table
// header such as [prefix.name] or [prefix."name".sub]. read is false when a
// value has no end.
func tomlTableNames(data, prefix string) (out []string, read bool) {
	lines, whole := tomlLines(data)
	if !whole {
		return nil, false
	}
	for _, t := range lines {
		if !strings.HasPrefix(t, "[") || strings.HasPrefix(t, "[[") {
			continue
		}
		end := strings.Index(t, "]")
		if end < 0 {
			continue
		}
		h := strings.TrimSpace(t[1:end])
		if !strings.HasPrefix(h, prefix) {
			continue
		}
		rest := h[len(prefix):]
		var name string
		if strings.HasPrefix(rest, `"`) || strings.HasPrefix(rest, `'`) {
			q := rest[:1]
			e := strings.Index(rest[1:], q)
			if e < 0 {
				continue
			}
			name = rest[1 : 1+e]
		} else {
			e := strings.IndexAny(rest, ". ")
			if e < 0 {
				e = len(rest)
			}
			name = rest[:e]
		}
		if name != "" {
			out = append(out, name)
		}
	}
	return out, true
}

// stripJSONC removes comments and trailing commas outside strings.
func stripJSONC(in []byte) []byte {
	noComments := make([]byte, 0, len(in))
	inStr, esc := false, false
	for i := 0; i < len(in); i++ {
		c := in[i]
		if inStr {
			noComments = append(noComments, c)
			if esc {
				esc = false
			} else if c == '\\' {
				esc = true
			} else if c == '"' {
				inStr = false
			}
			continue
		}
		switch {
		case c == '"':
			inStr = true
			noComments = append(noComments, c)
		case c == '/' && i+1 < len(in) && in[i+1] == '/':
			for i < len(in) && in[i] != '\n' {
				i++
			}
			noComments = append(noComments, '\n')
		case c == '/' && i+1 < len(in) && in[i+1] == '*':
			i += 2
			for i+1 < len(in) && !(in[i] == '*' && in[i+1] == '/') {
				i++
			}
			i++
			noComments = append(noComments, ' ')
		default:
			noComments = append(noComments, c)
		}
	}
	out := make([]byte, 0, len(noComments))
	inStr, esc = false, false
	for i := 0; i < len(noComments); i++ {
		c := noComments[i]
		if inStr {
			out = append(out, c)
			if esc {
				esc = false
			} else if c == '\\' {
				esc = true
			} else if c == '"' {
				inStr = false
			}
			continue
		}
		if c == '"' {
			inStr = true
		}
		if c == ',' {
			j := i + 1
			for j < len(noComments) && (noComments[j] == ' ' || noComments[j] == '\t' || noComments[j] == '\n' || noComments[j] == '\r') {
				j++
			}
			if j < len(noComments) && (noComments[j] == '}' || noComments[j] == ']') {
				continue
			}
		}
		out = append(out, c)
	}
	return out
}
