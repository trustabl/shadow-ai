//go:build unix

package safefs

import (
	"io/fs"
	"os"
	"syscall"
)

// openFile opens a regular file without following a link. The returned
// size is the size at open time.
func openFile(real string) (*os.File, int64, error) {
	var fd int
	var err error
	for {
		fd, err = syscall.Open(real, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC|syscall.O_NOCTTY, 0)
		if err != syscall.EINTR {
			break
		}
	}
	if err != nil {
		switch err {
		case syscall.ELOOP:
			return nil, 0, errLink
		case syscall.ENXIO:
			return nil, 0, errSpecial
		case syscall.ENOENT, syscall.ENOTDIR:
			return nil, 0, ErrNotExist
		}
		return nil, 0, &fs.PathError{Op: "open", Path: real, Err: err}
	}
	var st syscall.Stat_t
	if err := syscall.Fstat(fd, &st); err != nil {
		syscall.Close(fd)
		return nil, 0, &fs.PathError{Op: "fstat", Path: real, Err: err}
	}
	if st.Mode&syscall.S_IFMT != syscall.S_IFREG {
		syscall.Close(fd)
		return nil, 0, errSpecial
	}
	if dataless(&st) {
		syscall.Close(fd)
		return nil, 0, errPlaceholder
	}
	return os.NewFile(uintptr(fd), real), int64(st.Size), nil
}

// openDir opens a directory without following a link.
func openDir(real string) (*os.File, error) {
	var fd int
	var err error
	for {
		fd, err = syscall.Open(real, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_DIRECTORY|syscall.O_CLOEXEC|syscall.O_NOCTTY, 0)
		if err != syscall.EINTR {
			break
		}
	}
	if err != nil {
		if err == syscall.ELOOP {
			return nil, errLink
		}
		return nil, &fs.PathError{Op: "open", Path: real, Err: err}
	}
	return os.NewFile(uintptr(fd), real), nil
}

// lstatKind reports whether a Lstat result is a link or a cloud placeholder.
func lstatKind(fi os.FileInfo) (link, placeholder bool) {
	link = fi.Mode()&os.ModeSymlink != 0
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		placeholder = dataless(st)
	}
	return link, placeholder
}

func entryIsLink(m fs.FileMode) bool { return m&fs.ModeSymlink != 0 }

// isSharing is a Windows-only condition.
func isSharing(err error) bool { return false }
