package endpoint

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestBrowsersKept(t *testing.T) {
	home := t.TempDir()
	if kept, there := BrowsersKept(home); there || len(kept) != 0 {
		t.Errorf("a home with no browser: %q, there %v", kept, there)
	}
	for _, dir := range []string{"Google/Chrome/Default/Extensions", "Microsoft Edge Beta/Default"} {
		if err := os.MkdirAll(filepath.Join(home, "Library", "Application Support", dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if kept, there := BrowsersKept(home); !there || len(kept) != 0 {
		t.Errorf("folders that can be read: %q, there %v", kept, there)
	}
}

// Every browser of a Mac has a name for people.
func TestBrowserName(t *testing.T) {
	var got []string
	for _, r := range chromiumRoots {
		if name := browserName(r.browser); r.os == "darwin" && !slices.Contains(got, name) {
			got = append(got, name)
		}
	}
	want := []string{"Chrome", "Edge", "Brave", "Chromium", "Vivaldi", "Yandex", "Opera", "Arc", "Comet", "Dia", "BrowserOS"}
	if !slices.Equal(got, want) {
		t.Errorf("names %q, want %q", got, want)
	}
}
