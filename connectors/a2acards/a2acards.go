// Package a2acards reads A2A Agent Cards: it fetches the card at
// /.well-known/agent-card.json on hosts the run already knows, and records
// what each card says the agent is, offers and asks of a caller.
//
// A2A gives no way to list the agents on a network, so this describes hosts; it
// never finds them. The hosts are the user's list (the hosts setting) and the
// hosts other connectors saw agents reach. No other host is contacted, and no
// host is scanned for. A card is its author's claim: it never makes an agent
// read as governed, and its evidence says whether it was signed and whether the
// signature held. An authenticated extended card is noted, never requested:
// that needs credentials nobody has given.
//
// Every read is bounded: https unless the client sends plain HTTP (tests), a
// timeout, a size limit, no redirect, and no connection to a link-local or
// cloud metadata address, checked on the address actually dialled.
//
// A host another connector saw may resolve to a private address, and it is
// read: internal agents are the point. Link-local, metadata, unspecified,
// multicast and loopback addresses are refused, loopback only when plain HTTP
// is allowed (tests).
package a2acards

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connectors/internal/platform"
	"github.com/trustabl/shadow-ai/schema"
)

// ID is the connector's id.
const ID = "a2a-cards"

// Platform names this connector's agents in a fingerprint.
const Platform = "a2a"

// cardPath is where A2A publishes an agent's card.
const cardPath = "/.well-known/agent-card.json"

// apiName is the request budget the reads count against.
const apiName = "a2a"

// The gaps this connector names.
const (
	// GapUnlistedHosts: A2A gives no way to list agents, so only hosts other
	// connectors saw or the user listed are read. Always named.
	GapUnlistedHosts = "unlisted-hosts"
	// GapCardsBehindAuth: a card served only to an authenticated caller, or an
	// agent known only through private configuration, is not read. Always named.
	GapCardsBehindAuth = "cards-behind-auth"
	// GapHostsUnreachable: a host the user listed could not be read this pass.
	GapHostsUnreachable = "hosts-unreachable"
	// GapHostsLeftOut: more hosts than one pass reads; those past the cap
	// (listed hosts come first) are not read.
	GapHostsLeftOut = "hosts-left-out"
	// GapCardsUnreadable: a host the user listed answered, but what it sent is
	// not an Agent Card.
	GapCardsUnreadable = "cards-unreadable"
)

const (
	layer      = 2
	agentType  = "workload"
	confidence = 60 // a card is its author's claim
	timeout    = 10 * time.Second
	// hostDeadline bounds a host's whole read, its card and key sets, so a pass
	// of maxHosts read by readers at once fits the pass's deadline.
	hostDeadline = 15 * time.Second
	maxCard      = 256 << 10
	maxKeySet    = 64 << 10
	maxHosts     = 500
	// readers read hosts at once, so maxHosts slow hosts fit in a pass's deadline.
	readers = 16
)

// metadataAddresses are cloud metadata and platform services outside the link-local
// range.
var metadataAddresses = []net.IP{
	net.ParseIP("100.100.100.200"), // Alibaba Cloud
	net.ParseIP("192.0.0.192"),     // Oracle Cloud
	net.ParseIP("168.63.129.16"),   // Azure's wire server
	net.ParseIP("fd00:ec2::254"),   // AWS over IPv6
}

// nat64 is the well-known prefix (RFC 6052) that carries an IPv4 address in IPv6.
var nat64 = &net.IPNet{IP: net.ParseIP("64:ff9b::"), Mask: net.CIDRMask(96, 128)}

// refused reports whether an address may not be dialled: link-local (which holds
// most clouds' metadata service), a metadata address, unspecified or multicast, and
// loopback unless the client sends plain HTTP (a test fake).
func refused(ip net.IP, allowLoopback bool) bool {
	if nat64.Contains(ip) {
		return refused(net.IP(ip.To16()[12:16]), allowLoopback)
	}
	if v4 := ip.To4(); v4 != nil && v4[0] == 0 {
		return true // 0.0.0.0/8, this network
	}
	if ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast() {
		return true
	}
	for _, m := range metadataAddresses {
		if ip.Equal(m) {
			return true
		}
	}
	return ip.IsLoopback() && !allowLoopback
}

// ErrRefusedAddress is a host that resolves to an address no read may reach.
var ErrRefusedAddress = errors.New("the host's address is one no read may reach")

func dialer(allowLoopback bool) func(ctx context.Context, network, addr string) (net.Conn, error) {
	d := &net.Dialer{Timeout: timeout, Control: func(_, address string, _ syscall.RawConn) error {
		host, _, err := net.SplitHostPort(address)
		if err != nil {
			return ErrRefusedAddress
		}
		ip := net.ParseIP(host)
		if ip == nil || refused(ip, allowLoopback) {
			return ErrRefusedAddress
		}
		return nil
	}}
	return d.DialContext
}

// Connector reads cards. It holds no state: the rotation offset is the cursor.
type Connector struct {
	// dial replaces the address-checking dialer, for tests that reach a fake
	// through a name.
	dial func(ctx context.Context, network, addr string) (net.Conn, error)
}

// New returns the connector.
func New() *Connector { return &Connector{} }

var _ connector.Connector = (*Connector)(nil)

// Info describes the connector.
func (c *Connector) Info() connector.Info {
	return connector.Info{
		ID:       ID,
		Name:     "A2A agent cards",
		Roles:    []connector.Role{connector.RoleFound},
		Category: connector.CategorySaaS,
		Mode:     connector.ModeSnapshot,
		Tested:   connector.Tested{Date: "2026-12-17", Tenant: connector.TenantSelfHosted},
		Spec: connector.Spec{
			Settings: []connector.Field{{Name: "hosts", List: true, Check: checkHost}},
		},
		Gaps:  []string{GapUnlistedHosts, GapCardsBehindAuth},
		Needs: []string{connector.NeedHosts},
	}
}

// checkHost is the spec's rule for a listed host. It lets http pass, for the
// stand-in servers of tests: connector.Client.CheckAddresses refuses that at
// setup for everyone else, and Sync refuses it too.
func checkHost(v string) string {
	if _, err := hostURL(v, true); err != nil {
		return "is not a host name or an https origin"
	}
	return ""
}

// Detect reports the connector as detected: its input is the run itself.
func (c *Connector) Detect(context.Context, connector.Env) (connector.Availability, error) {
	return connector.Availability{Detected: true}, nil
}

// reader reads hosts with one client.
type reader struct {
	client *connector.Client
	plain  bool
}

// Sync reads every host's card once. A host with no card records nothing.
func (c *Connector) Sync(ctx context.Context, in connector.Input) (*connector.Output, error) {
	plain := platform.PlainAllowed(in.Client)
	dial := c.dial
	if dial == nil {
		dial = dialer(plain)
	}
	r := &reader{client: in.Client.WithDialer(dial), plain: plain}

	listed := map[string]*url.URL{}
	for _, h := range in.List("hosts") {
		u, err := hostURL(h, plain)
		if err != nil {
			return nil, connector.Problemf(connector.CodeNotConnected, "the hosts setting holds an entry that is not a host to read")
		}
		listed[u.Host] = u
	}
	seen := map[string]*url.URL{}
	if in.Run != nil {
		// A seen host is a bare name, so it is read over https; only a client that
		// sends plain HTTP (a fake) reads it over http.
		scheme := "https://"
		if plain {
			scheme = "http://"
		}
		for _, h := range in.Run.HostsSeen() {
			if !strings.Contains(h, "://") {
				h = scheme + h
			}
			if u, err := hostURL(h, plain); err == nil && listed[u.Host] == nil {
				seen[u.Host] = u
			}
		}
	}
	start := 0
	if n, err := strconv.Atoi(strings.TrimSpace(in.Cursor)); err == nil && n > 0 {
		start = n
	}
	hosts, next, cut := choose(sortedHosts(listed), sortedHosts(seen), maxHosts, start)
	out := &connector.Output{}
	if cut {
		out.AddGap(GapHostsLeftOut, connector.CodeLimitReached)
		if next > 0 {
			out.Cursor = strconv.Itoa(next)
		}
	}
	results := r.readAll(ctx, hosts, in.Now)
	// A pass out of time keeps the cards it read: the Runner marks it partial
	// with its timeout gap. A host whose own read ended with the pass says
	// nothing about that host, so it is skipped. The error is returned only
	// when no host was read at all.
	passErr := ctx.Err()
	listedChosen, listedAnswered, cards, leftOut, failed, answered, unreadable := 0, 0, 0, 0, 0, 0, 0
	unreachable := ""
	for i, res := range results {
		isListed := listed[hosts[i].Host] != nil
		if passErr != nil && res.err != nil {
			continue
		}
		answered++
		if isListed {
			listedChosen++
		}
		if res.err != nil {
			failed++
			// A listed host that cannot be read is a gap; a seen one is neither a
			// gap nor a line in the log: nobody asked for it, and many hosts an
			// agent reached take no read from here.
			if isListed && unreachable == "" {
				unreachable = platform.GapReason(res.err)
			}
			continue
		}
		if isListed {
			listedAnswered++
			if res.notCard {
				unreadable++
			}
		}
		if res.found || res.none {
			out.HostsRead = append(out.HostsRead, hosts[i].Host)
		}
		if res.found {
			cards++
			out.Observations = append(out.Observations, res.observation)
			leftOut += res.dropped
		}
	}
	if passErr != nil && answered == 0 {
		return nil, passErr
	}
	if unreachable != "" {
		out.AddGap(GapHostsUnreachable, unreachable)
	}
	if unreadable > 0 {
		out.AddGap(GapCardsUnreadable, connector.CodePartial)
	}
	if leftOut > 0 {
		out.AddGap(connector.GapValuesLeftOut, connector.CodeValuesLeftOut)
	}
	// The hosts list is one read in full. It counts unless the user listed hosts
	// and none of them answered: a source refused everywhere reads nothing.
	out.Read = cards
	if listedChosen == 0 || listedAnswered > 0 {
		out.Read++
	}
	if in.Log != nil {
		in.Log.Info("a2a cards read", "hosts", len(hosts), "cards", cards, "failed", failed, "left_out", leftOut)
	}
	return out, nil
}

// hostURL reads a listed host as its origin: https://host[:port], or http:// when
// the client allows plain HTTP, for a fake. A path, a query or a user is refused.
func hostURL(raw string, allowPlain bool) (*url.URL, error) {
	s := strings.TrimSpace(raw)
	if !strings.Contains(s, "://") {
		s = "https://" + s
	}
	u, err := url.Parse(s)
	if err != nil || u.Hostname() == "" || u.User != nil || strings.Trim(u.Path, "/") != "" || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("not a host")
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && allowPlain) {
		return nil, errors.New("only https")
	}
	u.Host = strings.ToLower(u.Host)
	u.Path = ""
	return u, nil
}

// card is an Agent Card in A2A 1.0, with the 0.3 fields it replaced.
type card struct {
	Name     string `json:"name"`
	Version  string `json:"version"`
	Provider *struct {
		Organization string `json:"organization"`
	} `json:"provider"`
	SupportedInterfaces []struct {
		URL             string `json:"url"`
		ProtocolBinding string `json:"protocolBinding"`
	} `json:"supportedInterfaces"`
	URL                  string `json:"url"`
	PreferredTransport   string `json:"preferredTransport"`
	AdditionalInterfaces []struct {
		URL       string `json:"url"`
		Transport string `json:"transport"`
	} `json:"additionalInterfaces"`
	Capabilities struct {
		ExtendedAgentCard bool `json:"extendedAgentCard"`
	} `json:"capabilities"`
	SupportsAuthenticatedExtendedCard bool                       `json:"supportsAuthenticatedExtendedCard"`
	SecuritySchemes                   map[string]json.RawMessage `json:"securitySchemes"`
	Skills                            []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"skills"`
	Signatures []cardSignature `json:"signatures"`
}

func sortedHosts(hosts map[string]*url.URL) []*url.URL {
	names := make([]string, 0, len(hosts))
	for k := range hosts {
		names = append(names, k)
	}
	sort.Strings(names)
	out := make([]*url.URL, len(names))
	for i, k := range names {
		out[i] = hosts[k]
	}
	return out
}

// choose is the hosts a pass reads: the user's first, then as many seen ones as
// fit under most, starting at start, so past the cap the seen hosts take turns.
// It also gives where the next pass starts, and whether any host waits.
func choose(listed, seen []*url.URL, most, start int) ([]*url.URL, int, bool) {
	if len(listed)+len(seen) <= most {
		return append(append([]*url.URL{}, listed...), seen...), 0, false
	}
	if len(listed) >= most {
		return listed[:most], 0, true
	}
	room := most - len(listed)
	start %= len(seen)
	out := append([]*url.URL{}, listed...)
	for i := range room {
		out = append(out, seen[(start+i)%len(seen)])
	}
	return out, (start + room) % len(seen), true
}

type readResult struct {
	observation schema.Observation
	dropped     int
	found       bool
	// none: the host said that it has no card.
	none bool
	// notCard: the host answered 2xx with a body that is not a card.
	notCard bool
	err     error
}

// readAll reads the hosts, a few at once, and gives each one's result in its place.
func (r *reader) readAll(ctx context.Context, hosts []*url.URL, now time.Time) []readResult {
	results := make([]readResult, len(hosts))
	work := make(chan int)
	var wg sync.WaitGroup
	for range min(readers, len(hosts)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range work {
				hctx, cancel := context.WithTimeout(ctx, hostDeadline)
				res := &results[i]
				*res = r.read(hctx, hosts[i], now)
				cancel()
			}
		}()
	}
	for i := range hosts {
		work <- i
	}
	close(work)
	wg.Wait()
	return results
}

// read fetches one host's card. No card, or a document that is not one, is not an
// error: most hosts serve none. A card behind a login is the same. A 2xx answer
// that is not a card is flagged, for the caller to count when the host was listed.
func (r *reader) read(ctx context.Context, origin *url.URL, now time.Time) readResult {
	cardURL := *origin
	cardURL.Path = cardPath
	var cd card
	resp, err := r.client.Do(ctx, func() (*connector.Request, error) {
		return &connector.Request{URL: cardURL.String(), Template: cardPath, API: apiName, MaxBody: maxCard}, nil
	})
	if connector.IsStatus(err, http.StatusNotFound, http.StatusGone) {
		return readResult{none: true}
	}
	if connector.IsStatus(err, http.StatusUnauthorized, http.StatusForbidden) {
		return readResult{}
	}
	if err != nil {
		return readResult{err: err}
	}
	raw := resp.Body
	if json.Unmarshal(raw, &cd) != nil || strings.TrimSpace(cd.Name) == "" || (len(cd.SupportedInterfaces) == 0 && cd.URL == "") {
		return readResult{notCard: true}
	}
	signature := r.verify(ctx, &cardURL, raw, cd.Signatures)
	o, dropped := observation(origin, cd, signature, now)
	return readResult{observation: o, dropped: dropped, found: true}
}

// observation is a card as the schema's object, and how many values it left out.
func observation(origin *url.URL, cd card, signature string, now time.Time) (schema.Observation, int) {
	host := origin.Hostname()
	evidence := schema.Evidence{"kind": "agent_card", "host": host, "signature": signature,
		"extended_card": cd.Capabilities.ExtendedAgentCard || cd.SupportsAuthenticatedExtendedCard}
	if p := origin.Port(); p != "" {
		if n, err := strconv.Atoi(p); err == nil {
			evidence["port"] = n
		}
	}
	dropped := 0
	if cd.Provider != nil && strings.TrimSpace(cd.Provider.Organization) != "" {
		if v, ok := keep("provider", strings.TrimSpace(cd.Provider.Organization)); ok {
			evidence["provider"] = v
		} else {
			dropped++
		}
	}
	if strings.TrimSpace(cd.Version) != "" {
		if v, ok := keep("version", strings.TrimSpace(cd.Version)); ok {
			evidence["version"] = v
		} else {
			dropped++
		}
	}
	var skills []string
	for _, s := range cd.Skills {
		skills = append(skills, firstNonEmpty(s.Name, s.ID))
	}
	var endpoints []string
	addEndpoint := func(binding, raw string) {
		if e, ok := endpoint(binding, raw); ok {
			endpoints = append(endpoints, e)
		} else {
			dropped++
		}
	}
	for _, i := range cd.SupportedInterfaces {
		addEndpoint(i.ProtocolBinding, i.URL)
	}
	if cd.URL != "" {
		addEndpoint(firstNonEmpty(cd.PreferredTransport, "JSONRPC"), cd.URL)
		for _, i := range cd.AdditionalInterfaces {
			addEndpoint(i.Transport, i.URL)
		}
	}
	var auth []string
	for _, raw := range cd.SecuritySchemes {
		auth = append(auth, scheme(raw))
	}
	for field, values := range map[string][]string{"skills": skills, "endpoints": endpoints, "auth": auth} {
		kept, left := schema.KeepEvidenceValues("agent_card", field, values)
		dropped += left
		if len(kept) > 0 {
			evidence[field] = kept
		}
	}
	id := origin.Host
	o := schema.Observation{
		Kind:        schema.KindAgent,
		Source:      "a2a:" + id,
		ObservedAt:  now.UTC().Format(time.RFC3339),
		Layer:       layer,
		AgentType:   agentType,
		Name:        schema.NameOr(host, cd.Name),
		Fingerprint: "platform:" + Platform + ":" + id,
		Confidence:  confidence,
		Evidence:    evidence,
		Role:        schema.RoleFound,
	}
	if _, ok := schema.ParseKey(o.Fingerprint); ok {
		o.Keys = []string{o.Fingerprint}
	} else {
		dropped++
	}
	return o, dropped
}

// keep reports whether the schema takes value as a card's single field.
func keep(field, value string) (string, bool) {
	return value, schema.KeepEvidenceValue("agent_card", field, value)
}

// endpoint is an interface as binding:host, never its path, query or user. A URL with
// no host to read is left out.
func endpoint(binding, raw string) (string, bool) {
	b := strings.ToLower(strings.NewReplacer("+", "-", "_", "-").Replace(strings.TrimSpace(binding)))
	if b == "" {
		b = "jsonrpc"
	}
	s := strings.TrimSpace(raw)
	host := ""
	if u, err := url.Parse(s); err == nil && u.Hostname() != "" {
		host = u.Hostname()
	} else if !strings.Contains(s, "://") {
		// No scheme: gRPC's host:port, or a host and a path. Keep the host alone.
		if i := strings.IndexAny(s, "/?#"); i >= 0 {
			s = s[:i]
		}
		if i := strings.LastIndex(s, "@"); i >= 0 {
			s = s[i+1:]
		}
		if h, _, err := net.SplitHostPort(s); err == nil {
			s = h
		}
		host = s
	}
	if host == "" {
		return "", false
	}
	return b + ":" + strings.ToLower(host), true
}

// scheme names a security scheme's kind, from A2A 1.0's wrapper member or 0.3's type.
func scheme(raw json.RawMessage) string {
	var v map[string]json.RawMessage
	if json.Unmarshal(raw, &v) != nil {
		return "unknown"
	}
	kinds := map[string]string{
		"apiKeySecurityScheme": "api-key", "httpAuthSecurityScheme": "http", "oauth2SecurityScheme": "oauth2",
		"openIdConnectSecurityScheme": "openid-connect", "mtlsSecurityScheme": "mtls",
	}
	for member, kind := range kinds {
		if inner, ok := v[member]; ok {
			if kind == "http" {
				var h struct {
					Scheme string `json:"scheme"`
				}
				if json.Unmarshal(inner, &h) == nil && h.Scheme != "" {
					return "http-" + strings.ToLower(h.Scheme)
				}
			}
			return kind
		}
	}
	var t struct {
		Type   string `json:"type"`
		Scheme string `json:"scheme"`
	}
	if json.Unmarshal(raw, &t) == nil {
		switch t.Type {
		case "apiKey":
			return "api-key"
		case "http":
			if t.Scheme != "" {
				return "http-" + strings.ToLower(t.Scheme)
			}
			return "http"
		case "oauth2":
			return "oauth2"
		case "openIdConnect":
			return "openid-connect"
		case "mutualTLS":
			return "mtls"
		}
	}
	return "unknown"
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
