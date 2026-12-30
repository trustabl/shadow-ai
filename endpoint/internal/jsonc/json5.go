package jsonc

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode"
)

// lines5 are the ends of a line in JSON5, and marks5 ends a bare word, as white
// space does.
const (
	lines5 = "\n\r\u2028\u2029"
	marks5 = "{}[]:,\"'/"
)

// number5 is a number of JSON5: a sign, a dot at either end, hexadecimal and the two
// words are more than JSON allows.
var number5 = regexp.MustCompile(`^[+-]?(Infinity|NaN|0[xX][0-9a-fA-F]+|([0-9]+\.?[0-9]*|\.[0-9]+)([eE][+-]?[0-9]+)?)$`)

// Decode5 parses JSON5: JSONC, and also names without quotes, strings in single
// quotes and more ways to write a number. A number that JSON does not take comes out
// as a string.
func Decode5(data []byte) (any, error) {
	plain, err := toJSON(data)
	if err != nil {
		return nil, err
	}
	return decode(plain)
}

// toJSON drops the comments of a JSON5 document and gives every name and string its
// double quotes. What is no JSON5 stays as it is, for the JSON decoder to refuse.
func toJSON(in []byte) ([]byte, error) {
	out := make([]byte, 0, len(in)+len(in)/8)
	for {
		rest, err := skip5(in)
		if err != nil {
			return nil, err
		}
		if len(rest) < len(in) {
			out = append(out, ' ')
		}
		if in = rest; len(in) == 0 {
			return out, nil
		}
		switch c := in[0]; c {
		case '"', '\'':
			end, err := stringEnd(in, 0)
			if err != nil {
				return nil, err
			}
			out = appendQuoted(out, in[1:end-1])
			in = in[end:]
		case '{', '}', '[', ']', ':', ',', '/':
			out, in = append(out, c), in[1:]
		default:
			word := in
			if end := bytes.IndexFunc(in, func(r rune) bool { return space5(r) || strings.ContainsRune(marks5, r) }); end >= 0 {
				word = in[:end]
			}
			in = in[len(word):]
			next, err := skip5(in)
			if err != nil {
				return nil, err
			}
			named := bytes.HasPrefix(next, []byte(":"))
			if named || number5.Match(word) && json.Unmarshal(word, new(float64)) != nil {
				out = appendQuoted(out, word)
			} else {
				out = append(out, word...)
			}
		}
	}
}

// skip5 drops the white space and the comments that a piece of JSON5 starts with.
func skip5(in []byte) ([]byte, error) {
	for {
		in = bytes.TrimLeftFunc(in, space5)
		switch {
		case bytes.HasPrefix(in, []byte("//")):
			end := bytes.IndexAny(in, lines5)
			if end < 0 {
				return nil, nil
			}
			in = in[end:]
		case bytes.HasPrefix(in, []byte("/*")):
			_, rest, closed := bytes.Cut(in[2:], []byte("*/"))
			if !closed {
				return nil, errors.New("jsonc: unterminated block comment")
			}
			in = rest
		default:
			return in, nil
		}
	}
}

// space5 reports whether r is white space in JSON5.
func space5(r rune) bool {
	return strings.ContainsRune("\t\v\f\ufeff"+lines5, r) || unicode.Is(unicode.Zs, r)
}

// appendQuoted writes the inside of a JSON5 string as a JSON string. A line end that
// no backslash stands before stays, and JSON refuses it as JSON5 does.
func appendQuoted(out, s []byte) []byte {
	out = append(out, '"')
	for i := 0; i < len(s); i++ {
		c, rest := s[i], s[i+1:]
		switch {
		case c == '"':
			out = append(out, `\"`...)
		case c < ' ' && c != '\n' && c != '\r':
			out = fmt.Appendf(out, `\u%04x`, c)
		case c != '\\' || len(rest) == 0:
			out = append(out, c)
		case strings.IndexByte(`"\/bfnrtu`, rest[0]) >= 0:
			out = append(out, c, rest[0])
			i++
		case rest[0] == 'v':
			out = append(out, `\u000b`...)
			i++
		case rest[0] == '0':
			out = append(out, `\u0000`...)
			i++
		case rest[0] == 'x':
			out = append(out, `\u00`...) // its two digits come next
			i++
		default: // the string goes on in the next line, or the character stands for itself
			for _, end := range []string{"\r\n", "\n", "\r", "\u2028", "\u2029"} {
				if bytes.HasPrefix(rest, []byte(end)) {
					i += len(end)
					break
				}
			}
		}
	}
	return append(out, '"')
}
