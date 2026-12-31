package code

import (
	"bytes"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/trustabl/shadow-ai/internal/yamlite"
	"github.com/trustabl/shadow-ai/signatures"
)

// Control is a policy toolkit that holds the agents of one project.
type Control struct {
	// Mechanism is the control's name in a report.
	Mechanism string
	// Enforced says that the project's code has a call that stops what the policy
	// denies. Without it, nothing that was read stops anything.
	Enforced bool
	// Path is the file that shows it.
	Path string
}

// toolkitSign is one file that shows a policy toolkit: source code that imports
// it, a manifest that lists it, or a policy file.
type toolkitSign struct {
	kit  *signatures.PolicyToolkit
	path string
	// language is empty for a policy file, which works with any.
	language string
	// effects is what the calls in source code do.
	effects []string
	// lax marks a policy file that denies nothing, or that cannot be read.
	lax bool
}

// toolkitSigns holds what a repo shows of the bundle's policy toolkits.
type toolkitSigns struct {
	files []toolkitSign
	// folders are the folders with a project file.
	folders map[string]bool
	// projects holds the files by project, once every folder is known.
	projects map[string][]toolkitSign
}

// sideFolders hold code that stands beside the agents a team runs. Each folder
// inside one is on its own, so an example never counts for an agent.
var sideFolders = map[string]bool{
	"test": true, "tests": true, "__tests__": true, "testdata": true, "fixtures": true, "spec": true, "specs": true, "e2e": true,
	"mocks": true, "__mocks__": true,
	"example": true, "examples": true, "sample": true, "samples": true, "demo": true, "demos": true,
	"doc": true, "docs": true, "tutorial": true, "tutorials": true, "benchmark": true, "benchmarks": true,
}

// projectFiles make a folder a project, as a dependency manifest does. The scan
// reads no packages from them.
var projectFiles = map[string]bool{
	"setup.py": true, "setup.cfg": true, "environment.yml": true, "environment.yaml": true, "deno.json": true, "deno.jsonc": true,
}

// isProjectFile reports whether a file makes its folder a project.
func isProjectFile(rel string) bool { return isManifest(rel) || projectFiles[path.Base(rel)] }

// definition is a line that gives a function or a class its name.
var definition = regexp.MustCompile(`^\s*(?:(?:async|export|default|abstract)\s+)*(?:def|class|function)\b`)

// testFile matches the name of a source file that holds tests, without its
// extension.
var testFile = regexp.MustCompile(`(?i)^(?:conftest|tests?|test[_-].*|.*[._-](?:tests?|spec))$`)

// isTestFile reports whether a source file holds tests, by its name.
func isTestFile(rel string) bool {
	return testFile.MatchString(strings.TrimSuffix(path.Base(rel), path.Ext(rel)))
}

// addFolder notes the folder that a file makes a project.
func (s *toolkitSigns) addFolder(rel string) {
	if s.folders == nil {
		s.folders = map[string]bool{}
	}
	s.folders[path.Dir(manifestRoot(rel))] = true
}

// manifestRoot moves a list in a requirements folder up to the project it is
// for. Every other file is in its project already.
func manifestRoot(rel string) string {
	if dir := path.Dir(rel); path.Base(dir) == "requirements" && strings.EqualFold(path.Ext(rel), ".txt") {
		return dir
	}
	return rel
}

// addPackage notes a manifest that lists a toolkit's package.
func (s *toolkitSigns) addPackage(b *signatures.Bundle, fw *signatures.Framework, rel, language string) {
	if kit, ok := b.ToolkitForFramework(fw.ID); ok {
		s.files = append(s.files, toolkitSign{kit: kit, path: rel, language: language})
	}
}

// addCode notes source code that imports a toolkit, with what its calls do.
func (s *toolkitSigns) addCode(b *signatures.Bundle, fw *signatures.Framework, rel, language string, data []byte) {
	kit, ok := b.ToolkitForFramework(fw.ID)
	if !ok || isTestFile(rel) {
		return
	}
	sign := toolkitSign{kit: kit, path: rel, language: language}
	text, code := readCode(data, language)
	lines := bytes.Split(text, []byte("\n"))
	for i, line := range bytes.Split(code, []byte("\n")) {
		if definition.Match(line) {
			continue
		}
		effects := kit.Effects(language, string(line))
		// A mode is often a string, and a call never is.
		if slices.Contains(kit.Effects(language, string(lines[i])), signatures.EffectLogs) {
			effects = append(effects, signatures.EffectLogs)
		}
		for _, e := range effects {
			if !slices.Contains(sign.effects, e) {
				sign.effects = append(sign.effects, e)
			}
		}
	}
	s.files = append(s.files, sign)
}

// addPolicy notes a toolkit's policy file. One that cannot be read as YAML or
// JSON is known by the line with its key, and nothing says that it denies.
func (s *toolkitSigns) addPolicy(b *signatures.Bundle, rel string, data []byte) {
	switch path.Ext(strings.ToLower(rel)) {
	case ".yaml", ".yml", ".json":
	default:
		return
	}
	for i := range b.PolicyToolkits {
		kit := &b.PolicyToolkits[i]
		for j := range kit.Policies {
			p := &kit.Policies[j]
			if !bytes.Contains(data, []byte(p.Key)) {
				continue
			}
			doc, err := yamlite.ParseDoc(data)
			if err != nil {
				if hasKeyLine(p, rel, data) {
					s.files = append(s.files, toolkitSign{kit: kit, path: rel, lax: true})
					return
				}
				continue
			}
			root, _ := doc.Root.(map[string]any)
			mark, ok := root[p.Key].(string)
			if !ok || len(p.Values) > 0 && !slices.Contains(p.Values, mark) {
				continue
			}
			s.files = append(s.files, toolkitSign{kit: kit, path: rel, lax: stopsNothing(p, root)})
			return
		}
	}
}

// hasKeyLine reports whether a line at the top level of a file gives the key that
// makes it a policy.
func hasKeyLine(p *signatures.ToolkitPolicy, rel string, data []byte) bool {
	for line := range bytes.Lines(data) {
		l := string(line)
		if strings.EqualFold(path.Ext(rel), ".json") {
			l = strings.TrimLeft(l, " \t{")
		}
		key, value, ok := strings.Cut(l, ":")
		value, _, _ = strings.Cut(value, " #")
		if ok && strings.Trim(strings.TrimRight(key, " "), `"'`) == p.Key &&
			(len(p.Values) == 0 || slices.Contains(p.Values, strings.Trim(value, " \t\r\n,\"'"))) {
			return true
		}
	}
	return false
}

// stopsNothing reports whether a policy denies nothing by itself. It is false for
// a policy that adds to another one, or in a form the bundle does not describe:
// what such a policy does is not known.
func stopsNothing(p *signatures.ToolkitPolicy, doc map[string]any) bool {
	if p.RulesKey == "" || !isEmpty(doc[p.ExtendsKey]) || !slices.Contains(p.Passes, text(doc[p.DefaultKey])) {
		return false
	}
	if isEmpty(doc[p.RulesKey]) {
		return true
	}
	rules, ok := doc[p.RulesKey].([]any)
	if !ok {
		return false
	}
	for _, r := range rules {
		rule, ok := r.(map[string]any)
		if !ok {
			return false
		}
		switch strings.ToLower(text(rule[p.EnabledKey])) {
		case "false", "no", "off":
			continue
		}
		action := ""
		for _, k := range p.ActionKeys {
			if action = text(rule[k]); action != "" {
				break
			}
		}
		if !isEmpty(rule[p.LimitKey]) || !slices.Contains(p.Passes, action) {
			return false
		}
	}
	return true
}

// text is a value when it is a string, and empty when it is anything else.
func text(v any) string {
	s, _ := v.(string)
	return s
}

// isEmpty reports whether a key is missing, or holds nothing.
func isEmpty(v any) bool {
	list, ok := v.([]any)
	return v == nil || ok && len(list) == 0
}

// projectOf returns the folder of the project that a file is in: the nearest one
// above it with a project file, else the repo itself. In a side folder it is the
// file's own folder, unless a project file inside the side folder says more.
func (s *toolkitSigns) projectOf(rel string) string {
	own := path.Dir(manifestRoot(rel))
	for dir := own; dir != "."; dir = path.Dir(dir) {
		if sideFolders[strings.ToLower(path.Base(dir))] {
			return own
		}
		if s.folders[dir] {
			return dir
		}
	}
	return "."
}

// sort puts each file with its project. The walk is over by then, so every folder
// with a project file is known.
func (s *toolkitSigns) sort() {
	s.projects = map[string][]toolkitSign{}
	for _, f := range s.files {
		p := s.projectOf(f.path)
		s.projects[p] = append(s.projects[p], f)
	}
}

// controls returns the toolkits that hold the agent in a source file, by what its
// own project shows in the agent's language. The package alone is no control, and
// neither is a policy with no package.
//
// Which call uses which policy, and for which agent, is not followed. So the
// weakest sign wins: enforced takes a call that blocks, and nothing beside it that
// turns the blocking off.
func (f *Finding) controls(agent string) []Control {
	language := importLanguage(agent)
	files := f.toolkits.projects[f.toolkits.projectOf(agent)]
	if language == "" || len(files) == 0 {
		return nil
	}
	var kits []*signatures.PolicyToolkit
	for _, s := range files {
		if s.language == language && !slices.Contains(kits, s.kit) {
			kits = append(kits, s.kit)
		}
	}
	var out []Control
	for _, kit := range kits {
		first := map[string]string{} // the first file by path, for each kind of sign
		note := func(kind, p string) {
			if have, ok := first[kind]; !ok || p < have {
				first[kind] = p
			}
		}
		for _, s := range files {
			switch {
			case s.kit != kit:
			case s.language == "" && s.lax:
				note("lax", s.path)
			case s.language == "":
				note("policy", s.path)
			case s.language == language:
				for _, e := range s.effects {
					note(e, s.path)
				}
			}
		}
		for _, kind := range []string{signatures.EffectLogs, "lax", signatures.EffectBlocks, signatures.EffectDecides, "policy"} {
			if p, ok := first[kind]; ok {
				out = append(out, Control{Mechanism: kit.Mechanism, Enforced: kind == signatures.EffectBlocks, Path: p})
				break
			}
		}
	}
	slices.SortFunc(out, func(a, b Control) int { return strings.Compare(a.Mechanism, b.Mechanism) })
	return out
}

// readCode returns source code twice, line for line: without its comments, and
// also without what its strings hold. Python's triple-quoted strings go with the
// comments, because a module keeps its examples in them.
func readCode(src []byte, language string) (text, code []byte) {
	python := language == "python"
	text, code = make([]byte, 0, len(src)), make([]byte, 0, len(src))
	for i := 0; i < len(src); {
		c, rest, end := src[i], src[i:], 0
		quoted := false
		switch {
		case python && (bytes.HasPrefix(rest, []byte(`"""`)) || bytes.HasPrefix(rest, []byte(`'''`))):
			end = 3 + closing(rest[3:], string(rest[:3]), true)
		case python && c == '#', !python && bytes.HasPrefix(rest, []byte("//")):
			if end = bytes.IndexByte(rest, '\n'); end < 0 {
				end = len(rest)
			}
		case !python && bytes.HasPrefix(rest, []byte("/*")):
			if end = bytes.Index(rest[2:], []byte("*/")); end < 0 {
				end = len(rest)
			} else {
				end += 4
			}
		case c == '"', c == '\'', !python && c == '`':
			end, quoted = 1+closing(rest[1:], string(c), c == '`'), true
		case !python && c == '/' && !afterValue(code):
			end = expression(rest)
			quoted = end > 0
		}
		if end == 0 {
			text, code = append(text, c), append(code, c)
			i++
			continue
		}
		breaks := bytes.Repeat([]byte("\n"), bytes.Count(rest[:end], []byte("\n")))
		if quoted {
			text = append(text, rest[:end]...)
			code = append(append(append(code, c), breaks...), c)
		} else {
			text, code = append(text, breaks...), append(code, breaks...)
		}
		i += end
	}
	return text, code
}

// closing returns where a string that is open ends: after its closing quote, at
// the end of the line when it may not go on, or at the end of the text.
func closing(s []byte, quote string, lines bool) int {
	for i := 0; i < len(s); i++ {
		switch {
		case s[i] == '\\':
			i++
		case s[i] == '\n' && !lines:
			return i
		case bytes.HasPrefix(s[i:], []byte(quote)):
			return i + len(quote)
		}
	}
	return len(s)
}

// beforeExpression matches JavaScript that a value comes after, so a slash there
// starts a regular expression. After "<" it closes a tag.
var beforeExpression = regexp.MustCompile(`(?:^|[^\w$)\]}"'` + "`" + `<\s]|(?:^|[^\w$.])(?:return|typeof|case|in|of|delete|void|throw|new|else|do|yield|await))\s*$`)

// afterValue reports whether a slash after this JavaScript divides.
func afterValue(code []byte) bool {
	return !beforeExpression.Match(code[max(0, len(code)-64):])
}

// expressionMax is the longest regular expression that is told from a division. A
// file of slashes must not take long to read.
const expressionMax = 1024

// expression returns the length of the JavaScript regular expression that a
// slash starts, or 0 when none ends on the line.
func expression(s []byte) int {
	class := false
	for i := 1; i < min(len(s), expressionMax) && s[i] != '\n'; i++ {
		switch s[i] {
		case '\\':
			i++
		case '[':
			class = true
		case ']':
			class = false
		case '/':
			if !class {
				return i + 1
			}
		}
	}
	return 0
}
