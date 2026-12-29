//go:build windows

package safefs

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
)

func TestAttrError(t *testing.T) {
	for _, c := range []struct {
		name string
		attr uint32
		want error
	}{
		{"plain", 0x20, nil},
		{"reparse", attrReparse, errLink},
		{"offline", attrOffline, errPlaceholder},
		{"extended attributes", attrEA, nil},
		{"recall data", attrRecallData, errPlaceholder},
		{"extended attributes, not on the disk", attrEA | attrRecallData, errPlaceholder},
		{"reparse and recall", attrReparse | attrRecallData, errPlaceholder},
	} {
		if got := attrError(c.attr); got != c.want {
			t.Errorf("%s: got %v want %v", c.name, got, c.want)
		}
	}
}

const attrEA = 0x40000

type attrInfo struct {
	os.FileInfo
	attr uint32
}

func (i attrInfo) Mode() fs.FileMode { return 0 }

func (i attrInfo) Sys() any { return &syscall.Win32FileAttributeData{FileAttributes: i.attr} }

func TestLstatKind(t *testing.T) {
	for _, c := range []struct {
		name              string
		attr              uint32
		link, placeholder bool
	}{
		{"folder", 0x10, false, false},
		{"folder with extended attributes", 0x30 | attrEA, false, false},
		{"folder that is not on the disk", 0x10 | attrRecallData, false, true},
		{"file that is offline", 0x20 | attrOffline, false, true},
		{"link", 0x10 | attrReparse, true, false},
	} {
		link, ph := lstatKind(attrInfo{attr: c.attr})
		if link != c.link || ph != c.placeholder {
			t.Errorf("%s: link %v, placeholder %v", c.name, link, ph)
		}
	}
}

func TestJunctionBelowHome(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "elsewhere", "settings.json"), []byte("{}"))
	if err := os.MkdirAll(filepath.Join(root, "C", "Users", "dana"), 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "C", "Users", "dana", ".claude")
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, filepath.Join(root, "elsewhere")).CombinedOutput(); err != nil {
		t.Skipf("cannot make a junction: %v %s", err, out)
	}
	r := newR(root, Limits{})
	r.Account("dana", "C:/Users/dana")
	if _, err := r.ReadFile("C:/Users/dana/.claude/settings.json", "config"); !errors.Is(err, ErrSkipped) {
		t.Fatalf("ReadFile: %v", err)
	}
	if _, err := r.ReadDir("C:/Users/dana/.claude", "config"); !errors.Is(err, ErrSkipped) {
		t.Fatalf("ReadDir: %v", err)
	}
	if r.Gaps()[GapLink] != 2 {
		t.Fatalf("gaps %v", r.Gaps())
	}
}

func TestDirectoryNamedLikeFile(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "C", "Users", "dana", "settings.json"), 0o755); err != nil {
		t.Fatal(err)
	}
	r := newR(root, Limits{})
	r.Account("dana", "C:/Users/dana")
	if _, err := r.ReadFile("C:/Users/dana/settings.json", "config"); !errors.Is(err, ErrSkipped) {
		t.Fatalf("ReadFile: %v", err)
	}
	g := r.Gaps()
	if g["skipped_special_file"] != 1 || g["read_denied.config"] != 0 {
		t.Fatalf("gaps %v", g)
	}
}
