package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/zalando/go-keyring"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connector/connectortest"
	"github.com/trustabl/shadow-ai/detect"
	"github.com/trustabl/shadow-ai/detect/detecttest"
	"github.com/trustabl/shadow-ai/endpoint"
	"github.com/trustabl/shadow-ai/repos"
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
		// What doctor finds on a machine that has all it needs.
		findGit:       func(context.Context) repos.Git { return repos.Git{Found: true, Version: "2.51.0"} },
		checkAnalyzer: func(context.Context, string) (string, string) { return "0.1.24", "" },
		browsersKept:  func(string) ([]string, bool) { return nil, true },
		client: &connector.ClientOptions{
			Transport: noNetwork{},
			Sleep:     func(ctx context.Context, _ time.Duration) error { return ctx.Err() },
		},
	}
}

// noNetwork answers a test that asks a real service.
type noNetwork struct{}

func (noNetwork) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("a test has no network")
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

func planted() string { return "tok-" + strconv.Itoa(os.Getpid()) }

func tokenSpec() connector.Spec {
	return connector.Spec{
		Credentials: []connector.CredentialForm{
			{Name: "token", Fields: []connector.Field{{Name: "token", Required: true}}},
		},
	}
}

func fakeSource(id string, probes ...connector.Probe) *connectortest.Fake {
	f := connectortest.NewFake(id)
	f.Meta.Spec = tokenSpec()
	f.Meta.Probes = probes
	return f
}

func registryOf(t *testing.T, cs ...connector.Connector) *connector.Registry {
	t.Helper()
	reg, err := connector.NewRegistry(cs...)
	if err != nil {
		t.Fatal(err)
	}
	return reg
}

// threeSources are okta (app found, no credential), github (a borrowed CLI
// session) and slack (nothing found, tested live).
func threeSources(t *testing.T) *connector.Registry {
	okta := fakeSource("okta", connector.Probe{Kind: connector.ProbeApp, Name: "Okta Verify"})
	github := fakeSource("github", connector.Probe{Kind: connector.ProbeCommand, Name: "gh"})
	github.Meta.Roles = []connector.Role{connector.RoleFound, connector.RoleIdentity, connector.RoleAccess}
	github.DetectFunc = func(context.Context, connector.Env) (connector.Availability, error) {
		return connector.Availability{Detected: true, From: "gh auth token", Credential: map[string]string{"token": planted()}}, nil
	}
	slack := fakeSource("slack", connector.Probe{Kind: connector.ProbeApp, Name: "Slack"})
	slack.Meta.Tested = connector.Tested{Date: "2026-11-01", Tenant: connector.TenantTrial}
	return registryOf(t, okta, github, slack)
}

func machine() detecttest.Machine {
	return detecttest.Machine{GOOS: "linux", Home: "/home/dana", Path: map[string]string{"gh": "/usr/bin/gh"}, Apps: []string{"Okta Verify"}}
}

// untestedFootnote closes every list that holds an untested source.
const untestedFootnote = "Untested, use at your own risk: an untested source has never run against a real account. " +
	"Tell us how one went: discover feedback ID\n"
