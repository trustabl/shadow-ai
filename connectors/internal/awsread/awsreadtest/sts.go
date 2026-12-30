package awsreadtest

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

// AssumeCall is what one AssumeRole call asked for.
type AssumeCall struct {
	RoleARN, SessionName, ExternalID string
	// AccessKeyID is the key the call was signed with.
	AccessKeyID string
}

// STS is a stand-in for the security token service. It answers
// GetCallerIdentity, AssumeRole and AssumeRoleWithWebIdentity in XML, counts the calls, and can refuse.
type STS struct {
	// URL is its base URL, for Auth.STSEndpoint or an Endpoints override.
	URL string

	mu       sync.Mutex
	identity int
	assumed  []AssumeCall
	refuse   int
	// RoleKeyID, RoleSecret and RoleToken are the credentials AssumeRole gives.
	RoleKeyID, RoleSecret, RoleToken string
}

// NewSTS starts the stand-in. It stops with the test.
func NewSTS(t testing.TB) *STS {
	s := &STS{RoleKeyID: "ASIAROLEKEY000000001", RoleSecret: "role-secret-value", RoleToken: "role-session-token"}
	srv := httptest.NewServer(http.HandlerFunc(s.serve))
	t.Cleanup(srv.Close)
	s.URL = srv.URL
	return s
}

// Refuse makes every later call answer with status and an InvalidClientTokenId
// error. Zero stops refusing.
func (s *STS) Refuse(status int) {
	s.mu.Lock()
	s.refuse = status
	s.mu.Unlock()
}

// CallerIdentityCalls is how many GetCallerIdentity calls came in.
func (s *STS) CallerIdentityCalls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.identity
}

// AssumeCalls lists the AssumeRole calls in order.
func (s *STS) AssumeCalls() []AssumeCall {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]AssumeCall(nil), s.assumed...)
}

var credentialField = regexp.MustCompile(`Credential=([^/,\s]+)/`)

func (s *STS) serve(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	refuse := s.refuse
	action := r.PostForm.Get("Action")
	switch {
	case refuse != 0:
	case action == "GetCallerIdentity":
		s.identity++
	case action == "AssumeRole":
		call := AssumeCall{
			RoleARN:     r.PostForm.Get("RoleArn"),
			SessionName: r.PostForm.Get("RoleSessionName"),
			ExternalID:  r.PostForm.Get("ExternalId"),
		}
		if m := credentialField.FindStringSubmatch(r.Header.Get("Authorization")); m != nil {
			call.AccessKeyID = m[1]
		}
		s.assumed = append(s.assumed, call)
	}
	s.mu.Unlock()

	w.Header().Set("Content-Type", "text/xml")
	if refuse != 0 {
		w.WriteHeader(refuse)
		fmt.Fprint(w, `<ErrorResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/"><Error><Type>Sender</Type><Code>InvalidClientTokenId</Code><Message>The security token included in the request is invalid.</Message></Error><RequestId>req-1</RequestId></ErrorResponse>`)
		return
	}
	switch action {
	case "GetCallerIdentity":
		fmt.Fprint(w, `<GetCallerIdentityResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/"><GetCallerIdentityResult><Arn>arn:aws:iam::111122223333:user/reader</Arn><UserId>AIDAEXAMPLE</UserId><Account>111122223333</Account></GetCallerIdentityResult><ResponseMetadata><RequestId>req-2</RequestId></ResponseMetadata></GetCallerIdentityResponse>`)
	case "AssumeRole":
		expires := time.Now().UTC().Add(time.Hour).Format("2006-01-02T15:04:05Z")
		role := r.PostForm.Get("RoleArn")
		name := strings.ReplaceAll(role[strings.LastIndex(role, "/")+1:], "&", "")
		fmt.Fprintf(w, `<AssumeRoleResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/"><AssumeRoleResult><Credentials><AccessKeyId>%s</AccessKeyId><SecretAccessKey>%s</SecretAccessKey><SessionToken>%s</SessionToken><Expiration>%s</Expiration></Credentials><AssumedRoleUser><AssumedRoleId>AROAEXAMPLE:%s</AssumedRoleId><Arn>arn:aws:sts::111122223333:assumed-role/%s</Arn></AssumedRoleUser></AssumeRoleResult><ResponseMetadata><RequestId>req-3</RequestId></ResponseMetadata></AssumeRoleResponse>`,
			s.RoleKeyID, s.RoleSecret, s.RoleToken, expires, r.PostForm.Get("RoleSessionName"), name)
	case "AssumeRoleWithWebIdentity":
		expires := time.Now().UTC().Add(time.Hour).Format("2006-01-02T15:04:05Z")
		fmt.Fprintf(w, `<AssumeRoleWithWebIdentityResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/"><AssumeRoleWithWebIdentityResult><Credentials><AccessKeyId>%s</AccessKeyId><SecretAccessKey>%s</SecretAccessKey><SessionToken>%s</SessionToken><Expiration>%s</Expiration></Credentials></AssumeRoleWithWebIdentityResult><ResponseMetadata><RequestId>req-4</RequestId></ResponseMetadata></AssumeRoleWithWebIdentityResponse>`,
			s.RoleKeyID, s.RoleSecret, s.RoleToken, expires)
	default:
		w.WriteHeader(http.StatusBadRequest)
	}
}
