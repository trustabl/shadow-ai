package state

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/trustabl/shadow-ai/internal/owneronly"
)

// keyName is the file that holds the key a report's stand-in names are made
// with. It is a file of its own: the state file is safe to show when something
// goes wrong, and this one is not.
const keyName = "pseudonym.key"

// maxKeyBytes is the biggest key file that is read.
const maxKeyBytes = 4096

// PseudonymKey is the text of the key file in the state folder dir, or "" when
// there is none. It takes no lock: the file is written once, in one piece. The file
// is made private again before it is read, in case somebody opened it up. The
// errors never hold what is in it.
func PseudonymKey(dir string) (string, error) {
	path := filepath.Join(dir, keyName)
	root, err := os.OpenRoot(dir)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("state: cannot open the state folder %s: %w", dir, err)
	}
	defer root.Close()
	f, err := openFile(root, dir, keyName)
	if f == nil || err != nil {
		return "", err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxKeyBytes+1))
	if err != nil {
		return "", fmt.Errorf("state: cannot read %s: %w", path, err)
	}
	if len(data) > maxKeyBytes {
		return "", fmt.Errorf("state: %s is too big to be a key", path)
	}
	return strings.TrimSpace(string(data)), nil
}

// openFile opens a file of the state folder dir to read it, or gives nil when there is
// none. The file is made private again first, in case somebody opened it up. A link is
// not followed, and a named pipe is never opened: that would wait.
func openFile(root *os.Root, dir, name string) (*os.File, error) {
	path := filepath.Join(dir, name)
	info, err := root.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("state: cannot read %s: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("state: %s is not a file", path)
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, fmt.Errorf("state: cannot open %s: %w", path, err)
	}
	if err := owneronly.File(f, path); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("state: %w", err)
	}
	return f, nil
}

// SetPseudonymKey keeps text in the key file, which only its owner can read. A
// crash leaves the old file or the new one.
func (s *State) SetPseudonymKey(text string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.usable(); err != nil {
		return err
	}
	return writeAtomic(s.root, s.dir, keyName, []byte(text+"\n"))
}

// usable reports why the state folder cannot be written to. The caller holds mu.
func (s *State) usable() error {
	switch {
	case s.root == nil:
		return errors.New("state: this state is held in memory and has no folder to save to")
	case s.closed:
		return errors.New("state: the state folder is closed")
	}
	return nil
}
