// Package yamlite reads the small subset of YAML that the tool's inputs use:
// bot component definitions, kubeconfig files, GitHub workflow files and policy
// files. It is strict on purpose. Anything outside the subset is an error, never
// a guess, so a document is either read exactly or refused.
//
// A document comes back as map[string]any, []any, string or nil. Scalars stay
// strings as written ("true", "5"); null, ~ and an empty value are nil.
//
// Refused: anchors and aliases (ParseDoc takes them), tags, directives, a second
// document, tabs in indentation, duplicate keys, keys that are not scalars, and
// nesting deeper than MaxDepth. Plain and quoted scalars may wrap over several
// lines and are folded as YAML 1.2 says (one break becomes a space, an empty
// line a newline); inside flow collections they must stay on one line.
//
// Escapes in double-quoted values: \\ \" \/ \n \t \r \u and a line
// continuation are read. The other YAML escapes (\0 \a \b \e \f \v \N \_
// \L \P \x \U) are refused with an error, never read as wrong data. A
// trailing "..." document-end marker is accepted when only blank lines and
// comments follow it. Input larger than MaxInput is refused.
//
// Errors name a line and a construct, never a value, so a credential in the
// input cannot leak through an error.
package yamlite

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

var errUnterminated = errors.New("unterminated quoted value")

// MaxDepth is the deepest nesting Parse accepts. The outermost collection is
// depth 1.
const MaxDepth = 64

// MaxInput is the largest input Parse accepts, in bytes.
const MaxInput = 8 << 20

// Parse reads one document. Input that starts with { or [ (after spaces) is
// read as JSON, with numbers and booleans kept as their text.
func Parse(data []byte) (any, error) {
	return parse(data, &parser{})
}

// Doc is a document read by ParseDoc.
type Doc struct {
	// Root is the document, in the shape Parse gives.
	Root any

	mapLines map[uintptr]int
}

// Line returns the line, counted from 1, that a mapping of this document starts
// on. It returns 0 for a mapping it does not know, such as one read from JSON.
func (d *Doc) Line(m map[string]any) int {
	return d.mapLines[mapID(m)]
}

// mapID tells one mapping from another while both are in use.
func mapID(m map[string]any) uintptr { return reflect.ValueOf(m).Pointer() }

// ParseDoc reads one document as Parse does, with two additions for files that
// people write by hand: it takes anchors and aliases, and it keeps the line
// each mapping starts on.
//
// An alias stands for the value its anchor was put on, which must be written
// above it. The value is shared, not copied, so a small file can describe a very
// large tree: a caller that walks the document must limit how much it visits.
//
// Still refused: an anchor or alias on a key, inside a flow collection or alone
// on its own line, and the merge key <<.
func ParseDoc(data []byte) (*Doc, error) {
	p := &parser{anchors: map[string]any{}, mapLines: map[uintptr]int{}}
	root, err := parse(data, p)
	if err != nil {
		return nil, err
	}
	return &Doc{Root: root, mapLines: p.mapLines}, nil
}

func parse(data []byte, p *parser) (any, error) {
	if len(data) > MaxInput {
		return nil, fmt.Errorf("yamlite: input is larger than the %d byte limit", MaxInput)
	}
	if !utf8.Valid(data) {
		return nil, errors.New("yamlite: input is not valid UTF-8")
	}
	if bytes.IndexByte(data, 0) >= 0 {
		return nil, errors.New("yamlite: input holds a NUL byte")
	}
	s := strings.TrimPrefix(string(data), "\ufeff")
	if t := strings.TrimLeft(s, " \t\r\n"); t != "" && (t[0] == '{' || t[0] == '[') {
		return parseJSON(t)
	}
	return p.document(s)
}

// ---------------------------------------------------------------- JSON

func parseJSON(s string) (any, error) {
	dec := json.NewDecoder(strings.NewReader(s))
	dec.UseNumber()
	v, err := jsonValue(dec, 1)
	if err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errors.New("yamlite: data after the JSON value")
	}
	return v, nil
}

func jsonValue(dec *json.Decoder, depth int) (any, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, errors.New("yamlite: invalid JSON")
	}
	switch t := tok.(type) {
	case json.Delim:
		if depth > MaxDepth {
			return nil, errors.New("yamlite: nesting is too deep")
		}
		if t == '{' {
			m := map[string]any{}
			for dec.More() {
				kt, err := dec.Token()
				if err != nil {
					return nil, errors.New("yamlite: invalid JSON")
				}
				k, ok := kt.(string)
				if !ok {
					return nil, errors.New("yamlite: invalid JSON key")
				}
				if _, dup := m[k]; dup {
					return nil, errors.New("yamlite: duplicate key")
				}
				v, err := jsonValue(dec, depth+1)
				if err != nil {
					return nil, err
				}
				m[k] = v
			}
			if _, err := dec.Token(); err != nil {
				return nil, errors.New("yamlite: invalid JSON")
			}
			return m, nil
		}
		a := []any{}
		for dec.More() {
			v, err := jsonValue(dec, depth+1)
			if err != nil {
				return nil, err
			}
			a = append(a, v)
		}
		if _, err := dec.Token(); err != nil {
			return nil, errors.New("yamlite: invalid JSON")
		}
		return a, nil
	case string:
		return t, nil
	case json.Number:
		return t.String(), nil
	case bool:
		if t {
			return "true", nil
		}
		return "false", nil
	case nil:
		return nil, nil
	}
	return nil, errors.New("yamlite: invalid JSON")
}

// ---------------------------------------------------------------- YAML

type parser struct {
	lines []string
	pos   int // next line to read
	cur   int // line being parsed, for error messages

	// anchors holds the values read so far that have an anchor. It is nil when
	// anchors and aliases are refused.
	anchors map[string]any
	// mapLines holds the line each mapping starts on. It is nil when the caller
	// does not need them.
	mapLines map[uintptr]int
}

// mark notes that a mapping starts on a line, counted from 1.
func (p *parser) mark(m map[string]any, line int) {
	if p.mapLines != nil {
		p.mapLines[mapID(m)] = line
	}
}

type line struct {
	indent int
	text   string // without indentation or trailing blanks
}

func (p *parser) document(s string) (any, error) {
	// YAML ends a line at \r\n, at \n and at a \r alone.
	s = strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(s)
	lines := strings.Split(s, "\n")
	first := true
	for i, l := range lines {
		if first {
			if strings.TrimLeft(l, " \t") == "" || strings.HasPrefix(strings.TrimLeft(l, " \t"), "#") {
				continue
			}
			first = false
			if l[0] == '%' {
				return nil, fmt.Errorf("yamlite: line %d: directives are not supported", i+1)
			}
			if isDocStart(l) {
				rest := strings.TrimSpace(l[3:])
				if rest != "" && rest[0] != '#' {
					return nil, fmt.Errorf("yamlite: line %d: content after the document marker", i+1)
				}
				lines[i] = ""
			}
			continue
		}
		if isDocStart(l) {
			return nil, fmt.Errorf("yamlite: line %d: more than one document is not supported", i+1)
		}
		if isDocEnd(l) {
			if rest := strings.TrimSpace(l[3:]); rest != "" && rest[0] != '#' {
				return nil, fmt.Errorf("yamlite: line %d: content after the document marker", i+1)
			}
			for j := i + 1; j < len(lines); j++ {
				if t := strings.TrimSpace(lines[j]); t != "" && t[0] != '#' {
					return nil, fmt.Errorf("yamlite: line %d: more than one document is not supported", j+1)
				}
			}
			lines = lines[:i]
			break
		}
	}
	p.lines = lines
	_, ok, err := p.peek()
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, nil
	}
	v, err := p.parseNode(-1, 1)
	if err != nil {
		return nil, err
	}
	if _, ok, err := p.peek(); err != nil {
		return nil, err
	} else if ok {
		return nil, p.errf("unexpected content")
	}
	return v, nil
}

func isDocStart(l string) bool {
	return l == "---" || strings.HasPrefix(l, "--- ") || strings.HasPrefix(l, "---\t")
}

func isDocEnd(l string) bool {
	return l == "..." || strings.HasPrefix(l, "... ") || strings.HasPrefix(l, "...\t")
}

func (p *parser) errf(format string, a ...any) error {
	return fmt.Errorf("yamlite: line %d: %s", p.cur+1, fmt.Sprintf(format, a...))
}

func (p *parser) unsupported(c byte) error {
	switch c {
	case '&':
		return p.errf("anchors are not supported")
	case '*':
		return p.errf("aliases are not supported")
	case '!':
		return p.errf("tags are not supported")
	case '%':
		return p.errf("directives are not supported")
	}
	return p.errf("a reserved indicator starts this value")
}

// peek returns the next line that is not blank and not a comment, leaving pos
// on it.
func (p *parser) peek() (line, bool, error) {
	for p.pos < len(p.lines) {
		p.cur = p.pos
		l := p.lines[p.pos]
		t := strings.TrimLeft(l, " ")
		indent := len(l) - len(t)
		c := strings.TrimLeft(t, " \t")
		if c == "" || c[0] == '#' {
			p.pos++
			continue
		}
		if t[0] == '\t' {
			return line{}, false, p.errf("tabs are not allowed in indentation")
		}
		return line{indent, strings.TrimRight(t, " \t")}, true, nil
	}
	return line{}, false, nil
}

func isSeqLine(t string) bool {
	return t == "-" || strings.HasPrefix(t, "- ")
}

// parseNode reads the block node that starts on the next significant line.
// parent is the indent of the construct that owns it (-1 at the top).
func (p *parser) parseNode(parent, depth int) (any, error) {
	ln, ok, err := p.peek()
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, nil
	}
	if isSeqLine(ln.text) {
		if depth > MaxDepth {
			return nil, p.errf("nesting is too deep")
		}
		return p.parseSeq(ln.indent, depth)
	}
	if _, _, isKey, err := p.splitKey(ln.text); err != nil {
		return nil, err
	} else if isKey {
		if depth > MaxDepth {
			return nil, p.errf("nesting is too deep")
		}
		return p.parseMap(ln.indent, depth)
	}
	p.pos++
	return p.parseInline(ln.text, parent, depth)
}

func (p *parser) parseMap(n, depth int) (any, error) {
	m := map[string]any{}
	p.mark(m, p.pos+1)
	for {
		ln, ok, err := p.peek()
		if err != nil {
			return nil, err
		}
		if !ok || ln.indent < n {
			break
		}
		if ln.indent > n {
			return nil, p.errf("unexpected indentation")
		}
		if isSeqLine(ln.text) {
			return nil, p.errf("a sequence item where a key was expected")
		}
		key, rest, isKey, err := p.splitKey(ln.text)
		if err != nil {
			return nil, err
		}
		if !isKey {
			return nil, p.errf("expected a key")
		}
		if _, dup := m[key]; dup {
			return nil, p.errf("duplicate key")
		}
		if p.anchors != nil && key == "<<" {
			return nil, p.errf("merge keys are not supported")
		}
		p.pos++
		v, err := p.parseValue(rest, n, depth+1, true)
		if err != nil {
			return nil, err
		}
		m[key] = v
	}
	return m, nil
}

func (p *parser) parseSeq(n, depth int) (any, error) {
	seq := []any{}
	for {
		ln, ok, err := p.peek()
		if err != nil {
			return nil, err
		}
		if !ok || ln.indent < n {
			break
		}
		if ln.indent > n {
			return nil, p.errf("unexpected indentation")
		}
		if !isSeqLine(ln.text) {
			break
		}
		after := ln.text[1:]
		rest := strings.TrimLeft(after, " ")
		col := n + 1 + (len(after) - len(rest))
		var v any
		if rest == "" || rest[0] == '#' {
			p.pos++
			v, err = p.parseValue("", n, depth+1, false)
		} else if p.anchors != nil && (rest[0] == '&' || rest[0] == '*') {
			p.pos++
			v, err = p.parseValue(rest, n, depth+1, false)
		} else {
			// Re-read the item as a line of its own at the item's column.
			p.lines[p.pos] = strings.Repeat(" ", col) + rest
			v, err = p.parseNode(n, depth+1)
		}
		if err != nil {
			return nil, err
		}
		seq = append(seq, v)
	}
	return seq, nil
}

// parseValue reads what follows "key:" or "-". rest is the text on the same
// line. parent is the indent of the owning map or sequence.
func (p *parser) parseValue(rest string, parent, depth int, seqAtParent bool) (any, error) {
	rest = strings.TrimLeft(rest, " \t")
	if p.anchors != nil && rest != "" && rest[0] == '&' {
		return p.anchored(rest, parent, depth, seqAtParent)
	}
	if rest != "" && rest[0] != '#' {
		return p.parseInline(rest, parent, depth)
	}
	ln, ok, err := p.peek()
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, nil
	}
	if ln.indent > parent {
		return p.parseNode(parent, depth)
	}
	if seqAtParent && ln.indent == parent && isSeqLine(ln.text) {
		return p.parseSeq(parent, depth)
	}
	return nil, nil
}

// anchored reads a value that starts with an anchor, and keeps it for the
// aliases below it. The value is kept only once it is complete, so it cannot
// hold itself.
func (p *parser) anchored(text string, parent, depth int, seqAtParent bool) (any, error) {
	name, rest, ok := cutAnchorName(text[1:])
	if !ok {
		return nil, p.errf("a bad anchor name")
	}
	rest = strings.TrimLeft(rest, " \t")
	if rest != "" && (rest[0] == '&' || rest[0] == '*') {
		return nil, p.errf("an anchor on another anchor or on an alias")
	}
	v, err := p.parseValue(rest, parent, depth, seqAtParent)
	if err != nil {
		return nil, err
	}
	p.anchors[name] = v
	return v, nil
}

// alias returns the value an alias stands for.
func (p *parser) alias(text string) (any, error) {
	name, rest, ok := cutAnchorName(text[1:])
	if !ok {
		return nil, p.errf("a bad alias name")
	}
	if !endOfValue(rest) {
		return nil, p.errf("unexpected content after an alias")
	}
	v, ok := p.anchors[name]
	if !ok {
		return nil, p.errf("an alias with no anchor above it")
	}
	return v, nil
}

// cutAnchorName splits the name of an anchor or alias from what follows it.
func cutAnchorName(s string) (name, rest string, ok bool) {
	name = s
	if i := strings.IndexAny(s, " \t"); i >= 0 {
		name, rest = s[:i], s[i:]
	}
	return name, rest, name != "" && !strings.ContainsAny(name, "[]{},")
}

// splitKey reports whether t is a "key: value" line.
func (p *parser) splitKey(t string) (key, rest string, ok bool, err error) {
	switch t[0] {
	case '&', '*', '!', '%', '@', '`':
		return "", "", false, p.unsupported(t[0])
	case '[', '{', '|', '>':
		return "", "", false, nil
	case '-':
		if len(t) > 1 && t[1] == '\t' {
			return "", "", false, p.errf("a tab follows the sequence dash")
		}
	case '?':
		if len(t) == 1 || t[1] == ' ' {
			return "", "", false, p.errf("a key that is not a scalar")
		}
	case '"', '\'':
		var k string
		var end int
		var e error
		if t[0] == '"' {
			k, end, e = parseDouble(t)
		} else {
			k, end, e = parseSingle(t)
		}
		if e == errUnterminated {
			return "", "", false, nil
		}
		if e != nil {
			return "", "", false, p.errf("%v", e)
		}
		r := strings.TrimLeft(t[end:], " \t")
		if r != "" && r[0] == ':' && (len(r) == 1 || r[1] == ' ' || r[1] == '\t') {
			return k, r[1:], true, nil
		}
		return "", "", false, nil
	}
	for i := 0; i < len(t); i++ {
		c := t[i]
		if c == '#' && i > 0 && (t[i-1] == ' ' || t[i-1] == '\t') {
			return "", "", false, nil
		}
		if c == ':' && (i+1 == len(t) || t[i+1] == ' ' || t[i+1] == '\t') {
			k := strings.TrimRight(t[:i], " \t")
			if k == "" {
				return "", "", false, p.errf("an empty key")
			}
			return k, t[i+1:], true, nil
		}
	}
	return "", "", false, nil
}

func isNull(s string) bool {
	switch s {
	case "", "~", "null", "Null", "NULL":
		return true
	}
	return false
}

// endOfValue checks that only blanks or a comment follow a value on its line.
func endOfValue(s string) bool {
	t := strings.TrimLeft(s, " \t")
	if t == "" {
		return true
	}
	return t[0] == '#' && len(t) < len(s)
}

// parseInline reads a value written on a single line (already consumed).
func (p *parser) parseInline(text string, parent, depth int) (any, error) {
	text = strings.TrimLeft(text, " \t")
	if p.anchors != nil && text[0] == '*' {
		return p.alias(text)
	}
	switch text[0] {
	case '&', '*', '!', '%', '@', '`':
		return nil, p.unsupported(text[0])
	case '|', '>':
		return p.blockScalar(text, parent)
	case '[', '{':
		start := p.cur + 1
		joined, err := p.collectFlow(text)
		if err != nil {
			return nil, err
		}
		f := &flowParser{s: joined, line: start, mark: p.mark}
		v, err := f.value(depth)
		if err != nil {
			return nil, p.errf("%v", err)
		}
		f.skipWS()
		if f.i < len(f.s) {
			return nil, p.errf("unexpected content after a flow collection")
		}
		return v, nil
	case '"', '\'':
		var v string
		var end int
		joined, err := p.collectQuoted(text, parent)
		if err != nil {
			return nil, err
		}
		if text[0] == '"' {
			v, end, err = parseDouble(joined)
		} else {
			v, end, err = parseSingle(joined)
		}
		if err != nil {
			return nil, p.errf("%v", err)
		}
		if !endOfValue(joined[end:]) {
			return nil, p.errf("unexpected content after a quoted value")
		}
		return v, nil
	case '?':
		if len(text) == 1 || text[1] == ' ' {
			return nil, p.errf("a key that is not a scalar")
		}
	case '-':
		if len(text) > 1 && text[1] == ' ' {
			return nil, p.errf("a sequence item is not allowed here")
		}
	}
	text, commented := cutComment(text)
	if badPlain(text) {
		return nil, p.errf("a mapping value is not allowed here")
	}
	if !commented && parent >= 0 {
		var err error
		if text, err = p.continuePlain(text, parent); err != nil {
			return nil, err
		}
	}
	if isNull(text) {
		return nil, nil
	}
	return text, nil
}

// cutComment drops a trailing " #" comment and trailing blanks.
func cutComment(t string) (string, bool) {
	for i := 1; i < len(t); i++ {
		if t[i] == '#' && (t[i-1] == ' ' || t[i-1] == '\t') {
			return strings.TrimRight(t[:i], " \t"), true
		}
	}
	return strings.TrimRight(t, " \t"), false
}

func badPlain(t string) bool {
	return strings.Contains(t, ": ") || strings.Contains(t, ":\t") || strings.HasSuffix(t, ":")
}

// continuePlain folds the lines that continue a plain scalar. They must be
// indented more than parent.
func (p *parser) continuePlain(text string, parent int) (string, error) {
	var b strings.Builder
	b.WriteString(text)
	pending := 0
	for j := p.pos; j < len(p.lines); j++ {
		l := p.lines[j]
		tl := strings.TrimLeft(l, " \t")
		if tl == "" {
			pending++
			continue
		}
		if tl[0] == '#' || len(l)-len(strings.TrimLeft(l, " ")) <= parent {
			break
		}
		c, commented := cutComment(tl)
		if badPlain(c) {
			p.cur = j
			return "", p.errf("a mapping value is not allowed here")
		}
		if pending > 0 {
			b.WriteString(strings.Repeat("\n", pending))
		} else {
			b.WriteByte(' ')
		}
		b.WriteString(c)
		pending = 0
		p.pos = j + 1
		if commented {
			break
		}
	}
	return b.String(), nil
}

// collectQuoted joins the lines of a quoted scalar that starts with first, up
// to the line that closes it. Continuation lines must be indented more than
// parent.
func (p *parser) collectQuoted(first string, parent int) (string, error) {
	dbl := first[0] == '"'
	esc := false
	// scan reports whether the quote closes on this line.
	scan := func(l string, from int) bool {
		for i := from; i < len(l); i++ {
			c := l[i]
			if dbl {
				switch {
				case esc:
					esc = false
				case c == '\\':
					esc = true
				case c == '"':
					return true
				}
			} else if c == '\'' {
				if i+1 < len(l) && l[i+1] == '\'' {
					i++
					continue
				}
				return true
			}
		}
		return false
	}
	if scan(first, 1) {
		return first, nil
	}
	var b strings.Builder
	b.WriteString(first)
	for {
		if p.pos >= len(p.lines) {
			return "", p.errf("unterminated quoted value")
		}
		l := p.lines[p.pos]
		p.pos++
		if strings.TrimSpace(l) != "" && parent >= 0 && len(l)-len(strings.TrimLeft(l, " ")) <= parent {
			p.cur = p.pos - 1
			return "", p.errf("a quoted value continues at too low an indent")
		}
		b.WriteByte('\n')
		b.WriteString(l)
		if scan(l, 0) {
			return b.String(), nil
		}
	}
}

// ---------------------------------------------------------------- block scalars

func (p *parser) blockScalar(header string, parent int) (any, error) {
	folded := header[0] == '>'
	h := header[1:]
	var chomp byte
	digit := 0
	i := 0
	for i < len(h) {
		c := h[i]
		if c == '+' || c == '-' {
			if chomp != 0 {
				return nil, p.errf("bad block scalar header")
			}
			chomp = c
		} else if c >= '1' && c <= '9' {
			if digit != 0 {
				return nil, p.errf("bad block scalar header")
			}
			digit = int(c - '0')
		} else {
			break
		}
		i++
	}
	if i < len(h) && h[i] != ' ' && h[i] != '\t' {
		return nil, p.errf("bad block scalar header")
	}
	if r := strings.TrimLeft(h[i:], " \t"); r != "" && r[0] != '#' {
		return nil, p.errf("bad block scalar header")
	}

	base := parent
	if base < 0 {
		base = 0
	}
	minIndent := parent + 1
	if minIndent < 1 {
		minIndent = 1
	}
	ci := 0
	if digit > 0 {
		ci = base + digit
	} else {
		for j := p.pos; j < len(p.lines); j++ {
			l := p.lines[j]
			if strings.Trim(l, " ") == "" {
				continue
			}
			ind := len(l) - len(strings.TrimLeft(l, " "))
			if ind >= minIndent {
				ci = ind
			}
			break
		}
	}

	var body []string
	if ci > 0 {
		for p.pos < len(p.lines) {
			l := p.lines[p.pos]
			if strings.Trim(l, " ") == "" {
				if len(l) > ci {
					body = append(body, l[ci:])
				} else {
					body = append(body, "")
				}
				p.pos++
				continue
			}
			ind := len(l) - len(strings.TrimLeft(l, " "))
			if ind < ci {
				break
			}
			body = append(body, l[ci:])
			p.pos++
		}
	} else {
		for p.pos < len(p.lines) && strings.Trim(p.lines[p.pos], " ") == "" {
			body = append(body, "")
			p.pos++
		}
	}
	trailing := 0
	for len(body) > 0 && body[len(body)-1] == "" {
		trailing++
		body = body[:len(body)-1]
	}
	if len(body) == 0 {
		if chomp == '+' {
			return strings.Repeat("\n", trailing), nil
		}
		return "", nil
	}
	var text string
	if folded {
		text = fold(body)
	} else {
		text = strings.Join(body, "\n")
	}
	switch chomp {
	case '-':
		return text, nil
	case '+':
		return text + "\n" + strings.Repeat("\n", trailing), nil
	}
	return text + "\n", nil
}

func fold(body []string) string {
	var b strings.Builder
	prevSpecial := false
	pending := 0
	first := true
	for _, l := range body {
		if l == "" {
			pending++
			continue
		}
		special := l[0] == ' ' || l[0] == '\t'
		switch {
		case first:
			b.WriteString(strings.Repeat("\n", pending))
		case special || prevSpecial:
			b.WriteString("\n" + strings.Repeat("\n", pending))
		case pending > 0:
			b.WriteString(strings.Repeat("\n", pending))
		default:
			b.WriteByte(' ')
		}
		b.WriteString(l)
		prevSpecial = special
		pending = 0
		first = false
	}
	return b.String()
}

// ---------------------------------------------------------------- quoted scalars

// foldBreak folds the line break at s[i] and the empty lines after it. It
// returns the index of the first non-blank byte after them and the text the
// breaks stand for.
func foldBreak(s string, i int) (int, string) {
	n := 1
	j := i + 1
	for {
		k := j
		for k < len(s) && (s[k] == ' ' || s[k] == '\t') {
			k++
		}
		if k < len(s) && s[k] == '\n' {
			n++
			j = k + 1
			continue
		}
		j = k
		break
	}
	if n == 1 {
		return j, " "
	}
	return j, strings.Repeat("\n", n-1)
}

// trimBlanks drops trailing blanks from b, but not below keep bytes.
func trimBlanks(b *bytes.Buffer, keep int) {
	for b.Len() > keep {
		c := b.Bytes()[b.Len()-1]
		if c != ' ' && c != '\t' {
			return
		}
		b.Truncate(b.Len() - 1)
	}
}

// parseDouble reads a double-quoted scalar at the start of s and returns the
// value and the index just past the closing quote. Line breaks inside it fold.
func parseDouble(s string) (string, int, error) {
	var b bytes.Buffer
	keep := 0 // bytes written by escapes, which are never trimmed
	i := 1
	for i < len(s) {
		c := s[i]
		switch c {
		case '"':
			return b.String(), i + 1, nil
		case '\n':
			trimBlanks(&b, keep)
			j, out := foldBreak(s, i)
			b.WriteString(out)
			keep = b.Len()
			i = j
		case '\\':
			if i+1 >= len(s) {
				return "", 0, errUnterminated
			}
			e := s[i+1]
			i += 2
			switch e {
			case '\n':
				for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
					i++
				}
				continue
			case '"', '\\', '/':
				b.WriteByte(e)
			case 'n':
				b.WriteByte('\n')
			case 't':
				b.WriteByte('\t')
			case 'r':
				b.WriteByte('\r')
			case 'u':
				r, n, err := hex4(s[i:])
				if err != nil {
					return "", 0, err
				}
				i += n
				if utf16.IsSurrogate(r) {
					if r >= 0xDC00 || !strings.HasPrefix(s[i:], `\u`) {
						return "", 0, errors.New("bad surrogate in a quoted value")
					}
					r2, n2, err := hex4(s[i+2:])
					if err != nil {
						return "", 0, err
					}
					d := utf16.DecodeRune(r, r2)
					if d == utf8.RuneError {
						return "", 0, errors.New("bad surrogate in a quoted value")
					}
					i += 2 + n2
					r = d
				}
				b.WriteRune(r)
			default:
				return "", 0, errors.New("unsupported escape in a quoted value")
			}
			keep = b.Len()
		default:
			b.WriteByte(c)
			i++
		}
	}
	return "", 0, errUnterminated
}

func hex4(s string) (rune, int, error) {
	if len(s) < 4 {
		return 0, 0, errors.New("bad unicode escape")
	}
	var r rune
	for k := 0; k < 4; k++ {
		c := s[k]
		switch {
		case c >= '0' && c <= '9':
			r = r<<4 | rune(c-'0')
		case c >= 'a' && c <= 'f':
			r = r<<4 | rune(c-'a'+10)
		case c >= 'A' && c <= 'F':
			r = r<<4 | rune(c-'A'+10)
		default:
			return 0, 0, errors.New("bad unicode escape")
		}
	}
	return r, 4, nil
}

func parseSingle(s string) (string, int, error) {
	var b bytes.Buffer
	i := 1
	for i < len(s) {
		switch s[i] {
		case '\'':
			if i+1 < len(s) && s[i+1] == '\'' {
				b.WriteByte('\'')
				i += 2
				continue
			}
			return b.String(), i + 1, nil
		case '\n':
			trimBlanks(&b, 0)
			j, out := foldBreak(s, i)
			b.WriteString(out)
			i = j
		default:
			b.WriteByte(s[i])
			i++
		}
	}
	return "", 0, errUnterminated
}

// ---------------------------------------------------------------- flow collections

// collectFlow joins the lines of a flow collection that starts with first, up
// to the line that closes it.
func (p *parser) collectFlow(first string) (string, error) {
	var b strings.Builder
	depth := 0
	inS, inD, esc, comment := false, false, false, false
	var prev byte = ' ' // previous byte on the line, for comment detection
	var sig byte        // last significant byte outside quotes and comments
	scan := func(l string) {
		comment = false
		prev = ' '
		for i := 0; i < len(l); i++ {
			c := l[i]
			switch {
			case comment:
			case inD:
				if esc {
					esc = false
				} else if c == '\\' {
					esc = true
				} else if c == '"' {
					inD = false
					sig = c
				}
			case inS:
				if c == '\'' {
					inS = false
					sig = c
				}
			case c == '#' && (prev == ' ' || prev == '\t'):
				comment = true
			case c == '"' && (sig == 0 || strings.IndexByte("[{,:", sig) >= 0):
				inD = true
			case c == '\'' && (sig == 0 || strings.IndexByte("[{,:", sig) >= 0):
				inS = true
			default:
				if c == '[' || c == '{' {
					depth++
				} else if c == ']' || c == '}' {
					depth--
				}
				if c != ' ' && c != '\t' {
					sig = c
				}
			}
			prev = c
		}
	}
	b.WriteString(first)
	scan(first)
	for depth > 0 {
		if p.pos >= len(p.lines) {
			return "", p.errf("a flow collection is not closed")
		}
		l := p.lines[p.pos]
		p.pos++
		b.WriteByte('\n')
		b.WriteString(l)
		scan(l)
	}
	return b.String(), nil
}

type flowParser struct {
	s    string
	i    int
	line int                       // line of s[i], counted from 1
	mark func(map[string]any, int) // told where each mapping starts
}

func isWS(c byte) bool { return c == ' ' || c == '\t' || c == '\n' }

func (f *flowParser) skipWS() {
	for f.i < len(f.s) {
		c := f.s[f.i]
		if isWS(c) {
			if c == '\n' {
				f.line++
			}
			f.i++
			continue
		}
		if c == '#' && f.i > 0 && isWS(f.s[f.i-1]) {
			for f.i < len(f.s) && f.s[f.i] != '\n' {
				f.i++
			}
			continue
		}
		break
	}
}

func (f *flowParser) value(depth int) (any, error) {
	f.skipWS()
	if f.i >= len(f.s) {
		return nil, errors.New("a flow value is missing")
	}
	switch f.s[f.i] {
	case '[':
		if depth > MaxDepth {
			return nil, errors.New("nesting is too deep")
		}
		f.i++
		seq := []any{}
		for {
			f.skipWS()
			if f.i >= len(f.s) {
				return nil, errors.New("a flow sequence is not closed")
			}
			if f.s[f.i] == ']' {
				f.i++
				return seq, nil
			}
			v, err := f.value(depth + 1)
			if err != nil {
				return nil, err
			}
			seq = append(seq, v)
			f.skipWS()
			if f.i >= len(f.s) {
				return nil, errors.New("a flow sequence is not closed")
			}
			switch f.s[f.i] {
			case ',':
				f.i++
			case ']':
				f.i++
				return seq, nil
			default:
				return nil, errors.New("unexpected character in a flow sequence")
			}
		}
	case '{':
		if depth > MaxDepth {
			return nil, errors.New("nesting is too deep")
		}
		f.i++
		m := map[string]any{}
		f.mark(m, f.line)
		for {
			f.skipWS()
			if f.i >= len(f.s) {
				return nil, errors.New("a flow mapping is not closed")
			}
			if f.s[f.i] == '}' {
				f.i++
				return m, nil
			}
			if c := f.s[f.i]; c == '[' || c == '{' {
				return nil, errors.New("a key that is not a scalar")
			}
			key, _, err := f.scalar()
			if err != nil {
				return nil, err
			}
			f.skipWS()
			if f.i >= len(f.s) || f.s[f.i] != ':' {
				return nil, errors.New("a flow mapping key has no value")
			}
			f.i++
			f.skipWS()
			var v any
			if f.i < len(f.s) && f.s[f.i] != ',' && f.s[f.i] != '}' {
				v, err = f.value(depth + 1)
				if err != nil {
					return nil, err
				}
			}
			if _, dup := m[key]; dup {
				return nil, errors.New("duplicate key")
			}
			m[key] = v
			f.skipWS()
			if f.i >= len(f.s) {
				return nil, errors.New("a flow mapping is not closed")
			}
			switch f.s[f.i] {
			case ',':
				f.i++
			case '}':
				f.i++
				return m, nil
			default:
				return nil, errors.New("unexpected character in a flow mapping")
			}
		}
	}
	s, plain, err := f.scalar()
	if err != nil {
		return nil, err
	}
	if plain && isNull(s) {
		return nil, nil
	}
	return s, nil
}

// scalar reads a quoted or plain scalar inside a flow collection.
func (f *flowParser) scalar() (string, bool, error) {
	c := f.s[f.i]
	switch c {
	case '"', '\'':
		var v string
		var n int
		var err error
		if c == '"' {
			v, n, err = parseDouble(f.s[f.i:])
		} else {
			v, n, err = parseSingle(f.s[f.i:])
		}
		if err != nil {
			return "", false, err
		}
		if strings.Contains(f.s[f.i:f.i+n], "\n") {
			return "", false, errors.New("a quoted value spans lines")
		}
		f.i += n
		return v, false, nil
	case '&':
		return "", false, errors.New("anchors are not supported")
	case '*':
		return "", false, errors.New("aliases are not supported")
	case '!':
		return "", false, errors.New("tags are not supported")
	case '?':
		// Some readers take any ? here for the start of a key, others only one
		// with a blank after it.
		return "", false, errors.New("a key that is not a scalar")
	case '%', '@', '`', '|', '>':
		return "", false, errors.New("a reserved indicator starts this value")
	}
	start := f.i
	for f.i < len(f.s) {
		c := f.s[f.i]
		if c == ',' || c == '[' || c == ']' || c == '{' || c == '}' || c == '\n' {
			break
		}
		if c == ':' && (f.i+1 == len(f.s) || strings.IndexByte(" \t\n,[]{}", f.s[f.i+1]) >= 0) {
			break
		}
		if c == '#' && f.i > start && isWS(f.s[f.i-1]) {
			break
		}
		f.i++
	}
	t := strings.TrimRight(f.s[start:f.i], " \t")
	if t == "" {
		return "", false, errors.New("an empty flow value")
	}
	return t, true, nil
}
