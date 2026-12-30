package endpoint

import (
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/trustabl/shadow-ai/endpoint/internal/winreg"
)

// Home is one account's home folder.
type Home struct {
	Account string // folder name of the home
	Path    string // machine path
	SID     string // Windows profile SID, "" elsewhere
	Person  bool   // false for root's home
	// Unloaded is true for a Windows account whose registry the scan could not read,
	// as when it is not signed in.
	Unloaded bool
	Owner    OwnerClaim // filled by the scan (owner rules 2 and 7)
}

// Process is one running process. Only the name, the program path and the
// account that runs it are ever read, never the command line or the
// environment.
type Process struct {
	Name string
	Path string // a machine path, or "" when it could not be read
	SID  string // Windows: the SID of the account that runs it; "" elsewhere or when it could not be read
}

// Env describes the machine the scan runs on. Every OS call sits behind it,
// so the readers run against fixture trees on any OS.
// Kernel files under /proc and /sys are read directly, not through the
// root folder or safefs, because no user can change them (and
// /proc/<pid>/exe is a link by design).
type Env struct {
	OS           string // "darwin", "linux", "windows"
	Root         string // OS folder the machine paths sit under; "" for this machine
	Elevated     bool
	Current      Home
	Hostname     string
	SystemDrive  string // Windows, "C:"
	ProgramFiles string // Windows machine path, "C:/Program Files"
	ProgramData  string // Windows machine path, "C:/ProgramData"
	Registry     winreg.Reader
	Processes    func() ([]Process, error)
	Firmware     func() (serial, uuid string, err error) // Windows, and macOS without the serial; nil elsewhere

	// AdminOnly reports whether only an administrator can change the file, or
	// what is in the folder, at a path of this machine. nil says yes to every
	// path, because a fixture's files have no such owner.
	AdminOnly func(path string) (bool, error)
}

// baseEnv fills the parts every OS shares.
func baseEnv() (Env, error) {
	u, err := user.Current()
	if err != nil {
		return Env{}, err
	}
	host, _ := os.Hostname()
	account := u.Username
	if i := strings.LastIndexAny(account, `\/`); i >= 0 {
		account = account[i+1:]
	}
	home := u.HomeDir
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	return Env{
		OS:       runtime.GOOS,
		Hostname: host,
		Current: Home{
			Account: account,
			Path:    filepath.ToSlash(home),
			Person:  u.Uid != "0",
		},
	}, nil
}
