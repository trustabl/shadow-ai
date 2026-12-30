package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zalando/go-keyring"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/detect"
	"github.com/trustabl/shadow-ai/detect/detecttest"
	"github.com/trustabl/shadow-ai/endpoint"
	"github.com/trustabl/shadow-ai/signatures"
)

func TestMain(m *testing.M) {
	keyring.MockInit()
	// The endpoint scan's test status depends on the system. The tests read it
	// as it is on Linux, so no expected output depends on the system that runs
	// them. A test of another system says so with useOS.
	hostOS = "linux"
	os.Exit(m.Run())
}

// testDeps gives deps with a fake machine, an in-memory keychain, a terminal
// that is off and a temporary state folder.
func testDeps(t *testing.T, reg *connector.Registry, m detecttest.Machine) deps {
	t.Helper()
	dir := t.TempDir()
	kr := detecttest.MockKeyring(t)
	return deps{
		registry: func() (*connector.Registry, error) { return reg, nil },
		machine:  func() detect.Machine { return m.Machine() },
		keyring:  func(bool) detect.Keyring { return kr },
		terminal: func(io.Writer) detect.Terminal {
			return &detecttest.Terminal{Off: true}
		},
		stateDir: func() (string, error) { return dir, nil },
		endpoint: func() (endpoint.Env, error) { return endpoint.Env{}, errors.New("no machine in tests") },
		// A path that does not exist, so no Analyzer on this machine runs.
		analyzer:   filepath.Join(t.TempDir(), "no-analyzer"),
		inWorkTree: func(string) bool { return false },
		runID:      func() (string, error) { return strings.Repeat("ab", 16), nil },
		sleep:      func(ctx context.Context, _ time.Duration) error { return ctx.Err() },
	}
}

// runDeps runs the command three days after the built-in bundle's date.
func runDeps(d deps, args ...string) (int, string, string) {
	return runDepsAt(3, d, args...)
}

func runDepsAt(days int, d deps, args ...string) (int, string, string) {
	b, err := signatures.Embedded()
	if err != nil {
		panic(err)
	}
	date, _ := time.Parse("2006-01-02", b.Version)
	now := date.AddDate(0, 0, days)
	var stdout, stderr bytes.Buffer
	code := runWith(args, &stdout, &stderr, func() time.Time { return now }, d)
	return code, stdout.String(), stderr.String()
}
