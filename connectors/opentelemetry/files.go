package opentelemetry

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connectors/internal/traces"
	"github.com/trustabl/shadow-ai/signatures"
)

// limits bound one run. The newest lines are read first, so what a limit leaves out
// is the oldest.
type limits struct {
	bytes   int64 // read from all the files together
	block   int64 // read from a file at a time, its end first
	line    int   // the length of a line
	values  int   // in a line, because a forged one can take far more room here than in its file
	entries int   // files and folders listed under the path
	// What is kept of the spans, as in traces.Limits, and as much again of the log
	// records.
	spans, sayings, agents int
}

// maxBadLines is how many lines of a file may make no sense, with none that
// does, before the file is taken for something else.
const maxBadLines = 100

// reader reads the files under a path and hands on their spans and log records.
type reader struct {
	limits limits
	out    *connector.Output
	// bundle says which log records are a coding agent's.
	bundle *signatures.Bundle
	// spans and logs keep what one line of a file holds that was written last at
	// written. They return false when no more fit.
	spans func(spans []traces.ResourceSpans, written time.Time) bool
	logs  func(records []logRecord, written time.Time) bool
	// spansFull and logsFull are true once no more of that kind fit. The other kind is
	// read on, so that a flood of one hides nothing of the other.
	spansFull, logsFull bool

	// refused holds the files that were not read, by the gap that says why.
	refused map[string][]string
	// done counts the files that were read.
	done int
	// cut counts last lines that end in the middle, as they do in a file that
	// is still being written.
	cut int
	// other counts lines with something that is not read: metrics, profiles, and log
	// records of other programs.
	other int
}

var errNotRegular = errors.New("opentelemetry: not a regular file")

// read reads the file at path, or every file in the folder at path. What cannot
// be read is a gap, never an error: an error would cost the run everything else
// that was read.
func (r *reader) read(ctx context.Context, path string) {
	root, files, err := r.find(path)
	if err != nil {
		r.refuse(whyNotOpened(err), "the path", err)
		return
	}
	defer root.Close()
	left := r.limits.bytes
	for _, name := range files {
		if ctx.Err() != nil {
			return
		}
		if left <= 0 {
			r.gap(GapOlderTraces, connector.CodeLimitReached)
			return
		}
		read, more := r.file(ctx, root, name, left)
		if !more {
			r.gap(GapOlderTraces, connector.CodeLimitReached)
			return
		}
		left -= read
	}
}

func (r *reader) gap(name, reason string) { r.out.AddGap(name, reason) }

// held is what one line of a file holds.
type held struct {
	spans   []traces.ResourceSpans
	records []logRecord
}

// keep hands on what a line holds. What no longer fits is older than all that did.
func (r *reader) keep(h held, written time.Time) {
	if !r.spansFull && !r.spans(h.spans, written) {
		r.spansFull = true
		r.gap(GapOlderTraces, connector.CodeLimitReached)
	}
	if !r.logsFull && !r.logs(h.records, written) {
		r.logsFull = true
		r.gap(GapOlderTraces, connector.CodeLimitReached)
	}
}

// passOver is true for a line that holds only what no longer fits. Its field names
// tell, so the rest of a big folder costs little more than reading it.
func (r *reader) passOver(line []byte) bool {
	if !r.spansFull && !r.logsFull {
		return false
	}
	spans, logs := bytes.Contains(line, []byte(`"resourceSpans"`)), bytes.Contains(line, []byte(`"resourceLogs"`))
	return (spans || logs) && (r.spansFull || !spans) && (r.logsFull || !logs)
}

// refuse notes that a file was not read, and why.
func (r *reader) refuse(gap, name string, err error) {
	reason := connector.CodeNotVisible
	switch {
	case errors.Is(err, fs.ErrPermission):
		reason = connector.CodeMissingPermission
	case err != nil && gap == GapFilesUnreadable:
		reason = connector.CodeUnreachable
	}
	r.gap(gap, reason)
	if r.refused == nil {
		r.refused = map[string][]string{}
	}
	r.refused[gap] = append(r.refused[gap], name)
}

func whyNotOpened(err error) string {
	if errors.Is(err, errNotRegular) {
		return GapFilesNotTraces
	}
	return GapFilesUnreadable
}

// find gives the folder to read in and the files in it, the newest first. The
// path itself may be a link. Under it no link is followed.
func (r *reader) find(path string) (*os.Root, []string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, nil, err
	}
	if info.IsDir() {
		root, err := os.OpenRoot(path)
		if err != nil {
			return nil, nil, err
		}
		return root, r.list(root), nil
	}
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
	}
	root, err := os.OpenRoot(filepath.Dir(path))
	return root, []string{filepath.Base(path)}, err
}

// list is every file under root, the newest first. A name that begins with a dot
// is left alone, as a shell does.
func (r *reader) list(root *os.Root) []string {
	type file struct {
		name    string
		changed time.Time
	}
	var files []file
	listed, failed := 0, false
	// The function never returns an error of its own, so neither does WalkDir.
	_ = fs.WalkDir(root.FS(), ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			failed = true
			r.refuse(GapFilesUnreadable, name, err)
			return nil
		}
		if name == "." {
			return nil
		}
		if listed++; listed > r.limits.entries {
			r.gap(GapFilesOverLimit, connector.CodeLimitReached)
			return fs.SkipAll
		}
		switch {
		case strings.HasPrefix(d.Name(), "."):
			if d.IsDir() {
				return fs.SkipDir
			}
		case d.IsDir():
		case d.Type()&(fs.ModeSymlink|fs.ModeIrregular) != 0:
			r.refuse(GapLinks, name, nil)
		case !d.Type().IsRegular():
			r.refuse(GapFilesNotTraces, name, nil)
		default:
			// Windows keeps the time in a folder's listing behind for a file
			// that is being written, so the file is asked.
			info, err := root.Lstat(name)
			if err != nil {
				r.refuse(GapFilesUnreadable, name, err)
				return nil
			}
			files = append(files, file{name, info.ModTime()})
		}
		return nil
	})
	if !failed {
		r.out.Read++
	}
	slices.SortFunc(files, func(a, b file) int {
		return cmp.Or(b.changed.Compare(a.changed), cmp.Compare(a.name, b.name))
	})
	names := make([]string, len(files))
	for i, f := range files {
		names[i] = f.name
	}
	return names
}

// open opens a regular file under root and says what it is. It follows no link and
// waits on no pipe or device.
func open(root *os.Root, name string) (*os.File, fs.FileInfo, error) {
	before, err := root.Lstat(name)
	if err != nil {
		return nil, nil, err
	}
	if !before.Mode().IsRegular() {
		return nil, nil, errNotRegular
	}
	flags := os.O_RDONLY
	if runtime.GOOS != "windows" {
		// The file could be swapped for a pipe before it is opened.
		flags |= syscall.O_NONBLOCK
	}
	f, err := root.OpenFile(name, flags, 0)
	if err != nil {
		return nil, nil, err
	}
	after, err := f.Stat()
	if err == nil && !os.SameFile(before, after) {
		err = errNotRegular
	}
	if err != nil {
		f.Close()
		return nil, nil, err
	}
	return f, after, nil
}

var (
	zstdMagic = []byte{0x28, 0xB5, 0x2F, 0xFD}
	gzipMagic = []byte{0x1F, 0x8B}
	utf8Mark  = []byte{0xEF, 0xBB, 0xBF}
)

// sniff tells from how a file begins why it cannot be read, as a gap, or "". The
// exporter puts the length of a batch, in four bytes, before each one that is
// compressed or in protobuf. A batch in protobuf begins with 0x0A, the tag of
// its first field.
func sniff(f io.ReaderAt) string {
	head := make([]byte, 512)
	n, _ := f.ReadAt(head, 0)
	head = head[:n]
	text := bytes.TrimLeft(bytes.TrimPrefix(head, utf8Mark), " \t\r\n")
	switch {
	case len(text) == 0 || text[0] == '{':
		return ""
	case bytes.HasPrefix(head, gzipMagic), bytes.HasPrefix(head, zstdMagic),
		len(head) > 4 && bytes.HasPrefix(head[4:], zstdMagic):
		return GapFilesCompressed
	case len(head) > 4 && head[0] == 0 && head[4] == 0x0A:
		return GapFilesProtobuf
	}
	return GapFilesNotTraces
}

// file reads one file in blocks, its end first, for at most left bytes. It
// returns how much it read, and false when a limit left out the rest.
func (r *reader) file(ctx context.Context, root *os.Root, name string, left int64) (read int64, more bool) {
	f, info, err := open(root, name)
	if err != nil {
		r.refuse(whyNotOpened(err), name, err)
		return 0, true
	}
	defer f.Close()
	if gap := sniff(f); gap != "" {
		r.refuse(gap, name, nil)
		return 0, true
	}

	good, bad, more := 0, 0, true
	var block []held // what the lines of a block hold, the oldest first
	one := func(line []byte, ended bool) bool {
		line = bytes.TrimSpace(bytes.TrimPrefix(line, utf8Mark))
		if len(line) == 0 {
			return true
		}
		if r.passOver(line) {
			good++
			return true
		}
		if traces.Crowded(line, r.limits.values) {
			r.gap(GapLinesTooLong, connector.CodeLimitReached)
			return true
		}
		b, ok := traces.Parse(line)
		switch {
		case ok:
			good++
			holds, others := held{spans: b.Spans}, bool(b.Metrics || b.Profiles)
			if b.Logs {
				var foreign bool
				holds.records, foreign = readLogs(line, r.bundle)
				others = others || foreign
			}
			if others {
				r.other++
			}
			if len(holds.spans) > 0 || len(holds.records) > 0 {
				block = append(block, holds)
			}
		case !ended && !json.Valid(line):
			r.cut++
		default:
			bad++
		}
		return (good > 0 || bad < maxBadLines) && ctx.Err() == nil
	}
	for end := info.Size(); end > 0; {
		start := max(0, end-min(r.limits.block, left-read))
		if start == end {
			more = false
			break
		}
		read += end - start
		block = nil
		goOn, err := r.lines(f, start, end, one)
		for _, h := range slices.Backward(block) {
			r.keep(h, info.ModTime())
		}
		more = !r.spansFull || !r.logsFull
		if err != nil {
			r.refuse(GapFilesUnreadable, name, err)
			return read, true
		}
		if !goOn || !more {
			break
		}
		end = start
	}
	switch {
	case good == 0 && bad > 0:
		r.refuse(GapFilesNotTraces, name, nil)
		return read, true
	case bad > 0:
		r.gap(GapLinesUnreadable, connector.CodePartial)
	}
	r.out.Read++
	r.done++
	return read, more
}

// lines hands do each line of f that begins at start or later and before end, and
// whether a newline ends it. The last of them may run on past end. It returns
// false when do stopped it.
func (r *reader) lines(f io.ReaderAt, start, end int64, do func(line []byte, ended bool) bool) (bool, error) {
	at, skip := start, false
	if start > 0 {
		// A line begins at start only when the byte before it ends one, so
		// what comes up to the first newline from there belongs to the line
		// before.
		at, skip = start-1, true
	}
	in := bufio.NewReaderSize(io.NewSectionReader(f, at, math.MaxInt64-at), 256<<10)
	var line []byte
	for at < end {
		line = line[:0]
		long := false
		var err error
		for {
			var part []byte
			part, err = in.ReadSlice('\n')
			at += int64(len(part))
			if !skip && !long {
				if long = len(line)+len(part) > r.limits.line; !long {
					line = append(line, part...)
				}
			}
			if !errors.Is(err, bufio.ErrBufferFull) {
				break
			}
			if (skip || long) && at >= end {
				err = io.EOF // no other line begins before end
				break
			}
		}
		if err != nil && !errors.Is(err, io.EOF) {
			return true, err
		}
		switch {
		case skip:
			skip = false
		case long:
			r.gap(GapLinesTooLong, connector.CodeLimitReached)
		case len(line) > 0 && !do(line, err == nil):
			return false, nil
		}
		if err != nil {
			break
		}
	}
	return true, nil
}

// whatToDo is why files were not read and what a person can do about it: for most,
// the setting of the Collector's file exporter that writes them another way.
var whatToDo = []struct{ gap, text string }{
	{GapFilesCompressed, `not read because compressed. Take "compression" out of the Collector's file exporter and keep "format: json". A gzip file can be unpacked.`},
	{GapFilesProtobuf, `not read because written as protobuf. Set "format: json" on the Collector's file exporter.`},
	{GapFilesNotTraces, `not read because it is no file of traces or log records. The Collector's file exporter writes one with "format: json" and no "encoding".`},
	{GapFilesUnreadable, `could not be opened. Check that it exists and that you may read it.`},
	{GapLinks, `a link, which is not followed. Point the source at what it leads to.`},
}

// notes say which files were not read, and what to do about it.
func (r *reader) notes() []string {
	var out []string
	for _, w := range whatToDo {
		if names := r.refused[w.gap]; len(names) > 0 {
			out = append(out, nameSome(names)+": "+w.text)
		}
	}
	return out
}

// nameSome is the first few names, short, and how many more there are.
func nameSome(names []string) string {
	const most, longest = 3, 40
	var b strings.Builder
	for i, name := range names {
		if i == most {
			b.WriteString(" and " + strconv.Itoa(len(names)-most) + " more")
			break
		}
		if i > 0 {
			b.WriteString(", ")
		}
		if runes := []rune(name); len(runes) > longest {
			name = "..." + string(runes[len(runes)-longest+3:])
		}
		b.WriteString(name)
	}
	return b.String()
}
