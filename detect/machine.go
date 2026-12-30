package detect

import (
	"context"
	"log/slog"
	"path/filepath"
	"strings"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/pseudonym"
)

// collectorToken is the variable that holds the collector's own token. No
// connector may read it.
const collectorToken = "TRUSTABL_COLLECTOR_TOKEN"

// Machine is what detection reads. Every func may be nil, which reads as
// absent.
type Machine struct {
	GOOS, Home string
	// Elevated is true when the tool runs as root, as SYSTEM or elevated.
	Elevated bool
	Getenv   func(string) (string, bool)
	LookPath func(string) (string, error)
	// Exists reports whether a file exists. It reads nothing, and it
	// reports a link as present: the readers refuse to read one.
	Exists func(path string) bool
	// ReadFile reads a small file. The file itself is never a link; folders
	// on the way may be.
	ReadFile func(path string) ([]byte, error)
	Run      func(ctx context.Context, name string, args ...string) ([]byte, error)
	// Apps lists installed application names.
	Apps func() ([]string, error)
	// Processes lists running process names.
	Processes func() ([]string, error)
}

// VarPrefix is the start of every variable that belongs to the connector
// with this id: TRUSTABL_<ID>_.
func VarPrefix(id string) string {
	return "TRUSTABL_" + strings.ToUpper(strings.ReplaceAll(id, "-", "_")) + "_"
}

// Env is the connector.Env for the connector with this id. Its variables hide
// every one that starts with VarPrefix(id), the collector token and the key of
// the stand-ins, so a connector cannot read what detect reads for it.
func (m Machine) Env(id string, client *connector.Client, log *slog.Logger) connector.Env {
	prefix := VarPrefix(id)
	env := connector.Env{GOOS: m.GOOS, Home: m.Home, Client: client, Log: log}
	if m.Getenv != nil {
		env.Vars = func(key string) (string, bool) {
			up := strings.ToUpper(key)
			if strings.HasPrefix(up, prefix) || up == collectorToken || up == pseudonym.KeyVariable {
				return "", false
			}
			return m.Getenv(key)
		}
	}
	env.Path = m.LookPath
	env.Files = m.ReadFile
	env.Commands = m.Run
	return env
}

// processKey is a name as the kernel lists it: lower case, no .exe, and cut
// to the length the kernel keeps (15 bytes on linux, 16 on darwin).
func processKey(goos, name string) string {
	name = strings.TrimSuffix(strings.ToLower(name), ".exe")
	limit := 0
	switch goos {
	case "linux":
		limit = 15
	case "darwin":
		limit = 16
	}
	if limit > 0 && len(name) > limit {
		name = name[:limit]
	}
	return name
}

// list is a list read on first need, once.
type list struct {
	read  bool
	items []string
	err   error
}

func (l *list) get(f func() ([]string, error)) ([]string, bool) {
	if !l.read {
		l.read = true
		if f != nil {
			l.items, l.err = f()
		} else {
			l.err = connector.ErrUnavailable
		}
	}
	return l.items, l.err == nil
}

// prober checks probes against a machine. It is not safe for concurrent use.
type prober struct {
	m     Machine
	apps  list
	procs list
}

func newProber(m Machine) *prober { return &prober{m: m} }

// match returns the probes that match, in the order given.
func (p *prober) match(probes []connector.Probe) []connector.Probe {
	var out []connector.Probe
	for _, pr := range probes {
		if p.matches(pr) {
			out = append(out, pr)
		}
	}
	return out
}

func (p *prober) matches(pr connector.Probe) bool {
	if pr.OS != "" && pr.OS != p.m.GOOS {
		return false
	}
	switch pr.Kind {
	case connector.ProbeCommand:
		if p.m.LookPath == nil {
			return false
		}
		_, err := p.m.LookPath(pr.Name)
		return err == nil
	case connector.ProbeFile:
		return p.fileExists(pr.Name)
	case connector.ProbeEnv:
		if p.m.Getenv == nil {
			return false
		}
		v, ok := p.m.Getenv(pr.Name)
		return ok && strings.TrimSpace(v) != ""
	case connector.ProbeApp:
		apps, ok := p.apps.get(p.m.Apps)
		if !ok {
			return false
		}
		want := strings.ToLower(pr.Name)
		for _, a := range apps {
			a = strings.ToLower(a)
			if a == want || strings.HasPrefix(a, want+" ") {
				return true
			}
		}
		return false
	case connector.ProbeProcess:
		procs, ok := p.procs.get(p.m.Processes)
		if !ok {
			return false
		}
		want := processKey(p.m.GOOS, pr.Name)
		for _, n := range procs {
			if processKey(p.m.GOOS, n) == want {
				return true
			}
		}
		return false
	}
	return false
}

func (p *prober) fileExists(name string) bool {
	if p.m.Exists == nil {
		return false
	}
	var path string
	switch {
	case strings.HasPrefix(name, "~/"):
		if p.m.Home == "" {
			return false
		}
		path = filepath.Join(p.m.Home, filepath.FromSlash(name[2:]))
	case strings.HasPrefix(name, "/"):
		if p.m.GOOS == "windows" {
			return false
		}
		path = filepath.FromSlash(name)
	default:
		return false
	}
	return p.m.Exists(path)
}
