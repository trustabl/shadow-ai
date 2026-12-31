package detect

import (
	"os"
	"os/exec"
	"runtime"
	"time"
)

const (
	maxFileBytes     = 1 << 20
	programTimeout   = 15 * time.Second
	programWait      = 2 * time.Second // for output that is still held open after that
	maxProgramOutput = 1 << 20
)

// OS is the machine this program runs on.
func OS() Machine {
	home, err := os.UserHomeDir()
	if err != nil {
		home = ""
	}
	return Machine{
		GOOS:     runtime.GOOS,
		Home:     home,
		Elevated: elevated(),
		Getenv:   os.LookupEnv,
		LookPath: exec.LookPath,
		Exists: func(path string) bool {
			_, err := os.Lstat(path)
			return err == nil
		},
		ReadFile:  func(path string) ([]byte, error) { return readSmallFile(path, maxFileBytes) },
		Run:       runProgram,
		Apps:      func() ([]string, error) { return listApps(home) },
		Processes: listProcesses,
	}
}
