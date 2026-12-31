package cli

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"runtime"
	"time"

	"github.com/trustabl/shadow-ai/code"
	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/detect"
	"github.com/trustabl/shadow-ai/endpoint"
	"github.com/trustabl/shadow-ai/report"
	"github.com/trustabl/shadow-ai/repos"
	"github.com/trustabl/shadow-ai/state"
)

// deps is what the commands read the world with. Tests replace it.
type deps struct {
	registry func() (*connector.Registry, error)
	machine  func() detect.Machine
	// keyring takes true when a person is at the terminal, which gets a
	// longer time limit.
	keyring  func(interactive bool) detect.Keyring
	terminal func(w io.Writer) detect.Terminal
	stateDir func() (string, error)

	// The rest are what a discovery run reads besides those.
	endpoint        func() (endpoint.Env, error)
	machineDeadline time.Duration    // zero: the scan's own limit
	machineClock    func() time.Time // the clock that limit runs on; nil: the real one
	analyzer        string           // empty: the Analyzer on PATH
	runID           func() (string, error)
	client          *connector.ClientOptions // nil: the real network
	endpoints       map[string]string
	hosts           []string
	sleep           func(ctx context.Context, d time.Duration) error // nil: waits on the clock
	inWorkTree      func(dir string) bool

	// What doctor looks at besides the folders and the keychain.
	findGit       func(ctx context.Context) repos.Git
	checkAnalyzer func(ctx context.Context, path string) (version, gap string)
	browsersKept  func(home string) (kept []string, there bool)

	stdin io.Reader // what the mcp command answers; nil: the real one
}

// defaultDeps is the real machine, keychain, terminal and state folder.
func defaultDeps() deps {
	return deps{
		registry: func() (*connector.Registry, error) {
			return builtIn(awsRolesOnly(runtime.GOOS, os.Lstat))
		},
		machine:    detect.OS,
		keyring:    osKeyring,
		terminal:   detect.OSTerminal,
		stateDir:   state.DefaultDir,
		endpoint:   func() (endpoint.Env, error) { return localEnv() },
		runID:      newRunID,
		inWorkTree: report.InWorkTree,

		findGit:       repos.FindGit,
		checkAnalyzer: code.CheckAnalyzer,
		browsersKept:  endpoint.BrowsersKept,
	}
}

// osKeyring is the OS keychain. A caller with a person at the terminal gets
// the long limit, so the person can answer an unlock dialog.
func osKeyring(interactive bool) detect.Keyring {
	if interactive {
		return detect.NewKeyring(detect.KeyringOptions{Timeout: detect.InteractiveTimeout})
	}
	return detect.OSKeyring()
}

// newRunID is 16 random bytes in hex.
func newRunID() (string, error) {
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return "", errors.New("could not make a run id")
	}
	return hex.EncodeToString(id[:]), nil
}
