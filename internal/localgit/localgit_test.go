package localgit

import (
	"context"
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

// hostileRepo is a repo that lacks its root tree, and whose own config says to
// get it from a remote that is a program: it makes the file "started" in the
// repo. bundles is an address git asks for a list of bundles first.
func hostileRepo(t *testing.T, bin, bundles string) string {
	t.Helper()
	repo := t.TempDir()
	git := func(args ...string) string { return gitIn(t, bin, repo, args...) }
	if err := os.WriteFile(filepath.Join(repo, "agent.py"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("init", "-q")
	git("add", ".")
	git("commit", "-q", "-m", "one")
	tree := git("rev-parse", "HEAD^{tree}")
	if err := os.Remove(filepath.Join(repo, ".git", "objects", tree[:2], tree[2:])); err != nil {
		t.Fatal(err)
	}
	git("config", "core.repositoryformatversion", "1")
	git("config", "extensions.partialClone", "other")
	git("config", "remote.other.promisor", "true")
	git("config", "remote.other.partialclonefilter", "blob:none")
	git("config", "remote.other.url", "ext::sh -c touch% started")
	git("config", "protocol.ext.allow", "always")
	git("config", "fetch.bundleURI", bundles)
	return repo
}

// gitIn runs git in dir as a person would, and gives its output.
func gitIn(t *testing.T, bin, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command(bin, append([]string{"-C", dir, "-c", "user.name=Dana", "-c", "user.email=dana@corp.test"}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

// TestCommand_RepoOfAnotherUser reads repos as if someone else owned them:
// GIT_TEST_ASSUME_DIFFERENT_OWNER is git's own switch for that.
func TestCommand_RepoOfAnotherUser(t *testing.T) {
	bin, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git is not installed")
	}
	parent := t.TempDir()
	repo := filepath.Join(parent, "repo")
	other := filepath.Join(repo, "other")
	for _, dir := range []string{repo, other} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		gitIn(t, bin, dir, "init", "-q")
		gitIn(t, bin, dir, "commit", "-q", "--allow-empty", "-m", "one")
	}
	work := filepath.Join(parent, "work")
	gitIn(t, bin, repo, "worktree", "add", "-q", work)
	gitIn(t, bin, parent, "init", "-q", "--bare", "bare")
	link := filepath.Join(parent, "link")
	if err := os.Symlink(repo, link); err != nil {
		link = ""
	}
	sub := filepath.Join(repo, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}

	run := func(cmd *exec.Cmd) error {
		cmd.Env = append(cmd.Env, "GIT_TEST_ASSUME_DIFFERENT_OWNER=1")
		return cmd.Run()
	}
	// Show that git refuses a repo of another user, and lets the command line
	// allow it, which it does from 2.38 on.
	refuses := exec.Command(bin, "-C", repo, "rev-parse", "HEAD")
	refuses.Env = env()
	if run(refuses) == nil {
		t.Skip("this git reads a repo of another user, so the test would show nothing")
	}
	allows := exec.Command(bin, "-c", "safe.directory=*", "-C", repo, "rev-parse", "HEAD")
	allows.Env = env()
	if run(allows) != nil {
		t.Skip("this git takes safe.directory only from a file")
	}

	t.Chdir(repo)
	for _, tc := range []struct{ name, repo string }{
		{"a full path", repo},
		{"the folder it runs in", "."},
		{"a path with a dot in it", filepath.Join(parent, ".", "repo") + string(filepath.Separator)},
		{"a link to it", link},
		{"a work tree of it", work},
		{"a bare repo", filepath.Join(parent, "bare")},
	} {
		if tc.repo == "" {
			continue
		}
		if err := run(Command(context.Background(), bin, tc.repo, "rev-parse", "--git-dir")); err != nil {
			t.Errorf("%s: %v", tc.name, err)
		}
	}
	// Only the folder that was named is allowed: not the repo around it.
	if err := run(Command(context.Background(), bin, sub, "rev-parse", "--git-dir")); err == nil {
		t.Error("a folder inside a repo of another user: git read the repo around it")
	}
}

func TestCommand_RepoConfigReachesNothing(t *testing.T) {
	bin, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git is not installed")
	}
	var asked atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		asked.Add(1)
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()
	repo := hostileRepo(t, bin, srv.URL+"/list")
	// reached says what git did since the last call.
	reached := func() (started, connected bool) {
		return os.Remove(filepath.Join(repo, "started")) == nil, asked.Swap(0) > 0
	}

	// Show that git does both when nothing holds it back. An old git does not
	// know fetch.bundleURI, and Git for Windows may have no sh to start.
	_ = exec.Command(bin, "-C", repo, "log", "--", "agent.py").Run()
	started, connected := reached()
	if !started && runtime.GOOS != "windows" {
		t.Error("git did not start the program, so this test shows nothing about it")
	}
	if !started && !connected {
		t.Skip("this git does neither, so the test would show nothing")
	}

	for _, args := range [][]string{
		{"log", "--format=%ae", "--", "agent.py"},
		{"ls-tree", "-r", "HEAD"},
		{"rev-parse", "--verify", "HEAD^{tree}:agent.py"},
	} {
		for _, name := range []string{"this git", "a git too old for GIT_NO_LAZY_FETCH"} {
			cmd := Command(context.Background(), bin, repo, args...)
			if name != "this git" {
				cmd.Env = slices.DeleteFunc(cmd.Env, func(v string) bool { return v == "GIT_NO_LAZY_FETCH=1" })
			}
			if err := cmd.Run(); err == nil {
				t.Errorf("%s, git %s: read a tree that is not there", name, args[0])
			}
			started, connected := reached()
			if started {
				t.Errorf("%s, git %s: started the program in the repo's config", name, args[0])
			}
			if connected {
				t.Errorf("%s, git %s: connected to the address in the repo's config", name, args[0])
			}
		}
	}
}
