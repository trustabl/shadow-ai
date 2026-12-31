package repos

import (
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/trustabl/shadow-ai/connector"
)

const (
	// clonePrefix names every clone folder, so a sweep can find leftovers.
	clonePrefix = "trustabl-discover-clone-"
	// cloneTimeout is how long one clone may run.
	cloneTimeout = 5 * time.Minute

	// gitStderrCap is how much of git's error text is read, only to classify it.
	gitStderrCap = 64 << 10
	// gitRemoveTries is how often a clone folder removal is tried.
	gitRemoveTries = 3
)

// gitCloner runs git to clone one repo with every safety switch on.
type gitCloner struct {
	// git is the program to run. "" means git on PATH.
	git string
	// run runs the command. nil means cmd.Run(). Tests use it to look at the
	// command.
	run func(*exec.Cmd) error
	// timeout bounds one clone. 0 means cloneTimeout.
	timeout time.Duration
	// allow adds URL schemes beyond https. For tests.
	allow map[string]bool
}

// cloneDir is the folder tree one clone lives in.
type cloneDir struct {
	root   string // the clone folder
	repo   string // root/repo, where git clones to (not created up front)
	parent string // the work folder root was made in
}

// newCloneDir makes a private clone folder in workDir ("" means the system
// temp folder), with empty hooks, template and home folders inside.
func newCloneDir(workDir string) (*cloneDir, error) {
	if workDir == "" {
		workDir = os.TempDir()
	}
	parent, err := filepath.Abs(workDir)
	if err != nil {
		return nil, err
	}
	root, err := os.MkdirTemp(parent, clonePrefix)
	if err != nil {
		return nil, err
	}
	d := &cloneDir{root: root, repo: filepath.Join(root, "repo"), parent: parent}
	if err := os.Chmod(root, 0o700); err != nil && runtime.GOOS != "windows" {
		_ = os.RemoveAll(root)
		return nil, err
	}
	for _, sub := range []string{"hooks", "template", "home"} {
		if err := os.Mkdir(filepath.Join(root, sub), 0o700); err != nil {
			_ = os.RemoveAll(root)
			return nil, err
		}
	}
	return d, nil
}

// remove deletes the whole clone folder. It tries three times, since a
// scanner or an indexer can hold a file for a moment.
func (d *cloneDir) remove() error {
	var err error
	for i := 0; i < gitRemoveTries; i++ {
		if err = os.RemoveAll(d.root); err == nil {
			return nil
		}
		if i < gitRemoveTries-1 {
			time.Sleep(100 * time.Millisecond)
		}
	}
	return err
}

// cloneError is a clone failure reduced to a short code. It never holds
// text from git, the URL or the credential.
type cloneError struct{ Code string }

func (e *cloneError) Error() string { return "git clone failed: " + e.Code }

// lookPath finds the git program.
func (g *gitCloner) lookPath() (string, error) {
	name := g.git
	if name == "" {
		name = "git"
	}
	return exec.LookPath(name)
}

const (
	// gitMinMajor and gitMinMinor are the oldest git that reads the
	// credential and the config switches. GIT_CONFIG_COUNT needs 2.31 and
	// GIT_CONFIG_GLOBAL and GIT_CONFIG_SYSTEM need 2.32.
	gitMinMajor = 2
	gitMinMinor = 32
	// gitVersionTimeout bounds the version check.
	gitVersionTimeout = 15 * time.Second
	// gitVersionCap is how much of the version text is read.
	gitVersionCap = 4 << 10
)

var gitVersionRe = regexp.MustCompile(`^git version (\d+)\.(\d+)(?:\.\d+)?`)

// MinGit is the oldest git that clones a repo for a source.
var MinGit = fmt.Sprintf("%d.%d", gitMinMajor, gitMinMinor)

// Git is what a source finds when it looks for the git to clone with.
type Git struct {
	Found bool
	// Version is empty when git did not tell it.
	Version string
	// TooOld is true for a version before MinGit.
	TooOld bool
}

// FindGit looks for the git that a source clones with, and asks for its version.
func FindGit(ctx context.Context) Git {
	g := &gitCloner{}
	if _, err := g.lookPath(); err != nil {
		return Git{}
	}
	version, err := g.checkVersion(ctx)
	return Git{Found: true, Version: version, TooOld: version != "" && err != nil}
}

// checkVersion refuses a git older than MinGit. On an older git the credential
// switch is ignored and the machine's own config is read. Nothing git prints
// is given back except the version, which an old git has too.
func (g *gitCloner) checkVersion(ctx context.Context) (string, error) {
	gitPath, err := g.lookPath()
	if err != nil {
		return "", connector.Problemf(connector.CodeProviderError, "could not tell the git version")
	}
	cctx, cancel := context.WithTimeout(ctx, gitVersionTimeout)
	defer cancel()
	var out gitCapBuffer
	out.max = gitVersionCap
	cmd := exec.CommandContext(cctx, gitPath, "--version")
	var env []string
	if v, ok := os.LookupEnv("PATH"); ok {
		env = append(env, "PATH="+v)
	}
	cmd.Env = append(env, "LANG=C", "LC_ALL=C", "GIT_CONFIG_NOSYSTEM=1")
	cmd.Stdout = &out
	cmd.WaitDelay = 5 * time.Second
	run := g.run
	if run == nil {
		run = func(c *exec.Cmd) error { return c.Run() }
	}
	if err := run(cmd); err != nil {
		return "", connector.Problemf(connector.CodeProviderError, "could not tell the git version")
	}
	m := gitVersionRe.FindStringSubmatch(strings.TrimSpace(out.String()))
	if m == nil {
		return "", connector.Problemf(connector.CodeProviderError, "could not tell the git version")
	}
	version := strings.TrimPrefix(m[0], "git version ")
	major, _ := strconv.Atoi(m[1])
	minor, _ := strconv.Atoi(m[2])
	if major < gitMinMajor || (major == gitMinMajor && minor < gitMinMinor) {
		return version, connector.Problemf(connector.CodeProviderError, "git %s or later is needed, and this git is %d.%d", MinGit, major, minor)
	}
	return version, nil
}

// clone clones rawURL at depth one into d.repo. auth, when set, is a full
// Authorization header value; it reaches git only through the environment.
// Errors are a *cloneError or the caller's context error.
func (g *gitCloner) clone(ctx context.Context, rawURL, auth string, d *cloneDir) error {
	u, err := url.Parse(rawURL)
	if err != nil {
		return &cloneError{Code: "protocol_refused"}
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "https" && !g.allow[scheme] {
		return &cloneError{Code: "protocol_refused"}
	}
	if u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Opaque != "" || u.Host == "" {
		return &cloneError{Code: "protocol_refused"}
	}
	if strings.ContainsAny(auth, "\r\n\x00") {
		return &cloneError{Code: "failed"}
	}
	gitPath, err := g.lookPath()
	if err != nil {
		return &cloneError{Code: "failed"}
	}

	timeout := g.timeout
	if timeout == 0 {
		timeout = cloneTimeout
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var stderr gitCapBuffer
	cmd := exec.CommandContext(cctx, gitPath, cloneArgs(d, rawURL)...)
	cmd.Env = cloneEnv(d, scheme, auth, os.LookupEnv)
	cmd.Dir = d.root
	cmd.Stderr = &stderr
	cmd.WaitDelay = 10 * time.Second

	run := g.run
	if run == nil {
		run = func(c *exec.Cmd) error { return c.Run() }
	}
	if err := run(cmd); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if cctx.Err() != nil {
			return &cloneError{Code: "timeout"}
		}
		return &cloneError{Code: classify(stderr.String())}
	}
	return nil
}

// cloneArgs is the git command line, without the program name. Every safety
// switch is here, so no config file decides it.
func cloneArgs(d *cloneDir, rawURL string) []string {
	return []string{
		"-c", "credential.helper=",
		"-c", "http.followRedirects=false",
		"-c", "core.hooksPath=" + filepath.Join(d.root, "hooks"),
		"-c", "core.symlinks=false",
		"-c", "core.fsmonitor=false",
		"-c", "core.protectNTFS=true",
		"-c", "core.protectHFS=true",
		"-c", "core.longpaths=true",
		"-c", "submodule.recurse=false",
		"-c", "filter.lfs.smudge=",
		"-c", "filter.lfs.process=",
		"-c", "filter.lfs.required=false",
		"clone",
		"--depth", "1",
		"--single-branch",
		"--no-tags",
		"--no-recurse-submodules",
		"--template=" + filepath.Join(d.root, "template"),
		"--",
		rawURL,
		d.repo,
	}
}

// gitPassEnv are the only names copied from the machine's environment, for
// proxies and certificates. GIT_SSL_NO_VERIFY is never passed.
var gitPassEnv = []string{
	"HTTPS_PROXY", "HTTP_PROXY", "NO_PROXY",
	"https_proxy", "http_proxy", "no_proxy",
	"ALL_PROXY", "all_proxy",
	"SSL_CERT_FILE", "SSL_CERT_DIR",
	"GIT_SSL_CAINFO", "GIT_SSL_CAPATH",
}

// cloneEnv builds git's whole environment from nothing: a short allow-list,
// the safety variables, and the credential as one config entry.
func cloneEnv(d *cloneDir, scheme, auth string, lookup func(string) (string, bool)) []string {
	tmp := os.TempDir()
	var env []string
	if v, ok := lookup("PATH"); ok {
		env = append(env, "PATH="+v)
	}
	env = append(env,
		"HOME="+filepath.Join(d.root, "home"),
		"TMPDIR="+tmp,
		"TEMP="+tmp,
		"TMP="+tmp,
		"LANG=C",
		"LC_ALL=C",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_SYSTEM="+os.DevNull,
		"GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_ATTR_NOSYSTEM=1",
		"GIT_TERMINAL_PROMPT=0",
		"GIT_ASKPASS=",
		"SSH_ASKPASS=",
		"GCM_INTERACTIVE=never",
		"GIT_ALLOW_PROTOCOL="+scheme,
		"GIT_PROTOCOL_FROM_USER=0",
		"GIT_LFS_SKIP_SMUDGE=1",
		"GIT_NO_REPLACE_OBJECTS=1",
		"GIT_CEILING_DIRECTORIES="+d.parent,
	)
	seen := map[string]bool{}
	for _, name := range gitPassEnv {
		v, ok := lookup(name)
		if !ok {
			continue
		}
		// Windows names ignore case: one entry is enough.
		if runtime.GOOS == "windows" {
			key := strings.ToUpper(name)
			if seen[key] {
				continue
			}
			seen[key] = true
		}
		env = append(env, name+"="+v)
	}
	if auth != "" {
		env = append(env,
			"GIT_CONFIG_COUNT=1",
			"GIT_CONFIG_KEY_0=http.extraHeader",
			"GIT_CONFIG_VALUE_0=Authorization: "+auth,
		)
	}
	return env
}

var gitStatusRe = regexp.MustCompile(`returned error: (\d{3})`)

// classify turns git's error text into a short code. The text itself is
// never kept.
func classify(stderr string) string {
	low := strings.ToLower(stderr)
	if strings.Contains(low, "not allowed") && (strings.Contains(low, "transport") || strings.Contains(low, "protocol")) {
		return "protocol_refused"
	}
	if strings.Contains(low, "unable to update url base from redirection") {
		return "redirect_refused"
	}
	if m := gitStatusRe.FindStringSubmatch(stderr); m != nil {
		status, _ := strconv.Atoi(m[1])
		switch {
		case status == 401 || status == 403:
			return "refused"
		case status == 404:
			return "not_found"
		case status >= 300 && status < 400:
			return "redirect_refused"
		}
	}
	switch {
	case strings.Contains(low, "authentication failed"),
		strings.Contains(low, "could not read username"),
		strings.Contains(low, "invalid username or password"):
		return "refused"
	case strings.Contains(low, "not found"):
		return "not_found"
	case strings.Contains(low, "could not resolve host"),
		strings.Contains(low, "failed to connect"),
		strings.Contains(low, "couldn't connect to server"),
		strings.Contains(low, "connection refused"):
		return "unreachable"
	}
	return "failed"
}

// tidy removes everything from dir that is not a plain file or folder, and
// returns how many entries it removed. The top-level .git is left alone. A
// tree of more than max bytes gives a too_large error.
func tidy(dir string, max int64) (removed int, err error) {
	gitDir := filepath.Join(dir, ".git")
	var total int64
	walkErr := filepath.WalkDir(dir, func(path string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == gitDir && e.IsDir() {
			return fs.SkipDir
		}
		typ := e.Type()
		switch {
		case typ.IsDir():
			return nil
		case typ.IsRegular():
			info, err := e.Info()
			if err != nil {
				return err
			}
			total += info.Size()
			if total > max {
				return &cloneError{Code: "too_large"}
			}
			return nil
		default:
			if err := os.Remove(path); err != nil {
				return err
			}
			removed++
			return nil
		}
	})
	return removed, walkErr
}

// sweep removes clone folders in workDir that are older than PassTimeout, left
// by an earlier pass that died. No live pass runs longer, so a folder that old
// is never in use. Errors are ignored.
func sweep(workDir string, now time.Time) {
	entries, err := os.ReadDir(workDir)
	if err != nil {
		return
	}
	cutoff := now.Add(-PassTimeout)
	for _, e := range entries {
		if !e.IsDir() || !strings.HasPrefix(e.Name(), clonePrefix) {
			continue
		}
		info, err := e.Info()
		if err != nil || !info.ModTime().Before(cutoff) {
			continue
		}
		_ = os.RemoveAll(filepath.Join(workDir, e.Name()))
	}
}

// gitCapBuffer keeps the first gitStderrCap bytes written to it and drops the
// rest, without ever reporting a short write.
type gitCapBuffer struct {
	buf bytes.Buffer
	// max is the cap. 0 means gitStderrCap.
	max int
}

func (b *gitCapBuffer) Write(p []byte) (int, error) {
	limit := b.max
	if limit == 0 {
		limit = gitStderrCap
	}
	if room := limit - b.buf.Len(); room > 0 {
		if len(p) < room {
			room = len(p)
		}
		b.buf.Write(p[:room])
	}
	return len(p), nil
}

func (b *gitCapBuffer) String() string { return b.buf.String() }
