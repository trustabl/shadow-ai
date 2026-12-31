package cli

import (
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connectors/all"
	"github.com/trustabl/shadow-ai/detect"
	"github.com/trustabl/shadow-ai/signatures"
)

// The setup pages live in the repo, beside the code they describe.
var docsDir = filepath.Join("..", "docs", "connectors")

func readPage(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(docsDir, name))
	if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(string(raw), "\r\n", "\n")
}

func rolesText(info connector.Info) string {
	roles := make([]string, len(info.Roles))
	for i, r := range info.Roles {
		roles[i] = string(r)
	}
	return strings.Join(roles, ", ")
}

func builtInCatalog(t *testing.T) []connector.Info {
	t.Helper()
	reg, err := all.Registry()
	if err != nil {
		t.Fatal(err)
	}
	return catalog(reg)
}

func TestDocs_EverySourceHasAPage(t *testing.T) {
	for _, info := range builtInCatalog(t) {
		if _, err := os.Stat(filepath.Join(docsDir, info.ID+".md")); err != nil {
			t.Errorf("%s has no setup page: %v", info.ID, err)
			continue
		}
		page := readPage(t, info.ID+".md")
		if !strings.HasPrefix(page, "# "+info.Name+"\n") {
			t.Errorf("%s: the page title is not %q", info.ID, info.Name)
		}
		lines := strings.SplitN(page, "\n", 4)
		if len(lines) < 3 || !strings.HasPrefix(lines[2], "Source id `"+info.ID+"`") ||
			!strings.HasSuffix(lines[2], "Fills: "+rolesText(info)+". Mode: "+info.Mode+".") {
			t.Errorf("%s: the first line under the title does not give its id, Fills: %s and Mode: %s", info.ID, rolesText(info), info.Mode)
		}
		for _, h := range []string{"## Set it up\n", "## Least permissions\n", "## Footprint\n", "## Audit events\n", "## Feedback\n"} {
			if !strings.Contains(page, "\n"+h) {
				t.Errorf("%s: the page has no %q section", info.ID, strings.TrimSpace(h))
			}
		}
		if !info.Tested.Live() && !strings.Contains(page, connector.UntestedLabel) {
			t.Errorf("%s is untested but its page does not say %q", info.ID, connector.UntestedLabel)
		}
		if !strings.Contains(page, "discover feedback "+info.ID) {
			t.Errorf("%s: the page does not name its feedback command", info.ID)
		}
	}
}

func TestDocs_IndexListsEveryPage(t *testing.T) {
	index := readPage(t, "README.md")
	ids := map[string]bool{}
	for _, info := range builtInCatalog(t) {
		ids[info.ID] = true
		row := "| [" + info.ID + "](" + info.ID + ".md) | " + info.Name + " | " + rolesText(info) + " | " + info.Tested.Describe() + " |\n"
		if !strings.Contains(index, row) {
			t.Errorf("the index lacks the row %q", row)
		}
	}
	entries, err := os.ReadDir(docsDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		name := e.Name()
		if name != "README.md" && !ids[strings.TrimSuffix(name, ".md")] {
			t.Errorf("%s is not the page of any source", name)
		}
	}
}

// The machine page names every product the bundle knows and no other one, and
// the README counts the clients whose MCP servers are read.
func TestDocs_KnownAgentsAreListed(t *testing.T) {
	b, err := signatures.Embedded()
	if err != nil {
		t.Fatal(err)
	}
	_, list, _ := strings.Cut(readPage(t, "../endpoint.md"), "\n## Which agents it knows\n")
	list, _, _ = strings.Cut(list, "\n## ")
	listed := map[string]bool{}
	for _, row := range strings.Split(list, "\n") {
		cells := strings.Split(row, "|")
		if len(cells) != 4 || cells[1] == " Kind " || cells[1] == "---" {
			continue
		}
		for _, name := range strings.Split(cells[2], ",") {
			listed[strings.TrimSpace(name)] = true
		}
	}
	for _, p := range b.Products {
		if !listed[p.Name] {
			t.Errorf("docs/endpoint.md does not list %s", p.Name)
		}
		delete(listed, p.Name)
	}
	for name := range listed {
		t.Errorf("docs/endpoint.md lists %s, which the bundle does not know", name)
	}
	clients := map[string]bool{}
	for _, c := range b.MCPConfigs {
		clients[c.Client] = true
	}
	if want := fmt.Sprintf("the MCP config locations of %d clients", len(clients)); !strings.Contains(readPage(t, "../../README.md"), want) {
		t.Errorf("README.md does not say %q", want)
	}
}

// A page may name another connector's variables (the Microsoft connectors
// share Entra's) or one the code names itself, such as the variable the code
// scan sets for the Analyzer. It may not name one the tool never reads or sets.
func TestDocs_VariablesAreReal(t *testing.T) {
	reg, err := all.Registry()
	if err != nil {
		t.Fatal(err)
	}
	named := regexp.MustCompile(`TRUSTABL_[A-Z0-9_]+`)
	known := map[string]bool{}
	err = filepath.WalkDir("..", func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && (d.Name() == ".git" || d.Name() == "testdata") {
			return filepath.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, v := range named.FindAllString(string(raw), -1) {
			known[v] = true
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range reg.All() {
		info := c.Info()
		for _, f := range info.Spec.Settings {
			known[detect.VarName(info.ID, f.Name)] = true
		}
		for _, form := range info.Spec.Credentials {
			for _, f := range form.Fields {
				known[detect.VarName(info.ID, f.Name)] = true
			}
		}
	}
	entries, err := os.ReadDir(docsDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		for _, v := range named.FindAllString(readPage(t, e.Name()), -1) {
			if !known[v] {
				t.Errorf("%s names %s, which no connector reads", e.Name(), v)
			}
		}
	}
}

// The pages that say how the Docker image is set up name no AWS key and no
// profile: nothing the image refuses is on them. credentials.md names them in
// one section, which says that it is not about the image.
func TestDocs_ImagePagesNameNoKey(t *testing.T) {
	reg, err := all.RolesOnlyRegistry()
	if err != nil {
		t.Fatal(err)
	}
	var pages, refused []string
	for _, c := range reg.All() {
		info := c.Info()
		if len(info.Spec.Refuses.Fields) == 0 {
			continue
		}
		pages = append(pages, info.ID+".md")
		for _, f := range info.Spec.Refuses.Fields {
			refused = append(refused, detect.VarName(info.ID, f), "| "+f+" |")
		}
		for _, p := range info.Spec.Refuses.Signs {
			refused = append(refused, p.Name)
		}
	}
	if len(pages) != 2 {
		t.Fatalf("%d sources read AWS with a role only, want 2", len(pages))
	}
	for _, name := range append(pages, "../docker.md", "../credentials.md") {
		page := readPage(t, name)
		if name == "../credentials.md" {
			before, rest, found := strings.Cut(page, "\n## AWS outside the Docker image\n\nNone of this works in the Docker image. ")
			if !found {
				t.Fatalf("%s has no section on AWS outside the Docker image", name)
			}
			_, after, _ := strings.Cut(rest, "\n## ")
			page = before + after
		}
		for _, word := range refused {
			if strings.Contains(page, word) {
				t.Errorf("%s names %q, which the image refuses", name, word)
			}
		}
	}
}

// People type discover. The packages, the image, the item in the keychain and the
// folders are called trustabl-discover, and no text tells anybody to run that. The
// recipes and the notes of a release name the program of the release they are for.
func TestTexts_NameTheCommand(t *testing.T) {
	root := filepath.Join("..")
	other := []string{"cli/docs_test.go", "docs/recipes", "docs/release-notes", "scripts/test-recipes.sh", "scripts/test-mdm.sh"}
	made := []string{"node_modules", "dist", "trustabl-discover-report", "trustabl-discover-feedback"}
	old := regexp.MustCompile(`trustabl-discover( (code|connect|disconnect|doctor|endpoint|feedback|help|mcp|push|sources|version)\b| --?[a-z]|\.exe|: )|` +
		`(\.|\bbin|\bcmd)/trustabl-discover([^-.\w]|$)|` +
		`\b([Rr]un|exec|command(": "| = "| ))\W{0,2}trustabl-discover([^-\w]|$)`)
	texts := 0
	err := filepath.WalkDir(root, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		if e.IsDir() {
			hidden := strings.HasPrefix(e.Name(), ".") && rel != "." && rel != ".github"
			if hidden || slices.Contains(made, e.Name()) || slices.Contains(other, rel) {
				return filepath.SkipDir
			}
			return nil
		}
		if info, err := e.Info(); err != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 || slices.Contains(other, rel) {
			return err
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if bytes.IndexByte(raw, 0) >= 0 {
			return nil // not a text
		}
		texts++
		for i, line := range strings.Split(string(raw), "\n") {
			if m := old.FindString(line); m != "" {
				t.Errorf("%s:%d says %q: the command is discover", rel, i+1, m)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if texts < 300 {
		t.Fatalf("only %d texts were read", texts)
	}
}

func TestDocs_PlainText(t *testing.T) {
	entries, err := os.ReadDir(docsDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		page := readPage(t, e.Name())
		if strings.ContainsAny(page, "\u2014\u2013\t") {
			t.Errorf("%s holds a long dash or a tab", e.Name())
		}
	}
}

// A page says Untested, use at your own risk wherever its source is untested,
// on any system, and nowhere else. The endpoint scan is live on Windows, Linux
// and macOS, so its page says so for any other system.
func TestDocs_PagesSayUntestedWhereTheSourceIs(t *testing.T) {
	untested := map[string]bool{} // by id: untested on at least one system
	eachSystem(t, func(t *testing.T, _ string) {
		for _, info := range builtInCatalog(t) {
			if !info.Tested.Live() {
				untested[info.ID] = true
			}
		}
	})
	for _, info := range builtInCatalog(t) {
		says := strings.Contains(readPage(t, info.ID+".md"), connector.UntestedLabel)
		if untested[info.ID] && !says {
			t.Errorf("%s is untested on some system but its page does not say %q", info.ID, connector.UntestedLabel)
		}
		if !untested[info.ID] && says {
			t.Errorf("%s has had its live check on every system but its page says %q", info.ID, connector.UntestedLabel)
		}
	}
}
