package run

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/trustabl/shadow-ai/code"
	"github.com/trustabl/shadow-ai/internal/localgit"
)

// ErrBaseMissing is a base REF that names nothing in the clone. The tool never
// fetches, so the person fetches it first.
var ErrBaseMissing = errors.New("run: the base is not in this clone")

// errTreeTooLarge is a base tree past the finder's file or byte cap. BaseShapes
// treats it as a base it could not read in full, not as a failed run.
var errTreeTooLarge = errors.New("the base tree is larger than this tool reads")

// skipDirs is a copy of the folders the code scan's walker never enters (see
// skipDirs in code/walk.go; keep the two in step). The base copy must leave out
// what the walker never reads, so a vendored or built folder costs neither
// disk nor the caps.
var skipDirs = map[string]bool{
	".git": true, "node_modules": true, ".venv": true, "venv": true,
	"__pycache__": true, "site-packages": true, ".tox": true, ".nox": true,
	"bower_components": true, "vendor": true, ".terraform": true,
	".next": true, ".nuxt": true, "dist": true, "build": true, "target": true,
	".gradle": true, ".idea": true, ".mypy_cache": true, ".pytest_cache": true,
	".cache": true,
}

// inSkippedDir reports whether a tree path has a folder segment the walker
// never enters. The last segment is the file and is not a folder.
func inSkippedDir(p string) bool {
	parts := strings.Split(p, "/")
	for _, d := range parts[:len(parts)-1] {
		if skipDirs[d] {
			return true
		}
	}
	return false
}

const (
	gitQuickTimeout = 30 * time.Second
	gitTreeTimeout  = 10 * time.Minute
	gitListMax      = 128 << 20 // the most ls-tree output read
)

// gitExitError is a git call that ended with a status. It carries the code
// only, never git's output, which can hold a remote address with a secret.
type gitExitError struct{ Code int }

func (e *gitExitError) Error() string { return fmt.Sprintf("git exited with status %d", e.Code) }

// openRepo gets the repo that the folder dir is in ready for git calls that name
// refs besides HEAD. The caller closes it.
func openRepo(ctx context.Context, dir string, refs ...string) (*localgit.Repo, error) {
	bin, err := exec.LookPath("git")
	if err != nil {
		return nil, errors.New("git is not installed")
	}
	return localgit.Open(ctx, bin, dir, refs...)
}

// capped keeps at most left bytes and reports when it dropped any. It calls stop
// then, if there is one.
type capped struct {
	buf     bytes.Buffer
	left    int
	dropped bool
	stop    func()
}

func (c *capped) Write(p []byte) (int, error) {
	n := len(p)
	if n > c.left {
		n, c.dropped = c.left, true
		if c.stop != nil {
			c.stop()
		}
	}
	c.buf.Write(p[:n])
	c.left -= n
	return len(p), nil
}

// gitOutput runs git and returns its standard output. The error never holds
// git's output.
func gitOutput(ctx context.Context, repo *localgit.Repo, timeout time.Duration, limit int, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := repo.Command(ctx, args...)
	out := &capped{left: limit, stop: cancel}
	errBuf := &capped{left: 4 << 10}
	cmd.Stdout, cmd.Stderr = out, errBuf
	err := cmd.Run()
	if out.dropped {
		return nil, errors.New("git gave more output than this tool reads")
	}
	if err != nil {
		if ctx.Err() != nil {
			return nil, errors.New("git timed out")
		}
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return nil, &gitExitError{Code: ee.ExitCode()}
		}
		return nil, errors.New("git could not run")
	}
	return out.buf.Bytes(), nil
}

// ResolveBase turns a REF into the commit it names in the repo that the folder
// dir is in. A REF that is empty, starts with a dash or holds a space or control
// character is refused before git runs, so it can never be read as an option. So
// is one with @{, which stands for a setting or a log of the repo that git does
// not get to see. A REF that names nothing gives ErrBaseMissing.
func ResolveBase(ctx context.Context, dir, ref string) (string, error) {
	switch {
	case ref == "":
		return "", errors.New("the base REF is empty")
	case strings.HasPrefix(ref, "-"):
		return "", errors.New("the base REF must not start with a dash")
	case strings.Contains(ref, "@{"):
		return "", errors.New("the base REF must be a branch, a tag or a commit, without @{...}")
	}
	for _, r := range ref {
		if r <= ' ' || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
			return "", errors.New("the base REF must not hold a space or control character")
		}
	}
	repo, err := openRepo(ctx, dir, ref)
	if err != nil {
		return "", fmt.Errorf("the base REF could not be read: %w", err)
	}
	defer repo.Close()
	out, err := gitOutput(ctx, repo, gitQuickTimeout, 4<<10,
		"rev-parse", "--verify", "--quiet", "--end-of-options", ref+"^{commit}")
	if err != nil {
		var ee *gitExitError
		if errors.As(err, &ee) && ee.Code == 1 {
			return "", ErrBaseMissing
		}
		return "", fmt.Errorf("the base REF could not be read: %w", err)
	}
	id := strings.TrimSpace(string(out))
	if !isHex(id) || (len(id) != 40 && len(id) != 64) {
		return "", errors.New("the base REF did not resolve to a commit")
	}
	return id, nil
}

func isHex(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f') {
			return false
		}
	}
	return true
}

// treeFile is one file of a commit's tree.
type treeFile struct{ id, path string }

// safeTreePath reports whether a tree path may be written under the folder:
// it must stay inside it on any OS, with a backslash read as a separator as
// Windows reads it, and it must not enter a .git folder.
func safeTreePath(p string) bool {
	if p == "" || strings.ContainsRune(p, 0) {
		return false
	}
	if !filepath.IsLocal(filepath.FromSlash(p)) {
		return false
	}
	for _, part := range strings.FieldsFunc(p, func(r rune) bool { return r == '/' || r == '\\' }) {
		l := strings.ToLower(part)
		if l == ".." || l == ".git" || l == "git~1" {
			return false
		}
		if runtime.GOOS == "windows" && windowsUnsafe(part) {
			return false
		}
	}
	return true
}

// windowsUnsafe reports a name Windows would not store as a plain file: a
// device name with or without an extension, a stream (a colon), or a name
// that ends in a dot or a space.
func windowsUnsafe(name string) bool {
	if strings.ContainsAny(name, ":<>\"|?*") || strings.HasSuffix(name, ".") || strings.HasSuffix(name, " ") {
		return true
	}
	stem, _, _ := strings.Cut(name, ".")
	switch s := strings.ToUpper(strings.TrimRight(stem, " ")); s {
	case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$":
		return true
	default:
		return len(s) == 4 && (strings.HasPrefix(s, "COM") || strings.HasPrefix(s, "LPT")) && s[3] >= '0' && s[3] <= '9'
	}
}

// listTree reads the regular files of a commit under the folder repo was opened
// with, with their sizes. Links and submodules are not listed, nor a path that
// cannot be written safely, nor a file in a folder the code scan never enters,
// nor a file larger than maxFile. Only what would be written is counted against
// maxFiles and maxTotal; past either, it gives errTreeTooLarge.
func listTree(ctx context.Context, repo *localgit.Repo, commit string, maxFiles int, maxFile, maxTotal int64) ([]treeFile, error) {
	args, under := []string{"ls-tree", "-r", "-z", "-l", commit}, ""
	if repo.Prefix != "" {
		under = repo.Prefix + "/"
		args = append(args, "--", under)
	}
	out, err := gitOutput(ctx, repo, gitTreeTimeout, gitListMax, args...)
	if err != nil {
		return nil, fmt.Errorf("the base tree could not be listed: %w", err)
	}
	var files []treeFile
	var total int64
	for _, rec := range bytes.Split(out, []byte{0}) {
		if len(rec) == 0 {
			continue
		}
		meta, full, ok := bytes.Cut(rec, []byte{'\t'})
		path, inside := bytes.CutPrefix(full, []byte(under))
		if !ok || !inside {
			return nil, errors.New("the base tree listing is not in the form this tool reads")
		}
		fields := strings.Fields(string(meta))
		if len(fields) != 4 {
			return nil, errors.New("the base tree listing is not in the form this tool reads")
		}
		mode, typ, id := fields[0], fields[1], fields[2]
		if typ != "blob" || (mode != "100644" && mode != "100755") {
			continue // links, submodules
		}
		size, err := strconv.ParseInt(fields[3], 10, 64)
		if err != nil || size < 0 {
			return nil, errors.New("the base tree listing is not in the form this tool reads")
		}
		if !isHex(id) || !safeTreePath(string(path)) || inSkippedDir(string(path)) || size > maxFile {
			continue
		}
		if len(files) >= maxFiles {
			return nil, errTreeTooLarge
		}
		total += size
		if total > maxTotal {
			return nil, errTreeTooLarge
		}
		files = append(files, treeFile{id: id, path: string(path)})
	}
	return files, nil
}

// ReadTree writes the regular files of commit into dst, which must exist and
// be empty. When dir is a folder inside a work tree, only that folder's files
// are written, with paths relative to it, as the scan of head sees them. It
// reads the object database only: the work tree and the index of the repo
// are not touched. Links, submodules and paths that could leave dst are
// not written, nor files in folders the code scan never enters, nor files over
// its size limit. It gives errTreeTooLarge past the finder's file or byte caps. The caller
// makes dst and removes it.
func ReadTree(ctx context.Context, dir, commit, dst string) error {
	limits := code.DefaultLimits()
	return readTree(ctx, dir, commit, dst, limits.MaxEntries, limits.MaxFileBytes, limits.MaxTotalBytes)
}

// readTree is ReadTree with the caps as arguments, so a test can use small ones.
func readTree(ctx context.Context, dir, commit, dst string, maxFiles int, maxFile, maxTotal int64) error {
	if !isHex(commit) {
		return errors.New("the base commit is not an object id")
	}
	repo, err := openRepo(ctx, dir)
	if err != nil {
		return fmt.Errorf("the base tree could not be listed: %w", err)
	}
	defer repo.Close()
	files, err := listTree(ctx, repo, commit, maxFiles, maxFile, maxTotal)
	if err != nil {
		return err
	}
	if len(files) == 0 {
		return nil
	}

	ctx, cancel := context.WithTimeout(ctx, gitTreeTimeout)
	defer cancel()
	cmd := repo.Command(ctx, "cat-file", "--batch")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return errors.New("git could not run")
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return errors.New("git could not run")
	}
	if err := cmd.Start(); err != nil {
		return errors.New("git could not run")
	}
	go func() {
		w := bufio.NewWriter(stdin)
		for _, f := range files {
			w.WriteString(f.id + "\n")
		}
		w.Flush()
		stdin.Close()
	}()
	werr := writeBlobs(bufio.NewReader(stdout), files, dst, maxTotal)
	if werr != nil {
		cancel()
	}
	waitErr := cmd.Wait()
	switch {
	case werr != nil:
		return werr
	case ctx.Err() != nil:
		return errors.New("git timed out")
	case waitErr != nil:
		return errors.New("git could not read the base tree")
	}
	return nil
}

// writeBlobs reads one "<id> blob <size>" answer and its content for each file
// and writes them under dst.
func writeBlobs(r *bufio.Reader, files []treeFile, dst string, maxTotal int64) error {
	var total int64
	for _, f := range files {
		line, err := r.ReadString('\n')
		if err != nil {
			return errors.New("git ended before the whole base tree was read")
		}
		fields := strings.Fields(line)
		if len(fields) == 2 && fields[1] == "missing" {
			return errors.New("the base tree is not whole in this clone (an object is missing); the tool never fetches")
		}
		if len(fields) != 3 || fields[1] != "blob" {
			return errors.New("git answered in a form this tool does not read")
		}
		size, err := strconv.ParseInt(fields[2], 10, 64)
		if err != nil || size < 0 {
			return errors.New("git answered in a form this tool does not read")
		}
		total += size
		if total > maxTotal {
			return errTreeTooLarge
		}
		if err := writeOne(r, filepath.Join(dst, filepath.FromSlash(f.path)), size); err != nil {
			return err
		}
		if b, err := r.ReadByte(); err != nil || b != '\n' {
			return errors.New("git answered in a form this tool does not read")
		}
	}
	return nil
}

// writeOne copies size bytes from r into a new file. The file must not exist,
// so an existing link is never followed, and it is private to this user.
func writeOne(r io.Reader, path string, size int64) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return errors.New("the base tree could not be written")
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return errors.New("the base tree could not be written (two paths may differ only by case)")
	}
	_, cerr := io.CopyN(f, r, size)
	if err := f.Close(); cerr == nil {
		cerr = err
	}
	if cerr != nil {
		return errors.New("the base tree could not be written")
	}
	return nil
}
