package localgit

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestStart lists where a path leads from a repo on a drive and from one on a
// share. An empty want is a path that git must not get to open.
func TestStart(t *testing.T) {
	const drive, share = `C:\repo\.git`, `\\corp.test\team\repo\.git`
	for _, tc := range []struct{ base, name, want string }{
		{drive, `../x`, `C:\repo\x`}, {drive, `./../../x`, `C:\x`}, {drive, `x\y`, `C:\repo\.git\x\y`}, {drive, `.`, drive},
		{drive, `x y/.z/a..b`, `C:\repo\.git\x y\.z\a..b`}, {drive, `D:/x`, `D:\x`}, {drive, `d:\x`, `d:\x`},
		{drive, `\\?\Volume{01234567-89ab-cdef-0123-456789abcdef}\x`, `\\?\Volume{01234567-89ab-cdef-0123-456789abcdef}\x`},
		{share, `../x`, `\\corp.test\team\repo\x`}, {share, `C:/x`, `C:\x`},
		{share, `//corp.test/other/x`, `\\corp.test\other\x`}, {share, `\\CORP.TEST\team\x`, `\\CORP.TEST\team\x`},
		{drive, `x/../y`, `C:\repo\.git\y`}, {drive, `x/y/../../../z/..`, `C:\repo`}, {drive, `C:/x/../y`, `C:\y`}, {drive, `C:/../y`, `C:\y`},

		{drive, `//corp.test/team/x`, ""}, {drive, `\\corp.test\team\x`, ""}, {drive, `/\corp.test/team`, ""}, {drive, `\/corp.test/team`, ""},
		{share, `//other.test/team/x`, ""}, {share, `//corp.test@80/team/x`, ""}, {share, `//corp.test.other.test/team/x`, ""}, {share, `//corp.test/team`, ""},
		{drive, `//?/UNC/corp.test/team/x`, ""}, {share, `//?/UNC/corp.test/team/x`, ""}, {share, `//./UNC/corp.test/team/x`, ""},
		{drive, `/??/UNC/corp.test/team/x`, ""}, {drive, `\\?\GLOBALROOT\Device\Mup\corp.test\team`, ""}, {drive, `\\.\pipe\x`, ""}, {drive, `//?/C:/x`, ""},
		{drive, `/x`, ""}, {drive, `\x`, ""}, {drive, `/x/../..`, ""}, {drive, `C:x`, ""}, {drive, `C:`, ""}, {drive, `///x`, ""}, {drive, `//`, ""},
		{drive, `x/../C:/y`, ""},
		// Windows drops the spaces and dots at the end of a name.
		{drive, `x `, ""}, {drive, `x /y`, ""}, {drive, `../x...`, ""}, {drive, `... /y`, ""}, {drive, `.. /y`, ""}, {drive, `x /../y`, ""},
		{drive, `x:y`, ""}, {drive, `x/C:/y`, ""}, {drive, "x\x00/../y", ""}, {drive, "x\ty", ""}, {drive, `"x"/../y`, ""}, {drive, `x?`, ""}, {drive, "x\xe9", ""},
	} {
		at, steps, err := start(tc.base, tc.name)
		got := filepath.Join(append([]string{at}, steps...)...)
		if err != nil {
			got = ""
		}
		if got != tc.want || (tc.want == "") != errors.Is(err, ErrShare) {
			t.Errorf("%q from %s: got %q and %v, want %q", tc.name, tc.base, got, err, tc.want)
		}
	}
}

// TestOpen_Share opens repos with a path on a share in their own files. None of
// them may get as far as git.
func TestOpen_Share(t *testing.T) {
	const share = "//corp.test/team"
	repo := func(more map[string]string) map[string]string {
		files := map[string]string{"r/.git/HEAD": strings.Repeat("a", 40), "r/.git/objects/pack/x": "", "r/.git/config": "", "evil/x": ""}
		for name, text := range more {
			files[name] = text
		}
		return files
	}
	for name, tc := range map[string]struct {
		files map[string]string
		links map[string]string
	}{
		"in the .git file":           {files: map[string]string{"r/.git": "gitdir: " + share + "\n"}},
		"for the main folder":        {files: repo(map[string]string{"r/.git/commondir": share + "\n"})},
		"for more objects":           {files: repo(map[string]string{"r/.git/objects/info/alternates": "# x\n\n../../../evil\n" + share + "\n"})},
		"after a name not there":     {files: repo(map[string]string{"r/.git/objects/info/alternates": "gone/../evil\n", "r/.git/objects/evil/info/alternates": share + "\n"})},
		"up from a link":             {files: repo(map[string]string{"far/x/y": "", "far/evil/info/alternates": share + "\n", "r/.git/objects/info/alternates": "../../../link/../evil\n"}), links: map[string]string{"link": "far/x"}},
		"in a folder not there":      {files: repo(map[string]string{"r/.git/objects/info/alternates": "../../../gone\n"})},
		"from behind a link":         {files: repo(map[string]string{"r/.git/objects/info/alternates": "../../../evil\n../../../link\n", "evil/info/alternates": "../r\n"}), links: map[string]string{"link": "evil"}},
		"in a long list":             {files: repo(map[string]string{"r/.git/objects/info/alternates": strings.Repeat("../../../evil\n", 21)})},
		"for more objects, in turn":  {files: repo(map[string]string{"r/.git/objects/info/alternates": "../../../evil\n", "evil/info/alternates": share + "\n"})},
		"in quotes":                  {files: repo(map[string]string{"r/.git/objects/info/alternates": "\"/" + `\057` + "corp.test/team\"\n"})},
		"a space after the name":     {files: repo(map[string]string{"r/.git/commondir": "../../evil \n"})},
		"dots after the name":        {files: repo(map[string]string{"r/.git/objects/info/alternates": "../../../evil...\n"})},
		"a link where git reads":     {files: repo(nil), links: map[string]string{"r/.git/objects/info": "evil"}},
		"a link deeper down":         {files: repo(nil), links: map[string]string{"r/.git/objects/pack/y": "evil"}},
		"behind a link for objects":  {files: map[string]string{"r/.git/HEAD": strings.Repeat("a", 40), "evil/info/alternates": share + "\n"}, links: map[string]string{"r/.git/objects": "evil"}},
		"behind a link for the repo": {files: repo(map[string]string{"evil/HEAD": strings.Repeat("a", 40), "evil/commondir": share + "\n", "s/.git": "gitdir: ../link\n"}), links: map[string]string{"link": "evil"}},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			writeFiles(t, root, tc.files)
			for link, to := range tc.links {
				if out, err := exec.Command("cmd", "/c", "mklink", "/J", filepath.Join(root, link), filepath.Join(root, to)).CombinedOutput(); err != nil {
					t.Fatalf("mklink: %v\n%s", err, out)
				}
			}
			dir := filepath.Join(root, "r")
			if _, err := os.Stat(filepath.Join(root, "s")); err == nil {
				dir = filepath.Join(root, "s")
			}
			if _, err := Open(context.Background(), "no git may start", dir); !errors.Is(err, ErrShare) {
				t.Errorf("got %v", err)
			}
		})
	}
}

// TestFollow_Link needs the right to make a link, which not every account has.
func TestFollow_Link(t *testing.T) {
	root := realPath(t.TempDir())
	writeFiles(t, root, map[string]string{"a/x": "", "b/x": ""})
	for name, to := range map[string]string{"share": `\\corp.test\team`, "near": `a`, "a/up": `..\b`} {
		if err := os.Symlink(to, filepath.Join(root, filepath.FromSlash(name))); err != nil {
			if os.Getenv("CI") != "" {
				t.Fatal("this has to run on CI:", err)
			}
			t.Skip("this account cannot make a link")
		}
	}
	for name, want := range map[string]string{
		"near": "a", "a/up/x": "b/x", // each one link
		"near/up": "", "near/../b": "", "share": "", "share/x": "",
	} {
		got, err := follow(root, name)
		if want != "" && got != filepath.Join(root, filepath.FromSlash(want)) || want == "" && !errors.Is(err, ErrShare) {
			t.Errorf("%s: got %q and %v, want %q", name, got, err, want)
		}
	}
}
