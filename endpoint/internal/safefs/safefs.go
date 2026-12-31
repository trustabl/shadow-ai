// Package safefs reads files for a scanner that may run as root or SYSTEM.
//
// A scan of a machine reads folders that ordinary users can write. A user
// can leave a link, a named pipe or a cloud placeholder where the scanner
// expects a settings file, so every read here refuses links below a home,
// skips special files and placeholders, and stops at size, entry, depth and
// time limits. Each refusal is counted under a gap code, never raised as a
// failure, so a scan finishes and reports what it could not cover.
//
// Paths given to a Reader are machine paths ("/etc/x" or "C:/Users/x"). A
// Reader maps them under a root folder, so the same code runs against a
// fixture tree on any OS.
package safefs

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/trustabl/shadow-ai/schema"
)

// GapLink counts a link that was not followed.
const GapLink = "skipped_link"

// Limits bounds what a Reader will do.
type Limits struct {
	MaxFileBytes    int64         // whole-file reads, default 16 MiB
	MaxAccountBytes int64         // bytes read per account, default 256 MiB
	MaxEntries      int           // directory entries per account, default 200000
	MaxDepth        int           // path segments below the home (or the root), default 16
	FileTimeout     time.Duration // per file, default 2 s
}

// DefaultLimits returns the limits a scan runs with.
func DefaultLimits() Limits {
	return Limits{
		MaxFileBytes:    16 << 20,
		MaxAccountBytes: 256 << 20,
		MaxEntries:      200_000,
		MaxDepth:        16,
		FileTimeout:     2 * time.Second,
	}
}

// Sentinel errors, compared with errors.Is.
var (
	ErrNotExist = errors.New("safefs: does not exist")
	ErrSkipped  = errors.New("safefs: skipped")
	ErrDenied   = errors.New("safefs: access denied")
	ErrDeadline = errors.New("safefs: scan deadline passed")
)

// Internal reasons an open was refused; mapped to gaps by fail.
var (
	errLink        = errors.New("link")
	errSpecial     = errors.New("special file")
	errPlaceholder = errors.New("placeholder")
	errTimeout     = errors.New("read timeout")
)

// The OS calls that can block sit behind these variables, so a test can swap
// in one that blocks on a chosen path. Read them before run starts its
// goroutine: a call left running after a timeout must never read a variable
// that a test is putting back.
var (
	lstat        = os.Lstat
	openFileHook = openFile
	openDirHook  = openDir
)

// lstatCall reads lstat now and returns the call for run to make.
func lstatCall(p string) func() (os.FileInfo, error) {
	f := lstat
	return func() (os.FileInfo, error) { return f(p) }
}

// Entry describes one directory entry. A link is never followed.
type Entry struct {
	Name    string
	Dir     bool
	Regular bool
	Link    bool
}

// Reader reads files under a root folder with the limits above.
type Reader struct {
	root     string
	lim      Limits
	deadline time.Time
	now      func() time.Time

	mu      sync.Mutex
	gaps    map[string]int
	expired bool
	home    mpath
	hasHome bool
	budgets map[string]*budget
	cur     *budget
}

// budget is what one account has spent: bytes read and directory entries
// listed. It carries over when the scan returns to the same account.
type budget struct {
	used     int64
	nentries int
	stuck    bool // a call inside this account's home timed out
}

// New returns a Reader. root "" reads the real file system; otherwise
// machine paths are mapped under root. A zero deadline never expires; a nil
// now uses time.Now. Zero limit fields take their defaults.
func New(root string, lim Limits, deadline time.Time, now func() time.Time) *Reader {
	d := DefaultLimits()
	if lim.MaxFileBytes <= 0 {
		lim.MaxFileBytes = d.MaxFileBytes
	}
	if lim.MaxAccountBytes <= 0 {
		lim.MaxAccountBytes = d.MaxAccountBytes
	}
	if lim.MaxEntries <= 0 {
		lim.MaxEntries = d.MaxEntries
	}
	if lim.MaxDepth <= 0 {
		lim.MaxDepth = d.MaxDepth
	}
	if lim.FileTimeout <= 0 {
		lim.FileTimeout = d.FileTimeout
	}
	if now == nil {
		now = time.Now
	}
	first := &budget{}
	return &Reader{root: root, lim: lim, deadline: deadline, now: now, gaps: map[string]int{},
		budgets: map[string]*budget{"\x00": first}, cur: first}
}

// Account switches to one account's byte and entry budget. home is the
// account's home as a machine path, or "" for machine-wide reads. The budget
// carries over: coming back to an account resumes what it has spent. The
// home folder itself may be a link; everything below it may not.
func (r *Reader) Account(name, home string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	key := name + "\x00" + home
	b, ok := r.budgets[key]
	if !ok {
		b = &budget{}
		r.budgets[key] = b
	}
	r.cur = b
	r.hasHome = false
	r.home = mpath{}
	if home != "" {
		if m, ok := parse(home); ok {
			r.home, r.hasHome = m, true
		}
	}
}

// Real returns the OS path of a machine path.
func (r *Reader) Real(p string) string {
	m, ok := parse(p)
	if !ok {
		return p
	}
	return realPath(r.root, m)
}

// Count adds n to a gap code.
func (r *Reader) Count(code string, n int) {
	if n <= 0 {
		return
	}
	r.mu.Lock()
	r.gaps[code] += n
	r.mu.Unlock()
}

// Gaps returns a copy of the gap counts.
func (r *Reader) Gaps() map[string]int {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make(map[string]int, len(r.gaps))
	for k, v := range r.gaps {
		out[k] = v
	}
	return out
}

// Expired reports whether the scan deadline has passed. The first time it
// has, scan_deadline is counted once.
func (r *Reader) Expired() bool {
	if r.deadline.IsZero() || !r.now().After(r.deadline) {
		return false
	}
	r.expire()
	return true
}

// expire counts scan_deadline, once.
func (r *Reader) expire() {
	r.mu.Lock()
	if !r.expired {
		r.expired = true
		r.gaps[schema.GapScanDeadline]++
	}
	r.mu.Unlock()
}

func (r *Reader) skipCap() error {
	r.Count(schema.GapSkippedCap, 1)
	return ErrSkipped
}

// fail maps an internal or OS error to a gap and a sentinel error.
func (r *Reader) fail(err error, class string) error {
	switch {
	case errors.Is(err, errLink):
		r.Count(GapLink, 1)
		return ErrSkipped
	case errors.Is(err, errSpecial):
		r.Count(schema.GapSkippedSpecialFile, 1)
		return ErrSkipped
	case errors.Is(err, errPlaceholder):
		r.Count(schema.GapSkippedPlaceholder, 1)
		return ErrSkipped
	case errors.Is(err, errTimeout):
		return r.skipCap()
	case errors.Is(err, ErrNotExist), errors.Is(err, fs.ErrNotExist), errors.Is(err, syscall.ENOTDIR):
		return ErrNotExist
	case errors.Is(err, ErrDenied), errors.Is(err, fs.ErrPermission), isSharing(err):
		r.Count(schema.GapReadDenied(class), 1)
		if keptByMacOS(err) {
			r.Count(schema.GapNoFullDiskAccess, 1)
		}
		return ErrDenied
	}
	return err
}

// keptByMacOS reports whether err is what macOS answers for a folder that only
// a program with Full Disk Access may read: "operation not permitted", where the
// rights of a file or folder give "permission denied".
func keptByMacOS(err error) bool {
	return runtime.GOOS == "darwin" && errors.Is(err, syscall.EPERM)
}

// prepare checks the deadline and depth, then walks the components below
// the account's home (all but the last) and refuses a link or placeholder.
// It returns the OS path of p.
func (r *Reader) prepare(p, class string) (string, mpath, error) {
	if r.Expired() {
		return "", mpath{}, ErrDeadline
	}
	m, ok := parse(p)
	if !ok {
		return "", mpath{}, ErrNotExist
	}
	r.mu.Lock()
	home, hasHome := r.home, r.hasHome
	stuck := r.cur.stuck
	r.mu.Unlock()
	if stuck && hasHome && m.hasPrefix(home) {
		return "", mpath{}, ErrSkipped
	}
	depth, first := len(m.segs), len(m.segs) // first: first component to check
	if hasHome && m.hasPrefix(home) {
		depth = len(m.segs) - len(home.segs)
		first = len(home.segs) + 1
	}
	if depth > r.lim.MaxDepth {
		return "", mpath{}, r.skipCap()
	}
	for k := first; k < len(m.segs); k++ {
		rp := realPath(r.root, m.prefix(k))
		fi, err := run(r, m, lstatCall(rp), nil)
		if err != nil {
			return "", mpath{}, r.fail(err, class)
		}
		link, ph := lstatKind(fi)
		if ph {
			return "", mpath{}, r.fail(errPlaceholder, class)
		}
		if link {
			return "", mpath{}, r.fail(errLink, class)
		}
	}
	return realPath(r.root, m), m, nil
}

// ReadFile reads a whole file, refusing one over MaxFileBytes.
func (r *Reader) ReadFile(p, class string) ([]byte, error) {
	return r.read(p, class, -1)
}

// ReadHead reads at most the first n bytes of a file of any size.
func (r *Reader) ReadHead(p, class string, n int64) ([]byte, error) {
	if n < 0 {
		n = 0
	}
	return r.read(p, class, n)
}

// open opens a regular file under the rules of prepare. remaining is what the
// account may still read, which is more than zero.
func (r *Reader) open(p, class string) (op opened, m mpath, remaining int64, err error) {
	real, m, err := r.prepare(p, class)
	if err != nil {
		return opened{}, m, 0, err
	}
	r.mu.Lock()
	remaining = r.lim.MaxAccountBytes - r.cur.used
	r.mu.Unlock()
	if remaining <= 0 {
		return opened{}, m, 0, r.skipCap()
	}
	hook := openFileHook
	op, err = run(r, m, func() (opened, error) {
		f, size, err := hook(real)
		return opened{f, size}, err
	}, func(o opened) {
		if o.f != nil {
			o.f.Close()
		}
	})
	if err != nil {
		return opened{}, m, 0, r.fail(err, class)
	}
	return op, m, remaining, nil
}

func (r *Reader) read(p, class string, head int64) ([]byte, error) {
	op, m, remaining, err := r.open(p, class)
	if err != nil {
		return nil, err
	}
	f, size := op.f, op.size
	var limit int64
	if head < 0 {
		if size > r.lim.MaxFileBytes || size > remaining {
			f.Close()
			return nil, r.skipCap()
		}
		// One byte past the cap catches a file that grew after the stat.
		limit = min(r.lim.MaxFileBytes, remaining) + 1
	} else {
		limit = min(head, remaining)
	}
	d, byDeadline, err := r.callBudget()
	if err != nil {
		f.Close()
		return nil, err
	}
	data, err := readWithTimeout(f, limit, d)
	if err != nil {
		return nil, r.readFailed(err, byDeadline, m, class)
	}
	if head < 0 && int64(len(data)) >= limit {
		return nil, r.skipCap()
	}
	r.spend(int64(len(data)))
	return data, nil
}

// readFailed maps a failed read to a gap and a sentinel error. A read that ran
// out of time is the scan's fault when the deadline cut it short, and the
// path's own otherwise.
func (r *Reader) readFailed(err error, byDeadline bool, m mpath, class string) error {
	if errors.Is(err, errTimeout) {
		if byDeadline {
			r.expire()
			return ErrDeadline
		}
		r.markStuck(m)
	}
	return r.fail(err, class)
}

// spend takes n bytes from the current account's budget.
func (r *Reader) spend(n int64) {
	r.mu.Lock()
	r.cur.used += n
	r.mu.Unlock()
}

// readWithTimeout reads up to limit bytes from rc and closes it. Past d it
// closes rc, to free a blocked read, and returns errTimeout.
func readWithTimeout(rc io.ReadCloser, limit int64, d time.Duration) ([]byte, error) {
	return closeAfter(rc, d, func() ([]byte, error) {
		return io.ReadAll(io.LimitReader(rc, limit))
	})
}

// closeAfter runs read, which reads from c, and closes c. Past d it closes c,
// to free a blocked read, and returns errTimeout; read is left to end alone.
func closeAfter(c io.Closer, d time.Duration, read func() ([]byte, error)) ([]byte, error) {
	type result struct {
		b   []byte
		err error
	}
	ch := make(chan result, 1)
	go func() {
		b, err := read()
		ch <- result{b, err}
	}()
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case res := <-ch:
		c.Close()
		return res.b, res.err
	case <-t.C:
		c.Close()
		return nil, errTimeout
	}
}

type opened struct {
	f    *os.File
	size int64
}

// callBudget is how long one blocking call may take: FileTimeout, or the
// time left before the scan deadline when that is less (byDeadline). With no
// time left it returns ErrDeadline, as Expired does.
func (r *Reader) callBudget() (d time.Duration, byDeadline bool, err error) {
	d = r.lim.FileTimeout
	if r.deadline.IsZero() {
		return d, false, nil
	}
	left := r.deadline.Sub(r.now())
	if left <= 0 {
		r.expire()
		return 0, true, ErrDeadline
	}
	if left < d {
		return left, true, nil
	}
	return d, false, nil
}

// markStuck records that a call inside the current account's home timed out.
// Every later call inside that home is then skipped without an OS call.
// Machine-wide paths are never marked.
func (r *Reader) markStuck(m mpath) {
	r.mu.Lock()
	if r.hasHome && m.hasPrefix(r.home) {
		r.cur.stuck = true
	}
	r.mu.Unlock()
}

// run calls an OS function that may block forever, bounded by callBudget.
// On a timeout the call is left running; release frees what it returns later
// (an open file, for one). The timeout returns errTimeout, and marks the
// account stuck when m lies inside its home.
func run[T any](r *Reader, m mpath, call func() (T, error), release func(T)) (T, error) {
	var zero T
	d, byDeadline, err := r.callBudget()
	if err != nil {
		return zero, err
	}
	type result struct {
		v   T
		err error
	}
	var (
		mu     sync.Mutex
		gaveUp bool
	)
	ch := make(chan result, 1)
	go func() {
		v, err := call()
		mu.Lock()
		defer mu.Unlock()
		if gaveUp {
			if err == nil && release != nil {
				release(v)
			}
			return
		}
		ch <- result{v, err}
	}()
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case res := <-ch:
		return res.v, res.err
	case <-t.C:
	}
	mu.Lock()
	gaveUp = true
	mu.Unlock()
	select {
	case res := <-ch: // finished just as the timer fired
		return res.v, res.err
	default:
	}
	if byDeadline {
		// The scan ran out of time, which is not this path's fault.
		r.expire()
		return zero, ErrDeadline
	}
	r.markStuck(m)
	return zero, errTimeout
}

// Resolve follows every link in p and returns the machine path it ends at.
// It is only for fixed system folders (such as /home, which some systems
// make a link to another folder), never for a path a user can write: it
// follows links on purpose. With a non-empty root, a target outside the
// root is refused.
func (r *Reader) Resolve(p string) (string, error) {
	m, ok := parse(p)
	if !ok {
		return "", ErrNotExist
	}
	real := realPath(r.root, m)
	got, err := run(r, m, func() (string, error) {
		res, err := filepath.EvalSymlinks(real)
		if err != nil {
			return "", err
		}
		if r.root == "" {
			return filepath.ToSlash(res), nil
		}
		base, err := filepath.EvalSymlinks(r.root)
		if err != nil {
			return "", err
		}
		rel, err := filepath.Rel(base, res)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return "", ErrDenied
		}
		rel = filepath.ToSlash(rel)
		if rel == "." {
			rel = ""
		}
		if m.drive != "" {
			first, rest, _ := strings.Cut(rel, "/")
			if len(first) != 1 {
				return "", ErrDenied
			}
			return strings.ToUpper(first) + ":/" + rest, nil
		}
		return "/" + rel, nil
	}, nil)
	if err != nil {
		return "", r.fail(err, "home")
	}
	return got, nil
}

// ReadDir lists a directory, sorted by name. It refuses a link.
func (r *Reader) ReadDir(p, class string) ([]Entry, error) {
	real, m, err := r.prepare(p, class)
	if err != nil {
		return nil, err
	}
	fi, err := run(r, m, lstatCall(real), nil)
	if err != nil {
		return nil, r.fail(err, class)
	}
	link, ph := lstatKind(fi)
	if ph {
		return nil, r.fail(errPlaceholder, class)
	}
	if link {
		return nil, r.fail(errLink, class)
	}
	if !fi.IsDir() {
		return nil, ErrNotExist
	}
	r.mu.Lock()
	remaining := r.lim.MaxEntries - r.cur.nentries
	r.mu.Unlock()
	type listing struct {
		out    []Entry
		capped bool
	}
	hook := openDirHook
	ls, err := run(r, m, func() (listing, error) {
		f, err := hook(real)
		if err != nil {
			return listing{}, err
		}
		defer f.Close()
		var out []Entry
		for {
			des, err := f.ReadDir(512)
			for _, de := range des {
				mode := de.Type()
				e := Entry{Name: de.Name(), Dir: de.IsDir(), Link: entryIsLink(mode)}
				e.Regular = !e.Dir && !e.Link && mode.IsRegular()
				out = append(out, e)
			}
			if len(out) > remaining {
				return listing{capped: true}, nil
			}
			if err == io.EOF {
				return listing{out: out}, nil
			}
			if err != nil {
				return listing{}, err
			}
		}
	}, nil)
	if err != nil {
		return nil, r.fail(err, class)
	}
	if ls.capped {
		r.mu.Lock()
		r.cur.nentries = r.lim.MaxEntries
		r.mu.Unlock()
		return nil, r.skipCap()
	}
	out := ls.out
	r.mu.Lock()
	r.cur.nentries += len(out)
	r.mu.Unlock()
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// Stat describes a path without following a link.
func (r *Reader) Stat(p string) (Entry, error) {
	real, m, err := r.prepare(p, "stat")
	if err != nil {
		return Entry{}, err
	}
	fi, err := run(r, m, lstatCall(real), nil)
	if err != nil {
		return Entry{}, r.fail(err, "stat")
	}
	link, ph := lstatKind(fi)
	name := "/"
	if n := len(m.segs); n > 0 {
		name = m.segs[n-1]
	}
	e := Entry{Name: name, Dir: fi.IsDir() && !link, Link: link && !ph}
	e.Regular = fi.Mode().IsRegular() && !e.Link
	return e, nil
}

// Glob expands "*" inside path segments and returns sorted machine paths of
// regular files and directories. A "*" never matches a name that starts with
// a dot. Links, special files and unreadable folders are counted, not
// returned.
func (r *Reader) Glob(pattern, class string) []string {
	mp, ok := parse(pattern)
	if !ok {
		return nil
	}
	cur := []mpath{{drive: mp.drive}}
	for i, seg := range mp.segs {
		last := i == len(mp.segs)-1
		var next []mpath
		for _, base := range cur {
			if !strings.Contains(seg, "*") {
				cand := base.join(seg)
				e, err := r.Stat(cand.String())
				if err != nil {
					if errors.Is(err, ErrDeadline) {
						return nil
					}
					continue
				}
				if r.usable(e, last) {
					next = append(next, cand)
				}
				continue
			}
			ents, err := r.ReadDir(base.String(), class)
			if err != nil {
				if errors.Is(err, ErrDeadline) {
					return nil
				}
				continue
			}
			for _, e := range ents {
				if strings.HasPrefix(e.Name, ".") && !strings.HasPrefix(seg, ".") {
					continue
				}
				if matchStar(seg, e.Name) && r.usable(e, last) {
					next = append(next, base.join(e.Name))
				}
			}
		}
		cur = next
	}
	out := make([]string, 0, len(cur))
	for _, m := range cur {
		out = append(out, m.String())
	}
	sort.Strings(out)
	return out
}

func (r *Reader) usable(e Entry, last bool) bool {
	switch {
	case e.Link:
		r.Count(GapLink, 1)
		return false
	case e.Dir:
		return true
	case e.Regular:
		return last
	default:
		if last {
			r.Count(schema.GapSkippedSpecialFile, 1)
		}
		return false
	}
}
