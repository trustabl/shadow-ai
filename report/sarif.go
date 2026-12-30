package report

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"slices"
	"strings"

	"github.com/trustabl/shadow-ai/schema"
)

// RuleAgent is the SARIF rule id for an agent found in code.
const RuleAgent = "discover/agent"

// RuleSetup is the SARIF rule id for a repo setup that has findings.
const RuleSetup = "discover/setup"

type sarifLog struct {
	Schema  string     `json:"$schema"`
	Version string     `json:"version"`
	Runs    []sarifRun `json:"runs"`
}

type sarifRun struct {
	Tool       sarifTool      `json:"tool"`
	Results    []sarifResult  `json:"results"`
	Properties map[string]any `json:"properties,omitempty"`
}

type sarifTool struct {
	Driver sarifDriver `json:"driver"`
}

type sarifDriver struct {
	Name           string      `json:"name"`
	Version        string      `json:"version,omitempty"`
	InformationURI string      `json:"informationUri"`
	Rules          []sarifRule `json:"rules"`
}

type sarifText struct {
	Text string `json:"text"`
}

type sarifRule struct {
	ID                   string       `json:"id"`
	Name                 string       `json:"name"`
	ShortDescription     sarifText    `json:"shortDescription"`
	FullDescription      sarifText    `json:"fullDescription"`
	Help                 sarifText    `json:"help"`
	DefaultConfiguration sarifDefault `json:"defaultConfiguration"`
}

type sarifDefault struct {
	Level string `json:"level"`
}

type sarifResult struct {
	RuleID     string          `json:"ruleId"`
	RuleIndex  int             `json:"ruleIndex"`
	Level      string          `json:"level"`
	Message    sarifText       `json:"message"`
	Locations  []sarifLocation `json:"locations"`
	Properties map[string]any  `json:"properties,omitempty"`

	// sort keys, not written
	uri  string
	line int
	tie  string
}

type sarifLocation struct {
	PhysicalLocation sarifPhysical `json:"physicalLocation"`
}

type sarifPhysical struct {
	ArtifactLocation sarifArtifact `json:"artifactLocation"`
	Region           sarifRegion   `json:"region"`
}

type sarifArtifact struct {
	URI       string `json:"uri"`
	URIBaseID string `json:"uriBaseId"`
}

type sarifRegion struct {
	StartLine int `json:"startLine"`
	EndLine   int `json:"endLine"`
}

// codeSpot is a file and line inside a repo.
type codeSpot struct {
	repo string
	path string
	line int
}

// SARIF returns the report as a SARIF 2.1.0 log, ready to upload. Agents
// declared in code and repo setups with findings are results. Everything
// else is kept in the run properties. It holds no address, person, device
// name, key or fingerprint, because it is shown to every reader of the repo.
// An agent name appears only for an agent declared in code, where it comes
// from the repo itself; agents seen anywhere else are written without one.
func SARIF(r *schema.Report) ([]byte, error) {
	if r == nil {
		return nil, errors.New("report: no report to write")
	}
	s := Sorted(r)
	ids := contentIDs(s)
	byID := map[string]int{}
	for i, id := range ids {
		if id != "" {
			if _, ok := byID[id]; !ok {
				byID[id] = i
			}
		}
	}

	results := []sarifResult{}
	var agentProps, unlistedProps, setupProps []map[string]any

	for _, a := range s.Agents {
		var best *codeSpot
		for _, id := range a.Observations {
			i, ok := byID[id]
			if !ok || s.Observations[i].Kind != schema.KindAgent {
				continue
			}
			if spot, ok := codeLocation(s.Observations[i]); ok && (best == nil || spotLess(spot, *best)) {
				v := spot
				best = &v
			}
		}
		if best == nil {
			agentProps = append(agentProps, agentSummary(a))
			continue
		}
		props := map[string]any{"agent_id": a.ID, "repo": best.repo}
		if a.Score != nil {
			props["score"] = *a.Score
		}
		if a.Band != "" {
			props["band"] = a.Band
		}
		if a.ScorePartial {
			props["score_partial"] = true
		}
		if len(a.NotChecked) > 0 {
			props["not_checked"] = a.NotChecked
		}
		if a.Action != "" {
			props["action"] = a.Action
		}
		res := newResult(RuleAgent, 0, agentLevel(a.Band), agentMessage(a), *best, props)
		res.tie = a.ID
		results = append(results, res)
	}

	for _, i := range Unlisted(s) {
		o := s.Observations[i]
		spot, ok := codeLocation(o)
		if !ok {
			scheme, _, _ := strings.Cut(o.Source, ":")
			unlistedProps = append(unlistedProps, map[string]any{
				"agent_type": o.AgentType, "layer": o.Layer,
				"confidence": o.Confidence, "seen_on": scheme,
			})
			continue
		}
		msg := fmt.Sprintf("Possible agent %q (%s), low confidence: no key could name it.", o.Name, o.AgentType)
		res := newResult(RuleAgent, 0, "warning", msg, spot,
			map[string]any{"confidence": o.Confidence, "unlisted": true, "repo": spot.repo})
		res.tie = o.Name
		results = append(results, res)
	}

	for _, st := range s.Setups {
		f := st.Findings
		if f.Low+f.Medium+f.High+f.Critical <= 0 {
			continue
		}
		findings := map[string]any{"low": f.Low, "medium": f.Medium, "high": f.High, "critical": f.Critical}
		spot, ok := setupAnchor(s, st)
		if !ok {
			setupProps = append(setupProps, map[string]any{"repo": st.Repo, "client": st.Client, "findings": findings})
			continue
		}
		res := newResult(RuleSetup, 1, setupLevel(f), setupMessage(st), spot,
			map[string]any{"repo": st.Repo, "client": st.Client, "findings": findings})
		res.tie = st.Client
		results = append(results, res)
	}

	slices.SortStableFunc(results, func(a, b sarifResult) int {
		return cmp.Or(cmp.Compare(a.uri, b.uri), cmp.Compare(a.line, b.line),
			cmp.Compare(a.RuleID, b.RuleID), cmp.Compare(a.tie, b.tie))
	})

	sources := s.Sources
	if sources == nil {
		sources = []schema.SourceEntry{}
	}
	recs := s.Recommendations
	if recs == nil {
		recs = []schema.Recommendation{}
	}
	props := map[string]any{"sources": sources, "recommendations": recs}
	if s.NotCovered != nil {
		props["not_covered"] = *s.NotCovered
	}
	if s.Tool != nil && s.Tool.Signatures != "" {
		props["signatures"] = s.Tool.Signatures
	}
	if pseudonymized(s) {
		props["pseudonymized"] = true
	}
	if len(agentProps) > 0 {
		props["agents"] = agentProps
	}
	if len(unlistedProps) > 0 {
		props["unlisted"] = unlistedProps
	}
	if len(setupProps) > 0 {
		props["setups"] = setupProps
	}

	driver := sarifDriver{
		Name: "trustabl-discover", InformationURI: "https://github.com/trustabl/shadow-ai",
		Rules: sarifRules(),
	}
	if s.Tool != nil {
		driver.Version = s.Tool.Version
	}
	log := sarifLog{
		Schema: "https://json.schemastore.org/sarif-2.1.0.json", Version: "2.1.0",
		Runs: []sarifRun{{Tool: sarifTool{Driver: driver}, Results: results, Properties: props}},
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(log); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func sarifRules() []sarifRule {
	agentFull := `Trustabl Discover found an AI agent declared in this file. The level follows its risk band: High is an error, Medium a warning and Low a note. An agent whose score is partial shows "at least" its score.`
	setupFull := "The coding agent setup of this repo (its skills, subagents, hooks, plugins and settings) has findings. The level follows the worst one."
	return []sarifRule{
		{
			ID: RuleAgent, Name: "AgentInCode",
			ShortDescription:     sarifText{"An AI agent declared in code"},
			FullDescription:      sarifText{agentFull},
			Help:                 sarifText{agentFull + " Run trustabl-discover locally and open the report for its owner, what it touches and its risks."},
			DefaultConfiguration: sarifDefault{"warning"},
		},
		{
			ID: RuleSetup, Name: "AgentSetupFindings",
			ShortDescription:     sarifText{"A coding agent setup with findings"},
			FullDescription:      sarifText{setupFull},
			Help:                 sarifText{setupFull},
			DefaultConfiguration: sarifDefault{"warning"},
		},
	}
}

func newResult(rule string, index int, level, msg string, spot codeSpot, props map[string]any) sarifResult {
	uri := sarifURI(spot.path)
	return sarifResult{
		RuleID: rule, RuleIndex: index, Level: level, Message: sarifText{msg},
		Locations: []sarifLocation{{PhysicalLocation: sarifPhysical{
			ArtifactLocation: sarifArtifact{URI: uri, URIBaseID: "%SRCROOT%"},
			Region:           sarifRegion{StartLine: spot.line, EndLine: spot.line},
		}}},
		Properties: props, uri: uri, line: spot.line,
	}
}

// sarifURI turns a repo path into a relative URI. A first segment with a
// colon gets "./" so it is not read as a scheme.
func sarifURI(p string) string {
	u := (&url.URL{Path: p}).EscapedPath()
	first, _, _ := strings.Cut(u, "/")
	if strings.Contains(first, ":") {
		u = "./" + u
	}
	return u
}

func spotLess(a, b codeSpot) bool {
	return cmp.Or(cmp.Compare(a.path, b.path), cmp.Compare(a.line, b.line)) < 0
}

// codeLocation returns where a repo observation declares its subject: a
// repo source, a repo_file evidence, a safe relative path and a whole
// start_line of at least 1.
func codeLocation(o schema.Observation) (codeSpot, bool) {
	repo, ok := strings.CutPrefix(o.Source, "repo:")
	if !ok || repo == "" {
		return codeSpot{}, false
	}
	if k, _ := o.Evidence["kind"].(string); k != "repo_file" {
		return codeSpot{}, false
	}
	path, _ := o.Evidence["path"].(string)
	if !safePath(path) {
		return codeSpot{}, false
	}
	line, ok := wholeLine(o.Evidence["start_line"])
	if !ok || line < 1 {
		return codeSpot{}, false
	}
	return codeSpot{repo: repo, path: path, line: line}, true
}

func safePath(p string) bool {
	if p == "" || strings.HasPrefix(p, "/") || strings.Contains(p, "\\") {
		return false
	}
	return !slices.Contains(strings.Split(p, "/"), "..")
}

// wholeLine reads a line number from the types evidence can hold: an int
// built in memory, or a float64 or json.Number read back from JSON.
func wholeLine(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case int64:
		return int(n), n == int64(int(n))
	case float64:
		if n != math.Trunc(n) || math.Abs(n) > 1<<31 {
			return 0, false
		}
		return int(n), true
	case json.Number:
		i, err := n.Int64()
		if err != nil || i > 1<<31 || i < -(1<<31) {
			return 0, false
		}
		return int(i), true
	}
	return 0, false
}

// setupAnchor finds line 1 of one of the setup's own part files: the
// settings part if there is one, else the part with the smallest path.
func setupAnchor(r *schema.Report, st schema.Setup) (codeSpot, bool) {
	var best string
	bestSettings, found := false, false
	for _, o := range r.Observations {
		if o.Kind != schema.KindPart || o.Source != "repo:"+st.Repo {
			continue
		}
		if c, _ := o.Attributes["client"].(string); c != st.Client {
			continue
		}
		if k, _ := o.Evidence["kind"].(string); k != "repo_file" {
			continue
		}
		path, _ := o.Evidence["path"].(string)
		if !safePath(path) {
			continue
		}
		pt, _ := o.Attributes["part_type"].(string)
		settings := pt == "settings"
		switch {
		case !found, settings && !bestSettings, settings == bestSettings && path < best:
			best, bestSettings, found = path, settings, true
		}
	}
	return codeSpot{repo: st.Repo, path: best, line: 1}, found
}

func agentLevel(band string) string {
	switch band {
	case "high":
		return "error"
	case "low":
		return "note"
	}
	return "warning"
}

func setupLevel(f schema.Findings) string {
	switch {
	case f.Critical > 0 || f.High > 0:
		return "error"
	case f.Medium > 0:
		return "warning"
	}
	return "note"
}

func agentMessage(a schema.Agent) string {
	msg := fmt.Sprintf("Agent %q (%s) ", a.Name, a.AgentType)
	switch {
	case a.Score == nil:
		msg += "is not scored."
	default:
		band := ""
		if a.Band != "" {
			band = " (" + sarifBandWord(a.Band) + ")"
		}
		if a.ScorePartial {
			msg += fmt.Sprintf("scores at least %d%s.", *a.Score, band)
		} else {
			msg += fmt.Sprintf("scores %d%s.", *a.Score, band)
		}
	}
	if len(a.NotChecked) > 0 {
		msg += " Not checked: " + strings.Join(a.NotChecked, ", ") + "."
	}
	return msg
}

// sarifBandWord names a risk band. A band this build does not know is
// written as given.
func sarifBandWord(band string) string {
	switch band {
	case "high":
		return "High"
	case "medium":
		return "Medium"
	case "low":
		return "Low"
	}
	return band
}

func setupMessage(st schema.Setup) string {
	f := st.Findings
	var parts []string
	for _, c := range []struct {
		n    int
		name string
	}{{f.Critical, "critical"}, {f.High, "high"}, {f.Medium, "medium"}, {f.Low, "low"}} {
		if c.n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", c.n, c.name))
		}
	}
	return fmt.Sprintf("Agent setup for %s in %s has findings: %s.", st.Client, st.Repo, strings.Join(parts, ", "))
}

func agentSummary(a schema.Agent) map[string]any {
	m := map[string]any{
		"id": a.ID, "agent_type": a.AgentType, "layer": a.Layer,
		"score_partial": a.ScorePartial,
	}
	if a.Score != nil {
		m["score"] = *a.Score
	}
	if a.Band != "" {
		m["band"] = a.Band
	}
	if a.Action != "" {
		m["action"] = a.Action
	}
	return m
}
