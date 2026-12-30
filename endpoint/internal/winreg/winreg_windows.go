//go:build windows

package winreg

import (
	"errors"
	"sort"
	"strings"
	"syscall"
	"unsafe"
)

const (
	keyWow6464 = 0x0100
	regSZ      = 1
	regExpand  = 2
	errMore    = 234
	errNoMore  = 259
)

// What one call takes. A person can write their own part of the registry, so
// a key can hold any number of subkeys and a value can state any size.
const (
	maxSubKeys    = 20_000
	maxValueBytes = 1 << 20
)

type real struct {
	maxSubKeys int
	maxValue   uint32
}

// Open returns the read-only registry reader of this machine.
func Open() Reader { return real{maxSubKeys: maxSubKeys, maxValue: maxValueBytes} }

func rootHandle(root string) (syscall.Handle, error) {
	switch strings.ToUpper(root) {
	case HKLM:
		return syscall.HKEY_LOCAL_MACHINE, nil
	case HKU:
		return syscall.HKEY_USERS, nil
	}
	return 0, errors.New("winreg: unknown root " + root)
}

func mapErr(err error) error {
	var e syscall.Errno
	if errors.As(err, &e) {
		switch e {
		case 2:
			return ErrNotExist
		case 5:
			return ErrDenied
		}
	}
	return err
}

func openKey(root, path string) (syscall.Handle, error) {
	rh, err := rootHandle(root)
	if err != nil {
		return 0, err
	}
	p, err := syscall.UTF16PtrFromString(strings.ReplaceAll(path, "/", `\`))
	if err != nil {
		return 0, err
	}
	var h syscall.Handle
	if err := syscall.RegOpenKeyEx(rh, p, 0, syscall.KEY_READ|keyWow6464, &h); err != nil {
		return 0, mapErr(err)
	}
	return h, nil
}

func (r real) SubKeys(root, path string) ([]string, error) {
	h, err := openKey(root, path)
	if err != nil {
		return nil, err
	}
	defer syscall.RegCloseKey(h)
	var count, maxLen uint32
	if err := syscall.RegQueryInfoKey(h, nil, nil, nil, &count, &maxLen, nil, nil, nil, nil, nil, nil); err != nil {
		return nil, mapErr(err)
	}
	if count > uint32(r.maxSubKeys) {
		return nil, ErrCap
	}
	buf := make([]uint16, maxLen+2)
	var out []string
	for i := uint32(0); ; i++ {
		n := uint32(len(buf))
		err := syscall.RegEnumKeyEx(h, i, &buf[0], &n, nil, nil, nil, nil)
		if err != nil {
			var e syscall.Errno
			if errors.As(err, &e) && e == errNoMore {
				break
			}
			return nil, mapErr(err)
		}
		// Keys can be added while they are listed.
		if len(out) == r.maxSubKeys {
			return nil, ErrCap
		}
		out = append(out, syscall.UTF16ToString(buf[:n]))
	}
	sort.Strings(out)
	return out, nil
}

func (r real) Values(root, path string, names ...string) (map[string]string, error) {
	h, err := openKey(root, path)
	if err != nil {
		return nil, err
	}
	defer syscall.RegCloseKey(h)
	out := map[string]string{}
	for _, name := range names {
		np, err := syscall.UTF16PtrFromString(name)
		if err != nil {
			continue
		}
		var typ, size uint32
		if err := syscall.RegQueryValueEx(h, np, nil, &typ, nil, &size); err != nil {
			var e syscall.Errno
			if errors.As(err, &e) && e == errMore {
				// size is set; fall through to the read
			} else if errors.As(err, &e) && e == 2 {
				continue
			} else {
				return nil, mapErr(err)
			}
		}
		if typ != regSZ && typ != regExpand {
			continue
		}
		if size == 0 {
			out[name] = ""
			continue
		}
		if size > r.maxValue {
			return nil, ErrCap
		}
		buf := make([]byte, size)
		n := size
		if err := syscall.RegQueryValueEx(h, np, nil, &typ, (*byte)(unsafe.Pointer(&buf[0])), &n); err != nil {
			var e syscall.Errno
			if errors.As(err, &e) && e == 2 {
				continue
			}
			return nil, mapErr(err)
		}
		out[name] = DecodeString(buf[:n])
	}
	return out, nil
}
