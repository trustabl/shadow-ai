// Package yamlish parses the small subset of YAML that Markdown frontmatter
// and simple config files use: block mappings and sequences by indentation,
// one-line and multi-line flow collections, plain and quoted scalars, block
// scalars and comments. It refuses everything else (anchors, aliases, tags,
// extra documents, tab indentation, nesting deeper than 64 levels) with an
// error, and it never panics on hostile input.
package yamlish

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	maxDepth = 64
	maxInput = 4 << 20
)

type line struct {
	indent int
	text   string // content after the indentation, trailing blanks removed
	blank  bool   // whitespace only
	num    int    // 1-based line number
}

type parser struct {
	lines []line
	pos   int
}

// Parse reads one YAML document, which may start with a "---" line. Every scalar
// comes back as a string, a block mapping or flow mapping as map[string]any, a
// sequence as []any, and an empty value as nil. An empty document returns nil.
// Duplicate keys are an error.
func Parse(data []byte) (any, error) {
	if len(data) > maxInput {
		return nil, errors.New("yamlish: input too large")
	}
	if !utf8.Valid(data) {
		return nil, errors.New("yamlish: input is not valid UTF-8")
	}
	s := strings.TrimPrefix(string(data), "\xef\xbb\xbf")
	p := &parser{}
	started := false // a marker or content was seen, so another marker starts a second document
	for i, raw := range strings.Split(s, "\n") {
		raw = strings.TrimRight(raw, " \t\r")
		if raw == "" {
			p.lines = append(p.lines, line{blank: true, num: i + 1})
			continue
		}
		n := 0
		for n < len(raw) && raw[n] == ' ' {
			n++
		}
		if raw[n] == '\t' {
			return nil, fmt.Errorf("yamlish: line %d: tab in indentation", i+1)
		}
		text := raw[n:]
		if n == 0 && (text == "---" || strings.HasPrefix(text, "--- ")) {
			if rest := strings.TrimLeft(text[3:], " "); started || rest != "" && rest[0] != '#' {
				return nil, fmt.Errorf("yamlish: line %d: document marker inside the document", i+1)
			}
			started = true
			p.lines = append(p.lines, line{blank: true, num: i + 1})
			continue
		}
		started = started || text[0] != '#'
		p.lines = append(p.lines, line{indent: n, text: text, num: i + 1})
	}
	if _, ok := p.peek(); !ok {
		return nil, nil
	}
	v, err := p.parseBlock(-1, 0)
	if err != nil {
		return nil, err
	}
	if l, ok := p.peek(); ok {
		return nil, fmt.Errorf("yamlish: line %d: unexpected content", l.num)
	}
	return v, nil
}

// peek skips blank and comment-only lines and returns the next real line.
func (p *parser) peek() (*line, bool) {
	for p.pos < len(p.lines) {
		l := &p.lines[p.pos]
		if l.blank || l.text[0] == '#' {
			p.pos++
			continue
		}
		return l, true
	}
	return nil, false
}

func isSeqItem(t string) bool { return t == "-" || strings.HasPrefix(t, "- ") }

func (p *parser) parseBlock(parent, depth int) (any, error) {
	if depth > maxDepth {
		return nil, errors.New("yamlish: nesting too deep")
	}
	l, ok := p.peek()
	if !ok || l.indent <= parent {
		return nil, nil
	}
	if isSeqItem(l.text) {
		return p.parseSeq(l.indent, depth)
	}
	_, _, isKey, err := splitKey(l.text)
	if err != nil {
		return nil, fmt.Errorf("yamlish: line %d: %w", l.num, err)
	}
	if isKey {
		return p.parseMap(l.indent, depth)
	}
	p.pos++
	return p.parseInline(l.text, parent, depth, l.num)
}

func (p *parser) parseMap(indent, depth int) (any, error) {
	m := map[string]any{}
	for {
		l, ok := p.peek()
		if !ok || l.indent < indent {
			return m, nil
		}
		if l.indent > indent {
			return nil, fmt.Errorf("yamlish: line %d: bad indentation", l.num)
		}
		key, rest, isKey, err := splitKey(l.text)
		if err != nil {
			return nil, fmt.Errorf("yamlish: line %d: %w", l.num, err)
		}
		if !isKey {
			return nil, fmt.Errorf("yamlish: line %d: expected a key", l.num)
		}
		if _, dup := m[key]; dup {
			return nil, fmt.Errorf("yamlish: line %d: duplicate key", l.num)
		}
		num := l.num
		p.pos++
		var v any
		if rest == "" || rest[0] == '#' {
			nl, ok := p.peek()
			switch {
			case !ok:
			case nl.indent > indent:
				v, err = p.parseBlock(indent, depth+1)
			case nl.indent == indent && isSeqItem(nl.text):
				v, err = p.parseSeq(indent, depth+1)
			}
		} else {
			v, err = p.parseInline(rest, indent, depth+1, num)
		}
		if err != nil {
			return nil, err
		}
		m[key] = v
	}
}

func (p *parser) parseSeq(indent, depth int) (any, error) {
	if depth > maxDepth {
		return nil, errors.New("yamlish: nesting too deep")
	}
	out := []any{}
	for {
		l, ok := p.peek()
		if !ok || l.indent < indent {
			return out, nil
		}
		if l.indent > indent {
			return nil, fmt.Errorf("yamlish: line %d: bad indentation", l.num)
		}
		if !isSeqItem(l.text) {
			return out, nil
		}
		k := 1
		for k < len(l.text) && l.text[k] == ' ' {
			k++
		}
		rest := l.text[k:]
		var v any
		var err error
		switch {
		case rest == "" || rest[0] == '#':
			p.pos++
			nl, ok := p.peek()
			if ok && nl.indent > indent {
				v, err = p.parseBlock(indent, depth+1)
			}
		default:
			_, _, isKey, kerr := splitKey(rest)
			if kerr != nil {
				return nil, fmt.Errorf("yamlish: line %d: %w", l.num, kerr)
			}
			if isKey || isSeqItem(rest) {
				// Treat the rest of the line as a node that starts at its own column.
				l.indent += k
				l.text = rest
				v, err = p.parseBlock(indent, depth+1)
			} else {
				p.pos++
				v, err = p.parseInline(rest, indent, depth+1, l.num)
			}
		}
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
}

// scanner tracks quote and bracket state across the lines of one value, so a
// comment is only cut where it is a comment.
type scanner struct {
	flow     bool
	inS, inD bool
	depth    int
	prev     byte
}

// feed scans one line and returns where its comment starts (len(s) if none).
func (sc *scanner) feed(s string) int {
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case sc.inD:
			if c == '\\' {
				i++
			} else if c == '"' {
				sc.inD = false
				sc.prev = c
			}
		case sc.inS:
			if c == '\'' {
				if i+1 < len(s) && s[i+1] == '\'' {
					i++
				} else {
					sc.inS = false
					sc.prev = c
				}
			}
		default:
			switch {
			case c == '#' && (i == 0 || s[i-1] == ' ' || s[i-1] == '\t'):
				return i
			case c == '"' && sc.opens():
				sc.inD = true
			case c == '\'' && sc.opens():
				sc.inS = true
			case c == '[' || c == '{':
				if sc.flow {
					sc.depth++
				}
				sc.prev = c
			case c == ']' || c == '}':
				if sc.flow && sc.depth > 0 {
					sc.depth--
				}
				sc.prev = c
			case c == ' ' || c == '\t':
			default:
				sc.prev = c
			}
		}
	}
	return len(s)
}

func (sc *scanner) opens() bool {
	return sc.prev == 0 || (sc.flow && strings.IndexByte("[{,:", sc.prev) >= 0)
}

func (sc *scanner) incomplete() bool { return sc.inS || sc.inD || sc.depth > 0 }

// parseInline parses a value that starts on the current line (rest). The line
// has already been consumed. parent is the indent of the owning node.
func (p *parser) parseInline(rest string, parent, depth, num int) (any, error) {
	wrap := func(err error) error { return fmt.Errorf("yamlish: line %d: %w", num, err) }
	switch rest[0] {
	case '&', '*', '!':
		return nil, wrap(errors.New("anchors, aliases and tags are not supported"))
	case '|', '>':
		cut := (&scanner{}).feed(rest)
		v, err := p.blockScalar(strings.TrimRight(rest[:cut], " \t"), parent)
		if err != nil {
			return nil, wrap(err)
		}
		return v, nil
	case '"', '\'', '[', '{':
		sc := &scanner{flow: rest[0] == '[' || rest[0] == '{'}
		cut := sc.feed(rest)
		var sb strings.Builder
		sb.WriteString(strings.TrimRight(rest[:cut], " \t"))
		for sc.incomplete() {
			if p.pos >= len(p.lines) {
				return nil, wrap(errors.New("unterminated quote or bracket"))
			}
			l := p.lines[p.pos]
			p.pos++
			if l.blank {
				continue
			}
			if l.indent <= parent {
				return nil, wrap(errors.New("unterminated quote or bracket"))
			}
			cut := sc.feed(l.text)
			sb.WriteByte(' ')
			sb.WriteString(strings.TrimRight(l.text[:cut], " \t"))
		}
		text := strings.TrimSpace(sb.String())
		if sc.flow {
			f := &flowParser{s: text}
			v, err := f.value(depth)
			if err != nil {
				return nil, wrap(err)
			}
			f.skip()
			if f.i != len(f.s) {
				return nil, wrap(errors.New("unexpected text after flow collection"))
			}
			return v, nil
		}
		s, n, err := parseQuotedAt(text, 0)
		if err != nil {
			return nil, wrap(err)
		}
		if strings.TrimSpace(text[n:]) != "" {
			return nil, wrap(errors.New("unexpected text after quoted scalar"))
		}
		return s, nil
	}
	// Plain scalar, possibly folded over more-indented lines.
	cut := (&scanner{}).feed(rest)
	text := strings.TrimRight(rest[:cut], " \t")
	if err := checkPlain(text); err != nil {
		return nil, wrap(err)
	}
	if cut == len(rest) {
		var sb strings.Builder
		sb.WriteString(text)
		for {
			l, ok := p.peek()
			if !ok || l.indent <= parent {
				break
			}
			if _, _, isKey, _ := splitKey(l.text); isKey {
				return nil, wrap(errors.New("mapping value not allowed here"))
			}
			p.pos++
			c := (&scanner{}).feed(l.text)
			part := strings.TrimRight(l.text[:c], " \t")
			if err := checkPlainBody(part); err != nil {
				return nil, wrap(err)
			}
			sb.WriteByte(' ')
			sb.WriteString(part)
			if c != len(l.text) {
				break
			}
		}
		text = sb.String()
	}
	return text, nil
}

// checkPlain refuses plain scalars that YAML reserves or that hide a mapping.
func checkPlain(s string) error {
	if s == "" {
		return errors.New("empty value")
	}
	switch s[0] {
	case '&', '*', '!':
		return errors.New("anchors, aliases and tags are not supported")
	case '@', '`', '%':
		return errors.New("reserved indicator at start of a scalar")
	case '?':
		if len(s) == 1 || s[1] == ' ' {
			return errors.New("complex keys are not supported")
		}
	}
	return checkPlainBody(s)
}

func checkPlainBody(s string) error {
	if strings.Contains(s, ": ") || strings.HasSuffix(s, ":") {
		return errors.New("mapping value not allowed here")
	}
	return nil
}

// splitKey splits "key: rest". isKey is false when the line is not a mapping
// entry.
func splitKey(text string) (key, rest string, isKey bool, err error) {
	if text == "" {
		return "", "", false, nil
	}
	switch text[0] {
	case '"', '\'':
		s, n, qerr := parseQuotedAt(text, 0)
		if qerr != nil {
			return "", "", false, nil
		}
		j := n
		for j < len(text) && text[j] == ' ' {
			j++
		}
		if j < len(text) && text[j] == ':' && (j+1 == len(text) || text[j+1] == ' ') {
			return s, strings.TrimLeft(text[j+1:], " "), true, nil
		}
		return "", "", false, nil
	case '[', '{':
		return "", "", false, nil
	}
	for i := 0; i < len(text); i++ {
		if text[i] == ':' && (i+1 == len(text) || text[i+1] == ' ') {
			k := strings.TrimRight(text[:i], " ")
			if k == "" {
				return "", "", false, errors.New("empty key")
			}
			if cerr := checkPlain(k); cerr != nil {
				return "", "", false, cerr
			}
			return k, strings.TrimLeft(text[i+1:], " "), true, nil
		}
		if text[i] == '#' && i > 0 && text[i-1] == ' ' {
			break
		}
	}
	return "", "", false, nil
}

// blockScalar reads a | or > scalar whose header is hdr. Its lines must be
// indented deeper than parent.
func (p *parser) blockScalar(hdr string, parent int) (any, error) {
	folded := hdr[0] == '>'
	var chomp byte
	for i := 1; i < len(hdr); i++ {
		switch c := hdr[i]; c {
		case '+', '-':
			if chomp != 0 {
				return nil, errors.New("bad block scalar header")
			}
			chomp = c
		default:
			return nil, errors.New("unsupported block scalar header")
		}
	}
	start, end, ci := p.pos, p.pos, -1
	for end < len(p.lines) {
		l := p.lines[end]
		if l.blank {
			end++
			continue
		}
		if ci < 0 {
			if l.indent <= parent {
				break
			}
			ci = l.indent
		} else if l.indent < ci {
			break
		}
		end++
	}
	p.pos = end
	tb := 0
	for end-tb > start && p.lines[end-tb-1].blank {
		tb++
	}
	var body []string
	for _, l := range p.lines[start : end-tb] {
		if l.blank {
			body = append(body, "")
		} else {
			body = append(body, strings.Repeat(" ", l.indent-ci)+l.text)
		}
	}
	var sb strings.Builder
	if !folded {
		sb.WriteString(strings.Join(body, "\n"))
	} else {
		pending, prevMore := 0, false
		for _, ln := range body {
			if ln == "" {
				pending++
				continue
			}
			more := ln[0] == ' '
			switch {
			case sb.Len() == 0:
				sb.WriteString(strings.Repeat("\n", pending))
			case pending > 0 && (prevMore || more):
				sb.WriteString(strings.Repeat("\n", pending+1))
			case pending > 0:
				sb.WriteString(strings.Repeat("\n", pending))
			case prevMore || more:
				sb.WriteByte('\n')
			default:
				sb.WriteByte(' ')
			}
			sb.WriteString(ln)
			pending, prevMore = 0, more
		}
	}
	hasText := sb.Len() > 0
	switch chomp {
	case '-':
	case '+':
		if hasText {
			sb.WriteByte('\n')
		}
		sb.WriteString(strings.Repeat("\n", tb))
	default:
		if hasText {
			sb.WriteByte('\n')
		}
	}
	return sb.String(), nil
}

// parseQuotedAt reads the quoted scalar that starts at s[i] and returns its
// value and the index after the closing quote.
func parseQuotedAt(s string, i int) (string, int, error) {
	q := s[i]
	i++
	var sb strings.Builder
	for i < len(s) {
		c := s[i]
		if q == '\'' {
			if c == '\'' {
				if i+1 < len(s) && s[i+1] == '\'' {
					sb.WriteByte('\'')
					i += 2
					continue
				}
				return sb.String(), i + 1, nil
			}
			sb.WriteByte(c)
			i++
			continue
		}
		switch c {
		case '"':
			return sb.String(), i + 1, nil
		case '\\':
			if i+1 >= len(s) {
				return "", 0, errors.New("unterminated escape")
			}
			e := s[i+1]
			i += 2
			simple := map[byte]string{'n': "\n", 't': "\t", 'r': "\r", '0': "\x00", 'a': "\a", 'b': "\b", 'e': "\x1b", 'f': "\f", 'v': "\v", '"': "\"", '/': "/", '\\': "\\", ' ': " ", '\t': "\t"}
			if r, ok := simple[e]; ok {
				sb.WriteString(r)
				continue
			}
			var n int
			switch e {
			case 'x':
				n = 2
			case 'u':
				n = 4
			case 'U':
				n = 8
			default:
				return "", 0, errors.New("unknown escape")
			}
			if i+n > len(s) {
				return "", 0, errors.New("short escape")
			}
			v, err := strconv.ParseUint(s[i:i+n], 16, 32)
			if err != nil || !utf8.ValidRune(rune(v)) {
				return "", 0, errors.New("bad escape")
			}
			sb.WriteRune(rune(v))
			i += n
		default:
			sb.WriteByte(c)
			i++
		}
	}
	return "", 0, errors.New("unterminated quoted scalar")
}

// flowParser reads one-line (or joined) flow collections.
type flowParser struct {
	s string
	i int
}

func (f *flowParser) skip() {
	for f.i < len(f.s) && (f.s[f.i] == ' ' || f.s[f.i] == '\t') {
		f.i++
	}
}

func (f *flowParser) value(depth int) (any, error) {
	if depth > maxDepth {
		return nil, errors.New("nesting too deep")
	}
	f.skip()
	if f.i >= len(f.s) {
		return nil, errors.New("missing value")
	}
	switch f.s[f.i] {
	case '[':
		return f.seq(depth)
	case '{':
		return f.mapping(depth)
	case '"', '\'':
		v, n, err := parseQuotedAt(f.s, f.i)
		if err != nil {
			return nil, err
		}
		f.i = n
		return v, nil
	}
	return f.plain(false)
}

func (f *flowParser) plain(isKey bool) (string, error) {
	start := f.i
	for f.i < len(f.s) {
		c := f.s[f.i]
		if c == ',' || c == ']' || c == '}' {
			break
		}
		if c == '[' || c == '{' {
			return "", errors.New("unexpected bracket in plain scalar")
		}
		if isKey && c == ':' && (f.i+1 == len(f.s) || strings.IndexByte(" ,]}", f.s[f.i+1]) >= 0) {
			break
		}
		f.i++
	}
	t := strings.TrimSpace(f.s[start:f.i])
	if isKey {
		if t == "" {
			return "", errors.New("empty key")
		}
		if t[0] == '&' || t[0] == '*' || t[0] == '!' {
			return "", errors.New("anchors, aliases and tags are not supported")
		}
		return t, nil
	}
	if err := checkPlain(t); err != nil {
		return "", err
	}
	return t, nil
}

func (f *flowParser) seq(depth int) (any, error) {
	f.i++
	out := []any{}
	for {
		f.skip()
		if f.i >= len(f.s) {
			return nil, errors.New("unterminated flow sequence")
		}
		if f.s[f.i] == ']' {
			f.i++
			return out, nil
		}
		v, err := f.value(depth + 1)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
		f.skip()
		if f.i >= len(f.s) {
			return nil, errors.New("unterminated flow sequence")
		}
		switch f.s[f.i] {
		case ',':
			f.i++
		case ']':
		default:
			return nil, errors.New("unexpected text in flow sequence")
		}
	}
}

func (f *flowParser) mapping(depth int) (any, error) {
	f.i++
	out := map[string]any{}
	for {
		f.skip()
		if f.i >= len(f.s) {
			return nil, errors.New("unterminated flow mapping")
		}
		if f.s[f.i] == '}' {
			f.i++
			return out, nil
		}
		var key string
		if c := f.s[f.i]; c == '"' || c == '\'' {
			k, n, err := parseQuotedAt(f.s, f.i)
			if err != nil {
				return nil, err
			}
			key, f.i = k, n
		} else {
			k, err := f.plain(true)
			if err != nil {
				return nil, err
			}
			key = k
		}
		f.skip()
		if f.i >= len(f.s) || f.s[f.i] != ':' {
			return nil, errors.New("flow mapping key without a value")
		}
		f.i++
		f.skip()
		var v any
		if f.i < len(f.s) && f.s[f.i] != ',' && f.s[f.i] != '}' {
			val, err := f.value(depth + 1)
			if err != nil {
				return nil, err
			}
			v = val
		}
		if _, dup := out[key]; dup {
			return nil, errors.New("duplicate key")
		}
		out[key] = v
		f.skip()
		if f.i >= len(f.s) {
			return nil, errors.New("unterminated flow mapping")
		}
		switch f.s[f.i] {
		case ',':
			f.i++
		case '}':
		default:
			return nil, errors.New("unexpected text in flow mapping")
		}
	}
}
