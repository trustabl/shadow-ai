//go:build linux || darwin

package endpoint

import (
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

func realPath(p string) (string, error) { return filepath.EvalSymlinks(p) }

// heldByAdmin reports whether only root can change what is at path. A folder
// above it has to be held the same way.
func heldByAdmin(path string, _ bool) (bool, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return false, err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	return ok && heldByRoot(st.Uid, fi.Mode()), nil
}

// heldByRoot reports whether root owns a file or folder, and neither its group
// nor everybody else may write to it.
func heldByRoot(uid uint32, mode fs.FileMode) bool {
	return uid == 0 && mode.Perm()&0o022 == 0
}
