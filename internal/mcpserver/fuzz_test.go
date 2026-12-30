package mcpserver

import (
	"bytes"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

// No input makes the server fail, stay silent about a request or write anything
// that is not an answer.
func FuzzServe(f *testing.F) {
	for _, line := range []string{
		legacy("initialize", `{"protocolVersion":"2025-11-25"}`),
		modern("server/discover", ""),
		modern("tools/list", ""),
		legacy("tools/list", `{"cursor":"x"}`),
		call("list_report_agents", `{"band":"high","limit":2,"cursor":"a-b-1"}`),
		call("get_report_agent", `{"id":"dsc_00000000000000a1"}`),
		call("list_report_sources", ""),
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`[]`, `{"jsonrpc":"2.0","id":1}`, "\xff\n\n{", `{"id":-1.5e3,"jsonrpc":"2.0","method":"ping"}`,
	} {
		f.Add([]byte(line))
	}
	path := filepath.Join(f.TempDir(), "report.json")
	raw, err := sample().Canonical()
	if err != nil {
		f.Fatal(err)
	}
	if err := swap(path, raw); err != nil {
		f.Fatal(err)
	}
	f.Fuzz(func(t *testing.T, in []byte) {
		var out, notes bytes.Buffer
		o := serving(path)
		o.Notes = &notes
		if err := Serve(t.Context(), bytes.NewReader(in), &out, o); err != nil {
			t.Fatal(err)
		}
		if notes.Len() > 0 {
			t.Errorf("a fault inside the server: %s", notes.String())
		}
		if got, most := len(answers(t, out.String())), bytes.Count(in, []byte("\n"))+1; got > most {
			t.Errorf("%d answers to %d lines", got, most)
		}
	})
}

// No file makes the server fail: it is read as a report or refused. This works
// in memory, below load, to try many files.
func FuzzReport(f *testing.F) {
	good, err := sample().Canonical()
	if err != nil {
		f.Fatal(err)
	}
	f.Add(good)
	f.Add([]byte(`{}`))
	f.Add([]byte(`{"schema_version":"2","reported_at":"2026-12-30T09:00:00Z","run":{},"agents":[{}],"observations":[{"kind":"agent"}],"sources":[{}]}`))
	f.Add([]byte(strings.Replace(string(good), `"score":82`, `"score":-9e99`, 1)))
	f.Fuzz(func(t *testing.T, raw []byte) {
		file := bytes.NewReader(raw)
		r, err := read(t.Context(), file, int64(len(raw)))
		if err != nil {
			var why fault
			if !errors.As(err, &why) {
				t.Errorf("the error is not in words for a person: %v", err)
			}
			return
		}
		r.path = "report.json"
		s := &server{Options: serving(r.path)}
		for _, tool := range tools {
			args := map[string]any{}
			if tool.name == "get_report_agent" {
				if len(r.rows) == 0 || r.rows[0].id == "" {
					continue
				}
				args["id"] = r.rows[0].id
			}
			build, err := tool.ask(&question{server: s, tool: tool.name, args: args, report: r, file: file})
			if err == nil {
				_, err = fit(build)
			}
			var said refusal
			if err != nil && !errors.As(err, &said) {
				t.Errorf("%s: %v", tool.name, err)
			}
		}
	})
}
