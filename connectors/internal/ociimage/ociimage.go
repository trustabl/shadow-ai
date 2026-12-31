// Package ociimage reads which repo built a container image, from the image's
// labels in its registry: org.opencontainers.image.source, the label build
// tools write, or org.label-schema.vcs-url before it. It reads only registries
// the pass names, since an image's name is whatever whoever ran it wrote, and a
// registry named by a stranger is a host the pass would otherwise call. A read
// is the OCI distribution API, anonymous, with the bearer token a registry
// hands out for a public pull; a manifest is checked against its digest before
// it is believed.
package ociimage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connectors/internal/platform"
	"github.com/trustabl/shadow-ai/schema"
)

// ErrNotAllowed is an image on a registry the pass did not name.
var ErrNotAllowed = errors.New("the image's registry is not one the pass was told to read")

const (
	maxManifest = 4 << 20
	maxConfig   = 4 << 20
	maxHops     = 5
	dockerHub   = "docker.io"
	apiName     = "registry"
)

var (
	digestShape = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	repoPath    = regexp.MustCompile(`^[a-z0-9]+([._-][a-z0-9]+)*(/[a-z0-9]+([._-][a-z0-9]+)*)*$`)
	hostShape   = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]*[a-z0-9])?(:[0-9]{1,5})?$`)
)

// Ref is an image by digest: its registry as the image names it (docker.io for
// none), its path there, and its digest. A Local ref's digest is the image's
// id on the node that runs it, for an image loaded there rather than pulled: no
// registry serves that digest, and its name, when known, is only what the
// runtime or the pod calls the image.
type Ref struct {
	Registry, Path, Digest string
	Local                  bool
}

// String is the reference as registry/path@digest, or the digest alone for a
// local image with no name.
func (r Ref) String() string {
	if r.Path == "" {
		return r.Digest
	}
	return r.Registry + "/" + r.Path + "@" + r.Digest
}

// LocalRef reads an image id that is a bare digest, as a runtime writes it for
// an image loaded onto the node rather than pulled from a registry (kind load,
// an air-gapped import, a local build): sha256:..., or docker://sha256:...
// under cri-dockerd. The first of names that reads as an image name names it;
// a name that is itself a digest is skipped, and with none the ref is the
// digest alone. The ref is Local.
func LocalRef(id string, names ...string) (Ref, bool) {
	d := strings.TrimPrefix(strings.TrimSpace(id), "docker://")
	if !digestShape.MatchString(d) {
		return Ref{}, false
	}
	for _, n := range names {
		n, _, _ = strings.Cut(strings.TrimSpace(n), "@")
		if n == "" || digestShape.MatchString(n) {
			continue
		}
		if ref, ok := ParseRef(n + "@" + d); ok {
			ref.Local = true
			return ref, true
		}
	}
	return Ref{Digest: d, Local: true}, true
}

// ParseRef reads a reference with a digest, as a running container's image id
// is written: registry.example.com:5000/team/agent@sha256:..., busybox@sha256:...
func ParseRef(s string) (Ref, bool) {
	s = strings.TrimSpace(s)
	// A node on the Docker runtime writes its image ids this way.
	for _, prefix := range []string{"docker-pullable://", "docker://"} {
		s = strings.TrimPrefix(s, prefix)
	}
	name, digest, ok := strings.Cut(s, "@")
	if !ok || !digestShape.MatchString(digest) {
		return Ref{}, false
	}
	// A tag before the digest names nothing the digest does not.
	if i := strings.LastIndex(name, ":"); i > strings.LastIndex(name, "/") {
		name = name[:i]
	}
	registry, path := dockerHub, name
	if first, rest, ok := strings.Cut(name, "/"); ok && (strings.ContainsAny(first, ".:") || first == "localhost") {
		registry, path = strings.ToLower(first), rest
	}
	if registry == dockerHub && !strings.Contains(path, "/") {
		path = "library/" + path
	}
	if !hostShape.MatchString(registry) || !repoPath.MatchString(path) {
		return Ref{}, false
	}
	return Ref{Registry: registry, Path: path, Digest: digest}, true
}

// Reader reads image labels from the registries named. It is made for one
// pass: what it remembers is not kept after.
type Reader struct {
	client     *connector.Client
	plain      bool
	registries map[string]string // the registry as images name it, to its API's base URL

	mu    sync.Mutex
	cache map[string]string // digest to the repo it names, or "" when it names none
	// failed holds when a digest's read last failed: it is not asked again for a
	// while, so a registry that hangs costs one try, not one a replica.
	failed map[string]time.Time
	now    func() time.Time
}

// retryAfter is how long a failed read stands.
const retryAfter = 10 * time.Minute

// ErrRecentlyFailed is a digest whose read failed a short while ago.
var ErrRecentlyFailed = errors.New("the image's labels could not be read a short while ago")

// splitEntry reads an entry of a list of registries: how its API is read, and the
// registry as images name it. ok is false for an entry that is not a registry host,
// such as one with a path.
func splitEntry(entry string) (scheme, name string, ok bool) {
	scheme, name = "https", strings.ToLower(strings.TrimSpace(entry))
	if rest, plain := strings.CutPrefix(name, "http://"); plain {
		scheme, name = "http", rest
	}
	name = strings.TrimPrefix(name, "https://")
	return scheme, name, hostShape.MatchString(name)
}

// CheckRegistry says what is wrong with an entry NewReader would refuse, or "". It
// lets plain http pass, for the stand-in registries of tests:
// connector.Client.CheckAddresses refuses that for everyone else.
func CheckRegistry(entry string) string {
	if _, _, ok := splitEntry(entry); !ok {
		return "must hold registry hosts such as ghcr.io, with no path"
	}
	return ""
}

// NewReader returns a reader of the registries named, each as images name it
// (ghcr.io, docker.io, registry.corp.example:5000). An entry written
// http://name is read over plain HTTP, which only a client that allows it will
// do, for a local registry in a test.
func NewReader(c *connector.Client, registries []string) (*Reader, error) {
	r := &Reader{client: c, plain: platform.PlainAllowed(c), registries: map[string]string{},
		cache: map[string]string{}, failed: map[string]time.Time{}, now: time.Now}
	for _, entry := range registries {
		scheme, name, ok := splitEntry(entry)
		if !ok {
			return nil, errors.New("ociimage: an entry is not a registry host")
		}
		host := name
		if name == dockerHub {
			host = "registry-1.docker.io"
		}
		base, err := c.BaseURL(scheme + "://" + host)
		if err != nil {
			return nil, errors.New("ociimage: a registry is not one the client may read")
		}
		r.registries[name] = base.String()
	}
	return r, nil
}

// Allowed reports whether the reader reads ref's registry. It never reads a
// local image: no registry serves the digest a node gave it.
func (r *Reader) Allowed(ref Ref) bool {
	if ref.Local {
		return false
	}
	_, ok := r.registries[ref.Registry]
	return ok
}

// SourceRepo is the repo that built the image, as host/path, or "" when its
// labels name none a repo fingerprint could spell. A digest names one build, so
// an answer is kept for the life of the reader.
func (r *Reader) SourceRepo(ctx context.Context, ref Ref) (string, error) {
	base, ok := r.registries[ref.Registry]
	if !ok || ref.Local {
		return "", ErrNotAllowed
	}
	r.mu.Lock()
	repo, known := r.cache[ref.Digest]
	at, failed := r.failed[ref.Digest]
	r.mu.Unlock()
	if known {
		return repo, nil
	}
	if failed && r.now().Sub(at) < retryAfter {
		return "", ErrRecentlyFailed
	}
	labels, err := r.labels(ctx, base, ref)
	if err != nil {
		r.mu.Lock()
		r.failed[ref.Digest] = r.now()
		r.mu.Unlock()
		return "", err
	}
	for _, key := range []string{"org.opencontainers.image.source", "org.label-schema.vcs-url"} {
		if name, ok := schema.RepoName(labels[key]); ok {
			repo = name
			break
		}
	}
	r.mu.Lock()
	r.cache[ref.Digest] = repo
	r.mu.Unlock()
	return repo, nil
}

type manifest struct {
	MediaType string `json:"mediaType"`
	Config    struct {
		Digest string `json:"digest"`
	} `json:"config"`
	Manifests []struct {
		Digest   string `json:"digest"`
		Platform struct {
			OS           string `json:"os"`
			Architecture string `json:"architecture"`
		} `json:"platform"`
	} `json:"manifests"`
}

var manifestTypes = strings.Join([]string{
	"application/vnd.oci.image.index.v1+json",
	"application/vnd.docker.distribution.manifest.list.v2+json",
	"application/vnd.oci.image.manifest.v1+json",
	"application/vnd.docker.distribution.manifest.v2+json",
}, ", ")

// labels reads an image's labels: its manifest, the linux/amd64 one of an index
// (or the first), and the config blob it names.
func (r *Reader) labels(ctx context.Context, base string, ref Ref) (map[string]string, error) {
	token := ""
	m, err := r.manifest(ctx, base, ref.Path, ref.Digest, &token)
	if err != nil {
		return nil, err
	}
	if len(m.Manifests) > 0 {
		pick := m.Manifests[0].Digest
		for _, e := range m.Manifests {
			if e.Platform.OS == "linux" && e.Platform.Architecture == "amd64" {
				pick = e.Digest
				break
			}
		}
		if m, err = r.manifest(ctx, base, ref.Path, pick, &token); err != nil {
			return nil, err
		}
	}
	if !digestShape.MatchString(m.Config.Digest) {
		return nil, errors.New("the manifest names no config")
	}
	body, err := r.get(ctx, base+"/v2/"+ref.Path+"/blobs/"+m.Config.Digest, "", &token, ref.Path, maxConfig)
	if err != nil {
		return nil, err
	}
	if !matches(body, m.Config.Digest) {
		return nil, errors.New("the config does not match its digest")
	}
	var config struct {
		Config struct {
			Labels map[string]string `json:"Labels"`
		} `json:"config"`
	}
	if err := json.Unmarshal(body, &config); err != nil {
		return nil, errors.New("the config is not the JSON expected")
	}
	return config.Config.Labels, nil
}

func (r *Reader) manifest(ctx context.Context, base, path, digest string, token *string) (manifest, error) {
	if !digestShape.MatchString(digest) {
		return manifest{}, errors.New("an index names a manifest by something other than a digest")
	}
	body, err := r.get(ctx, base+"/v2/"+path+"/manifests/"+digest, manifestTypes, token, path, maxManifest)
	if err != nil {
		return manifest{}, err
	}
	if !matches(body, digest) {
		return manifest{}, errors.New("the manifest does not match its digest")
	}
	var m manifest
	if err := json.Unmarshal(body, &m); err != nil {
		return manifest{}, errors.New("the manifest is not the JSON expected")
	}
	return m, nil
}

func matches(body []byte, digest string) bool {
	sum := sha256.Sum256(body)
	return "sha256:"+hex.EncodeToString(sum[:]) == digest
}

// get reads a URL on the registry, asking once for the anonymous pull token the
// registry's challenge names when it answers 401.
func (r *Reader) get(ctx context.Context, raw, accept string, token *string, path string, limit int64) ([]byte, error) {
	for try := 0; try < 2; try++ {
		resp, err := r.fetch(ctx, raw, accept, *token, limit)
		if connector.IsStatus(err, http.StatusUnauthorized) && try == 0 && resp != nil {
			var terr error
			if *token, terr = r.pullToken(ctx, resp.Header.Get("WWW-Authenticate"), path); terr != nil {
				return nil, terr
			}
			continue
		}
		if err != nil {
			return nil, err
		}
		return resp.Body, nil
	}
	return nil, errors.New("the registry refused its own pull token")
}

// fetch sends one read and follows the registry's redirects itself, since the
// client follows none: a registry sends a blob to a storage host. A redirect
// must be https (http only for a client that sends plain HTTP), may not name a
// private address over https, and drops the token when the host changes. At
// most maxHops are followed.
func (r *Reader) fetch(ctx context.Context, raw, accept, token string, limit int64) (*connector.Response, error) {
	current := raw
	for hop := 0; ; hop++ {
		resp, err := r.client.Do(ctx, func() (*connector.Request, error) {
			h := http.Header{}
			if accept != "" {
				h.Set("Accept", accept)
			}
			if token != "" {
				h.Set("Authorization", "Bearer "+token)
			}
			return &connector.Request{URL: current, API: apiName, Header: h, MaxBody: limit}, nil
		})
		if resp == nil || connector.CodeOf(err) != "redirect_refused" {
			return resp, err
		}
		if hop >= maxHops {
			return nil, errors.New("the registry redirected too many times")
		}
		from, err := url.Parse(current)
		if err != nil {
			return nil, errors.New("the registry's URL does not parse")
		}
		to, err := from.Parse(resp.Header.Get("Location"))
		if err != nil || resp.Header.Get("Location") == "" || to.Host == "" || to.User != nil {
			return nil, errors.New("the registry redirected to a place that is not a URL")
		}
		switch {
		case to.Scheme == "https":
			if connector.PrivateAddress(to.Hostname()) {
				return nil, errors.New("the registry redirected to a private address")
			}
		case to.Scheme == "http" && r.plain:
		default:
			return nil, errors.New("the registry redirected to a place that is not https")
		}
		if !strings.EqualFold(to.Host, from.Host) {
			token = ""
		}
		current = to.String()
	}
}

var challengeParam = regexp.MustCompile(`([a-z]+)="([^"]*)"`)

// pullToken asks the challenge's realm for an anonymous token to pull path. The
// realm must be https, unless the client allows plain HTTP, and is called with
// the service and the pull scope and nothing else.
func (r *Reader) pullToken(ctx context.Context, challenge, path string) (string, error) {
	scheme, params, ok := strings.Cut(challenge, " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return "", errors.New("the registry asks for credentials this reader does not have")
	}
	values := map[string]string{}
	for _, m := range challengeParam.FindAllStringSubmatch(params, -1) {
		values[m[1]] = m[2]
	}
	realm, err := r.client.BaseURL(values["realm"])
	if err != nil {
		return "", errors.New("the registry's token realm is not a URL this reader may call")
	}
	if connector.PrivateAddress(realm.Hostname()) && realm.Scheme == "https" {
		return "", errors.New("the registry's token realm is a private address")
	}
	// BaseURL drops a slash at the end. AWS's public registry answers the address
	// without it with a redirect.
	if strings.HasSuffix(values["realm"], "/") {
		realm.Path += "/"
	}
	q := url.Values{"scope": {"repository:" + path + ":pull"}}
	if values["service"] != "" {
		q.Set("service", values["service"])
	}
	realm.RawQuery = q.Encode()
	var t struct {
		Token       string `json:"token"`
		AccessToken string `json:"access_token"`
	}
	if _, err := r.client.GetJSON(ctx, connector.Request{URL: realm.String(), API: apiName, MaxBody: 1 << 20}, &t); err != nil {
		return "", fmt.Errorf("asking the registry for a pull token: %w", err)
	}
	if t.Token != "" {
		return t.Token, nil
	}
	if t.AccessToken != "" {
		return t.AccessToken, nil
	}
	return "", errors.New("the registry's token answer holds no token")
}
