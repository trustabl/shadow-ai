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
	// lax marks a policy file that denies nothing.
	lax bool
}

// toolkitSigns holds what a repo shows of the bundle's policy toolkits.
type toolkitSigns struct {
	files []toolkitSign
	// folders are the folders with a dependency manifest.
	folders map[string]bool
	// projects holds the files by project, once every folder is known.
	projects map[string][]toolkitSign
}

// sideFolders hold code that stands beside the agents a team runs. Each folder
// inside one is on its own, so an example never counts for an agent.
var sideFolders = map[string]bool{
	"test": true, "tests": true, "__tests__": true, "testdata": true, "fixtures": true, "spec": true, "specs": true, "e2e": true,
	"example": true, "examples": true, "sample": true, "samples": true, "demo": true, "demos": true,
	"doc": true, "docs": true, "tutorial": true, "tutorials": true, "benchmark": true, "benchmarks": true,
}

// definition is a line that gives a function or a class its name.
var definition = regexp.MustCompile(`^\s*(?:(?:async|export|default|abstract)\s+)*(?:def|class|function)\b`)

// isTestFile reports whether a source file holds tests, by its name.
func isTestFile(rel string) bool {
	base := strings.ToLower(path.Base(rel))
	stem := strings.TrimSuffix(base, path.Ext(base))
	return stem == "conftest" || strings.HasPrefix(base, "test_") || strings.HasSuffix(stem, "_test") ||
		strings.HasSuffix(stem, ".test") || strings.HasSuffix(stem, ".spec")
}

// addFolder notes the folder that a manifest makes a project.
func (s *toolkitSigns) addFolder(manifest string) {
	if s.folders == nil {
		s.folders = map[string]bool{}
	}
	s.folders[path.Dir(manifestRoot(manifest))] = true
}

// manifestRoot moves a manifest of a requirements folder up to the project it is
// for. Every other manifest is in its project already.
func manifestRoot(rel string) string {
	if dir := path.Dir(rel); path.Base(dir) == "requirements" {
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
	for line := range bytes.Lines(codeOnly(data, language)) {
		if definition.Match(line) {
			continue
		}
		for _, e := range kit.Effects(language, string(line)) {
			if !slices.Contains(sign.effects, e) {
				sign.effects = append(sign.effects, e)
			}
		}
	}
	s.files = append(s.files, sign)
}

// addPolicy notes a toolkit's policy file. One that cannot be read as YAML or
// JSON is left out: nothing says that it is a policy.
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
				return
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
// above it with a dependency manifest, else the repo itself. In a side folder it
// is the file's own folder, unless a manifest inside the side folder says more.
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
// with a manifest is known.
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

// codeOnly returns source code without its comments, and Python without its
// triple-quoted strings, where a module keeps its examples. Every line break stays.
func codeOnly(src []byte, language string) []byte {
	python := language == "python"
	out := make([]byte, 0, len(src))
	for i := 0; i < len(src); {
		c, rest, end := src[i], src[i:], 0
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
			n := 1 + closing(rest[1:], string(c), c == '`')
			out = append(out, rest[:n]...)
			i += n
			continue
		default:
			out = append(out, c)
			i++
			continue
		}
		for range bytes.Count(rest[:end], []byte("\n")) {
			out = append(out, '\n')
		}
		i += end
	}
	return out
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
