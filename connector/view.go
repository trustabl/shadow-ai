package connector

import (
	"net"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/trustabl/shadow-ai/schema"
)

// viewSource is what one finished phase 1 pass gives the view.
type viewSource struct {
	ID           string
	Category     string
	Status       string
	Observations []schema.Observation
}

// view is the RunView phase 2 reads. It is built once from phase 1 and never
// changes, and every call hands out a copy.
type view struct {
	repos     []string
	hosts     []string
	platforms map[string][]string
	synced    map[string]bool
}

var _ RunView = (*view)(nil)

// hostName is a DNS name with at least one dot.
var hostName = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// newView reads what phase 1 found. Only passes that used or partly used their
// source count. Hosts come from identity, cloud and builder connectors only
// (FindsHosts), plus extraHosts. Repos are those that hold an agent, plus extraRepos.
func newView(sources []viewSource, extraHosts, extraRepos []string) *view {
	v := &view{repos: slices.Clone(extraRepos), platforms: map[string][]string{}, synced: map[string]bool{}}
	// Hosts from evidence come from records a tenant can write, so an address
	// that points inside a network is dropped. Listed hosts are kept as given.
	var found []string
	for _, s := range sources {
		if s.Status != StatusUsed && s.Status != StatusPartial {
			continue
		}
		v.synced[s.ID] = true
		hostSource := FindsHosts(s.Category)
		for _, o := range s.Observations {
			if o.Kind == schema.KindAgent {
				v.addAgent(o)
			}
			if hostSource {
				found = append(found, evidenceHosts(o.Evidence)...)
			}
		}
	}
	for _, h := range extraHosts {
		if n, ok := normalizeHost(h); ok {
			v.hosts = append(v.hosts, n)
		}
	}
	for _, h := range found {
		if n, ok := normalizeHost(h); ok && !PrivateAddress(n) {
			v.hosts = append(v.hosts, n)
		}
	}
	v.repos = sortedUnique(v.repos)
	v.hosts = sortedUnique(v.hosts)
	for p, ids := range v.platforms {
		v.platforms[p] = sortedUnique(ids)
	}
	return v
}

// addAgent takes an agent's repo and platform id from its fingerprint and keys.
func (v *view) addAgent(o schema.Observation) {
	var candidates []string
	if o.Fingerprint != "" {
		candidates = append(candidates, o.Fingerprint)
	}
	for _, k := range o.Keys {
		if form, ok := schema.ParseKey(k); ok && (form == schema.KeyRepo || form == schema.KeyPlatform) {
			candidates = append(candidates, k)
		}
	}
	for _, c := range candidates {
		fp, ok := schema.ParseFingerprint(c)
		if !ok {
			continue
		}
		switch fp.Kind {
		case schema.FingerprintRepo:
			// An agent that a workflow starts runs in CI, not in what the repo builds.
			if !strings.HasPrefix(fp.Path, ".github/workflows/") {
				v.repos = append(v.repos, fp.Repo)
			}
		case schema.FingerprintPlatform:
			v.platforms[fp.Platform] = append(v.platforms[fp.Platform], fp.AgentID)
		}
	}
}

// evidenceHosts lists the raw hosts an observation's evidence names.
func evidenceHosts(e schema.Evidence) []string {
	switch e["kind"] {
	case "network_connection":
		if h, ok := e["host"].(string); ok {
			return []string{h}
		}
	case "platform_record":
		var out []string
		for _, item := range stringList(e["connectors"]) {
			for _, prefix := range []string{"http:", "mcp:"} {
				rest, ok := strings.CutPrefix(item, prefix)
				if !ok {
					continue
				}
				rest = strings.TrimLeft(rest, "/")
				if i := strings.IndexAny(rest, ":/"); i >= 0 {
					rest = rest[:i]
				}
				out = append(out, rest)
			}
		}
		return out
	}
	return nil
}

// stringList reads an evidence list, which may be []string or []any. Items
// that are not strings are skipped.
func stringList(v any) []string {
	switch l := v.(type) {
	case []string:
		return l
	case []any:
		var out []string
		for _, x := range l {
			if s, ok := x.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

// normalizeHost reduces a listed host to a bare lowercase name or address, and
// reports whether it is one.
func normalizeHost(raw string) (string, bool) {
	h := strings.ToLower(strings.TrimSpace(raw))
	if strings.Contains(h, "://") {
		u, err := url.Parse(h)
		if err != nil {
			return "", false
		}
		h = u.Hostname()
	} else if strings.HasPrefix(h, "[") {
		if host, _, err := net.SplitHostPort(h); err == nil {
			h = host
		} else {
			h = strings.Trim(h, "[]")
		}
	} else if strings.Count(h, ":") == 1 {
		if host, _, err := net.SplitHostPort(h); err == nil {
			h = host
		}
	}
	h = strings.TrimSuffix(h, ".")
	if h == "" || len(h) > 253 {
		return "", false
	}
	if addr, err := netip.ParseAddr(h); err == nil {
		return addr.String(), true
	}
	if hostName.MatchString(h) {
		return h, true
	}
	return "", false
}

func sortedUnique(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := slices.Clone(in)
	sort.Strings(out)
	return slices.Compact(out)
}

// ReposWithAgents lists the repositories where an agent was found in the code.
func (v *view) ReposWithAgents() []string { return slices.Clone(v.repos) }

// HostsSeen lists hosts that phase 1 saw agents talk to.
func (v *view) HostsSeen() []string { return slices.Clone(v.hosts) }

// PlatformIDs lists the ids found on one platform.
func (v *view) PlatformIDs(platform string) []string { return slices.Clone(v.platforms[platform]) }

// Synced reports whether the connector with this id read its source.
func (v *view) Synced(id string) bool { return v.synced[id] }
