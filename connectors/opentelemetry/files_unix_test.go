//go:build unix

package opentelemetry

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connector/connectortest"
)

// Reading a pipe would wait for ever for something to be written.
func TestSync_WaitsOnNoPipe(t *testing.T) {
	dir := t.TempDir()
	pipe := filepath.Join(dir, "pipe.json")
	if err := syscall.Mkfifo(pipe, 0o644); err != nil {
		t.Skipf("no pipe here: %v", err)
	}
	write(t, dir, "in.json", oneAgent("1", "A", "a"), 0)
	out := run(t, defaultLimits, dir)
	wantAgents(t, out, map[string][]string{"bot/A": {"a"}})
	wantGaps(t, out, GapFilesNotTraces)

	out = run(t, defaultLimits, pipe)
	wantGaps(t, out, GapFilesNotTraces, GapNoSpans)
	if out.Read != 0 {
		t.Errorf("read = %d", out.Read)
	}
}

func TestSync_SaysWhatItMayNotRead(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root may read anything")
	}
	dir := t.TempDir()
	closed := write(t, dir, "closed.json", oneAgent("1", "A", "a"), 0)
	if err := os.Chmod(closed, 0); err != nil {
		t.Fatal(err)
	}
	out := run(t, defaultLimits, closed)
	if g := out.SortedGaps()[0]; g.Name != GapFilesUnreadable || g.Reason != connector.CodeMissingPermission || out.Read != 0 {
		t.Errorf("gap = %+v, read = %d", g, out.Read)
	}
	_, err := New().Try(t.Context(), connectortest.Input(map[string]string{"path": closed}, nil))
	if p := connector.ProblemOf(err); p.Code != connector.CodeMissingPermission || !strings.HasPrefix(p.Message, "closed.json: could not be opened.") {
		t.Errorf("a trial says %+v", p)
	}

	sub := filepath.Join(dir, "sub")
	write(t, dir, "sub/a.json", oneAgent("2", "B", "b"), 0)
	if err := os.Chmod(sub, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(sub, 0o755) })
	wantGaps(t, run(t, defaultLimits, dir), GapFilesUnreadable, GapNoSpans)
}
