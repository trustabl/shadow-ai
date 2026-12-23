// Package localgit asks git about a repo on this machine. A repo can come from
// anyone, and its own settings can make git start a program, go to a server or,
// on Windows, open a path on a network share. So git never sees them. It runs in
// a folder made here, with settings made here, and all it reads from the repo
// are the objects.
package localgit

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"time"
)

// Repo is a repo on this machine that git can be asked about.
type Repo struct {
	// Origin is the address of the remote named origin, if there is one. It can
	// hold a secret.
	Origin string
	// Prefix is the path from the top of the repo to the folder that was opened,
	// with slashes. It is empty at the top.
	Prefix string

	bin     string // the git program
	root    string // the folder made here
	gitDir  string // what git takes for the .git folder, in root
	objects string // the repo's own folder of objects
	left    int64  // how much this package may still write in root
}

// Open gets the repo that the folder dir is in ready for git, the program bin.
// names are what the calls will name besides HEAD, such as origin/main. The
// caller closes the repo.
func Open(ctx context.Context, bin, dir string, names ...string) (*Repo, error) {
	src, err := find(dir)
	if err != nil {
		return nil, err
	}
	objects, err := src.objects()
	if err != nil {
		return nil, err
	}
	root, err := os.MkdirTemp("", "discover-git-")
	if err != nil {
		return nil, errors.New("a folder for git could not be made")
	}
	r := &Repo{Prefix: src.prefix, bin: bin, root: root, gitDir: root, objects: objects, left: maxFile}
	if err := r.fill(ctx, src, names); err != nil {
		r.Close()
		return nil, err
	}
	return r, nil
}

// Close removes the folder that Open made.
func (r *Repo) Close() { _ = os.RemoveAll(r.root) }

// Path is the path from the top of the repo of p, a path with slashes from the
// folder that was opened. Git takes only the first kind.
func (r *Repo) Path(p string) string { return path.Join(r.Prefix, p) }

// Command is a git call that reads the repo. It has no user or system config.
func (r *Repo) Command(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, r.bin, args...)
	cmd.Dir = r.root
	for _, k := range []string{"PATH", "SystemRoot", "TEMP", "TMP", "TMPDIR"} {
		if v, ok := os.LookupEnv(k); ok {
			cmd.Env = append(cmd.Env, k+"="+v)
		}
	}
	cmd.Env = append(cmd.Env,
		"GIT_DIR="+r.gitDir,
		"GIT_OBJECT_DIRECTORY="+r.objects,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_ALLOC_LIMIT=256m", // the most memory for one thing, such as an endless commit
		"GIT_LITERAL_PATHSPECS=1",
		"LC_ALL=C",
	)
	cmd.WaitDelay = 2 * time.Second
	return cmd
}

// config is the start of git's config. It has no remote, so git cannot go to get
// an object the repo lacks. An index of several packs is not used, because it
// names the packs by a path.
const config = `[core]
	bare = true
	multiPackIndex = false
	longPaths = true
	precomposeUnicode = true
`

// withExtension comes before an extension in git's config.
const withExtension = "\trepositoryformatversion = 1\n[extensions]\n"

// fill makes the folder that git takes for the .git folder.
func (r *Repo) fill(ctx context.Context, src *source, names []string) error {
	if err := r.write("HEAD", "ref: refs/heads/.none\n"); err != nil {
		return err
	}
	if err := os.Mkdir(filepath.Join(r.root, "refs"), 0o700); err != nil {
		return errMake
	}
	if err := r.write("config", config); err != nil {
		return err
	}
	set, err := r.settings(ctx, src)
	if err != nil {
		return err
	}
	r.Origin = set["remote.origin.url"]
	var extensions string
	switch set["extensions.objectformat"] {
	case "", "sha1":
	case "sha256":
		extensions += "\tobjectFormat = sha256\n"
	default:
		return errFormat
	}
	switch set["extensions.refstorage"] {
	case "", "files":
		err = r.copyRefs(src, names)
	case "reftable":
		extensions += "\trefStorage = reftable\n"
		err = r.copyTables(src)
	default:
		return errFormat
	}
	if err != nil {
		return err
	}
	// Where the history of a clone that holds only a part of it ends.
	if text, err := read(src.common, "shallow", maxText); err == nil {
		if err := r.write("shallow", text); err != nil {
			return err
		}
	} else if !missing(err) {
		return err
	}
	if extensions == "" {
		return nil
	}
	return r.write("config", config+withExtension+extensions)
}

// settings gives the few settings of the repo that matter here. Git gets the
// text of the repo's config as input, so no setting in it applies to git.
// Without --no-includes it would open the files that the text includes.
func (r *Repo) settings(ctx context.Context, src *source) (map[string]string, error) {
	text, err := read(src.common, "config", maxText)
	if missing(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := r.Command(ctx, "config", "--file", "-", "--no-includes", "--null", "--get-regexp",
		`^(remote\.origin\.url|extensions\.(objectformat|refstorage))$`)
	cmd.Stdin = strings.NewReader(text)
	out, err := cmd.Output()
	var exit *exec.ExitError
	if err != nil && !(errors.As(err, &exit) && exit.ExitCode() == 1) { // 1 is for none of them
		return nil, errors.New("git could not read the repo's config")
	}
	set := map[string]string{}
	for _, entry := range strings.Split(string(out), "\x00") {
		key, value, _ := strings.Cut(entry, "\n")
		if _, ok := set[key]; !ok { // git fetches from the first address
			set[key] = value
		}
	}
	return set, nil
}

// copyRefs writes HEAD and the refs that names can stand for.
func (r *Repo) copyRefs(src *source, names []string) error {
	refs := []string{"HEAD"}
	for _, name := range names {
		refs = append(refs, refsFor(name)...)
	}
	ids, branch, err := src.ids(refs)
	if err != nil {
		return err
	}
	var packed strings.Builder
	for ref, id := range ids {
		if strings.HasPrefix(ref, "refs/") {
			packed.WriteString(id + " " + ref + "\n")
		} else if err := r.write(ref, id+"\n"); err != nil {
			return err
		}
	}
	if ids["HEAD"] == "" { // a branch with no commit yet
		if err := r.write("HEAD", "ref: "+branch+"\n"); err != nil {
			return err
		}
	}
	return r.write("packed-refs", packed.String())
}

// copyTables copies the refs of a repo that keeps them in the reftable format.
// Git reads that format; this package does not. A work tree beside the main one
// has a table of its own, for its HEAD.
func (r *Repo) copyTables(src *source) error {
	if err := r.copyTable(src.common, ""); err != nil {
		return err
	}
	if src.git == src.common {
		return nil
	}
	const tree = "worktrees/tree"
	r.gitDir = filepath.Join(r.root, filepath.FromSlash(tree))
	if err := r.copyTable(src.git, tree); err != nil {
		return err
	}
	if err := r.write(tree+"/HEAD", "ref: refs/heads/.none\n"); err != nil {
		return err
	}
	return r.write(tree+"/commondir", "../..\n")
}

func (r *Repo) copyTable(from, to string) error {
	list, err := read(from, "reftable/tables.list", maxPath)
	if err != nil {
		return err
	}
	for _, name := range append(strings.Fields(list), "tables.list") {
		if name != filepath.Base(name) || !filepath.IsLocal(name) {
			return errFormat
		}
		in, err := open(from, "reftable/"+name)
		if err != nil {
			return err
		}
		err = r.copy(path.Join(to, "reftable", name), in)
		in.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

var (
	errMake   = errors.New("a file for git could not be made")
	errFormat = errors.New("the repo is kept in a form this tool does not read")
)

// write writes a file of the folder made here.
func (r *Repo) write(name, text string) error { return r.copy(name, strings.NewReader(text)) }

func (r *Repo) copy(name string, from io.Reader) error {
	to := filepath.Join(r.root, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
		return errMake
	}
	f, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return errMake
	}
	n, err := io.Copy(f, io.LimitReader(from, r.left))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return errMake
	}
	if r.left -= n; r.left <= 0 {
		return errFile
	}
	return nil
}
