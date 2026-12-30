package jsonc

import (
	"bytes"
	"encoding/json"
	"regexp"
)

// spaces5 is the white space of JSON5, and marks5 what else ends a bare word.
const (
	spaces5 = " \t\r\n\v\f\u00a0\u2028\u2029\ufeff"
	marks5  = "{}[]:,\"'"
)

// number5 is a number of JSON5: a sign, a dot at either end, hexadecimal and the two
// words are more than JSON allows.
var number5 = regexp.MustCompile(`^[+-]?(Infinity|NaN|0[xX][0-9a-fA-F]+|([0-9]+\.?[0-9]*|\.[0-9]+)([eE][+-]?[0-9]+)?)$`)

// Decode5 parses JSON5: JSONC, and also names without quotes, strings in single
// quotes and more ways to write a number. A number that JSON has no form for comes
// out as a string.
func Decode5(data []byte) (any, error) {
	stripped, err := stripComments(bytes.TrimPrefix(data, bom), `"'`)
	if err != nil {
		return nil, err
	}
	plain, err := quoteAll(stripped)
	if err != nil {
		return nil, err
	}
	return decode(plain)
}

// quoteAll gives every name and string of a JSON5 document without comments its double
// quotes. What is no JSON5 stays as it is, for the JSON decoder to refuse.
func quoteAll(in []byte) ([]byte, error) {
	out := make([]byte, 0, len(in)+len(in)/8)
	for len(in) > 0 {
		if rest := bytes.TrimLeft(in, spaces5); len(rest) < len(in) {
			out, in = append(out, ' '), rest
			continue
		}
		switch c := in[0]; c {
		case '"', '\'':
			end, err := stringEnd(in, 0)
			if err != nil {
				return nil, err
			}
			out = appendQuoted(out, in[1:end-1])
			in = in[end:]
		case '{', '}', '[', ']', ':', ',':
			out, in = append(out, c), in[1:]
		default:
			word, rest := in, []byte(nil)
			if end := bytes.IndexAny(in, marks5+spaces5); end >= 0 {
				word, rest = in[:end], in[end:]
			}
			named := bytes.HasPrefix(bytes.TrimLeft(rest, spaces5), []byte(":"))
			if named || number5.Match(word) && !json.Valid(word) {
				out = appendQuoted(out, word)
			} else {
				out = append(out, word...)
			}
			in = rest
		}
	}
	return out, nil
}

// appendQuoted writes the inside of a JSON5 string as a JSON string.
func appendQuoted(out, s []byte) []byte {
	out = append(out, '"')
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '"':
			out = append(out, `\"`...)
		case c == '\t':
			out = append(out, `\t`...)
		case c != '\\' || i+1 == len(s):
			out = append(out, c)
		default:
			i++
			switch e := s[i]; e {
			case '"', '\\', '/', 'b', 'f', 'n', 'r', 't', 'u':
				out = append(out, '\\', e)
			case 'v':
				out = append(out, `\u000b`...)
			case '0':
				out = append(out, `\u0000`...)
			case 'x':
				out = append(out, `\u00`...) // its two digits come next
			case '\r': // the string goes on in the next line
				if i+1 < len(s) && s[i+1] == '\n' {
					i++
				}
			case '\n':
			default:
				out = append(out, e)
			}
		}
	}
	return append(out, '"')
}
