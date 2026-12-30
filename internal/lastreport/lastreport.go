// Package lastreport keeps a note in the state folder that says where the
// newest report on this machine is. A run writes its report below the folder it
// was started in, so a program started somewhere else could not find it.
package lastreport

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/trustabl/shadow-ai/internal/owneronly"
)

const (
	// FileName is the name of the note in the state folder.
	FileName = "last-report.json"

	version  = 1
	maxBytes = 64 << 10
)

// ErrNone says that no run has left a note in the state folder yet.
var ErrNone = errors.New("no report is on record")

type note struct {
	Version int `json:"version"`
	// Report is the absolute path of the JSON report.
	Report string `json:"report"`
}

// Save notes that file is the newest report. The note is private to the user
// and replaced in one step. Call it while holding the state folder's lock, as a
// run does: two writers would share the temporary file.
func Save(stateDir, file string) error {
	path := filepath.Join(stateDir, FileName)
	file, err := filepath.Abs(file)
	if err != nil {
		return fmt.Errorf("cannot write %s: %w", path, err)
	}
	data, err := json.Marshal(note{Version: version, Report: file})
	if err != nil {
		return fmt.Errorf("cannot write %s: %w", path, err)
	}
	root, err := openFolder(stateDir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()

	const temp = FileName + ".tmp"
	_ = root.Remove(temp) // left by a run that was stopped
	f, err := root.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("cannot write %s: %w", path, err)
	}
	if err = owneronly.File(f, filepath.Join(stateDir, temp)); err == nil {
		_, err = f.Write(append(data, '\n'))
	}
	if closing := f.Close(); err == nil {
		err = closing
	}
	if err == nil {
		err = root.Rename(temp, FileName)
	}
	if err != nil {
		_ = root.Remove(temp)
		return fmt.Errorf("cannot write %s: %w", path, err)
	}
	return nil
}

// Load gives the absolute path of the newest report. The error is ErrNone when
// no run has left a note. The report itself may be gone by now.
func Load(stateDir string) (string, error) {
	path := filepath.Join(stateDir, FileName)
	root, err := openFolder(stateDir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "", ErrNone
	case err != nil:
		return "", err
	}
	defer func() { _ = root.Close() }()

	info, err := root.Lstat(FileName)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "", ErrNone
	case err != nil:
		return "", fmt.Errorf("cannot read %s: %w", path, err)
	case !info.Mode().IsRegular():
		return "", fmt.Errorf("%s is not a plain file", path)
	}
	f, err := root.Open(FileName)
	if err != nil {
		return "", fmt.Errorf("cannot read %s: %w", path, err)
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return "", fmt.Errorf("cannot read %s: %w", path, err)
	}
	if len(data) > maxBytes {
		return "", fmt.Errorf("%s is larger than 64 KiB", path)
	}

	var n note
	if err := json.Unmarshal(data, &n); err != nil {
		return "", fmt.Errorf("%s is damaged: %w", path, err)
	}
	if n.Version > version {
		return "", fmt.Errorf("%s was written by a newer version of trustabl-discover", path)
	}
	if n.Version != version || !filepath.IsAbs(n.Report) {
		return "", fmt.Errorf("%s is damaged", path)
	}
	return n.Report, nil
}

// openFolder opens the state folder. On Linux and macOS, one that other users can
// write to is refused, because they could name a report of their own in it.
func openFolder(dir string) (*os.Root, error) {
	info, err := os.Stat(dir)
	if err != nil {
		return nil, err
	}
	if err := owneronly.CheckFolder(dir, info); err != nil {
		return nil, err
	}
	return os.OpenRoot(dir)
}
