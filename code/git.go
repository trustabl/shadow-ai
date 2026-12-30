package code

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/url"
	"os/exec"
	"sort"
	"strings"
	"time"

	"github.com/trustabl/shadow-ai/internal/localgit"
	"github.com/trustabl/shadow-ai/schema"
)

// committerWindow is how far back topCommitter looks.
const committerWindow = 90 * 24 * time.Hour

const (
	gitCallTimeout = 30 * time.Second
	gitMaxOutput   = 16 << 20
)

// gitRunner runs git for read-only questions about the repo a folder is in. It
// gets the repo ready on the first question, and close ends that.
type gitRunner struct {
	bin, dir string
	repo     *localgit.Repo
	err      error // why the repo cannot be read
}

// gitExitError is a git call that ended with a status. It carries the code
// only, never git's output, which can hold a remote address with a secret.
type gitExitError struct{ Code int }

func (e *gitExitError) Error() string { return fmt.Sprintf("git exited with status %d", e.Code) }

// lookGit finds git on the PATH, to ask about the repo that dir is in.
func lookGit(dir string) (*gitRunner, bool) {
	bin, err := exec.LookPath("git")
	if err != nil {
		return nil, false
	}
	return &gitRunner{bin: bin, dir: dir}, true
}

func (g *gitRunner) open(ctx context.Context) (*localgit.Repo, error) {
	if g.repo == nil && g.err == nil {
		g.repo, g.err = localgit.Open(ctx, g.bin, g.dir)
	}
	return g.repo, g.err
}

func (g *gitRunner) close() {
	if g != nil && g.repo != nil {
		g.repo.Close()
	}
}

// output runs git with args and returns its standard output. The error never
// holds git's output.
func (g *gitRunner) output(ctx context.Context, args ...string) ([]byte, error) {
	repo, err := g.open(ctx)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, gitCallTimeout)
	defer cancel()
	cmd := repo.Command(ctx, args...)
	var out, errBuf bytes.Buffer
	cmd.Stdout = &limitedWriter{w: &out, left: gitMaxOutput}
	cmd.Stderr = &limitedWriter{w: &errBuf, left: 64 << 10}
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, errors.New("git timed out")
		}
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return nil, &gitExitError{Code: ee.ExitCode()}
		}
		return nil, errors.New("git could not run")
	}
	return out.Bytes(), nil
}

// limitedWriter keeps at most left bytes and drops the rest without failing,
// so the child is never blocked on a full pipe.
type limitedWriter struct {
	w    *bytes.Buffer
	left int
}

func (l *limitedWriter) Write(p []byte) (int, error) {
	if l.left > 0 {
		n := len(p)
		if n > l.left {
			n = l.left
		}
		l.w.Write(p[:n])
		l.left -= n
	}
	return len(p), nil
}

// cleanRemote turns a remote address into host/path, dropping any user info
// and a port first, or false when it is not a repo address.
func cleanRemote(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if strings.Contains(s, "://") {
		u, err := url.Parse(s)
		if err != nil {
			return "", false
		}
		u.User = nil
		u.Host = u.Hostname()
		s = u.String()
	} else if host, path, ok := strings.Cut(s, ":"); ok && !strings.Contains(host, "/") {
		// The short ssh form, user@host:path. The user is not git everywhere.
		s = "git@" + host[strings.LastIndex(host, "@")+1:] + ":" + strings.TrimPrefix(path, "/")
	}
	return schema.RepoName(s)
}

// remoteRepoName names a repo from its origin remote. The gap is empty when the
// name was read, GapRepoNoRemote when there is no usable origin and
// GapGitFailed when the repo could not be read.
func remoteRepoName(ctx context.Context, g *gitRunner) (name string, gap string) {
	repo, err := g.open(ctx)
	if err != nil {
		return "", GapGitFailed
	}
	name, ok := cleanRemote(repo.Origin)
	if !ok {
		return "", GapRepoNoRemote
	}
	return name, ""
}

// topCommitter returns the address with the most commits on path in the 90 days
// before now, ties to the smallest address. Bots and no-reply addresses do not
// count. The error is non-nil only when git failed; an empty address with a nil
// error means no commit counts.
func topCommitter(ctx context.Context, g *gitRunner, path string, now time.Time) (string, error) {
	const layout = "2006-01-02 15:04:05 +0000"
	now = now.UTC()
	repo, err := g.open(ctx)
	if err != nil {
		return "", err
	}
	out, err := g.output(ctx, "log",
		"--since="+now.Add(-committerWindow).Format(layout),
		"--until="+now.Format(layout),
		"--format=%ae", "--", repo.Path(path))
	if err != nil {
		return "", err
	}
	counts := map[string]int{}
	for _, line := range strings.Split(string(out), "\n") {
		a := strings.ToLower(strings.TrimSpace(line))
		local, _, _ := strings.Cut(a, "@")
		if a == "" || !schema.ValidPerson(a) || strings.Contains(a, "[bot]") ||
			local == "noreply" || local == "no-reply" {
			continue
		}
		counts[a]++
	}
	if len(counts) == 0 {
		return "", nil
	}
	names := make([]string, 0, len(counts))
	for a := range counts {
		names = append(names, a)
	}
	sort.Strings(names)
	best := names[0]
	for _, a := range names[1:] {
		if counts[a] > counts[best] {
			best = a
		}
	}
	return best, nil
}
