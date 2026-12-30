package a2acards

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connector/connectortest"
	"github.com/trustabl/shadow-ai/connectors/a2acards/a2atest"
	"github.com/trustabl/shadow-ai/schema"
)

func equalValue(got, want any) bool { return reflect.DeepEqual(got, want) }

// host is a fake A2A host: its card, its key set, and every path asked for.
type host struct {
	*httptest.Server
	card     map[string]any
	keys     []byte
	raw      []byte // served instead of card when set
	redirect string
	status   int // answered to every request when set
	mu       sync.Mutex
	asked    []string
	auth     []string
	requests atomic.Int32
}

func newHost(t *testing.T) *host {
	h := &host{}
	h.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.requests.Add(1)
		h.mu.Lock()
		h.asked = append(h.asked, r.Method+" "+r.URL.Path)
		h.auth = append(h.auth, r.Header.Get("Authorization")+r.Header.Get("Cookie"))
		h.mu.Unlock()
		switch {
		case h.status != 0:
			http.Error(w, "no", h.status)
		case h.redirect != "":
			http.Redirect(w, r, h.redirect+r.URL.Path, http.StatusFound)
		case r.URL.Path == cardPath && h.raw != nil:
			_, _ = w.Write(h.raw)
		case r.URL.Path == cardPath && h.card != nil:
			_ = json.NewEncoder(w).Encode(h.card)
		case r.URL.Path == "/.well-known/jwks.json" && h.keys != nil:
			_, _ = w.Write(h.keys)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(h.Close)
	return h
}

func sampleCard(base string) map[string]any { return a2atest.Sample(base) }

// sign signs a card as A2A does, with the key set at jku, and serves the set on h.
func sign(t *testing.T, h *host, card map[string]any, jku string) {
	t.Helper()
	s, err := a2atest.NewSigner()
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Sign(card, jku); err != nil {
		t.Fatal(err)
	}
	if h.keys, err = s.KeySet(); err != nil {
		t.Fatal(err)
	}
}

// syncWith runs one pass over the listed hosts, with seen as the hosts phase 1
// saw.
func syncWith(t *testing.T, listed []string, seen []string) *connector.Output {
	t.Helper()
	in := connectortest.Input(map[string]string{"hosts": strings.Join(listed, ",")}, nil)
	in.Run = connectortest.View{Hosts: seen}
	out, err := New().Sync(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func gapReason(out *connector.Output, name string) (string, bool) {
	for _, g := range out.Gaps {
		if g.Name == name {
			return g.Reason, true
		}
	}
	return "", false
}

func runner() *connector.Runner {
	return &connector.Runner{Client: connectortest.Options(), Now: func() time.Time { return connectortest.Now }}
}

func TestInfo_IsValid(t *testing.T) {
	info := New().Info()
	if err := connector.CheckInfo(info); err != nil {
		t.Fatal(err)
	}
	if info.ID != ID || !slices.Equal(info.Needs, []string{connector.NeedHosts}) || len(info.Probes) != 0 {
		t.Fatalf("info %+v", info)
	}
	if !slices.Equal(info.Gaps, []string{GapUnlistedHosts, GapCardsBehindAuth}) {
		t.Fatalf("gaps %v", info.Gaps)
	}
	for _, bad := range []string{"https://a.test/path", "a.test?x=1", "https://bob@a.test", "ftp://a.test"} {
		if field, _ := connector.CheckSettings(info.Spec, map[string]string{"hosts": bad}, nil); field != "settings.hosts" {
			t.Errorf("%q was accepted", bad)
		}
	}
	if field, reason := connector.CheckSettings(info.Spec, map[string]string{"hosts": "a.test, https://b.test:8443"}, nil); field != "" {
		t.Errorf("good hosts refused: %s %s", field, reason)
	}
}

func TestDetect_AlwaysDetected(t *testing.T) {
	a, err := New().Detect(context.Background(), connectortest.FakeEnv{}.Env())
	if err != nil {
		t.Fatal(err)
	}
	if !a.Detected || len(a.Signals) != 0 || a.Credential != nil || a.From != "" {
		t.Fatalf("availability %+v", a)
	}
}

// The first criteria: a host with a card gets one observation in the shared
// schema, with its name, provider, version, skills, endpoint by host, auth kinds, its
// signature verified, and its extended card noted and never asked for.
func TestSync_ACardIsOneObservation(t *testing.T) {
	h := newHost(t)
	h.card = sampleCard(h.URL)
	sign(t, h, h.card, h.URL+"/.well-known/jwks.json")
	res := runnerRun(t, New(), map[string]string{"hosts": h.URL}, nil, "")
	if res.Status != connector.StatusUsed {
		t.Fatalf("status %s, problem %+v", res.Status, res.Problem)
	}
	out := res.Output
	connectortest.Check(t, New().Info(), out)
	if len(out.Observations) != 1 || out.Read != 2 {
		t.Fatalf("%d observations, read %d", len(out.Observations), out.Read)
	}
	o := out.Observations[0]
	u, _ := url.Parse(h.URL)
	if o.Fingerprint != "platform:a2a:"+u.Host || !slices.Equal(o.Keys, []string{o.Fingerprint}) {
		t.Errorf("fingerprint %q keys %v", o.Fingerprint, o.Keys)
	}
	if o.Name != "Route planner" || o.Confidence != 60 || o.Role != schema.RoleFound || o.Kind != schema.KindAgent {
		t.Errorf("observation %+v", o)
	}
	if o.Connector != ID || o.SchemaVersion != schema.Version2 {
		t.Errorf("the runner did not set connector and version: %q %q", o.Connector, o.SchemaVersion)
	}
	wants := map[string]any{
		"signature": "verified", "extended_card": true, "skills": []string{"Plan a route"},
		"endpoints": []string{"jsonrpc:127.0.0.1"}, "auth": []string{"oauth2"}, "provider": "Acme",
	}
	for k, want := range wants {
		if !equalValue(o.Evidence[k], want) {
			t.Errorf("%s = %v, want %v", k, o.Evidence[k], want)
		}
	}
	for _, g := range []string{GapUnlistedHosts, GapCardsBehindAuth} {
		if !slices.Contains(res.Gaps, connector.Gap{Name: g, Reason: connector.CodeNotVisible}) {
			t.Errorf("gap %s missing from %+v", g, res.Gaps)
		}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, asked := range h.asked {
		if strings.Contains(asked, "extendedAgentCard") || !strings.HasPrefix(asked, "GET ") {
			t.Errorf("a request that is not a plain read: %s", asked)
		}
	}
	raw, err := json.Marshal(out.Observations)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "home address") {
		t.Error("a skill's examples were kept")
	}
}

func runnerRun(t *testing.T, c connector.Connector, settings map[string]string, hosts []string, cursor string) connector.Result {
	t.Helper()
	r := runner()
	r.Hosts = hosts
	results, err := r.Run(context.Background(), []connector.Job{{Connector: c, Settings: settings, Cursor: cursor}})
	if err != nil {
		t.Fatal(err)
	}
	return results[0]
}

// A card found through phase 1: a builder platform's agent reached a host, phase 2
// reads that host's card.
func TestSync_ReadsHostsSeenInPhaseOne(t *testing.T) {
	h := newHost(t)
	h.card = sampleCard("http://agent.test")
	srvAddr := h.Listener.Addr().String()
	phase1 := connectortest.NewFake("builder-fake")
	phase1.Meta.Category = connector.CategoryBuilder
	phase1.SyncFunc = func(context.Context, connector.Input) (*connector.Output, error) {
		return &connector.Output{Read: 1, Observations: []schema.Observation{{
			Kind: schema.KindAgent, Source: "platform:builder", ObservedAt: "2026-01-15T09:30:00Z", Layer: 3,
			AgentType: "builder_agent", Name: "Planner", Fingerprint: "platform:builder:1", Confidence: 80,
			Evidence: schema.Evidence{"kind": "network_connection", "host": "agent.test"}, Role: schema.RoleFound,
		}}}, nil
	}
	var dialled []string
	var mu sync.Mutex
	c := &Connector{dial: func(ctx context.Context, network, addr string) (net.Conn, error) {
		mu.Lock()
		dialled = append(dialled, addr)
		mu.Unlock()
		return (&net.Dialer{}).DialContext(ctx, network, srvAddr)
	}}
	results, err := runner().Run(context.Background(), []connector.Job{{Connector: phase1}, {Connector: c}})
	if err != nil {
		t.Fatal(err)
	}
	res := results[1]
	if res.Phase != 2 || res.Status != connector.StatusUsed || len(res.Output.Observations) != 1 {
		t.Fatalf("phase %d status %s, %+v", res.Phase, res.Status, res.Problem)
	}
	if got := res.Output.Observations[0]; got.Source != "a2a:agent.test" || got.Name != "Route planner" {
		t.Errorf("observation %+v", got)
	}
	if !slices.Equal(dialled, []string{"agent.test:80"}) {
		t.Errorf("dialled %v", dialled)
	}
	connectortest.Check(t, c.Info(), res.Output)
}

func TestSync_ReadsHostsFromTheRunnersList(t *testing.T) {
	h := newHost(t)
	h.card = sampleCard("http://agent.test")
	srvAddr := h.Listener.Addr().String()
	c := &Connector{dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, srvAddr)
	}}
	res := runnerRun(t, c, nil, []string{"agent.test"}, "")
	if res.Status != connector.StatusUsed || len(res.Output.Observations) != 1 {
		t.Fatalf("status %s, %d observations", res.Status, len(res.Output.Observations))
	}
}

// An empty run is not a failure: nothing is listed, nothing is seen, nothing is asked.
func TestSync_NoHostsIsUsed(t *testing.T) {
	var asked atomic.Int32
	c := &Connector{dial: func(context.Context, string, string) (net.Conn, error) {
		asked.Add(1)
		return nil, errors.New("not expected")
	}}
	res := runnerRun(t, c, nil, nil, "")
	if res.Status != connector.StatusUsed || res.Output.Read != 1 || len(res.Output.Observations) != 0 {
		t.Fatalf("status %s, read %d, problem %+v", res.Status, res.Output.Read, res.Problem)
	}
	if asked.Load() != 0 {
		t.Fatal("a request was sent")
	}
}

// A card behind a login is not read and nothing is sent to log in: it is quiet, not a
// failure, and no credential or cookie goes out.
func TestSync_ACardBehindAuthIsQuiet(t *testing.T) {
	h := newHost(t)
	h.status = http.StatusUnauthorized
	res := runnerRun(t, New(), map[string]string{"hosts": h.URL}, nil, "")
	if res.Status != connector.StatusUsed || len(res.Output.Observations) != 0 || res.Output.Read != 1 {
		t.Fatalf("status %s, read %d, %+v", res.Status, res.Output.Read, res.Problem)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, a := range h.auth {
		if a != "" {
			t.Errorf("a credential header was sent")
		}
	}
}

// The run is told which hosts said whether they have a card. One that asks for a sign-in,
// that sends something else or that does not answer has not.
func TestSync_HostsRead(t *testing.T) {
	addr := func(change func(*host)) string {
		h := newHost(t)
		change(h)
		return h.Listener.Addr().String()
	}
	want := []string{
		addr(func(h *host) { h.card = sampleCard(h.URL) }),
		addr(func(*host) {}),
		addr(func(h *host) { h.status = http.StatusGone }),
	}
	all := append(slices.Clone(want),
		addr(func(h *host) { h.status = http.StatusUnauthorized }),
		addr(func(h *host) { h.status = http.StatusForbidden }),
		addr(func(h *host) { h.raw = []byte("<html>Sign in</html>") }),
		addr(func(h *host) { h.Close() }))
	slices.Sort(want)
	var listed []string
	for _, h := range all {
		listed = append(listed, "http://"+h)
	}
	for name, out := range map[string]*connector.Output{"listed": syncWith(t, listed, nil), "seen": syncWith(t, nil, all)} {
		if got := slices.Sorted(slices.Values(out.HostsRead)); !slices.Equal(got, want) {
			t.Errorf("%s: read %v, want %v of %v", name, got, want, all)
		}
	}
}

// Every listed host unreachable reads nothing: the pass fails with the reason, and
// neither the host nor its address reaches the log or the problem.
func TestSync_ListedHostsAllUnreachableFails(t *testing.T) {
	gone := newHost(t)
	url := gone.URL
	gone.Close()
	var logs bytes.Buffer
	r := runner()
	r.Log = slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	results, err := r.Run(context.Background(), []connector.Job{{Connector: New(), Settings: map[string]string{"hosts": url}}})
	if err != nil {
		t.Fatal(err)
	}
	res := results[0]
	if res.Status != connector.StatusFailed || res.Problem == nil || res.Problem.Code != connector.CodeUnreachable {
		t.Fatalf("status %s, problem %+v", res.Status, res.Problem)
	}
	if strings.Contains(res.Problem.Error(), "127.0.0.1") || strings.Contains(logs.String(), "127.0.0.1") {
		t.Errorf("an address reached the problem or the log:\n%s", logs.String())
	}
}

// An entry that is not a host is refused by name, never by value.
func TestSync_RefusesAnEntryThatIsNotAHost(t *testing.T) {
	in := connectortest.Input(map[string]string{"hosts": "https://a.test/secret-path"}, nil)
	_, err := New().Sync(context.Background(), in)
	p := connector.ProblemOf(err)
	if p.Code != connector.CodeNotConnected || strings.Contains(p.Error(), "secret-path") {
		t.Fatalf("problem %+v", p)
	}
	// Plain http is refused when the client does not send it.
	in.Client = connector.NewClient(connector.ClientOptions{})
	in.Settings = map[string]string{"hosts": "http://a.test"}
	if _, err := New().Sync(context.Background(), in); connector.ProblemOf(err).Code != connector.CodeNotConnected {
		t.Fatalf("plain http was accepted: %v", err)
	}
}

// An unsigned card is marked unsigned, a signature that fails is reported, and a key set
// on another host is not fetched, so the signature is unverifiable.
func TestSync_SignatureStates(t *testing.T) {
	unsigned := newHost(t)
	unsigned.card = sampleCard(unsigned.URL)
	tampered := newHost(t)
	tampered.card = sampleCard(tampered.URL)
	sign(t, tampered, tampered.card, tampered.URL+"/.well-known/jwks.json")
	tampered.card["version"] = "9.9.9"
	elsewhere := newHost(t)
	foreign := newHost(t)
	foreign.card = sampleCard(foreign.URL)
	sign(t, elsewhere, foreign.card, elsewhere.URL+"/.well-known/jwks.json")

	states := map[string]string{}
	for _, o := range syncWith(t, []string{unsigned.URL, tampered.URL, foreign.URL}, nil).Observations {
		states[o.Source] = o.Evidence["signature"].(string)
	}
	src := func(h *host) string { u, _ := url.Parse(h.URL); return "a2a:" + u.Host }
	for h, want := range map[*host]string{unsigned: "unsigned", tampered: "failed", foreign: "unverifiable"} {
		if states[src(h)] != want {
			t.Errorf("%s: %q, want %q", src(h), states[src(h)], want)
		}
	}
	if elsewhere.requests.Load() != 0 {
		t.Error("a key set on another host was fetched")
	}
}

// Only listed and seen hosts are contacted; a host with no card records nothing and
// raises nothing; a listed host that cannot be read is a gap.
func TestSync_OnlyListedAndSeenHosts(t *testing.T) {
	listed, seen, other, empty := newHost(t), newHost(t), newHost(t), newHost(t)
	listed.card, seen.card, other.card = sampleCard(listed.URL), sampleCard(seen.URL), sampleCard(other.URL)
	gone := newHost(t)
	gone.Close()
	out := syncWith(t, []string{listed.URL, empty.URL, gone.URL}, []string{seen.URL})
	if len(out.Observations) != 2 {
		t.Fatalf("%d observations", len(out.Observations))
	}
	if other.requests.Load() != 0 {
		t.Error("a host neither listed nor seen was contacted")
	}
	if r, ok := gapReason(out, GapHostsUnreachable); !ok || r != connector.CodeUnreachable {
		t.Errorf("gaps %+v", out.Gaps)
	}
}

// Past the cap, seen hosts wait and the gap says so; a listed host is never the one
// left out while a seen host is read.
func TestSync_HostsPastTheCap(t *testing.T) {
	h := newHost(t)
	h.card = sampleCard(h.URL)
	seen := make([]string, maxHosts)
	for i := range seen {
		seen[i] = fmt.Sprintf("169.254.%d.%d", i/250, i%250+1) // refused at once, no lookup
	}
	out := syncWith(t, []string{h.URL}, seen)
	if len(out.Observations) != 1 {
		t.Fatalf("%d observations, want the listed host's", len(out.Observations))
	}
	if r, ok := gapReason(out, GapHostsLeftOut); !ok || r != connector.CodeLimitReached {
		t.Errorf("gaps %+v", out.Gaps)
	}
	if _, ok := gapReason(out, GapHostsUnreachable); ok {
		t.Error("a seen host that cannot be read is a gap")
	}
}

// Past the cap the cursor is where the next pass starts, so every seen host is read in
// turn.
func TestSync_CursorRotatesPastTheCap(t *testing.T) {
	var mu sync.Mutex
	dialled := map[string]bool{}
	c := &Connector{dial: func(_ context.Context, _, addr string) (net.Conn, error) {
		mu.Lock()
		dialled[addr] = true
		mu.Unlock()
		return nil, errors.New("down")
	}}
	seen := make([]string, 600)
	for i := range seen {
		seen[i] = fmt.Sprintf("h%03d.test", i)
	}
	pass := func(cursor string) (string, map[string]bool) {
		mu.Lock()
		dialled = map[string]bool{}
		mu.Unlock()
		res := runnerRun(t, c, nil, seen, cursor)
		if res.Output == nil {
			t.Fatalf("no output: %+v", res.Problem)
		}
		if r, ok := gapReason(res.Output, GapHostsLeftOut); !ok || r != connector.CodeLimitReached {
			t.Fatalf("gaps %+v", res.Output.Gaps)
		}
		mu.Lock()
		defer mu.Unlock()
		got := map[string]bool{}
		for a := range dialled {
			got[a] = true
		}
		return res.Output.Cursor, got
	}
	cursor, first := pass("")
	if cursor != "500" || len(first) != 500 || !first["h000.test:80"] || first["h500.test:80"] {
		t.Fatalf("first pass: cursor %q, %d hosts", cursor, len(first))
	}
	cursor, second := pass(cursor)
	if cursor != "400" || len(second) != 500 || !second["h599.test:80"] || !second["h399.test:80"] || second["h400.test:80"] {
		t.Fatalf("second pass: cursor %q, %d hosts", cursor, len(second))
	}
	// An unreadable cursor starts at 0.
	if _, got := pass("not a number"); !got["h000.test:80"] || got["h599.test:80"] {
		t.Fatal("an unreadable cursor did not start at 0")
	}
}

// Reads are bounded: a card over the size limit and a redirect to another host are
// refused, and the other host hears nothing.
func TestSync_ReadsAreBounded(t *testing.T) {
	big := newHost(t)
	big.raw = []byte(`{"name":"x","url":"https://x","description":"` + strings.Repeat("a", maxCard) + `"}`)
	target := newHost(t)
	target.card = sampleCard(target.URL)
	hop := newHost(t)
	hop.redirect = target.URL
	out := syncWith(t, []string{big.URL, hop.URL}, nil)
	if len(out.Observations) != 0 || out.Read != 0 {
		t.Fatalf("%d observations, read %d", len(out.Observations), out.Read)
	}
	if _, ok := gapReason(out, GapHostsUnreachable); !ok {
		t.Errorf("gaps %+v", out.Gaps)
	}
	if target.requests.Load() != 0 {
		t.Error("the redirect target was contacted")
	}
}

// Link-local and cloud metadata addresses are never dialled, nor loopback outside a fake.
func TestDialer_RefusesMetadataAddresses(t *testing.T) {
	for _, s := range []string{"169.254.169.254", "fe80::1", "100.100.100.200", "fd00:ec2::254", "0.0.0.0", "224.0.0.1",
		"168.63.129.16", "0.1.2.3", "64:ff9b::a9fe:a9fe"} {
		if !refused(net.ParseIP(s), true) {
			t.Errorf("%s was not refused", s)
		}
	}
	if !refused(net.ParseIP("127.0.0.1"), false) {
		t.Error("loopback was allowed outside a fake")
	}
	if refused(net.ParseIP("127.0.0.1"), true) {
		t.Error("loopback was refused for a fake")
	}
	if refused(net.ParseIP("10.0.0.5"), false) {
		t.Error("an internal agent's address was refused")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if _, err := dialer(false)(ctx, "tcp", "169.254.169.254:80"); !errors.Is(err, ErrRefusedAddress) {
		t.Errorf("dial: %v", err)
	}
}

// A host the user lists at a metadata address is never dialled: the pass reads nothing.
func TestSync_RefusesMetadataAddresses(t *testing.T) {
	in := connectortest.Input(map[string]string{"hosts": "http://169.254.169.254"}, nil)
	out, err := New().Sync(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if out.Read != 0 || len(out.Observations) != 0 {
		t.Fatalf("read %d", out.Read)
	}
	if r, ok := gapReason(out, GapHostsUnreachable); !ok || r != connector.CodeUnreachable {
		t.Errorf("gaps %+v", out.Gaps)
	}
	// With the client that sends https only, an http host is not even accepted, and a
	// name that points at a metadata address meets the same dialer.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if _, err := dialer(true)(ctx, "tcp", "[fd00:ec2::254]:80"); !errors.Is(err, ErrRefusedAddress) {
		t.Errorf("dial: %v", err)
	}
}

// The fake host reads as one verified card.
func TestSync_TheFakeHost(t *testing.T) {
	s, err := a2atest.NewSigner()
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(a2atest.Handler(s))
	t.Cleanup(srv.Close)
	out := syncWith(t, []string{srv.URL}, nil)
	if len(out.Observations) != 1 || out.Observations[0].Evidence["signature"] != "verified" {
		t.Fatalf("%+v", out.Observations)
	}
	connectortest.Check(t, New().Info(), out)
}

// Past the cap, the seen hosts take turns from one pass to the next.
func TestChoose_SeenHostsTakeTurns(t *testing.T) {
	u := func(h string) *url.URL { return &url.URL{Scheme: "https", Host: h} }
	names := func(us []*url.URL) string {
		var s []string
		for _, x := range us {
			s = append(s, x.Host)
		}
		return strings.Join(s, ",")
	}
	listed := []*url.URL{u("a.test")}
	seen := []*url.URL{u("b.test"), u("c.test"), u("d.test"), u("e.test")}
	start := 0
	for _, want := range []string{"a.test,b.test,c.test", "a.test,d.test,e.test", "a.test,b.test,c.test"} {
		got, next, cut := choose(listed, seen, 3, start)
		if !cut || names(got) != want {
			t.Fatalf("got %s (cut %v), want %s", names(got), cut, want)
		}
		start = next
	}
	got, _, cut := choose(listed, seen, 9, 0)
	if cut || names(got) != "a.test,b.test,c.test,d.test,e.test" {
		t.Fatalf("got %s (cut %v)", names(got), cut)
	}
	got, next, cut := choose(seen, nil, 2, 7)
	if !cut || next != 0 || names(got) != "b.test,c.test" {
		t.Fatalf("listed past the cap: %s %d %v", names(got), next, cut)
	}
}

// An endpoint is its binding and host, never a path, query or user, whatever the URL's
// shape; one with no host is left out.
func TestEndpoint_NeverKeepsAPath(t *testing.T) {
	for raw, want := range map[string]string{
		"https://a.test/x?tenant=y":   "jsonrpc:a.test",
		"https://Bob@A.test:8443/rpc": "jsonrpc:a.test",
		"a.test/team-x/rpc":           "jsonrpc:a.test",
		"a.test:443":                  "jsonrpc:a.test",
		"bob@a.test/rpc":              "jsonrpc:a.test",
		"https:///rpc":                "",
		"/rpc":                        "",
		"":                            "",
	} {
		got, ok := endpoint("JSONRPC", raw)
		if got != want || ok != (want != "") {
			t.Errorf("%q: %q %v, want %q", raw, got, ok, want)
		}
	}
}

// Only a few signatures are checked, and a key set is fetched once a read.
func TestSync_ManySignaturesCostOneFetch(t *testing.T) {
	h := newHost(t)
	h.card = sampleCard(h.URL)
	sign(t, h, h.card, h.URL+"/.well-known/jwks.json")
	sig := h.card["signatures"].([]any)[0].(map[string]any)
	bad := map[string]any{"protected": sig["protected"], "signature": "AAAA"}
	h.card["signatures"] = []any{bad, bad, bad, bad, bad, bad, bad, bad, sig}
	out := syncWith(t, []string{h.URL}, nil)
	if len(out.Observations) != 1 || out.Observations[0].Evidence["signature"] != "failed" {
		t.Fatalf("the good signature is past the fourth: %+v", out.Observations)
	}
	fetches := 0
	h.mu.Lock()
	for _, a := range h.asked {
		if strings.HasSuffix(a, "/jwks.json") {
			fetches++
		}
	}
	h.mu.Unlock()
	if fetches != 1 {
		t.Errorf("%d key set fetches", fetches)
	}
}

// An unchanged card is the same observation; a changed card is a new one.
func TestSync_AChangedCardIsANewObservation(t *testing.T) {
	h := newHost(t)
	h.card = sampleCard(h.URL)
	read := func() schema.Observation { return syncWith(t, []string{h.URL}, nil).Observations[0] }
	same := func(a, b schema.Observation) bool {
		x, _ := json.Marshal(a)
		y, _ := json.Marshal(b)
		return bytes.Equal(x, y)
	}
	first, again := read(), read()
	if !same(first, again) {
		t.Error("an unchanged card differs")
	}
	h.card["version"] = "1.3.0"
	changed := read()
	if same(first, changed) {
		t.Error("a changed card is the same observation")
	}
	if first.Fingerprint != changed.Fingerprint {
		t.Error("the same agent changed its fingerprint")
	}
}

// A value the schema refuses is left out and named.
func TestSync_LeftOutValuesAreNamed(t *testing.T) {
	h := newHost(t)
	h.card = sampleCard(h.URL)
	h.card["version"] = strings.Repeat("v", 500)
	out := syncWith(t, []string{h.URL}, nil)
	if r, ok := gapReason(out, connector.GapValuesLeftOut); !ok || r != connector.CodeValuesLeftOut {
		t.Fatalf("gaps %+v", out.Gaps)
	}
	connectortest.Check(t, New().Info(), out)
}

// A pass whose context ends keeps the cards it already read and returns them
// (the Runner marks it partial); only a pass that read nothing fails. A host
// cut off by the pass's end is neither unreachable nor answered.
func TestSync_AnEndedPassKeepsTheCardsRead(t *testing.T) {
	h := newHost(t)
	h.card = sampleCard("http://a.test")
	srvAddr := h.Listener.Addr().String()
	c := &Connector{dial: func(ctx context.Context, network, addr string) (net.Conn, error) {
		if addr == "a.test:80" {
			return (&net.Dialer{}).DialContext(ctx, network, srvAddr)
		}
		<-ctx.Done()
		return nil, ctx.Err()
	}}
	run := func(hosts string) (*connector.Output, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
		defer cancel()
		return c.Sync(ctx, connectortest.Input(map[string]string{"hosts": hosts}, nil))
	}
	out, err := run("http://a.test,http://b.test")
	if err != nil {
		t.Fatalf("a pass that read a card failed: %v", err)
	}
	if len(out.Observations) != 1 || out.Read == 0 {
		t.Errorf("%d observations, read %d", len(out.Observations), out.Read)
	}
	if _, ok := gapReason(out, GapHostsUnreachable); ok {
		t.Errorf("a host cut off by the pass's end is a gap: %+v", out.Gaps)
	}
	if _, err := run("http://b.test"); err == nil {
		t.Error("a pass that read nothing did not fail")
	}
}

// A listed host answering 2xx with something that is not a card is a gap; a
// seen host doing the same is silent, since many sites answer 200 to any path.
func TestSync_ANonCardAnswerIsAGapForListedHostsOnly(t *testing.T) {
	for name, body := range map[string]string{"not json": `<html>hello</html>`, "no name": `{"url":"https://x"}`} {
		t.Run(name, func(t *testing.T) {
			h := newHost(t)
			h.raw = []byte(body)
			out := syncWith(t, []string{h.URL}, nil)
			if reason, ok := gapReason(out, GapCardsUnreadable); !ok || reason != connector.CodePartial {
				t.Errorf("listed: gaps %+v", out.Gaps)
			}
			if len(out.Observations) != 0 {
				t.Errorf("%d observations", len(out.Observations))
			}
			out = syncWith(t, nil, []string{h.Listener.Addr().String()})
			if _, ok := gapReason(out, GapCardsUnreadable); ok {
				t.Errorf("seen: gaps %+v", out.Gaps)
			}
		})
	}
}
