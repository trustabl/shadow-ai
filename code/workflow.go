package code

import (
	"bytes"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/trustabl/shadow-ai/internal/yamlite"
	"github.com/trustabl/shadow-ai/signatures"
)

// Limits on the workflow files of one repo. Anyone who can open a pull request
// can write one, and an alias lets a small file describe a very large workflow,
// so what is visited is counted, not only what is read, and each visit is short.
const (
	maxWorkflowFiles  = 500
	maxWorkflowSteps  = 10000 // jobs and steps visited in one file
	maxWorkflowAgents = 100   // agents kept from one file
	maxWorkflowNames  = 64    // events, or permissions of a job; GitHub has fewer
	maxUsesLen        = 512   // bytes of a step's uses value
)

// workflowClass is the class of an agent that a workflow starts.
const workflowClass = "workflow"

// identityToken is the one write permission that writes nothing. It lets the job
// sign in to other services, and the file does not say what it may do there.
const identityToken = "id-token:write"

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
	// PermissionsGiven: the file says what the job's token may do. Without that the
	// repo's settings do.
	PermissionsGiven bool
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
	// YAML readers do not agree on these. GitHub's ends a line at the first three,
	// and this one does not, so a step could stand behind one.
	ok = !bytes.ContainsAny(bytes.TrimPrefix(data, []byte("\ufeff")), "\u0085\u2028\u2029\ufeff")
	if doc.Root == nil {
		return nil, ok // empty, or commented out
	}
	root, isMap := doc.Root.(map[string]any)
	if !isMap {
		return nil, false
	}
	jobs, isMap := root["jobs"].(map[string]any)
	if !isMap {
		return nil, false
	}
	events, eventsRead := workflowEvents(root["on"])
	allWrites, allGiven, permsRead := writePermissions(root["permissions"])
	if !eventsRead || !permsRead {
		return nil, false
	}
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
		writes, given := allWrites, allGiven
		if perms, set := job["permissions"]; set {
			if writes, given, permsRead = writePermissions(perms); !permsRead {
				ok = false
				continue
			}
		}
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
			if len(uses) > maxUsesLen {
				ok = false
				continue
			}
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
				Privileged: slices.ContainsFunc(writes, func(w string) bool { return w != identityToken }),
				// Copied, since a part of a string keeps all of the file in memory.
				Workflow: &Workflow{
					Job: strings.Clone(id), Agent: m.Agent.ID, Action: m.Action, Ref: strings.Clone(m.Ref), Events: events, Writes: writes, PermissionsGiven: given,
				},
			})
		}
	}
	return agents, ok
}

// workflowEvents lists the names of the events that start a workflow, from its
// on key: one name, a list of names, or a mapping by name. It returns false for
// more names than GitHub has.
func workflowEvents(on any) ([]string, bool) {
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
	if len(names) > maxWorkflowNames {
		return nil, false
	}
	names = slices.DeleteFunc(names, func(n string) bool { return !eventShape.MatchString(n) })
	for i, n := range names {
		names[i] = strings.Clone(n)
	}
	slices.Sort(names)
	return slices.Compact(names), true
}

// writePermissions lists the write permissions of a permissions key. given says that
// the key has an answer, which can be that there are none. ok is false for more names
// than GitHub has.
func writePermissions(perms any) (writes []string, given, ok bool) {
	switch v := perms.(type) {
	case string:
		if v == "write-all" {
			return []string{"write-all"}, true, true
		}
		return nil, v == "read-all", true
	case map[string]any:
		if len(v) > maxWorkflowNames {
			return nil, false, false
		}
		var out []string
		for _, name := range sortedNames(v) {
			if v[name] == "write" && permShape.MatchString(name) {
				out = append(out, name+":write")
			}
		}
		return out, true, true
	}
	return nil, false, true
}

func sortedNames(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
