package code

import (
	"bufio"
	"path"
	"strings"

	"github.com/trustabl/shadow-ai/signatures"
)

// importLineMax is how much of one source line is matched.
const importLineMax = 4096

// importLanguage maps a file name to the language its import lines use.
func importLanguage(rel string) string {
	switch strings.ToLower(path.Ext(rel)) {
	case ".py":
		return "python"
	case ".js", ".jsx", ".mjs", ".cjs", ".ts", ".tsx", ".mts", ".cts":
		return "javascript"
	case ".go":
		return "go"
	case ".java", ".kt", ".kts":
		return "java"
	case ".cs":
		return "csharp"
	}
	return ""
}

// importCandidate is a cheap filter so only plausible lines reach the bundle.
func importCandidate(language, line string) bool {
	t := strings.TrimSpace(line)
	switch language {
	case "python":
		return strings.HasPrefix(t, "import ") || strings.HasPrefix(t, "from ")
	case "javascript":
		// The last line of an import written over several lines, and a line that
		// exports from a package, name it without the word import.
		return strings.Contains(line, "import") || strings.Contains(line, "require(") ||
			((strings.HasPrefix(t, "}") || strings.HasPrefix(t, "export ")) && strings.Contains(t, "from"))
	case "go":
		return strings.Contains(line, `"`)
	case "java":
		return strings.HasPrefix(t, "import ")
	case "csharp":
		return strings.HasPrefix(t, "using ") || strings.HasPrefix(t, "global using ")
	}
	return false
}

// scanImports returns the distinct frameworks imported in data, first seen first.
func scanImports(data []byte, language string, b *signatures.Bundle) []*signatures.Framework {
	if b == nil || language == "" {
		return nil
	}
	var out []*signatures.Framework
	seen := map[string]bool{}
	r := bufio.NewReaderSize(strings.NewReader(string(data)), 64<<10)
	var line []byte
	for {
		chunk, prefix, err := r.ReadLine()
		if err != nil {
			break
		}
		if len(line) < importLineMax {
			room := importLineMax - len(line)
			if len(chunk) > room {
				chunk = chunk[:room]
			}
			line = append(line, chunk...)
		}
		if prefix {
			continue
		}
		s := string(line)
		line = line[:0]
		if !importCandidate(language, s) {
			continue
		}
		if f, ok := b.FrameworkByImport(language, s); ok && !seen[f.ID] {
			seen[f.ID] = true
			out = append(out, f)
		}
	}
	return out
}
