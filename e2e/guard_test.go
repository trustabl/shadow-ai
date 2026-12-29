package e2e

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connectors/all"
)

// This file keeps the test binary off the network. Three hooks see the
// connections a run makes:
//
//   - http.DefaultTransport is replaced, before any client is built from it,
//     by a copy that uses no proxy and refuses every address but the fakes'.
//     The connectors' shared transport, the cluster client and the push all
//     start from it.
//   - net.DefaultResolver is replaced by one whose DNS server is in this
//     process. It answers every name "no such host", so no lookup leaves the
//     machine, whichever dialer asked.
//   - Every connector's Detect and Sync get a context that carries an
//     httptrace hook. The net package calls it for each lookup and each
//     connection made with that context, whichever dialer or transport makes
//     it, and whatever proxy settings that ignores.
//
// The third hook only watches. A connector with its own dialer, given an
// address as a number, still connects; the test fails afterwards. A program
// the run starts is outside all three. TestDialSites (sites_test.go) fails
// when the command gets a new place that can dial or start a program, so
// each one is checked against these hooks before it ships.

// guard is the one guard of this test binary.
var guard = &dialGuard{}

// errRefused is what a refused connection returns.
var errRefused = errors.New("e2e: the test guard refused this connection")

// dialGuard records every connection and lookup that is not to a fake.
type dialGuard struct {
	mu sync.Mutex
	// fakes are the addresses a connection may reach. Nil allows any loopback
	// address, which is how the other tests run.
	fakes map[string]bool
	seen  []dial
}

// dial is one connection or lookup the guard saw that was not to a fake.
type dial struct {
	By   string // the connector whose context made it, "" for the command
	Kind string // "connect" or "lookup"
	Addr string // host:port for a connection, the name for a lookup
	Hook string // "transport", "resolver" or "trace"
}

func (d dial) String() string {
	by := d.By
	if by == "" {
		by = "the command"
	}
	return fmt.Sprintf("%s %s by %s (seen by the %s hook)", d.Kind, d.Addr, by, d.Hook)
}

// byKey holds the id of the connector a context belongs to.
type byKey struct{}

func byOf(ctx context.Context) string {
	id, _ := ctx.Value(byKey{}).(string)
	return id
}

// installGuard puts the hooks in place. TestMain calls it before any test
// runs, so no client is built from the transport before it is replaced.
func installGuard() {
	std, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		panic("e2e: http.DefaultTransport is not an *http.Transport")
	}
	t := std.Clone()
	t.Proxy = nil // the address dialled is the host's own
	d := &net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}
	t.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if !guard.allowed(addr) {
			guard.record(dial{By: byOf(ctx), Kind: "connect", Addr: addr, Hook: "transport"})
			return nil, errRefused
		}
		return d.DialContext(ctx, network, addr)
	}
	http.DefaultTransport = t
	net.DefaultResolver = &net.Resolver{PreferGo: true, Dial: guard.resolverDial}
}

// onlyFakes makes the guard refuse every address but the fakes' until t
// ends, and forgets what it saw before. A dial the test did not take from
// the guard by its end fails it.
func onlyFakes(t testing.TB, fakes []string) {
	t.Helper()
	guard.mu.Lock()
	guard.fakes = map[string]bool{}
	for _, a := range fakes {
		guard.fakes[a] = true
	}
	guard.seen = nil
	guard.mu.Unlock()
	t.Cleanup(func() {
		guard.mu.Lock()
		left := guard.seen
		guard.fakes, guard.seen = nil, nil
		guard.mu.Unlock()
		for _, d := range left {
			t.Errorf("a stray %s, after the test's own check", d)
		}
	})
}

// allowed reports whether a connection to addr may be made.
func (g *dialGuard) allowed(addr string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.fakes != nil {
		return g.fakes[addr]
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (g *dialGuard) record(d dial) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.seen = append(g.seen, d)
}

// take returns what the guard saw and forgets it.
func (g *dialGuard) take() []dial {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := g.seen
	g.seen = nil
	return out
}

// watch returns ctx with the trace hook, naming id as the one that dials.
func (g *dialGuard) watch(ctx context.Context, id string) context.Context {
	ctx = context.WithValue(ctx, byKey{}, id)
	return httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		DNSStart: func(info httptrace.DNSStartInfo) {
			g.record(dial{By: id, Kind: "lookup", Addr: info.Host, Hook: "trace"})
		},
		ConnectStart: func(_, addr string) {
			if !g.allowed(addr) {
				g.record(dial{By: id, Kind: "connect", Addr: addr, Hook: "trace"})
			}
		},
	})
}

// resolverDial is the resolver's way to its DNS server. The server is in
// this process: it records each name asked for and answers that there is no
// such host. The resolver frames its messages as it would over TCP, because
// the connection is not a PacketConn.
func (g *dialGuard) resolverDial(ctx context.Context, _, _ string) (net.Conn, error) {
	client, server := net.Pipe()
	go g.serveDNS(byOf(ctx), server)
	return client, nil
}

func (g *dialGuard) serveDNS(by string, c net.Conn) {
	defer c.Close()
	for {
		var size [2]byte
		if _, err := io.ReadFull(c, size[:]); err != nil {
			return
		}
		msg := make([]byte, binary.BigEndian.Uint16(size[:]))
		if _, err := io.ReadFull(c, msg); err != nil {
			return
		}
		name, end, ok := dnsQuestion(msg)
		if !ok {
			g.record(dial{By: by, Kind: "lookup", Addr: "(a query the guard could not read)", Hook: "resolver"})
			return
		}
		// A connector's lookup is already recorded by the trace hook, under
		// the name it asked for; this hook may see that name with a search
		// domain added.
		if by == "" {
			g.record(dial{Kind: "lookup", Addr: name, Hook: "resolver"})
		}
		answer := noSuchHost(msg[:end])
		binary.BigEndian.PutUint16(size[:], uint16(len(answer)))
		if _, err := c.Write(append(size[:], answer...)); err != nil {
			return
		}
	}
}

// dnsQuestion reads the name a query asks for, and where its question ends.
func dnsQuestion(msg []byte) (string, int, bool) {
	if len(msg) < 12 || binary.BigEndian.Uint16(msg[4:6]) != 1 {
		return "", 0, false
	}
	var labels []string
	i := 12
	for {
		if i >= len(msg) {
			return "", 0, false
		}
		n := int(msg[i])
		i++
		if n == 0 {
			break
		}
		if n > 63 || i+n > len(msg) {
			return "", 0, false
		}
		labels = append(labels, string(msg[i:i+n]))
		i += n
	}
	if i+4 > len(msg) {
		return "", 0, false
	}
	return strings.ToLower(strings.Join(labels, ".")), i + 4, true
}

// noSuchHost answers a query, given up to the end of its question: the same
// id and question, marked as an answer with the code for a name that does
// not exist.
func noSuchHost(query []byte) []byte {
	out := slices.Clone(query)
	out[2] = 0x80 | out[2]&0x79 // an answer; opcode and recursion kept
	out[3] = 0x80 | 3           // recursion available; no such name
	binary.BigEndian.PutUint16(out[6:], 0)
	binary.BigEndian.PutUint16(out[8:], 0)
	binary.BigEndian.PutUint16(out[10:], 0)
	return out
}

// traced is a connector whose Detect and Sync run under the trace hook.
type traced struct{ connector.Connector }

// detectingKey marks a context as a Detect call's.
type detectingKey struct{}

func (c traced) Detect(ctx context.Context, env connector.Env) (connector.Availability, error) {
	ctx = context.WithValue(ctx, detectingKey{}, true)
	return c.Connector.Detect(guard.watch(ctx, c.Info().ID), env)
}

func (c traced) Sync(ctx context.Context, in connector.Input) (*connector.Output, error) {
	return c.Connector.Sync(guard.watch(ctx, c.Info().ID), in)
}

// tracedRegistry is every built-in connector, each under the trace hook. With
// image, they are as the Docker image has them.
func tracedRegistry(image bool) (*connector.Registry, error) {
	builtIn := all.Registry
	if image {
		builtIn = all.RolesOnlyRegistry
	}
	reg, err := builtIn()
	if err != nil {
		return nil, err
	}
	var cs []connector.Connector
	for _, c := range reg.All() {
		cs = append(cs, traced{c})
	}
	return connector.NewRegistry(cs...)
}

// vendorFakes sends the checks detection makes with a vendor's own host to
// the fake that stands in for that vendor. Only Detect calls get this: a
// pass that asks a vendor's own host is refused as any stray dial is.
type vendorFakes struct {
	vendors map[string]string // a vendor's host to its fake's base URL
	next    http.RoundTripper
}

func (v vendorFakes) RoundTrip(req *http.Request) (*http.Response, error) {
	base, ok := v.vendors[req.URL.Hostname()]
	if !ok || req.Context().Value(detectingKey{}) == nil {
		return v.next.RoundTrip(req)
	}
	u, err := url.Parse(base)
	if err != nil {
		return nil, err
	}
	out := req.Clone(req.Context())
	out.URL.Scheme, out.URL.Host, out.Host = u.Scheme, u.Host, ""
	return v.next.RoundTrip(out)
}

// loopbackAddr finds the loopback addresses written in a fake's URL or in a
// setting that holds one.
var loopbackAddr = regexp.MustCompile(`(?:127\.0\.0\.1|\[::1\]):\d+`)

// fakeAddrs is every address of the fakes a run is pointed at: what its
// endpoints, settings, hosts, vendor fakes and Console address name.
func fakeAddrs(o org) []string {
	var text []string
	for _, v := range o.endpoints {
		text = append(text, v)
	}
	for _, v := range o.vendors {
		text = append(text, v)
	}
	for _, j := range o.jobs {
		for _, v := range j.Settings {
			text = append(text, v)
		}
	}
	text = append(text, o.hosts...)
	text = append(text, o.push)
	var out []string
	for _, s := range text {
		out = append(out, loopbackAddr.FindAllString(s, -1)...)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// checkDials fails t for each connection or lookup in dials, except those
// expected reports true for.
func checkDials(t testing.TB, dials []dial, expected func(dial) bool) {
	t.Helper()
	for _, d := range dials {
		if expected != nil && expected(d) {
			continue
		}
		t.Errorf("a stray %s", d)
	}
}
