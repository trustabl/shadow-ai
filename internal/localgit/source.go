package localgit

import (
	"bufio"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
)

var (
	// ErrNotRepo is a folder that is not in the work tree of a git repo.
	ErrNotRepo = errors.New("this is not a git repo")
	// ErrShare is a repo on Windows with a path in its git files that is on a
	// network share, or that this package cannot check. To open a path on a share,
	// Windows connects to the server and can sign in there.
	ErrShare = errors.New("one of the repo's git files names a path on a network share, or one this tool cannot check")

	errFile = errors.New("one of the repo's git files could not be read")
	errRef  = errors.New("one of the repo's refs is broken")
)

// The most this package reads of one of the repo's own files.
const (
	maxPath = 32 << 10  // of one with a path or a few names in it
	maxText = 4 << 20   // of the config, or of FETCH_HEAD, which has every branch
	maxFile = 256 << 20 // of one with every ref
)

// source reads the files in a repo's own .git folder.
type source struct {
	prefix string // the path from the top of the repo to the folder asked for
	git    string // the .git folder of the work tree
	common string // the .git folder of the repo, which its work trees share
}

// find gives the repo that the folder dir is in: the one with its top closest
// above dir, or at dir.
func find(dir string) (*source, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, ErrNotRepo
	}
	dir = realPath(dir)
	top, src := dir, &source{}
	for {
		if src.git, err = gitDir(top); err != nil {
			return nil, err
		}
		if src.git != "" {
			break
		}
		up := filepath.Dir(top)
		if up == top {
			return nil, ErrNotRepo
		}
		top = up
	}
	for ; dir != top; dir = filepath.Dir(dir) {
		src.prefix = path.Join(nameOnDisk(dir), src.prefix)
	}
	src.common = src.git
	to, err := read(src.git, "commondir", maxPath)
	if err == nil {
		src.common, err = follow(src.git, strings.TrimRight(to, "\r\n"))
	} else if missing(err) {
		err = nil
	}
	return src, plain(err)
}

// nameOnDisk is the name of the folder dir as the disk has it. A Mac also finds a
// folder by its name in other letters, but git does not.
func nameOnDisk(dir string) string {
	name := filepath.Base(dir)
	info, err := os.Lstat(dir)
	if err != nil {
		return name
	}
	found := name
	list, _ := os.ReadDir(filepath.Dir(dir))
	for _, e := range list {
		if e.Name() == name {
			return name
		}
		if !strings.EqualFold(e.Name(), name) {
			continue
		}
		if i, err := e.Info(); err == nil && os.SameFile(i, info) {
			found = e.Name()
		}
	}
	return found
}

// gitDir gives the .git folder of the work tree with its top at top: the one
// there, or the one that a .git file there names. It is empty when there is none.
func gitDir(top string) (string, error) {
	name := ".git"
	text, err := read(top, name, maxPath)
	isFile := err == nil
	if isFile {
		to, ok := strings.CutPrefix(text, "gitdir: ")
		if !ok {
			return "", ErrNotRepo
		}
		name = strings.TrimRight(to, "\r\n")
	} else if !missing(err) {
		return "", err
	}
	dir, err := follow(top, name)
	if err == nil {
		_, err = follow(dir, "HEAD")
	}
	switch {
	case err == nil:
		return dir, nil
	case !missing(err):
		return "", plain(err)
	case isFile:
		return "", ErrNotRepo
	}
	return "", nil // git looks further up too
}

// missing reports whether err is about a file that is not there.
func missing(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
}

// plain leaves the path out of an error of the file system.
func plain(err error) error {
	if err == nil || errors.Is(err, ErrShare) {
		return err
	}
	return errFile
}

// open opens the file name in the folder dir, one of the repo's own. A folder of
// that name counts as a file that is not there.
func open(dir, name string) (*os.File, error) {
	path, err := follow(dir, name)
	if missing(err) {
		return nil, fs.ErrNotExist
	}
	if err != nil {
		return nil, plain(err)
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, errFile
	}
	if info.IsDir() {
		return nil, fs.ErrNotExist
	}
	if !info.Mode().IsRegular() || info.Size() > maxFile {
		return nil, errFile
	}
	f, err := os.Open(path)
	return f, plain(err)
}

// read gives the text of a file that open can open, unless it is longer than
// limit.
func read(dir, name string, limit int) (string, error) {
	f, err := open(dir, name)
	if err != nil {
		return "", err
	}
	defer f.Close()
	text, err := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	if err != nil || len(text) > limit {
		return "", errFile
	}
	return string(text), nil
}

// objects gives the repo's folder of objects, the one folder of the repo that
// git reads by itself.
func (s *source) objects() (string, error) {
	dir, err := follow(s.common, "objects")
	if err == nil {
		dir = realPath(dir)
		err = checkObjects(dir)
	}
	return dir, plain(err)
}

// notRef matches a name that git does not take for the name of a ref.
var notRef = regexp.MustCompile(`^@?$|[\x00-\x20\x7f~^:?*[\\]|\.\.|@\{|//|^/|/$|(?:^|/)\.|\.$|\.lock(?:/|$)`)

// refsFor gives each ref that name can stand for, as in git's "gitrevisions". In
// name, more can come after the ref, as in main~2.
func refsFor(name string) []string {
	if i := strings.IndexAny(name, "~^:"); i >= 0 {
		name = name[:i]
	}
	if notRef.MatchString(name) {
		return nil
	}
	refs := []string{"refs/" + name, "refs/tags/" + name, "refs/heads/" + name,
		"refs/remotes/" + name, "refs/remotes/" + name + "/HEAD"}
	if strings.HasPrefix(name, "refs/") || strings.Trim(name, "ABCDEFGHIJKLMNOPQRSTUVWXYZ_") == "" { // such as FETCH_HEAD
		refs = append(refs, name)
	}
	return refs
}

// objectID matches the name of an object at the start of a line.
var objectID = regexp.MustCompile(`^(?:[0-9a-f]{64}|[0-9a-f]{40})(?:\s|$)`)

// ids gives the object that each ref names, without the refs that are not there,
// and the branch that HEAD is on, if it is on one.
func (s *source) ids(refs []string) (ids map[string]string, branch string, err error) {
	ids = map[string]string{}
	packed := map[string][]string{} // a name to look for in packed-refs, and the refs that lead to it
	for _, ref := range refs {
		name, id, err := s.loose(ref)
		if errors.Is(err, errRef) && ref != "HEAD" {
			continue // git tries the next ref the name can stand for
		}
		if err != nil {
			return nil, "", err
		}
		if ref == "HEAD" && name != ref {
			branch = name
		}
		if id != "" {
			ids[ref] = id
		} else {
			packed[name] = append(packed[name], ref)
		}
	}
	f, err := open(s.common, "packed-refs")
	if missing(err) {
		return ids, branch, nil
	}
	if err != nil {
		return nil, "", err
	}
	defer f.Close()
	lines := bufio.NewScanner(f)
	for lines.Scan() {
		id, name, _ := strings.Cut(lines.Text(), " ")
		for _, ref := range packed[name] {
			if !objectID.MatchString(id) {
				return nil, "", errRef
			}
			ids[ref] = id
		}
	}
	return ids, branch, plain(lines.Err())
}

// loose reads the file of a ref, and of the refs it leads to. It gives the name
// of the last one, and its object unless that one has no file.
func (s *source) loose(ref string) (name, id string, err error) {
	name = ref
	for range 5 { // as far as git goes
		dir := s.common
		if !strings.HasPrefix(name, "refs/") {
			dir = s.git
		}
		if !filepath.IsLocal(filepath.FromSlash(name)) { // to Windows, refs/heads/aux is a device
			return name, "", nil
		}
		text, err := read(dir, name, maxText)
		if missing(err) || errors.Is(err, ErrShare) { // Windows has no file refs/heads/a|b, say
			return name, "", nil
		}
		if err != nil {
			return "", "", err
		}
		to, ok := strings.CutPrefix(text, "ref:")
		if !ok {
			if id = objectID.FindString(text); id == "" {
				return "", "", errRef
			}
			return name, strings.TrimSpace(id), nil
		}
		if name = strings.TrimSpace(to); !strings.HasPrefix(name, "refs/") || notRef.MatchString(name) {
			return "", "", errRef
		}
	}
	return "", "", errRef
}
