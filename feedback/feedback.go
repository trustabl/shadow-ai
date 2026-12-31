// Package feedback keeps a redacted record of each connector pass, and turns
// it into the file and the issue link that "discover feedback" gives
// a person. It holds what each call was (method, path template, status,
// retries, pages, error codes, time), never a header, a body, a token, a host
// or a record id. Nothing here uploads anything or makes a network call.
package feedback

import (
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/trustabl/shadow-ai/connector"
)

// Endpoint is what one pass sent to one endpoint.
type Endpoint struct {
	Method   string `json:"method"`
	Template string `json:"template"`
	// Pages is the requests sent, not counting retries.
	Pages    int `json:"pages"`
	Requests int `json:"requests"`
	Retries  int `json:"retries"`
	// Statuses counts the answers by status. 0 is a try that got no answer.
	Statuses   map[int]int    `json:"statuses,omitempty"`
	Codes      map[string]int `json:"codes,omitempty"`
	DurationMS int64          `json:"duration_ms"`
}

// Record is how a connector's last pass went.
type Record struct {
	Connector string `json:"connector"`
	// Version is the tool's version.
	Version string `json:"version"`
	// Day is the pass's day, YYYY-MM-DD in UTC.
	Day string `json:"day"`
	// Status is a short summary such as ran-with-1-retry.
	Status string `json:"status"`
	// Problem is the problem code of a pass that failed.
	Problem    string     `json:"problem,omitempty"`
	Gaps       []string   `json:"gaps,omitempty"`
	DurationMS int64      `json:"duration_ms"`
	Endpoints  []Endpoint `json:"endpoints,omitempty"`
	// EndpointsLeftOut counts endpoints dropped to keep the record small.
	EndpointsLeftOut int `json:"endpoints_left_out,omitempty"`
}

const (
	dayLayout    = "2006-01-02"
	maxEndpoints = 200
	maxGaps      = 64
	maxCounts    = 20
	maxTemplate  = 256
	unknown      = "unknown"
)

var (
	idShape      = regexp.MustCompile(`^[a-z][a-z0-9-]{0,62}$`)
	versionShape = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z.+_~-]{0,63}$`)
	dayShape     = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}$`)
	statusShape  = regexp.MustCompile(`^[a-z][a-z0-9-]{0,63}$`)
	problemShape = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)
	gapShape     = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
	methodShape  = regexp.MustCompile(`^[A-Z]{1,10}$`)
	systemShape  = regexp.MustCompile(`^[a-z0-9]{1,16}/[a-z0-9]{1,16}$`)
	// segmentShape is what a kept path segment may hold. Anything else, a
	// percent sign or an @ among them, is written {}.
	segmentShape = regexp.MustCompile(`^[A-Za-z0-9._~:-]+$`)
	placeholder  = regexp.MustCompile(`^\{[A-Za-z_]{0,32}\}$`)
	apiVersion   = regexp.MustCompile(`^v[0-9]+(\.[0-9]+)*$`)
)

// FromResult makes the record of one pass. version is the tool's version and
// at the time of the pass.
func FromResult(res connector.Result, version string, at time.Time) Record {
	r := Record{
		Connector:  res.ID,
		Version:    version,
		Day:        at.UTC().Format(dayLayout),
		Status:     Status(res),
		DurationMS: res.Duration.Milliseconds(),
	}
	if res.Problem != nil {
		r.Problem = res.Problem.Code
	}
	for _, g := range res.Gaps {
		r.Gaps = append(r.Gaps, g.Name)
	}
	if res.Interactions != nil {
		for _, e := range res.Interactions.Endpoints() {
			r.Endpoints = append(r.Endpoints, Endpoint{
				Method: e.Method, Template: e.Template,
				Pages: e.Requests - e.Retries, Requests: e.Requests, Retries: e.Retries,
				Statuses: e.Statuses, Codes: e.Codes, DurationMS: e.Duration.Milliseconds(),
			})
		}
	}
	return r.clean()
}

// Status sums up how a pass ended in a few words for the issue link:
// ran, ran-with-1-retry, partial-with-2-retries, failed-credential-refused,
// not-connected.
func Status(res connector.Result) string {
	code := ""
	if res.Problem != nil {
		code = res.Problem.Code
	}
	retries := 0
	if res.Interactions != nil {
		for _, e := range res.Interactions.Endpoints() {
			retries += e.Retries
		}
	}
	return statusSlug(res.Status, code, retries)
}

func statusSlug(status, code string, retries int) string {
	withRetries := func(s string) string {
		switch {
		case retries == 1:
			return s + "-with-1-retry"
		case retries > 1:
			return s + "-with-" + strconv.Itoa(retries) + "-retries"
		}
		return s
	}
	switch status {
	case connector.StatusUsed:
		return withRetries("ran")
	case connector.StatusPartial:
		return withRetries("partial")
	case connector.StatusFailed:
		if problemShape.MatchString(code) {
			return "failed-" + strings.ReplaceAll(code, "_", "-")
		}
		return "failed"
	case connector.StatusNotConnected:
		return "not-connected"
	}
	return unknown
}

// redactTemplate keeps a path template's named placeholders and the segments
// that read as words or API versions. A segment that could be an id (one with
// more than two digits, or all digits, or an @), and a placeholder that is not
// a plain name, is written {}. Templates come from connector code, so this only
// catches a connector that put a value in one. It cannot tell a name from a
// word: a template must be the code's own constant, never built from a value.
func redactTemplate(t string) string {
	if len(t) > maxTemplate {
		return "/{}"
	}
	var out []string
	for _, s := range strings.Split(t, "/") {
		switch {
		case s == "":
			continue
		case placeholder.MatchString(s):
		case !segmentShape.MatchString(s):
			s = "{}"
		case apiVersion.MatchString(s):
		default:
			digits := 0
			for _, c := range s {
				if c >= '0' && c <= '9' {
					digits++
				}
			}
			if digits > 2 || (digits > 0 && digits == len(s)) {
				s = "{}"
			}
		}
		out = append(out, s)
	}
	return "/" + strings.Join(out, "/")
}

// clean keeps only values of a known shape, so a record read back from disk
// can hold nothing a pass would not have written.
func (r Record) clean() Record {
	if !idShape.MatchString(r.Connector) {
		r.Connector = unknown
	}
	r.Version = cleanVersion(r.Version)
	if !validDay(r.Day) {
		r.Day = ""
	}
	if !statusShape.MatchString(r.Status) {
		r.Status = unknown
	}
	if !problemShape.MatchString(r.Problem) {
		r.Problem = ""
	}
	var gaps []string
	for _, g := range r.Gaps {
		if gapShape.MatchString(g) && len(gaps) < maxGaps {
			gaps = append(gaps, g)
		}
	}
	r.Gaps = gaps
	r.DurationMS = max(r.DurationMS, 0)
	r.EndpointsLeftOut = max(r.EndpointsLeftOut, 0)
	if len(r.Endpoints) > maxEndpoints {
		r.EndpointsLeftOut += len(r.Endpoints) - maxEndpoints
		r.Endpoints = r.Endpoints[:maxEndpoints]
	}
	eps := make([]Endpoint, 0, len(r.Endpoints))
	for _, e := range r.Endpoints {
		eps = append(eps, e.clean())
	}
	if len(eps) == 0 {
		eps = nil
	}
	r.Endpoints = eps
	return r
}

func (e Endpoint) clean() Endpoint {
	if !methodShape.MatchString(e.Method) {
		e.Method = "OTHER"
	}
	e.Template = redactTemplate(e.Template)
	e.Requests = max(e.Requests, 0)
	e.Retries = min(max(e.Retries, 0), e.Requests)
	e.Pages = min(max(e.Pages, 0), e.Requests)
	e.DurationMS = max(e.DurationMS, 0)

	statuses := map[int]int{}
	keys := make([]int, 0, len(e.Statuses))
	for s := range e.Statuses {
		keys = append(keys, s)
	}
	sort.Ints(keys)
	for _, s := range keys {
		if (s == 0 || (s >= 100 && s <= 599)) && e.Statuses[s] > 0 && len(statuses) < maxCounts {
			statuses[s] = e.Statuses[s]
		}
	}
	e.Statuses = statuses
	if len(statuses) == 0 {
		e.Statuses = nil
	}

	codes := map[string]int{}
	names := make([]string, 0, len(e.Codes))
	for c := range e.Codes {
		names = append(names, c)
	}
	sort.Strings(names)
	for _, c := range names {
		n := e.Codes[c]
		if n <= 0 {
			continue
		}
		if connector.SafeCode(c) == "" || (len(codes) >= maxCounts && codes[c] == 0) {
			c = "other"
		}
		codes[c] += n
	}
	e.Codes = codes
	if len(codes) == 0 {
		e.Codes = nil
	}
	return e
}

func cleanVersion(v string) string {
	if versionShape.MatchString(v) {
		return v
	}
	return unknown
}

func cleanSystem(s string) string {
	if systemShape.MatchString(s) {
		return s
	}
	return unknown
}

func validDay(d string) bool {
	if !dayShape.MatchString(d) {
		return false
	}
	_, err := time.Parse(dayLayout, d)
	return err == nil
}
