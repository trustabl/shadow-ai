package repos

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connector/connectortest"
	"github.com/trustabl/shadow-ai/signatures"
)

// fakeClock is a clock a test moves by hand. It is safe to use from the
// goroutines of a test server.
type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

// newFakeClock starts a clock at t.
func newFakeClock(t time.Time) *fakeClock { return &fakeClock{now: t} }

// Now is the clock's time.
func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// Advance moves the clock forward by d.
func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// Sleep moves the clock forward by d without waiting, and returns the error
// of ctx.
func (c *fakeClock) Sleep(ctx context.Context, d time.Duration) error {
	c.Advance(d)
	return ctx.Err()
}

// routedTransport starts a test server that runs h, closed when the test ends.
// The transport it returns sends every request, whatever its scheme and host,
// to that server, and keeps the path, query and headers.
func routedTransport(t *testing.T, h http.Handler) http.RoundTripper {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	inner := srv.Client().Transport
	return roundTripFunc(func(r *http.Request) (*http.Response, error) {
		out := r.Clone(r.Context())
		out.URL.Scheme = "http"
		out.URL.Host = srv.Listener.Addr().String()
		return inner.RoundTrip(out)
	})
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// routedClient is a client for tests whose requests all go to a server that
// runs h.
func routedClient(t *testing.T, h http.Handler) *connector.Client {
	t.Helper()
	o := connectortest.Options()
	o.Transport = routedTransport(t, h)
	return connector.NewClient(o)
}

// fakeRepo describes a repository for the fake provider servers. Branch ""
// means main. FullName, when set, is the name the fake answers with in place
// of the one it would build. Size is in bytes; 0 means a small size that is
// not zero, unless Empty is set.
type fakeRepo struct {
	Name, Project, Branch, FullName string
	Files                           map[string]string
	Size                            int64
	Archived, Disabled, Empty       bool
	// SizeZero lists a repo that holds files with a size of 0, as a new repo
	// can read.
	SizeZero bool
	// NoMain lists a Bitbucket repo with no main branch at all.
	NoMain bool
	// SecretScanning is the status GitHub gives its secret scanning. "" is what
	// a caller who is not an admin of the repo gets: nothing.
	SecretScanning string
}

// passInput is the input of one pass: the given settings, credential,
// endpoints and client, the fixed test time, the embedded signatures, an empty
// run view and a log that discards. A nil client is a plain test client.
func passInput(t *testing.T, settings, credential, endpoints map[string]string, client *connector.Client) connector.Input {
	t.Helper()
	b, err := signatures.Embedded()
	if err != nil {
		t.Fatalf("signatures: %v", err)
	}
	if client == nil {
		client = connectortest.Client()
	}
	return connector.Input{
		Settings:   settings,
		Credential: credential,
		Endpoints:  endpoints,
		Now:        connectortest.Now,
		Client:     client,
		Signatures: b,
		Run:        connectortest.View{},
		Log:        slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
}
