// Package jaegertest is a fake of the part of Jaeger's query service that the jaeger
// connector reads, for tests and for a demo with no server. It is written by hand from
// Jaeger's public source, version 2.23, and is no recording: it answers /api/v3 as that
// version does. An old one is one before 2.19, which passes over a wish for an
// attribute. One that keeps its traces in Cassandra looks through three spans of a
// service for each trace it is asked for, the newest first. So when traces are long it
// gives fewer, and does not say so.
package jaegertest

import (
	"cmp"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"

	"github.com/trustabl/shadow-ai/connectors/internal/traces/tracestest"
)

// NewServer starts a fake server. The caller closes it.
func NewServer(f tracestest.Fixture) *tracestest.Server {
	return tracestest.NewServer(f, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if f.Tenant != "" { // the connector names none
			http.Error(w, "missing tenant header", http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/api/v3/services":
			tracestest.JSON(w, http.StatusOK, map[string]any{"services": services(f)})
		case "/api/v3/traces":
			traces(w, f, r.URL.Query())
		default:
			Refuse(w, http.StatusNotFound, "no such page")
		}
	}))
}

// Demo starts the store of a stand-in company, which takes the token. It has one agent,
// Delivery planner of the service dispatch-api, and somebody's coding agent, Goose. The
// caller closes it.
func Demo(token string, now time.Time) *tracestest.Server {
	return NewServer(tracestest.Fixture{SignIn: tracestest.SignIn{Token: token}, Now: now,
		Traces: append(tracestest.Demo("dispatch-api", "Delivery planner", "plan_route", "maps.corp.test", "find_address"), tracestest.Coding("goose")...)})
}

func services(f tracestest.Fixture) []string {
	all := []string{}
	for _, t := range f.Traces {
		for resource := range t.Spans() {
			all = append(all, resource["service.name"].(string))
		}
	}
	slices.Sort(all)
	all = slices.Compact(all)
	slices.Reverse(all) // their order is not promised
	return all
}

func traces(w http.ResponseWriter, f tracestest.Fixture, query url.Values) {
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
	asked := func(t tracestest.Trace) int {
		return t.Count(func(resource tracestest.Attrs, span tracestest.Span) bool {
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
		})
	}
	var found []tracestest.Trace
	for _, t := range f.Traces {
		if asked(t) > 0 {
			found = append(found, t)
		}
	}
	if len(found) == 0 {
		Refuse(w, http.StatusNotFound, "No traces found")
		return
	}
	// The newest ones, and in no order that a reader could lean on.
	slices.SortFunc(found, func(a, b tracestest.Trace) int { return b.Start(f.Now).Compare(a.Start(f.Now)) })
	if left := 3 * most; f.Cassandra {
		for i, t := range found {
			if left -= asked(t); left <= 0 {
				found = found[:i+1]
				break
			}
		}
	}
	found = found[:min(most, len(found))]
	slices.Reverse(found)
	spans := tracestest.OTLP(f.Now, slices.Concat(found...)...)
	tracestest.JSON(w, http.StatusOK, map[string]any{"result": map[string]any{"resourceSpans": spans}})
}

// Refuse answers with an error the way Jaeger writes one.
func Refuse(w http.ResponseWriter, status int, message string) {
	tracestest.JSON(w, status, map[string]any{"error": map[string]any{"httpCode": status, "message": message + " " + tracestest.Planted}})
}
