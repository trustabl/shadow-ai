package opentelemetrytest

import (
	"bytes"
	"embed"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// The log records of four coding agents, one file for each, laid out as its maker
// documents them. A file is a list of exports, and holds marks for times and for the
// values that no output may show.
//
//	claude-code: Sam on a Mac that other sources of the fake company list too, who
//	turned approvals off and on again. Dana on Windows, once with names switched
//	off and once with an address the company added. A build machine that names nobody.
//	codex: Lee, with approvals and the sandbox off. Dana, with both on.
//	gemini-cli: Kim, who turned approvals off. Its records hold a machine's id and not
//	which system that is, and the command line it was started with.
//	qwen-code: Lin, with approvals off, by an address the company added. A session that
//	names nobody, as all of them do without one.
//	own-agent: an agent that the company built with Claude Code, with approvals off. Its
//	records name the two customers it worked for.
//
//go:embed *.json
var agentLogs embed.FS

// Customers is the domain of the people that the company's own agent worked for. No
// output may show it.
const Customers = "shop.test"

var mark = regexp.MustCompile(`\{\{(ago|at|secret) ([^}]*)\}\}`)

// Logs are the files a Collector writes from these log records: by name, one export
// a line.
func Logs(now time.Time) map[string]string {
	files := map[string]string{}
	entries, err := agentLogs.ReadDir(".")
	if err != nil {
		panic(err)
	}
	for _, e := range entries {
		raw, err := agentLogs.ReadFile(e.Name())
		if err != nil {
			panic(err)
		}
		files[strings.TrimSuffix(e.Name(), ".json")+".jsonl"] = exports(fill(string(raw), now))
	}
	return files
}

// AllLogs is every line of Logs, for a source that reads one file.
func AllLogs(now time.Time) string {
	var all []string
	for _, lines := range Logs(now) {
		all = append(all, lines)
	}
	slices.Sort(all)
	return strings.Join(all, "")
}

// fill puts times and planted values where the marks are.
func fill(text string, now time.Time) string {
	return mark.ReplaceAllStringFunc(text, func(m string) string {
		part := mark.FindStringSubmatch(m)
		if part[1] == "secret" {
			return secret(part[2])
		}
		ago, err := time.ParseDuration(part[2])
		if err != nil {
			panic(err)
		}
		if then := now.Add(-ago); part[1] == "ago" {
			return strconv.FormatInt(then.UnixNano(), 10)
		} else {
			return then.UTC().Format("2006-01-02T15:04:05.000Z")
		}
	})
}

// exports writes each export of a list on a line of its own.
func exports(list string) string {
	var all []json.RawMessage
	if err := json.Unmarshal([]byte(list), &all); err != nil {
		panic(fmt.Sprintf("opentelemetrytest: %v", err))
	}
	var lines bytes.Buffer
	for _, one := range all {
		if err := json.Compact(&lines, one); err != nil {
			panic(err)
		}
		lines.WriteByte('\n')
	}
	return lines.String()
}
