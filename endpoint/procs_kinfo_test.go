package endpoint

import (
	"encoding/binary"
	"slices"
	"testing"
)

func kinfoRecord(pid int32, name string) []byte {
	rec := make([]byte, kinfoSize)
	binary.LittleEndian.PutUint32(rec[kinfoPidOff:], uint32(pid))
	copy(rec[kinfoCommOff:kinfoCommOff+kinfoCommLen], name)
	return rec
}

func TestKinfoProcs(t *testing.T) {
	paths := map[int32]string{42: "/opt/homebrew/bin/claude"}
	path := func(pid int32) string { return paths[pid] }
	buf := append(kinfoRecord(1, "launchd"), kinfoRecord(42, "claude")...)
	got := kinfoProcs(buf, path)
	if want := []Process{{Name: "launchd"}, {Name: "claude", Path: "/opt/homebrew/bin/claude"}}; !slices.Equal(got, want) {
		t.Fatalf("got %+v", got)
	}
	if p := kinfoProcs(make([]byte, kinfoSize-1), path); len(p) != 0 {
		t.Fatalf("short buffer gave %+v", p)
	}
	if p := kinfoProcs(buf[:len(buf)-1], path); len(p) != 0 {
		t.Fatalf("ragged buffer gave %+v", p)
	}
}
