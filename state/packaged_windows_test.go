package state

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestPackagedCopy(t *testing.T) {
	const (
		local = `D:\Home\dana\Local`
		below = `trustabl-discover`
		dir   = local + `\Packages\App_1234\LocalCache\Roaming\trustabl-discover`
	)
	cases := []struct {
		name, file, want string
	}{
		{"the copy", dir + `\state.lock`, dir},
		{"another case", `d:\home\DANA\local\packages\App_1234\localcache\ROAMING\trustabl-discover\state.lock`,
			`d:\home\DANA\local\packages\App_1234\localcache\ROAMING\trustabl-discover`},
		{"the normal folder", `D:\Home\dana\Roaming\trustabl-discover\state.lock`, ""},
		{"another file", dir + `\state.json`, ""},
		{"another folder below Roaming", local + `\Packages\App_1234\LocalCache\Roaming\other\state.lock`, ""},
		{"a folder deeper", dir + `\more\state.lock`, ""},
		{"no app folder", local + `\Packages\LocalCache\Roaming\trustabl-discover\state.lock`, ""},
		{"two app folders", local + `\Packages\App_1234\more\LocalCache\Roaming\trustabl-discover\state.lock`, ""},
		{"the copy of Local", local + `\Packages\App_1234\LocalCache\Local\trustabl-discover\state.lock`, ""},
		{"not in Packages", local + `\Other\App_1234\LocalCache\Roaming\trustabl-discover\state.lock`, ""},
		{"another user", `D:\Home\eve\Local\Packages\App_1234\LocalCache\Roaming\trustabl-discover\state.lock`, ""},
		{"a share", `\\host\d\Home\dana\Local\Packages\App_1234\LocalCache\Roaming\trustabl-discover\state.lock`, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assertEqual(t, c.want, packagedCopy(local, below, "state.lock", c.file), "folder")
		})
	}
	deep := local + `\Packages\App_1234\LocalCache\Roaming\a\b`
	assertEqual(t, deep, packagedCopy(local, `a\b`, "state.json", deep+`\state.json`), "folder two steps down")
}

// appData makes a temporary AppData with a state folder in it, and an app's own
// copy of that folder.
func appData(t *testing.T) (dir, private string) {
	t.Helper()
	base := t.TempDir()
	roaming, local := filepath.Join(base, "Roaming"), filepath.Join(base, "Local")
	t.Setenv("AppData", roaming)
	t.Setenv("LocalAppData", local)
	dir = filepath.Join(roaming, "trustabl-discover")
	private = filepath.Join(local, "Packages", "App_1234", "LocalCache", "Roaming", "trustabl-discover")
	requireNoError(t, os.MkdirAll(dir, 0o700))
	requireNoError(t, os.MkdirAll(private, 0o700))
	return dir, private
}

// link makes a link that stands in for a file that Windows sends elsewhere.
func link(t *testing.T, target, path string) {
	t.Helper()
	if err := os.Symlink(target, path); err != nil {
		t.Skipf("this user may not make symlinks: %v", err)
	}
}

func TestResolveDir_LeavesOtherFoldersAlone(t *testing.T) {
	dir, _ := appData(t)
	for _, d := range []string{dir, filepath.Join(dir, "not", "there"), t.TempDir(), "relative", ""} {
		got, err := ResolveDir(d)
		requireNoError(t, err)
		assertEqual(t, d, got, "folder")
	}
	requireNoError(t, os.WriteFile(filepath.Join(dir, lockName), nil, 0o600))
	got, err := ResolveDir(dir)
	requireNoError(t, err)
	assertEqual(t, dir, got, "folder with a lock")
}

func TestResolveDir_KeepsFirstSeenInThePackagedCopy(t *testing.T) {
	dir, private := appData(t)
	s, err := Open(private)
	requireNoError(t, err)
	_, err = s.IdentifyAgents(day(0), []Record{rec(sigKey)})
	requireNoError(t, err)
	requireNoError(t, s.Save())
	requireNoError(t, s.Close())
	link(t, filepath.Join(private, lockName), filepath.Join(dir, lockName))
	link(t, filepath.Join(private, stateName), filepath.Join(dir, stateName))

	got, err := ResolveDir(dir)
	requireNoError(t, err)
	s, err = Open(got)
	requireNoError(t, err)
	defer s.Close()
	agents, err := s.IdentifyAgents(day(5), []Record{rec(sigKey)})
	requireNoError(t, err)
	assertTime(t, day(0), agents[0].FirstSeen, "first seen")
	requireNoError(t, s.Save())
}

func TestResolveDir_RefusesAnyOtherLink(t *testing.T) {
	for _, name := range []string{lockName, stateName} {
		t.Run(name, func(t *testing.T) {
			dir, private := appData(t)
			other := filepath.Join(filepath.Dir(private), "other")
			requireNoError(t, os.Mkdir(other, 0o700))
			target := filepath.Join(other, name)
			requireNoError(t, os.WriteFile(target, []byte("{}"), 0o600))
			link(t, target, filepath.Join(dir, name))

			got, err := ResolveDir(dir)
			requireNoError(t, err)
			assertEqual(t, dir, got, "folder")
			if s, err := Open(got); err == nil {
				s.Close()
				t.Fatal("the link was followed")
			}
			data, err := os.ReadFile(target)
			requireNoError(t, err)
			assertEqual(t, "{}", string(data), "the file the link leads to")
		})
	}
}

// Going on in either folder would lose sight of what the other one holds.
func TestResolveDir_RefusesASplitFolder(t *testing.T) {
	for _, away := range []string{lockName, stateName} {
		t.Run(away, func(t *testing.T) {
			dir, private := appData(t)
			for _, name := range []string{lockName, stateName} {
				if name == away {
					requireNoError(t, os.WriteFile(filepath.Join(private, name), nil, 0o600))
					link(t, filepath.Join(private, name), filepath.Join(dir, name))
				} else {
					requireNoError(t, os.WriteFile(filepath.Join(dir, name), nil, 0o600))
				}
			}
			if got, err := ResolveDir(dir); !errors.Is(err, ErrPackaged) {
				t.Errorf("got %s and %v, want ErrPackaged", got, err)
			}
		})
	}
}

func TestResolveDir_RefusesALinkThatLeadsNowhere(t *testing.T) {
	dir, private := appData(t)
	requireNoError(t, os.WriteFile(filepath.Join(private, lockName), nil, 0o600))
	link(t, filepath.Join(private, lockName), filepath.Join(dir, lockName))
	link(t, filepath.Join(t.TempDir(), "gone"), filepath.Join(dir, stateName))
	if got, err := ResolveDir(dir); !errors.Is(err, ErrPackaged) {
		t.Errorf("got %s and %v, want ErrPackaged", got, err)
	}
}

// The lock is not there yet, so only opening it tells that it is sent away.
func TestOpen_SaysWhyTheLockIsSentAway(t *testing.T) {
	dir, _ := appData(t)
	link(t, lockName, filepath.Join(dir, lockName)) // os.Root gives the same error for a link to itself
	got, err := ResolveDir(dir)
	requireNoError(t, err)
	s, err := Open(got)
	if err == nil {
		s.Close()
	}
	if !errors.Is(err, ErrPackaged) {
		t.Errorf("got %v, want ErrPackaged", err)
	}
}
