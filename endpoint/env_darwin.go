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

// darwinProcesses lists the running programs: the names from kern.proc.all, and
// the path of each one's file from programPath.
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
	return kinfoProcs(buf, programPath), nil
}

// programPath returns the path of the file a process runs, or "" when the system
// does not give it, as for a process that has ended. It makes the system call
// behind proc_pidpath, which any account may make for every process. The
// arguments and the environment take another call, which is never made.
func programPath(pid int32) string {
	const (
		pidInfo  = 2    // PROC_INFO_CALL_PIDINFO
		pathInfo = 11   // PROC_PIDPATHINFO
		maxSize  = 4096 // PROC_PIDPATHINFO_MAXSIZE
	)
	buf := make([]byte, maxSize)
	_, _, errno := syscall.Syscall6(syscall.SYS_PROC_INFO, pidInfo, uintptr(pid), pathInfo, 0,
		uintptr(unsafe.Pointer(&buf[0])), maxSize)
	if errno != 0 {
		return ""
	}
	return cString(buf)
}
