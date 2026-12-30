// Package awsread is how the connectors that read AWS sign their requests:
// Signature Version 4 through the shared client, as a read-only identity of
// the customer's. The identity is an access key, or the default credential
// chain of the AWS SDK, and may assume a role on top of either. In the Docker
// image it is an IAM role and nothing else (RolesOnly).
package awsread

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"

	"github.com/trustabl/shadow-ai/connector"
)

// Client signs and sends one service's requests in one region.
type Client struct {
	HTTP  *connector.Client
	Creds aws.CredentialsProvider
	// Signer signs every try. Nil signs each request with a new SigV4 signer,
	// so a connector never needs the SDK itself, and a signing key derived for
	// one credential is never reused for another that shares its key id.
	Signer *v4.Signer
	// Service is the name AWS's service model signs it for.
	Service string
	Region  string
	// API names the request budget the requests count against.
	API  string
	Base *url.URL
}

// Do sends one request and decodes the answer into out. body may be nil and
// out may be nil. header adds to the request's. Every try is signed afresh,
// so a request the client sends again after AWS throttles it carries a new
// signature. A refusal is an *connector.APIError whose Code is the error type
// AWS named. A refused credential, a missing permission and throttling also
// carry the matching *connector.Problem, so the pass reads as what AWS said
// and not as its status alone (AWS answers a bad key with a 400 or a 403).
//
// template names the operation in errors and in the interaction log: the path
// with its ids written {id} (/runtimes/{id}/), or for a JSON 1.1 service its
// target behind a slash (/ECS.ListClusters). It must be a plain path, which
// the framework requires, or the log falls back to {} per segment.
//
// AWS throttles some services (ECS among them) with a 400 the framework does
// not retry. Do retries such a refusal, up to maxThrottleRetries times, with a
// backoff that doubles from throttleBackoff (or Retry-After, when AWS sends
// it), kept within maxThrottleWait, and stops when ctx ends. After the last
// try the refusal is returned, as rate_limited.
func (c *Client) Do(ctx context.Context, method, path, template string, query url.Values, body []byte, header http.Header, out any) error {
	u := *c.Base
	u.Path = c.Base.Path + path
	u.RawPath = ""
	u.RawQuery = query.Encode()
	target := u.String()
	build := func() (*connector.Request, error) {
		creds, err := c.Creds.Retrieve(ctx)
		if err != nil {
			return nil, connector.Problemf(connector.CodeCredentialRefused, "AWS gave no credential to sign the request with")
		}
		h := header.Clone()
		if h == nil {
			h = http.Header{}
		}
		if body != nil && h.Get("Content-Type") == "" {
			h.Set("Content-Type", "application/json")
		}
		var reader *bytes.Reader
		if body != nil {
			reader = bytes.NewReader(body)
		} else {
			reader = bytes.NewReader(nil)
		}
		req, err := http.NewRequestWithContext(ctx, method, target, reader)
		if err != nil {
			return nil, connector.Problemf(connector.CodeUnreachable, "the request could not be made")
		}
		req.Header = h
		sum := sha256.Sum256(body)
		signer := c.Signer
		if signer == nil {
			signer = v4.NewSigner()
		}
		if err := signer.SignHTTP(ctx, creds, req, hex.EncodeToString(sum[:]), c.Service, c.Region, time.Now().UTC()); err != nil {
			return nil, connector.Problemf(connector.CodeProviderError, "the request could not be signed")
		}
		return &connector.Request{Method: method, URL: target, Template: template, API: c.API, Header: req.Header, JSON: body}, nil
	}
	var resp *connector.Response
	var err error
	for retry := 0; ; retry++ {
		resp, err = c.HTTP.Do(ctx, build)
		if err == nil {
			break
		}
		if retry >= maxThrottleRetries || !throttledRefusal(resp, err) {
			return refusal(resp, err)
		}
		if sleepCtx(ctx, throttleWait(resp, retry)) != nil {
			return refusal(resp, err)
		}
	}
	if out != nil && len(resp.Body) > 0 {
		return resp.JSON(out)
	}
	return nil
}

// The error types AWS answers with when the credential is refused, a
// permission is missing, or it is throttling. A disabled opt-in region also
// answers UnrecognizedClientException: the credential is refused there.
var (
	refusedCredential = map[string]bool{
		"UnrecognizedClientException": true, "InvalidSignatureException": true,
		"IncompleteSignature": true, "IncompleteSignatureException": true,
		"InvalidClientTokenId": true, "SignatureDoesNotMatch": true,
		"ExpiredToken": true, "ExpiredTokenException": true,
		"MissingAuthenticationToken": true, "MissingAuthenticationTokenException": true,
		"InvalidAccessKeyId": true, "AuthFailure": true,
	}
	missingPermission = map[string]bool{
		"AccessDeniedException": true, "AccessDenied": true, "UnauthorizedOperation": true,
	}
	throttled = map[string]bool{
		"ThrottlingException": true, "Throttling": true, "TooManyRequestsException": true,
		"RequestLimitExceeded": true,
	}
)

// maxThrottleRetries is how many times a throttled request is sent again.
const maxThrottleRetries = 3

// maxThrottleWait is the longest wait between two tries.
const maxThrottleWait = 10 * time.Second

// throttleBackoff is the first wait before a throttled request is sent again;
// each later wait doubles it. A variable so a test can shorten it.
var throttleBackoff = 500 * time.Millisecond

// throttledRefusal reports whether err is a refusal AWS made because it is
// throttling, which the framework has not already retried (it retries 429,
// 502, 503 and 504 itself).
func throttledRefusal(resp *connector.Response, err error) bool {
	var ae *connector.APIError
	if resp == nil || !errors.As(err, &ae) {
		return false
	}
	switch ae.Status {
	case http.StatusTooManyRequests, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return false
	}
	return throttled[errorType(resp)]
}

// throttleWait is how long to wait before retry number retry+1 (from 0).
func throttleWait(resp *connector.Response, retry int) time.Duration {
	wait := throttleBackoff << uint(retry)
	if ra := strings.TrimSpace(resp.Header.Get("Retry-After")); ra != "" {
		if secs, err := strconv.ParseInt(ra, 10, 64); err == nil && secs >= 0 {
			wait = time.Duration(min(secs, int64(maxThrottleWait/time.Second))) * time.Second
		}
	}
	return min(wait, maxThrottleWait)
}

// sleepCtx waits for d or until ctx ends, whichever is first.
func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// refusal names AWS's error type on the refusal, and adds the problem it
// means when it is one of the types above.
func refusal(resp *connector.Response, err error) error {
	var ae *connector.APIError
	if !errors.As(err, &ae) {
		return err
	}
	kind := errorType(resp)
	if kind == "" {
		return err
	}
	if ae.Code == "" {
		ae.Code = kind
	}
	var code string
	switch {
	case refusedCredential[kind]:
		code = connector.CodeCredentialRefused
	case missingPermission[kind]:
		code = connector.CodeMissingPermission
	case throttled[kind]:
		code = connector.CodeRateLimited
	default:
		return err
	}
	return fmt.Errorf("%w: %w", connector.Problemf(code, "AWS refused the request: %s", kind), err)
}

// errorType is the error type of an AWS refusal: the X-Amzn-ErrorType header,
// or the __type or code field of a JSON body, without its namespace
// ("com.amazonaws.ecs#") or what follows a colon. It is kept only if it looks
// like a code.
func errorType(resp *connector.Response) string {
	if resp == nil {
		return ""
	}
	kind := resp.Header.Get("X-Amzn-ErrorType")
	if kind == "" {
		var body struct {
			Type string `json:"__type"`
			Code string `json:"code"`
		}
		if json.Unmarshal(resp.Body, &body) == nil {
			kind = body.Type
			if kind == "" {
				kind = body.Code
			}
		}
	}
	if i := strings.IndexByte(kind, ':'); i >= 0 {
		kind = kind[:i]
	}
	if i := strings.LastIndexByte(kind, '#'); i >= 0 {
		kind = kind[i+1:]
	}
	return connector.SafeCode(strings.TrimSpace(kind))
}
