package state

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
)

// ErrLocked means another run is using the state folder. Open wraps it with
// the folder, so test for it with errors.Is.
var ErrLocked = errors.New("state: another run is using the state folder")

// ErrPackaged means that Windows gives the app this program runs in its own
// copy of AppData, and that the state folder cannot be used from there.
// ResolveDir and Open wrap it with the folder, so test for it with errors.Is.
var ErrPackaged = errors.New("state: Windows gives this app its own copy of AppData, and the state folder cannot be used from there")

// State is the small state kept between runs. It is safe for use by several
// goroutines.
type State struct {
	mu         sync.Mutex
	agents     idTable
	devices    idTable
	connectors map[string]*connector

	// Set by Open. A State from New has no folder and cannot be saved.
	dir    string
	root   *os.Root
	lock   *os.File
	closed bool
}

// New returns an empty State held in memory.
func New() *State {
	return &State{
		agents:     newIDTable(),
		devices:    newIDTable(),
		connectors: map[string]*connector{},
	}
}

// DefaultDir is the state folder used when none is given: trustabl-discover
// in the user's config folder.
func DefaultDir() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("state: cannot find the user config folder: %w", err)
	}
	return filepath.Join(base, "trustabl-discover"), nil
}

// Open takes the lock on the state folder, making the folder when it is not
// there, and reads the state in it. A folder with no state file gives an empty
// State. A state file that is damaged, or newer than this version, is an
// error: the state is never silently started over. When another run holds the
// folder the error wraps ErrLocked. Close the State to release the lock.
func Open(dir string) (*State, error) {
	if dir == "" {
		return nil, errors.New("state: no state folder given")
	}
	if err := prepareFolder(dir); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("state: cannot open the state folder %s: %w", dir, err)
	}
	lock, err := openLock(root, dir)
	if err != nil {
		_ = root.Close()
		return nil, err
	}
	s, err := load(root, dir)
	if err != nil {
		_ = unlock(lock)
		_ = lock.Close()
		_ = root.Close()
		return nil, err
	}
	s.dir, s.root, s.lock = dir, root, lock
	return s, nil
}

// load reads the state file in the folder, or gives an empty State when there
// is none.
func load(root *os.Root, dir string) (*State, error) {
	f, err := root.Open(stateName)
	if errors.Is(err, fs.ErrNotExist) {
		return New(), nil
	}
	if err != nil {
		return nil, fmt.Errorf("state: cannot read %s in %s: %w", stateName, dir, err)
	}
	defer f.Close()
	path := filepath.Join(dir, stateName)
	info, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("state: cannot read %s: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("state: %s is not a regular file", path)
	}
	data, err := readLimited(f, path)
	if err != nil {
		return nil, err
	}
	return decode(data, path)
}

// Close releases the lock. It is safe to call twice.
func (s *State) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lock == nil || s.closed {
		return nil
	}
	s.closed = true
	return errors.Join(unlock(s.lock), s.lock.Close(), s.root.Close())
}

// Save writes the state to disk, replacing the old file in one step. A State
// from New, or one that is closed, cannot be saved.
func (s *State) Save() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.root == nil {
		return errors.New("state: this state is held in memory and has no folder to save to")
	}
	if s.closed {
		return errors.New("state: the state folder is closed")
	}
	data, err := s.encode()
	if err != nil {
		return err
	}
	return writeAtomic(s.root, s.dir, data)
}
