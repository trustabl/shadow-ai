package rpmdb

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

// header is a package header: the name, the version and more bytes of a
// summary, with extra entries in its index before the name.
func header(name, version string, more, extra int) []byte {
	var index, values []byte
	add := func(tag, kind uint32, v []byte) {
		for _, n := range []uint32{tag, kind, uint32(len(values)), 1} {
			index = binary.BigEndian.AppendUint32(index, n)
		}
		values = append(values, v...)
	}
	for range extra {
		add(500, 4, []byte{0, 0, 0, 1})
	}
	add(1000, 6, append([]byte(name), 0))
	add(1001, 6, append([]byte(version), 0))
	add(1004, 6, append(bytes.Repeat([]byte("s"), more), 0))
	b := binary.BigEndian.AppendUint32(nil, uint32(len(index)/16))
	b = binary.BigEndian.AppendUint32(b, uint32(len(values)))
	return append(append(b, index...), values...)
}

func bytesOf(order binary.ByteOrder, nums ...uint32) []byte {
	b := make([]byte, 4*len(nums))
	for i, n := range nums {
		order.PutUint32(b[4*i:], n)
	}
	return b
}

// ndb is a Packages.db file with one page of slots, the first two free.
func ndb(headers ...[]byte) []byte {
	le := binary.LittleEndian
	pages := 1 + (len(headers)+4)/256
	b := append([]byte("RpmP"), bytesOf(le, 0, 1, uint32(pages), 99, 0, 0, 0)...)
	b = append(b, make([]byte, pages*4096-len(b))...)
	for at := 32; at < len(b); at += 16 {
		copy(b[at:], "Slot")
	}
	for i, h := range headers {
		blob := append([]byte("BlbS"), bytesOf(le, uint32(i+1), 1, uint32(len(h)))...)
		blob = append(blob, h...)
		for (len(blob)+12)%16 != 0 {
			blob = append(blob, 0)
		}
		blob = append(blob, bytesOf(le, 0, uint32(len(h)))...)
		blob = append(blob, "BlbE"...)
		copy(b[32+16*(i+2)+4:], bytesOf(le, uint32(i+1), uint32(len(b)/16), uint32(len(blob)/16)))
		b = append(b, blob...)
	}
	return b
}

// bdb is a Packages file: a hash table with two buckets, the second with a
// second page. Each package is on the first page with room for it, and its
// header on overflow pages when it is longer than a quarter of a page.
func bdb(order binary.ByteOrder, size int, headers ...[]byte) []byte {
	type page struct {
		next  uint32
		kind  byte
		items [][]byte
		data  []byte
	}
	pages := []*page{nil, {kind: 13}, {kind: 13, next: 3}, {kind: 2}}
	place := func(on *page, number uint32, h []byte) {
		value := append([]byte{1}, h...)
		if len(h) > size/4 {
			value = append([]byte{3, 0, 0, 0}, bytesOf(order, uint32(len(pages)), uint32(len(h)))...)
			for len(h) > 0 {
				n := min(len(h), size-26)
				p := &page{kind: 7, data: h[:n]}
				if h = h[n:]; len(h) > 0 {
					p.next = uint32(len(pages) + 1)
				}
				pages = append(pages, p)
			}
		}
		on.items = append(on.items, append([]byte{1}, bytesOf(order, number)...), value)
	}
	place(pages[1], 0, []byte{0, 0, 0, 9}) // rpm's own counter
	for i, h := range headers {
		place(pages[1+i%3], uint32(i+1), h)
	}
	b := make([]byte, size*len(pages))
	copy(b[12:], bytesOf(order, bdbHashMagic, 9, uint32(size)))
	b[25] = 8
	order.PutUint32(b[32:], uint32(len(pages)-1))
	order.PutUint32(b[72:], 1)
	order.PutUint32(b[96:], 1)
	order.PutUint32(b[100:], 1)
	for n, p := range pages[1:] {
		out := b[(n+1)*size : (n+2)*size]
		order.PutUint32(out[16:], p.next)
		out[25] = p.kind
		if p.kind == 7 {
			order.PutUint16(out[22:], uint16(copy(out[26:], p.data)))
			continue
		}
		order.PutUint16(out[20:], uint16(len(p.items)))
		end := size
		for i, item := range p.items {
			end -= copy(out[end-len(item):end], item)
			order.PutUint16(out[26+2*i:], uint16(end))
		}
	}
	return b
}

func sqliteDB(t testing.TB) []byte {
	b, err := os.ReadFile("testdata/rpmdb.sqlite")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func every(string) bool { return true }

func read(b []byte, want func(string) bool) ([]Package, error) {
	return Read(bytes.NewReader(b), int64(len(b)), want)
}

// packages are three packages, with headers of about 0.1, 1.5 and 9 KiB.
var packages = []Package{{"cursor", "3.36.19"}, {"claude-code", "2.1.352"}, {"glibc", "2.42"}}

func headers() [][]byte {
	var out [][]byte
	for i, more := range []int{20, 1500, 9000} {
		out = append(out, header(packages[i].Name, packages[i].Version, more, 3*i))
	}
	return out
}

func TestRead(t *testing.T) {
	forms := map[string][]byte{
		"ndb":                    ndb(headers()...),
		"bdb":                    bdb(binary.LittleEndian, 4096, headers()...),
		"bdb, small pages":       bdb(binary.LittleEndian, 512, headers()...),
		"bdb from a big-endian":  bdb(binary.BigEndian, 4096, headers()...),
		"ndb with more packages": ndb(append(headers(), make100()...)...),
	}
	for name, b := range forms {
		wanted := func(s string) bool { return s == "cursor" || s == "claude-code" || s == "glibc" }
		got, err := read(b, wanted)
		if err != nil || !reflect.DeepEqual(got, packages) {
			t.Errorf("%s: got %v, %v", name, got, err)
		}
		if got, err := read(b, func(string) bool { return false }); err != nil || len(got) != 0 {
			t.Errorf("%s: got %v, %v for no name", name, got, err)
		}
	}
}

// make100 is a hundred other packages.
func make100() [][]byte {
	var out [][]byte
	for i := range 100 {
		out = append(out, header(fmt.Sprintf("lib%d", i), "1", i, 0))
	}
	return out
}

// The file was made with the real SQLite library, see testdata/make.py.
func TestRead_SQLite(t *testing.T) {
	b := sqliteDB(t)
	got, err := read(b, every)
	if err != nil || len(got) != 30 {
		t.Fatalf("got %d packages, %v", len(got), err)
	}
	for i, p := range got {
		want := Package{fmt.Sprintf("lib%02d", i), fmt.Sprintf("%d.%d", i, i*3)}
		switch i {
		case 4:
			want = Package{"cursor", "3.36.19"}
		case 21:
			want = Package{"claude-code", "2.1.352"}
		}
		if p != want {
			t.Errorf("package %d: got %v, want %v", i, p, want)
		}
	}
	d := &file{f: bytes.NewReader(b), size: int64(len(b)), left: MaxRead, want: func(s string) bool { return s == "claude-code" }}
	if err := d.read(); err != nil || !reflect.DeepEqual(d.found, []Package{{"claude-code", "2.1.352"}}) {
		t.Errorf("got %v, %v", d.found, err)
	}
	if took := MaxRead - d.left; took > int64(len(b))/2 {
		t.Errorf("read %d of %d bytes for one package", took, len(b))
	}
}

// patch returns b with v written at off.
func patch(b []byte, off int, v ...byte) []byte {
	b = bytes.Clone(b)
	copy(b[off:], v)
	return b
}

func TestRead_Damaged(t *testing.T) {
	le, be := binary.LittleEndian, binary.BigEndian
	n := ndb(headers()...)
	blob := func(i int) int { return 16 * int(le.Uint32(n[32+16*(i+2)+8:])) }
	h := bdb(le, 512, headers()...)
	s := sqliteDB(t)
	inner := 0 // the first page, after the list of tables, that points to others
	for at := 512; at < len(s); at += 512 {
		if s[at] == 5 {
			inner = at
			break
		}
	}
	if inner == 0 {
		t.Fatal("the test database has no inner page")
	}
	over := uint32(1 << 20) // more than any of these files has
	for name, b := range map[string][]byte{
		"empty":                      {},
		"short":                      []byte("RpmP"),
		"another file":               bytes.Repeat([]byte("text "), 40),
		"sqlite: page size":          patch(s, 16, 0, 3),
		"sqlite: no room on a page":  patch(s, 20, 200),
		"sqlite: another encoding":   patch(s, 56, 0, 0, 0, 2),
		"sqlite: no headers":         bytes.ReplaceAll(s, []byte("Packages"), []byte("Packets!")),
		"sqlite: too many cells":     patch(s, 103, 0xff, 0xff),
		"sqlite: a tree in a circle": patch(s, inner+8, be.AppendUint32(nil, uint32(inner/512+1))...),
		"sqlite: a page far off":     patch(s, inner+8, be.AppendUint32(nil, over)...),
		"ndb: another version":       patch(n, 4, 1),
		"ndb: more slots than file":  patch(n, 12, le.AppendUint32(nil, over)...),
		"ndb: no slots":              patch(n, 12, 0, 0, 0, 0),
		"ndb: not a slot":            patch(n, 48, 'X'),
		"ndb: a blob far off":        patch(n, 32+16*2+8, le.AppendUint32(nil, over)...),
		"ndb: not a blob":            patch(n, blob(0), 'X'),
		"ndb: another blob":          patch(n, blob(0)+4, 9),
		"ndb: a blob too long":       patch(n, blob(0)+12, le.AppendUint32(nil, over)...),
		"header: more values":        patch(n, blob(0)+16+4, be.AppendUint32(nil, over)...),
		"header: more entries":       patch(n, blob(0)+16, be.AppendUint32(nil, over)...),
		"header: a name far off":     patch(n, blob(0)+16+8+8, be.AppendUint32(nil, over)...),
		"header: name not a string":  patch(n, blob(0)+16+8+4, 0, 0, 0, 4),
		"header: name empty":         patch(n, blob(0)+16+8+3*16, 0),
		"header: no name":            patch(n, blob(0)+16+8, 0, 0, 0, 1),
		"bdb: page size":             patch(h, 20, 3, 0, 0, 0),
		"bdb: encrypted":             patch(h, 24, 1),
		"bdb: with checksums":        patch(h, 26, 1),
		"bdb: more pages than file":  patch(h, 32, le.AppendUint32(nil, over)...),
		"bdb: more buckets":          patch(h, 72, le.AppendUint32(nil, over)...),
		"bdb: a bucket far off":      patch(h, 96, le.AppendUint32(nil, over)...),
		"bdb: a chain in a circle":   patch(h, 3*512+16, 2),
		"bdb: another kind of page":  patch(h, 512+25, 5),
		"bdb: too many items":        patch(h, 512+20, 0xff, 0xff),
		"bdb: an item past its page": patch(h, 512+26, 0xff, 0xff),
	} {
		if got, err := read(b, every); !errors.Is(err, ErrFormat) {
			t.Errorf("%s: got %v, %v", name, got, err)
		}
	}

	// What comes before the damage is kept.
	got, err := read(patch(n, blob(2), 'X'), every)
	if !errors.Is(err, ErrFormat) || !reflect.DeepEqual(got, packages[:2]) {
		t.Errorf("got %v, %v", got, err)
	}
}

// Every length and every changed byte ends in a result or an error.
func TestRead_AnyDamage(t *testing.T) {
	for name, b := range map[string][]byte{
		"sqlite": sqliteDB(t), "ndb": ndb(headers()[:2]...), "bdb": bdb(binary.LittleEndian, 512, headers()[:2]...),
	} {
		for cut := 0; cut < len(b); cut += 97 {
			if got, _ := read(b[:cut], every); len(got) > 30 {
				t.Fatalf("%s cut at %d: %d packages", name, cut, len(got))
			}
		}
		for at := 0; at < len(b); at += 7 {
			for _, v := range []byte{0, 1, 0x7f, 0xff} {
				if got, _ := read(patch(b, at, v), every); len(got) > maxPackages {
					t.Fatalf("%s byte %d: %d packages", name, at, len(got))
				}
			}
		}
	}
}

func TestRead_Limits(t *testing.T) {
	b := ndb(headers()...)
	d := &file{f: bytes.NewReader(b), size: int64(len(b)), left: 8000, want: every}
	if err := d.read(); !errors.Is(err, ErrLimit) || len(d.found) == 0 {
		t.Errorf("bytes: got %v, %v", d.found, err)
	}

	// The index is longer than the first read, and then longer than the most.
	for extra, want := range map[int]error{300: nil, headMost/16 + 1: ErrLimit} {
		got, err := read(ndb(header("cursor", "3", 10, extra)), every)
		if !errors.Is(err, want) || want == nil && !reflect.DeepEqual(got, []Package{{"cursor", "3"}}) {
			t.Errorf("%d entries: got %v, %v", extra, got, err)
		}
	}

	many := make([][]byte, maxPackages+1)
	for i := range many {
		many[i] = header("cursor", "3", 0, 0)
	}
	if got, err := read(ndb(many...), every); !errors.Is(err, ErrLimit) || len(got) != maxPackages {
		t.Errorf("packages: got %d, %v", len(got), err)
	}

	long := strings.Repeat("n", maxString+1)
	if got, err := read(ndb(header(long, "3", 0, 0)), every); !errors.Is(err, ErrFormat) {
		t.Errorf("a long name: got %v, %v", got, err)
	}
}

// A row may say that it has as many bytes as the file, and a file with holes may
// have very many. That sets no memory aside.
func TestRead_ClaimedRow(t *testing.T) {
	const claim = 8 << 20
	b := append(sqliteDB(t), make([]byte, claim)...)
	varint := func(v uint32) []byte { // in 4 bytes
		return []byte{byte(v>>21) | 0x80, byte(v>>14) | 0x80, byte(v>>7) | 0x80, byte(v & 0x7f)}
	}
	// Page 2, where the table of packages starts, gets one row. Its number is 1,
	// and a first column of nearly 8 MiB is before a header of 10 bytes.
	const before, last = 6, 10
	page := b[512:1024]
	clear(page)
	copy(page, []byte{13, 0, 0, 0, 1, 0, 0, 0, 0, 16})
	row := append(varint(claim), 1, before)
	row = append(row, varint(12+2*(claim-before-last))...)
	copy(page[16:], append(row, 12+2*last))

	var was, is runtime.MemStats
	runtime.ReadMemStats(&was)
	got, err := read(b, every)
	runtime.ReadMemStats(&is)
	if !errors.Is(err, ErrFormat) || len(got) != 0 {
		t.Errorf("got %v, %v", got, err)
	}
	if took := is.TotalAlloc - was.TotalAlloc; took > claim/8 {
		t.Errorf("a row that claims %d bytes took %d bytes of memory", claim, took)
	}
}

func FuzzRead(f *testing.F) {
	f.Add(sqliteDB(f))
	f.Add(ndb(headers()...))
	f.Add(bdb(binary.LittleEndian, 512, headers()...))
	f.Add(bdb(binary.BigEndian, 512, headers()...))
	f.Fuzz(func(t *testing.T, b []byte) {
		got, _ := read(b, every)
		if len(got) > maxPackages {
			t.Fatalf("%d packages", len(got))
		}
		for _, p := range got {
			if p.Name == "" || p.Version == "" || len(p.Name) > maxString || len(p.Version) > maxString {
				t.Fatalf("got %q", p)
			}
		}
	})
}
