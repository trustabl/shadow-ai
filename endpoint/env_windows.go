//go:build windows

package endpoint

import (
	"errors"
	"os"
	"os/user"
	"strings"
	"syscall"
	"unsafe"

	"github.com/trustabl/shadow-ai/endpoint/internal/winreg"
)

var (
	kernel32                = syscall.NewLazyDLL("kernel32.dll")
	procQueryFullImageName  = kernel32.NewProc("QueryFullProcessImageNameW")
	procGetSystemFirmware   = kernel32.NewProc("GetSystemFirmwareTable")
	procGetCurrentProcessFn = kernel32.NewProc("GetCurrentProcess")
)

const (
	tokenQuery                     = 0x0008
	tokenElevationClass            = 20
	processQueryLimitedInformation = 0x1000
	firmwareRSMB                   = 'R'<<24 | 'S'<<16 | 'M'<<8 | 'B'
)

// LocalEnv describes this machine.
func LocalEnv() (Env, error) {
	e, err := baseEnv()
	if err != nil {
		return Env{}, err
	}
	if u, err := user.Current(); err == nil {
		e.Current.SID = u.Uid
	}
	e.Current.Person = true
	e.Elevated = isElevated()
	e.SystemDrive = envOr("SystemDrive", "C:")
	pf := envOr("ProgramW6432", "")
	if pf == "" {
		pf = envOr("ProgramFiles", "C:/Program Files")
	}
	e.ProgramFiles = slashes(pf)
	e.ProgramData = slashes(envOr("ProgramData", "C:/ProgramData"))
	e.Registry = winreg.Open()
	e.Processes = windowsProcesses
	e.Firmware = windowsFirmware
	e.AdminOnly = adminOnly
	return e, nil
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func slashes(p string) string { return strings.ReplaceAll(p, `\`, "/") }

func isElevated() bool {
	cur, _, _ := procGetCurrentProcessFn.Call()
	var tok syscall.Token
	if err := syscall.OpenProcessToken(syscall.Handle(cur), tokenQuery, &tok); err != nil {
		return false
	}
	defer tok.Close()
	var elevation, ret uint32
	if err := syscall.GetTokenInformation(tok, tokenElevationClass, (*byte)(unsafe.Pointer(&elevation)), uint32(unsafe.Sizeof(elevation)), &ret); err != nil {
		return false
	}
	return elevation != 0
}

func windowsProcesses() ([]Process, error) {
	snap, err := syscall.CreateToolhelp32Snapshot(syscall.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, err
	}
	defer syscall.CloseHandle(snap)
	var pe syscall.ProcessEntry32
	pe.Size = uint32(unsafe.Sizeof(pe))
	if err := syscall.Process32First(snap, &pe); err != nil {
		return nil, err
	}
	var out []Process
	for {
		p := Process{Name: syscall.UTF16ToString(pe.ExeFile[:])}
		p.Path, p.SID = processInfo(pe.ProcessID)
		if p.Name != "" {
			out = append(out, p)
		}
		if err := syscall.Process32Next(snap, &pe); err != nil {
			break
		}
	}
	return out, nil
}

// processInfo returns the program path of a process and the SID of the
// account that runs it, each "" when it is refused.
func processInfo(pid uint32) (path, sid string) {
	h, err := syscall.OpenProcess(processQueryLimitedInformation, false, pid)
	if err != nil {
		return "", ""
	}
	defer syscall.CloseHandle(h)
	buf := make([]uint16, 32768)
	n := uint32(len(buf))
	r, _, _ := procQueryFullImageName.Call(uintptr(h), 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&n)))
	if r != 0 {
		path = slashes(syscall.UTF16ToString(buf[:n]))
	}
	var tok syscall.Token
	if syscall.OpenProcessToken(h, tokenQuery, &tok) == nil {
		if u, err := tok.GetTokenUser(); err == nil {
			sid, _ = u.User.Sid.String()
		}
		tok.Close()
	}
	return path, sid
}

func windowsFirmware() (string, string, error) {
	if err := procGetSystemFirmware.Find(); err != nil {
		return "", "", err
	}
	size, _, _ := procGetSystemFirmware.Call(firmwareRSMB, 0, 0, 0)
	if size == 0 {
		return "", "", errors.New("no SMBIOS firmware table")
	}
	buf := make([]byte, size)
	got, _, _ := procGetSystemFirmware.Call(firmwareRSMB, 0, uintptr(unsafe.Pointer(&buf[0])), size)
	if got == 0 || got > size {
		return "", "", errors.New("SMBIOS firmware table unreadable")
	}
	serial, uuid := parseSMBIOS(buf[:got])
	return serial, uuid, nil
}
