//go:build !windows

package localgit

import "path/filepath"

// follow gives the path of name, as one of the repo's files has it, seen from the
// folder base. The path has no links in it.
func follow(base, name string) (string, error) {
	if !filepath.IsAbs(name) {
		name = base + "/" + name
	}
	return filepath.EvalSymlinks(name)
}

// checkObjects has nothing to look for here. Only Windows signs in to a server
// because a path names it.
func checkObjects(string) error { return nil }

// realPath is the path of the folder dir without the links on the way to it. It
// is dir when that cannot be told.
func realPath(dir string) string {
	if path, err := filepath.EvalSymlinks(dir); err == nil {
		return path
	}
	return dir
}
