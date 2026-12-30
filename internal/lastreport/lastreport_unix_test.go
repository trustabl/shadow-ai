//go:build !windows

package lastreport_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/trustabl/shadow-ai/internal/lastreport"
)

// Someone else who can write to the folder could name a report of their own.
func TestAFolderOthersCanWriteToIsRefused(t *testing.T) {
	dir := t.TempDir()
	save(t, dir, filepath.Join(dir, "report.json"))
	if err := os.Chmod(dir, 0o777); err != nil {
		t.Fatal(err)
	}
	const want = "other users can write to the folder"
	if _, err := lastreport.Load(dir); err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("Load: got %v, want %q", err, want)
	}
	if err := lastreport.Save(dir, filepath.Join(dir, "report.json")); err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("Save: got %v, want %q", err, want)
	}
}
