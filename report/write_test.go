package report

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestParseFormats(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want []Format
	}{
		{"json,sarif", []Format{FormatJSON, FormatSARIF}},
		{" sarif , json,json", []Format{FormatJSON, FormatSARIF}},
		{"sarif", []Format{FormatSARIF}},
		{"html, json", []Format{FormatJSON, FormatHTML}},
		{"html,sarif,json", []Format{FormatJSON, FormatSARIF, FormatHTML}},
	} {
		got, err := ParseFormats(tc.in)
		if err != nil {
			t.Errorf("ParseFormats(%q): %v", tc.in, err)
			continue
		}
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("ParseFormats(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
	for _, tc := range []struct{ in, word string }{{"", `""`}, {"pdf", "pdf"}, {"json,xml", "xml"}} {
		_, err := ParseFormats(tc.in)
		if err == nil {
			t.Errorf("ParseFormats(%q) gave no error", tc.in)
			continue
		}
		if !strings.Contains(err.Error(), tc.word) || !strings.Contains(err.Error(), "json, sarif and html") {
			t.Errorf("ParseFormats(%q) error %q should name %s and json, sarif and html", tc.in, err, tc.word)
		}
	}
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestWrite_WritesEachFormat(t *testing.T) {
	r := sampleReport()
	dir := filepath.Join(t.TempDir(), "out", "nested")
	w, err := Write(r, Options{Dir: dir, Now: fixedNow})
	if err != nil {
		t.Fatal(err)
	}
	wantPaths := []string{filepath.Join(dir, FileJSON), filepath.Join(dir, FileSARIF), filepath.Join(dir, FileHTML)}
	if !reflect.DeepEqual(w.Paths, wantPaths) {
		t.Fatalf("Paths = %v, want %v", w.Paths, wantPaths)
	}
	wantJSON, err := JSON(r)
	if err != nil {
		t.Fatal(err)
	}
	wantSARIF, err := SARIF(r)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(mustRead(t, w.Paths[0]), wantJSON) {
		t.Error("report.json does not equal JSON(r)")
	}
	if !bytes.Equal(mustRead(t, w.Paths[1]), wantSARIF) {
		t.Error("report.sarif does not equal SARIF(r)")
	}
	wantHTML, err := HTML(r, Page{})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(mustRead(t, w.Paths[2]), wantHTML) {
		t.Error("report.html does not equal HTML(r)")
	}
}

// The HTML report shows the version 2 report and the page it is given, also
// when the JSON file is written in the version 1 form.
func TestWrite_HTMLShowsVersion2(t *testing.T) {
	r := sampleReport()
	dir := t.TempDir()
	page := Page{RunBy: "dana@corp.test", Push: &PagePush{To: "console.corp.test", Outcome: PushSending}}
	w, err := Write(r, Options{Dir: dir, Formats: []Format{FormatHTML, FormatJSON}, Schema: 1, Now: fixedNow, Page: page})
	if err != nil {
		t.Fatal(err)
	}
	if len(w.Paths) != 2 || filepath.Base(w.Paths[1]) != FileHTML {
		t.Fatalf("Paths = %v, want report.json then report.html", w.Paths)
	}
	want, err := HTML(r, page)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(mustRead(t, w.Paths[1]), want) {
		t.Error("report.html does not equal HTML(r, page)")
	}
}

func TestWrite_OnlyTheFormatsAsked(t *testing.T) {
	dir := t.TempDir()
	w, err := Write(sampleReport(), Options{Dir: dir, Formats: []Format{FormatSARIF}, Now: fixedNow})
	if err != nil {
		t.Fatal(err)
	}
	if len(w.Paths) != 1 || filepath.Base(w.Paths[0]) != FileSARIF {
		t.Errorf("Paths = %v, want only %s", w.Paths, FileSARIF)
	}
	if _, err := os.Stat(filepath.Join(dir, FileJSON)); err == nil {
		t.Error("report.json was written though it was not asked for")
	}
}

func TestWrite_SchemaOne(t *testing.T) {
	r := sampleReport()
	dir := filepath.Join(t.TempDir(), "v1")
	w, err := Write(r, Options{Dir: dir, Formats: []Format{FormatJSON}, Schema: 1, Now: fixedNow})
	if err != nil {
		t.Fatal(err)
	}
	want, refusals, err := JSONV1(r, fixedNow)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(mustRead(t, w.Paths[0]), want) {
		t.Error("report.json does not equal JSONV1(r)")
	}
	if !reflect.DeepEqual(w.Refusals, refusals) {
		t.Errorf("Refusals = %v, want %v", w.Refusals, refusals)
	}

	bad := filepath.Join(t.TempDir(), "v3")
	if _, err := Write(r, Options{Dir: bad, Schema: 3, Now: fixedNow}); err == nil {
		t.Error("schema 3 gave no error")
	}
	if _, err := os.Stat(bad); err == nil {
		t.Error("schema 3 made the folder")
	}
}

func TestWrite_ReplacesOldFiles(t *testing.T) {
	dir := t.TempDir()
	old := filepath.Join(dir, FileJSON)
	if err := os.WriteFile(old, bytes.Repeat([]byte("x"), 1<<20), 0o644); err != nil {
		t.Fatal(err)
	}
	r := sampleReport()
	if _, err := Write(r, Options{Dir: dir, Now: fixedNow}); err != nil {
		t.Fatal(err)
	}
	want, _ := JSON(r)
	if !bytes.Equal(mustRead(t, old), want) {
		t.Error("the old report.json was not replaced whole")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name() != FileJSON && e.Name() != FileSARIF && e.Name() != FileHTML {
			t.Errorf("unexpected file left in the folder: %s", e.Name())
		}
	}
}

// The mcp command reads the report while a run may be writing the next one. On
// Windows a file that another program has open cannot be replaced by path.
func TestWrite_ReplacesAFileThatIsBeingRead(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, FileJSON), []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	reader, err := root.Open(FileJSON)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()

	r := sampleReport()
	if _, err := Write(r, Options{Dir: dir, Formats: []Format{FormatJSON}, Now: fixedNow}); err != nil {
		t.Fatalf("the report could not be replaced while it was read: %v", err)
	}
	want, _ := JSON(r)
	if !bytes.Equal(mustRead(t, filepath.Join(dir, FileJSON)), want) {
		t.Error("the new report is not in place")
	}
	if got, err := io.ReadAll(reader); err != nil || string(got) != "old" {
		t.Errorf("the reader got %q, %v, want the old report whole", got, err)
	}
}

func TestWrite_RepeatedFormatsWriteOnce(t *testing.T) {
	dir := t.TempDir()
	w, err := Write(sampleReport(), Options{Dir: dir, Formats: []Format{FormatSARIF, FormatJSON, FormatJSON}, Now: fixedNow})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{filepath.Join(dir, FileJSON), filepath.Join(dir, FileSARIF)}
	if !reflect.DeepEqual(w.Paths, want) {
		t.Errorf("Paths = %v, want %v", w.Paths, want)
	}
}

func TestWrite_NothingWrittenOnError(t *testing.T) {
	r := sampleReport()
	r.Observations[0].Evidence["bad"] = make(chan int)
	dir := filepath.Join(t.TempDir(), "never")
	if _, err := Write(r, Options{Dir: dir, Now: fixedNow}); err == nil {
		t.Fatal("a report that cannot be encoded gave no error")
	}
	if _, err := os.Stat(dir); err == nil {
		t.Error("the folder was made before the error")
	}
}

func TestWrite_DirIsAFile(t *testing.T) {
	file := filepath.Join(t.TempDir(), "afile")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Write(sampleReport(), Options{Dir: file, Now: fixedNow})
	if err == nil {
		t.Fatal("a file given as the folder gave no error")
	}
	if !strings.HasPrefix(err.Error(), "report: ") {
		t.Errorf("error %q does not start with report: ", err)
	}
}

// What CheckFolder says of a folder is what Write then does with it, and it leaves
// nothing behind.
func TestCheckFolder_AgreesWithWrite(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, dir, says string }{
		{"one that is there", t.TempDir(), ""},
		{"one that is not", filepath.Join(t.TempDir(), "a", "b"), ""},
		{"a file", file, "exists and is not a folder"},
		{"one below a file", filepath.Join(file, "a"), ""},
	} {
		checked := CheckFolder(tc.dir)
		if left, _ := os.ReadDir(filepath.Dir(filepath.Dir(tc.dir))); tc.name == "one that is not" && len(left) != 0 {
			t.Errorf("%s: it left %v", tc.name, left)
		}
		_, err := Write(sampleReport(), Options{Dir: tc.dir, Now: fixedNow})
		if (checked == nil) != (err == nil) {
			t.Errorf("%s: CheckFolder says %v, and Write %v", tc.name, checked, err)
		}
		if tc.says != "" && (checked == nil || !strings.Contains(checked.Error(), tc.says)) {
			t.Errorf("%s: %v", tc.name, checked)
		}
	}
}

func TestInWorkTree(t *testing.T) {
	for _, tc := range []struct {
		name string
		make func(t *testing.T, root string)
	}{
		{"git folder", func(t *testing.T, root string) {
			if err := os.Mkdir(filepath.Join(root, ".git"), 0o755); err != nil {
				t.Fatal(err)
			}
		}},
		{"git file", func(t *testing.T, root string) {
			if err := os.WriteFile(filepath.Join(root, ".git"), []byte("gitdir: elsewhere\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			tc.make(t, root)
			deep := filepath.Join(root, "a", "b")
			if !InWorkTree(deep) {
				t.Errorf("InWorkTree(%s) = false, want true", deep)
			}
			w, err := Write(sampleReport(), Options{Dir: deep, Now: fixedNow})
			if err != nil {
				t.Fatal(err)
			}
			if !w.InWorkTree {
				t.Error("Written.InWorkTree = false, want true")
			}
		})
	}

	t.Run("no git", func(t *testing.T) {
		root := t.TempDir()
		if InWorkTree(root) {
			t.Skip("an ancestor of the temp folder holds .git")
		}
		deep := filepath.Join(root, "a", "b")
		if InWorkTree(deep) {
			t.Errorf("InWorkTree(%s) = true, want false", deep)
		}
		w, err := Write(sampleReport(), Options{Dir: deep, Now: fixedNow})
		if err != nil {
			t.Fatal(err)
		}
		if w.InWorkTree {
			t.Error("Written.InWorkTree = true, want false")
		}
	})
}
