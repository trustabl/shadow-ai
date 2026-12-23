package localgit

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// ErrShare is why Command refuses a repo on Windows: one of the repo's git
// files names a path on a network share. When git opens such a path, Windows
// connects to the server and can sign in there.
var ErrShare = errors.New("git is not started on this repo, because its git files name a path on a network share")

// maxText is the largest git file read here. A larger one counts as one that
// names a share.
const maxText = 8 << 20

// namesShare reports whether git, to read repo, would open a path on a network
// share that one of the repo's own files names. A share on the server repo is
// on itself does not count.
func namesShare(repo string) bool {
	if abs, err := filepath.Abs(repo); err == nil {
		repo = abs
	}
	f := finder{own: server(repo), seen: map[string]bool{}}
	// Git looks in the folders above too, and takes a folder that is itself
	// laid out like a .git folder.
	for dir := repo; ; dir = filepath.Dir(dir) {
		f.gitDir(filepath.Join(dir, ".git"))
		if _, err := os.Lstat(filepath.Join(dir, "HEAD")); err == nil {
			f.gitDir(dir)
		}
		if dir == filepath.Dir(dir) {
			return f.share || f.remote && f.partial
		}
	}
}

// finder goes through the files that tell git where to read. When it cannot
// tell what git would open, that counts as a share.
type finder struct {
	own     string          // the server the repo itself is on, if any
	seen    map[string]bool // the files it has read
	share   bool            // git would open a path on a share
	remote  bool            // a remote may be on a share
	partial bool            // git gets the objects it lacks from a remote
}

// gitDir reads a .git folder, or the folder a .git file names.
func (f *finder) gitDir(dir string) {
	if to, ok := strings.CutPrefix(f.read(dir), "gitdir: "); ok {
		dir = f.follow(filepath.Dir(dir), to)
	}
	common := dir
	if to := f.read(filepath.Join(dir, "commondir")); to != "" { // one of several work trees
		common = f.follow(dir, to)
	}
	f.config(filepath.Join(common, "config"))
	f.config(filepath.Join(dir, "config.worktree"))
	f.objects(filepath.Join(common, "objects"))
	if f.share {
		return
	}
	for _, old := range []string{"remotes", "branches"} { // git still reads remotes from here
		files, _ := os.ReadDir(filepath.Join(common, old))
		f.remote = f.remote || len(files) > 0
	}
}

// config reads a git config file and each file it includes, also one that git
// would include only on a condition.
func (f *finder) config(file string) {
	settings(f.read(file), func(key, value string) {
		_, rest, _ := strings.Cut(key, ".")
		switch name := key[strings.LastIndexByte(key, '.')+1:]; {
		case key == "include.path", strings.HasPrefix(key, "includeif.") && name == "path":
			f.config(f.follow(filepath.Dir(file), value))
		case name == "url", name == "pushurl", name == "insteadof", name == "pushinsteadof",
			name == "promisor", name == "partialclone":
			// Git goes to a remote only for an object it lacks. A remote's address
			// can also be its name, or the name of a rule that replaces addresses.
			f.remote = f.remote || f.onShare(value) || f.onShare(rest)
			f.partial = f.partial || name == "promisor" || name == "partialclone"
		case f.onShare(value):
			f.share = true
		}
	})
}

// objects reads the list of further object folders that an object folder can
// have.
func (f *finder) objects(dir string) {
	for _, line := range strings.Split(f.read(filepath.Join(dir, "info", "alternates")), "\n") {
		switch {
		case line == "", line[0] == '#':
		case line[0] == '"': // it can hold escapes, which git undoes
			f.share = true
		default:
			f.objects(f.follow(dir, line))
		}
	}
}

// follow gives the path of what a file in the folder base names.
func (f *finder) follow(base, name string) string {
	path := filepath.FromSlash(strings.TrimRight(name, "\r\n"))
	switch {
	case f.share || f.onShare(path):
		f.share = true
		return ""
	case filepath.IsAbs(path):
	case strings.Contains(path, ":"): // the current folder of a drive, or a stream of a file
		f.share = true
		return ""
	case strings.HasPrefix(path, string(filepath.Separator)): // the root of the current drive
		path = filepath.VolumeName(base) + path
	default:
		path = filepath.Join(base, path)
	}
	if _, err := os.Stat(path); err != nil {
		f.share = true
	}
	return path
}

// read gives the text of a file the first time it is asked for. After a share
// is found it opens nothing more, or it could open a path on it.
func (f *finder) read(path string) string {
	if f.share || f.seen[path] {
		return ""
	}
	f.seen[path] = true
	file, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer file.Close()
	text, err := io.ReadAll(io.LimitReader(file, maxText+1))
	if err != nil {
		return ""
	}
	if len(text) > maxText {
		f.share = true
		return ""
	}
	return string(text)
}

// onShare reports whether path is on a network share of another server than the
// repo's own.
func (f *finder) onShare(path string) bool {
	s := server(path)
	return s != "" && (s != f.own || s == "?" || s == ".")
}

// server gives the server of a path on a network share, and nothing for any
// other path. Windows takes either slash. The path of a device, such as //?/,
// gives "?" or ".", since it can lead to a share too.
func server(path string) string {
	path = strings.ReplaceAll(strings.TrimPrefix(path, ":(optional)"), `\`, "/")
	if strings.HasPrefix(path, "/??/") {
		return "?"
	}
	rest, ok := strings.CutPrefix(path, "//")
	if !ok {
		return ""
	}
	name, _, _ := strings.Cut(strings.TrimLeft(rest, "/"), "/")
	return strings.ToLower(name)
}

// The parts of a git config file, each at the start of the text.
var (
	blank   = regexp.MustCompile(`^(?:[ \t\r\n]+|[#;][^\n]*)`)
	section = regexp.MustCompile(`^\[([A-Za-z0-9.-]*)(?:[ \t\r]+("(?:[^"\\\n]|\\[^\n])*"))?\]`)
	setting = regexp.MustCompile(`^([A-Za-z][A-Za-z0-9-]*)[ \t]*` +
		`(?:=((?:[^"\\#;\n]|\\[\\"tbn\n]|"(?:[^"\\\n]|\\[\\"tbn\n])*")*)(?:[#;][^\n]*)?)?\n`)
	escape = regexp.MustCompile(`\\(.)`)
)

// settings calls use for each setting in the text of a git config file, as git
// reads it: with the section and the name in lower case, and only up to the
// first thing git cannot read.
func settings(text string, use func(key, value string)) {
	text = strings.ReplaceAll(strings.TrimPrefix(text, "\ufeff"), "\r\n", "\n")
	text += "\n\n" // to git, the end of the file ends a line too, even after a backslash
	base := ""
	for text != "" {
		m := blank.FindStringSubmatch(text)
		if m == nil {
			if m = section.FindStringSubmatch(text); m != nil && m[0] != "[]" {
				base = strings.ToLower(m[1]) + "."
				if sub := m[2]; sub != "" {
					base += escape.ReplaceAllString(sub[1:len(sub)-1], "$1") + "."
				}
			} else if m = setting.FindStringSubmatch(text); m != nil {
				use(base+strings.ToLower(m[1]), unquote(m[2]))
			} else {
				return
			}
		}
		text = text[len(m[0]):]
	}
}

// unquote undoes the quotes and escapes of a value in a git config file and
// drops the spaces around it. It ends the value at a zero byte, as git does.
func unquote(raw string) string {
	var out []byte
	end, quoted := 0, false
	for i := 0; i < len(raw); i++ {
		switch c := raw[i]; {
		case !quoted && strings.IndexByte(" \t\r", c) >= 0:
			if len(out) > 0 {
				out = append(out, c)
			}
			continue // it counts only when something follows
		case c == '"':
			quoted = !quoted
		case c == '\\':
			i++
			if raw[i] != '\n' { // else the value goes on in the next line
				out = append(out, strings.NewReplacer("t", "\t", "b", "\b", "n", "\n").Replace(raw[i:i+1])...)
			}
		default:
			out = append(out, c)
		}
		end = len(out)
	}
	value, _, _ := strings.Cut(string(out[:end]), "\x00")
	return value
}
