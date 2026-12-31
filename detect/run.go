package detect

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// errElevated is returned for every program when the tool runs with extra
// rights, because PATH can hold folders a user can write.
var errElevated = errors.New("detect: programs found on PATH are not run as root, SYSTEM or elevated")

// isElevated is a variable so tests can change it.
var isElevated = elevated

var programName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// capWriter keeps at most max bytes. A write past the cap fails and cancels
// the run, so the program stops at once.
type capWriter struct {
	buf    bytes.Buffer
	max    int
	over   bool
	cancel context.CancelFunc
}

func (w *capWriter) Write(p []byte) (int, error) {
	if w.buf.Len()+len(p) > w.max {
		w.over = true
		w.cancel()
		return 0, errors.New("detect: output cap passed")
	}
	return w.buf.Write(p)
}

// runProgram runs a program found on PATH by its bare name and returns its
// standard output. Errors name the program only, never its arguments or
// output.
func runProgram(ctx context.Context, name string, args ...string) ([]byte, error) {
	if isElevated() {
		return nil, errElevated
	}
	if !programName.MatchString(name) {
		return nil, errors.New("detect: not a program name")
	}
	path, err := exec.LookPath(name)
	if err != nil {
		return nil, errors.New("detect: " + name + " was not found")
	}
	ctx, cancelTimeout := context.WithTimeout(ctx, programTimeout)
	defer cancelTimeout()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	out := &capWriter{max: maxProgramOutput, cancel: cancel}
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Stdin = nil
	cmd.Stdout = out
	cmd.Stderr = nil
	cmd.Env = childEnv(os.Environ())
	if name == "glab" {
		// Older versions also take the server from the settings of the repo they run in.
		// That may be somebody else's, so glab runs where it is installed.
		cmd.Dir = filepath.Dir(path)
	}
	cmd.WaitDelay = 2 * time.Second
	runErr := cmd.Run()

	switch {
	case out.over:
		return nil, errors.New("detect: " + name + " printed more than 1 MiB")
	case runErr == nil:
		return out.buf.Bytes(), nil
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return nil, errors.New("detect: " + name + " timed out")
	}
	var exit *exec.ExitError
	if errors.As(runErr, &exit) && ctx.Err() == nil {
		return nil, errors.New("detect: " + name + " exited with code " + strconv.Itoa(exit.ExitCode()))
	}
	return nil, errors.New("detect: " + name + " could not run")
}

// childEnv drops every TRUSTABL_ entry, so a program found on PATH never sees
// a source's credential or the collector token. It then adds the opt-outs for
// update checks, prompts and telemetry after the rest, so they win. glab sends its
// telemetry to its default server with the token in GITLAB_TOKEN, whichever server that
// token is for.
func childEnv(env []string) []string {
	out := make([]string, 0, len(env)+12)
	for _, e := range env {
		if strings.HasPrefix(strings.ToUpper(e), "TRUSTABL_") {
			continue
		}
		out = append(out, e)
	}
	return append(out,
		"GH_NO_UPDATE_NOTIFIER=1",
		"GH_PROMPT_DISABLED=1",
		"GLAB_SEND_TELEMETRY=false",
		"GLAB_CHECK_UPDATE=false",
		"AZURE_CORE_COLLECT_TELEMETRY=false",
		"CLOUDSDK_CORE_DISABLE_USAGE_REPORTING=true",
		"CLOUDSDK_COMPONENT_MANAGER_DISABLE_UPDATE_CHECK=true",
		"CLOUDSDK_CORE_DISABLE_PROMPTS=1",
		"SF_DISABLE_TELEMETRY=true",
		"SF_AUTOUPDATE_DISABLE=true",
		"SFDX_DISABLE_TELEMETRY=true",
		"SFDX_AUTOUPDATE_DISABLE=true",
		"DO_NOT_TRACK=1",
		"NO_COLOR=1",
	)
}
