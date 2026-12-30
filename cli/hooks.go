package cli

import (
	"context"
	"io"
	"time"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/detect"
	"github.com/trustabl/shadow-ai/endpoint"
)

// Hooks replaces what a run reads from the machine and the network, for
// tests and programs that embed the command. A nil or zero field keeps the
// real one.
type Hooks struct {
	Now             func() time.Time
	Registry        func() (*connector.Registry, error)
	Machine         func() detect.Machine
	Keyring         func(interactive bool) detect.Keyring
	Terminal        func(w io.Writer) detect.Terminal
	StateDir        func() (string, error)
	Endpoint        func() (endpoint.Env, error)
	MachineDeadline time.Duration
	MachineClock    func() time.Time
	Analyzer        string
	RunID           func() (string, error)
	Client          *connector.ClientOptions
	Endpoints       map[string]string
	Hosts           []string
	Sleep           func(ctx context.Context, d time.Duration) error
	// Stdin is what the mcp command answers.
	Stdin io.Reader
}

// RunWith runs args with h and returns the exit code. It does not call
// os.Exit and changes no global state.
func RunWith(args []string, stdout, stderr io.Writer, h Hooks) int {
	d := defaultDeps()
	if h.Registry != nil {
		d.registry = h.Registry
	}
	if h.Machine != nil {
		d.machine = h.Machine
	}
	if h.Keyring != nil {
		d.keyring = h.Keyring
	}
	if h.Terminal != nil {
		d.terminal = h.Terminal
	}
	if h.StateDir != nil {
		d.stateDir = h.StateDir
	}
	if h.Endpoint != nil {
		d.endpoint = h.Endpoint
	}
	if h.MachineDeadline != 0 {
		d.machineDeadline = h.MachineDeadline
	}
	if h.MachineClock != nil {
		d.machineClock = h.MachineClock
	}
	if h.Analyzer != "" {
		d.analyzer = h.Analyzer
	}
	if h.RunID != nil {
		d.runID = h.RunID
	}
	if h.Client != nil {
		d.client = h.Client
	}
	if h.Endpoints != nil {
		d.endpoints = h.Endpoints
	}
	if h.Hosts != nil {
		d.hosts = h.Hosts
	}
	if h.Sleep != nil {
		d.sleep = h.Sleep
	}
	if h.Stdin != nil {
		d.stdin = h.Stdin
	}
	now := h.Now
	if now == nil {
		now = time.Now
	}
	return runWith(args, stdout, stderr, now, d)
}
