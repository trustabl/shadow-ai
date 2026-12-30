package tracestest

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"sync"
	"time"
)

// Fixture is what a fake trace store keeps and how it answers.
type Fixture struct {
	SignIn
	// Tenant is whose traces these are, for a store that wants to be told.
	Tenant string
	// Now is the time the ages of its spans count from.
	Now    time.Time
	Traces []Trace
	// Old answers as an older version does, and Cassandra as Jaeger does when it keeps
	// its traces there. Their packages tell more of it.
	Old, Cassandra bool
	// Page is a web page to give for every address, as a server that is no trace
	// store may do.
	Page string
	// Answer, when it is set, may answer a request in place of the fake, and then
	// returns true. n counts the requests from 1.
	Answer func(w http.ResponseWriter, r *http.Request, n int) bool
}

// SignIn is what a store takes: a token, a user with a password, or nothing when it is
// open.
type SignIn struct{ Token, User, Password string }

func (s SignIn) allows(r *http.Request) bool {
	switch {
	case s.Token != "":
		return r.Header.Get("Authorization") == "Bearer "+s.Token
	case s.User != "":
		user, password, ok := r.BasicAuth()
		return ok && user == s.User && password == s.Password
	}
	return r.Header.Get("Authorization") == ""
}

// Server is a running fake trace store.
type Server struct {
	*httptest.Server
	mu    sync.Mutex
	asked []*url.URL
}

// NewServer starts a fake store. api answers what is signed in and only reads. The
// caller closes the server.
func NewServer(f Fixture, api http.Handler) *Server {
	s := &Server{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.asked = append(s.asked, r.URL)
		n := len(s.asked)
		s.mu.Unlock()
		switch {
		case !f.allows(r):
			http.Error(w, "sign in "+Planted, http.StatusUnauthorized)
		case f.Answer != nil && f.Answer(w, r, n):
		case r.Method != http.MethodGet:
			http.Error(w, "read only", http.StatusMethodNotAllowed)
		case f.Page != "":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(f.Page))
		default:
			api.ServeHTTP(w, r)
		}
	}))
	return s
}

// Asked are the addresses that were asked for, in order.
func (s *Server) Asked() []*url.URL {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.asked)
}

// JSON writes an answer.
func JSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
