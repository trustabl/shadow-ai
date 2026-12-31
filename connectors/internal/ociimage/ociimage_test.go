package ociimage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connector/connectortest"
)

func digestOf(b []byte) string {
	s := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(s[:])
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// registry is a fake OCI registry: an index over two platforms, each manifest
// naming a config, and a bearer challenge first, as Docker Hub and GHCR answer.
type registry struct {
	*httptest.Server
	index, amd64, arm64, config []byte
	blobs                       map[string][]byte
	reads                       atomic.Int32
	tamper                      bool
	// blobHost, when set, is where config blobs are redirected to.
	blobHost string
	// tokenPath is the path of the token address that the challenge names.
	tokenPath string
}

func newRegistry(t *testing.T, labels map[string]string) *registry {
	t.Helper()
	r := &registry{tokenPath: "/token"}
	r.config = mustJSON(t, map[string]any{"architecture": "amd64", "config": map[string]any{"Labels": labels}})
	armConfig := mustJSON(t, map[string]any{"architecture": "arm64", "config": map[string]any{"Labels": map[string]string{"org.opencontainers.image.source": "https://github.com/wrong/platform"}}})
	r.amd64 = mustJSON(t, map[string]any{"mediaType": "application/vnd.oci.image.manifest.v1+json", "config": map[string]any{"digest": digestOf(r.config)}})
	r.arm64 = mustJSON(t, map[string]any{"mediaType": "application/vnd.oci.image.manifest.v1+json", "config": map[string]any{"digest": digestOf(armConfig)}})
	r.index = mustJSON(t, map[string]any{"mediaType": "application/vnd.oci.image.index.v1+json", "manifests": []any{
		map[string]any{"digest": digestOf(r.arm64), "platform": map[string]string{"os": "linux", "architecture": "arm64"}},
		map[string]any{"digest": digestOf(r.amd64), "platform": map[string]string{"os": "linux", "architecture": "amd64"}},
	}})
	r.blobs = map[string][]byte{digestOf(r.index): r.index, digestOf(r.amd64): r.amd64, digestOf(r.arm64): r.arm64, digestOf(r.config): r.config, digestOf(armConfig): armConfig}
	r.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == r.tokenPath {
			if got := req.URL.Query().Get("scope"); got != "repository:team/agent:pull" {
				t.Errorf("token scope = %q", got)
			}
			_, _ = w.Write([]byte(`{"token":"pull-token"}`))
			return
		}
		if req.Header.Get("Authorization") != "Bearer pull-token" {
			w.Header().Set("WWW-Authenticate", `Bearer realm="`+r.URL+r.tokenPath+`",service="fake-registry",scope="repository:team/agent:pull"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		r.reads.Add(1)
		digest := req.URL.Path[strings.LastIndex(req.URL.Path, "/")+1:]
		body, ok := r.blobs[digest]
		if !ok || !strings.HasPrefix(req.URL.Path, "/v2/team/agent/") {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if r.blobHost != "" && strings.Contains(req.URL.Path, "/blobs/") {
			http.Redirect(w, req, r.blobHost+"/storage/"+digest+"?sig=abc", http.StatusTemporaryRedirect)
			return
		}
		if r.tamper {
			body = append([]byte(" "), body...)
		}
		_, _ = w.Write(body)
	}))
	t.Cleanup(r.Close)
	return r
}

func reader(t *testing.T, r *registry) (*Reader, Ref) {
	t.Helper()
	host := strings.TrimPrefix(r.URL, "http://")
	rd, err := NewReader(connectortest.Client(), []string{"http://" + host})
	if err != nil {
		t.Fatal(err)
	}
	ref, ok := ParseRef(host + "/team/agent@" + digestOf(r.index))
	if !ok {
		t.Fatal("the test reference does not parse")
	}
	return rd, ref
}

func TestParseRef(t *testing.T) {
	d := "sha256:" + strings.Repeat("a1", 32)
	for in, want := range map[string]Ref{
		"registry:5000/support-agent@" + d:            {Registry: "registry:5000", Path: "support-agent", Digest: d},
		"docker.io/library/busybox@" + d:              {Registry: "docker.io", Path: "library/busybox", Digest: d},
		"busybox@" + d:                                {Registry: "docker.io", Path: "library/busybox", Digest: d},
		"ghcr.io/acme/agents/support:1.2@" + d:        {Registry: "ghcr.io", Path: "acme/agents/support", Digest: d},
		"rancher/local-path-provisioner:v0.0.30@" + d: {Registry: "docker.io", Path: "rancher/local-path-provisioner", Digest: d},
		"docker-pullable://ghcr.io/acme/agent@" + d:   {Registry: "ghcr.io", Path: "acme/agent", Digest: d},
	} {
		got, ok := ParseRef(in)
		if !ok || got != want {
			t.Errorf("ParseRef(%q) = %+v, %v; want %+v", in, got, ok, want)
		}
	}
	for _, bad := range []string{"busybox:1.37.0", "sha256:" + strings.Repeat("a1", 32), "UPPER/case@" + d, "a/../b@" + d, "x@sha256:short"} {
		if _, ok := ParseRef(bad); ok {
			t.Errorf("ParseRef(%q) was accepted", bad)
		}
	}
}

// The repo comes from the amd64 image's config, behind an index and a bearer
// challenge, and a digest read once is never read again.
// An image loaded onto the node has a bare digest for its id. The first name
// that reads as an image names it; without one the ref is the digest alone.
func TestLocalRef(t *testing.T) {
	id := "sha256:" + strings.Repeat("1f", 32)
	tests := []struct {
		name, id string
		names    []string
		want     string
		ok       bool
	}{
		{"containerd id, runtime's name", id, []string{"lab.local/support-bot:1", ""}, "lab.local/support-bot@" + id, true},
		{"cri-dockerd id", "docker://" + id, []string{"busybox:1.37.0"}, "docker.io/library/busybox@" + id, true},
		{"runtime calls it by id, the pod names it", id, []string{id, "ghcr.io/acme/agent@sha256:" + strings.Repeat("2e", 32)}, "ghcr.io/acme/agent@" + id, true},
		{"no name", id, []string{id, ""}, id, true},
		{"a name that does not read", id, []string{"Not An Image"}, id, true},
		{"a pulled image's id is not local", "ghcr.io/acme/agent@" + id, nil, "", false},
		{"not a digest", "sha256:abc", nil, "", false},
		{"empty", "", nil, "", false},
	}
	for _, tc := range tests {
		ref, ok := LocalRef(tc.id, tc.names...)
		if ok != tc.ok {
			t.Errorf("%s: ok = %v", tc.name, ok)
			continue
		}
		if !ok {
			continue
		}
		if !ref.Local || ref.Digest != id || ref.String() != tc.want {
			t.Errorf("%s: ref = %+v (%s), want %s", tc.name, ref, ref.String(), tc.want)
		}
	}
}

// A local image's digest is the node's id for it: the reader never asks a
// registry for it, even one the pass named.
func TestSourceRepo_NeverReadsALocalImage(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()
	host := strings.TrimPrefix(srv.URL, "http://")
	r, err := NewReader(connectortest.Client(), []string{srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	ref, _ := LocalRef("sha256:"+strings.Repeat("1f", 32), host+"/acme/agent:1")
	if r.Allowed(ref) {
		t.Error("a local image is allowed")
	}
	if _, err := r.SourceRepo(context.Background(), ref); !errors.Is(err, ErrNotAllowed) {
		t.Errorf("err = %v, want ErrNotAllowed", err)
	}
	if hits.Load() != 0 {
		t.Errorf("registry asked %d times", hits.Load())
	}
}

func TestSourceRepo_ReadsTheLabelBehindAnIndex(t *testing.T) {
	r := newRegistry(t, map[string]string{"org.opencontainers.image.source": "https://github.com/Acme-Agents/Support-Agent.git"})
	rd, ref := reader(t, r)
	repo, err := rd.SourceRepo(context.Background(), ref)
	if err != nil || repo != "github.com/acme-agents/support-agent" {
		t.Fatalf("SourceRepo = %q, %v", repo, err)
	}
	reads := r.reads.Load()
	again, err := rd.SourceRepo(context.Background(), ref)
	if err != nil || again != repo {
		t.Fatalf("second SourceRepo = %q, %v", again, err)
	}
	if r.reads.Load() != reads {
		t.Error("a digest names one build: its answer is kept")
	}
}

// The token address of AWS's public registry ends with a slash, and without it the
// registry answers with a redirect.
func TestSourceRepo_KeepsTheSlashOfTheTokenAddress(t *testing.T) {
	r := newRegistry(t, map[string]string{"org.opencontainers.image.source": "https://github.com/acme/agent"})
	r.tokenPath = "/token/"
	rd, ref := reader(t, r)
	if repo, err := rd.SourceRepo(context.Background(), ref); err != nil || repo != "github.com/acme/agent" {
		t.Fatalf("SourceRepo = %q, %v", repo, err)
	}
}

// No label, or a label that is not a repo, is no repo; a registry that sends a
// manifest other than the one its digest names is not believed.
func TestSourceRepo_NoRepoAndATamperedManifest(t *testing.T) {
	r := newRegistry(t, map[string]string{"org.opencontainers.image.source": "https://user:pw@git.corp/x"})
	rd, ref := reader(t, r)
	if repo, err := rd.SourceRepo(context.Background(), ref); err != nil || repo != "" {
		t.Fatalf("SourceRepo = %q, %v; want none", repo, err)
	}

	r2 := newRegistry(t, map[string]string{"org.label-schema.vcs-url": "https://gitlab.com/acme/agent"})
	rd2, ref2 := reader(t, r2)
	if repo, err := rd2.SourceRepo(context.Background(), ref2); err != nil || repo != "gitlab.com/acme/agent" {
		t.Fatalf("the older label: %q, %v", repo, err)
	}

	r3 := newRegistry(t, map[string]string{"org.opencontainers.image.source": "https://github.com/acme/agent"})
	r3.tamper = true
	rd3, ref3 := reader(t, r3)
	_, err := rd3.SourceRepo(context.Background(), ref3)
	if err == nil || !strings.Contains(err.Error(), "does not match its digest") {
		t.Fatalf("a tampered manifest: %v", err)
	}
}

// A registry the pass did not name is never called.
func TestSourceRepo_OnlyRegistriesNamed(t *testing.T) {
	called := false
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { called = true }))
	defer other.Close()
	rd, err := NewReader(connectortest.Client(), []string{"ghcr.io"})
	if err != nil {
		t.Fatal(err)
	}
	ref, ok := ParseRef(strings.TrimPrefix(other.URL, "http://") + "/team/agent@sha256:" + strings.Repeat("0", 64))
	if !ok {
		t.Fatal("the reference does not parse")
	}
	if rd.Allowed(ref) {
		t.Error("an unnamed registry is allowed")
	}
	if _, err := rd.SourceRepo(context.Background(), ref); !errors.Is(err, ErrNotAllowed) {
		t.Errorf("error = %v, want ErrNotAllowed", err)
	}
	if called {
		t.Error("an unnamed registry was called")
	}
	strict := connector.NewClient(connector.ClientOptions{})
	if _, err := NewReader(strict, []string{"http://registry.corp.example"}); err == nil {
		t.Error("plain HTTP was taken by a client that does not allow it")
	}
}

// Setup asks CheckRegistry and a pass asks NewReader, so the two take the same entries.
func TestCheckRegistry(t *testing.T) {
	for want, entries := range map[bool][]string{
		// The one with http is for a client that allows it, as here:
		// connector.Client.CheckAddresses refuses it for everyone else.
		true: {"ghcr.io", " GHCR.io ", "docker.io", "localhost:5000", "registry.corp.example:5000",
			"https://registry.corp.example", "http://registry.corp.example"},
		false: {"ghcr.io/acme", "https://ghcr.io/acme", "ghcr.io/", "ghcr.io:port", "dana@ghcr.io",
			"ftp://ghcr.io", "not a host!", ""},
	} {
		for _, entry := range entries {
			if why := CheckRegistry(entry); (why == "") != want {
				t.Errorf("CheckRegistry(%q) = %q", entry, why)
			}
			if _, err := NewReader(connectortest.Client(), []string{entry}); (err == nil) != want {
				t.Errorf("NewReader with %q: %v", entry, err)
			}
		}
	}
}

// A read that failed is not tried again for a while.
func TestSourceRepo_AFailureStandsForAWhile(t *testing.T) {
	r := newRegistry(t, map[string]string{"org.opencontainers.image.source": "https://github.com/acme/agent"})
	r.tamper = true
	rd, ref := reader(t, r)
	clock := time.Date(2026, 11, 8, 3, 0, 0, 0, time.UTC)
	rd.now = func() time.Time { return clock }
	if _, err := rd.SourceRepo(context.Background(), ref); err == nil {
		t.Fatal("a tampered registry was believed")
	}
	reads := r.reads.Load()
	if _, err := rd.SourceRepo(context.Background(), ref); !errors.Is(err, ErrRecentlyFailed) {
		t.Fatalf("error = %v, want ErrRecentlyFailed", err)
	}
	if r.reads.Load() != reads {
		t.Error("a failed digest was asked again")
	}
	r.tamper = false
	clock = clock.Add(11 * time.Minute)
	if repo, err := rd.SourceRepo(context.Background(), ref); err != nil || repo != "github.com/acme/agent" {
		t.Fatalf("after the wait: %q, %v", repo, err)
	}
}

// A blob moved to a storage host is followed, and the pull token stays home.
func TestSourceRepo_FollowsARedirectWithoutTheToken(t *testing.T) {
	var storageReads atomic.Int32
	r := newRegistry(t, map[string]string{"org.opencontainers.image.source": "https://github.com/acme/agent"})
	storage := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		storageReads.Add(1)
		if req.Header.Get("Authorization") != "" {
			t.Error("the pull token went to the storage host")
		}
		if req.URL.Query().Get("sig") != "abc" {
			t.Error("the storage link lost its query")
		}
		_, _ = w.Write(r.blobs[req.URL.Path[strings.LastIndex(req.URL.Path, "/")+1:]])
	}))
	defer storage.Close()
	r.blobHost = storage.URL
	rd, ref := reader(t, r)
	repo, err := rd.SourceRepo(context.Background(), ref)
	if err != nil || repo != "github.com/acme/agent" {
		t.Fatalf("SourceRepo = %q, %v", repo, err)
	}
	if storageReads.Load() != 1 {
		t.Errorf("storage reads = %d, want 1", storageReads.Load())
	}
}

func TestSourceRepo_RefusesARedirectToAPrivateAddress(t *testing.T) {
	var reads atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		reads.Add(1)
		http.Redirect(w, req, "https://169.254.169.254/latest/meta-data", http.StatusFound)
	}))
	defer srv.Close()
	host := strings.TrimPrefix(srv.URL, "http://")
	rd, err := NewReader(connectortest.Client(), []string{"http://" + host})
	if err != nil {
		t.Fatal(err)
	}
	ref, _ := ParseRef(host + "/team/agent@sha256:" + strings.Repeat("1", 64))
	_, err = rd.SourceRepo(context.Background(), ref)
	if err == nil || !strings.Contains(err.Error(), "private address") {
		t.Fatalf("error = %v, want a refusal of the private address", err)
	}
	if reads.Load() != 1 {
		t.Errorf("requests = %d, want 1", reads.Load())
	}
	// A plain http link to a name that is not https is refused by a strict client.
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		http.Redirect(w, req, "ftp://storage.example/blob", http.StatusFound)
	}))
	defer srv2.Close()
	host2 := strings.TrimPrefix(srv2.URL, "http://")
	rd2, _ := NewReader(connectortest.Client(), []string{"http://" + host2})
	ref2, _ := ParseRef(host2 + "/team/agent@sha256:" + strings.Repeat("2", 64))
	if _, err := rd2.SourceRepo(context.Background(), ref2); err == nil || !strings.Contains(err.Error(), "not https") {
		t.Errorf("a non-https redirect: %v", err)
	}
}

func TestSourceRepo_StopsAfterFiveHops(t *testing.T) {
	var reads atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		reads.Add(1)
		http.Redirect(w, req, "/v2/team/agent/manifests/sha256:"+strings.Repeat("3", 64)+"?hop="+string(rune('a'+int(reads.Load()))), http.StatusTemporaryRedirect)
	}))
	defer srv.Close()
	host := strings.TrimPrefix(srv.URL, "http://")
	rd, err := NewReader(connectortest.Client(), []string{"http://" + host})
	if err != nil {
		t.Fatal(err)
	}
	ref, _ := ParseRef(host + "/team/agent@sha256:" + strings.Repeat("3", 64))
	_, err = rd.SourceRepo(context.Background(), ref)
	if err == nil || !strings.Contains(err.Error(), "too many times") {
		t.Fatalf("error = %v, want too many redirects", err)
	}
	if reads.Load() != 6 {
		t.Errorf("requests = %d, want the first plus five hops", reads.Load())
	}
}

func TestPrivateAddress(t *testing.T) {
	for _, h := range []string{"127.0.0.1", "10.0.0.5", "169.254.169.254", "192.168.1.1", "[::1]", "0.0.0.0", "fd00::1"} {
		if !connector.PrivateAddress(h) {
			t.Errorf("%s is not private", h)
		}
	}
	for _, h := range []string{"auth.docker.io", "8.8.8.8", "ghcr.io", ""} {
		if connector.PrivateAddress(h) {
			t.Errorf("%s is private", h)
		}
	}
}
