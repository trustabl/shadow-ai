package run

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// testGit runs git for test setup with no user or system config.
func testGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "commit.gpgsign=false"}, args...)...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_AUTHOR_NAME=Dana", "GIT_AUTHOR_EMAIL=dana@corp.test",
		"GIT_COMMITTER_NAME=Dana", "GIT_COMMITTER_EMAIL=dana@corp.test")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// newRepo makes a git repo on branch main, or skips when git is missing.
func newRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	dir := t.TempDir()
	testGit(t, dir, "init", "-q", "-b", "main")
	return dir
}

func put(t *testing.T, dir, rel, content string) {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func commit(t *testing.T, dir, msg string) string {
	t.Helper()
	testGit(t, dir, "add", "-A")
	testGit(t, dir, "commit", "-q", "-m", msg)
	return testGit(t, dir, "rev-parse", "HEAD")
}

func TestResolveBase_FindsBranchAndCommit(t *testing.T) {
	dir := newRepo(t)
	put(t, dir, "a.py", "one")
	id := commit(t, dir, "one")
	for _, ref := range []string{"main", id} {
		got, err := ResolveBase(context.Background(), dir, ref)
		if err != nil || got != id || len(got) != 40 {
			t.Fatalf("ResolveBase(%q) = %q, %v, want %q", ref, got, err, id)
		}
	}
}

func TestResolveBase_Missing(t *testing.T) {
	dir := newRepo(t)
	put(t, dir, "a.py", "one")
	commit(t, dir, "one")
	if _, err := ResolveBase(context.Background(), dir, "origin/nope"); err == nil || !isMissing(err) {
		t.Fatalf("err = %v, want ErrBaseMissing", err)
	}
}

func isMissing(err error) bool { return err == ErrBaseMissing }

func TestResolveBase_RefusesOptions(t *testing.T) {
	dir := newRepo(t)
	put(t, dir, "a.py", "one")
	commit(t, dir, "one")
	marker := filepath.Join(t.TempDir(), "marker")
	for _, ref := range []string{"-x", "--upload-pack=x", "--output=" + marker, "a b", "a\nb", "a\x00b", ""} {
		_, err := ResolveBase(context.Background(), dir, ref)
		if err == nil || isMissing(err) {
			t.Errorf("ResolveBase(%q) err = %v, want a refusal", ref, err)
		}
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("an option reached git")
	}
}

func TestReadTree_WritesTheCommit(t *testing.T) {
	dir := newRepo(t)
	put(t, dir, "a.py", "one")
	put(t, dir, "src/b.py", "bee")
	first := commit(t, dir, "one")
	put(t, dir, "a.py", "two")
	commit(t, dir, "two")
	put(t, dir, "a.py", "three")
	before := testGit(t, dir, "status", "--porcelain")

	dst := t.TempDir()
	if err := ReadTree(context.Background(), dir, first, dst); err != nil {
		t.Fatal(err)
	}
	for rel, want := range map[string]string{"a.py": "one", "src/b.py": "bee"} {
		got, err := os.ReadFile(filepath.Join(dst, filepath.FromSlash(rel)))
		if err != nil || string(got) != want {
			t.Fatalf("%s = %q, %v, want %q", rel, got, err, want)
		}
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "a.py")); string(got) != "three" {
		t.Fatalf("the work tree's a.py = %q", got)
	}
	if after := testGit(t, dir, "status", "--porcelain"); after != before {
		t.Fatalf("status changed: %q to %q", before, after)
	}
}

func TestReadTree_SkipsLinksAndSubmodules(t *testing.T) {
	dir := newRepo(t)
	put(t, dir, "a.py", "one")
	put(t, dir, "target.txt", "secret")
	testGit(t, dir, "add", "-A")
	// A link and a submodule entry, made in the index so the test needs no
	// symlink support on this OS.
	linkID := hashOf(t, dir, "target.txt")
	testGit(t, dir, "update-index", "--add", "--cacheinfo", "120000,"+linkID+",link")
	testGit(t, dir, "update-index", "--add", "--cacheinfo", "160000,"+strings.Repeat("a", 40)+",sub")
	testGit(t, dir, "commit", "-q", "-m", "links")
	id := testGit(t, dir, "rev-parse", "HEAD")

	dst := t.TempDir()
	if err := ReadTree(context.Background(), dir, id, dst); err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(dst)
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if strings.Join(names, ",") != "a.py,target.txt" {
		t.Fatalf("written = %v, want a.py and target.txt only", names)
	}
}

func hashOf(t *testing.T, dir, rel string) string {
	t.Helper()
	return testGit(t, dir, "hash-object", "-w", rel)
}

func TestReadTree_RefusesEscapingPaths(t *testing.T) {
	for _, p := range []string{"../x", "/abs", "a/../../x", "", ".git/config", "a/.GIT/hooks/x", `..\x`} {
		if safeTreePath(p) {
			t.Errorf("%q was accepted", p)
		}
	}
	if !safeTreePath("src/a.py") {
		t.Error("src/a.py was refused")
	}
	if runtime.GOOS == "windows" {
		for _, p := range []string{"C:x", "con", `a\..\..\x`, "nul.txt"} {
			if safeTreePath(p) {
				t.Errorf("%q was accepted on windows", p)
			}
		}
	}
}

func TestReadTree_NothingOutsideDst(t *testing.T) {
	dir := newRepo(t)
	put(t, dir, "a.py", "one")
	id := commit(t, dir, "one")
	parent := t.TempDir()
	dst := filepath.Join(parent, "dst")
	if err := os.Mkdir(dst, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := ReadTree(context.Background(), dir, id, dst); err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(parent)
	if len(entries) != 1 {
		t.Fatalf("the parent folder holds %d entries", len(entries))
	}
}

func TestReadTree_LeavesOutWhatTheScanNeverReads(t *testing.T) {
	dir := newRepo(t)
	put(t, dir, "app/a.py", "one")
	put(t, dir, "vendor/lib/x.py", "skipped")
	put(t, dir, "web/node_modules/y.js", "skipped")
	put(t, dir, "big.txt", strings.Repeat("x", 2048))
	id := commit(t, dir, "one")

	dst := t.TempDir()
	if err := readTree(context.Background(), dir, id, dst, 100, 1024, 1<<20); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dst, "app", "a.py")); err != nil {
		t.Fatalf("app/a.py was not written: %v", err)
	}
	for _, rel := range []string{"vendor", "web/node_modules", "big.txt"} {
		if _, err := os.Stat(filepath.Join(dst, filepath.FromSlash(rel))); err == nil {
			t.Fatalf("%s was written", rel)
		}
	}
}

func TestReadTree_CapIsASentinel(t *testing.T) {
	dir := newRepo(t)
	put(t, dir, "a.py", "1")
	put(t, dir, "b.py", "2")
	id := commit(t, dir, "one")
	err := readTree(context.Background(), dir, id, t.TempDir(), 1, 1<<20, 1<<20)
	if !errors.Is(err, errTreeTooLarge) {
		t.Fatalf("file cap: %v", err)
	}
	err = readTree(context.Background(), dir, id, t.TempDir(), 10, 1<<20, 1)
	if !errors.Is(err, errTreeTooLarge) {
		t.Fatalf("byte cap: %v", err)
	}
}

// TestGitOutput_TooLong ends git as soon as it gives too much. The tree here
// has ten thousand million files.
func TestGitOutput_TooLong(t *testing.T) {
	dir := newRepo(t)
	put(t, dir, "a.py", "1")
	entry := "100644 blob " + hashOf(t, dir, "a.py")
	for range 10 {
		var tree strings.Builder
		for i := range 10 {
			fmt.Fprintf(&tree, "%s\t%d\n", entry, i)
		}
		cmd := exec.Command("git", "mktree")
		cmd.Dir, cmd.Stdin = dir, strings.NewReader(tree.String())
		id, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		entry = "040000 tree " + strings.TrimSpace(string(id))
	}
	commit(t, dir, "one")
	repo, err := openRepo(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()
	_, err = gitOutput(context.Background(), repo, time.Minute, 1<<20, "ls-tree", "-r", strings.Fields(entry)[2])
	if err == nil || !strings.Contains(err.Error(), "more output") {
		t.Errorf("got %v", err)
	}
}

func TestGitFailure_NotARepo(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	plain := t.TempDir()
	_, err := ResolveBase(context.Background(), plain, "main")
	if err == nil || !strings.Contains(err.Error(), "not a git repo") {
		t.Fatalf("ResolveBase: %v", err)
	}
	err = ReadTree(context.Background(), plain, strings.Repeat("a", 40), t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "not a git repo") {
		t.Fatalf("ReadTree: %v", err)
	}
}
