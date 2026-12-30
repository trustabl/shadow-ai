// Package tracestore holds what the sources that read a trace store over HTTP share:
// their settings, how they sign in, and the reading of one answer. Everything is read
// with GET. What is taken from a trace is up to connectors/internal/traces.
package tracestore

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connectors/internal/platform"
	"github.com/trustabl/shadow-ai/connectors/internal/traces"
)

// The gaps these sources have beside those in the traces package.
const (
	// GapBeforeWindow: only the last days are read, so an agent that has not run
	// since then is not seen. Always named.
	GapBeforeWindow = "traces-before-window"
	// GapUnreadable: some of the traces that were asked for could not be read, or only
	// a part of one.
	GapUnreadable = "traces-unreadable"
)

// Ambient names how a store is read when no credential is given
// (connector.Spec.Ambient). Both stores have no sign-in until somebody puts one in
// front of them.
const Ambient = "open access of a store with no sign-in"

// How far back a run reads, in days.
const (
	defaultDays = 7
	maxDays     = 30
)

// Spec is what these sources take: the store's address, how many days to read, the
// settings of its own, and a credential when it wants one.
func Spec(requirement, permission string, own ...connector.Field) connector.Spec {
	return connector.Spec{
		Settings: append([]connector.Field{
			{Name: "url", Required: true, Check: platform.CheckURL},
			{Name: "days", Check: checkDays},
		}, own...),
		Credentials: []connector.CredentialForm{
			{Name: "bearer_token", Fields: []connector.Field{{Name: "token", Required: true, Check: platform.CheckToken}}},
			{Name: "user_password", Fields: []connector.Field{{Name: "user", Required: true, Check: checkUser}, {Name: "password", Required: true, Check: checkText}}},
		},
		AddressSettings: []string{"url"},
		Ambient:         Ambient,
		Requirements:    []string{requirement},
		Permissions:     []string{permission},
	}
}

func checkDays(v string) string {
	if days, err := strconv.Atoi(strings.TrimSpace(v)); err != nil || days < 1 || days > maxDays {
		return "must be a whole number from 1 to " + strconv.Itoa(maxDays)
	}
	return ""
}

func checkUser(v string) string {
	if strings.Contains(v, ":") {
		return "must not hold a colon"
	}
	return checkText(v)
}

func checkText(v string) string {
	if strings.ContainsFunc(v, unicode.IsControl) {
		return "must be one line"
	}
	return ""
}

// Since is the start of the time to read.
func Since(in connector.Input) time.Time {
	days, err := strconv.Atoi(strings.TrimSpace(in.Settings["days"]))
	if err != nil || days < 1 || days > maxDays {
		days = defaultDays
	}
	return in.Now.AddDate(0, 0, -days)
}

// Server is one trace store and the credential it is read with.
type Server struct {
	// Explain words a refusal of this store's own for a person. It is given the
	// status and the answer, which it must never repeat, and returns nil for one it
	// does not know. It may be nil.
	Explain func(status int, answer string) *connector.Problem
	// Odd is true once an answer held a value of another type than the API documents.
	// That value is lost, and the source has a gap to name.
	Odd bool

	client *connector.Client
	base   *url.URL
	header http.Header
	api    string
}

// Open is the store that the settings name. Its requests count against the budget of
// api, and header goes with each of them.
func Open(in connector.Input, api string, header http.Header) (*Server, error) {
	base, err := in.Client.BaseURL(in.Settings["url"])
	if err != nil {
		return nil, connector.Problemf(connector.CodeNotConnected, "the url setting is not usable: %v", err)
	}
	header = header.Clone()
	if header == nil {
		header = http.Header{}
	}
	if token := in.Credential["token"]; token != "" {
		header.Set("Authorization", "Bearer "+token)
	} else if user, password := in.Credential["user"], in.Credential["password"]; user != "" {
		header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(user+":"+password)))
	}
	return &Server{client: in.Client, base: base, header: header, api: api}, nil
}

// What can be wrong with an answer that is no refusal.
var (
	// ErrTooMuch: it is larger than a run takes. Less can be asked for.
	ErrTooMuch = connector.Problemf(connector.CodeProviderError, "an answer was larger than one run reads")
	// ErrNotJSON: it is something else, such as a web page.
	ErrNotJSON = connector.Problemf(connector.CodeProviderError, "an answer was not the JSON that the API documents")
)

// Get reads the answer at path into v. template is the path with its ids written
// {id}, for the log. A field of the wrong type costs that field only, and sets Odd.
func (s *Server) Get(ctx context.Context, path, template string, query url.Values, v any) error {
	u := *s.base
	u.Path += path
	u.RawQuery = query.Encode()
	resp, err := s.client.Do(ctx, func() (*connector.Request, error) {
		return &connector.Request{URL: u.String(), Template: template, API: s.api, Header: s.header}, nil
	})
	var refused *connector.APIError
	var problem *connector.Problem
	switch {
	case errors.As(err, &refused):
		return s.explain(refused, resp)
	case errors.As(err, &problem) && problem.Code == connector.CodeProviderError:
		// The client has no other such problem with a request that was sent.
		return ErrTooMuch
	case err != nil:
		return err
	case traces.Crowded(resp.Body, traces.MaxValues):
		return ErrTooMuch
	}
	var wrongType *json.UnmarshalTypeError
	switch err := json.Unmarshal(resp.Body, v); {
	case errors.As(err, &wrongType) && wrongType.Field != "":
		s.Odd = true
	case err != nil:
		return ErrNotJSON
	}
	return nil
}

func (s *Server) explain(refused *connector.APIError, resp *connector.Response) error {
	if s.Explain != nil && resp != nil {
		if problem := s.Explain(refused.Status, string(resp.Body)); problem != nil {
			return problem
		}
	}
	if refused.Status == http.StatusUnauthorized && s.header.Get("Authorization") == "" {
		return connector.Problemf(connector.CodeNotConnected, "the server wants a sign-in and none is set. Give a token, or a user and a password")
	}
	return refused
}

// Ends tells whether an error leaves nothing more to ask: the pass is over, or it has
// sent all the requests it may.
func Ends(ctx context.Context, err error) bool {
	return ctx.Err() != nil || errors.Is(err, connector.ErrBudgetSpent)
}

// Reason is why err leaves a gap.
func Reason(err error) string {
	if errors.Is(err, ErrTooMuch) {
		return connector.CodeLimitReached
	}
	return platform.GapReason(err)
}

// AddGap names a gap, unless the pass is over: the run names that itself.
func AddGap(ctx context.Context, out *connector.Output, name, reason string) {
	if ctx.Err() == nil {
		out.AddGap(name, reason)
	}
}
