package code

import (
	"bytes"
	"go/parser"
	"go/token"
	"path"
	"slices"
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

// scanImports returns the distinct frameworks that a source file imports, first seen
// first. An import in a comment, or in the text of a string, is none.
func scanImports(data []byte, language string, b *signatures.Bundle) []*signatures.Framework {
	if b == nil || language == "" {
		return nil
	}
	// Few files import a framework, so only one with a line that looks like it is read
	// the way its language reads it.
	if found := matchImports(data, data, data, language, b); found == nil {
		return nil
	}
	if language == "go" {
		return goImports(data, b)
	}
	text, code := readCode(data, language)
	return matchImports(data, text, code, language, b)
}

// matchImports returns the frameworks on the import lines of a source file, given
// line for line as it is and as readCode gives it: code tells an import from a string,
// and text holds the name of the package.
func matchImports(data, text, code []byte, language string, b *signatures.Bundle) []*signatures.Framework {
	var out []*signatures.Framework
	raw, lines := bytes.Split(data, []byte("\n")), bytes.Split(text, []byte("\n"))
	for i, line := range bytes.Split(code, []byte("\n")) {
		from := importLine(lines[i])
		if !importCandidate(language, importLine(line)) {
			if from = importCall(language, importLine(raw[i])); from == "" {
				continue
			}
		}
		if f, ok := b.FrameworkByImport(language, from); ok && !slices.Contains(out, f) {
			out = append(out, f)
		}
	}
	return out
}

// importCall is the part of a JavaScript line before a comment, when it loads a package
// with a call. Such a call can come after the text of a page, in which a lone backtick or
// "/*" makes the rest of the file look like a string or a comment. An import statement
// comes before all that.
func importCall(language, line string) string {
	line, _, _ = strings.Cut(line, "//")
	t := strings.TrimSpace(line)
	if language != "javascript" || strings.HasPrefix(t, "*") || strings.HasPrefix(t, "/*") ||
		!strings.Contains(t, "import(") && !strings.Contains(t, "require(") {
		return ""
	}
	return line
}

// importLine is the part of a source line that is matched.
func importLine(line []byte) string {
	return strings.TrimSuffix(string(line[:min(len(line), importLineMax)]), "\r")
}

// goImports returns the frameworks that a Go file imports. A module's path is a plain
// string there, so only the file's grammar tells it from a string in the code. An error
// does not matter: of a file that is cut short the imports are read.
func goImports(data []byte, b *signatures.Bundle) []*signatures.Framework {
	file, _ := parser.ParseFile(token.NewFileSet(), "", data, parser.ImportsOnly)
	if file == nil {
		return nil
	}
	var out []*signatures.Framework
	for _, spec := range file.Imports {
		if f, ok := b.FrameworkByImport("go", spec.Path.Value); ok && !slices.Contains(out, f) {
			out = append(out, f)
		}
	}
	return out
}
