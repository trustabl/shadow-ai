package state

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/trustabl/shadow-ai/internal/owneronly"
)

const (
	stateName   = "state.json"
	lockName    = "state.lock"
	tempEnd     = ".tmp"
	tempName    = stateName + tempEnd
	fileVersion = 1

	// timeLayout is how every time is spelled in the file: UTC, whole seconds.
	timeLayout = "2006-01-02T15:04:05Z"
)

// maxStateBytes is the biggest state file that is read.
var maxStateBytes int64 = 256 << 20

// beforeRename is a test hook run after the temp file is written and before
// it replaces the state file. It is nil in use.
var beforeRename func() error

// fileState is the state file.
type fileState struct {
	Version    int                      `json:"version"`
	Agents     []fileID                 `json:"agents"`
	Devices    []fileID                 `json:"devices"`
	Connectors map[string]fileConnector `json:"connectors"`
}

// fileID is one stored id. Keys are the keys the id was first given. An entry
// may have none: when a split hands a record a new id made from a key that was
// first given another id, that key stays with the other id.
type fileID struct {
	ID        string   `json:"id"`
	Key       string   `json:"key"`
	FirstSeen string   `json:"first_seen"`
	Keys      []string `json:"keys,omitempty"`
}

type fileConnector struct {
	Announced bool   `json:"announced,omitempty"`
	Skipped   bool   `json:"skipped,omitempty"`
	LastOK    string `json:"last_ok,omitempty"`
}

// encode returns the state file for s. The caller holds mu. The bytes depend
// only on what s holds: entries and keys are sorted.
func (s *State) encode() ([]byte, error) {
	out := fileState{
		Version:    fileVersion,
		Agents:     s.agents.entries(),
		Devices:    s.devices.entries(),
		Connectors: map[string]fileConnector{},
	}
	for id, c := range s.connectors {
		fc := fileConnector{Announced: c.announced, Skipped: c.skipped}
		if !c.lastOK.IsZero() {
			fc.LastOK = c.lastOK.UTC().Format(timeLayout)
		}
		if fc != (fileConnector{}) {
			out.Connectors[id] = fc
		}
	}
	data, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("state: cannot encode the state: %w", err)
	}
	return append(data, '\n'), nil
}

// entries lists the table sorted by id, never nil.
func (t *idTable) entries() []fileID {
	byID := make(map[string][]string)
	for key, id := range t.keys {
		byID[id] = append(byID[id], key)
	}
	out := make([]fileID, 0, len(t.ids))
	for id, stored := range t.ids {
		keys := byID[id]
		slices.Sort(keys)
		out = append(out, fileID{
			ID:        id,
			Key:       stored.key,
			FirstSeen: stored.firstSeen.UTC().Format(timeLayout),
			Keys:      keys,
		})
	}
	slices.SortFunc(out, func(a, b fileID) int { return strings.Compare(a.ID, b.ID) })
	return out
}

// readLimited reads all of f, refusing a file over maxStateBytes.
func readLimited(f io.Reader, path string) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(f, maxStateBytes+1))
	if err != nil {
		return nil, fmt.Errorf("state: cannot read %s: %w", path, err)
	}
	if int64(len(data)) > maxStateBytes {
		return nil, fmt.Errorf("state: %s is too big to be a state file", path)
	}
	return data, nil
}

// decode reads a state file and checks every part of it. The errors name the
// place that is wrong and never hold a value from the file. path is only used
// in messages.
func decode(data []byte, path string) (*State, error) {
	var head struct {
		Version int `json:"version"`
	}
	if err := json.Unmarshal(data, &head); err != nil {
		return nil, jsonProblem(err, path)
	}
	switch {
	case head.Version > fileVersion:
		return nil, fmt.Errorf("state: %s was written by a newer version of trustabl-discover", path)
	case head.Version != fileVersion:
		return nil, fmt.Errorf("state: %s has an unknown version", path)
	}

	var in fileState
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		return nil, jsonProblem(err, path)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("state: %s is not a valid state file", path)
	}

	s := New()
	var err error
	if err = fillTable(&s.agents, agentKind, "agents", in.Agents, path); err != nil {
		return nil, err
	}
	if err = fillTable(&s.devices, deviceKind, "devices", in.Devices, path); err != nil {
		return nil, err
	}
	for i, id := range slices.Sorted(maps.Keys(in.Connectors)) {
		if !connectorShape.MatchString(id) {
			return nil, fmt.Errorf("state: %s: connectors[%d] has an id that is not valid", path, i)
		}
		fc := in.Connectors[id]
		c := &connector{announced: fc.Announced, skipped: fc.Skipped}
		if fc.LastOK != "" {
			if c.lastOK, err = parseTime(fc.LastOK); err != nil {
				return nil, fmt.Errorf("state: %s: connectors[%d].last_ok %w", path, i, err)
			}
		}
		s.connectors[id] = c
	}
	return s, nil
}

// jsonProblem describes a JSON error without passing on the decoder's text,
// which quotes the input.
func jsonProblem(err error, path string) error {
	var syntax *json.SyntaxError
	var typed *json.UnmarshalTypeError
	switch {
	case errors.As(err, &syntax):
		return fmt.Errorf("state: %s is not a valid state file (byte %d)", path, syntax.Offset)
	case errors.As(err, &typed):
		return fmt.Errorf("state: %s is not a valid state file (byte %d)", path, typed.Offset)
	case strings.HasPrefix(err.Error(), "json: unknown field"):
		return fmt.Errorf("state: %s holds a field this version does not know", path)
	}
	return fmt.Errorf("state: %s is not a valid state file", path)
}

// parseTime reads a time in the exact spelling of the file. time.Parse alone
// would also take a fraction of a second.
func parseTime(text string) (time.Time, error) {
	at, err := time.Parse(timeLayout, text)
	if err != nil || at.IsZero() || at.Format(timeLayout) != text {
		return time.Time{}, errors.New("is not a time in the form 2006-01-02T15:04:05Z")
	}
	return at, nil
}

// fillTable checks the entries of one table and adds them.
func fillTable(t *idTable, k kind, field string, entries []fileID, path string) error {
	for i, e := range entries {
		at := fmt.Sprintf("state: %s: %s[%d]", path, field, i)
		if !k.mergeKey(e.Key) {
			return fmt.Errorf("%s.key is not a merge key for %ss", at, k.name)
		}
		if k.idOf(e.Key) != e.ID {
			return fmt.Errorf("%s.id is not the id of its key", at)
		}
		if _, dup := t.ids[e.ID]; dup {
			return fmt.Errorf("%s.id is listed twice", at)
		}
		first, err := parseTime(e.FirstSeen)
		if err != nil {
			return fmt.Errorf("%s.first_seen %w", at, err)
		}
		for j, key := range e.Keys {
			if !k.mergeKey(key) {
				return fmt.Errorf("%s.keys[%d] is not a merge key for %ss", at, j, k.name)
			}
			if _, dup := t.keys[key]; dup {
				return fmt.Errorf("%s.keys[%d] is listed twice", at, j)
			}
			t.keys[key] = e.ID
		}
		t.ids[e.ID] = &storedID{key: e.Key, firstSeen: first}
	}
	return nil
}

// prepareFolder makes the state folder when it is not there and makes it
// private. A folder that exists keeps its permissions, but one that other
// users can write to is refused where that can be checked.
func prepareFolder(dir string) error {
	info, err := os.Stat(dir)
	switch {
	case err == nil:
		if !info.IsDir() {
			return fmt.Errorf("state: %s is not a folder", dir)
		}
		if err := owneronly.CheckFolder(dir, info); err != nil {
			return fmt.Errorf("state: %w", err)
		}
		return nil
	case errors.Is(err, os.ErrNotExist):
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return fmt.Errorf("state: cannot make the state folder %s: %w", dir, err)
		}
		if err := owneronly.Folder(dir); err != nil {
			return fmt.Errorf("state: %w", err)
		}
		return nil
	}
	return fmt.Errorf("state: cannot use the state folder %s: %w", dir, err)
}

// openLock opens the lock file and takes the lock on it. The file is never
// deleted, so a crashed run leaves nothing stale behind.
func openLock(root *os.Root, dir string) (*os.File, error) {
	f, err := root.OpenFile(lockName, os.O_RDWR|os.O_CREATE, 0o600)
	if sentAway(dir, err) {
		return nil, fmt.Errorf("%w: %s", ErrPackaged, dir)
	}
	if err != nil {
		return nil, fmt.Errorf("state: cannot open %s in %s: %w", lockName, dir, err)
	}
	if err := tryLock(f); err != nil {
		_ = f.Close()
		if errors.Is(err, ErrLocked) {
			return nil, fmt.Errorf("%w: %s", ErrLocked, dir)
		}
		return nil, fmt.Errorf("state: cannot lock %s: %w", filepath.Join(dir, lockName), err)
	}
	if err := owneronly.File(f, filepath.Join(dir, lockName)); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("state: %w", err)
	}
	return f, nil
}

// writeAtomic replaces the file name with data. It writes a temp file in the
// same folder and renames it over the file, so a crash leaves either the old
// file or the new one.
func writeAtomic(root *os.Root, dir, name string, data []byte) error {
	tempName := name + tempEnd
	_ = root.Remove(tempName) // a leftover of a crashed run
	f, err := root.OpenFile(tempName, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("state: cannot write %s in %s: %w", tempName, dir, err)
	}
	renamed := false
	defer func() {
		if !renamed {
			_ = f.Close()
			_ = root.Remove(tempName)
		}
	}()
	if err := owneronly.File(f, filepath.Join(dir, tempName)); err != nil {
		return fmt.Errorf("state: %w", err)
	}
	if _, err := f.Write(data); err != nil {
		return fmt.Errorf("state: cannot write %s in %s: %w", tempName, dir, err)
	}
	if err := f.Sync(); err != nil {
		return fmt.Errorf("state: cannot write %s in %s: %w", tempName, dir, err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("state: cannot write %s in %s: %w", tempName, dir, err)
	}
	if beforeRename != nil {
		if err := beforeRename(); err != nil {
			return err
		}
	}
	if err := root.Rename(tempName, name); err != nil {
		return fmt.Errorf("state: cannot replace %s in %s: %w", name, dir, err)
	}
	renamed = true

	// Make the rename durable. Some systems, Windows among them, cannot sync
	// a folder, so errors are ignored: the new file is already in place.
	if d, err := root.Open("."); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}
