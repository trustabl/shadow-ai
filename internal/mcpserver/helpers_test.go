package mcpserver

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

// clock is the time the tests run at.
var clock = time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)

// noReport is a server on a machine with no report.
func noReport() Options {
	return Options{
		Find:    func() (string, error) { return "", ErrNoReport },
		Version: "1.2.3",
		Now:     func() time.Time { return clock },
	}
}

// answer is one answer of the server.
type answer struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  map[string]any  `json:"result"`
	Error   *struct {
		Code    int            `json:"code"`
		Message string         `json:"message"`
		Data    map[string]any `json:"data"`
	} `json:"error"`
}

// talk sends lines to a new server, ends its input and gives its answers. Each
// one must be a JSON-RPC message on a line of its own.
func talk(t *testing.T, o Options, lines ...string) []answer {
	t.Helper()
	var out bytes.Buffer
	if err := Serve(t.Context(), strings.NewReader(strings.Join(lines, "\n")+"\n"), &out, o); err != nil {
		t.Fatal(err)
	}
	return answers(t, out.String())
}

func answers(t *testing.T, out string) []answer {
	t.Helper()
	if out == "" {
		return nil
	}
	if !strings.HasSuffix(out, "\n") {
		t.Fatalf("the last answer has no line end: %q", out)
	}
	var all []answer
	for _, line := range strings.Split(strings.TrimSuffix(out, "\n"), "\n") {
		dec := json.NewDecoder(strings.NewReader(line))
		dec.DisallowUnknownFields()
		var a answer
		if err := dec.Decode(&a); err != nil {
			t.Fatalf("not an answer: %v in %q", err, line)
		}
		if a.JSONRPC != "2.0" || (a.Result == nil) == (a.Error == nil) {
			t.Fatalf("not a JSON-RPC answer: %q", line)
		}
		all = append(all, a)
	}
	return all
}

// one is talk with one line and one answer.
func one(t *testing.T, o Options, line string) answer {
	t.Helper()
	got := talk(t, o, line)
	if len(got) != 1 {
		t.Fatalf("%d answers to %q, want 1", len(got), line)
	}
	return got[0]
}

// legacy is a request of a client that started with a handshake.
func legacy(method, params string) string {
	return `{"jsonrpc":"2.0","id":1,"method":"` + method + `","params":` + params + `}`
}

// modern is a request in the current version, with extra in its params.
func modern(method, extra string) string {
	if extra != "" {
		extra = "," + extra
	}
	return `{"jsonrpc":"2.0","id":1,"method":"` + method + `","params":{"_meta":{` +
		`"io.modelcontextprotocol/protocolVersion":"2026-07-28",` +
		`"io.modelcontextprotocol/clientInfo":{"name":"test","version":"1"},` +
		`"io.modelcontextprotocol/clientCapabilities":{}}` + extra + `}}`
}

// errWriter is a client that went away.
type errWriter struct{}

func (errWriter) Write([]byte) (int, error) { return 0, errors.New("the client is gone") }
