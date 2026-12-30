package code

import (
	"crypto/sha256"
	"encoding/hex"
	"sort"
	"strconv"
	"strings"

	"github.com/trustabl/shadow-ai/schema"
)

// Agent is one agent in code: one the Analyzer found, reduced to allow-listed
// facts, or one a workflow file starts. Lists are sorted sets and Path uses
// forward slashes.
type Agent struct {
	ID string
	// SDK is what the agent is built with: a framework, or the action that starts
	// it from a workflow.
	SDK         string
	Class       string
	Language    string
	Path        string
	Name        string
	StartLine   int
	EndLine     int
	Tools       []string
	HostedTools []string
	MCPServers  []string
	// AllRead is true when the code names every tool the agent is given and it is known
	// what each of them is, so that an agent with no MCP server here, or with no tool that
	// runs commands, has none. False says that there can be more than the lists hold.
	AllRead bool
	// Unlisted is true when a list in the code can hold a tool or a server that is not in
	// these: it is made elsewhere, or one of its entries is no name.
	Unlisted   bool
	Opaque     bool
	Privileged bool
	Findings   schema.Findings
	// RulesRun is true when the Analyzer ran every rule it has over every file of the
	// repo, so that an agent with no finding here has none.
	RulesRun bool
	Rules    []string
	Owner    OwnerClaim
	// Controls are the policy toolkits that hold the agent. None says that no
	// toolkit was found, not that nothing holds it.
	Controls []Control
	// Workflow is set only for an agent a workflow starts. The Analyzer did not
	// read such an agent, so its findings are not known.
	Workflow *Workflow
}

// AgentID returns the Analyzer's agent id: "agt_" plus the first 8 hex digits
// of the SHA-256 of "sdk|class|path|name", with every backslash in path
// turned into a slash.
func AgentID(sdk, class, path, name string) string {
	path = strings.ReplaceAll(path, `\`, "/")
	sum := sha256.Sum256([]byte(sdk + "|" + class + "|" + path + "|" + name))
	return "agt_" + hex.EncodeToString(sum[:])[:8]
}

// assignIDs sorts agents in place (stable) by path, start line and id, then
// gives the second agent with an id the suffix -2, the third -3, and so on.
func assignIDs(agents []Agent) {
	sort.SliceStable(agents, func(i, j int) bool {
		a, b := agents[i], agents[j]
		if a.Path != b.Path {
			return a.Path < b.Path
		}
		if a.StartLine != b.StartLine {
			return a.StartLine < b.StartLine
		}
		return a.ID < b.ID
	})
	seen := map[string]int{}
	for i := range agents {
		seen[agents[i].ID]++
		if n := seen[agents[i].ID]; n > 1 {
			agents[i].ID += "-" + strconv.Itoa(n)
		}
	}
}
