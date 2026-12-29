package code

import (
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/trustabl/shadow-ai/internal/yamlite"
	"github.com/trustabl/shadow-ai/signatures"
)

// Limits on the workflow files of one repo. Anyone who can open a pull request
// can write one, and an alias lets a small file describe a very large workflow,
// so what is visited is counted, not only what is read.
const (
	maxWorkflowFiles  = 500
	maxWorkflowSteps  = 10000 // jobs and steps visited in one file
	maxWorkflowAgents = 100   // agents kept from one file
)

// workflowClass is the class of an agent that a workflow starts.
const workflowClass = "workflow"

// Workflow says how a GitHub Actions workflow starts an agent. It holds names
// only. The value of a with: or an env: is never kept: a prompt is one of them.
type Workflow struct {
	// Job is the id of the job.
	Job string
	// Agent is the id of the agent in the bundle's workflow actions, and Action
	// the action that starts it, such as owner/repo.
	Agent, Action string
	// Ref is the tag, branch or commit of the action, as the step names it.
	Ref string
	// Events are the events that start the workflow, sorted.
	Events []string
	// Writes are the write permissions the file gives the job's token, such as
	// contents:write, sorted. An empty list does not say the agent cannot write:
	// the file may leave the permissions to the repo's settings, and the action
	// may be given another credential.
	Writes []string
}

var (
	// jobIDShape is GitHub's rule for a job id.
	jobIDShape = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_-]{0,99}$`)
	eventShape = regexp.MustCompile(`^[a-z][a-z_]{0,39}$`)
	permShape  = regexp.MustCompile(`^[a-z][a-z-]{0,39}$`)
)

// isWorkflow reports whether a repo path is a GitHub Actions workflow file.
// GitHub reads no folder below .github/workflows.
func isWorkflow(rel string) bool {
	dir, base := path.Split(rel)
	return dir == ".github/workflows/" && (strings.HasSuffix(base, ".yml") || strings.HasSuffix(base, ".yaml"))
}

// workflowAgents finds the agents a workflow file starts: one for each step
// that uses an action the bundle lists. ok is false when the file, or a part of
// it that could hold an agent, was not read. What was found still counts.
// Nothing in the file is run, expanded or fetched.
func workflowAgents(rel string, data []byte, b *signatures.Bundle) (agents []Agent, ok bool) {
	doc, err := yamlite.ParseDoc(data)
	if err != nil {
		return nil, false
	}
	if doc.Root == nil {
		return nil, true // empty, or commented out
	}
	root, isMap := doc.Root.(map[string]any)
	if !isMap {
		return nil, false
	}
	jobs, isMap := root["jobs"].(map[string]any)
	if !isMap {
		return nil, false
	}
	events := workflowEvents(root["on"])
	ok = true
	left := maxWorkflowSteps
	for _, id := range sortedNames(jobs) {
		if left--; left < 0 {
			return agents, false
		}
		job, isMap := jobs[id].(map[string]any)
		if !isMap || !jobIDShape.MatchString(id) {
			ok = false
			continue
		}
		steps, isList := job["steps"].([]any)
		if !isList && job["steps"] != nil {
			ok = false
			continue
		}
		perms, set := job["permissions"]
		if !set {
			perms = root["permissions"]
		}
		writes := writePermissions(perms)
		for _, s := range steps {
			if left--; left < 0 {
				return agents, false
			}
			step, isMap := s.(map[string]any)
			if !isMap {
				ok = false
				continue
			}
			uses, _ := step["uses"].(string)
			m, found := b.MatchAction(uses)
			if !found || m.Agent.Job != "" && m.Agent.Job != id {
				continue
			}
			if len(agents) == maxWorkflowAgents {
				return agents, false
			}
			agents = append(agents, Agent{
				// The version of the action is not in the id, so the agent stays
				// the same one when the action is updated.
				ID:        AgentID(m.Agent.ID, workflowClass, rel, id),
				SDK:       m.Action,
				Class:     workflowClass,
				Path:      rel,
				Name:      m.Agent.Name + " (" + strings.TrimSuffix(fileStem(rel), ".lock") + ")",
				StartLine: doc.Line(step),
				// A workflow does not say what the agent can do with what it is given.
				Opaque:     true,
				Privileged: len(writes) > 0,
				Workflow: &Workflow{
					Job: id, Agent: m.Agent.ID, Action: m.Action, Ref: m.Ref, Events: events, Writes: writes,
				},
			})
		}
	}
	return agents, ok
}

// workflowEvents lists the names of the events that start a workflow, from its
// on key: one name, a list of names, or a mapping by name.
func workflowEvents(on any) []string {
	var names []string
	switch v := on.(type) {
	case string:
		names = []string{v}
	case []any:
		for _, x := range v {
			if s, ok := x.(string); ok {
				names = append(names, s)
			}
		}
	case map[string]any:
		names = sortedNames(v)
	}
	names = slices.DeleteFunc(names, func(n string) bool { return !eventShape.MatchString(n) })
	slices.Sort(names)
	return slices.Compact(names)
}

// writePermissions lists the write permissions of a permissions key.
func writePermissions(perms any) []string {
	switch v := perms.(type) {
	case string:
		if v == "write-all" {
			return []string{v}
		}
	case map[string]any:
		var out []string
		for _, name := range sortedNames(v) {
			if v[name] == "write" && permShape.MatchString(name) {
				out = append(out, name+":write")
			}
		}
		return out
	}
	return nil
}

func sortedNames(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
