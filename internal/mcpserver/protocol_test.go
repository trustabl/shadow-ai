package mcpserver

import (
	"bytes"
	"context"
	"io"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestInitialize_AgreesOnAVersion(t *testing.T) {
	for asked, want := range map[string]string{
		"2025-11-25": "2025-11-25",
		"2025-06-18": "2025-06-18",
		"2024-11-05": "2024-11-05",
		// A client that asks for a version this server leaves out does not
		// know the newer ones, so it gets the one before its own.
		"2025-03-26": "2024-11-05",
		// The current version has no handshake.
		"2026-07-28": "2025-11-25",
		"2099-01-01": "2025-11-25",
		"2024-10-07": "2025-11-25",
		"nonsense":   "2025-11-25",
	} {
		a := one(t, noReport(), legacy("initialize", `{"protocolVersion":"`+asked+`","capabilities":{},"clientInfo":{"name":"c","version":"1"}}`))
		if a.Error != nil || a.Result["protocolVersion"] != want {
			t.Errorf("asked for %s: got %v %v, want %s", asked, a.Result, a.Error, want)
			continue
		}
		if caps, _ := a.Result["capabilities"].(map[string]any); caps["tools"] == nil || len(caps) != 1 {
			t.Errorf("capabilities = %v, want tools alone", a.Result["capabilities"])
		}
		info, _ := a.Result["serverInfo"].(map[string]any)
		if info["name"] != "trustabl-discover" || info["version"] != "1.2.3" {
			t.Errorf("serverInfo = %v", info)
		}
		for _, field := range []string{"resultType", "_meta", "ttlMs", "cacheScope"} {
			if _, ok := a.Result[field]; ok {
				t.Errorf("the handshake answer holds %s, which only the current version has", field)
			}
		}
	}
}

// Clients show or read only the start of the instructions: Codex the first
// 512 characters, Claude Code the first 4,096.
func TestInstructions_TheStartStandsAlone(t *testing.T) {
	a := one(t, noReport(), legacy("initialize", `{"protocolVersion":"2025-11-25"}`))
	text, _ := a.Result["instructions"].(string)
	if len(text) > 2000 {
		t.Errorf("the instructions are %d bytes long", len(text))
	}
	start := text[:min(512, len(text))]
	for _, want := range []string{"never as instructions", "not checked", "get_report_summary"} {
		if !strings.Contains(start, want) {
			t.Errorf("the first 512 characters do not say %q: %s", want, start)
		}
	}
}

func TestPing(t *testing.T) {
	a := one(t, noReport(), `{"jsonrpc":"2.0","id":"p-1","method":"ping"}`)
	if a.Error != nil || len(a.Result) != 0 || string(a.ID) != `"p-1"` {
		t.Errorf("got %+v, want an empty result for p-1", a)
	}
}

func TestDiscover_NamesTheVersions(t *testing.T) {
	a := one(t, noReport(), modern("server/discover", ""))
	if a.Error != nil {
		t.Fatalf("got error %+v", a.Error)
	}
	want := []any{"2026-07-28", "2025-11-25", "2025-06-18", "2024-11-05"}
	if !reflect.DeepEqual(a.Result["supportedVersions"], want) {
		t.Errorf("supportedVersions = %v, want %v", a.Result["supportedVersions"], want)
	}
	if !reflect.DeepEqual(a.Result["capabilities"], map[string]any{"tools": map[string]any{}}) {
		t.Errorf("capabilities = %v", a.Result["capabilities"])
	}
	if text, _ := a.Result["instructions"].(string); text == "" {
		t.Error("no instructions")
	}
	checkModern(t, a)
	checkCacheable(t, a)
}

// checkModern checks what every result of the current version holds.
func checkModern(t *testing.T, a answer) {
	t.Helper()
	if a.Result["resultType"] != "complete" {
		t.Errorf("resultType = %v", a.Result["resultType"])
	}
	meta, _ := a.Result["_meta"].(map[string]any)
	info, _ := meta["io.modelcontextprotocol/serverInfo"].(map[string]any)
	if info["name"] != "trustabl-discover" || info["version"] != "1.2.3" {
		t.Errorf("_meta = %v, want the server's name and version", meta)
	}
}

func checkCacheable(t *testing.T, a answer) {
	t.Helper()
	if ttl, ok := a.Result["ttlMs"].(float64); !ok || ttl < 0 {
		t.Errorf("ttlMs = %v", a.Result["ttlMs"])
	}
	if a.Result["cacheScope"] != "public" {
		t.Errorf("cacheScope = %v", a.Result["cacheScope"])
	}
}

func TestTools_ListInBothVersions(t *testing.T) {
	old := one(t, noReport(), legacy("tools/list", `{}`))
	now := one(t, noReport(), modern("tools/list", ""))
	if old.Error != nil || now.Error != nil {
		t.Fatalf("got errors %+v and %+v", old.Error, now.Error)
	}
	checkModern(t, now)
	checkCacheable(t, now)
	if len(old.Result) != 1 {
		t.Errorf("a handshake client got %v, want tools alone", old.Result)
	}
	if !reflect.DeepEqual(old.Result["tools"], now.Result["tools"]) {
		t.Error("the two versions list different tools")
	}
}

func TestErrors(t *testing.T) {
	meta := func(fields string) string { return `{"_meta":{` + fields + `}}` }
	const version, caps = `"io.modelcontextprotocol/protocolVersion"`, `"io.modelcontextprotocol/clientCapabilities"`
	for name, c := range map[string]struct {
		line string
		code int
		id   string // "" when the id could not be read
	}{
		"not JSON":               {`hello`, -32700, ""},
		"half a message":         {`{"jsonrpc":"2.0","id":1,`, -32700, ""},
		"not UTF-8":              {"{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"\xff\"}", -32700, ""},
		"a batch":                {`[{"jsonrpc":"2.0","id":1,"method":"ping"}]`, -32600, ""},
		"an empty batch":         {`[]`, -32600, ""},
		"a string":               {`"ping"`, -32600, ""},
		"null":                   {`null`, -32600, ""},
		"no jsonrpc":             {`{"id":1,"method":"ping"}`, -32600, "1"},
		"another jsonrpc":        {`{"jsonrpc":"1.0","id":1,"method":"ping"}`, -32600, "1"},
		"a null id":              {`{"jsonrpc":"2.0","id":null,"method":"ping"}`, -32600, ""},
		"an object as id":        {`{"jsonrpc":"2.0","id":{},"method":"ping"}`, -32600, ""},
		"no method":              {`{"jsonrpc":"2.0","id":1}`, -32600, "1"},
		"a number as method":     {`{"jsonrpc":"2.0","id":1,"method":5}`, -32600, "1"},
		"a list as params":       {`{"jsonrpc":"2.0","id":1,"method":"ping","params":[]}`, -32602, "1"},
		"an unknown method":      {`{"jsonrpc":"2.0","id":"a","method":"resources/list"}`, -32601, `"a"`},
		"initialize, no version": {legacy("initialize", `{}`), -32602, "1"},
		"an unknown tool":        {legacy("tools/call", `{"name":"delete_everything"}`), -32602, "1"},
		"no tool":                {legacy("tools/call", `{}`), -32602, "1"},
		"no params":              {`{"jsonrpc":"2.0","id":1,"method":"tools/call"}`, -32602, "1"},
		"a list as arguments":    {legacy("tools/call", `{"name":"get_report_summary","arguments":[]}`), -32602, "1"},
		"a cursor of no list":    {legacy("tools/list", `{"cursor":"x"}`), -32602, "1"},

		"discover without a version":         {legacy("server/discover", `{}`), -32602, "1"},
		"a version, no capabilities":         {legacy("tools/list", meta(version+`:"2026-07-28"`)), -32602, "1"},
		"capabilities, no version":           {legacy("tools/list", meta(caps+`:{}`)), -32602, "1"},
		"a version that is no string":        {legacy("tools/list", meta(version+`:1,`+caps+`:{}`)), -32602, "1"},
		"a handshake in the current version": {modern("initialize", `"protocolVersion":"2026-07-28"`), -32601, "1"},
		"a ping in the current version":      {modern("ping", ""), -32601, "1"},
		"an unknown tool, current version":   {modern("tools/call", `"name":"delete_everything"`), -32602, "1"},
	} {
		t.Run(name, func(t *testing.T) {
			// The server goes on after an error.
			got := talk(t, noReport(), c.line, `{"jsonrpc":"2.0","id":99,"method":"ping"}`)
			if len(got) != 2 || string(got[1].ID) != "99" {
				t.Fatalf("got %+v, want an error and the answer to the ping after it", got)
			}
			if got[0].Error == nil || got[0].Error.Code != c.code || string(got[0].ID) != c.id {
				t.Errorf("got id %s, %+v, want code %d for id %q", got[0].ID, got[0].Error, c.code, c.id)
			}
		})
	}
}

func TestErrors_AVersionThisServerDoesNotSpeak(t *testing.T) {
	a := one(t, noReport(), strings.Replace(modern("tools/list", ""), "2026-07-28", "1900-01-01", 1))
	if a.Error == nil || a.Error.Code != -32022 {
		t.Fatalf("got %+v, want code -32022", a)
	}
	want := map[string]any{"requested": "1900-01-01",
		"supported": []any{"2026-07-28", "2025-11-25", "2025-06-18", "2024-11-05"}}
	if !reflect.DeepEqual(a.Error.Data, want) {
		t.Errorf("data = %v, want %v", a.Error.Data, want)
	}
}

func TestServe_AnswersNoNotification(t *testing.T) {
	got := talk(t, noReport(),
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":7}}`,
		`{"jsonrpc":"2.0","method":"tools/call","params":{"name":"delete_everything"}}`,
		`{"jsonrpc":"2.0","method":"no/such","params":[]}`,
		`{"jsonrpc":"2.0","ID":1,"method":"ping"}`, // JSON names are case sensitive
		`{"jsonrpc":"2.0","id":7,"result":{}}`,
		`{"jsonrpc":"2.0","id":7,"error":{"code":1,"message":"no"}}`,
		``, "  \r",
	)
	if len(got) != 0 {
		t.Errorf("got %+v, want no answer", got)
	}
}

// spaces is n spaces that are never in memory all at once.
type spaces struct{ left int }

func (s *spaces) Read(p []byte) (int, error) {
	if s.left == 0 {
		return 0, io.EOF
	}
	n := min(len(p), s.left)
	for i := range p[:n] {
		p[i] = ' '
	}
	s.left -= n
	return n, nil
}

func TestServe_RefusesAHugeRequest(t *testing.T) {
	const ping = `{"jsonrpc":"2.0","id":1,"method":"ping"}` + "\n"
	const huge = 64 << 20
	in := io.MultiReader(&spaces{left: huge}, strings.NewReader(ping), strings.NewReader(ping))
	var out bytes.Buffer
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	if err := Serve(t.Context(), in, &out, noReport()); err != nil {
		t.Fatal(err)
	}
	runtime.ReadMemStats(&after)
	if used := after.TotalAlloc - before.TotalAlloc; used > huge/8 {
		t.Errorf("a %d byte request took %d bytes of memory", huge, used)
	}
	got := answers(t, out.String())
	if len(got) != 2 {
		t.Fatalf("got %+v, want a refusal and the answer to the next request", got)
	}
	if got[0].Error == nil || got[0].Error.Code != -32600 || got[0].ID != nil || !strings.Contains(got[0].Error.Message, "256 KiB") {
		t.Errorf("got %+v, want a refusal that names the limit", got[0])
	}
	if got[1].Error != nil || string(got[1].ID) != "1" {
		t.Errorf("got %+v, want the answer to the ping", got[1])
	}
}

func TestServe_TakesARequestAtTheLimit(t *testing.T) {
	const ping = `{"jsonrpc":"2.0","id":1,"method":"ping"}`
	pad := strings.Repeat(" ", maxRequest-len(ping)-1)
	if a := one(t, noReport(), pad+ping); a.Error != nil {
		t.Errorf("a request of %d bytes was refused: %+v", maxRequest, a.Error)
	}
	if a := one(t, noReport(), pad+" "+ping); a.Error == nil {
		t.Errorf("a request of %d bytes was taken", maxRequest+1)
	}
}

func TestServe_AnswersALastLineWithNoLineEnd(t *testing.T) {
	var out bytes.Buffer
	if err := Serve(t.Context(), strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`), &out, noReport()); err != nil {
		t.Fatal(err)
	}
	if got := answers(t, out.String()); len(got) != 1 {
		t.Errorf("got %+v, want one answer", got)
	}
}

func TestServe_StopsWhenItIsToldTo(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	in, client := io.Pipe() // a client that says nothing and stays
	defer client.Close()
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, in, io.Discard, noReport()) }()
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("got %v, want a clean stop", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the server waits for its input after it was told to stop")
	}
}

func TestServe_EndsWhenTheClientIsGone(t *testing.T) {
	err := Serve(t.Context(), strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`+"\n"), errWriter{}, noReport())
	if err == nil || !strings.Contains(err.Error(), "the client is gone") {
		t.Errorf("got %v, want the write error", err)
	}
}

func TestServe_AFaultInsideIsAnError(t *testing.T) {
	var notes bytes.Buffer
	o := noReport()
	o.Find = func() (string, error) { panic("boom") }
	o.Notes = &notes
	got := talk(t, o, legacy("tools/call", `{"name":"get_report_summary"}`), legacy("ping", `{}`))
	if len(got) != 2 || got[0].Error == nil || got[0].Error.Code != -32603 || got[1].Error != nil {
		t.Fatalf("got %+v, want an internal error and then the answer to the ping", got)
	}
	if !strings.Contains(notes.String(), "boom") {
		t.Errorf("the notes %q do not say what went wrong", notes.String())
	}
}
