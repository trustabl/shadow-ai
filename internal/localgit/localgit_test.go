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

// cleanEnv is this process's environment without git's own variables, which a
// git hook sets and which would change what the test's git calls do.
func cleanEnv() []string {
	return slices.DeleteFunc(os.Environ(), func(v string) bool {
		return strings.HasPrefix(strings.ToUpper(v), "GIT_")
	})
}

// hostileRepo is a repo that lacks its root tree, and whose own config says
// how to get it, as key and value pairs.
func hostileRepo(t *testing.T, bin string, config ...string) string {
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
	for i := 0; i < len(config); i += 2 {
		git("config", config[i], config[i+1])
	}
	return repo
}

// gitIn runs git in dir as a person would, and gives its output.
func gitIn(t *testing.T, bin, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command(bin, append([]string{"-C", dir, "-c", "user.name=Dana", "-c", "user.email=dana@corp.test"}, args...)...)
	cmd.Env = append(cleanEnv(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull)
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
	if runtime.GOOS == "windows" { // where only an administrator can make other links
		err = exec.Command("cmd", "/c", "mklink", "/J", link, repo).Run()
	} else {
		err = os.Symlink(repo, link)
	}
	if err != nil {
		t.Fatal(err)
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

	read := func(repo string) error {
		cmd, err := Command(context.Background(), bin, repo, "rev-parse", "--git-dir")
		if err != nil {
			return err
		}
		return run(cmd)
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
		if err := read(tc.repo); err != nil {
			t.Errorf("%s: %v", tc.name, err)
		}
	}
	// Only the folder that was named is allowed: not the repo around it.
	if err := read(sub); err == nil {
		t.Error("a folder inside a repo of another user: git read the repo around it")
	}
}

// TestCommand_RepoConfigReachesNothing reads repos whose config would make git
// start a program, which makes the file "started", or ask the test's server.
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

	for _, tc := range []struct {
		name   string
		config []string
	}{
		{"a remote that is a program", []string{
			"remote.other.url", "ext::sh -c touch% started", "protocol.ext.allow", "always"}},
		// The name of the protocol is empty here, and so is an entry of an
		// empty GIT_ALLOW_PROTOCOL.
		{"a remote with no protocol name", []string{
			"remote.other.url", "::x", "alias.remote-", "!touch started"}},
		{"an address to download from", []string{
			"remote.other.url", "https://corp.test/x", "fetch.bundleURI", srv.URL + "/list"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := hostileRepo(t, bin, tc.config...)
			// reached says whether git got out since the last call.
			reached := func() bool {
				started := os.Remove(filepath.Join(repo, "started")) == nil
				return asked.Swap(0) > 0 || started
			}
			free := exec.Command(bin, "-C", repo, "log", "--", "agent.py")
			free.Env = append(cleanEnv(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull)
			_ = free.Run()
			if !reached() {
				t.Skip("this git does not get out even with nothing to hold it back, so the test would show nothing")
			}
			for _, args := range [][]string{
				{"log", "--format=%ae", "--", "agent.py"},
				{"ls-tree", "-r", "HEAD"},
				{"rev-parse", "--verify", "HEAD^{tree}:agent.py"},
			} {
				for _, git := range []string{"this git", "a git too old for GIT_NO_LAZY_FETCH"} {
					cmd, err := Command(context.Background(), bin, repo, args...)
					if err != nil {
						t.Fatal(err)
					}
					if git != "this git" {
						cmd.Env = slices.DeleteFunc(cmd.Env, func(v string) bool { return v == "GIT_NO_LAZY_FETCH=1" })
					}
					if err := cmd.Run(); err == nil {
						t.Errorf("%s, %s: read a tree that is not there", git, args[0])
					}
					if reached() {
						t.Errorf("%s, %s: got out", git, args[0])
					}
				}
			}
		})
	}
}
