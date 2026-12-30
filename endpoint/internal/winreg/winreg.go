// Package winreg is a read-only view of the Windows registry that builds on
// every OS. The real reader exists only on Windows; Fake serves tests and
// fixture trees everywhere.
package winreg

import (
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"unicode/utf16"
)

// Registry roots.
const (
	HKLM = "HKLM"
	HKU  = "HKU"
)

var (
	// ErrNotExist means the key does not exist.
	ErrNotExist = errors.New("registry key does not exist")
	// ErrDenied means the account may not read the key.
	ErrDenied = errors.New("registry access denied")
	// ErrCap means the key holds more than a Reader takes.
	ErrCap = errors.New("registry key is over the limit")
)

// What one call takes. A person can write their own part of the registry, so
// a key can hold any number of subkeys and a value can state any size.
const (
	maxSubKeys    = 20_000
	maxValueBytes = 1 << 20
)

// Reader reads registry keys. It never writes.
type Reader interface {
	// SubKeys returns the names of the direct subkeys, sorted, or ErrCap when
	// there are too many.
	SubKeys(root, path string) ([]string, error)
	// Values returns the named values that are REG_SZ or REG_EXPAND_SZ, not
	// expanded. A missing name is absent from the map. It returns ErrCap when
	// one of them is too long.
	Values(root, path string, names ...string) (map[string]string, error)
}

// DecodeString decodes UTF-16LE bytes up to the first NUL. An odd trailing
// byte is ignored.
func DecodeString(b []byte) string {
	u := make([]uint16, 0, len(b)/2)
	for i := 0; i+1 < len(b); i += 2 {
		c := uint16(b[i]) | uint16(b[i+1])<<8
		if c == 0 {
			break
		}
		u = append(u, c)
	}
	return string(utf16.Decode(u))
}

// Fake is an in-memory Reader. Keys are matched without regard to case.
type Fake struct {
	keys map[string]*fakeKey // lower-case `ROOT\path`
}

type fakeKey struct {
	name   string // path as given (original case), last component used for listing
	values map[string]string
}

// LoadFake reads JSON of the form {"HKLM\\SOFTWARE\\X": {"Name": "value"}}.
// Subkeys come from the key paths.
func LoadFake(data []byte) (*Fake, error) {
	var in map[string]map[string]string
	if err := json.Unmarshal(data, &in); err != nil {
		return nil, err
	}
	f := &Fake{keys: map[string]*fakeKey{}}
	for k, v := range in {
		k = strings.Trim(strings.ReplaceAll(k, "/", `\`), `\`)
		f.keys[strings.ToLower(k)] = &fakeKey{name: k, values: v}
	}
	return f, nil
}

func fakeID(root, path string) string {
	p := strings.Trim(strings.ReplaceAll(path, "/", `\`), `\`)
	if p == "" {
		return strings.ToLower(root)
	}
	return strings.ToLower(root + `\` + p)
}

// SubKeys implements Reader.
func (f *Fake) SubKeys(root, path string) ([]string, error) {
	id := fakeID(root, path)
	prefix := id + `\`
	seen := map[string]string{}
	exists := false
	for lk, k := range f.keys {
		if lk == id {
			exists = true
		}
		if !strings.HasPrefix(lk, prefix) {
			continue
		}
		exists = true
		rest := k.name[len(prefix):]
		if i := strings.IndexByte(rest, '\\'); i >= 0 {
			rest = rest[:i]
		}
		seen[strings.ToLower(rest)] = rest
	}
	if !exists {
		return nil, ErrNotExist
	}
	out := make([]string, 0, len(seen))
	for _, n := range seen {
		out = append(out, n)
	}
	sort.Strings(out)
	return out, nil
}

// Values implements Reader. With no names it returns every value of the key.
func (f *Fake) Values(root, path string, names ...string) (map[string]string, error) {
	id := fakeID(root, path)
	k, ok := f.keys[id]
	if !ok {
		for lk := range f.keys {
			if strings.HasPrefix(lk, id+`\`) {
				return map[string]string{}, nil
			}
		}
		return nil, ErrNotExist
	}
	out := map[string]string{}
	if len(names) == 0 {
		for n, v := range k.values {
			out[n] = v
		}
		return out, nil
	}
	for _, want := range names {
		for n, v := range k.values {
			if strings.EqualFold(n, want) {
				out[want] = v
			}
		}
	}
	return out, nil
}
