package pseudonym

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// token is a run of letters or of digits in a text. danaSmith2 holds three.
type token struct {
	from, to int    // where it is in the text, in bytes
	fold     string // its letters in lower case with no accents
	letters  bool   // letters, or else digits
	capital  bool   // it starts with a capital letter
	random   bool   // it is part of an id that looks random
	taken    bool   // it is inside something already decided
}

// dense reports whether a letter is of a script that is written with no space
// between words. A name in it is mostly a part of something longer.
func dense(r rune) bool {
	return r >= 0x1100 && (unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul) || r == 'ー')
}

// split finds the tokens of s. A new one starts where letters turn into digits
// or back, where the script changes to or from a dense one, and at a capital
// letter as camelCase writes a word.
func split(s string) []token {
	var out []token
	type char struct {
		at    int
		r     rune
		upper bool
	}
	var run []char // the letters of a run, not yet cut into words
	chunk := 0     // the first token of the letters and digits with nothing between
	end := func(to int) {
		if len(run) == 0 {
			return
		}
		start := 0
		add := func(i, until int) {
			var b strings.Builder
			for _, c := range run[start:i] {
				b.WriteString(foldRune(c.r))
			}
			if b.Len() > 0 {
				out = append(out, token{from: run[start].at, to: until, fold: b.String(), letters: true, capital: run[start].upper})
			}
			start = i
		}
		for i := 1; i < len(run); i++ {
			lowerThenUpper := run[i].upper && !run[i-1].upper
			wordAfterCapitals := run[i].upper && run[i-1].upper && i+1 < len(run) && !run[i+1].upper
			if lowerThenUpper || wordAfterCapitals {
				add(i, run[i].at)
			}
		}
		add(len(run), to)
		run = run[:0]
	}
	digits := -1
	endDigits := func(to int) {
		if digits >= 0 {
			out = append(out, token{from: digits, to: to, fold: s[digits:to]})
			digits = -1
		}
	}
	endChunk := func() {
		if chunk < len(out) {
			markRandom(out[chunk:])
		}
		chunk = len(out)
	}
	for i, r := range s {
		switch {
		case r >= '0' && r <= '9':
			end(i)
			if digits < 0 {
				digits = i
			}
		case unicode.IsLetter(r):
			endDigits(i)
			if len(run) > 0 && dense(run[len(run)-1].r) != dense(r) {
				end(i)
			}
			run = append(run, char{i, r, unicode.IsUpper(r)})
		case unicode.IsMark(r) && len(run) > 0:
			// An accent written as a character of its own belongs to its letter.
			run = append(run, char{i, r, false})
		default:
			end(i)
			endDigits(i)
			endChunk()
		}
	}
	end(len(s))
	endDigits(len(s))
	endChunk()
	return out
}

// markRandom marks the tokens of a run of letters and digits that changes
// between capitals, small letters and digits as an id made at random does:
// 0Xx5g0000000SVCAGT. A name in it is chance, and the id is a vendor's.
func markRandom(run []token) {
	size := run[len(run)-1].to - run[0].from
	if size < 8 || len(run)*5 <= size*2 {
		return
	}
	for i := range run {
		run[i].random = true
	}
}

// squeeze is a name with nothing between its letters and digits, so every way to
// write dana.smith gives danasmith.
func squeeze(s string) string {
	var b strings.Builder
	for _, t := range split(s) {
		b.WriteString(t.fold)
	}
	return b.String()
}

// plainLetters gives a letter with an accent its plain spelling.
var plainLetters = func() map[rune]string {
	out := map[rune]string{}
	for plain, accented := range map[string]string{
		"a": "àáâãäåāăąǎǻạảấầẩẫậắằẳẵặ", "ae": "æ", "c": "çćĉċč", "d": "ďđð", "e": "èéêëēĕėęěẹẻẽếềểễệ",
		"g": "ĝğġģ", "h": "ĥħ", "i": "ìíîïĩīĭįıỉị", "j": "ĵ", "k": "ķ", "l": "ĺļľŀł", "n": "ñńņňŉ",
		"o": "òóôõöøōŏőơǒọỏốồổỗộớờởỡợ", "oe": "œ", "r": "ŕŗř", "s": "śŝşšș", "ss": "ß", "t": "ţťŧț", "th": "þ",
		"u": "ùúûüũūŭůűųưǔụủứừửữự", "w": "ŵ", "y": "ýÿŷỳỵỷỹ", "z": "źżž",
	} {
		for _, r := range accented {
			out[r] = plain
		}
	}
	return out
}()

// foldRune is a letter in lower case with no accent. An accent on its own is
// nothing.
func foldRune(r rune) string {
	if r < utf8.RuneSelf {
		if r >= 'A' && r <= 'Z' {
			r += 'a' - 'A'
		}
		return asciiLetters[r : r+1]
	}
	if unicode.IsMark(r) {
		return ""
	}
	r = unicode.ToLower(r)
	if plain, ok := plainLetters[r]; ok {
		return plain
	}
	return string(r)
}

// asciiLetters is every ASCII character in order, to cut a letter from.
var asciiLetters = func() string {
	b := make([]byte, utf8.RuneSelf)
	for i := range b {
		b[i] = byte(i)
	}
	return string(b)
}()
