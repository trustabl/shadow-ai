package state

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/trustabl/shadow-ai/internal/finalpath"
)

// ResolveDir gives the folder that the state files of dir are in.
//
// Windows gives an app that is installed as a package its own copy of each new
// folder in AppData. A program that such an app starts makes the state folder
// in that copy. Once the user has run the program outside the app too, the
// folder is in both places, and Windows sends each file of dir that the copy
// holds there. os.Root refuses to be sent anywhere, so the folder to open is
// then the copy itself.
//
// Only that exact copy is taken for dir. When no file is in it, dir is given
// back as it is, and Open refuses a file that leads anywhere else. When one file
// is in the copy and the other is not, the error wraps ErrPackaged: either
// folder alone would seem to have lost what the other one holds.
func ResolveDir(dir string) (string, error) {
	below, ok := belowAppData(dir)
	if !ok {
		return dir, nil
	}
	local, err := os.UserCacheDir() // %LocalAppData%
	if err != nil {
		return dir, nil
	}
	if local, err = finalpath.Of(local); err != nil {
		return dir, nil
	}
	private, elsewhere := "", false
	for _, name := range []string{lockName, stateName} {
		path := filepath.Join(dir, name)
		if _, err := os.Lstat(path); errors.Is(err, fs.ErrNotExist) {
			continue
		}
		file, err := finalpath.Of(path) // fails for a link that leads nowhere
		at := ""
		if err == nil {
			at = packagedCopy(local, below, name, file)
		}
		switch {
		case at == "":
			elsewhere = true
		case private == "":
			private = at
		case !strings.EqualFold(at, private):
			elsewhere = true
		}
	}
	switch {
	case private == "":
		return dir, nil
	case elsewhere:
		return "", fmt.Errorf("%w: %s", ErrPackaged, dir)
	}
	return private, nil
}

// sentAway reports whether err says that Windows sends a file of dir to
// another folder. ResolveDir cannot see that for a file that is not there yet.
func sentAway(dir string, err error) bool {
	_, ok := belowAppData(dir)
	return ok && errors.Is(err, syscall.ELOOP)
}

// belowAppData gives the path of dir below %AppData%. It reports false for a
// folder that is not in there.
func belowAppData(dir string) (string, bool) {
	appData, err := os.UserConfigDir() // %AppData%
	if err != nil || dir == "" {
		return "", false
	}
	if dir, err = filepath.Abs(dir); err != nil {
		return "", false
	}
	below, err := filepath.Rel(appData, dir)
	return below, err == nil && filepath.IsLocal(below)
}

// packagedCopy gives the folder of file when file is the file name in an app's
// own copy of the folder below, a path below %AppData%. It is empty for any
// other file. local is %LocalAppData%.
func packagedCopy(local, below, name, file string) string {
	rel, err := filepath.Rel(local, file)
	if err != nil {
		return ""
	}
	steps := strings.SplitN(rel, `\`, 3) // Packages, the folder of the app, the rest
	if len(steps) != 3 || !strings.EqualFold(steps[0], "Packages") ||
		!strings.EqualFold(steps[2], filepath.Join("LocalCache", "Roaming", below, name)) {
		return ""
	}
	return filepath.Dir(file)
}
