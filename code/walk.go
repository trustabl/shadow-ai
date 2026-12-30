package code

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/trustabl/shadow-ai/schema"
)

// Limits bound what the finder reads in one repo.
type Limits struct {
	MaxDepth       int
	MaxEntries     int
	MaxFileBytes   int64
	MaxSourceBytes int64
	MaxTotalBytes  int64
	Deadline       time.Duration
}

// DefaultLimits returns the finder's standard limits.
func DefaultLimits() Limits {
	return Limits{
		MaxDepth:       32,
		MaxEntries:     200000,
		MaxFileBytes:   1 << 20,
		MaxSourceBytes: 256 << 10,
		MaxTotalBytes:  256 << 20,
		Deadline:       2 * time.Minute,
	}
}

// skipDirs are folders the walker never enters.
var skipDirs = map[string]bool{
	".git": true, "node_modules": true, ".venv": true, "venv": true,
	"__pycache__": true, "site-packages": true, ".tox": true, ".nox": true,
	"bower_components": true, "vendor": true, ".terraform": true,
	".next": true, ".nuxt": true, "dist": true, "build": true, "target": true,
	".gradle": true, ".idea": true, ".mypy_cache": true, ".pytest_cache": true,
	".cache": true,
	// This tool's own report folder (report.DefaultDir), kept inside the repo
	// when a run's report goes to the default place. Its last report names
	// images and ARNs that other sources saw, not ones the repo deploys.
	"trustabl-discover-report": true,
}

// byteOrderMark can start a text file that an editor on Windows wrote. It is not
// part of the text.
var byteOrderMark = []byte("\xef\xbb\xbf")

// walkStats counts what a walk saw.
type walkStats struct {
	Files       int
	SkippedDirs int
}

// repoFS reads one repo under the finder's limits and never follows links.
type repoFS struct {
	root     string
	limits   Limits
	deadline time.Time
	bytes    int64
	g        gaps
}

func newRepoFS(root string, lim Limits, g gaps) *repoFS {
	r := &repoFS{root: root, limits: lim, g: g}
	if lim.Deadline > 0 {
		r.deadline = time.Now().Add(lim.Deadline)
	}
	return r
}

// pastDeadline reports whether the time limit has run out, recording the gap.
func (r *repoFS) pastDeadline() bool {
	if !r.deadline.IsZero() && time.Now().After(r.deadline) {
		r.g.add(schema.GapScanDeadline)
		return true
	}
	return false
}

// walk visits every regular file in lexical order with its slash path.
func (r *repoFS) walk(ctx context.Context, visit func(rel string, size int64)) (walkStats, error) {
	var st walkStats
	entries := 0
	err := filepath.WalkDir(r.root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if d == nil {
				return err
			}
			if errors.Is(err, fs.ErrPermission) {
				r.g.add(schema.GapReadDenied("repo"))
			}
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if cerr := ctx.Err(); cerr != nil {
			return cerr
		}
		relOS, rerr := filepath.Rel(r.root, p)
		if rerr != nil {
			return nil
		}
		if relOS == "." {
			return nil
		}
		if r.pastDeadline() {
			return fs.SkipAll
		}
		entries++
		if r.limits.MaxEntries > 0 && entries > r.limits.MaxEntries {
			r.g.add(schema.GapSkippedCap)
			return fs.SkipAll
		}
		rel := filepath.ToSlash(relOS)
		if d.IsDir() {
			if skipDirs[d.Name()] {
				st.SkippedDirs++
				return fs.SkipDir
			}
			if r.limits.MaxDepth > 0 && strings.Count(rel, "/")+1 > r.limits.MaxDepth {
				r.g.add(schema.GapSkippedCap)
				return fs.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			r.g.add(schema.GapSkippedSpecialFile)
			return nil
		}
		var size int64
		if info, ierr := d.Info(); ierr == nil {
			size = info.Size()
		}
		st.Files++
		visit(rel, size)
		return nil
	})
	return st, err
}

// read returns a regular file of at most max bytes, or false with a gap.
func (r *repoFS) read(rel string, max int64) ([]byte, bool) {
	if r.pastDeadline() {
		return nil, false
	}
	if filepath.IsAbs(rel) || rel == ".." || strings.HasPrefix(rel, "../") {
		r.g.add(schema.GapSkippedSpecialFile)
		return nil, false
	}
	full := filepath.Join(r.root, filepath.FromSlash(rel))
	info, err := os.Lstat(full)
	if err != nil {
		if errors.Is(err, fs.ErrPermission) {
			r.g.add(schema.GapReadDenied("repo"))
		}
		return nil, false
	}
	if !info.Mode().IsRegular() {
		r.g.add(schema.GapSkippedSpecialFile)
		return nil, false
	}
	if info.Size() > max || (r.limits.MaxTotalBytes > 0 && r.bytes+info.Size() > r.limits.MaxTotalBytes) {
		r.g.add(schema.GapSkippedCap)
		return nil, false
	}
	f, err := os.Open(full)
	if err != nil {
		if errors.Is(err, fs.ErrPermission) {
			r.g.add(schema.GapReadDenied("repo"))
		}
		return nil, false
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, max+1))
	if err != nil {
		return nil, false
	}
	if int64(len(data)) > max || (r.limits.MaxTotalBytes > 0 && r.bytes+int64(len(data)) > r.limits.MaxTotalBytes) {
		r.g.add(schema.GapSkippedCap)
		return nil, false
	}
	r.bytes += int64(len(data))
	return bytes.TrimPrefix(data, byteOrderMark), true
}

// readHead returns the first max bytes of a regular file. Unlike read it never
// refuses a file for its size; the bytes returned count against the total.
func (r *repoFS) readHead(rel string, max int64) ([]byte, bool) {
	if r.pastDeadline() {
		return nil, false
	}
	if filepath.IsAbs(rel) || rel == ".." || strings.HasPrefix(rel, "../") {
		r.g.add(schema.GapSkippedSpecialFile)
		return nil, false
	}
	full := filepath.Join(r.root, filepath.FromSlash(rel))
	info, err := os.Lstat(full)
	if err != nil {
		if errors.Is(err, fs.ErrPermission) {
			r.g.add(schema.GapReadDenied("repo"))
		}
		return nil, false
	}
	if !info.Mode().IsRegular() {
		r.g.add(schema.GapSkippedSpecialFile)
		return nil, false
	}
	want := info.Size()
	if want > max {
		want = max
	}
	if r.limits.MaxTotalBytes > 0 && r.bytes+want > r.limits.MaxTotalBytes {
		r.g.add(schema.GapSkippedCap)
		return nil, false
	}
	f, err := os.Open(full)
	if err != nil {
		if errors.Is(err, fs.ErrPermission) {
			r.g.add(schema.GapReadDenied("repo"))
		}
		return nil, false
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, max))
	if err != nil {
		return nil, false
	}
	if r.limits.MaxTotalBytes > 0 && r.bytes+int64(len(data)) > r.limits.MaxTotalBytes {
		r.g.add(schema.GapSkippedCap)
		return nil, false
	}
	r.bytes += int64(len(data))
	return bytes.TrimPrefix(data, byteOrderMark), true
}
