//go:build !windows

package state

// ResolveDir gives the folder that the state files of dir are in. Only
// Windows keeps them in another one.
func ResolveDir(dir string) (string, error) {
	return dir, nil
}

// sentAway reports whether err says that Windows sends a file of dir to
// another folder.
func sentAway(string, error) bool {
	return false
}
