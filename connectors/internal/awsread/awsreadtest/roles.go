package awsreadtest

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func roleAnswer(keyID, secret string) string {
	return fmt.Sprintf(`{"Code":"Success","Type":"AWS-HMAC","AccessKeyId":%q,"SecretAccessKey":%q,"Token":"role-token","Expiration":%q}`,
		keyID, secret, time.Now().UTC().Add(6*time.Hour).Format(time.RFC3339))
}

// NewRoleEndpoint starts a stand-in, on this machine only, for the address
// that gives an ECS task or an EKS pod its role's credentials. It returns the
// address for AWS_CONTAINER_CREDENTIALS_FULL_URI. It stops with the test.
func NewRoleEndpoint(t testing.TB, keyID, secret string) string {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, roleAnswer(keyID, secret))
	}))
	t.Cleanup(srv.Close)
	return srv.URL + "/v2/credentials/task"
}

// NewPodIdentity starts a stand-in, on this machine only, for the address that
// gives an EKS pod its role through Pod Identity. It answers only a request
// with the token in the file, as EKS does. It returns the address for
// AWS_CONTAINER_CREDENTIALS_FULL_URI and the file for
// AWS_CONTAINER_AUTHORIZATION_TOKEN_FILE. It stops with the test.
func NewPodIdentity(t testing.TB, keyID, secret string) (address, tokenFile string) {
	const token = "pod-identity-token"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != token {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, roleAnswer(keyID, secret))
	}))
	t.Cleanup(srv.Close)
	tokenFile = filepath.Join(t.TempDir(), "eks-pod-identity-token")
	if err := os.WriteFile(tokenFile, []byte(token), 0o600); err != nil {
		t.Fatal(err)
	}
	return srv.URL + "/v1/credentials", tokenFile
}

// NewInstance starts a stand-in, on this machine only, for the metadata
// address of an EC2 instance that has a role. It returns the address for
// AWS_EC2_METADATA_SERVICE_ENDPOINT. It stops with the test.
func NewInstance(t testing.TB, keyID, secret string) string {
	const roles = "/latest/meta-data/iam/security-credentials/"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPut && r.URL.Path == "/latest/api/token":
			w.Header().Set("X-Aws-Ec2-Metadata-Token-Ttl-Seconds", "300")
			fmt.Fprint(w, "metadata-token")
		case r.URL.Path == roles:
			fmt.Fprint(w, "reader")
		case r.URL.Path == roles+"reader":
			fmt.Fprint(w, roleAnswer(keyID, secret))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}
