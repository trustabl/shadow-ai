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
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command(bin, append([]string{"-C", repo, "-c", "user.name=Dana", "-c", "user.email=dana@corp.test"}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull)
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
	git("config", "remote.other.url", "ext::sh -c touch% started")
	git("config", "protocol.ext.allow", "always")
	git("config", "fetch.bundleURI", bundles)
	return repo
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
