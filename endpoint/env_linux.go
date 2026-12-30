//go:build linux

package endpoint

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// LocalEnv describes this machine.
func LocalEnv() (Env, error) {
	e, err := baseEnv()
	if err != nil {
		return Env{}, err
	}
	e.Elevated = os.Geteuid() == 0
	e.Processes = linuxProcesses
	e.AdminOnly = adminOnly
	return e, nil
}

// linuxProcesses lists processes from /proc: the name from comm and the
// program path from the exe link. Never cmdline or environ.
func linuxProcesses() ([]Process, error) {
	ents, err := os.ReadDir("/proc")
	if err != nil {
		return nil, err
	}
	var out []Process
	for _, de := range ents {
		if _, err := strconv.Atoi(de.Name()); err != nil {
			continue
		}
		dir := filepath.Join("/proc", de.Name())
		comm, err := os.ReadFile(filepath.Join(dir, "comm"))
		if err != nil {
			continue // the process ended, or is hidden
		}
		p := Process{Name: strings.TrimRight(string(comm), "\n")}
		if exe, err := os.Readlink(filepath.Join(dir, "exe")); err == nil {
			p.Path = strings.TrimSuffix(exe, " (deleted)")
		}
		if p.Name != "" {
			out = append(out, p)
		}
	}
	return out, nil
}
