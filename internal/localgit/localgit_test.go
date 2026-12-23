package localgit

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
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
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command(bin, append([]string{"-C", repo, "-c", "user.name=Dana", "-c", "user.email=dana@corp.test"}, args...)...)
		cmd.Env = append(cleanEnv(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
		}
		return strings.TrimSpace(string(out))
	}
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
