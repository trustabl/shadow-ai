package mcpserver

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/schema"
)

func ptr[T any](v T) *T { return &v }

// seen is one sighting of an agent.
func seen(connector, kind, name string, evidence schema.Evidence) schema.Observation {
	return schema.Observation{
		SchemaVersion: "2", Kind: kind, Collector: "discover", Connector: connector, Role: "found",
		Source: "platform:" + connector, ObservedAt: "2026-12-30T08:59:00Z", Layer: 3, AgentType: "builder_agent",
		Name: name, Confidence: 90, Evidence: evidence, Keys: []string{"platform:" + connector + ":" + name},
	}
}

// sample is a report of one run with every state a column can have:
//
//   - billing-bot has all of its columns filled,
//   - Claude Code has a suggested owner and a score that is a minimum,
//   - ChatGPT was looked at for an owner and has none,
//   - nightly-job has no score and no source could name an owner,
//   - mystery is a record that no agent entry names.
func sample() schema.Report {
	bot := seen("code", "agent", "billing-bot", schema.Evidence{"kind": "code", "path": "src/billing.py", "framework": "crewai"})
	claude := seen("endpoint", "agent", "Claude Code", schema.Evidence{"kind": "ide_extension", "ide": "vscode", "version": "1.0.100"})
	fleet := seen("fleet", "agent", "Claude Code", schema.Evidence{"kind": "npm_package", "package": "claude-code"})
	fleet.ObservedAt = "2026-12-29T08:00:00Z"
	hook := seen("endpoint", "part", "PreToolUse", schema.Evidence{"kind": "client_config"})
	hook.Attributes = schema.Attributes{"scope": "user", "type": "hook"}
	chat := seen("okta", "agent", "ChatGPT", schema.Evidence{"kind": "oauth_grant", "provider": "okta", "scopes": []string{"openid"}})
	job := seen("cluster-kubernetes", "agent", "nightly-job", schema.Evidence{"kind": "workload", "cluster": "lab"})
	mystery := seen("cloud-ecs", "agent", "mystery", schema.Evidence{"kind": "workload", "workload": "service/mystery"})
	mystery.AgentType, mystery.Confidence = "workload", 30
	lead := seen("endpoint", "lead", "Claude desktop app", schema.Evidence{"kind": "installed_app"})

	return schema.Report{
		SchemaVersion: "2", Collector: "discover", ReportedAt: "2026-12-30T09:00:00Z",
		Tool:       &schema.Tool{Name: "trustabl-discover", Version: "1.2.3", Signatures: "2026-12-01"},
		Run:        &schema.Run{ID: strings.Repeat("ab", 16), Part: 1, Parts: 1},
		NotCovered: &[]string{"browser_builtin_ai"},
		Sources: []schema.SourceEntry{
			{ID: "cloud-ecs", Roles: []string{"found"}, Status: "used", Tested: "untested", Observations: 1, LastOK: "2026-12-30T09:00:00Z"},
			{ID: "cluster-kubernetes", Roles: []string{"found"}, Status: "used", Tested: "live", Observations: 1, LastOK: "2026-12-30T09:00:00Z"},
			{ID: "code", Roles: []string{"found", "risk"}, Status: "used", Tested: "live", Observations: 1, LastOK: "2026-12-30T09:00:00Z"},
			{ID: "endpoint", Roles: []string{"found"}, Status: "partial", Tested: "live", Observations: 3, Gaps: []string{"browser_builtin_ai", "read_denied.home"}, LastOK: "2026-12-20T09:00:00Z"},
			{ID: "entra", Roles: []string{"found", "identity"}, Status: "not_connected", Tested: "untested"},
			{ID: "fleet", Roles: []string{"found"}, Status: "used", Tested: "live", Observations: 1, LastOK: "2026-12-30T09:00:00Z"},
			{ID: "github", Roles: []string{"found", "identity"}, Status: "failed", Tested: "live", Problem: "credential_refused"},
			{ID: "okta", Roles: []string{"found", "identity"}, Status: "used", Tested: "live", Observations: 1, Gaps: []string{"older-events"}, LastOK: "2026-12-30T09:00:00Z"},
			{ID: "slack", Roles: []string{"access"}, Status: "skipped", Tested: "untested"},
		},
		Recommendations: []schema.Recommendation{{Column: "owner", Agents: 2, Connectors: []string{"entra", "github"}}},
		Observations:    []schema.Observation{bot, claude, fleet, hook, chat, job, mystery, lead},
		Agents: []schema.Agent{
			{ID: "dsc_00000000000000a3", Name: "ChatGPT", AgentType: "personal_agent", Layer: 4,
				Keys: []string{"oauth:0oa1:sam@corp.test"}, PrimaryKey: "oauth:0oa1:sam@corp.test", Unowned: true,
				Score: ptr(20), Band: "low", ScorePartial: true, NotChecked: []string{"active_risk", "risks", "stage"},
				Factors: []schema.Factor{{Factor: "no_owner", Points: 20}}, Action: "move_to_constrain",
				Confidence: 70, Sources: []string{"okta"}, Observations: []string{chat.ContentSHA256()}},
			{ID: "dsc_00000000000000a1", Aliases: []string{"dsc_00000000000000f1"}, Name: "billing-bot", AgentType: "code_agent", Layer: 1,
				Keys:       []string{"repo:github.com/acme/agents:src/billing.py#agt_00000001"},
				PrimaryKey: "repo:github.com/acme/agents:src/billing.py#agt_00000001",
				Owner:      &schema.Owner{Person: "dana@corp.test", Via: "codeowners", Strength: "strong"},
				Touches:    []schema.Touch{{Kind: "tool", Value: "Refund an order"}},
				Risks:      []schema.Risk{{Signal: "finding", Severity: "high", Sources: 1}},
				Score:      ptr(82), Band: "high", Stage: "unconstrained", Action: "propose_isolation",
				Confidence: 95, Sources: []string{"code"}, Observations: []string{bot.ContentSHA256()}},
			{ID: "dsc_00000000000000a2", Name: "Claude Code", AgentType: "coding_agent", Layer: 2,
				Keys: []string{"sig:claude@dev_1"}, PrimaryKey: "sig:claude@dev_1", Devices: []string{"dana-win11"},
				Owner: &schema.Owner{Person: "dana@corp.test", Via: "home_account", Strength: "weak"},
				Score: ptr(59), Band: "medium", ScorePartial: true, NotChecked: []string{"active_risk", "risks", "touches"},
				Stage: "constrained", Control: &schema.Control{Mechanism: "hooks", Strength: 2},
				Parts:  []schema.Part{{Type: "hook", Name: "PreToolUse", Scope: "user"}},
				Action: "manage_in_trustabl", Confidence: 90, Sources: []string{"endpoint", "fleet"},
				Observations: []string{claude.ContentSHA256(), fleet.ContentSHA256(), hook.ContentSHA256()}},
			{ID: "dsc_00000000000000a4", Name: "nightly-job", AgentType: "workload", Layer: 2,
				Keys: []string{"resource:kubernetes:lab/agents/cronjob/nightly/job"}, PrimaryKey: "resource:kubernetes:lab/agents/cronjob/nightly/job",
				NotChecked: []string{"owner", "risks", "stage", "touches"},
				Confidence: 70, Sources: []string{"cluster-kubernetes"}, Observations: []string{job.ContentSHA256()}},
		},
		Setups: []schema.Setup{
			{Repo: "github.com/acme/agents", Client: "claude", Findings: schema.Findings{High: 1}},
			{Repo: "github.com/acme/site", Client: "cursor"},
		},
	}
}

// put writes r as the run does, in place of the file that is there.
func put(t *testing.T, path string, r schema.Report) {
	t.Helper()
	raw, err := r.Canonical()
	if err != nil {
		t.Fatal(err)
	}
	putRaw(t, path, raw)
}

func putRaw(t *testing.T, path string, raw []byte) {
	t.Helper()
	if err := swap(path, raw); err != nil {
		t.Fatal(err)
	}
}

func swap(path string, raw []byte) error {
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer root.Close()
	name := filepath.Base(path)
	if err := root.WriteFile(name+".tmp", raw, 0o600); err != nil {
		return err
	}
	return root.Rename(name+".tmp", name)
}

// serving is a server that answers from the report at path.
func serving(path string) Options {
	return Options{
		Find:        func() (string, error) { return path, nil },
		SourceNames: map[string]string{"okta": "Okta", "endpoint": "This machine", "code": "Code", "cluster-kubernetes": "Kubernetes"},
		Version:     "1.2.3",
		Home:        filepath.Dir(path),
		Now:         func() time.Time { return clock },
	}
}

// with is a server that answers from r.
func with(t *testing.T, r schema.Report) Options {
	t.Helper()
	path := filepath.Join(t.TempDir(), "report.json")
	put(t, path, r)
	return serving(path)
}

func call(tool, args string) string {
	if args == "" {
		args = "{}"
	}
	return legacy("tools/call", `{"name":"`+tool+`","arguments":`+args+`}`)
}

// textOf gives the text of a tool's answer and whether it is an error.
func textOf(t *testing.T, a answer) (string, bool) {
	t.Helper()
	if a.Error != nil {
		t.Fatalf("got a protocol error: %+v", a.Error)
	}
	content, _ := a.Result["content"].([]any)
	if len(content) != 1 {
		t.Fatalf("got %v, want one piece of content", a.Result)
	}
	block, _ := content[0].(map[string]any)
	text, _ := block["text"].(string)
	if block["type"] != "text" || text == "" {
		t.Fatalf("got %v, want a text", block)
	}
	failed, ok := a.Result["isError"].(bool)
	if !ok {
		t.Fatalf("got %v, want isError", a.Result)
	}
	return text, failed
}

// data is an answer of a tool: a JSON object that fits in the size limit.
func data(t *testing.T, a answer) map[string]any {
	t.Helper()
	text, failed := textOf(t, a)
	if failed {
		t.Fatalf("the tool refused: %s", text)
	}
	if len(text) > maxAnswer {
		t.Errorf("the answer is %d bytes, over the limit of %d", len(text), maxAnswer)
	}
	var v map[string]any
	if err := json.Unmarshal([]byte(text), &v); err != nil {
		t.Fatalf("not a JSON object: %v in %s", err, text)
	}
	return v
}

// ask calls a tool of a new server and gives its answer.
func ask(t *testing.T, o Options, tool, args string) map[string]any {
	t.Helper()
	return data(t, one(t, o, call(tool, args)))
}

// refused calls a tool that must say no, and gives what it says.
func refused(t *testing.T, o Options, tool, args string) string {
	t.Helper()
	text, failed := textOf(t, one(t, o, call(tool, args)))
	if !failed {
		t.Fatalf("%s %s was answered: %s", tool, args, text)
	}
	return text
}

// at gives the value at a path of names, such as "report.age".
func at(t *testing.T, v any, path string) any {
	t.Helper()
	for _, name := range strings.Split(path, ".") {
		m, ok := v.(map[string]any)
		if !ok {
			t.Fatalf("no %s in %v", path, v)
		}
		v = m[name]
	}
	return v
}

// column gives one field of each entry of a list, joined with commas.
func column(t *testing.T, v any, list, field string) string {
	t.Helper()
	rows, ok := at(t, v, list).([]any)
	if !ok {
		t.Fatalf("no list %s in %v", list, v)
	}
	var out []string
	for _, row := range rows {
		out = append(out, fmt.Sprint(row.(map[string]any)[field]))
	}
	return strings.Join(out, ",")
}

// session is a server that stays up between questions.
type session struct {
	t   *testing.T
	in  *io.PipeWriter
	out *bufio.Reader
}

func start(t *testing.T, o Options) *session {
	t.Helper()
	inRead, inWrite := io.Pipe()
	outRead, outWrite := io.Pipe()
	done := make(chan error, 1)
	go func() {
		err := Serve(t.Context(), inRead, outWrite, o)
		outWrite.CloseWithError(io.EOF)
		done <- err
	}()
	t.Cleanup(func() {
		inWrite.Close()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	return &session{t, inWrite, bufio.NewReader(outRead)}
}

func (s *session) send(line string) answer {
	s.t.Helper()
	if _, err := io.WriteString(s.in, line+"\n"); err != nil {
		s.t.Fatal(err)
	}
	text, err := s.out.ReadString('\n')
	if err != nil {
		s.t.Fatal(err)
	}
	return answers(s.t, text)[0]
}

func (s *session) ask(tool, args string) map[string]any {
	s.t.Helper()
	return data(s.t, s.send(call(tool, args)))
}
