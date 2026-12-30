package rpmdb

import "encoding/binary"

// ndbMagic starts a Packages.db file.
const ndbMagic = "RpmP"

// ndb reads rpm's own format, from its lib/backend/ndb/rpmpkg.c. All numbers
// are little-endian. A header of 32 bytes is followed by slots of 16 bytes,
// which fill whole pages. A slot says where a package's blob is, in blocks of
// 16 bytes: a head of 16 bytes, the package header, padding, and a tail.
func (d *file) ndb(h []byte) error {
	const (
		unit = 16
		page = 4096
		tail = 12
	)
	le := binary.LittleEndian
	version, pages := le.Uint32(h[4:]), int64(le.Uint32(h[12:]))
	if version != 0 || pages == 0 || pages > d.size/page {
		return ErrFormat
	}
	for n := range pages {
		slots, err := d.bytes(n*page, page)
		if err != nil {
			return err
		}
		if n == 0 {
			slots = slots[len(h):]
		}
		for ; len(slots) > 0; slots = slots[unit:] {
			if string(slots[:4]) != "Slot" {
				return ErrFormat
			}
			index, at, blocks := le.Uint32(slots[4:]), int64(le.Uint32(slots[8:])), int64(le.Uint32(slots[12:]))
			if at == 0 {
				continue // a free slot
			}
			b, err := d.bytes(at*unit, unit)
			if err != nil {
				return err
			}
			size := int64(le.Uint32(b[12:]))
			if string(b[:4]) != "BlbS" || le.Uint32(b[4:]) != index || unit+size+tail > blocks*unit {
				return ErrFormat
			}
			err = d.add(size, func(n int64) ([]byte, error) { return d.bytes((at+1)*unit, n) })
			if err != nil {
				return err
			}
		}
	}
	return nil
}
