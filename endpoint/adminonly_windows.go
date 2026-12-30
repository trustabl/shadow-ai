//go:build windows

package endpoint

import (
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/trustabl/shadow-ai/internal/finalpath"
)

// The rights that count as changing a file or folder.
const (
	// deleteChild is FILE_DELETE_CHILD: to delete what is in a folder, whatever
	// the rights on it are.
	deleteChild = 0x40
	// takeOver is to put something else in its place: to delete or rename it, or
	// to change who may do what with it.
	takeOver = deleteChild | windows.DELETE | windows.WRITE_DAC | windows.WRITE_OWNER | windows.GENERIC_WRITE | windows.GENERIC_ALL
	// change is also to write to a file, or to add one to a folder.
	change = takeOver | windows.FILE_WRITE_DATA | windows.FILE_APPEND_DATA
)

func realPath(p string) (string, error) { return finalpath.Of(p) }

// heldByAdmin reports whether only administrators can change what is at path,
// or, for a folder above it, take that folder over. Windows lets everybody add
// files to C:\ProgramData, and adding one changes nothing that is there.
func heldByAdmin(path string, above bool) (bool, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return false, err
	}
	// A link is opened itself, because whoever can change the link decides.
	h, err := windows.CreateFile(name, windows.READ_CONTROL,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return false, err
	}
	defer func() { _ = windows.CloseHandle(h) }()
	sd, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return false, err
	}
	if above {
		return heldByAdmins(sd, takeOver), nil
	}
	return heldByAdmins(sd, change), nil
}

// heldByAdmins reports whether an administrator owns a file or folder, and
// nobody else has one of the rights. An entry that takes a right away is not
// looked at, so in doubt the answer is no.
func heldByAdmins(sd *windows.SECURITY_DESCRIPTOR, rights windows.ACCESS_MASK) bool {
	owner, _, err := sd.Owner()
	if err != nil || owner == nil || !isAdmin(owner) {
		return false
	}
	list, _, err := sd.DACL()
	if err != nil || list == nil {
		return false // with no list everybody may do everything
	}
	for i := range uint32(list.AceCount) {
		var ace *windows.ACCESS_ALLOWED_ACE
		if windows.GetAce(list, i, &ace) != nil {
			return false
		}
		kind, flags := ace.Header.AceType, ace.Header.AceFlags
		if kind == windows.ACCESS_DENIED_ACE_TYPE || flags&windows.INHERIT_ONLY_ACE != 0 || ace.Mask&rights == 0 {
			continue
		}
		if kind != windows.ACCESS_ALLOWED_ACE_TYPE || !isAdmin((*windows.SID)(unsafe.Pointer(&ace.SidStart))) {
			return false
		}
	}
	return true
}

// isAdmin reports whether an account runs the machine, or is one that runs the
// domain it is in.
func isAdmin(account *windows.SID) bool {
	id := account.String()
	switch id {
	case "S-1-5-18", // SYSTEM
		"S-1-5-32-544", // Administrators
		"S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464", // TrustedInstaller
		"S-1-3-4": // the owner, who is checked
		return true
	}
	if !strings.HasPrefix(id, "S-1-5-21-") {
		return false
	}
	switch id[strings.LastIndexByte(id, '-')+1:] {
	case "500", "512", "519": // Administrator, Domain Admins, Enterprise Admins
		return true
	}
	return false
}
