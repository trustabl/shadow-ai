package opentelemetry

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"testing"
	"time"
)

// What the reader does with spans is tested with it, in connectors/internal/traces.
// Here it is tested over files, as this source reads them.

// maxText is the longest text the reader keeps of an attribute.
const maxText = 512

// digest is how the reader stands in for a name or a place that an id cannot hold.
func digest(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:8])
}

func hexOf(i int) string { return strconv.FormatInt(int64(i), 16) }

// openInferenceRun is an agent's run that names no agent.
func openInferenceRun(id, parent string) testSpan {
	return testSpan{id: id, parent: parent, kind: 1, attrs: attrs{"openinference.span.kind": "AGENT"}}
}

// step is a part of a workflow that is no agent.
func step(id, parent string) testSpan {
	return testSpan{id: id, parent: parent, kind: 1, attrs: attrs{"openinference.span.kind": "CHAIN"}}
}

func TestAgents_AcrossFilesAndServices(t *testing.T) {
	dir := t.TempDir()
	call := toolCall("b", "a", "create_issue")
	call.kind, call.attrs["mcp.method.name"] = 3, "tools/call"
	served := toolCall("c", "b", "create_issue")
	served.kind, served.attrs["mcp.method.name"] = 2, "tools/call"
	// Each program's Collector wrote its own file.
	write(t, dir, "server.json", line(service("github-mcp"), served, testSpan{id: "d", parent: "c", kind: 3, attrs: attrs{"gen_ai.operation.name": "chat", "gen_ai.request.model": "gpt-5-mini"}}), 0)
	write(t, dir, "bot.json", line(service("bot"), call, agentRun("a", "", "Triage")), time.Hour)

	out := run(t, defaultLimits, dir)
	wantAgents(t, out, map[string][]string{"bot/Triage": {"create_issue", "mcp:github-mcp", "model:gpt-5-mini"}})
	wantGaps(t, out)
}

// A retry and a copied file repeat spans, which count once.
func TestAgents_TheSameSpanTwice(t *testing.T) {
	dir := t.TempDir()
	one := oneAgent("1", "Triage", "search")
	write(t, dir, "data.json", one+one, 0)
	write(t, dir, "data-2026-01-15T09-00-00.000.json", one, time.Hour)
	out := run(t, defaultLimits, dir)
	wantAgents(t, out, map[string][]string{"bot/Triage": {"search"}})
	if n := counted(out, "spans read"); n != 2 {
		t.Errorf("spans read = %d, want 2", n)
	}

	// Within the limit too: the copies take no room.
	small := defaultLimits
	small.spans = 2
	wantGaps(t, run(t, small, dir))
}
