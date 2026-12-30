package rpmdb

import (
	"encoding/binary"
	"math/bits"
)

// bdbHashMagic is the number in the first page of a Berkeley DB hash table, in
// the byte order of the machine that made it.
const bdbHashMagic = 0x061561

// bdb reads a Berkeley DB hash table, from the page layouts in its db_page.h. A
// bucket is a chain of pages that hold keys and values in turn. A key is a
// package's number and a value its header, which mostly lies on a chain of
// overflow pages of its own.
func (d *file) bdb(order binary.ByteOrder) error {
	const (
		head = 26 // the header of every page but the first

		typeOverflow     = 7
		typeHashUnsorted = 2
		typeHash         = 13

		itemInline = 1
		itemOff    = 3
	)
	m, err := d.bytes(0, 224)
	if err != nil {
		return err
	}
	size, last := int64(order.Uint32(m[20:])), int64(order.Uint32(m[32:]))
	encrypted, flags := m[24], m[26]
	if !pageSize(size) || encrypted != 0 || flags != 0 || last >= d.size/size {
		return ErrFormat
	}
	readPage := func(n int64, kinds ...byte) ([]byte, error) {
		if n < 1 || n > last {
			return nil, ErrFormat
		}
		p, err := d.bytes(n*size, size)
		if err != nil {
			return nil, err
		}
		for _, k := range kinds {
			if p[25] == k {
				return p, nil
			}
		}
		return nil, ErrFormat
	}
	next := func(p []byte) int64 { return int64(order.Uint32(p[16:])) }

	// value keeps the package of one value.
	value := func(v []byte) error {
		switch {
		case v[0] == itemInline:
			v = v[1:]
			return d.add(int64(len(v)), func(n int64) ([]byte, error) { return v[:n], nil })
		case v[0] != itemOff || len(v) < 12:
			return ErrFormat
		}
		total := int64(order.Uint32(v[8:]))
		if total > d.size {
			return ErrFormat
		}
		return d.add(total, func(n int64) ([]byte, error) {
			out := make([]byte, 0, n)
			for at := int64(order.Uint32(v[4:])); int64(len(out)) < n; {
				p, err := readPage(at, typeOverflow)
				if err != nil {
					return nil, err
				}
				at = next(p)
				held := int64(order.Uint16(p[22:]))
				if held == 0 || head+held > size {
					return nil, ErrFormat
				}
				out = append(out, p[head:head+min(held, n-int64(len(out)))]...)
			}
			return out, nil
		})
	}

	buckets := int64(order.Uint32(m[72:])) + 1
	if buckets > last {
		return ErrFormat
	}
	visited := int64(0)
	for b := range buckets {
		at := b + int64(order.Uint32(m[96+4*bits.Len32(uint32(b)):]))
		for at != 0 {
			if visited++; visited > last {
				return ErrFormat // a chain that goes round
			}
			p, err := readPage(at, typeHash, typeHashUnsorted)
			if err != nil {
				return err
			}
			at = next(p)
			// The items lie from the end of the page down.
			items := int64(order.Uint16(p[20:]))
			if head+2*items > size {
				return ErrFormat
			}
			end := size
			var key []byte
			for i := range items {
				start := int64(order.Uint16(p[head+2*i:]))
				if start < head+2*items || start >= end {
					return ErrFormat
				}
				item := p[start:end]
				end = start
				if i%2 == 0 {
					key = item
					continue
				}
				if isZero(key[1:]) {
					continue // number 0 is rpm's own counter
				}
				if err := value(item); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func isZero(b []byte) bool {
	for _, x := range b {
		if x != 0 {
			return false
		}
	}
	return true
}
