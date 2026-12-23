package localgit

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

// gitBin finds the git the tests use.
func gitBin(t *testing.T) string {
	t.Helper()
	bin, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git is not installed")
	}
	return bin
}

// tryGit runs plain git in dir, without the variables a git hook sets and
// without the settings of this machine.
func tryGit(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-c", "user.name=Dana", "-c", "user.email=dana@corp.test",
		"-c", "protocol.file.allow=always", "-c", "core.autocrlf=false"}, args...)...)
	cmd.Dir = dir
	cmd.Env = append(slices.DeleteFunc(os.Environ(), func(v string) bool {
		return strings.HasPrefix(strings.ToUpper(v), "GIT_")
	}), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull)
	out, err := cmd.Output()
	return string(out), err
}

// git is tryGit for a call that has to work.
func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := tryGit(dir, args...)
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			out = string(exit.Stderr)
		}
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(out)
}

// writeFiles writes files, by their path with slashes, under root.
func writeFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, text := range files {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// newRepo makes a repo in dir with two commits, some refs and a remote.
func newRepo(t *testing.T, dir string, init ...string) {
	t.Helper()
	writeFiles(t, dir, map[string]string{"app/a.py": "1\n", "app/deep/caf\u00e9 one.py": "1\n", "top.py": "1\n"})
	if _, err := tryGit(dir, append([]string{"init", "-q"}, init...)...); err != nil {
		t.Skipf("this git cannot make a repo with %v", init)
	}
	git(t, dir, "symbolic-ref", "HEAD", "refs/heads/main")
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-q", "-m", "one")
	writeFiles(t, dir, map[string]string{"app/a.py": "2\n"})
	git(t, dir, "commit", "-q", "-a", "-m", "two")
	git(t, dir, "tag", "-a", "v1", "-m", "v1", "HEAD~1")
	git(t, dir, "branch", "feature/x", "HEAD~1")
	git(t, dir, "remote", "add", "origin", "https://corp.test/team/app.git")
	git(t, dir, "update-ref", "refs/remotes/origin/main", "HEAD~1")
	git(t, dir, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
}

// TestRepo_AnswersAsGit asks about repos of every kind, and compares the answers
// with those of git in the repo itself.
func TestRepo_AnswersAsGit(t *testing.T) {
	bin, made := gitBin(t), t.TempDir()
	newRepo(t, made)
	copied := func(t *testing.T, dir string) {
		t.Helper()
		if err := os.CopyFS(dir, os.DirFS(made)); err != nil {
			t.Fatal(err)
		}
	}
	for name, kind := range map[string]func(t *testing.T, dir string) string{ // each gives the folder to open
		"a repo":         func(t *testing.T, dir string) string { copied(t, dir); return dir },
		"a folder in it": func(t *testing.T, dir string) string { copied(t, dir); return dir + "/app" },
		"a folder below": func(t *testing.T, dir string) string { copied(t, dir); return dir + "/app/deep" },
		"SHA-256":        func(t *testing.T, dir string) string { newRepo(t, dir, "--object-format=sha256"); return dir },
		"reftable": func(t *testing.T, dir string) string {
			newRepo(t, dir+"/a", "--ref-format=reftable")
			return dir + "/a/app"
		},
		"a second work tree with reftable": func(t *testing.T, dir string) string {
			newRepo(t, dir+"/a", "--ref-format=reftable")
			git(t, dir+"/a", "worktree", "add", "-q", "../b", "feature/x")
			return dir + "/b"
		},
		"refs in one file": func(t *testing.T, dir string) string {
			copied(t, dir)
			git(t, dir, "gc", "-q")
			return dir
		},
		"HEAD on no branch": func(t *testing.T, dir string) string {
			copied(t, dir)
			git(t, dir, "checkout", "-q", "v1")
			return dir
		},
		"a fetched commit": func(t *testing.T, dir string) string {
			copied(t, dir)
			git(t, dir, "fetch", "-q", dir, "feature/x")
			return dir
		},
		"an index of several packs": func(t *testing.T, dir string) string {
			copied(t, dir)
			git(t, dir, "repack", "-q", "-d")
			writeFiles(t, dir, map[string]string{"app/b.py": "1\n"})
			git(t, dir, "add", "-A")
			git(t, dir, "commit", "-q", "-m", "three")
			git(t, dir, "repack", "-q", "-d")
			git(t, dir, "multi-pack-index", "write")
			return dir
		},
		"a part of the history": func(t *testing.T, dir string) string {
			git(t, dir, "clone", "-q", "--depth=1", "file:///"+strings.TrimPrefix(filepath.ToSlash(made), "/"), "b")
			return dir + "/b"
		},
		"objects of another repo": func(t *testing.T, dir string) string {
			copied(t, dir+"/a")
			writeFiles(t, dir, map[string]string{"b/x": ""})
			git(t, dir+"/b", "clone", "-q", "--shared", "../a", "c")
			return dir + "/b/c"
		},
		"objects of a third repo": func(t *testing.T, dir string) string {
			copied(t, dir+"/a")
			git(t, dir, "clone", "-q", "--shared", "a", "b")
			writeFiles(t, dir, map[string]string{"b/.git/objects/info/alternates": "../../../a/.git/objects\n"})
			git(t, dir, "clone", "-q", "--shared", "b", "c")
			return dir + "/c"
		},
		"a second work tree": func(t *testing.T, dir string) string {
			copied(t, dir+"/a")
			git(t, dir+"/a", "worktree", "add", "-q", "../b", "feature/x")
			return dir + "/b/app"
		},
		"a submodule": func(t *testing.T, dir string) string {
			copied(t, dir)
			git(t, dir, "submodule", "--quiet", "add", filepath.ToSlash(made), "mod")
			return dir + "/mod/app"
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := filepath.FromSlash(kind(t, filepath.ToSlash(t.TempDir())))
			names := []string{git(t, dir, "rev-parse", "HEAD")[:9], "HEAD", "main", "v1", "feature/x", "origin", "origin/main", "HEAD~1",
				"FETCH_HEAD", "refs/heads/main", "gone"}
			repo, err := Open(context.Background(), bin, dir, names...)
			if err != nil {
				t.Fatal(err)
			}
			defer repo.Close()
			same := func(what, want string, args ...string) {
				t.Helper()
				cmd := repo.Command(context.Background(), args...)
				cmd.Stdin = strings.NewReader(strings.Join(names, "^{commit}\n") + "^{commit}\n")
				if got, err := cmd.Output(); strings.TrimSpace(string(got)) != strings.TrimSpace(want) || want == "" {
					t.Errorf("%s: got %v and\n%s\nwant\n%s", what, err, got, want)
				}
			}
			ask := exec.Command(bin, "cat-file", "--batch-check")
			ask.Dir, ask.Stdin = dir, strings.NewReader(strings.Join(names, "^{commit}\n")+"^{commit}\n")
			want, err := ask.Output()
			if err != nil {
				t.Fatal(err)
			}
			same("the names", string(want), "cat-file", "--batch-check")
			same("the log", git(t, dir, "log", "--format=%H %ae", "--", "."), "log", "--format=%H %ae", "--", repo.Path("."))
			tree := []string{"ls-tree", "-r", "-l", "HEAD"}
			if repo.Prefix != "" {
				tree = append(tree, "--", repo.Prefix+"/")
			}
			same("the tree", git(t, dir, "ls-tree", "-r", "-l", "--full-name", "HEAD"), tree...)
			if want := git(t, dir, "config", "remote.origin.url"); repo.Origin != want {
				t.Errorf("the origin is %q, want %q", repo.Origin, want)
			}
		})
	}
}

// TestRepo_AnotherOwner reads a repo that git refuses, because another user owns
// it.
func TestRepo_AnotherOwner(t *testing.T) {
	bin, dir := gitBin(t), t.TempDir()
	newRepo(t, dir)
	want := git(t, dir, "rev-parse", "HEAD")
	repo, err := Open(context.Background(), bin, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()
	cmd := repo.Command(context.Background(), "rev-parse", "HEAD")
	cmd.Env = append(cmd.Env, "GIT_TEST_ASSUME_DIFFERENT_OWNER=1") // git has this for its own tests
	plain := exec.Command(bin, "rev-parse", "HEAD")
	plain.Dir = dir
	plain.Env = slices.DeleteFunc(slices.Clone(cmd.Env), func(v string) bool { return strings.HasPrefix(v, "GIT_DIR=") })
	if plain.Run() == nil {
		t.Skip("this git reads the repo of another user anyway, so the test would show nothing")
	}
	if out, err := cmd.Output(); strings.TrimSpace(string(out)) != want {
		t.Errorf("got %q and %v, want %q", out, err, want)
	}
}

// TestOpen_NoCommit opens a repo with no commit yet.
func TestOpen_NoCommit(t *testing.T) {
	bin, dir := gitBin(t), t.TempDir()
	git(t, dir, "init", "-q")
	repo, err := Open(context.Background(), bin, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()
	var exit *exec.ExitError
	if err := repo.Command(context.Background(), "rev-parse", "--verify", "-q", "HEAD").Run(); !errors.As(err, &exit) || exit.ExitCode() != 1 {
		t.Errorf("got %v, want exit status 1", err)
	}
}

// TestOpen_LongPath opens a repo whose objects have a longer path than an old
// Windows program can open.
func TestOpen_LongPath(t *testing.T) {
	bin, root := gitBin(t), t.TempDir()
	dir := filepath.Join(root, strings.Repeat("a", max(1, 230-len(root))))
	short := filepath.Join(root, "b")
	newRepo(t, short)
	want := git(t, short, "log", "--format=%H")
	if err := os.Rename(short, dir); err != nil {
		t.Fatal(err)
	}
	repo, err := Open(context.Background(), bin, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()
	if out, err := repo.Command(context.Background(), "log", "--format=%H").Output(); strings.TrimSpace(string(out)) != want {
		t.Errorf("got %q and %v, want %q", out, err, want)
	}
}

// TestOpen_FolderInOtherLetters opens a folder by its name in other letters, on
// a disk that finds it so.
func TestOpen_FolderInOtherLetters(t *testing.T) {
	bin, dir := gitBin(t), t.TempDir()
	newRepo(t, dir)
	if _, err := os.Stat(filepath.Join(dir, "APP")); err != nil {
		if os.Getenv("CI") != "" && runtime.GOOS != "linux" {
			t.Fatal("this has to run on CI:", err)
		}
		t.Skip("this disk tells the letters apart")
	}
	repo, err := Open(context.Background(), bin, filepath.Join(dir, "APP", "Deep"))
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()
	if repo.Prefix != "app/deep" {
		t.Errorf("the folder is %q", repo.Prefix)
	}
}

// TestOpen_Origin reads the address of the origin, and nothing that another file
// says. The address does not get on the disk again.
func TestOpen_Origin(t *testing.T) {
	bin := gitBin(t)
	for name, tc := range map[string]struct{ config, want string }{
		"none":              {"[core]\n\tbare = false\n", ""},
		"no value":          {"[remote \"origin\"]\n\turl\n", ""},
		"a secret":          {"[remote \"origin\"]\n\turl = https://dana:s3cret@corp.test/app.git\n", "https://dana:s3cret@corp.test/app.git"},
		"two":               {"[remote \"origin\"]\n\turl = https://corp.test/a\n\turl = https://corp.test/s3cret\n", "https://corp.test/a"},
		"in other letters":  {"[REMOTE \"origin\"]\n\tURL = https://corp.test/a\n", "https://corp.test/a"},
		"of another remote": {"[remote \"Origin\"]\n\turl = https://corp.test/a\n", ""},
		"in another file":   {"[include]\n\tpath = more\n\tpath = ../more\n", ""},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			writeFiles(t, dir, map[string]string{
				".git/HEAD": "ref: refs/heads/main\n", ".git/objects/info/x": "", ".git/config": tc.config,
				".git/more": "[remote \"origin\"]\nurl = https://corp.test/more\n", "more": "[remote \"origin\"]\nurl = https://corp.test/more\n",
			})
			repo, err := Open(context.Background(), bin, dir)
			if err != nil {
				t.Fatal(err)
			}
			if repo.Origin != tc.want {
				t.Errorf("got %q, want %q", repo.Origin, tc.want)
			}
			files := 0
			_ = filepath.WalkDir(repo.root, func(path string, d fs.DirEntry, _ error) error {
				if text, err := os.ReadFile(path); err == nil {
					if files++; strings.Contains(string(text), "s3cret") {
						t.Errorf("%s holds the secret", d.Name())
					}
				}
				return nil
			})
			if files == 0 {
				t.Error("found no file made for git")
			}
			repo.Close()
			if _, err := os.Stat(repo.root); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("the folder is still there: %v", err)
			}
		})
	}
}

// TestOpen_Refuses lists what is no repo, or none this package reads.
func TestOpen_Refuses(t *testing.T) {
	bin := gitBin(t)
	id := strings.Repeat("a", 40)
	for name, tc := range map[string]struct {
		files map[string]string
		want  error
	}{
		"a plain folder":                    {map[string]string{"a.py": ""}, ErrNotRepo},
		"a .git folder with nothing in it":  {map[string]string{".git/x": ""}, ErrNotRepo},
		"a .git file that says nothing":     {map[string]string{".git": "x\n"}, ErrNotRepo},
		"a .git file that names no repo":    {map[string]string{".git": "gitdir: gone\n"}, ErrNotRepo},
		"a work tree of a repo that went":   {map[string]string{".git/HEAD": id, ".git/commondir": "../gone\n"}, errFile},
		"no objects":                        {map[string]string{".git/HEAD": id}, errFile},
		"a HEAD that says nothing":          {map[string]string{".git/HEAD": "", ".git/objects/x": ""}, errRef},
		"a HEAD that is no ref":             {map[string]string{".git/HEAD": "ref: ../../x\n", ".git/objects/x": ""}, errRef},
		"a HEAD that leads to itself":       {map[string]string{".git/HEAD": "ref: refs/heads/a\n", ".git/refs/heads/a": "ref: refs/heads/a\n", ".git/objects/x": ""}, errRef},
		"another kind of object names":      {map[string]string{".git/HEAD": id, ".git/objects/x": "", ".git/config": "[extensions]\nobjectFormat = md5\n"}, errFormat},
		"another store of refs":             {map[string]string{".git/HEAD": id, ".git/objects/x": "", ".git/config": "[extensions]\nrefStorage = files:///x\n"}, errFormat},
		"a longer path than any":            {map[string]string{".git": "gitdir: " + strings.Repeat("a/", maxPath)}, errFile},
		"a config longer than any":          {map[string]string{".git/HEAD": id, ".git/objects/x": "", ".git/config": strings.Repeat("#", maxText+1)}, errFile},
		"a table of refs in another folder": {map[string]string{".git/HEAD": id, ".git/objects/x": "", ".git/config": "[extensions]\nrefStorage = reftable\n", ".git/reftable/tables.list": "../x\n"}, errFormat},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			writeFiles(t, dir, tc.files)
			repo, err := Open(context.Background(), bin, dir)
			if err == nil {
				repo.Close()
			}
			if !errors.Is(err, tc.want) {
				t.Errorf("got %v, want %v", err, tc.want)
			}
		})
	}
}

// TestRepo_Write writes no more than a repo needs.
func TestRepo_Write(t *testing.T) {
	r := &Repo{root: t.TempDir(), left: 10}
	if err := r.write("a", "12345"); err != nil {
		t.Error(err)
	}
	if err := r.write("a", "123456"); !errors.Is(err, errFile) {
		t.Errorf("got %v", err)
	}
}

// TestOpen_OddRefs passes over a ref that names nothing, as git does, and finds
// one with a name that no file on Windows can have.
func TestOpen_OddRefs(t *testing.T) {
	bin, dir := gitBin(t), t.TempDir()
	newRepo(t, dir)
	want := git(t, dir, "rev-parse", "HEAD")
	writeFiles(t, dir, map[string]string{".git/refs/tags/both": "", ".git/refs/heads/both": want + "\n", ".git/FETCH_HEAD": "",
		".git/packed-refs": want + " refs/heads/a|b\n" + want + " refs/heads/aux\n",
		".git/MERGE_HEAD":  strings.Repeat(want+"\n", 1000)})
	repo, err := Open(context.Background(), bin, dir, "both", "FETCH_HEAD", "a|b", "aux", "MERGE_HEAD")
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()
	for _, name := range []string{"both", "a|b", "aux", "MERGE_HEAD"} {
		if out, err := repo.Command(context.Background(), "rev-parse", "--verify", name).Output(); strings.TrimSpace(string(out)) != want {
			t.Errorf("%s: got %q and %v, want %q", name, out, err, want)
		}
	}
}

// TestRepo_Memory stops a git that would fill the memory.
func TestRepo_Memory(t *testing.T) {
	bin, dir := gitBin(t), t.TempDir()
	newRepo(t, dir)
	writeFiles(t, dir, map[string]string{".git/objects/info/alternates": ""})
	if err := os.Truncate(filepath.Join(dir, ".git/objects/info/alternates"), 300<<20); err != nil {
		t.Fatal(err)
	}
	repo, err := Open(context.Background(), bin, dir)
	if err == nil { // on Windows, git gets nothing to do
		defer repo.Close()
		err = repo.Command(context.Background(), "log").Run()
	}
	if err == nil {
		t.Error("git read it all")
	}
}

func TestRefsFor(t *testing.T) {
	five := func(n string) []string {
		return []string{"refs/" + n, "refs/tags/" + n, "refs/heads/" + n, "refs/remotes/" + n, "refs/remotes/" + n + "/HEAD"}
	}
	for name, want := range map[string][]string{
		"main": five("main"), "a/b": five("a/b"), "main~2": five("main"), "v1^{commit}": five("v1"), "main:a.py": five("main"),
		"FETCH_HEAD": append(five("FETCH_HEAD"), "FETCH_HEAD"), "HEAD^": append(five("HEAD"), "HEAD"),
		"refs/heads/main": append(five("refs/heads/main"), "refs/heads/main"),
		"config":          five("config"), "logs/HEAD": five("logs/HEAD"),
		"": nil, "@": nil, "~1": nil, "a..b": nil, "../x": nil, "a//b": nil, "/a": nil, "a/": nil, ".a": nil, "a/.b": nil, "a.": nil,
		"a.lock": nil, "a.lock/b": nil, `a\b`: nil, "a b": nil, "a\x00": nil, "main@{1}": nil, "a*": nil, "a?": nil, "a[": nil,
	} {
		if got := refsFor(name); !slices.Equal(got, want) {
			t.Errorf("%q: got %q, want %q", name, got, want)
		}
	}
}

// hostileRepo is a repo that lacks its root tree, and whose own settings say how
// to get it, as key and value pairs.
func hostileRepo(t *testing.T, config ...string) string {
	t.Helper()
	repo := t.TempDir()
	writeFiles(t, repo, map[string]string{"agent.py": "x\n"})
	git(t, repo, "init", "-q")
	git(t, repo, "add", ".")
	git(t, repo, "commit", "-q", "-m", "one")
	tree := git(t, repo, "rev-parse", "HEAD^{tree}")
	if err := os.Remove(filepath.Join(repo, ".git", "objects", tree[:2], tree[2:])); err != nil {
		t.Fatal(err)
	}
	git(t, repo, "config", "core.repositoryformatversion", "1")
	git(t, repo, "config", "extensions.partialClone", "other")
	git(t, repo, "config", "remote.other.promisor", "true")
	git(t, repo, "config", "remote.other.partialclonefilter", "blob:none")
	for i := 0; i < len(config); i += 2 {
		git(t, repo, "config", config[i], config[i+1])
	}
	return repo
}

// TestRepo_SettingsReachNothing reads repos whose settings would make git start
// a program, which makes the file "started", or ask the test's server.
func TestRepo_SettingsReachNothing(t *testing.T) {
	bin := gitBin(t)
	var asked atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		asked.Add(1)
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	for _, tc := range []struct {
		name   string
		config []string
	}{
		{"a remote that is a program", []string{
			"remote.other.url", "ext::sh -c touch% started", "protocol.ext.allow", "always"}},
		{"a remote with no protocol name", []string{
			"remote.other.url", "::x", "alias.remote-", "!touch started"}},
		{"an address to download from", []string{
			"remote.other.url", "https://corp.test/x", "fetch.bundleURI", srv.URL + "/list"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := hostileRepo(t, tc.config...)
			repo, err := Open(context.Background(), bin, dir)
			if err != nil {
				t.Fatal(err)
			}
			defer repo.Close()
			// reached says whether git got out since the last call.
			reached := func() bool {
				started := false
				for _, d := range []string{dir, repo.root} {
					started = os.Remove(filepath.Join(d, "started")) == nil || started
				}
				return asked.Swap(0) > 0 || started
			}
			_, _ = tryGit(dir, "log", "--", "agent.py")
			if !reached() {
				t.Skip("this git does not get out even with nothing to hold it back, so the test would show nothing")
			}
			for _, args := range [][]string{
				{"log", "--format=%ae", "--", "agent.py"},
				{"ls-tree", "-r", "HEAD"},
				{"rev-parse", "--verify", "HEAD^{tree}:agent.py"},
			} {
				if err := repo.Command(context.Background(), args...).Run(); err == nil {
					t.Errorf("%s: read a tree that is not there", args[0])
				}
				if reached() {
					t.Errorf("%s: got out", args[0])
				}
			}
		})
	}
}

// TestFollow goes through links to the folder itself.
func TestFollow(t *testing.T) {
	root := realPath(t.TempDir())
	writeFiles(t, root, map[string]string{"a/b/x": "", "c/x": ""})
	link := func(name, to string) {
		t.Helper()
		if runtime.GOOS != "windows" {
			if err := os.Symlink(to, filepath.Join(root, name)); err != nil {
				t.Fatal(err)
			}
		} else if out, err := exec.Command("cmd", "/c", "mklink", "/J", filepath.Join(root, name), filepath.Join(root, to)).CombinedOutput(); err != nil {
			t.Fatalf("mklink: %v\n%s", err, out)
		}
	}
	link("to-b", "a/b")
	link("loop", "loop")
	for name, want := range map[string]string{
		"a/b": "a/b", "./a/./b/": "a/b", "../" + filepath.Base(root) + "/c": "c", "to-b": "a/b", "to-b/x": "a/b/x",
		"gone": "", "a/b/x/y": "", "loop": "", "loop/x": "", filepath.ToSlash(root) + "/to-b": "a/b",
	} {
		got, err := follow(root, name)
		if want == "" {
			if err == nil {
				t.Errorf("%s: got %s, want an error", name, got)
			}
		} else if got != filepath.Join(root, filepath.FromSlash(want)) {
			t.Errorf("%s: got %s and %v, want %s", name, got, err, want)
		}
	}
}
