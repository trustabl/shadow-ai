package fakeorg_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connectors/google/googletest"
	"github.com/trustabl/shadow-ai/e2e/fakeorg"
	"github.com/trustabl/shadow-ai/signatures"
)

// signsIn lets a request through that gets a token or asks whose the login is, and answers
// any other with its status, as a service does with a login that it takes and that may read
// nothing there.
type signsIn int

func (status signsIn) RoundTrip(r *http.Request) (*http.Response, error) {
	token := r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/token")
	if token || slices.Contains([]string{"/auth.test", "/key/info", "/v1/auth/email/me"}, r.URL.Path) {
		return http.DefaultTransport.RoundTrip(r)
	}
	return &http.Response{StatusCode: int(status), Status: http.StatusText(int(status)), Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1,
		Header: http.Header{"Content-Type": {"application/json"}}, Body: http.NoBody, Request: r}, nil
}

type down struct{}

func (down) RoundTrip(*http.Request) (*http.Response, error) { return nil, errors.New("no route") }

// wrongLogin is the same job with a login that its service does not take: another key
// where it signs with one, else the value with another end. It is false for a source that
// needs none.
func wrongLogin(t *testing.T, job connector.Job) (connector.Job, bool) {
	t.Helper()
	job.Settings, job.Credential = maps.Clone(job.Settings), maps.Clone(job.Credential)
	if len(job.Credential) == 0 && job.Settings["token_file"] == "" {
		return job, false
	}
	if job.Settings["token_file"] != "" {
		file := filepath.Join(t.TempDir(), "token")
		if err := os.WriteFile(file, []byte("another-token\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		job.Settings["token_file"] = file
	}
	for name, v := range job.Credential {
		switch {
		case strings.HasPrefix(strings.TrimSpace(v), "{"):
			job.Credential[name], _ = googletest.ServiceAccountKey(t)
		case strings.Contains(v, "PRIVATE KEY"):
			key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
			if err != nil {
				t.Fatal(err)
			}
			der, err := x509.MarshalPKCS8PrivateKey(key)
			if err != nil {
				t.Fatal(err)
			}
			job.Credential[name] = string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
		default:
			job.Credential[name] = v[:len(v)-1] + "x"
		}
	}
	return job, true
}

// A trial tells a login that works from one that does not, for every source: it asks a
// few times where a run asks thousands, and still says the same.
func TestTryEverySource(t *testing.T) {
	bundle, err := signatures.Embedded()
	if err != nil {
		t.Fatal(err)
	}
	day, err := time.Parse("2006-01-02", bundle.Version)
	if err != nil {
		t.Fatal(err)
	}
	now := day.AddDate(0, 0, 3)
	org := fakeorg.Start(t, now)
	try := func(job connector.Job, through http.RoundTripper) string {
		job.Settings, job.Credential = maps.Clone(job.Settings), maps.Clone(job.Credential)
		r := connector.Runner{Client: org.Client, Endpoints: org.Endpoints, Signatures: bundle, Now: func() time.Time { return now }}
		if through != nil {
			r.Client.Transport = through
		}
		err := r.Try(context.Background(), job)
		if err == nil {
			return ""
		}
		if p := connector.ProblemOf(err); p != nil {
			return p.Code
		}
		return err.Error()
	}
	// These connect with a transport of their own, so only their fake answers them.
	own := map[string]bool{"a2a-cards": true, "cluster-kubernetes": true}
	for _, job := range org.Jobs {
		id := job.Connector.Info().ID
		if got := try(job, nil); got != "" {
			t.Errorf("%s: a login that works: %s", id, got)
		}
		wrong, ok := wrongLogin(t, job)
		if !ok {
			continue
		}
		if got := try(wrong, nil); got != connector.CodeCredentialRefused {
			t.Errorf("%s: a wrong login: %q", id, got)
		}
		if own[id] {
			continue
		}
		if got := try(job, signsIn(http.StatusForbidden)); got != connector.CodeMissingPermission && got != connector.CodeNotLicensed {
			t.Errorf("%s: a login that may read nothing: %q", id, got)
		}
		if got := try(job, signsIn(http.StatusServiceUnavailable)); got != connector.CodeProviderError {
			t.Errorf("%s: a service that is broken: %q", id, got)
		}
		if got := try(job, down{}); got != connector.CodeUnreachable {
			t.Errorf("%s: no answer: %q", id, got)
		}
	}
}
