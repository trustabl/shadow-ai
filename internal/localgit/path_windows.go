package localgit

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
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
		// After a link, a path that goes up can start from the link or from where it
		// leads. So can a relative link behind another one.
		relative := filepath.VolumeName(to) == ""
		if links++; links > 40 || relative && links > 1 || slices.Contains(steps, "..") {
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
	if !utf8.ValidString(name) { // git and Go make different names of it
		return "", nil, ErrShare
	}
	for _, step := range strings.FieldsFunc(rest, func(r rune) bool { return r == '/' || r == '\\' }) {
		if step == "." {
			continue
		}
		if step != ".." && odd.MatchString(step) {
			return "", nil, ErrShare
		}
		steps = append(steps, step)
	}
	return at, steps, nil
}

// isHere reports whether volume, the start of a path, is a drive or a disk of
// this machine, or a share on the server that base is on. A drive can stand for a
// share too, but then the user has set it up.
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
// where git reads, and the list of further folders of objects. Git follows both
// by itself.
func checkObjects(dir string) error {
	type folder struct {
		path   string
		linked bool // the path that git has for it goes through a link
	}
	folders, lines := []folder{{path: dir}}, 0
	for i := 0; i < len(folders); i++ {
		at := folders[i]
		if err := checkLinks(at.path); err != nil {
			return err
		}
		list, err := read(at.path, "info/alternates", maxPath)
		if err != nil && !missing(err) {
			return err
		}
		for _, line := range strings.Split(list, "\n") {
			if line == "" || line[0] == '#' {
				continue
			}
			// Behind a link, it depends on the git where a relative path starts.
			relative := filepath.VolumeName(line) == ""
			if lines++; lines > 20 || relative && at.linked {
				return ErrShare
			}
			to, err := follow(at.path, line)
			if missing(err) {
				return ErrShare // git may find what is not there for this package
			}
			if err != nil {
				return err
			}
			if relative {
				line = filepath.Join(at.path, line)
			}
			drive := filepath.VolumeName(to) // which can stand for a folder
			next := folder{to, to != filepath.Clean(line) || !strings.EqualFold(filepath.VolumeName(realPath(to)), drive)}
			if !slices.Contains(folders, next) {
				folders = append(folders, next)
			}
		}
	}
	return nil
}

// checkLinks looks for a link in dir, a folder of objects, where git reads. Git
// makes none there.
func checkLinks(dir string) error {
	places := []string{"", "pack", "info", "info/commit-graphs"} // each after the one it is in
	for i := range 256 {
		places = append(places, fmt.Sprintf("%02x", i))
	}
	for _, place := range places {
		list, err := os.ReadDir(filepath.Join(dir, place))
		if missing(err) && place != "" {
			continue
		}
		if err != nil {
			return err
		}
		for _, e := range list {
			to, err := linkTo(filepath.Join(dir, place, e.Name()), e.Type())
			if err != nil {
				return err
			}
			if to != "" {
				return ErrShare
			}
		}
	}
	return nil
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
