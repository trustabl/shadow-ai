// Package jsonc decodes JSON with comments and trailing commas, the dialect
// that editors and agent tools write for their settings files, and JSON5. It
// strips the extras and hands the rest to encoding/json. Input comes from files
// other accounts can write, so it never panics and refuses nesting past 64 levels.
package jsonc

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// maxDepth bounds how deeply arrays and objects may nest.
const maxDepth = 64

var bom = []byte{0xEF, 0xBB, 0xBF}

// Blank reports whether a document holds nothing: no bytes, or only spaces and
// comments. Decode refuses it, as JSON does.
func Blank(data []byte) bool {
	data = bytes.TrimPrefix(data, bom)
	for {
		data = bytes.TrimLeft(data, " \t\r\n")
		switch {
		case len(data) == 0:
			return true
		case bytes.HasPrefix(data, []byte("//")):
			end := bytes.IndexAny(data, "\r\n")
			if end < 0 {
				return true
			}
			data = data[end:]
		case bytes.HasPrefix(data, []byte("/*")):
			var closed bool
			if _, data, closed = bytes.Cut(data[2:], []byte("*/")); !closed {
				return false
			}
		default:
			return false
		}
	}
}

// Decode parses JSONC. The result holds map[string]any, []any, string,
// float64, bool and nil, as encoding/json produces for an untyped target.
func Decode(data []byte) (any, error) {
	data = bytes.TrimPrefix(data, bom)
	stripped, err := stripComments(data, `"`)
	if err != nil {
		return nil, err
	}
	return decode(stripped)
}

// decode parses JSON that may still hold trailing commas.
func decode(in []byte) (any, error) {
	clean, err := dropTrailingCommas(in)
	if err != nil {
		return nil, err
	}
	var v any
	if err := json.Unmarshal(clean, &v); err != nil {
		return nil, fmt.Errorf("jsonc: %w", err)
	}
	return v, nil
}

// Object is Decode for a document whose top level must be an object.
func Object(data []byte) (map[string]any, error) {
	v, err := Decode(data)
	if err != nil {
		return nil, err
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, errors.New("jsonc: top level is not an object")
	}
	return m, nil
}

// stripComments replaces every // and /* */ comment outside a string with
// nothing (a line comment keeps its newline, a block comment becomes a space
// so tokens on either side stay apart). quotes holds what a string can open with.
func stripComments(in []byte, quotes string) ([]byte, error) {
	out := make([]byte, 0, len(in))
	for i := 0; i < len(in); {
		c := in[i]
		switch {
		case strings.IndexByte(quotes, c) >= 0:
			end, err := stringEnd(in, i)
			if err != nil {
				return nil, err
			}
			out = append(out, in[i:end]...)
			i = end
		case c == '/' && i+1 < len(in) && in[i+1] == '/':
			i += 2
			for i < len(in) && in[i] != '\n' {
				i++
			}
		case c == '/' && i+1 < len(in) && in[i+1] == '*':
			j := bytes.Index(in[i+2:], []byte("*/"))
			if j < 0 {
				return nil, errors.New("jsonc: unterminated block comment")
			}
			i += 2 + j + 2
			out = append(out, ' ')
		default:
			out = append(out, c)
			i++
		}
	}
	return out, nil
}

// stringEnd returns the index just past the string that opens at in[start].
func stringEnd(in []byte, start int) (int, error) {
	for i := start + 1; i < len(in); i++ {
		switch in[i] {
		case '\\':
			i++
		case in[start]:
			return i + 1, nil
		}
	}
	return 0, errors.New("jsonc: unterminated string")
}

// dropTrailingCommas removes a comma whose next significant byte closes an
// object or array, and checks the nesting depth on the way.
func dropTrailingCommas(in []byte) ([]byte, error) {
	out := make([]byte, 0, len(in))
	depth := 0
	for i := 0; i < len(in); {
		c := in[i]
		switch c {
		case '"':
			end, err := stringEnd(in, i)
			if err != nil {
				return nil, err
			}
			out = append(out, in[i:end]...)
			i = end
			continue
		case '{', '[':
			depth++
			if depth > maxDepth {
				return nil, fmt.Errorf("jsonc: nesting deeper than %d levels", maxDepth)
			}
		case '}', ']':
			depth--
		case ',':
			j := i + 1
			for j < len(in) && isSpace(in[j]) {
				j++
			}
			if j < len(in) && (in[j] == '}' || in[j] == ']') {
				i++
				continue
			}
		}
		out = append(out, c)
		i++
	}
	return out, nil
}

func isSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\r'
}
