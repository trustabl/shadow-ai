//go:build linux || darwin || windows

package endpoint

import "path/filepath"

// adminOnly reports whether only an administrator can change the file, or what
// is in the folder, at path. The folders above count as well: whoever can take
// one over can put another file in its place. With a link on the way, so do the
// folders the link leads to.
func adminOnly(path string) (bool, error) {
	real, err := realPath(path)
	if err != nil {
		return false, err
	}
	for _, p := range uniqueSorted([]string{filepath.Clean(path), real}) {
		for above := false; ; above = true {
			if held, err := heldByAdmin(p, above); !held || err != nil {
				return false, err
			}
			up := filepath.Dir(p)
			if up == p {
				break
			}
			p = up
		}
	}
	return true, nil
}
