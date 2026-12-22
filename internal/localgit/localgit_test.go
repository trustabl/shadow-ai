package localgit

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// hostileRepo is a repo that lacks its root tree, and whose own config names
// a remote to get it from that is a program: it makes the file "started" in
// the repo.
func hostileRepo(t *testing.T, bin string) string {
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
	return repo
}

func TestCommand_RepoConfigStartsNothing(t *testing.T) {
	bin, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git is not installed")
	}
	repo := hostileRepo(t, bin)
	started := func() bool {
		err := os.Remove(filepath.Join(repo, "started"))
		return err == nil
	}

	// Show that git starts the program when nothing holds it back.
	free := exec.Command(bin, "-C", repo, "log", "--", "agent.py")
	_ = free.Run()
	if !started() {
		if runtime.GOOS == "windows" {
			t.Skip("this git cannot start the program, so the test would show nothing")
		}
		t.Fatal("git did not start the program, so this test shows nothing")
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
			if started() {
				t.Errorf("%s, git %s: started the program in the repo's config", name, args[0])
			}
		}
	}
}
