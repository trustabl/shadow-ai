//go:build !windows

package localgit

import "path/filepath"

// realPath is the path of the folder dir without the links on the way to it.
// It is dir when that cannot be told.
func realPath(dir string) string {
	if path, err := filepath.EvalSymlinks(dir); err == nil {
		return path
	}
	return dir
}
