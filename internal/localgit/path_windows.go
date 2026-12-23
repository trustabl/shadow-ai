package localgit

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"

	"golang.org/x/sys/windows"
)

// follow gives the path of name, as one of the repo's files has it, seen from the
// folder base. It goes one step at a time and looks where a link leads before it
// goes there, so it opens no path on a network share. Only a share on the server
// that base is on is fine: the person who named the repo named that server. The
// path has no links in it, and base may have none.
func follow(base, name string) (string, error) {
	at, steps, err := start(base, name)
	if err != nil {
		return "", err
	}
	for links := 0; len(steps) > 0; {
		step := steps[0]
		steps = steps[1:]
		if step == "." {
			continue
		}
		if step == ".." {
			at = filepath.Dir(at)
			continue
		}
		next := filepath.Join(at, step)
		info, err := os.Lstat(next)
		if err != nil {
			return "", err
		}
		to, err := linkTo(next, info.Mode())
		if err != nil {
			return "", err
		}
		if to == "" {
			at = next
			continue
		}
		if links++; links > 40 {
			return "", ErrShare
		}
		var more []string
		if at, more, err = start(at, to); err != nil {
			return "", err
		}
		steps = append(more, steps...)
	}
	return at, nil
}

// odd matches a step of a path that git and Windows may read in different ways:
// Windows drops spaces and dots at its end, and a colon names a stream of a file.
var odd = regexp.MustCompile(`[\x00-\x1f<>:"|?*]|[ .]$`)

// start gives the folder where the path name starts, seen from the folder base,
// and the steps to take from there.
func start(base, name string) (at string, steps []string, err error) {
	volume := filepath.VolumeName(name)
	rest := name[len(volume):]
	rooted := rest != "" && os.IsPathSeparator(rest[0])
	switch {
	case volume == "" && !rooted:
		at = base
	case volume != "" && rooted && isHere(volume, base):
		at = volume + `\`
	default: // elsewhere, or seen from a folder or a drive that base does not tell
		return "", nil, ErrShare
	}
	steps = strings.FieldsFunc(rest, func(r rune) bool { return r == '/' || r == '\\' })
	for _, step := range steps {
		if step != "." && step != ".." && odd.MatchString(step) {
			return "", nil, ErrShare
		}
	}
	if !utf8.ValidString(name) { // git and Go make different names of it
		return "", nil, ErrShare
	}
	return at, steps, nil
}

// isHere reports whether volume, the start of a path, is a drive or a disk of
// this machine, or a share on the server that base is on.
func isHere(volume, base string) bool {
	if len(volume) == 2 || strings.HasPrefix(strings.ToLower(volume), `\\?\volume{`) {
		return true
	}
	server := func(volume string) string { // empty for a drive, and ? or . for a device
		name, _, _ := strings.Cut(strings.TrimPrefix(volume, `\\`), `\`)
		if name == volume || name == "?" || name == "." {
			return ""
		}
		return name
	}
	own := server(filepath.VolumeName(base))
	return own != "" && strings.EqualFold(server(volume), own)
}

// linkTo gives where a link leads. It is empty for what is no link. A folder that
// a cloud drive fills in is none.
func linkTo(path string, mode fs.FileMode) (string, error) {
	if mode&(fs.ModeSymlink|fs.ModeIrregular) == 0 {
		return "", nil
	}
	to, err := os.Readlink(path)
	if err != nil && mode&fs.ModeSymlink == 0 {
		return "", nil
	}
	return to, err
}

// checkObjects looks for what leads git out of dir, a folder of objects: a link
// in it, and its list of further folders. Git follows both.
func checkObjects(dir string) error {
	seen := map[string]bool{}
	var check func(dir string) error
	check = func(dir string) error {
		if seen[dir] {
			return nil
		}
		if seen[dir] = true; len(seen) > 100 {
			return ErrShare
		}
		further := func(base, name string) error {
			to, err := follow(base, name)
			if missing(err) {
				return nil
			}
			if err != nil {
				return err
			}
			return check(to)
		}
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if to, err := linkTo(path, d.Type()); to == "" {
				return err
			}
			return further(filepath.Dir(path), d.Name())
		})
		if err != nil {
			return err
		}
		list, err := read(dir, "info/alternates")
		if err != nil && !missing(err) {
			return err
		}
		for _, line := range strings.Split(list, "\n") {
			if line == "" || line[0] == '#' {
				continue
			}
			if err := further(dir, line); err != nil {
				return err
			}
		}
		return nil
	}
	return check(dir)
}

// realPath is the path Windows itself gives the folder dir, without the links,
// junctions and mapped drives on the way to it. It is dir when Windows gives
// none.
func realPath(dir string) string {
	name, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return dir
	}
	h, err := windows.CreateFile(name, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return dir
	}
	defer func() { _ = windows.CloseHandle(h) }()
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n, err := windows.GetFinalPathNameByHandle(h, &buf[0], uint32(len(buf)), 0)
	if err != nil || int(n) > len(buf) {
		return dir
	}
	path := windows.UTF16ToString(buf[:n])
	if share, ok := strings.CutPrefix(path, `\\?\UNC\`); ok {
		return `\\` + share
	}
	return strings.TrimPrefix(path, `\\?\`)
}
