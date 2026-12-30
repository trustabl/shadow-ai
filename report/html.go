package report

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/trustabl/shadow-ai/schema"
)

// The page is built from the files in html/: page.html holds the markup,
// with a marker for each part, and the style and the script are the listed
// files joined in order. Each part goes in once, as it is, so the policy's
// hashes are the hashes of the files.
//
//go:embed html
var assets embed.FS

var (
	cssFiles = []string{"html/base.css", "html/overview.css", "html/agents.css", "html/agent.css"}
	jsFiles  = []string{"html/core.js", "html/overview.js", "html/agents.js", "html/agent.js", "html/start.js"}
)

// The markers in page.html.
const (
	markPolicy = "{{POLICY}}"
	markStyle  = "{{STYLE}}"
	markData   = "{{DATA}}"
	markScript = "{{SCRIPT}}"
)

// shell is the page with its style, script and policy in place, and the
// data marker left for each report.
var shell = sync.OnceValues(func() (string, error) {
	read := func(name string) (string, error) {
		data, err := assets.ReadFile(name)
		// A browser reads every line end of a page as a line feed and hashes
		// the text it read, so the hashes are made from that text too: a
		// file checked out with Windows line ends still matches its hash.
		return lineFeeds(string(data)), err
	}
	page, err := read("html/page.html")
	if err != nil {
		return "", err
	}
	join := func(files []string) (string, error) {
		var b strings.Builder
		for _, f := range files {
			data, err := read(f)
			if err != nil {
				return "", err
			}
			b.WriteString(data)
			if !strings.HasSuffix(data, "\n") {
				b.WriteByte('\n')
			}
		}
		return b.String(), nil
	}
	style, err := join(cssFiles)
	if err != nil {
		return "", err
	}
	script, err := join(jsFiles)
	if err != nil {
		return "", err
	}
	// The files share one scope, so nothing they declare is global.
	script = "(function () {\n'use strict';\n" + script + "})();\n"
	for _, part := range []string{style, script} {
		for _, m := range []string{markPolicy, markStyle, markData, markScript} {
			if strings.Contains(part, m) {
				return "", fmt.Errorf("report: an HTML asset holds the marker %s", m)
			}
		}
		if strings.Contains(strings.ToLower(part), "</style") || strings.Contains(strings.ToLower(part), "</script") {
			return "", errors.New("report: an HTML asset would end its own element")
		}
	}
	policy := "default-src 'none'; script-src " + sourceHash(script) + "; style-src " + sourceHash(style) +
		"; img-src data:; base-uri 'none'; form-action 'none'"
	s := page
	for _, m := range []string{markPolicy, markStyle, markData, markScript} {
		if strings.Count(s, m) != 1 {
			return "", fmt.Errorf("report: page.html holds the marker %s %d times", m, strings.Count(s, m))
		}
	}
	s = strings.Replace(s, markPolicy, policy, 1)
	s = strings.Replace(s, markStyle, style, 1)
	s = strings.Replace(s, markScript, script, 1)
	return s, nil
})

// lineFeeds turns every carriage return and line feed pair, and every lone
// carriage return, into a line feed, as an HTML parser does.
func lineFeeds(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n")
}

// sourceHash is a policy source that allows exactly the inline text s.
func sourceHash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
}

// HTML returns the Agent Exposure Report: one page with its style, script
// and data inline. The data is the report as JSON writes it, beside the page
// data of p. Every character that could end the data block or be read as
// markup is escaped, and the page draws every value as text. A policy in the
// page allows its own style and script and nothing else, so it makes no
// request of any kind.
func HTML(r *schema.Report, p Page) ([]byte, error) {
	if r == nil {
		return nil, errors.New("report: no report to write")
	}
	page, err := shell()
	if err != nil {
		return nil, err
	}
	s := Sorted(r)
	body, err := s.Canonical()
	if err != nil {
		return nil, err
	}
	var data bytes.Buffer
	data.WriteString(`{"page":`)
	meta, err := json.Marshal(dataOf(s, p))
	if err != nil {
		return nil, err
	}
	data.Write(meta)
	data.WriteString(`,"report":`)
	if err := json.Compact(&data, body); err != nil {
		return nil, err
	}
	data.WriteString(`}`)
	before, after, _ := strings.Cut(page, markData)
	var out bytes.Buffer
	out.Grow(len(page) + data.Len() + data.Len()/16)
	out.WriteString(before)
	out.Write(escapeData(data.Bytes()))
	out.WriteString(after)
	return out.Bytes(), nil
}

// escapeData escapes, in JSON text, every character that could end a script
// element, start markup or end a line in old readers: <, >, &, U+2028 and
// U+2029. They only occur inside strings, where \u escapes mean the same.
func escapeData(b []byte) []byte {
	var out bytes.Buffer
	out.Grow(len(b) + len(b)/16)
	for i := 0; i < len(b); i++ {
		switch c := b[i]; {
		case c == '<' || c == '>' || c == '&':
			fmt.Fprintf(&out, `\u%04x`, c)
		case c == 0xE2 && i+2 < len(b) && b[i+1] == 0x80 && (b[i+2] == 0xA8 || b[i+2] == 0xA9):
			// U+2028 and U+2029, three bytes each in UTF-8.
			fmt.Fprintf(&out, `\u%04x`, 0x2000+int(b[i+2]-0x80))
			i += 2
		default:
			out.WriteByte(c)
		}
	}
	return out.Bytes()
}
