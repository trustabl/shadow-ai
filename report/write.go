package report

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/trustabl/shadow-ai/internal/owneronly"
	"github.com/trustabl/shadow-ai/schema"
)

// Format names one kind of report file this build can write.
type Format string

// The report formats this build writes.
const (
	// FormatJSON is the canonical JSON report.
	FormatJSON Format = "json"
	// FormatSARIF is the SARIF 2.1.0 file.
	FormatSARIF Format = "sarif"
	// FormatHTML is the Agent Exposure Report, one self-contained page.
	FormatHTML Format = "html"
)

// The default report folder and the file name of each format.
const (
	// DefaultDir is the report folder used when none is given.
	DefaultDir = "trustabl-discover-report"
	// FileJSON is the name of the JSON report file.
	FileJSON = "report.json"
	// FileSARIF is the name of the SARIF report file.
	FileSARIF = "report.sarif"
	// FileHTML is the name of the HTML report file.
	FileHTML = "report.html"
)

// DefaultFormats returns the formats written when none are asked for.
func DefaultFormats() []Format {
	return []Format{FormatJSON, FormatSARIF, FormatHTML}
}

// ParseFormats reads a comma separated list of formats. Blanks around a name
// are ignored and repeats are dropped. The result is in the order of
// DefaultFormats, whatever the order asked, so the files always come out in
// the same order.
func ParseFormats(list string) ([]Format, error) {
	seen := map[Format]bool{}
	for _, word := range strings.Split(list, ",") {
		word = strings.TrimSpace(word)
		f := Format(word)
		if !slices.Contains(DefaultFormats(), f) {
			return nil, fmt.Errorf("report: unknown format %q, use json, sarif and html", word)
		}
		seen[f] = true
	}
	var out []Format
	for _, f := range DefaultFormats() {
		if seen[f] {
			out = append(out, f)
		}
	}
	return out, nil
}

// Options says where and how Write puts the report files.
type Options struct {
	// Dir is the report folder. It is made when it does not exist.
	Dir string
	// Formats lists the files to write. Empty means DefaultFormats.
	Formats []Format
	// Schema is the JSON version to write, 1 or 2. Zero means 2.
	Schema int
	// Now is the time the version 1 form is checked against. Zero means the
	// current time.
	Now time.Time
	// Page is what the HTML report shows of the run beyond the report. The
	// HTML report always shows the version 2 report, whatever Schema is.
	Page Page
}

// Written tells what Write did.
type Written struct {
	// Paths are the files written, in the order of the formats.
	Paths []string
	// Refusals are the things the version 1 form left out. Each Index points
	// into the observations of Sorted(r), not into the caller's list.
	Refusals []schema.Refusal
	// InWorkTree is true when the folder sits inside a git work tree, so the
	// caller can warn that the report may get committed.
	InWorkTree bool
}

type outFile struct {
	name string
	data []byte
}

// Write puts the report files in opts.Dir. Every file is built before the
// folder is touched, so a report that cannot be written leaves nothing behind.
// A new folder is private to its owner. A folder that exists keeps its
// permissions, but on Unix one that group or others can write to is refused,
// as for the state folder. When the path is new in more than one level, only
// the last folder is made private: the ones above it are made with 0700 and
// the system's defaults. Each file is private to its owner. A file of a
// format not asked for this time is left as it is.
func Write(r *schema.Report, opts Options) (Written, error) {
	var w Written
	formats := opts.Formats
	if len(formats) == 0 {
		formats = DefaultFormats()
	} else {
		// Repeats are dropped and the order is the fixed one, json, sarif
		// then html. A format this build does not know is kept, so it is
		// refused.
		var ordered []Format
		for _, f := range DefaultFormats() {
			if slices.Contains(formats, f) {
				ordered = append(ordered, f)
			}
		}
		for _, f := range formats {
			if !slices.Contains(ordered, f) {
				ordered = append(ordered, f)
			}
		}
		formats = ordered
	}
	version := opts.Schema
	if version == 0 {
		version = 2
	}
	if version != 1 && version != 2 {
		return w, fmt.Errorf("report: schema version %d is not supported, use 1 or 2", version)
	}
	if opts.Dir == "" {
		return w, errors.New("report: no report folder given")
	}
	now := opts.Now
	if now.IsZero() {
		now = time.Now()
	}

	var files []outFile
	for _, f := range formats {
		var (
			data []byte
			err  error
			name string
		)
		switch f {
		case FormatJSON:
			name = FileJSON
			if version == 1 {
				data, w.Refusals, err = JSONV1(r, now)
			} else {
				data, err = JSON(r)
			}
		case FormatSARIF:
			name = FileSARIF
			data, err = SARIF(r)
		case FormatHTML:
			name = FileHTML
			data, err = HTML(r, opts.Page)
		default:
			return Written{}, fmt.Errorf("report: unknown format %q", string(f))
		}
		if err != nil {
			return Written{Refusals: w.Refusals}, err
		}
		files = append(files, outFile{name, data})
	}

	if err := prepareFolder(opts.Dir); err != nil {
		return Written{Refusals: w.Refusals}, err
	}
	for _, f := range files {
		path := filepath.Join(opts.Dir, f.name)
		if err := writeFile(opts.Dir, f.name, f.data); err != nil {
			return w, err
		}
		w.Paths = append(w.Paths, path)
	}
	w.InWorkTree = InWorkTree(opts.Dir)
	return w, nil
}

// CheckFolder says why Write could not put a report in dir, and leaves nothing behind.
func CheckFolder(dir string) error {
	there, err := checkFolder(dir)
	if err != nil {
		return err
	}
	if err := owneronly.TryWrite(dir); err != nil {
		cannot := "made"
		if there {
			cannot = "written to"
		}
		return fmt.Errorf("report: %s cannot be %s: %w", dir, cannot, err)
	}
	return nil
}

// checkFolder says whether the folder is there, and refuses one that is no folder or
// that other users can write to, where that can be checked.
func checkFolder(dir string) (there bool, err error) {
	info, err := os.Stat(dir)
	switch {
	case os.IsNotExist(err):
		return false, nil
	case err != nil:
		return false, fmt.Errorf("report: check %s: %w", dir, err)
	case !info.IsDir():
		return true, fmt.Errorf("report: %s exists and is not a folder", dir)
	}
	if err := owneronly.CheckFolder(dir, info); err != nil {
		return true, fmt.Errorf("report: %w", err)
	}
	return true, nil
}

// prepareFolder makes the folder private when it is new. A folder that exists
// keeps its permissions.
func prepareFolder(dir string) error {
	if there, err := checkFolder(dir); there || err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("report: make %s: %w", dir, err)
	}
	if err := owneronly.Folder(dir); err != nil {
		return fmt.Errorf("report: protect %s: %w", dir, err)
	}
	return nil
}

// writeFile writes data through a temp file and a rename, so a reader never
// sees half a file and an old file is replaced whole. The rename goes through
// os.Root: on Windows os.Rename fails while the mcp command reads the old file.
func writeFile(dir, name string, data []byte) (err error) {
	path := filepath.Join(dir, name)
	root, err := os.OpenRoot(dir)
	if err != nil {
		return fmt.Errorf("report: write %s: %w", path, err)
	}
	defer func() { _ = root.Close() }()
	tmp, err := os.CreateTemp(dir, "."+name+"-*.tmp")
	if err != nil {
		return fmt.Errorf("report: write %s: %w", path, err)
	}
	tmpPath := tmp.Name()
	defer func() {
		if err != nil {
			_ = tmp.Close()
			_ = os.Remove(tmpPath)
		}
	}()
	if err = owneronly.File(tmp, tmpPath); err != nil {
		return fmt.Errorf("report: protect %s: %w", path, err)
	}
	if _, err = tmp.Write(data); err != nil {
		return fmt.Errorf("report: write %s: %w", path, err)
	}
	if err = tmp.Sync(); err != nil {
		return fmt.Errorf("report: write %s: %w", path, err)
	}
	if err = tmp.Close(); err != nil {
		return fmt.Errorf("report: write %s: %w", path, err)
	}
	if err = root.Rename(filepath.Base(tmpPath), name); err != nil {
		return fmt.Errorf("report: write %s: %w", path, err)
	}
	return nil
}

// InWorkTree reports whether dir, or any folder above it, holds an entry
// named .git. That covers a normal repo and a linked work tree, where .git is
// a file.
func InWorkTree(dir string) bool {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return false
	}
	for cur := filepath.Clean(abs); ; {
		if _, err := os.Lstat(filepath.Join(cur, ".git")); err == nil {
			return true
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return false
		}
		cur = parent
	}
}
