// Package tomlish parses the subset of TOML 1.1 that agent tools use for their
// config files. Values come back as string, int64, float64, bool, []any and
// map[string]any; dates and times stay as their text. The input comes from
// files other accounts can write, so the parser never panics, refuses nesting
// past 64 levels and returns an error for anything it does not understand.
package tomlish

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// maxDepth bounds how deeply arrays and inline tables may nest.
const maxDepth = 64

// Table flags, kept per map so redefinition can be refused.
const (
	fImplicit uint8 = 1 << iota // created on the way to a deeper [header]
	fExplicit                   // defined by its own [header]
	fDotted                     // created by a dotted key
	fSealed                     // an inline table, closed to additions
)

type aotKey struct {
	parent uintptr
	key    string
}

type parser struct {
	s    []byte
	pos  int
	meta map[uintptr]uint8
	aot  map[aotKey]bool
}

// Parse reads a TOML document into nested maps.
func Parse(data []byte) (map[string]any, error) {
	data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
	if !utf8.Valid(data) {
		return nil, errors.New("toml: input is not valid UTF-8")
	}
	p := &parser{s: data, meta: map[uintptr]uint8{}, aot: map[aotKey]bool{}}
	root := map[string]any{}
	if err := p.document(root); err != nil {
		return nil, err
	}
	return root, nil
}

func (p *parser) errf(format string, a ...any) error {
	line := 1 + bytes.Count(p.s[:min(p.pos, len(p.s))], []byte{'\n'})
	return fmt.Errorf("toml: line %d: %s", line, fmt.Sprintf(format, a...))
}

func (p *parser) eof() bool { return p.pos >= len(p.s) }

func (p *parser) peek() byte {
	if p.pos < len(p.s) {
		return p.s[p.pos]
	}
	return 0
}

func (p *parser) hasPrefix(x string) bool {
	return bytes.HasPrefix(p.s[p.pos:], []byte(x))
}

func ptr(m map[string]any) uintptr { return reflect.ValueOf(m).Pointer() }

func (p *parser) document(root map[string]any) error {
	cur := root
	for {
		if err := p.skipBlank(); err != nil {
			return err
		}
		if p.eof() {
			return nil
		}
		if p.peek() == '[' {
			isAOT := p.hasPrefix("[[")
			p.pos++
			if isAOT {
				p.pos++
			}
			p.skipWS()
			parts, err := p.keyPath()
			if err != nil {
				return err
			}
			if !p.hasPrefix("]") {
				return p.errf("expected ] after table name")
			}
			p.pos++
			if isAOT {
				if !p.hasPrefix("]") {
					return p.errf("expected ]] after table name")
				}
				p.pos++
			}
			cur, err = p.openTable(root, parts, isAOT)
			if err != nil {
				return err
			}
		} else {
			parts, err := p.keyPath()
			if err != nil {
				return err
			}
			if p.peek() != '=' {
				return p.errf("expected = after key")
			}
			p.pos++
			p.skipWS()
			v, err := p.value(0)
			if err != nil {
				return err
			}
			if err := p.setKey(cur, parts, v); err != nil {
				return err
			}
		}
		if err := p.endLine(); err != nil {
			return err
		}
	}
}

func (p *parser) skipWS() {
	for p.pos < len(p.s) && (p.s[p.pos] == ' ' || p.s[p.pos] == '\t') {
		p.pos++
	}
}

// skipComment skips from a # to the end of the line (not consuming it).
func (p *parser) skipComment() error {
	for p.pos < len(p.s) {
		c := p.s[p.pos]
		if c == '\n' {
			return nil
		}
		if c == '\r' {
			if p.pos+1 < len(p.s) && p.s[p.pos+1] == '\n' {
				return nil
			}
			return p.errf("bare carriage return in comment")
		}
		if (c < 0x20 && c != '\t') || c == 0x7f {
			return p.errf("control character in comment")
		}
		p.pos++
	}
	return nil
}

// skipBlank skips whitespace, newlines and comments.
func (p *parser) skipBlank() error {
	for p.pos < len(p.s) {
		switch c := p.s[p.pos]; {
		case c == ' ' || c == '\t' || c == '\n':
			p.pos++
		case c == '\r' && p.pos+1 < len(p.s) && p.s[p.pos+1] == '\n':
			p.pos += 2
		case c == '#':
			if err := p.skipComment(); err != nil {
				return err
			}
		default:
			return nil
		}
	}
	return nil
}

// endLine requires the rest of the line to be blank or a comment.
func (p *parser) endLine() error {
	p.skipWS()
	if p.peek() == '#' && !p.eof() {
		if err := p.skipComment(); err != nil {
			return err
		}
	}
	switch {
	case p.eof():
		return nil
	case p.s[p.pos] == '\n':
		p.pos++
		return nil
	case p.hasPrefix("\r\n"):
		p.pos += 2
		return nil
	}
	return p.errf("unexpected text after value")
}

func (p *parser) keyPath() ([]string, error) {
	var parts []string
	for {
		p.skipWS()
		k, err := p.key()
		if err != nil {
			return nil, err
		}
		parts = append(parts, k)
		p.skipWS()
		if p.peek() == '.' && !p.eof() {
			p.pos++
			continue
		}
		return parts, nil
	}
}

func isBare(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-'
}

func (p *parser) key() (string, error) {
	if p.eof() {
		return "", p.errf("expected a key")
	}
	switch c := p.s[p.pos]; {
	case c == '"':
		return p.basicString()
	case c == '\'':
		return p.literalString()
	case isBare(c):
		start := p.pos
		for p.pos < len(p.s) && isBare(p.s[p.pos]) {
			p.pos++
		}
		return string(p.s[start:p.pos]), nil
	}
	return "", p.errf("expected a key")
}

// openTable handles a [header] or [[header]] and returns the table that the
// following key/value lines fill.
func (p *parser) openTable(root map[string]any, parts []string, isAOT bool) (map[string]any, error) {
	cur := root
	for _, part := range parts[:len(parts)-1] {
		switch next := cur[part].(type) {
		case nil:
			m := map[string]any{}
			p.meta[ptr(m)] = fImplicit
			cur[part] = m
			cur = m
		case map[string]any:
			if f := p.meta[ptr(next)]; f&(fImplicit|fExplicit) == 0 {
				return nil, p.errf("table %q cannot be extended", part)
			}
			cur = next
		case []any:
			if !p.aot[aotKey{ptr(cur), part}] || len(next) == 0 {
				return nil, p.errf("%q is not a table", part)
			}
			last, ok := next[len(next)-1].(map[string]any)
			if !ok {
				return nil, p.errf("%q is not a table", part)
			}
			cur = last
		default:
			return nil, p.errf("%q is already a value", part)
		}
	}
	name := parts[len(parts)-1]
	existing, found := cur[name]
	if isAOT {
		m := map[string]any{}
		p.meta[ptr(m)] = fExplicit
		if !found {
			cur[name] = []any{m}
			p.aot[aotKey{ptr(cur), name}] = true
			return m, nil
		}
		arr, ok := existing.([]any)
		if !ok || !p.aot[aotKey{ptr(cur), name}] {
			return nil, p.errf("%q is already defined", name)
		}
		cur[name] = append(arr, m)
		return m, nil
	}
	if !found {
		m := map[string]any{}
		p.meta[ptr(m)] = fExplicit
		cur[name] = m
		return m, nil
	}
	m, ok := existing.(map[string]any)
	if !ok || p.meta[ptr(m)] != fImplicit {
		return nil, p.errf("table %q is already defined", name)
	}
	p.meta[ptr(m)] = fExplicit
	return m, nil
}

// setKey stores v at the dotted path inside cur.
func (p *parser) setKey(cur map[string]any, parts []string, v any) error {
	for _, part := range parts[:len(parts)-1] {
		switch next := cur[part].(type) {
		case nil:
			m := map[string]any{}
			p.meta[ptr(m)] = fDotted
			cur[part] = m
			cur = m
		case map[string]any:
			if p.meta[ptr(next)] != fDotted {
				return p.errf("key %q is already a table", part)
			}
			cur = next
		default:
			return p.errf("key %q is already a value", part)
		}
	}
	name := parts[len(parts)-1]
	if _, dup := cur[name]; dup {
		return p.errf("duplicate key %q", name)
	}
	cur[name] = v
	return nil
}

func (p *parser) value(depth int) (any, error) {
	if p.eof() {
		return nil, p.errf("expected a value")
	}
	switch p.s[p.pos] {
	case '"':
		if p.hasPrefix(`"""`) {
			return p.multiBasic()
		}
		return p.basicString()
	case '\'':
		if p.hasPrefix(`'''`) {
			return p.multiLiteral()
		}
		return p.literalString()
	case '[':
		return p.array(depth + 1)
	case '{':
		return p.inlineTable(depth + 1)
	}
	return p.scalar()
}

func (p *parser) array(depth int) (any, error) {
	if depth > maxDepth {
		return nil, p.errf("nesting deeper than %d levels", maxDepth)
	}
	p.pos++ // [
	out := []any{}
	for {
		if err := p.skipBlank(); err != nil {
			return nil, err
		}
		if p.eof() {
			return nil, p.errf("unterminated array")
		}
		if p.s[p.pos] == ']' {
			p.pos++
			return out, nil
		}
		v, err := p.value(depth)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
		if err := p.skipBlank(); err != nil {
			return nil, err
		}
		switch p.peek() {
		case ',':
			p.pos++
		case ']':
		default:
			return nil, p.errf("expected , or ] in array")
		}
	}
}

func (p *parser) inlineTable(depth int) (any, error) {
	if depth > maxDepth {
		return nil, p.errf("nesting deeper than %d levels", maxDepth)
	}
	p.pos++ // {
	m := map[string]any{}
	for {
		if err := p.skipBlank(); err != nil {
			return nil, err
		}
		if p.eof() {
			return nil, p.errf("unterminated inline table")
		}
		if p.s[p.pos] == '}' {
			p.pos++
			p.meta[ptr(m)] = fSealed
			return m, nil
		}
		parts, err := p.keyPath()
		if err != nil {
			return nil, err
		}
		if p.peek() != '=' || p.eof() {
			return nil, p.errf("expected = after key")
		}
		p.pos++
		p.skipWS()
		v, err := p.value(depth)
		if err != nil {
			return nil, err
		}
		if err := p.setKey(m, parts, v); err != nil {
			return nil, err
		}
		if err := p.skipBlank(); err != nil {
			return nil, err
		}
		switch p.peek() {
		case ',':
			p.pos++
		case '}':
		default:
			return nil, p.errf("expected , or } in inline table")
		}
	}
}

func badControl(c byte) bool { return (c < 0x20 && c != '\t') || c == 0x7f }

func (p *parser) basicString() (string, error) {
	p.pos++ // opening quote
	var b strings.Builder
	for p.pos < len(p.s) {
		c := p.s[p.pos]
		switch {
		case c == '"':
			p.pos++
			return b.String(), nil
		case c == '\\':
			if err := p.escape(&b); err != nil {
				return "", err
			}
		case badControl(c):
			return "", p.errf("control character in string")
		default:
			b.WriteByte(c)
			p.pos++
		}
	}
	return "", p.errf("unterminated string")
}

func (p *parser) literalString() (string, error) {
	p.pos++
	start := p.pos
	for p.pos < len(p.s) {
		c := p.s[p.pos]
		if c == '\'' {
			s := string(p.s[start:p.pos])
			p.pos++
			return s, nil
		}
		if badControl(c) {
			return "", p.errf("control character in string")
		}
		p.pos++
	}
	return "", p.errf("unterminated string")
}

// escape decodes the escape sequence at p.pos (which holds the backslash).
func (p *parser) escape(b *strings.Builder) error {
	p.pos++
	if p.eof() {
		return p.errf("unterminated escape")
	}
	c := p.s[p.pos]
	p.pos++
	switch c {
	case 'b':
		b.WriteByte('\b')
	case 't':
		b.WriteByte('\t')
	case 'n':
		b.WriteByte('\n')
	case 'f':
		b.WriteByte('\f')
	case 'r':
		b.WriteByte('\r')
	case 'e':
		b.WriteByte('\x1b')
	case '"':
		b.WriteByte('"')
	case '\\':
		b.WriteByte('\\')
	case 'x', 'u', 'U':
		n := map[byte]int{'x': 2, 'u': 4, 'U': 8}[c]
		if p.pos+n > len(p.s) {
			return p.errf("short unicode escape")
		}
		r, err := strconv.ParseUint(string(p.s[p.pos:p.pos+n]), 16, 32)
		if err != nil || strings.ContainsAny(string(p.s[p.pos:p.pos+n]), "+-_") {
			return p.errf("bad unicode escape")
		}
		if r > 0x10FFFF || (r >= 0xD800 && r <= 0xDFFF) {
			return p.errf("unicode escape is not a scalar value")
		}
		p.pos += n
		b.WriteRune(rune(r))
	default:
		return p.errf("unknown escape \\%c", c)
	}
	return nil
}

// openMulti consumes the opening delimiter and one newline right after it.
func (p *parser) openMulti() {
	p.pos += 3
	if p.hasPrefix("\r\n") {
		p.pos += 2
	} else if p.hasPrefix("\n") {
		p.pos++
	}
}

func (p *parser) multiBasic() (string, error) {
	p.openMulti()
	var b strings.Builder
	for p.pos < len(p.s) {
		c := p.s[p.pos]
		switch {
		case c == '"':
			n := 0
			for p.pos+n < len(p.s) && p.s[p.pos+n] == '"' {
				n++
			}
			if n >= 3 {
				if n > 5 {
					return "", p.errf("too many quotes in string")
				}
				b.WriteString(strings.Repeat(`"`, n-3))
				p.pos += n
				return b.String(), nil
			}
			b.WriteString(strings.Repeat(`"`, n))
			p.pos += n
		case c == '\\':
			if p.lineEndingBackslash() {
				continue
			}
			if err := p.escape(&b); err != nil {
				return "", err
			}
		case c == '\r':
			if !p.hasPrefix("\r\n") {
				return "", p.errf("bare carriage return in string")
			}
			b.WriteByte('\n')
			p.pos += 2
		case c == '\n':
			b.WriteByte('\n')
			p.pos++
		case badControl(c):
			return "", p.errf("control character in string")
		default:
			b.WriteByte(c)
			p.pos++
		}
	}
	return "", p.errf("unterminated string")
}

// lineEndingBackslash handles a backslash that ends a line: it removes the
// newline and all whitespace up to the next token.
func (p *parser) lineEndingBackslash() bool {
	i := p.pos + 1
	for i < len(p.s) && (p.s[i] == ' ' || p.s[i] == '\t') {
		i++
	}
	if i < len(p.s) && p.s[i] == '\r' && i+1 < len(p.s) && p.s[i+1] == '\n' {
		i++
	}
	if i >= len(p.s) || p.s[i] != '\n' {
		return false
	}
	for i < len(p.s) && (p.s[i] == ' ' || p.s[i] == '\t' || p.s[i] == '\n' || p.s[i] == '\r') {
		i++
	}
	p.pos = i
	return true
}

func (p *parser) multiLiteral() (string, error) {
	p.openMulti()
	var b strings.Builder
	for p.pos < len(p.s) {
		c := p.s[p.pos]
		switch {
		case c == '\'':
			n := 0
			for p.pos+n < len(p.s) && p.s[p.pos+n] == '\'' {
				n++
			}
			if n >= 3 {
				if n > 5 {
					return "", p.errf("too many quotes in string")
				}
				b.WriteString(strings.Repeat("'", n-3))
				p.pos += n
				return b.String(), nil
			}
			b.WriteString(strings.Repeat("'", n))
			p.pos += n
		case c == '\r':
			if !p.hasPrefix("\r\n") {
				return "", p.errf("bare carriage return in string")
			}
			b.WriteByte('\n')
			p.pos += 2
		case c == '\n':
			b.WriteByte('\n')
			p.pos++
		case badControl(c):
			return "", p.errf("control character in string")
		default:
			b.WriteByte(c)
			p.pos++
		}
	}
	return "", p.errf("unterminated string")
}

var (
	reDate     = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
	reDateTime = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}[Tt ]\d{2}:\d{2}(:\d{2}(\.\d+)?)?([Zz]|[+-]\d{2}:\d{2})?$`)
	reTime     = regexp.MustCompile(`^\d{2}:\d{2}(:\d{2}(\.\d+)?)?$`)
	reDecInt   = regexp.MustCompile(`^[+-]?(0|[1-9](_?[0-9])*)$`)
	reFloat    = regexp.MustCompile(`^[+-]?(0|[1-9](_?[0-9])*)(\.[0-9](_?[0-9])*)?([eE][+-]?[0-9](_?[0-9])*)?$`)
)

func isTokenEnd(c byte) bool {
	switch c {
	case ' ', '\t', '\n', '\r', ',', ']', '}', '#':
		return true
	}
	return false
}

func (p *parser) token() string {
	start := p.pos
	for p.pos < len(p.s) && !isTokenEnd(p.s[p.pos]) {
		p.pos++
	}
	return string(p.s[start:p.pos])
}

func (p *parser) scalar() (any, error) {
	tok := p.token()
	if tok == "" {
		return nil, p.errf("expected a value")
	}
	switch tok {
	case "true":
		return true, nil
	case "false":
		return false, nil
	}
	// A date and time may be separated by a single space.
	if reDate.MatchString(tok) && p.pos+1 < len(p.s) && p.s[p.pos] == ' ' && p.s[p.pos+1] >= '0' && p.s[p.pos+1] <= '9' {
		save := p.pos
		p.pos++
		if rest := p.token(); reDateTime.MatchString(tok + " " + rest) {
			return tok + " " + rest, nil
		}
		p.pos = save
	}
	if reDate.MatchString(tok) || reDateTime.MatchString(tok) || reTime.MatchString(tok) {
		return tok, nil
	}
	if v, ok := parseNumber(tok); ok {
		return v, nil
	}
	return nil, p.errf("cannot read value %q", tok)
}

func parseNumber(tok string) (any, bool) {
	switch tok {
	case "inf", "+inf":
		return math.Inf(1), true
	case "-inf":
		return math.Inf(-1), true
	case "nan", "+nan", "-nan":
		return math.NaN(), true
	}
	for prefix, base := range map[string]int{"0x": 16, "0o": 8, "0b": 2} {
		if strings.HasPrefix(tok, prefix) {
			digits := tok[2:]
			if !validUnderscores(digits) {
				return nil, false
			}
			n, err := strconv.ParseInt(strings.ReplaceAll(digits, "_", ""), base, 64)
			if err != nil || strings.ContainsAny(digits, "+-") {
				return nil, false
			}
			return n, true
		}
	}
	if reDecInt.MatchString(tok) {
		n, err := strconv.ParseInt(strings.ReplaceAll(tok, "_", ""), 10, 64)
		if err != nil {
			return nil, false
		}
		return n, true
	}
	if reFloat.MatchString(tok) {
		f, err := strconv.ParseFloat(strings.ReplaceAll(tok, "_", ""), 64)
		if err != nil {
			return nil, false
		}
		return f, true
	}
	return nil, false
}

// validUnderscores checks that digits is non-empty and every underscore sits
// between two digits.
func validUnderscores(d string) bool {
	if d == "" || d[0] == '_' || d[len(d)-1] == '_' || strings.Contains(d, "__") {
		return false
	}
	return true
}
