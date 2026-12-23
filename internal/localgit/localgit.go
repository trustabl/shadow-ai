// Package localgit builds the git calls that read a repo on this machine. A
// repo can come from anyone, so nothing in its own git config may start a
// program or open a connection.
package localgit

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

// Command is a git call in repo that only reads. bin is the git program. The
// call has no user or system config, no hooks, no file system monitor, no
// prompt and no pager, and it never goes to get an object the repo lacks.
//
// So a repo of another user is safe to read, as in a container or a CI job
// that mounts it, and the call allows it: repo alone, not a repo around it or
// below it. Git before 2.38 takes that setting only from a file, and still
// refuses the repo.
func Command(ctx context.Context, bin, repo string, args ...string) *exec.Cmd {
	full := []string{
		"-c", "core.fsmonitor=false",
		"-c", "core.hooksPath=" + os.DevNull,
		"-c", "log.showSignature=false",
		"-c", "core.quotePath=false",
		"-c", "fetch.bundleURI=",
		"-c", "safe.directory=" + gitPath(repo),
		"-C", repo,
	}
	cmd := exec.CommandContext(ctx, bin, append(full, args...)...)
	cmd.Env = env()
	cmd.WaitDelay = 2 * time.Second
	return cmd
}

// gitPath is the path git knows the folder repo by: a full one, with its links
// followed and with forward slashes.
func gitPath(repo string) string {
	abs, err := filepath.Abs(repo)
	if err != nil {
		return ""
	}
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		abs = real
	}
	return filepath.ToSlash(abs)
}

// env holds only the variables git needs to run and the ones that hold it
// back.
//
// A repo that lacks an object can say in its own config where git gets it: a
// remote, which can be a program, or an address to download from first. With
// GIT_NO_LAZY_FETCH a newer git never goes there. For an older one an empty
// GIT_ALLOW_PROTOCOL allows no remote, whatever any config says, and Command
// empties fetch.bundleURI, the address, which git does not hold to that rule.
// The setting protocol.allow=never is not enough: git reads a repo's own
// protocol.<name>.allow first.
func env() []string {
	var out []string
	for _, k := range []string{"PATH", "SystemRoot", "TEMP", "TMP", "TMPDIR"} {
		if v, ok := os.LookupEnv(k); ok {
			out = append(out, k+"="+v)
		}
	}
	return append(out,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_TERMINAL_PROMPT=0",
		"GIT_ASKPASS=",
		"SSH_ASKPASS=",
		"GIT_PAGER=cat",
		"PAGER=cat",
		"GIT_OPTIONAL_LOCKS=0",
		"GIT_LITERAL_PATHSPECS=1",
		"GIT_ALLOW_PROTOCOL=",
		"GIT_NO_LAZY_FETCH=1",
		"LC_ALL=C",
	)
}
