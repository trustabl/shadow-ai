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
	// A link is not followed, and a named pipe is never opened: that would wait.
	info, err := root.Lstat(keyName)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("state: cannot read %s: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("state: %s is not a file", path)
	}
	f, err := root.Open(keyName)
	if err != nil {
		return "", fmt.Errorf("state: cannot open %s: %w", path, err)
	}
	defer f.Close()
	if err := owneronly.File(f, path); err != nil {
		return "", fmt.Errorf("state: %w", err)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxKeyBytes+1))
	if err != nil {
		return "", fmt.Errorf("state: cannot read %s: %w", path, err)
	}
	if len(data) > maxKeyBytes {
		return "", fmt.Errorf("state: %s is too big to be a key", path)
	}
	return strings.TrimSpace(string(data)), nil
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
