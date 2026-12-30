package run

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"time"

	"github.com/trustabl/shadow-ai/code"
	"github.com/trustabl/shadow-ai/schema"
	"github.com/trustabl/shadow-ai/signatures"
)

// GateAgent is one agent scored for the pull request gate.
type GateAgent struct {
	Agent   schema.Agent // the report's agent scored with risk.AssessForGate
	Anchors []string     // sorted anchors of its members from the local code scan
}

// ObservationAnchor is what ties an observation of the local code scan to the
// same thing in another commit: an agent's fingerprint, or a part's repo,
// client, type, scope and name. Nothing else has an anchor.
func ObservationAnchor(o schema.Observation) (string, bool) {
	if o.Connector != code.ConnectorID {
		return "", false
	}
	switch o.Kind {
	case schema.KindAgent:
		if o.Fingerprint == "" {
			return "", false
		}
		return o.Fingerprint, true
	case schema.KindPart:
		var parts [4]string
		for i, k := range []string{"client", "part_type", "scope", "name"} {
			s, ok := o.Attributes[k].(string)
			if !ok {
				return "", false
			}
			parts[i] = s
		}
		return "part:" + o.Source + ":" + parts[0] + ":" + parts[1] + ":" + parts[2] + ":" + parts[3], true
	}
	return "", false
}

// agentShape is what makes an agent in code count as changed. It holds no path
// or line, so an agent that only moved down a file is the same agent, and no
// version of a workflow's action, so updating the action is not a change.
type agentShape struct {
	Tools       []string        `json:"tools,omitempty"`
	HostedTools []string        `json:"hosted_tools,omitempty"`
	MCPServers  []string        `json:"mcp_servers,omitempty"`
	Findings    schema.Findings `json:"findings"`
	Rules       []string        `json:"rules,omitempty"`
	Privileged  bool            `json:"privileged"`
	Opaque      bool            `json:"opaque"`
	AllRead     bool            `json:"all_read"`
	Events      []string        `json:"events,omitempty"`
	Writes      []string        `json:"writes,omitempty"`
	Enforced    []string        `json:"enforced,omitempty"`
	Observed    []string        `json:"observed,omitempty"`
}

func shapeOfAgent(a code.Agent) string {
	s := agentShape{
		Tools: sortedSet(a.Tools), HostedTools: sortedSet(a.HostedTools), MCPServers: sortedSet(a.MCPServers),
		Findings: a.Findings, Rules: sortedSet(a.Rules), Privileged: a.Privileged, Opaque: a.Opaque, AllRead: a.AllRead,
	}
	if w := a.Workflow; w != nil {
		s.Events, s.Writes = w.Events, w.Writes
	}
	for _, c := range a.Controls {
		if c.Enforced {
			s.Enforced = append(s.Enforced, c.Mechanism)
		} else {
			s.Observed = append(s.Observed, c.Mechanism)
		}
	}
	b, _ := json.Marshal(s)
	return string(b)
}

// Shapes gives each anchored observation its shape. inCode holds the agents of
// the scan by fingerprint. A part's shape is its attributes. The keys of a JSON
// map are written in order, so equal things have equal shapes.
func Shapes(observations []schema.Observation, inCode map[string]code.Agent) map[string]string {
	out := map[string]string{}
	for _, o := range observations {
		anchor, ok := ObservationAnchor(o)
		if !ok {
			continue
		}
		switch o.Kind {
		case schema.KindAgent:
			out[anchor] = shapeOfAgent(inCode[o.Fingerprint])
		default:
			b, _ := json.Marshal(o.Attributes)
			out[anchor] = string(b)
		}
	}
	return out
}

// Changed lists the anchors of head that are new or whose shape differs from
// base. An anchor only base holds was removed and is never listed.
func Changed(head, base map[string]string) map[string]bool {
	out := map[string]bool{}
	for anchor, shape := range head {
		if old, ok := base[anchor]; !ok || old != shape {
			out[anchor] = true
		}
	}
	return out
}

// localAgents is the agents of a code scan by fingerprint.
func localAgents(res *code.Result) map[string]code.Agent {
	out := map[string]code.Agent{}
	for _, rr := range res.Repos {
		for _, a := range rr.Agents {
			out["repo:"+rr.Name+":"+a.Path+"#"+a.ID] = a
		}
	}
	return out
}

// BaseRepo is one local repo and the commit to read its base from.
// HeadAnalyzer is the Analyzer status of the repo's head scan: the base is
// incomplete only when the Analyzer ran on head and not on the base.
type BaseRepo struct {
	Path, Name, Commit string
	HeadAnalyzer       string
}

// BaseOptions is what BaseShapes reads.
type BaseOptions struct {
	Repos                         []BaseRepo
	Bundle                        *signatures.Bundle
	NoAnalyze                     bool
	AnalyzerPath                  string
	Now                           time.Time
	Collector, ToolVersion, RunID string

	maxFiles int // test hook: a smaller file cap for the base tree; 0 is the default
}

// BaseShapes reads and scans each repo's base the way the run scans head, from
// a private temporary folder that is removed before it returns, and gives the
// shapes of what the scan found. incomplete names the repos whose base could
// not be scanned in full.
func BaseShapes(ctx context.Context, o BaseOptions) (shapes map[string]string, incomplete []string, err error) {
	if o.Bundle == nil {
		return nil, nil, errors.New("the base scan needs a signatures bundle")
	}
	shapes = map[string]string{}
	for _, repo := range o.Repos {
		res, rep, err := scanBase(ctx, o, repo)
		if errors.Is(err, errTreeTooLarge) {
			// Too big to read in full: every agent of this repo counts.
			incomplete = append(incomplete, repo.Name)
			continue
		}
		if err != nil {
			return nil, nil, err
		}
		for anchor, shape := range Shapes(rep.Observations, localAgents(res)) {
			shapes[anchor] = shape
		}
		if repo.HeadAnalyzer == code.AnalyzerOK && len(res.Repos) == 1 {
			switch res.Repos[0].Analyzer {
			case code.AnalyzerSkipped, code.AnalyzerUnavailable, code.AnalyzerFailed:
				incomplete = append(incomplete, repo.Name)
			}
		}
	}
	return shapes, incomplete, nil
}

// scanBase reads one repo's base into a private folder, scans it and removes
// the folder, also when a step fails.
func scanBase(ctx context.Context, o BaseOptions, repo BaseRepo) (*code.Result, *schema.Report, error) {
	dir, err := os.MkdirTemp("", "discover-base-")
	if err != nil {
		return nil, nil, errors.New("a folder for the base could not be made")
	}
	defer os.RemoveAll(dir)
	var rerr error
	if o.maxFiles > 0 {
		lim := code.DefaultLimits()
		rerr = readTree(ctx, repo.Path, repo.Commit, dir, o.maxFiles, lim.MaxFileBytes, lim.MaxTotalBytes)
	} else {
		rerr = ReadTree(ctx, repo.Path, repo.Commit, dir)
	}
	if err := rerr; err != nil {
		return nil, nil, fmt.Errorf("the base of %s: %w", repo.Path, err)
	}
	res, err := code.Scan(ctx, code.Options{
		Repos: []code.RepoInput{{Path: dir, Name: repo.Name}}, Bundle: o.Bundle,
		NoAnalyze: o.NoAnalyze, AnalyzerPath: o.AnalyzerPath, Now: o.Now,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("the base of %s could not be scanned: %w", repo.Path, err)
	}
	rep, err := code.BuildReport(res, code.ReportMeta{
		Collector: o.Collector, ToolVersion: o.ToolVersion, Signatures: o.Bundle.Version,
		RunID: o.RunID, Now: o.Now,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("the base of %s could not be reported: %w", repo.Path, err)
	}
	return res, rep, nil
}

// anchorsOf is the sorted anchors of a record's members that the local code
// scan made.
func anchorsOf(members []int, observations []schema.Observation, from []Source) []string {
	var out []string
	for _, m := range members {
		if from[m].ID != code.ConnectorID {
			continue
		}
		if a, ok := ObservationAnchor(observations[m]); ok {
			out = append(out, a)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}
