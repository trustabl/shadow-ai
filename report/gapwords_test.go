package report

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// TestHTML_WordsEveryGap checks that the page has a sentence for every gap
// name the code declares, so no source's row falls back to "This source named
// a gap, NAME, that this page has no wording for."
func TestHTML_WordsEveryGap(t *testing.T) {
	js, err := os.ReadFile(filepath.Join("html", "overview.js"))
	if err != nil {
		t.Fatal(err)
	}
	worded := jsKeys(t, string(js), "OV_GAPS")
	for k := range jsKeys(t, string(js), "OV_LATER") {
		worded[k] = true
	}
	names := declaredGaps(t, "..")
	if len(names) < 50 {
		t.Fatalf("found %d gap names in the code, so the walk is broken", len(names))
	}
	var missing []string
	for name, where := range names {
		if !worded[name] && !gapByPrefix(name) {
			missing = append(missing, name+" ("+where+")")
		}
	}
	sort.Strings(missing)
	for _, m := range missing {
		t.Errorf("OV_GAPS in html/overview.js has no sentence for the gap %s", m)
	}
}

// gapByPrefix reports whether ovGap or ovGapLines words a gap by its prefix.
func gapByPrefix(name string) bool {
	for _, p := range []string{"read_denied.", "key_conflict.", "parts."} {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

var jsKey = regexp.MustCompile(`(?m)^\s*(?:'([^']+)'|([A-Za-z_][\w-]*))\s*:`)

// jsKeys returns the keys of the object `const NAME = {...};` in js.
func jsKeys(t *testing.T, js, name string) map[string]bool {
	t.Helper()
	start := strings.Index(js, "const "+name+" = {")
	if start < 0 {
		t.Fatalf("overview.js has no %s", name)
	}
	end := strings.Index(js[start:], "\n};")
	if end < 0 {
		t.Fatalf("%s in overview.js has no end", name)
	}
	keys := map[string]bool{}
	for _, m := range jsKey.FindAllStringSubmatch(js[start:start+end], -1) {
		if keys[m[1]+m[2]] {
			t.Errorf("%s in overview.js has %s twice, and the page uses only the last", name, m[1]+m[2])
		}
		keys[m[1]+m[2]] = true
	}
	if len(keys) == 0 {
		t.Fatalf("%s in overview.js has no keys", name)
	}
	return keys
}

// declaredGaps returns each gap name that the module's code outside tests
// spells out, with where it is: a const whose name starts with gap, the first
// argument of an AddGap call, a Gaps: []string{...} list and the Name of a
// Gap literal. A name built at run time is not seen.
func declaredGaps(t *testing.T, root string) map[string]string {
	t.Helper()
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("no go.mod in %s: %v", root, err)
	}
	names := map[string]string{}
	add := func(e ast.Expr, where string) {
		lit, ok := e.(*ast.BasicLit)
		if !ok || lit.Kind != token.STRING {
			return
		}
		s, err := strconv.Unquote(lit.Value)
		if err != nil || s == "" {
			return
		}
		if _, seen := names[s]; !seen {
			names[s] = where
		}
	}
	fset := token.NewFileSet()
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			n := d.Name()
			if path != root && (strings.HasPrefix(n, ".") || n == "testdata" || n == "node_modules" || n == "vendor" || n == "dist") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		ast.Inspect(f, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.GenDecl:
				if n.Tok != token.CONST {
					break
				}
				for _, s := range n.Specs {
					vs, ok := s.(*ast.ValueSpec)
					if !ok {
						continue
					}
					for i, id := range vs.Names {
						if i < len(vs.Values) && strings.HasPrefix(strings.ToLower(id.Name), "gap") {
							add(vs.Values[i], rel+" "+id.Name)
						}
					}
				}
			case *ast.CallExpr:
				if sel, ok := n.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "AddGap" && len(n.Args) > 0 {
					add(n.Args[0], rel+" AddGap")
				}
			case *ast.KeyValueExpr:
				if key, ok := n.Key.(*ast.Ident); ok && key.Name == "Gaps" {
					if list, ok := n.Value.(*ast.CompositeLit); ok {
						for _, e := range list.Elts {
							add(e, rel+" Gaps")
						}
					}
				}
			case *ast.CompositeLit:
				if !isGapType(n.Type) {
					break
				}
				for _, e := range n.Elts {
					if kv, ok := e.(*ast.KeyValueExpr); ok {
						if key, ok := kv.Key.(*ast.Ident); ok && key.Name == "Name" {
							add(kv.Value, rel+" Gap")
						}
					}
				}
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return names
}

// isGapType reports whether a composite literal's type is Gap or pkg.Gap.
func isGapType(e ast.Expr) bool {
	switch e := e.(type) {
	case *ast.Ident:
		return e.Name == "Gap"
	case *ast.SelectorExpr:
		return e.Sel.Name == "Gap"
	}
	return false
}
