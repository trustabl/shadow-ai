package mcpserver

import (
	"strings"
	"unicode"
)

// text is a string from outside that is ready to go out. Only limits.text makes
// one, so a field of this type cannot hold a string that was not cleaned.
type text string

// maxDepth is how deep an entry may nest. Entries of a real report go four deep.
const maxDepth = 10

// limits is how much one answer shows of what a report holds.
type limits struct {
	items int // the entries of one list
	runes int // the characters of one text
	// left counts what was left out, by the name of its list.
	left map[string]int
}

// text makes a string from outside ready to go out.
func (l *limits) text(s string) text {
	return text(clean(cut(s, l.runes)))
}

// list is text for a whole list, with no more entries than an answer shows.
func (l *limits) list(name string, all []string) []text {
	shown := all[:min(len(all), l.items)]
	l.leave(name, len(all)-len(shown))
	out := make([]text, len(shown))
	for i, s := range shown {
		out[i] = l.text(s)
	}
	return out
}

// value is text and list for any decoded JSON value. path names it, and so the
// lists inside it.
func (l *limits) value(path string, v any) any {
	return l.nested(path, v, maxDepth)
}

// nested is value for one that may still nest depth levels. A deeper one is cut
// there and counted.
func (l *limits) nested(path string, v any, depth int) any {
	switch v.(type) {
	case []any, map[string]any:
		if depth == 0 {
			l.leave(path, 1)
			return text("…")
		}
	}
	switch v := v.(type) {
	case string:
		return l.text(v)
	case []any:
		shown := v[:min(len(v), l.items)]
		l.leave(path, len(v)-len(shown))
		out := make([]any, len(shown))
		for i, e := range shown {
			out[i] = l.nested(path, e, depth-1)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(v))
		for name, e := range v {
			name := string(l.text(name))
			out[name] = l.nested(path+"."+name, e, depth-1)
		}
		return out
	}
	return v
}

func (l *limits) leave(name string, n int) {
	if n <= 0 {
		return
	}
	if l.left == nil {
		l.left = map[string]int{}
	}
	l.left[name] += n
}

// within is a fresh count under limits that are no wider than l's.
func (l *limits) within(items, runes int) *limits {
	return &limits{items: min(l.items, items), runes: min(l.runes, runes)}
}

// clean replaces each character that shows nothing or moves the text around it
// with a question mark: control and format characters, line separators, and the
// marks and fillers that can hide a message in a name. The one that asks for a
// colored emoji stays.
func clean(s string) string {
	return strings.Map(func(r rune) rune {
		if r != '\ufe0f' && unicode.In(r, unicode.Cc, unicode.Cf, unicode.Zl, unicode.Zp,
			unicode.Variation_Selector, unicode.Other_Default_Ignorable_Code_Point) {
			return '?'
		}
		return r
	}, s)
}

// cut shortens s to n characters, the last of them an ellipsis.
func cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	count, last := 0, 0
	for i := range s {
		count++
		if count == n {
			last = i
		}
		if count > n {
			return s[:last] + "…"
		}
	}
	return s
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
