package safefs

import (
	"errors"
	"io/fs"
	"os"
	"syscall"
)

// 0x40000 is not a placeholder here. Only in a folder listing does it mean that
// opening the file fetches it. In the attributes of one file, which is what
// this package reads, it says that the file has extended attributes. Windows
// sets it on some files and folders of apps it trusts, such as Edge.
const (
	attrReparse     = 0x400
	attrOffline     = 0x1000
	attrRecallData  = 0x400000
	attrPlaceholder = attrOffline | attrRecallData
	flagOpenReparse = 0x00200000
)

func attrsOf(fi os.FileInfo) uint32 {
	if d, ok := fi.Sys().(*syscall.Win32FileAttributeData); ok {
		return d.FileAttributes
	}
	return 0
}

func attrError(a uint32) error {
	if a&attrPlaceholder != 0 {
		return errPlaceholder
	}
	if a&attrReparse != 0 {
		return errLink
	}
	return nil
}

// openFile opens a regular file without following a reparse point.
func openFile(real string) (*os.File, int64, error) {
	fi, err := os.Lstat(real)
	if err != nil {
		return nil, 0, err
	}
	if e := attrError(attrsOf(fi)); e != nil {
		return nil, 0, e
	}
	if fi.IsDir() {
		return nil, 0, errSpecial
	}
	name, err := syscall.UTF16PtrFromString(real)
	if err != nil {
		return nil, 0, ErrNotExist
	}
	h, err := syscall.CreateFile(name, syscall.GENERIC_READ,
		syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE|syscall.FILE_SHARE_DELETE,
		nil, syscall.OPEN_EXISTING, syscall.FILE_ATTRIBUTE_NORMAL|flagOpenReparse, 0)
	if err != nil {
		return nil, 0, &fs.PathError{Op: "open", Path: real, Err: err}
	}
	if t, err := syscall.GetFileType(h); err != nil || t != syscall.FILE_TYPE_DISK {
		syscall.CloseHandle(h)
		return nil, 0, errSpecial
	}
	var info syscall.ByHandleFileInformation
	if err := syscall.GetFileInformationByHandle(h, &info); err != nil {
		syscall.CloseHandle(h)
		return nil, 0, &fs.PathError{Op: "stat", Path: real, Err: err}
	}
	if e := attrError(info.FileAttributes); e != nil {
		syscall.CloseHandle(h)
		return nil, 0, e
	}
	if info.FileAttributes&syscall.FILE_ATTRIBUTE_DIRECTORY != 0 {
		syscall.CloseHandle(h)
		return nil, 0, errSpecial
	}
	size := int64(info.FileSizeHigh)<<32 | int64(info.FileSizeLow)
	return os.NewFile(uintptr(h), real), size, nil
}

func openDir(real string) (*os.File, error) { return os.Open(real) }

func lstatKind(fi os.FileInfo) (link, placeholder bool) {
	a := attrsOf(fi)
	return a&attrReparse != 0 || fi.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0, a&attrPlaceholder != 0
}

func entryIsLink(m fs.FileMode) bool { return m&(fs.ModeSymlink|fs.ModeIrregular) != 0 }

// A sharing violation (error 32) means another process holds the file.
func isSharing(err error) bool {
	var en syscall.Errno
	if errors.As(err, &en) {
		return en == 32
	}
	return false
}
