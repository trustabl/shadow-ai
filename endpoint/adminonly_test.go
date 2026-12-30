//go:build linux || darwin || windows

package endpoint

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// TestAdminOnly looks at a file the system itself keeps, and at one that is
// not there.
func TestAdminOnly(t *testing.T) {
	file := "/etc/passwd"
	if runtime.GOOS == "windows" {
		file = filepath.Join(os.Getenv("SystemRoot"), "System32", "ntdll.dll")
	}
	if held, err := adminOnly(file); !held || err != nil {
		t.Errorf("%s: %v %v", file, held, err)
	}
	if held, err := adminOnly(filepath.Join(t.TempDir(), "gone")); held || err == nil {
		t.Errorf("a file that is not there: %v %v", held, err)
	}
}
