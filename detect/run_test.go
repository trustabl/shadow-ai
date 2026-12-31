package detect

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

func notElevated(t *testing.T) {
	t.Helper()
	old := isElevated
	isElevated = func() bool { return false }
	t.Cleanup(func() { isElevated = old })
}

// helperMode puts a copy of the test binary named helper first on PATH and
// sets the mode the child runs in.
func helperMode(t *testing.T, mode string) {
	t.Helper()
	helperNamed(t, "helper", mode)
}

// helperNamed is helperMode with another name. It returns the folder of the copy.
func helperNamed(t *testing.T, name, mode string) string {
	t.Helper()
	notElevated(t)
	dir := t.TempDir()
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	src, err := os.Open(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	dst, err := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_WRONLY, 0o755)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(dst, src); err != nil {
		t.Fatal(err)
	}
	if err := dst.Close(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("DETECT_HELPER", mode)
	return dir
}

func TestRunProgram_RefusesPaths(t *testing.T) {
	notElevated(t)
	for _, n := range []string{"../x", "a/b", `C:\x`, ""} {
		if _, err := runProgram(context.Background(), n); err == nil {
			t.Errorf("%q: no error", n)
		}
	}
}

func TestRunProgram_Output(t *testing.T) {
	helperMode(t, "print")
	got, err := runProgram(context.Background(), "helper")
	if err != nil || string(got) != "hello\n" {
		t.Fatalf("got %q, %v", got, err)
	}
}

// glab reads settings from the folder it runs in, and older ones take the server from
// there. That folder may hold somebody else's files, and a token goes to that server.
func TestRunProgram_GlabRunsInItsOwnFolder(t *testing.T) {
	same := func(a, b string) bool {
		x, errX := os.Stat(a)
		y, errY := os.Stat(b)
		return errX == nil && errY == nil && os.SameFile(x, y)
	}
	for _, name := range []string{"glab", "helper"} {
		own, here := helperNamed(t, name, "folder"), t.TempDir()
		t.Chdir(here)
		got, err := runProgram(context.Background(), name)
		if err != nil {
			t.Fatal(err)
		}
		want := here
		if name == "glab" {
			want = own
		}
		if !same(string(got), want) {
			t.Errorf("%s ran in %q, want %q", name, got, want)
		}
	}
}

func TestRunProgram_ErrorHoldsNoOutput(t *testing.T) {
	secret := "tok-" + strconv.Itoa(os.Getpid())
	helperMode(t, "fail")
	t.Setenv("DETECT_HELPER_SECRET", secret)
	out, err := runProgram(context.Background(), "helper")
	if err == nil {
		t.Fatal("no error")
	}
	if !strings.Contains(err.Error(), "exited with code 3") {
		t.Errorf("err = %q", err)
	}
	if strings.Contains(err.Error(), secret) {
		t.Error("error holds program output")
	}
	if len(out) != 0 {
		t.Error("output returned with an error")
	}
}

func TestRunProgram_TimesOut(t *testing.T) {
	helperMode(t, "sleep")
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := runProgram(ctx, "helper")
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("err = %v, want a timeout", err)
	}
	// The helper sleeps 30s, so returning well before that shows that
	// runProgram stopped it at the timeout. The margin is for a slow start:
	// the helper is a fresh copy of the test binary, and a loaded machine or
	// an antivirus scan can hold it for seconds before it runs.
	if d := time.Since(start); d > 20*time.Second {
		t.Errorf("took %s, so runProgram waited for the helper", d)
	}
}

func TestRunProgram_OutputCap(t *testing.T) {
	helperMode(t, "flood")
	_, err := runProgram(context.Background(), "helper")
	if err == nil || !strings.Contains(err.Error(), "more than 1 MiB") {
		t.Fatalf("err = %v", err)
	}
}

func TestRunProgram_ElevatedRefuses(t *testing.T) {
	old := isElevated
	isElevated = func() bool { return true }
	t.Cleanup(func() { isElevated = old })
	if _, err := runProgram(context.Background(), "helper"); !errors.Is(err, errElevated) {
		t.Fatalf("err = %v", err)
	}
}

func TestChildEnv(t *testing.T) {
	got := childEnv([]string{"A=1", "NO_COLOR=0"})
	want := []string{
		"GH_NO_UPDATE_NOTIFIER=1", "GH_PROMPT_DISABLED=1",
		"GLAB_SEND_TELEMETRY=false", "GLAB_CHECK_UPDATE=false",
		"AZURE_CORE_COLLECT_TELEMETRY=false",
		"CLOUDSDK_CORE_DISABLE_USAGE_REPORTING=true",
		"CLOUDSDK_COMPONENT_MANAGER_DISABLE_UPDATE_CHECK=true",
		"CLOUDSDK_CORE_DISABLE_PROMPTS=1",
		"SF_DISABLE_TELEMETRY=true", "SF_AUTOUPDATE_DISABLE=true",
		"SFDX_DISABLE_TELEMETRY=true", "SFDX_AUTOUPDATE_DISABLE=true",
		"DO_NOT_TRACK=1", "NO_COLOR=1",
	}
	if len(got) < 2 || got[0] != "A=1" || got[1] != "NO_COLOR=0" {
		t.Fatalf("given entries lost: %v", got)
	}
	tail := got[2:]
	if strings.Join(tail, "\n") != strings.Join(want, "\n") {
		t.Fatalf("tail = %v", tail)
	}
}

func TestChildEnv_DropsTrustablVariables(t *testing.T) {
	got := childEnv([]string{
		"PATH=/usr/bin", "HOME=/home/dana",
		"TRUSTABL_OKTA_TOKEN=example", "trustabl_slack_token=example",
		"TRUSTABL_COLLECTOR_TOKEN=example",
	})
	has := func(prefix string) bool {
		for _, e := range got {
			if strings.HasPrefix(e, prefix) {
				return true
			}
		}
		return false
	}
	for _, gone := range []string{"TRUSTABL_OKTA_TOKEN", "trustabl_slack_token", "TRUSTABL_COLLECTOR_TOKEN"} {
		if has(gone + "=") {
			t.Errorf("%s reached the child", gone)
		}
	}
	for _, kept := range []string{"PATH=", "HOME="} {
		if !has(kept) {
			t.Errorf("%s was dropped", kept)
		}
	}
}
