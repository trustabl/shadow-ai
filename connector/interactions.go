package connector

import (
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// EndpointStats is what one pass did to one endpoint, a method and a path
// template. It holds counts and times and nothing a provider sent: never a host,
// a query, a header, a body, a token or a record id.
type EndpointStats struct {
	Method   string
	Template string
	// Requests is the tries sent, the first of a page and its retries alike.
	Requests int
	// Retries is the tries sent after a first one.
	Retries int
	// Statuses counts the answers by status. 0 is a try that got no answer.
	Statuses map[int]int
	// Codes counts the error codes: the provider's own, or the client's
	// (redirect_refused, unreachable, too_large, budget_spent).
	Codes map[string]int
	// SignIn is Request.SignIn.
	SignIn   bool
	Duration time.Duration
}

// InteractionLog totals a pass's requests per method and path template. It is
// safe for concurrent use.
type InteractionLog struct {
	mu    sync.Mutex
	order []string
	stats map[string]*EndpointStats
}

// entry returns the endpoint's stats, adding it at the end of the order.
// The caller holds mu.
func (l *InteractionLog) entry(method, template string) *EndpointStats {
	key := method + " " + template
	if l.stats == nil {
		l.stats = map[string]*EndpointStats{}
	}
	e := l.stats[key]
	if e == nil {
		e = &EndpointStats{Method: method, Template: template, Statuses: map[int]int{}, Codes: map[string]int{}}
		l.stats[key] = e
		l.order = append(l.order, key)
	}
	return e
}

// record counts one try that was sent.
func (l *InteractionLog) record(method, template string, signIn bool, status int, code string, d time.Duration, retry bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	e := l.entry(method, template)
	e.SignIn = signIn
	e.Requests++
	if retry {
		e.Retries++
	}
	e.Statuses[status]++
	if code != "" {
		e.Codes[code]++
	}
	e.Duration += d
}

// recordCode counts a code on an endpoint without a request: a try that was not
// sent.
func (l *InteractionLog) recordCode(method, template, code string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.entry(method, template).Codes[code]++
}

// Endpoints returns copies of the endpoints' stats, in the order each was first
// seen.
func (l *InteractionLog) Endpoints() []EndpointStats {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]EndpointStats, 0, len(l.order))
	for _, key := range l.order {
		e := *l.stats[key]
		e.Statuses = make(map[int]int, len(e.Statuses))
		for k, v := range l.stats[key].Statuses {
			e.Statuses[k] = v
		}
		e.Codes = make(map[string]int, len(e.Codes))
		for k, v := range l.stats[key].Codes {
			e.Codes[k] = v
		}
		out = append(out, e)
	}
	return out
}

// WriteTo writes one line per endpoint, such as
//
//	GET /api/v1/apps requests=3 retries=1 status=200:2,429:1 codes=E0000047:1 duration=1.5s
func (l *InteractionLog) WriteTo(w io.Writer) (int64, error) {
	var total int64
	for _, e := range l.Endpoints() {
		var b strings.Builder
		fmt.Fprintf(&b, "%s %s requests=%d retries=%d", e.Method, e.Template, e.Requests, e.Retries)
		if len(e.Statuses) > 0 {
			statuses := make([]int, 0, len(e.Statuses))
			for s := range e.Statuses {
				statuses = append(statuses, s)
			}
			sort.Ints(statuses)
			parts := make([]string, len(statuses))
			for i, s := range statuses {
				parts[i] = strconv.Itoa(s) + ":" + strconv.Itoa(e.Statuses[s])
			}
			b.WriteString(" status=" + strings.Join(parts, ","))
		}
		if len(e.Codes) > 0 {
			codes := make([]string, 0, len(e.Codes))
			for c := range e.Codes {
				codes = append(codes, c)
			}
			sort.Strings(codes)
			parts := make([]string, len(codes))
			for i, c := range codes {
				parts[i] = c + ":" + strconv.Itoa(e.Codes[c])
			}
			b.WriteString(" codes=" + strings.Join(parts, ","))
		}
		b.WriteString(" duration=" + e.Duration.Round(time.Millisecond).String() + "\n")
		n, err := io.WriteString(w, b.String())
		total += int64(n)
		if err != nil {
			return total, err
		}
	}
	return total, nil
}
