package code

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCleanRemote(t *testing.T) {
	good := []string{
		"https://github.com/Acme/Agents.git",
		"git@github.com:acme/agents.git",
		"ssh://git@github.com:22/acme/agents.git",
		"https://x-access-token:PLANTEDSECRET@github.com/acme/agents.git",
		"https://github.com:443/acme/agents.git",
		"ssh://git@ssh.github.com:443/acme/agents.git",
		"org-1234@github.com:acme/agents.git",
		"git@github.com:/acme/agents.git",
		"github.com:acme/agents.git",
	}
	for _, raw := range good {
		got, ok := cleanRemote(raw)
		if !ok || got != "github.com/acme/agents" {
			t.Errorf("cleanRemote(%q) = %q, %v", raw, got, ok)
		}
		if strings.Contains(got, "PLANTEDSECRET") {
			t.Errorf("secret leaked for %q", raw)
		}
	}
	for raw, want := range map[string]string{
		"https://git.corp.test:8443/acme/agents.git":                      "git.corp.test/acme/agents",
		"ssh://git@git.corp.test:2222/acme/agents.git":                    "git.corp.test/acme/agents",
		"https://acme@dev.azure.com/acme/platform/_git/agents":            "dev.azure.com/acme/platform/agents",
		"https://x:PLANTEDSECRET@dev.azure.com/acme/A%20Team/_git/agents": "dev.azure.com/acme/a-team/agents",
		"git@ssh.dev.azure.com:v3/acme/A%20Team/agents":                   "dev.azure.com/acme/a-team/agents",
		"acme@vs-ssh.visualstudio.com:v3/acme/platform/agents":            "dev.azure.com/acme/platform/agents",
	} {
		if got, ok := cleanRemote(raw); !ok || got != want {
			t.Errorf("cleanRemote(%q) = %q, %v; want %q", raw, got, ok, want)
		}
	}
	for _, raw := range []string{
		"/home/dana/agents", "file:///tmp/x", "https://github.com/acme", "", "https://x:PLANTEDSECRET@github.com/acme",
		`C:\repos\acme\agents`, "../acme:old/agents", "x:PLANTEDSECRET@github.com/acme/agents", "https://[::1]:8443/acme/agents",
	} {
		got, ok := cleanRemote(raw)
		if ok || got != "" {
			t.Errorf("cleanRemote(%q) = %q, %v; want false", raw, got, ok)
		}
	}
}

// gitOrSkip gives a runner for the repo at dir.
func gitOrSkip(t *testing.T, dir string) *gitRunner {
	t.Helper()
	g, ok := lookGit(dir)
	if !ok {
		t.Skip("git not installed")
	}
	t.Cleanup(g.close)
	return g
}

func TestRemoteRepoName(t *testing.T) {
	ctx := context.Background()
	repo := gitRepo(t, map[string]string{"a.txt": "x"}, "https://github.com/acme/agents.git", nil)
	if name, gap := remoteRepoName(ctx, gitOrSkip(t, repo)); name != "github.com/acme/agents" || gap != "" {
		t.Errorf("got %q, %q", name, gap)
	}
	bare := gitRepo(t, map[string]string{"a.txt": "x"}, "", nil)
	if name, gap := remoteRepoName(ctx, gitOrSkip(t, bare)); name != "" || gap != GapRepoNoRemote {
		t.Errorf("no origin: got %q, %q", name, gap)
	}
	plain := t.TempDir()
	if name, gap := remoteRepoName(ctx, gitOrSkip(t, plain)); name != "" || gap != GapGitFailed {
		t.Errorf("not a repo: got %q, %q", name, gap)
	}
	// A remote with a secret never shows up in a failure.
	secret := gitRepo(t, nil, "https://x:PLANTEDSECRET@github.com/acme", nil)
	name, gap := remoteRepoName(ctx, gitOrSkip(t, secret))
	if name != "" || gap != GapRepoNoRemote || strings.Contains(name+gap, "PLANTEDSECRET") {
		t.Errorf("secret remote: got %q, %q", name, gap)
	}
}

func TestGit_IgnoresRepoConfigThatRuns(t *testing.T) {
	ctx := context.Background()
	marker := filepath.ToSlash(filepath.Join(t.TempDir(), "ran"))
	repo := gitRepo(t, map[string]string{"src/a.py": "x"}, "https://github.com/acme/agents.git",
		[]testCommit{{Email: "dana@corp.test", Date: "2026-11-20T00:00:00Z", Files: map[string]string{"src/a.py": "y"}}})
	cfg := "[core]\n\tfsmonitor = touch " + marker + "\n\tpager = touch " + marker + "\n"
	f, err := os.OpenFile(filepath.Join(repo, ".git", "config"), os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(cfg); err != nil {
		t.Fatal(err)
	}
	f.Close()

	// Prove the hostile config runs when git is not locked down.
	cmd := exec.Command("git", "-C", repo, "status")
	cmd.Env = testGitEnv()
	_ = cmd.Run()
	if _, err := os.Stat(marker); err != nil {
		t.Skip("this git does not run the hostile config here, so the test would prove nothing")
	}
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}

	g := gitOrSkip(t, repo)
	remoteRepoName(ctx, g)
	topCommitter(ctx, g, "src/a.py", time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("repo config ran a command")
	}
}

func TestTopCommitter(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	bot := "49699333+bot[bot]@users.noreply.github.com"
	a := func(c string) map[string]string { return map[string]string{"src/a.py": c} }
	commits := []testCommit{
		{"lee@corp.test", "2026-01-01T00:00:00Z", a("0")},
		{"dana@corp.test", "2026-11-20T00:00:00Z", a("1")},
		{"dana@corp.test", "2026-11-20T01:00:00Z", a("2")},
		{"sam@corp.test", "2026-11-25T00:00:00Z", a("3")},
		{bot, "2026-11-26T00:00:00Z", a("4")},
		{bot, "2026-11-26T01:00:00Z", a("5")},
		{bot, "2026-11-26T02:00:00Z", a("6")},
		{"sam@corp.test", "2026-11-27T00:00:00Z", map[string]string{"b.py": "1"}},
		{"dana@corp.test", "2026-11-27T01:00:00Z", map[string]string{"b.py": "2"}},
	}
	g := gitOrSkip(t, gitRepo(t, nil, "", commits))
	for _, tc := range []struct {
		path, want string
	}{
		{"src/a.py", "dana@corp.test"},
		{".", "dana@corp.test"},
		{"b.py", "dana@corp.test"}, // tie, byte order
		{"none.py", ""},
	} {
		got, err := topCommitter(ctx, g, tc.path, now)
		if got != tc.want || err != nil {
			t.Errorf("topCommitter(%q) = %q, %v; want %q, nil", tc.path, got, err, tc.want)
		}
	}
}
