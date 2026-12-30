// Package jaegertest is a fake of the part of Jaeger's query service that the jaeger
// connector reads, for tests and for a demo with no server. It is written by hand from
// Jaeger's public source, version 2.23, and is no recording: it answers /api/v3 as that
// version does, and as one before 2.19 when it is told to.
package jaegertest

import (
	"cmp"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/trustabl/shadow-ai/connectors/internal/traces/tracestest"
)

// Fixture is what the fake server keeps.
type Fixture struct {
	tracestest.SignIn
	// Now is the time the ages of its spans count from.
	Now    time.Time
	Traces []tracestest.Trace
	// Old answers as a version before 2.19 does, which passes over a wish for an
	// attribute.
	Old bool
	// Page is a web page to give for every address, as a server that is no Jaeger
	// may do.
	Page string
	// Answer, when it is set, may answer a request in place of the fake, and then
	// returns true. n counts the requests from 1.
	Answer func(w http.ResponseWriter, r *http.Request, n int) bool
}

// Fake is a running fake server.
type Fake struct {
	*httptest.Server
	fixture Fixture
	mu      sync.Mutex
	asked   []*url.URL
}

// NewServer starts a fake server. The caller closes it.
func NewServer(f Fixture) *Fake {
	s := &Fake{fixture: f}
	s.Server = httptest.NewServer(http.HandlerFunc(s.serve))
	return s
}

// Asked are the addresses that were asked for, in order.
func (s *Fake) Asked() []*url.URL {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.asked)
}

func (s *Fake) serve(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.asked = append(s.asked, r.URL)
	n := len(s.asked)
	s.mu.Unlock()
	switch f := s.fixture; {
	case !f.Allows(r):
		w.WriteHeader(http.StatusUnauthorized)
	case f.Answer != nil && f.Answer(w, r, n):
	case r.Method != http.MethodGet:
		w.WriteHeader(http.StatusMethodNotAllowed)
	case f.Page != "":
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(f.Page))
	case r.URL.Path == "/api/v3/services":
		services := []string{}
		for _, t := range f.Traces {
			for resource := range t.Spans() {
				services = append(services, resource["service.name"].(string))
			}
		}
		slices.Sort(services)
		services = slices.Compact(services)
		slices.Reverse(services) // their order is not promised
		answer(w, http.StatusOK, map[string]any{"services": services})
	case r.URL.Path == "/api/v3/traces":
		s.traces(w, r.URL.Query())
	default:
		Refuse(w, http.StatusNotFound, "no such page")
	}
}

func (s *Fake) traces(w http.ResponseWriter, query url.Values) {
	f := s.fixture
	from, err1 := time.Parse(time.RFC3339Nano, query.Get("query.start_time_min"))
	to, err2 := time.Parse(time.RFC3339Nano, query.Get("query.start_time_max"))
	most, err3 := strconv.Atoi(cmp.Or(query.Get("query.num_traces"), "100"))
	wish := map[string]string{}
	var err4 error
	if raw := query.Get("query.attributes"); raw != "" && !f.Old {
		err4 = json.Unmarshal([]byte(raw), &wish)
	}
	if err := cmp.Or(err1, err2, err3, err4); err != nil {
		Refuse(w, http.StatusBadRequest, "malformed parameter")
		return
	}
	var found []tracestest.Trace
	for _, t := range f.Traces {
		if t.Has(func(resource tracestest.Attrs, span tracestest.Span) bool {
			at := span.Start(f.Now)
			if resource["service.name"] != query.Get("query.service_name") || at.Before(from) || at.After(to) {
				return false
			}
			for name, value := range wish {
				if span.Attrs[name] != value {
					return false
				}
			}
			return true
		}) {
			found = append(found, t)
		}
	}
	if len(found) == 0 {
		Refuse(w, http.StatusNotFound, "No traces found")
		return
	}
	// The newest ones, and in no order that a reader could lean on.
	slices.SortFunc(found, func(a, b tracestest.Trace) int { return b.Start(f.Now).Compare(a.Start(f.Now)) })
	found = found[:min(most, len(found))]
	slices.Reverse(found)
	var batches []tracestest.Batch
	for _, t := range found {
		batches = append(batches, t...)
	}
	answer(w, http.StatusOK, map[string]any{"result": map[string]any{"resourceSpans": tracestest.OTLP(f.Now, batches...)}})
}

// Refuse answers with an error the way Jaeger writes one.
func Refuse(w http.ResponseWriter, status int, message string) {
	answer(w, status, map[string]any{"error": map[string]any{"httpCode": status, "message": message + " " + tracestest.Planted}})
}

func answer(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
