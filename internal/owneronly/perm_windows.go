package owneronly

import (
	"fmt"
	"io/fs"
	"os"
	"runtime"
	"syscall"
	"unsafe"
)

var (
	advapi32                  = syscall.NewLazyDLL("advapi32.dll")
	procInitializeAcl         = advapi32.NewProc("InitializeAcl")
	procAddAccessAllowedAceEx = advapi32.NewProc("AddAccessAllowedAceEx")
	procSetNamedSecurityInfoW = advapi32.NewProc("SetNamedSecurityInfoW")
)

const (
	aclRevision               = 2
	fileAllAccess             = 0x1f01ff
	seFileObject              = 1
	daclSecurityInformation   = 0x4
	protectedDaclSecurityInfo = 0x80000000

	// inheritBoth lets files and folders made later inherit the entry.
	inheritBoth = 0x3
)

// Folder makes a folder the tool made accessible to its user only. Files
// and folders made in it inherit that.
func Folder(path string) error {
	return ownerOnly(path, inheritBoth)
}

// File makes a file accessible to its user only.
func File(_ *os.File, path string) error {
	return ownerOnly(path, 0)
}

// CheckFolder leaves a folder that already exists as it is. Changing an
// inheritable access list would rewrite every file below it, so each file
// the tool writes there is protected on its own instead.
func CheckFolder(string, fs.FileInfo) error {
	return nil
}

// Own takes every file: on Windows, what a file says of itself does not tell who
// it belongs to.
func Own(fs.FileInfo) bool {
	return true
}

// ownerOnly gives path a protected access list with one entry: full access
// for the user the process runs as. Entries it inherited are dropped.
func ownerOnly(path string, inherit uint32) error {
	token, err := syscall.OpenCurrentProcessToken()
	if err != nil {
		return fmt.Errorf("read the user the tool runs as: %w", err)
	}
	defer token.Close()
	user, err := token.GetTokenUser()
	if err != nil {
		return fmt.Errorf("read the user the tool runs as: %w", err)
	}
	sid := user.User.Sid
	// An ACL header, an ACCESS_ALLOWED_ACE up to its SID, then the SID.
	size := 8 + 8 + syscall.GetLengthSid(sid)
	acl := make([]uint32, (size+3)/4) // an ACL is DWORD aligned
	if r, _, err := procInitializeAcl.Call(uintptr(unsafe.Pointer(&acl[0])), uintptr(size), aclRevision); r == 0 {
		return fmt.Errorf("build the access list for %s: %w", path, err)
	}
	if r, _, err := procAddAccessAllowedAceEx.Call(uintptr(unsafe.Pointer(&acl[0])), aclRevision, uintptr(inherit), fileAllAccess, uintptr(unsafe.Pointer(sid))); r == 0 {
		return fmt.Errorf("build the access list for %s: %w", path, err)
	}
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	if r, _, _ := procSetNamedSecurityInfoW.Call(uintptr(unsafe.Pointer(name)), seFileObject,
		daclSecurityInformation|protectedDaclSecurityInfo, 0, 0, uintptr(unsafe.Pointer(&acl[0])), 0); r != 0 {
		return fmt.Errorf("make %s readable by its owner only: %w", path, syscall.Errno(r))
	}
	runtime.KeepAlive(user)
	return nil
}
