package state

import (
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// seenName is the file that holds what each source saw, for the next run to compare
// with. It is a file of its own, so that it can be deleted on its own, and a run that
// keeps nothing leaves none.
const seenName = "seen.json.gz"

// The biggest file that is read, and the most that may come out of it.
var maxSeenFile, maxSeenBytes int64 = 64 << 20, 256 << 20

// LoadSeen is what SaveSeen kept last, or nil when nothing is kept. The errors never
// hold what is in it.
func (s *State) LoadSeen() ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.usable(); err != nil {
		return nil, err
	}
	f, err := openFile(s.root, s.dir, seenName)
	if f == nil || err != nil {
		return nil, err
	}
	defer f.Close()
	path := filepath.Join(s.dir, seenName)
	info, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("state: cannot read %s: %w", path, err)
	}
	if info.Size() > maxSeenFile {
		return nil, fmt.Errorf("state: %s is too big", path)
	}
	var data []byte
	z, err := gzip.NewReader(f)
	if err == nil {
		data, err = io.ReadAll(io.LimitReader(z, maxSeenBytes+1))
	}
	var disk *os.PathError
	switch {
	case errors.As(err, &disk):
		return nil, fmt.Errorf("state: cannot read %s: %w", path, err)
	case err != nil:
		return nil, fmt.Errorf("state: %s is damaged", path)
	case int64(len(data)) > maxSeenBytes:
		return nil, fmt.Errorf("state: %s is too big", path)
	}
	return data, nil
}

// SaveSeen keeps data for LoadSeen in place of what was kept. Only its owner can read
// the file, and a crash leaves the old one or the new one.
func (s *State) SaveSeen(data []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.usable(); err != nil {
		return err
	}
	var out bytes.Buffer
	z := gzip.NewWriter(&out) // with no time in it, so the same data is the same file
	if _, err := z.Write(data); err != nil {
		return fmt.Errorf("state: cannot pack %s: %w", seenName, err)
	}
	if err := z.Close(); err != nil {
		return fmt.Errorf("state: cannot pack %s: %w", seenName, err)
	}
	if int64(len(data)) > maxSeenBytes || int64(out.Len()) > maxSeenFile {
		return fmt.Errorf("state: there is too much for %s", filepath.Join(s.dir, seenName))
	}
	return writeAtomic(s.root, s.dir, seenName, out.Bytes())
}

// DropSeen deletes what SaveSeen kept, and what a run that was stopped while it saved
// left behind.
func (s *State) DropSeen() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.usable(); err != nil {
		return err
	}
	for _, name := range []string{seenName, seenName + tempEnd} {
		if err := s.root.Remove(name); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("state: cannot delete %s: %w", filepath.Join(s.dir, name), err)
		}
	}
	return nil
}
