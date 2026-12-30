//go:build darwin

package endpoint

import (
	"fmt"
	"os"
	"syscall"
	"unsafe"
)

// LocalEnv describes this machine.
func LocalEnv() (Env, error) {
	e, err := baseEnv()
	if err != nil {
		return Env{}, err
	}
	e.Elevated = os.Geteuid() == 0
	e.Processes = darwinProcesses
	e.Firmware = darwinFirmware
	e.AdminOnly = adminOnly
	return e, nil
}

// darwinFirmware reads the Mac's hardware UUID with the system call behind
// gethostuuid, which any account may make. osquery reads it the same way, so a
// device list that gets its data from osquery has the same id. The serial
// number stays empty: it is in the I/O registry, which needs cgo.
func darwinFirmware() (serial, uuid string, err error) {
	var id [16]byte
	wait := syscall.Timespec{Sec: 1}
	_, _, errno := syscall.Syscall(syscall.SYS_GETHOSTUUID,
		uintptr(unsafe.Pointer(&id)), uintptr(unsafe.Pointer(&wait)), 0)
	if errno != 0 {
		return "", "", errno
	}
	return "", formatUUID(id), nil
}

// darwinProcesses lists process names from kern.proc.all. Paths need cgo, so
// they stay empty.
func darwinProcesses() ([]Process, error) {
	s, err := syscall.Sysctl("kern.proc.all")
	if err != nil {
		return nil, err
	}
	buf := []byte(s)
	// Sysctl drops one trailing NUL byte; a record that ends in zeros comes
	// back one short.
	if len(buf)%kinfoSize == kinfoSize-1 {
		buf = append(buf, 0)
	}
	if len(buf)%kinfoSize != 0 {
		return nil, fmt.Errorf("kern.proc.all: unexpected length %d", len(buf))
	}
	return kinfoProcs(buf), nil
}
