package opentelemetry

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strconv"
)

// batch is one line of a trace file: what one export sent. A line holds one kind
// of data, and the kinds that are not spans are only noticed.
type batch struct {
	Spans    []resourceSpans `json:"resourceSpans"`
	Logs     present         `json:"resourceLogs"`
	Metrics  present         `json:"resourceMetrics"`
	Profiles present         `json:"resourceProfiles"`
}

type resourceSpans struct {
	Resource struct {
		Attributes attributes `json:"attributes"`
	} `json:"resource"`
	Scopes []struct {
		Spans []span `json:"spans"`
	} `json:"scopeSpans"`
}

// span holds the fields this source reads. A span's name, events, links, status
// and trace state are not among them: each can hold what a person or a model
// wrote.
type span struct {
	TraceID    string     `json:"traceId"`
	ID         string     `json:"spanId"`
	ParentID   string     `json:"parentSpanId"`
	Kind       int        `json:"kind"`
	Start      number     `json:"startTimeUnixNano"`
	End        number     `json:"endTimeUnixNano"`
	Attributes attributes `json:"attributes"`
}

// present is true when a field is there, whatever it holds.
type present bool

func (p *present) UnmarshalJSON([]byte) error {
	*p = true
	return nil
}

// number is a whole number, which OTLP writes as text when it can need 64 bits.
type number string

func (n *number) UnmarshalJSON(raw []byte) error {
	s := string(raw)
	if len(raw) > 1 && raw[0] == '"' {
		s = s[1 : len(s)-1]
	}
	if _, err := strconv.ParseInt(s, 10, 64); err == nil {
		*n = number(s)
	}
	return nil
}

func (n number) int() int64 {
	v, _ := strconv.ParseInt(string(n), 10, 64)
	return v
}

// attributes are the wanted attributes of a span or a resource, by name, as text.
// Nothing here returns an error, because an odd attribute must not cost the
// spans around it.
type attributes map[string][]string

func (a *attributes) UnmarshalJSON(raw []byte) error {
	var list []attribute
	if json.Unmarshal(raw, &list) != nil {
		return nil
	}
	for _, at := range list {
		if len(at.values) == 0 {
			continue
		}
		if *a == nil {
			*a = attributes{}
		}
		if _, twice := (*a)[at.name]; !twice {
			(*a)[at.name] = at.values
		}
	}
	return nil
}

// one is the attribute called name, or "".
func (a attributes) one(name string) string {
	if v := a[name]; len(v) > 0 {
		return v[0]
	}
	return ""
}

// first is the first of these attributes that is there.
func (a attributes) first(names ...string) string {
	for _, name := range names {
		if v := a.one(name); v != "" {
			return v
		}
	}
	return ""
}

// attribute is one attribute: its name first, and its value only when the name
// is on the allowlist.
type attribute struct {
	name   string
	values []string
}

func (at *attribute) UnmarshalJSON(raw []byte) error {
	var head struct {
		Key string `json:"key"`
	}
	if json.Unmarshal(raw, &head) != nil || !wanted[head.Key] {
		return nil
	}
	var body struct {
		Value struct {
			Text  string `json:"stringValue"`
			Int   number `json:"intValue"`
			Array struct {
				Values []struct {
					Text string `json:"stringValue"`
				} `json:"values"`
			} `json:"arrayValue"`
		} `json:"value"`
	}
	// A value of another type leaves these empty, and the attribute is then
	// taken as not there.
	_ = json.Unmarshal(raw, &body)
	at.name = head.Key
	for _, v := range []string{body.Value.Text, string(body.Value.Int)} {
		if v != "" {
			at.values = append(at.values, bounded(v))
		}
	}
	for _, v := range body.Value.Array.Values {
		if v.Text != "" {
			at.values = append(at.values, bounded(v.Text))
		}
	}
	return nil
}

// maxText is longer than any name or id. The bytes of a longer value are not
// kept, only a hash that still tells two of them apart, marked so that no rule
// for a name takes it.
const maxText = 1024

func bounded(v string) string {
	if len(v) <= maxText {
		return v
	}
	return unusable + digest(v)
}

// digest is 16 hexadecimal characters of the SHA-256 of s.
func digest(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:8])
}

// spanID tells spans apart: the trace's id and the span's.
type spanID struct {
	trace [16]byte
	span  [8]byte
}

// idOf reads the two ids. OTLP writes them in hexadecimal, in either case. An id
// written another way is hashed, so its spans still find each other.
func idOf(trace, span string) spanID {
	var id spanID
	if n, err := hex.Decode(id.trace[:], clip(trace, 32)); err != nil || n != 16 {
		sum := sha256.Sum256([]byte(trace))
		copy(id.trace[:], sum[:])
	}
	if n, err := hex.Decode(id.span[:], clip(span, 16)); err != nil || n != 8 {
		sum := sha256.Sum256([]byte(span))
		copy(id.span[:], sum[:])
	}
	return id
}

// clip is s when it is exactly size bytes long, else nothing.
func clip(s string, size int) []byte {
	if len(s) != size {
		return nil
	}
	return []byte(s)
}
