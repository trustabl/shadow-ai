package tracestest

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"time"
)

// Traces that coding agents send of themselves. Claude Code's are like the ones that its
// version 2.1.358 sent, and the others are laid out after each maker's source code. A
// person ran each on a machine of their own, and only Claude Code's say who.
//
//	Gemini CLI names itself as an agent on every span.
//	Qwen Code does on every run, and its subagent has a name of its own.
//	GitHub Copilot does the same in VS Code, and a chat in the editor is one more name.
//	GitHub Copilot CLI and Goose name themselves.
//	Claude Code marks each run, and names no agent.
//
// The sessions of Gemini CLI, Qwen Code and Claude Code are also in the log records of
// opentelemetrytest.
//
//go:embed coding.json
var codingAgents []byte

// Coding gives those traces, or only the ones that these tracers wrote.
func Coding(tracers ...string) []Trace {
	var list []struct {
		Scope    string
		Resource Attrs
		Hours    int   // since it ran
		Each     Attrs // what each of its spans has
		Spans    []struct {
			ID, Parent string
			Kind       int
			Attrs      Attrs
		}
	}
	if err := json.Unmarshal(codingAgents, &list); err != nil {
		panic("tracestest: " + err.Error())
	}
	var all []Trace
	for i, one := range list {
		if len(tracers) > 0 && !slices.Contains(tracers, one.Scope) {
			continue
		}
		b := Batch{Resource: one.Resource, Scope: one.Scope}
		for _, s := range one.Spans {
			maps.Copy(s.Attrs, one.Each)
			b.Spans = append(b.Spans, Span{Trace: fmt.Sprintf("c%d", i+1), ID: s.ID, Parent: s.Parent, Kind: s.Kind,
				Ago: time.Duration(one.Hours) * time.Hour, Attrs: s.Attrs})
		}
		all = append(all, Trace{b})
	}
	return all
}
