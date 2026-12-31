package owneronly

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

// TryWrite says why nothing could be written to dir or, when dir is not there, to the
// folder that it would be made in. It makes an empty folder there and takes it away.
func TryWrite(dir string) error {
	for {
		_, err := os.Stat(dir)
		if err == nil {
			break
		}
		// A link that leads nowhere is there, and a folder cannot be made in its place.
		_, link := os.Lstat(dir)
		up := filepath.Dir(dir)
		if link == nil || up == dir || !errors.Is(err, fs.ErrNotExist) {
			return reason(err)
		}
		dir = up
	}
	made, err := os.MkdirTemp(dir, ".trustabl-discover-")
	if err != nil {
		return reason(err)
	}
	return reason(os.Remove(made))
}

// reason is an error without the path, which the caller names.
func reason(err error) error {
	var at *fs.PathError
	if errors.As(err, &at) {
		return at.Err
	}
	return err
}
