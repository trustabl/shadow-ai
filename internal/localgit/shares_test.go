package localgit

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// writeRepo makes a folder with the files given by path.
func writeRepo(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, text := range files {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestNamesShare(t *testing.T) {
	for name, tc := range map[string]struct {
		files map[string]string
		want  bool
	}{
		"a repo with nothing special": {map[string]string{
			".git/config": "[core]\n\trepositoryformatversion = 0\n\tbare = false\n" +
				"[remote \"origin\"]\n\turl = https://corp.test/app.git\n\tfetch = +refs/heads/*:refs/remotes/origin/*\n"}, false},
		"no repo": {map[string]string{"agent.py": "x"}, false},

		"a setting": {map[string]string{
			".git/config": "[core]\n\tworktree = //corp.test/share\n"}, true},
		"a setting with backslashes": {map[string]string{
			".git/config": `[core] worktree = \\\\corp.test\\share`}, true},
		"a setting in quotes": {map[string]string{
			".git/config": "[mailmap]\nfile = \"/\"/corp.test/share\n"}, true},
		"a setting on two lines": {map[string]string{
			".git/config": "[mailmap]\nfile = /\\\n/corp.test/share\n"}, true},
		"a setting at the end of the file": {map[string]string{
			".git/config": "[mailmap]\nfile = //corp.test/share\\"}, true},
		"a device path": {map[string]string{
			".git/config": "[mailmap]\nfile = /??/UNC/corp.test/share\n"}, true},
		"a path that may be missing": {map[string]string{
			".git/config": "[mailmap]\nfile = :(optional)//corp.test/share\n"}, true},
		"a setting of one work tree": {map[string]string{
			".git/config.worktree": "[mailmap]\nfile = //corp.test/share\n"}, true},
		"a setting after a folder of git's own": {map[string]string{
			".git/config": "[mailmap]\nfile = %(prefix)///corp.test/share\n"}, true},
		"a setting after the kind of storage": {map[string]string{
			".git/config": "[extensions]\nrefStorage = files:////corp.test/share\n"}, true},
		"settings with two slashes that name no share": {map[string]string{
			".git/config": "[branch \"main\"]\nremote = https://corp.test/app//main.git\n" +
				"[user]\nsigningKey = ssh-ed25519 AAAA//corp+//x\n[core]\nsshCommand = C:/tools//ssh.exe\n"}, false},
		"a setting before any section": {map[string]string{
			".git/config": "insteadOf = x\n"}, false},
		"a comment": {map[string]string{
			".git/config": "[core]\n# worktree = //corp.test/share\n\tbare = false ; //corp.test/share\n"}, false},

		"an include": {map[string]string{
			".git/config": "[include]\npath = //corp.test/share\n"}, true},
		"an include with a condition": {map[string]string{
			".git/config": "[includeIf \"gitdir:**\"]\npath = //corp.test/share\n"}, true},
		"an include of a file that names one": {map[string]string{
			".git/config": "[include]\npath = ../more ; then this\n",
			"more":        "[include]\npath = sub/last\n",
			"sub/last":    "[mailmap]\nfile = //corp.test/share\n"}, true},
		"an include of a file with nothing special": {map[string]string{
			".git/config": "[include]\npath = ../more\n",
			"more":        "[alias]\nst = status\n"}, false},
		"an include of a file that is not there": {map[string]string{
			".git/config": "[include]\npath = ../gone\n"}, false},
		// GitHub's checkout writes this on Windows too.
		"an include from the root of the drive": {map[string]string{
			".git/config": "[includeIf \"gitdir:/github/workspace/.git\"]\npath = /github/runner_temp/gone\n"}, false},
		// An older git takes this from its own folder.
		"an include from above the root": {map[string]string{
			".git/config": "[include]\npath = /../gone\n"}, true},
		"an include from a folder of git's own": {map[string]string{
			".git/config": "[include]\npath = %(prefix)/gone\n"}, true},
		"an include from a home folder": {map[string]string{
			".git/config": "[include]\npath = ~/gone\n"}, true},
		"an include with a name that is not UTF-8": {map[string]string{
			".git/config": "[include]\npath = ../more\xe9\n",
			"more\ufffd":  "[alias]\nst = status\n"}, true},
		"an include of itself": {map[string]string{
			".git/config": "[include]\npath = config\n"}, true},
		"an include of a file that git also reads as another": {map[string]string{
			".git/config":                  "[includeIf \"gitdir:/no/\"]\npath = objects/info/alternates\n",
			".git/objects/info/alternates": "//corp.test/share\n"}, true},
		"more text than a repo has": {map[string]string{
			".git/config": "[include]\npath = ../more\npath = ../more\n",
			"more":        strings.Repeat("# more\n", 100_000)}, true},
		"an include from the folder of its drive": {map[string]string{
			".git/config": "[include]\npath = C:more\n"}, true},

		"a remote": {map[string]string{
			".git/config": "[remote \"origin\"]\nurl = //corp.test/share/app.git\npushurl = //corp.test/share/app.git\n" +
				"[url \"https://corp.test/\"]\ninsteadOf = //corp.test/share/\n"}, false},
		"a remote git gets objects from": {map[string]string{
			".git/config": "[remote \"origin\"]\nurl = //corp.test/share/app.git\npromisor = true\n"}, true},
		"a remote git gets objects from, by its filter": {map[string]string{
			".git/config": "[remote \"origin\"]\nurl = //corp.test/share/app.git\npartialCloneFilter = blob:none\n"}, true},
		"a remote git gets objects from, by a rule": {map[string]string{
			".git/config": "[remote \"origin\"]\nurl = q:/corp.test/share/app.git\npromisor = true\n" +
				"[url \"/\"]\ninsteadOf = q:\n"}, true},
		"a remote git gets objects from, by a rule with no name": {map[string]string{
			".git/config": "[remote \"origin\"]\nurl = q://corp.test/share/app.git\npromisor = true\n" +
				"[url \"\"]\ninsteadOf = q:\n"}, true},
		"a remote git gets objects from, by a rule that gives an address": {map[string]string{
			".git/config": "[remote \"origin\"]\nurl = git@corp.test:app.git\npromisor = true\n" +
				"[url \"https://corp.test/\"]\ninsteadOf = git@corp.test:\n"}, false},

		"a .git file": {map[string]string{
			".git": "gitdir: //corp.test/share\n"}, true},
		"a .git file that names a folder here": {map[string]string{
			".git":        "gitdir: main/x\n",
			"main/x/HEAD": "ref: refs/heads/main\n"}, false},
		"the folder a .git file names": {map[string]string{
			".git":          "gitdir: main/x\r\n",
			"main/x/config": "[mailmap]\nfile = //corp.test/share\n"}, true},
		// To git, the name ends at the zero byte.
		"the folder a .git file names, with a zero byte": {map[string]string{
			".git":          "gitdir: main/x\x00y\n",
			"main/x/config": "[mailmap]\nfile = //corp.test/share\n"}, true},
		"the main folder of a work tree": {map[string]string{
			".git":             "gitdir: main/x\n",
			"main/x/commondir": "//corp.test/share\n"}, true},
		"the config of the main folder": {map[string]string{
			".git":             "gitdir: main/x\n",
			"main/x/commondir": "../..\n",
			"config":           "[mailmap]\nfile = //corp.test/share\n"}, true},

		"other object folders": {map[string]string{
			".git/objects/info/alternates": "# one\n//corp.test/share\n"}, true},
		"other object folders, in quotes": {map[string]string{
			".git/objects/info/alternates": "\"\\057\\057corp.test/share\"\n"}, true},
		"other object folders of another": {map[string]string{
			".git/objects/info/alternates": "../../more\n",
			"more/info/alternates":         "//corp.test/share\n"}, true},
		"other object folders that are not there": {map[string]string{
			".git/objects/info/alternates": "../../gone\n"}, false},
		"other object folders in a circle": {map[string]string{
			".git/objects/info/alternates": "../objects\n"}, true},
		"other object folders here": {map[string]string{
			".git/objects/info/alternates": "../../more\n",
			"more/pack/none":               ""}, false},

		"a folder laid out like a .git folder": {map[string]string{
			"HEAD":   "ref: refs/heads/main\n",
			"config": "[mailmap]\nfile = //corp.test/share\n"}, true},
	} {
		t.Run(name, func(t *testing.T) {
			root := writeRepo(t, tc.files)
			if got := namesShare(root); got != tc.want {
				t.Errorf("got %v, want %v", got, tc.want)
			}
			// Git finds the same repo from a folder inside it.
			sub := filepath.Join(root, "a", "b")
			if err := os.MkdirAll(sub, 0o755); err != nil {
				t.Fatal(err)
			}
			if got := namesShare(sub); got != tc.want {
				t.Errorf("from a folder inside: got %v, want %v", got, tc.want)
			}
		})
	}
}

// TestOnShare_ItsOwnServer reads a repo that is itself on a share: the person
// named that server, so git may go there.
func TestOnShare_ItsOwnServer(t *testing.T) {
	for path, want := range map[string]bool{
		`\\files\repos\main\.git`:       false,
		"//FILES/repos/main/.git":       false,
		"//other/repos/main/.git":       true,
		`\\?\UNC\files\repos\main\.git`: true,
		"C:/repos/main/.git":            false,
		"../main/.git":                  false,
		"/home/dana/main/.git":          false,
		"https://corp.test//files/x":    false,
		`/\files\repos`:                 false,
		`\/other/repos`:                 true,
		":(optional)//other/repos":      true,
		":(optional)//files/repos":      false,
		`\??\UNC\files\repos\main\.git`: true,
		"//./UNC/files/repos/main/.git": true,
		"///other/repos/main/.git":      true,
		"%(prefix)///other/repos":       true,
		"%(prefix)///files/repos":       false,
		"files:////other/repos":         true,
		"files:////files/repos":         false,
		"files:///??/UNC/other/repos":   true,
		"https://other//repos":          false,
		"C:/repos//other/main":          false,
		"":                              false,
	} {
		f := finder{own: "files"}
		if got := f.onShare(path); got != want {
			t.Errorf("%s: got %v, want %v", path, got, want)
		}
	}
}

// TestSettings_AsGitReadsThem compares the config reader with git's own. A
// text it read in another way could hide a path from it.
func TestSettings_AsGitReadsThem(t *testing.T) {
	bin, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git is not installed")
	}
	for _, text := range []string{
		"",
		"[a]\nb = c\n",
		"[a]\nb = c",
		"\ufeff[a]\nb = c\n",
		"[a]\r\nb = c\r\nd=e\r\n",
		"[A.B]\nC = D\n",
		"[a \"B c\"]\nd = e\n",
		"[a \"b\\\"c\\\\d]\"] e = f\n",
		"[a]b=c\n[d]e=f\n",
		"[a]\nb\nc = \n",
		"[a]\nb = c d   e  \n",
		"[a]\nb = \" c \" d\n",
		"[a]\nb = c # d\ne = f;g\nh = \"i # j\"\n",
		"[a]\nb = c\\\n  d\n",
		"[a]\nb = \"c\\\nd\"\n",
		"[a]\nb = \\\\\\\"\\t\\n|\n",
		"[a]\nb = c \"\"\n",
		"[a]\nb = c\\",
		"[ \"x\"]\ny = z\n[a]\nb = c\n",
		"# d\n; e\n[a] ; f\nb = c\n",
		"[a]\nb-1 = c\n",
		// Git stops where it cannot read on, with what it read so far.
		"[a]\nb = c\nd = \\x\ne = f\n",
		"[a]\nb = c\nd = \"e\nf = g\n",
		"[a]\nb = c\n1 = d\ne = f\n",
		"[a]\nb = c\nd # e\nf = g\n",
		"[a]\nb = c\n[d \"e\nf\"]\ng = h\n",
		"[a]\nb = c\n[d\ne = f\n",
		"[a]\nb = c\n[]\ne = f\n",
	} {
		file := filepath.Join(t.TempDir(), "config")
		if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(bin, "config", "--file", file, "--null", "--list")
		cmd.Env = append(cleanEnv(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull)
		out, _ := cmd.Output()
		var got []string
		settings(text, func(key, value string) { got = append(got, key+"="+value) })
		var want []string
		for _, entry := range strings.SplitAfter(string(out), "\x00") {
			if entry, ok := strings.CutSuffix(entry, "\x00"); ok {
				key, value, _ := strings.Cut(entry, "\n")
				want = append(want, key+"="+value)
			}
		}
		if !slices.Equal(got, want) {
			t.Errorf("%q:\n got %q\nwant %q", text, got, want)
		}
	}
}

func TestCommand_RefusesRepoThatNamesShare(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("only Windows connects when a program opens such a path")
	}
	root := writeRepo(t, map[string]string{".git/config": "[core]\n\tworktree = //corp.test/share\n"})
	if _, err := Command(context.Background(), "git", root, "log"); !errors.Is(err, ErrShare) {
		t.Errorf("got %v, want ErrShare", err)
	}
}
