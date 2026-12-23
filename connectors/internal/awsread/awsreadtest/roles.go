package awsreadtest

import (
	"fmt"
	"net/http"
	"net/http/httptest"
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
