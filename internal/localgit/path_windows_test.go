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

// TestStart lists where a path may lead from a repo on a drive and from one on a
// share. An empty want is a path that git must not get to open.
func TestStart(t *testing.T) {
	const drive, share = `C:\repo\.git`, `\\corp.test\team\repo\.git`
	for _, tc := range []struct{ base, name, want string }{
		{drive, `../x`, drive}, {drive, `./../../x`, drive}, {drive, `x\y`, drive}, {drive, `.`, drive}, {drive, `x y/.z/a..b`, drive},
		{drive, `D:/x`, `D:\`}, {drive, `d:\x`, `d:\`},
		{drive, `\\?\Volume{01234567-89ab-cdef-0123-456789abcdef}\x`, `\\?\Volume{01234567-89ab-cdef-0123-456789abcdef}\`},
		{share, `../x`, share}, {share, `C:/x`, `C:\`},
		{share, `//corp.test/other/x`, `\\corp.test\other\`}, {share, `\\CORP.TEST\team\x`, `\\CORP.TEST\team\`},

		{drive, `//corp.test/team/x`, ""}, {drive, `\\corp.test\team\x`, ""}, {drive, `/\corp.test/team`, ""}, {drive, `\/corp.test/team`, ""},
		{share, `//other.test/team/x`, ""}, {share, `//corp.test@80/team/x`, ""}, {share, `//corp.test.other.test/team/x`, ""}, {share, `//corp.test/team`, ""},
		{drive, `//?/UNC/corp.test/team/x`, ""}, {share, `//?/UNC/corp.test/team/x`, ""}, {share, `//./UNC/corp.test/team/x`, ""},
		{drive, `/??/UNC/corp.test/team/x`, ""}, {drive, `\\?\GLOBALROOT\Device\Mup\corp.test\team`, ""}, {drive, `\\.\pipe\x`, ""}, {drive, `//?/C:/x`, ""},
		{drive, `/x`, ""}, {drive, `\x`, ""}, {drive, `C:x`, ""}, {drive, `C:`, ""}, {drive, `///x`, ""}, {drive, `//`, ""},
		// Where these lead can depend on x.
		{drive, `x/../y`, ""}, {drive, `../x/..`, ""}, {drive, `C:/x/../y`, ""}, {drive, `C:/../y`, ""},
		// Windows drops the spaces and dots at the end of a name.
		{drive, `x `, ""}, {drive, `x /y`, ""}, {drive, `../x...`, ""}, {drive, `... /y`, ""}, {drive, `.. /y`, ""},
		{drive, `x:y`, ""}, {drive, `x/C:/y`, ""}, {drive, "x\x00y", ""}, {drive, "x\ty", ""}, {drive, `"x"`, ""}, {drive, `x?`, ""}, {drive, "x\xe9", ""},
	} {
		at, _, err := start(tc.base, tc.name)
		if at != tc.want || (tc.want == "") != errors.Is(err, ErrShare) {
			t.Errorf("%q from %s: got %q and %v, want %q", tc.name, tc.base, at, err, tc.want)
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
		"in a folder not there":      {files: repo(map[string]string{"r/.git/objects/info/alternates": "../../../gone\n"})},
		"from a further folder":      {files: repo(map[string]string{"r/.git/objects/info/alternates": "../../../evil\n", "evil/info/alternates": "../r\n"})},
		"in a long list":             {files: repo(map[string]string{"r/.git/objects/info/alternates": strings.Repeat("../../../evil\n", 101)})},
		"for more objects, in turn":  {files: repo(map[string]string{"r/.git/objects/info/alternates": "../../../evil\n", "evil/info/alternates": share + "\n"})},
		"in quotes":                  {files: repo(map[string]string{"r/.git/objects/info/alternates": "\"/" + `\057` + "corp.test/team\"\n"})},
		"a space after the name":     {files: repo(map[string]string{"r/.git/commondir": "../../evil \n"})},
		"dots after the name":        {files: repo(map[string]string{"r/.git/objects/info/alternates": "../../../evil...\n"})},
		"in the folder of a link":    {files: repo(map[string]string{"evil/info/alternates": share + "\n"}), links: map[string]string{"r/.git/objects/info": "evil/info"}},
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

// TestFollow_LinkToShare needs the right to make a link, which not every account
// has.
func TestFollow_LinkToShare(t *testing.T) {
	root := t.TempDir()
	if err := os.Symlink(`\\corp.test\team`, filepath.Join(root, "link")); err != nil {
		t.Skip("this account cannot make a link")
	}
	for _, name := range []string{"link", "link/x", "./link/../x"} {
		if got, err := follow(root, name); !errors.Is(err, ErrShare) {
			t.Errorf("%s: got %q and %v", name, got, err)
		}
	}
}
