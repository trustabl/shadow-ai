package opentelemetry

import "strings"

// setup is what a log record says of how a coding agent is set up. What it does not
// say is not known: a record with no flag does not prove that approvals are on.
type setup struct {
	// servers are the MCP servers it has, by the names people gave them. more is true
	// when the record names more than are read of one.
	servers []string
	more    bool
	// unnamed is true for a server whose name the program was told to leave out.
	unnamed bool
	// The two flags mean what they do on a machine: the program does not ask before
	// it acts, or acts outside of its sandbox.
	approvalsOff, sandboxOff bool
}

// programs read what a record says, by the reader that the detection data names for
// its program. An attribute counts only on the events its maker documents it for, so
// the same name on another event is not taken for it.
var programs = map[string]func(event string, a logFields) setup{
	"claude": claudeSetup,
	"codex":  codexSetup,
	"gemini": geminiSetup,
}

// claudeSetup reads the events of code.claude.com/docs/en/monitoring-usage.
func claudeSetup(event string, a logFields) (s setup) {
	const off = "bypassPermissions"
	switch event {
	case "mcp_server_connection":
		// A failed one is a server that it could not reach.
		if a.get(logStatus) != "connected" && a.get(logStatus) != "disconnected" {
			break
		}
		if name := a.get(logServer); name != "" {
			s.servers = []string{name}
		} else {
			s.unnamed = true
		}
	case "permission_mode_changed":
		s.approvalsOff = a.get(logFromMode) == off || a.get(logToMode) == off
	case "tool_decision", "safety_event":
		s.approvalsOff = a.get(logPermission) == off
	}
	return s
}

// codexSetup reads the event with which a conversation starts.
func codexSetup(event string, a logFields) (s setup) {
	if event == "conversation_starts" {
		s.servers, s.more = names(a.get(logServers))
		s.approvalsOff = a.get(logPolicy) == "never"
		s.sandboxOff = a.get(logSandbox) == "danger-full-access"
	}
	return s
}

// geminiSetup reads the settings a session starts with, and what a person changes
// while it runs. Qwen Code, which was made from Gemini CLI, writes the first and the
// last of these events.
func geminiSetup(event string, a logFields) (s setup) {
	const off = "yolo"
	switch event {
	case "config":
		s.servers, s.more = names(a.get(logServers))
		s.approvalsOff = a.get(logApproval) == off
	case "plan.approval_mode_switch":
		s.approvalsOff = a.get(logFromMode) == off || a.get(logToMode) == off
	case "plan.approval_mode_duration":
		s.approvalsOff = a.get(logMode) == off
	case "conversation_finished":
		s.approvalsOff = a.get(logFinished) == off
	}
	return s
}

// maxNames is how many servers are read of one record and kept of one coding agent,
// which is as many as a report takes. A forged list can be far longer.
const maxNames = 200

// names are the names in a text that has commas between them. more is true when it
// has more of them than are read.
func names(list string) (out []string, more bool) {
	for name := range strings.SplitSeq(list, ",") {
		if name = strings.TrimSpace(name); name == "" {
			continue
		}
		if len(out) == maxNames {
			return out, true
		}
		out = append(out, name)
	}
	return out, false
}
