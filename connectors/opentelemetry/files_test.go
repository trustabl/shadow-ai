package opentelemetry

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connector/connectortest"
)

// oneAgent is a trace of one agent that calls one tool.
func oneAgent(trace, name, tool string) string {
	root, call := agentRun("a", "", name), toolCall("b", "a", tool)
	root.trace, call.trace = trace, trace
	return line(service("bot"), root, call)
}

func TestSync_ReadsAFileAFolderAndRotatedFiles(t *testing.T) {
	dir := t.TempDir()
	live := write(t, dir, "data.json", oneAgent("1", "Now", "a"), 0)
	write(t, dir, "data-2026-01-14T05-02-14.173-size.json", oneAgent("2", "Yesterday", "b"), 24*time.Hour)
	write(t, dir, "team/two/data.jsonl", oneAgent("3", "Nested", "c"), time.Hour)
	write(t, dir, ".hidden.json", oneAgent("4", "Hidden", "d"), 0)
	write(t, dir, ".git/data.json", oneAgent("5", "Git", "e"), 0)
	write(t, dir, "empty.json", "", 0)

	out := run(t, defaultLimits, dir)
	wantAgents(t, out, map[string][]string{"bot/Now": {"a"}, "bot/Yesterday": {"b"}, "bot/Nested": {"c"}})
	wantGaps(t, out)
	if len(out.Notes) != 0 {
		t.Errorf("notes = %q", out.Notes)
	}

	out = run(t, defaultLimits, live)
	wantAgents(t, out, map[string][]string{"bot/Now": {"a"}})
	wantGaps(t, out)
}

func TestSync_ALastLineCutOffKeepsTheRest(t *testing.T) {
	whole := oneAgent("1", "Whole", "a")
	next := oneAgent("2", "Next", "b")
	for name, last := range map[string]string{
		"in the middle":     next[:len(next)/2],
		"after one byte":    next[:1],
		"before the end":    next[:len(next)-2],
		"with a string cut": next[:strings.Index(next, "invoke_agent")+4],
	} {
		t.Run(name, func(t *testing.T) {
			out := runLines(t, whole, last)
			wantAgents(t, out, map[string][]string{"bot/Whole": {"a"}})
			if n := counted(out, "last lines cut off"); n != 1 {
				t.Errorf("last lines cut off = %d", n)
			}
			// This is how a live file looks, so it is no gap.
			wantGaps(t, out)
		})
	}
	t.Run("only the newline is missing", func(t *testing.T) {
		out := runLines(t, whole, strings.TrimSuffix(next, "\n"))
		wantAgents(t, out, map[string][]string{"bot/Whole": {"a"}, "bot/Next": {"b"}})
		if n := counted(out, "last lines cut off"); n != -1 {
			t.Errorf("last lines cut off = %d", n)
		}
	})
}

func TestSync_RefusesByNameWithTheFix(t *testing.T) {
	good := oneAgent("1", "Good", "a")
	pretty := "{\n  \"resourceSpans\": [\n    {\n      \"resource\": {}\n    }\n  ]\n}\n"
	for _, c := range []struct{ name, file, content, gap, fix string }{
		{"zstd, a length before each batch", "a.json.zst", "\x00\x00\x01\x00\x28\xB5\x2F\xFDxxxxxxxx", GapFilesCompressed, `"compression"`},
		{"zstd, one stream", "b.zst", "\x28\xB5\x2F\xFDxxxxxxxx", GapFilesCompressed, `"compression"`},
		{"gzip", "c.json.gz", "\x1F\x8B\x08xxxxxxxx", GapFilesCompressed, "unpacked"},
		{"protobuf", "d.binpb", "\x00\x00\x01\x05\x0A\x82\x02xxxxxxx", GapFilesProtobuf, `"format: json"`},
		{"JSON on many lines", "e.json", pretty, GapFilesNotTraces, `"format: json"`},
		{"JSON of something else", "f.json", `{"name":"a package"}` + "\n", GapFilesNotTraces, `"format: json"`},
		{"text", "g.md", "# Notes\n", GapFilesNotTraces, `"format: json"`},
		{"a list", "h.json", `[{"resourceSpans":[]}]`, GapFilesNotTraces, `"format: json"`},
		{"UTF-16", "i.json", "\xFF\xFE{\x00}\x00", GapFilesNotTraces, `"format: json"`},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			write(t, dir, c.file, c.content, 0)

			// Alone, nothing could be read, so the pass fails.
			out := run(t, defaultLimits, filepath.Join(dir, c.file))
			wantGaps(t, out, c.gap, GapNoSpans)
			if out.Read != 0 {
				t.Errorf("read = %d, want 0", out.Read)
			}
			if len(out.Notes) != 1 || !strings.Contains(out.Notes[0], c.file) || !strings.Contains(out.Notes[0], c.fix) {
				t.Errorf("notes = %q, want %s and %s", out.Notes, c.file, c.fix)
			}

			// Next to a good file, the good one is read.
			write(t, dir, "good.json", good, 0)
			out = run(t, defaultLimits, dir)
			wantAgents(t, out, map[string][]string{"bot/Good": {"a"}})
			wantGaps(t, out, c.gap)
		})
	}
}

func TestSync_NamesAFewRefusedFiles(t *testing.T) {
	dir := t.TempDir()
	for i := range 6 {
		write(t, dir, fmt.Sprintf("sub/%d%s.md", i, strings.Repeat("x", 60)), "text", 0)
	}
	out := run(t, defaultLimits, dir)
	if len(out.Notes) != 1 || !strings.Contains(out.Notes[0], "and 3 more") || len(out.Notes[0]) > 300 {
		t.Errorf("notes = %q", out.Notes)
	}
}

func TestSync_OtherLines(t *testing.T) {
	logs := `{"resourceLogs":[{"scopeLogs":[{"logRecords":[{"body":{"stringValue":"claude_code.tool_result"}}]}]}]}` + "\n"
	metrics := `{"resourceMetrics":[]}` + "\n"

	out := runLines(t, logs, oneAgent("1", "A", "a"), metrics, "{}\n", "\n", "  \r\n")
	wantAgents(t, out, map[string][]string{"bot/A": {"a"}})
	wantGaps(t, out, GapOtherLines)
	if n := counted(out, "spans not recognized"); n != 0 {
		t.Errorf("log lines were counted as %d spans", n)
	}

	// A file of nothing but logs was read, and says nothing about agents.
	out = runLines(t, logs, logs)
	wantGaps(t, out, GapOtherLines, GapNoSpans)
	if out.Read == 0 {
		t.Error("the file was read")
	}
}

func TestSync_LinesItCannotRead(t *testing.T) {
	good := oneAgent("1", "A", "a")
	out := runLines(t, good, "{broken}\n", "null\n", `{"other":1}`+"\n", good)
	wantAgents(t, out, map[string][]string{"bot/A": {"a"}})
	wantGaps(t, out, GapLinesUnreadable)

	small := defaultLimits
	small.line = len(good)
	long := line(service("bot"), agentRun("a", "", "Long"+strings.Repeat("g", 5000)))
	out = run(t, small, write(t, t.TempDir(), "t.json", long+good+long, 0))
	wantAgents(t, out, map[string][]string{"bot/A": {"a"}})
	wantGaps(t, out, GapLinesTooLong)
}

// A field of the wrong type costs that field, not the line.
func TestSync_OddTypes(t *testing.T) {
	odd := strings.NewReplacer(`"kind":1`, `"kind":"SPAN_KIND_INTERNAL"`, `"startTimeUnixNano":"`, `"startTimeUnixNano":"x`,
		`"name":"a span"`, `"name":{"a":1}`).Replace(oneAgent("1", "A", "a"))
	wantAgents(t, runLines(t, odd), map[string][]string{"bot/A": {"a"}})
}

func TestLines_EachLineOnceWhateverTheBlock(t *testing.T) {
	want := []string{"one", "", "three3", strings.Repeat("4", 40), "5", "last"}
	text := strings.Join(want, "\n")
	for block := int64(1); block <= int64(len(text))+1; block++ {
		var got []string
		r := &reader{limits: limits{line: 100}, out: &connector.Output{}}
		for end := int64(len(text)); end > 0; end = max(0, end-block) {
			var part []string
			if _, err := r.lines(strings.NewReader(text), max(0, end-block), end, func(l []byte, _ bool) bool {
				part = append(part, strings.TrimSuffix(string(l), "\n"))
				return true
			}); err != nil {
				t.Fatal(err)
			}
			got = append(part, got...)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("blocks of %d: %q", block, got)
		}
	}
}

// Whatever a limit leaves out is the oldest, inside a file and between files.
func TestSync_LimitsLeaveOutTheOldest(t *testing.T) {
	var file strings.Builder
	for i := range 40 {
		file.WriteString(oneAgent(fmt.Sprintf("%x", i+1), fmt.Sprintf("A%02d", i), "t"))
	}
	size := int64(file.Len() / 40)
	dir := t.TempDir()
	write(t, dir, "new.json", file.String(), 0)
	write(t, dir, "old.json", oneAgent("ff", "Old", "t"), time.Hour)

	for name, set := range map[string]func(*limits){
		"bytes":              func(l *limits) { l.bytes, l.block = 10*size, 2*size },
		"spans":              func(l *limits) { l.spans, l.block = 20, 2*size },
		"spans in one block": func(l *limits) { l.spans = 20 },
	} {
		t.Run(name, func(t *testing.T) {
			small := defaultLimits
			set(&small)
			out := run(t, small, dir)
			wantGaps(t, out, GapOlderTraces)
			// The ten newest lines, of one agent each.
			want := map[string][]string{}
			for i := 30; i < 40; i++ {
				want[fmt.Sprintf("bot/A%02d", i)] = []string{"t"}
			}
			wantAgents(t, out, want)
		})
	}

	small := defaultLimits
	small.entries = 1
	wantGaps(t, run(t, small, dir), GapFilesOverLimit)

	small = defaultLimits
	small.agents = 3
	out := run(t, small, dir)
	wantGaps(t, out, GapAgentsLeftOut)
	if len(out.Observations) != 3 {
		t.Errorf("%d agents, want 3", len(out.Observations))
	}
}

// Traces and log records each have room of their own. A flood of one of them hides
// nothing of the other.
func TestSync_AFullKindLeavesTheOther(t *testing.T) {
	person := func(i int) string {
		return logLine(claudeLogs, nil, event("user_prompt", attrs{"session.id": fmt.Sprint(i), "user.email": fmt.Sprintf("p%02d@corp.test", i)}))
	}
	var spans, people strings.Builder
	for i := range 20 {
		spans.WriteString(oneAgent(fmt.Sprintf("%x", i+1), fmt.Sprintf("A%02d", i), "t"))
		people.WriteString(person(i))
	}
	oldAgent, oldPerson := oneAgent("ff", "Old", "t"), person(99)
	both := strings.TrimSuffix(oldAgent, "}\n") + "," + strings.TrimPrefix(oldPerson, "{")
	small := defaultLimits
	small.spans = 10 // five agents of two spans, and five people of one session

	for name, c := range map[string]struct {
		files          []string // the newest first
		agents, people []int
		gaps           []string
	}{
		"many spans, then a person":     {[]string{spans.String(), oldPerson}, []int{15, 16, 17, 18, 19}, []int{99}, nil},
		"many people, then an agent":    {[]string{people.String(), oldAgent}, []int{255}, []int{15, 16, 17, 18, 19}, nil},
		"in one file":                   {[]string{oldPerson + spans.String()}, []int{15, 16, 17, 18, 19}, []int{99}, nil},
		"many spans, then both":         {[]string{spans.String(), both}, []int{15, 16, 17, 18, 19}, []int{99}, nil},
		"many people, then both":        {[]string{people.String(), both}, []int{255}, []int{15, 16, 17, 18, 19}, nil},
		"many of one, then a bad file":  {[]string{spans.String(), oldPerson, "neither"}, []int{15, 16, 17, 18, 19}, []int{99}, []string{GapFilesNotTraces}},
		"many of both, then a bad file": {[]string{spans.String(), people.String(), "neither"}, []int{15, 16, 17, 18, 19}, []int{15, 16, 17, 18, 19}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			for i, content := range c.files {
				write(t, dir, fmt.Sprintf("%d.json", i), content, time.Duration(i)*time.Hour)
			}
			out := run(t, small, dir)
			want := map[string][]string{}
			for _, i := range c.agents {
				if i == 255 {
					want["bot/Old"] = []string{"t"}
				} else {
					want[fmt.Sprintf("bot/A%02d", i)] = []string{"t"}
				}
			}
			for _, i := range c.people {
				want["claude/person/"+shortHash(fmt.Sprintf("p%02d@corp.test", i))] = []string{}
			}
			wantAgents(t, out, want)
			wantGaps(t, out, append(c.gaps, GapOlderTraces, GapAgentParts, GapWithoutMachine)...)
		})
	}
}

// A line can hold far more than its length says: each item of a list of nothing
// takes two bytes there and a hundred in memory.
func TestSync_ALineWithTooManyValues(t *testing.T) {
	small := defaultLimits
	small.values = 200
	text := toolCall("c", "a", "fine")
	text.attrs["gen_ai.tool.call.arguments"] = strings.Repeat(`{"a\\": [1,2,3]},`, 200)
	for name, forged := range map[string]string{
		"spans":     `{"resourceSpans":[{"scopeSpans":[{"spans":[` + strings.Repeat("0,", 300) + `0]}]}]}`,
		"batches":   `{"resourceSpans":[` + strings.Repeat("{},", 300) + `{}]}`,
		"after one": `{"x":"a\"","resourceSpans":[` + strings.Repeat("0,", 300) + `0]}`,
	} {
		t.Run(name, func(t *testing.T) {
			// Commas in text are no values.
			path := write(t, t.TempDir(), "traces.json", line(service("bot"), agentRun("a", "", "Triage"), text)+forged+"\n", 0)
			out := run(t, small, path)
			wantAgents(t, out, map[string][]string{"bot/Triage": {"fine"}})
			wantGaps(t, out, GapLinesTooLong)
			if n := counted(out, "spans read"); n != 2 {
				t.Errorf("spans read = %d, want 2", n)
			}
		})
	}
}

// Names that are new in each span fill the memory, so there is a limit for them.
func TestSync_TooManyDifferentNames(t *testing.T) {
	var lines strings.Builder
	for i := range 50 {
		lines.WriteString(line(service("bot"), agentRun(hexOf(i+1), "", fmt.Sprintf("A%02d", i))))
	}
	small := defaultLimits
	small.sayings = 11 // the service is one of them
	out := run(t, small, write(t, t.TempDir(), "traces.json", lines.String(), 0))
	wantGaps(t, out, GapOlderTraces)
	if len(out.Observations) != 10 {
		t.Errorf("%d agents, want 10", len(out.Observations))
	}
	record(t, out, "bot/A49")
}

func TestSync_FollowsNoLinkUnderThePath(t *testing.T) {
	outside := write(t, t.TempDir(), "outside.json", oneAgent("1", "Outside", "a"), 0)
	dir := t.TempDir()
	write(t, dir, "in.json", oneAgent("2", "Inside", "b"), 0)
	for name, target := range map[string]string{"link.json": outside, "loop": dir, "gone.json": filepath.Join(dir, "nothing")} {
		if err := os.Symlink(target, filepath.Join(dir, name)); err != nil {
			t.Skipf("links cannot be made here: %v", err)
		}
	}
	out := run(t, defaultLimits, dir)
	wantAgents(t, out, map[string][]string{"bot/Inside": {"b"}})
	wantGaps(t, out, GapLinks)

	// The path itself is the user's own word, so a link there is followed.
	link := filepath.Join(t.TempDir(), "current")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	wantAgents(t, run(t, defaultLimits, link), map[string][]string{"bot/Outside": {"a"}})
}

func TestSync_AWrongPathFailsAndSaysWhy(t *testing.T) {
	out := run(t, defaultLimits, filepath.Join(t.TempDir(), "nothing-here"))
	wantGaps(t, out, GapFilesUnreadable, GapNoSpans)
	if out.Read != 0 || len(out.Notes) != 1 {
		t.Errorf("read = %d, notes = %q", out.Read, out.Notes)
	}
	if g := out.SortedGaps()[0]; g.Reason != connector.CodeUnreachable {
		t.Errorf("reason = %s", g.Reason)
	}

	out = run(t, defaultLimits, t.TempDir())
	wantGaps(t, out, GapNoSpans)
	if out.Read == 0 {
		t.Error("an empty folder was read")
	}
}

// A trial says whether a file at the path can be read.
func TestTry(t *testing.T) {
	good := oneAgent("1", "Good", "a")
	for _, c := range []struct {
		name  string
		files map[string]string
		works bool
		says  string // in a note, or in the error
	}{
		{"a good file", map[string]string{"a.json": good}, true, ""},
		{"a file with nothing in it yet", map[string]string{"a.json": ""}, true, ""},
		{"a good file beside another", map[string]string{"a.json": good, "b.md": "text"}, true, "b.md"},
		{"no file of traces", map[string]string{"b.md": "text", "c.json": `{"name":"a package"}` + "\n"}, false, "b.md, c.json: not read"},
		{"no file", nil, false, "holds no file yet"},
	} {
		dir := t.TempDir()
		for name, content := range c.files {
			write(t, dir, name, content, 0)
		}
		out, err := New().Try(t.Context(), connectortest.Input(map[string]string{"path": dir}, nil))
		works, says := err == nil && out.Read > 0, fmt.Sprint(err)
		if err == nil {
			says = strings.Join(out.Notes, " ")
		}
		if works != c.works || !strings.Contains(says, c.says) {
			t.Errorf("%s: works = %v and says %q, want %v and %q", c.name, works, says, c.works, c.says)
		}
	}

	// A path that is wrong is no server that does not answer.
	_, err := New().Try(t.Context(), connectortest.Input(map[string]string{"path": filepath.Join(t.TempDir(), "nothing-here")}, nil))
	if p := connector.ProblemOf(err); p.Code != connector.CodeProviderError || !strings.HasPrefix(p.Message, "the path: could not be opened.") {
		t.Errorf("a wrong path: %+v", p)
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := New().Try(ctx, connectortest.Input(map[string]string{"path": t.TempDir()}, nil)); !errors.Is(err, context.Canceled) {
		t.Errorf("stopped: err = %v", err)
	}
}

// A folder can hold gigabytes. A trial reads the end of the newest files.
func TestTry_ReadsLittle(t *testing.T) {
	dir := t.TempDir()
	newest := oneAgent("1", "Now", "a")
	write(t, dir, "a.json", newest, 0)
	write(t, dir, "b.json", oneAgent("2", "Yesterday", "b"), 24*time.Hour)
	l := defaultLimits
	l.block = int64(len(newest))
	out, err := (&Connector{limits: l}).Try(t.Context(), connectortest.Input(map[string]string{"path": dir}, nil))
	if err != nil {
		t.Fatal(err)
	}
	wantAgents(t, out, map[string][]string{"bot/Now": {"a"}})
}

func TestSync_StopsWithTheContext(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	dir := t.TempDir()
	write(t, dir, "a.json", oneAgent("1", "A", "a"), 0)
	out, err := New().Sync(ctx, connectortest.Input(map[string]string{"path": dir}, nil))
	if err != nil || len(out.Observations) != 0 {
		t.Errorf("err = %v, %d agents", err, len(out.Observations))
	}
}

// The Collector renames a file to rotate it, which a reader must not prevent.
func TestOpen_LeavesTheFileFreeToRotate(t *testing.T) {
	dir := t.TempDir()
	path := write(t, dir, "data.json", oneAgent("1", "A", "a"), 0)
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	f, _, err := open(root, "data.json")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := os.Rename(path, filepath.Join(dir, "data-old.json")); err != nil {
		t.Errorf("the file cannot be rotated while it is read: %v", err)
	}
	if runtime.GOOS == "windows" {
		if err := os.WriteFile(path, nil, 0o644); err != nil {
			t.Errorf("a new file cannot take its place: %v", err)
		}
	}
}

func TestCheckPath(t *testing.T) {
	for path, want := range map[string]bool{
		"traces.json": true, `C:\otel\traces`: true, "/var/lib/otel": true, "with space/a.json": true,
		"": false, "  ": false, "https://otel.corp.test/traces": false, "a\x00b": false,
	} {
		if got := checkPath(path) == ""; got != want {
			t.Errorf("checkPath(%q) = %q", path, checkPath(path))
		}
	}
}
