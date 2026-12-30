package parts

import "strings"

// CursorSettings is what one of Cursor's files says about approvals. The
// commands, tools and instructions in it are counted, not kept.
type CursorSettings struct {
	HasPolicy  bool
	Rules      Rules
	AnyMCPTool bool // every tool of every MCP server runs without asking
	SandboxOff bool
}

// ReadCursorSettings reads permissions.json or sandbox.json. The two share no
// key, so one reader takes both.
func ReadCursorSettings(doc map[string]any) CursorSettings {
	var c CursorSettings
	// An entry without a colon is one Cursor ignores.
	for _, entry := range stringList(doc["mcpAllowlist"]) {
		server, tool, ok := strings.Cut(strings.TrimSpace(entry), ":")
		if !ok {
			continue
		}
		c.Rules.Allow++
		if server == "*" && tool == "*" {
			c.AnyMCPTool = true
		}
	}
	c.Rules.Allow += len(stringList(doc["terminalAllowlist"]))
	c.SandboxOff = str(doc["type"]) == "insecure_none"
	for _, key := range []string{"mcpAllowlist", "terminalAllowlist", "autoRun", "type"} {
		if _, ok := doc[key]; ok {
			c.HasPolicy = true
		}
	}
	return c
}
