package rpmdb

import (
	"encoding/binary"
	"math"
)

// sqliteMagic starts every SQLite file.
const sqliteMagic = "SQLite format 3\x00"

// rpm keeps the headers in the table Packages, by number, and each name with
// its numbers in the table Name.
const (
	sqlitePackages = "Packages"
	sqliteNames    = "Name"
)

// sqliteFile is an SQLite database. See https://www.sqlite.org/fileformat2.html
type sqliteFile struct {
	*file
	page   int64
	usable int64 // the bytes of a page SQLite uses
}

// sqlite reads the names first, so that only the headers of wanted packages
// are read. Changes that are still in the write-ahead file are not seen.
func (d *file) sqlite() error {
	h, err := d.bytes(0, 100)
	if err != nil {
		return err
	}
	be := binary.BigEndian
	db := &sqliteFile{file: d, page: int64(be.Uint16(h[16:]))}
	if db.page == 1 {
		db.page = 65536
	}
	db.usable = db.page - int64(h[20])
	const utf8 = 1
	if !pageSize(db.page) || db.usable < 480 || be.Uint32(h[56:]) != utf8 {
		return ErrFormat
	}

	// The table on page 1 lists every table: type, name, tbl_name, rootpage, sql.
	var packages, names int64 // the pages the two tables start at
	err = db.rows(1, 0, 0, func(r sqliteRow) error {
		b, err := db.head(r, min(r.size, db.page))
		if err != nil {
			return err
		}
		cols, err := sqliteColumns(b, 4)
		if err != nil {
			return err
		}
		if text(b, cols[0]) == "table" {
			switch text(b, cols[1]) {
			case sqlitePackages:
				packages = integer(b, cols[3])
			case sqliteNames:
				names = integer(b, cols[3])
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if packages == 0 || names == 0 {
		return ErrFormat
	}

	// A row of Name: the name, the number of its package, a position.
	var numbers []int64
	err = db.rows(names, 0, 0, func(r sqliteRow) error {
		b, err := db.head(r, min(r.size, db.page))
		if err != nil {
			return err
		}
		cols, err := sqliteColumns(b, 2)
		if err != nil {
			return err
		}
		if n := integer(b, cols[1]); n > 0 && d.want(text(b, cols[0])) {
			if len(numbers) == maxPackages {
				return ErrLimit
			}
			numbers = append(numbers, n)
		}
		return nil
	})
	if err != nil {
		return err
	}

	// A row of Packages: its number, which is the row's id, and the header.
	for _, n := range numbers {
		seen := false
		err := db.rows(packages, n, 0, func(r sqliteRow) error {
			seen = true
			b, err := db.head(r, min(r.size, 32))
			if err != nil {
				return err
			}
			cols, err := sqliteColumns(b, 2)
			if err != nil {
				return err
			}
			// The number is the row's id, so its column is empty, and the header
			// starts at once.
			blob := cols[1]
			if blob.kind < 12 || blob.kind%2 != 0 || blob.off > int64(len(b)) || blob.off+blob.size != r.size {
				return ErrFormat
			}
			return d.add(blob.size, func(n int64) ([]byte, error) {
				b, err := db.head(r, blob.off+n)
				if err != nil {
					return nil, err
				}
				return b[blob.off:], nil
			})
		})
		if err == nil && !seen {
			err = ErrFormat
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// sqliteRow is a row: the bytes on its own page, and the first of the pages
// with the rest.
type sqliteRow struct {
	size  int64
	local []byte
	next  int64
}

func (db *sqliteFile) readPage(n int64) ([]byte, error) {
	if n < 1 || n > db.size/db.page {
		return nil, ErrFormat
	}
	return db.bytes((n-1)*db.page, db.page)
}

// rows calls row with every row of the table whose tree starts at page root,
// or only with the row whose id is only, unless that is zero.
func (db *sqliteFile) rows(root, only int64, depth int, row func(sqliteRow) error) error {
	const (
		inner = 5
		leaf  = 13
	)
	if depth > maxDepth {
		return ErrFormat
	}
	p, err := db.readPage(root)
	if err != nil {
		return err
	}
	be := binary.BigEndian
	h := p
	if root == 1 {
		h = p[100:] // after the header of the file
	}
	kind, cells := h[0], int(be.Uint16(h[3:]))
	pointers := h[8:]
	if kind == inner {
		pointers = h[12:]
	}
	if kind != inner && kind != leaf || 2*cells > len(pointers) {
		return ErrFormat
	}
	for i := range cells {
		at := int(be.Uint16(pointers[2*i:]))
		if at >= len(p) {
			return ErrFormat
		}
		c := p[at:]
		if kind == inner {
			if len(c) < 4 {
				return ErrFormat
			}
			last, n := sqliteVarint(c[4:])
			if n == 0 {
				return ErrFormat
			}
			if only != 0 && last < only {
				continue
			}
			if err := db.rows(int64(be.Uint32(c)), only, depth+1, row); err != nil || only != 0 {
				return err
			}
			continue
		}
		size, n := sqliteVarint(c)
		if n == 0 || size < 0 || size > db.size {
			return ErrFormat
		}
		id, m := sqliteVarint(c[n:])
		if m == 0 {
			return ErrFormat
		}
		if only != 0 && id != only {
			continue
		}
		r, err := db.rowAt(c[n+m:], size)
		if err != nil {
			return err
		}
		if err := row(r); err != nil {
			return err
		}
	}
	if kind == inner {
		return db.rows(int64(be.Uint32(h[8:])), only, depth+1, row)
	}
	return nil
}

// rowAt splits a row of size bytes that starts at c into the part on this page
// and the number of the page with the rest, by the rule of the file format.
func (db *sqliteFile) rowAt(c []byte, size int64) (sqliteRow, error) {
	most := db.usable - 35
	if size <= most {
		if int64(len(c)) < size {
			return sqliteRow{}, ErrFormat
		}
		return sqliteRow{size: size, local: c[:size]}, nil
	}
	least := (db.usable-12)*32/255 - 23
	local := least + (size-least)%(db.usable-4)
	if local > most {
		local = least
	}
	if int64(len(c)) < local+4 {
		return sqliteRow{}, ErrFormat
	}
	return sqliteRow{size: size, local: c[:local], next: int64(binary.BigEndian.Uint32(c[local:]))}, nil
}

// head returns the first n bytes of a row.
func (db *sqliteFile) head(r sqliteRow, n int64) ([]byte, error) {
	if n > r.size {
		return nil, ErrFormat
	}
	if n <= int64(len(r.local)) {
		return r.local[:n], nil
	}
	out := append(make([]byte, 0, n), r.local...)
	for next := r.next; int64(len(out)) < n; {
		p, err := db.readPage(next)
		if err != nil {
			return nil, err
		}
		next = int64(binary.BigEndian.Uint32(p))
		out = append(out, p[4:4+min(n-int64(len(out)), db.usable-4)]...)
	}
	return out, nil
}

// sqliteColumn is where a column's value lies in its row.
type sqliteColumn struct {
	kind      int64 // the serial type
	off, size int64
}

// sqliteColumns finds the first n columns of a row, of which b holds the start.
func sqliteColumns(b []byte, n int) ([]sqliteColumn, error) {
	head, at := sqliteVarint(b)
	if at == 0 || head < 0 || head > int64(len(b)) {
		return nil, ErrFormat
	}
	off := head
	cols := make([]sqliteColumn, 0, n)
	for len(cols) < n {
		if int64(at) >= head {
			return nil, ErrFormat
		}
		kind, k := sqliteVarint(b[at:head])
		if k == 0 || kind < 0 {
			return nil, ErrFormat
		}
		at += k
		c := sqliteColumn{kind: kind, off: off, size: sqliteSize(kind)}
		if c.size > math.MaxInt64-off {
			return nil, ErrFormat
		}
		off += c.size
		cols = append(cols, c)
	}
	return cols, nil
}

// sqliteSize is how many bytes a value of a serial type takes.
func sqliteSize(kind int64) int64 {
	switch {
	case kind >= 12:
		return (kind - 12) / 2
	case kind == 6 || kind == 7:
		return 8
	case kind == 5:
		return 6
	case kind >= 1 && kind <= 4:
		return kind
	}
	return 0 // NULL, or the number 0 or 1
}

// text is a column's value, "" when it is not text, longer than any name, or
// not all of it is in b.
func text(b []byte, c sqliteColumn) string {
	if c.kind < 13 || c.kind%2 == 0 || c.size > maxString || c.off+c.size > int64(len(b)) {
		return ""
	}
	return string(b[c.off : c.off+c.size])
}

// integer is a column's value, 0 when it is not a whole number or not all of
// it is in b.
func integer(b []byte, c sqliteColumn) int64 {
	switch {
	case c.kind == 9:
		return 1
	case c.kind < 1 || c.kind > 6 || c.off+c.size > int64(len(b)):
		return 0
	}
	v := int64(int8(b[c.off]))
	for _, x := range b[c.off+1 : c.off+c.size] {
		v = v<<8 | int64(x)
	}
	return v
}

// sqliteVarint reads a number of 1 to 9 bytes. n is 0 when b ends first.
func sqliteVarint(b []byte) (v int64, n int) {
	for i, x := range b[:min(len(b), 9)] {
		if i == 8 {
			return v<<8 | int64(x), 9
		}
		v = v<<7 | int64(x&0x7f)
		if x < 0x80 {
			return v, i + 1
		}
	}
	return 0, 0
}
