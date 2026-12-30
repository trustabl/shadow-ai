// Package rpmdb reads the names and versions of installed packages from an rpm
// database, without rpm and without a database library.
//
// rpm keeps one header per installed package, in one of three files:
//
//	rpmdb.sqlite  an SQLite database (Fedora, and RHEL from 9)
//	Packages.db   rpm's own ndb format (SUSE)
//	Packages      a Berkeley DB hash table (RHEL up to 8)
//
// The layouts come from SQLite's file format page, rpm's lib/backend sources
// and Berkeley DB's page headers.
//
// The file is not trusted. Every size, count and page number in it is checked
// against the file, trees and chains have a longest length, and one call takes
// no more than MaxRead bytes from the file.
package rpmdb

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
)

// Package is one installed package.
type Package struct {
	Name    string
	Version string
}

var (
	// ErrFormat is a file that is not an rpm database, or a damaged one.
	ErrFormat = errors.New("rpmdb: not an rpm database, or damaged")
	// ErrLimit is a database that needs more than a limit of this package.
	ErrLimit = errors.New("rpmdb: over a limit")
)

// MaxRead is how many bytes one call takes from a database.
const MaxRead = 64 << 20

const (
	maxPackages = 1000 // packages handed back
	maxDepth    = 20   // levels of a tree
	maxString   = 256  // a package's name or version

	// A package header starts with an index and goes on with the values, the
	// name first. headFirst nearly always holds both, and fits in one page of a
	// database with 4 KiB pages. A header with a longer index is read once more,
	// up to headMost.
	headFirst = 4000
	headMost  = 256 << 10
)

// Read hands back the packages whose name want accepts. When err is set, the
// packages read before it come too.
func Read(f io.ReaderAt, size int64, want func(name string) bool) ([]Package, error) {
	d := &file{f: f, size: size, left: MaxRead, want: want}
	err := d.read()
	return d.found, err
}

// file is a database being read.
type file struct {
	f     io.ReaderAt
	size  int64
	left  int64 // bytes that may still be read
	want  func(string) bool
	found []Package
}

func (d *file) read() error {
	head, err := d.bytes(0, 32)
	if err != nil {
		return err
	}
	switch {
	case string(head[:16]) == sqliteMagic:
		return d.sqlite()
	case string(head[:4]) == ndbMagic:
		return d.ndb(head)
	case binary.LittleEndian.Uint32(head[12:]) == bdbHashMagic:
		return d.bdb(binary.LittleEndian)
	case binary.BigEndian.Uint32(head[12:]) == bdbHashMagic:
		return d.bdb(binary.BigEndian)
	}
	return ErrFormat
}

// bytes reads n bytes at off. Both must lie in the file, so what a file says of
// itself never sets aside more memory than the file has.
func (d *file) bytes(off, n int64) ([]byte, error) {
	if off < 0 || n < 0 || n > d.size || off > d.size-n {
		return nil, ErrFormat
	}
	if n > d.left {
		return nil, ErrLimit
	}
	d.left -= n
	b := make([]byte, n)
	if k, err := d.f.ReadAt(b, off); int64(k) < n {
		if err == nil || errors.Is(err, io.EOF) {
			err = ErrFormat // the file became shorter
		}
		return nil, err
	}
	return b, nil
}

// add reads a package header and keeps its package when it is wanted. head
// returns the first n bytes of the header, which is size bytes long.
func (d *file) add(size int64, head func(n int64) ([]byte, error)) error {
	for _, n := range []int64{headFirst, headMost} {
		b, err := head(min(n, size))
		if err != nil {
			return err
		}
		p, short, err := parseHeader(b, size)
		if err != nil {
			return err
		}
		if short {
			if n < size {
				continue
			}
			return ErrFormat
		}
		if d.want(p.Name) {
			if len(d.found) == maxPackages {
				return ErrLimit
			}
			d.found = append(d.found, p)
		}
		return nil
	}
	return ErrLimit
}

// parseHeader takes the name and the version from the first bytes of a header
// of size bytes. short says that they lie past those bytes.
//
// A header is two counts, il and dl, then il index entries of 16 bytes (tag,
// type, offset, count), then dl bytes of values. All numbers are big-endian.
func parseHeader(b []byte, size int64) (p Package, short bool, err error) {
	const (
		tagName    = 1000
		tagVersion = 1001
		typeString = 6
		entry      = 16
	)
	if len(b) < 8 {
		return Package{}, false, ErrFormat
	}
	be := binary.BigEndian
	entries, values := int64(be.Uint32(b)), int64(be.Uint32(b[4:]))
	start := 8 + entry*entries
	if entries == 0 || start+values != size {
		return Package{}, false, ErrFormat
	}
	for i := int64(8); i < start; i += entry {
		if i+entry > int64(len(b)) {
			return Package{}, true, nil
		}
		e := b[i : i+entry]
		var to *string
		switch be.Uint32(e) {
		case tagName:
			to = &p.Name
		case tagVersion:
			to = &p.Version
		default:
			continue
		}
		off := int64(be.Uint32(e[8:]))
		if be.Uint32(e[4:]) != typeString || off >= values {
			return Package{}, false, ErrFormat
		}
		if start+off >= int64(len(b)) {
			return Package{}, true, nil
		}
		v := b[start+off:]
		end := bytes.IndexByte(v[:min(len(v), maxString+1)], 0)
		switch {
		case end > 0:
			*to = string(v[:end])
		case end < 0 && len(v) <= maxString:
			return Package{}, true, nil
		default:
			return Package{}, false, ErrFormat
		}
		if p.Name != "" && p.Version != "" {
			return p, false, nil
		}
	}
	return Package{}, false, ErrFormat
}

// pageSize reports whether n is a page size SQLite and Berkeley DB allow.
func pageSize(n int64) bool { return n >= 512 && n <= 65536 && n&(n-1) == 0 }
