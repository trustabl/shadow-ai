package code

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/trustabl/shadow-ai/pseudonym"
)

const (
	// MinAnalyzerVersion is the oldest Analyzer whose JSON this package reads.
	MinAnalyzerVersion = "0.1.13"
	// DefaultAnalyzerTimeout is how long one Analyzer scan may run.
	DefaultAnalyzerTimeout = 10 * time.Minute

	versionCallTimeout = 30 * time.Second
	checkTimeout       = time.Minute // for CheckAnalyzer's scan of an empty folder
	analyzerWaitDelay  = 5 * time.Second
	analyzerMaxStderr  = 64 << 10
)

// maxAnalyzerOutput is the most standard output read from one scan. It is a
// variable so a test can lower it.
var maxAnalyzerOutput int64 = 256 << 20

// analyzer is a located open-source Analyzer.
type analyzer struct {
	path, version string
	timeout       time.Duration
}

var versionPattern = regexp.MustCompile(`^(dev|[0-9]+\.[0-9]+\.[0-9]+([-+][0-9A-Za-z.-]+)?)$`)

// parseAnalyzerVersion reads the first line of `version` output,
// "Trustabl <version>", dropping an optional leading v.
func parseAnalyzerVersion(out []byte) (string, bool) {
	line, _, _ := strings.Cut(string(out), "\n")
	line = strings.TrimSpace(line)
	rest, ok := strings.CutPrefix(line, "Trustabl ")
	if !ok {
		return "", false
	}
	rest = strings.TrimPrefix(strings.TrimSpace(rest), "v")
	if !versionPattern.MatchString(rest) {
		return "", false
	}
	return rest, true
}

// versionAtLeast reports whether v is at least min, comparing the three
// numeric parts. A suffix is ignored and dev is always accepted.
func versionAtLeast(v, min string) bool {
	if v == "dev" {
		return true
	}
	a, b := versionParts(v), versionParts(min)
	for i := range a {
		if a[i] != b[i] {
			return a[i] > b[i]
		}
	}
	return true
}

func versionParts(v string) [3]int {
	if i := strings.IndexAny(v, "-+"); i >= 0 {
		v = v[:i]
	}
	var out [3]int
	for i, p := range strings.SplitN(v, ".", 3) {
		out[i], _ = strconv.Atoi(p)
	}
	return out
}

// analyzerEnv is the environment of every Analyzer call. The key of the
// stand-ins is this tool's own, so the Analyzer does not get it.
func analyzerEnv() []string {
	env := slices.DeleteFunc(os.Environ(), func(v string) bool {
		name, _, _ := strings.Cut(v, "=")
		return strings.EqualFold(name, pseudonym.KeyVariable)
	})
	return append(env, "CI=1", "TRUSTABL_TELEMETRY=disabled")
}

// capWriter keeps at most max bytes and records when more arrived, dropping
// the rest without failing so the child never blocks on a full pipe.
type capWriter struct {
	buf      bytes.Buffer
	max      int64
	overflow bool
}

func (c *capWriter) Write(p []byte) (int, error) {
	room := c.max - int64(c.buf.Len())
	if room < 0 {
		room = 0
	}
	n := len(p)
	if int64(n) > room {
		c.overflow = true
		p = p[:room]
	}
	c.buf.Write(p)
	return n, nil
}

// locateAnalyzer finds the Analyzer (path, or "trustabl" on the PATH when
// path is empty) and checks its version. The gap is "" on success.
func locateAnalyzer(ctx context.Context, path string, timeout time.Duration) (analyzer, string) {
	if path == "" {
		p, err := exec.LookPath("trustabl")
		if err != nil {
			return analyzer{}, GapAnalyzerNotInstalled
		}
		path = p
	}
	// Run the same program whatever a call's folder is: a relative path would
	// be resolved against the scanned repo by the scan call.
	abs, err := filepath.Abs(path)
	if err != nil {
		return analyzer{}, GapAnalyzerNotInstalled
	}
	path = abs
	vctx, cancel := context.WithTimeout(ctx, versionCallTimeout)
	defer cancel()
	cmd := exec.CommandContext(vctx, path, "version")
	cmd.Env = analyzerEnv()
	cmd.WaitDelay = 2 * time.Second
	out := &capWriter{max: 4 << 10}
	cmd.Stdout = out
	if err := cmd.Run(); err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) || vctx.Err() != nil {
			return analyzer{}, GapAnalyzerVersionUnknown
		}
		return analyzer{}, GapAnalyzerNotInstalled
	}
	v, ok := parseAnalyzerVersion(out.buf.Bytes())
	if !ok {
		return analyzer{}, GapAnalyzerVersionUnknown
	}
	if !versionAtLeast(v, MinAnalyzerVersion) {
		return analyzer{version: v}, GapAnalyzerTooOld
	}
	if timeout <= 0 {
		timeout = DefaultAnalyzerTimeout
	}
	return analyzer{path: path, version: v, timeout: timeout}, ""
}

// CheckAnalyzer tells what a scan would get from the Analyzer (path, or "trustabl" on
// the PATH when path is empty): its version, when it could be read, and the gap that
// every scan would have. It has the Analyzer read an empty folder, offline, as a scan
// does, since only that shows whether its rules are here and fit it.
func CheckAnalyzer(ctx context.Context, path string) (version, gap string) {
	a, gap := locateAnalyzer(ctx, path, checkTimeout)
	if gap != "" {
		return a.version, gap
	}
	dir, err := os.MkdirTemp("", "trustabl-discover-check-")
	if err != nil {
		return a.version, GapAnalyzerFailed
	}
	defer os.RemoveAll(dir)
	data, gap := a.scan(ctx, dir)
	if gap != "" {
		return a.version, gap
	}
	switch got, err := decodeAnalysis(data); {
	case err != nil:
		return a.version, GapAnalyzerBadOutput
	case got.RulesStale:
		return a.version, GapAnalyzerRulesStale
	case got.RulesSkipped > 0:
		return a.version, GapAnalyzerRulesSkipped
	}
	return a.version, ""
}

// scan runs the Analyzer on repo, offline, and returns its JSON on standard
// output or a gap. Standard error is used to classify the exit and is never
// returned.
func (a analyzer) scan(ctx context.Context, repo string) ([]byte, string) {
	abs, err := filepath.Abs(repo)
	if err != nil {
		return nil, GapAnalyzerFailed
	}
	timeout := a.timeout
	if timeout <= 0 {
		timeout = DefaultAnalyzerTimeout
	}
	sctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(sctx, a.path, "scan", "--format", "json", "--no-rules-update", abs)
	cmd.Dir = abs
	cmd.Env = analyzerEnv()
	cmd.Stdin = nil
	cmd.WaitDelay = analyzerWaitDelay
	stdout := &capWriter{max: maxAnalyzerOutput}
	stderr := &capWriter{max: analyzerMaxStderr}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	runErr := cmd.Run()
	if sctx.Err() == context.DeadlineExceeded {
		return nil, GapAnalyzerTimeout
	}
	code := 0
	if runErr != nil {
		var ee *exec.ExitError
		if !errors.As(runErr, &ee) {
			if errors.Is(runErr, exec.ErrWaitDelay) {
				// A leftover child held the pipes; the exit itself was clean.
				code = 0
			} else {
				return nil, GapAnalyzerFailed
			}
		} else {
			code = ee.ExitCode()
		}
	}
	switch code {
	case 0, 1:
		if stdout.overflow || !json.Valid(stdout.buf.Bytes()) {
			return nil, GapAnalyzerBadOutput
		}
		return stdout.buf.Bytes(), ""
	case 2:
		msg := strings.ToLower(stderr.buf.String())
		switch {
		case strings.Contains(msg, "valid license"):
			return nil, GapAnalyzerWrongBinary
		case strings.Contains(msg, "none cached locally"):
			return nil, GapAnalyzerRulesNotCached
		}
	}
	return nil, GapAnalyzerFailed
}
