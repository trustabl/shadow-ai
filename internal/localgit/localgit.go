// Package localgit builds the git calls that read a repo on this machine. A
// repo can come from anyone, so nothing in its own git config may start a
// program or open a connection.
package localgit

import (
	"context"
	"os"
	"os/exec"
	"time"
)

// Command is a git call in repo that only reads. bin is the git program. The
// call has no user or system config, no hooks, no file system monitor, no
// prompt and no pager.
func Command(ctx context.Context, bin, repo string, args ...string) *exec.Cmd {
	full := []string{
		"-c", "core.fsmonitor=false",
		"-c", "core.hooksPath=" + os.DevNull,
		"-c", "log.showSignature=false",
		"-c", "core.quotePath=false",
		"-C", repo,
	}
	cmd := exec.CommandContext(ctx, bin, append(full, args...)...)
	cmd.Env = env()
	cmd.WaitDelay = 2 * time.Second
	return cmd
}

// env holds only the variables git needs to run and the ones that hold it
// back. An empty GIT_ALLOW_PROTOCOL allows no protocol, whatever any config
// says. The setting protocol.allow=never is not enough: git reads a repo's own
// protocol.<name>.allow first, and a repo that lacks an object can name a
// remote to get it from that is a program.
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
