// Package tempotest is a fake of the part of Grafana Tempo's HTTP API that the tempo
// connector reads, for tests and for a demo with no server. It is written by hand from
// Tempo's public source and documentation, version 3.1, and is no recording. An old one
// is one before 2.10, which passes over a condition on a value with a space when it
// lists values.
//
// It takes only the TraceQL that the connector writes. A search gives the oldest
// traces that match, because Tempo does not promise the newest.
package tempotest

import (
	"cmp"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/trustabl/shadow-ai/connectors/internal/traces/tracestest"
)

// NewServer starts a fake server. The caller closes it.
func NewServer(f tracestest.Fixture) *tracestest.Server {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v2/search/tag/{tag}/values", ofTenant(f, values))
	mux.HandleFunc("/api/search", ofTenant(f, search))
	mux.HandleFunc("/api/v2/traces/{id}", ofTenant(f, trace))
	return tracestest.NewServer(f, mux)
}

// Demo starts the store of a stand-in company, which keeps traces by tenant behind a
// user and a password. It has one agent, Weekly digest of the service insights-api. The
// caller closes it.
func Demo(user, password, tenant string, now time.Time) *tracestest.Server {
	return NewServer(tracestest.Fixture{SignIn: tracestest.SignIn{User: user, Password: password}, Tenant: tenant, Now: now,
		Traces: tracestest.Demo("insights-api", "Weekly digest", "write_summary", "warehouse.corp.test", "run_report")})
}

// ofTenant gives a handler the traces of the tenant that asks.
func ofTenant(f tracestest.Fixture, h func(http.ResponseWriter, *http.Request, tracestest.Fixture)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		switch tenant := r.Header.Get("X-Scope-OrgID"); {
		case f.Tenant != "" && tenant == "":
			http.Error(w, "no org id", http.StatusUnauthorized)
			return
		case f.Tenant != "" && tenant != f.Tenant:
			f.Traces = nil
		}
		h(w, r, f)
	}
}

// condition is one thing that a question asks of a span. With no value, any will do.
type condition struct {
	resource    bool
	name, value string
}

var oneCondition = regexp.MustCompile(`^(span|resource)\.([A-Za-z0-9_.]+) (?:=~ "\.\+"|= ("(?:[^"\\]|\\.)+"))`)

func parse(q string) ([]condition, bool) {
	rest, ok := strings.CutPrefix(q, "{ ")
	if !ok || rest == " }" {
		return nil, ok
	}
	for all := []condition{}; ; {
		m := oneCondition.FindStringSubmatch(rest)
		if m == nil {
			return nil, false
		}
		value, err := strconv.Unquote(cmp.Or(m[3], `""`))
		if err != nil {
			return nil, false
		}
		all = append(all, condition{resource: m[1] == "resource", name: m[2], value: value})
		if rest = rest[len(m[0]):]; rest == " }" {
			return all, true
		}
		if rest, ok = strings.CutPrefix(rest, " && "); !ok {
			return nil, false
		}
	}
}

// matches lists the resource and the span of each trace that a question is about.
func matches(t tracestest.Trace, now, from, to time.Time, where []condition) (all []map[bool]tracestest.Attrs) {
	for resource, span := range t.Spans() {
		at := map[bool]tracestest.Attrs{true: resource, false: span.Attrs}
		start := span.Start(now)
		if start.After(to) || start.Add(time.Second).Before(from) || slices.ContainsFunc(where, func(c condition) bool {
			got, _ := at[c.resource][c.name].(string)
			return got == "" || c.value != "" && got != c.value
		}) {
			continue
		}
		all = append(all, at)
	}
	return all
}

// times reads the time a question covers, which is a week at most.
func times(w http.ResponseWriter, r *http.Request) (from, to time.Time, ok bool) {
	start, err1 := strconv.ParseInt(r.URL.Query().Get("start"), 10, 64)
	end, err2 := strconv.ParseInt(r.URL.Query().Get("end"), 10, 64)
	const most = 168 * time.Hour
	switch {
	case cmp.Or(err1, err2) != nil || start >= end:
		http.Error(w, "http parameter start must be before end", http.StatusBadRequest)
	case time.Duration(end-start)*time.Second > most:
		http.Error(w, fmt.Sprintf("range specified by start and end exceeds %s. received start=%d end=%d", most, start, end), http.StatusBadRequest)
	default:
		return time.Unix(start, 0), time.Unix(end, 0), true
	}
	return from, to, false
}

func values(w http.ResponseWriter, r *http.Request, f tracestest.Fixture) {
	from, to, ok := times(w, r)
	if !ok {
		return
	}
	scope, name, _ := strings.Cut(r.PathValue("tag"), ".")
	q := r.URL.Query().Get("q")
	where, ok := parse(q)
	if !ok || strings.ContainsAny(strings.Trim(q, "{}"), "|{}") {
		where = nil // Tempo passes over what it cannot read, and says nothing
	}
	if f.Old {
		where = slices.DeleteFunc(where, func(c condition) bool { return strings.Contains(c.value, " ") })
	}
	seen := map[string]bool{}
	list := []map[string]string{}
	for _, t := range f.Traces {
		for _, m := range matches(t, f.Now, from, to, where) {
			if v, _ := m[scope == "resource"][name].(string); v != "" && !seen[v] {
				seen[v] = true
				list = append(list, map[string]string{"type": "string", "value": v})
			}
		}
	}
	tracestest.JSON(w, http.StatusOK, map[string]any{"tagValues": list, "metrics": map[string]any{"inspectedBytes": "1024"}})
}

func search(w http.ResponseWriter, r *http.Request, f tracestest.Fixture) {
	from, to, ok := times(w, r)
	if !ok {
		return
	}
	where, ok := parse(r.URL.Query().Get("q"))
	limit, err := strconv.Atoi(cmp.Or(r.URL.Query().Get("limit"), "20"))
	if !ok || err != nil {
		http.Error(w, "invalid TraceQL query: "+tracestest.Planted, http.StatusBadRequest)
		return
	}
	oldest := slices.SortedFunc(slices.Values(f.Traces), func(a, b tracestest.Trace) int { return a.Start(f.Now).Compare(b.Start(f.Now)) })
	list := []map[string]any{}
	for _, t := range oldest {
		if n := len(matches(t, f.Now, from, to, where)); n > 0 && len(list) < limit {
			list = append(list, map[string]any{
				"traceID": strings.TrimLeft(t.ID(), "0"), "rootServiceName": "shop", "rootTraceName": tracestest.Planted,
				"startTimeUnixNano": strconv.FormatInt(t.Start(f.Now).UnixNano(), 10),
				"durationMs":        t.End(f.Now).Sub(t.Start(f.Now)).Milliseconds(),
				"spanSets": []any{map[string]any{"matched": n, "spans": []any{map[string]any{"spanID": "1", "name": tracestest.Planted,
					"attributes": []any{map[string]any{"key": "input.value", "value": map[string]string{"stringValue": tracestest.Planted}}}}}}},
			})
		}
	}
	tracestest.JSON(w, http.StatusOK, map[string]any{"traces": list, "metrics": map[string]any{"inspectedTraces": len(f.Traces)}})
}

func trace(w http.ResponseWriter, r *http.Request, f tracestest.Fixture) {
	id := strings.Repeat("0", max(0, 32-len(r.PathValue("id")))) + r.PathValue("id")
	for _, t := range f.Traces {
		if t.ID() == id {
			Give(w, tracestest.Protobuf(f.Now, t...), "")
			return
		}
	}
	http.Error(w, "trace not found "+tracestest.Planted, http.StatusNotFound)
}

// Give answers with the spans of one trace. The status is "PARTIAL" when there are more
// than a server gives, and otherwise not written.
func Give(w http.ResponseWriter, spans any, status string) {
	answer := map[string]any{"trace": map[string]any{"resourceSpans": spans}, "metrics": map[string]any{}}
	if status != "" {
		answer["status"], answer["message"] = status, "Trace exceeds maximum size of 5000000 bytes, a partial trace is returned "+tracestest.Planted
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(answer)
}
