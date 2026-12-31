package endpoint

import (
	"bytes"
	"encoding/binary"
)

// Layout of one kinfo_proc record from the macOS kern.proc.all sysctl.
const (
	kinfoSize    = 648
	kinfoPidOff  = 40  // int32
	kinfoCommOff = 243 // p_comm, 17 bytes
	kinfoCommLen = 17
)

// kinfoProcs decodes a kern.proc.all buffer into process rows, each with the
// path that path gives for its number. A buffer that is not a whole number of
// records gives none.
func kinfoProcs(buf []byte, path func(pid int32) string) []Process {
	if len(buf) == 0 || len(buf)%kinfoSize != 0 {
		return nil
	}
	var out []Process
	for off := 0; off+kinfoSize <= len(buf); off += kinfoSize {
		rec := buf[off : off+kinfoSize]
		name := cString(rec[kinfoCommOff : kinfoCommOff+kinfoCommLen])
		if name == "" {
			continue
		}
		pid := int32(binary.LittleEndian.Uint32(rec[kinfoPidOff:]))
		out = append(out, Process{Name: name, Path: path(pid)})
	}
	return out
}

// cString returns the text in buf up to its first NUL byte.
func cString(buf []byte) string {
	text, _, _ := bytes.Cut(buf, []byte{0})
	return string(text)
}
