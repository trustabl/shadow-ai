package schema

import (
	"encoding/json"
	"regexp"
	"slices"
	"time"
)

// The report blocks of schema version 2. A version 2 report may say which tool
// made it and which run it is part of, and may list what the run found: its
// sources, what to do first, the agents and the repos that hold agent setups.
// A report's tool and run are checked with its other fields and refuse the whole
// report. Each entry of a list is checked alone, after the observations, and
// refused alone with a Refusal that names the block and the entry's place in it.
// What changed since the last run is one more block (see changes.go).

// The names of the blocks, as a Refusal gives them.
const (
	BlockSources         = "sources"
	BlockRecommendations = "recommendations"
	BlockAgents          = "agents"
	BlockSetups          = "setups"
)

// reportFieldsV2 is every field a version 2 report may hold.
var reportFieldsV2 = append(slices.Clone(reportFields), "tool", "run", BlockSources, BlockRecommendations, BlockAgents, BlockSetups, BlockChanges)

// The most entries each block may hold, and the most items one list inside an
// entry may hold.
const (
	maxSources         = 256
	maxRecommendations = 4
	maxAgents          = 100_000
	maxSetups          = 100_000
	maxEntryItems      = 1000
	maxEntryTools      = 64
	maxEntryGaps       = 64
	maxCount           = 1_000_000_000
	maxRunParts        = 1000
)

var (
	agentIDShape = regexp.MustCompile(`^dsc_[0-9a-f]{16}$`)
	runIDShape   = regexp.MustCompile(`^[0-9a-f]{32}$`)
	dateShape    = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}$`)
)

// Tool is the tool that made a report.
type Tool struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	// Signatures is the date of the signature list the tool used, YYYY-MM-DD.
	Signatures string `json:"signatures,omitempty"`
}

// Run says which run of a tool a report belongs to. A run that does not fit in
// one report is sent as Parts reports, numbered from 1. Pseudonymized says that
// the report holds stand-ins in place of the names of people, accounts and
// machines. It is true or absent.
type Run struct {
	ID            string `json:"id"`
	Part          int    `json:"part"`
	Parts         int    `json:"parts"`
	Interactive   bool   `json:"interactive"`
	Pseudonymized bool   `json:"pseudonymized,omitempty"`
}

// SourceEntry says what one connector did in the run.
type SourceEntry struct {
	ID           string   `json:"id"`
	Roles        []string `json:"roles"`
	Status       string   `json:"status"`
	Tested       string   `json:"tested"`
	Observations int      `json:"observations"`
	Gaps         []string `json:"gaps,omitempty"`
	Problem      string   `json:"problem,omitempty"`
	LastOK       string   `json:"last_ok,omitempty"`
}

// Recommendation says how many agents a column of the result holds and which
// connectors would add more.
type Recommendation struct {
	Column     string   `json:"column"`
	Agents     int      `json:"agents"`
	Connectors []string `json:"connectors"`
}

// Agent is one agent the run found, with what is known about it. Its
// Observations are the ContentSHA256 of the observations it was built from.
// Its Devices are the machines it is on, each by one name, also when sources
// name a machine differently.
type Agent struct {
	ID           string   `json:"id"`
	Aliases      []string `json:"aliases,omitempty"`
	Name         string   `json:"name"`
	AgentType    string   `json:"agent_type"`
	Layer        int      `json:"layer"`
	Keys         []string `json:"keys"`
	PrimaryKey   string   `json:"primary_key"`
	Fingerprints []string `json:"fingerprints,omitempty"`
	Devices      []string `json:"devices,omitempty"`
	Owner        *Owner   `json:"owner,omitempty"`
	Unowned      bool     `json:"unowned,omitempty"`
	Touches      []Touch  `json:"touches,omitempty"`
	Risks        []Risk   `json:"risks,omitempty"`
	// Score is a pointer so a score of 0 is kept.
	Score          *int       `json:"score,omitempty"`
	Band           string     `json:"band,omitempty"`
	Factors        []Factor   `json:"factors,omitempty"`
	ScorePartial   bool       `json:"score_partial,omitempty"`
	NotChecked     []string   `json:"not_checked,omitempty"`
	Stage          string     `json:"stage,omitempty"`
	Control        *Control   `json:"control,omitempty"`
	Parts          []Part     `json:"parts,omitempty"`
	PartsRead      *bool      `json:"parts_read,omitempty"`
	Isolation      *Isolation `json:"isolation,omitempty"`
	Action         string     `json:"action,omitempty"`
	Confidence     int        `json:"confidence"`
	Sources        []string   `json:"sources"`
	ThirdPartyOnly bool       `json:"third_party_only,omitempty"`
	Observations   []string   `json:"observations"`
}

// Owner is who an agent belongs to and how the run knows it. Strength is weak
// exactly when Via is home_account or committer.
type Owner struct {
	Person   string `json:"person,omitempty"`
	Account  string `json:"account,omitempty"`
	Via      string `json:"via"`
	Strength string `json:"strength"`
}

// Touch is one thing an agent reaches.
type Touch struct {
	Kind  string `json:"kind"`
	Value string `json:"value"`
}

// Risk is one kind of risk signal on an agent, and how many sources gave it.
type Risk struct {
	Signal   string `json:"signal"`
	Severity string `json:"severity"`
	Sources  int    `json:"sources"`
}

// Factor is one part of an agent's score.
type Factor struct {
	Factor string `json:"factor"`
	Points int    `json:"points"`
}

// Control is the strongest control that governs an agent.
type Control struct {
	Mechanism string `json:"mechanism"`
	Strength  int    `json:"strength"`
}

// Part is one part of a coding agent's setup: a skill, subagent, plugin, hook,
// settings file or instruction file.
type Part struct {
	Type   string   `json:"type"`
	Name   string   `json:"name"`
	Scope  string   `json:"scope"`
	Plugin string   `json:"plugin,omitempty"`
	Tools  []string `json:"tools,omitempty"`
	Flags  []string `json:"flags,omitempty"`
}

// Isolation is how far an agent is walled off from the rest, from 1 to 5, and
// the repo that says so.
type Isolation struct {
	Level  int    `json:"level"`
	Source string `json:"source,omitempty"`
}

// Setup is the agent setup of one repo for one client.
type Setup struct {
	Repo     string   `json:"repo"`
	Client   string   `json:"client"`
	Parts    []Part   `json:"parts,omitempty"`
	Findings Findings `json:"findings"`
}

// Findings counts the findings in a setup by severity.
type Findings struct {
	Low      int `json:"low"`
	Medium   int `json:"medium"`
	High     int `json:"high"`
	Critical int `json:"critical"`
}

// fault is the first problem a reader found: the field and why.
type fault struct {
	field, reason string
}

// reader reads the fields of one object in the order the caller asks for them.
// The first fault is kept and every later read does nothing, so a caller lists
// its checks in order and looks once at the end.
type reader struct {
	o      object
	prefix string
	f      *fault
}

func newReader(o object, prefix string) reader {
	return reader{o: o, prefix: prefix, f: &fault{}}
}

func (r reader) failed() bool { return r.f.reason != "" }

func (r reader) fail(name, reason string) {
	if !r.failed() {
		*r.f = fault{field: r.prefix + name, reason: reason}
	}
}

// only refuses a field the object holds that allowed does not name.
func (r reader) only(allowed ...string) {
	if r.failed() {
		return
	}
	if name, found := unknownField(r.o, allowed); found {
		if name == "" {
			// The field's name could be the value: name the object instead.
			*r.f = fault{field: trimDot(r.prefix), reason: ReasonNotInSchema}
			return
		}
		r.fail(name, ReasonNotInSchema)
	}
}

func trimDot(s string) string {
	if len(s) > 0 && s[len(s)-1] == '.' {
		return s[:len(s)-1]
	}
	return s
}

// has reports whether the object holds the field.
func (r reader) has(name string) bool {
	_, present := r.o[name]
	return present
}

// str reads a string field that check takes. It returns "" when the field is
// absent and optional.
func (r reader) str(name string, required bool, check func(string) string) string {
	if r.failed() {
		return ""
	}
	if !r.has(name) {
		if required {
			r.fail(name, ReasonMissing)
		}
		return ""
	}
	value, reason := r.o.readString(name)
	if reason == "" {
		reason = check(value)
	}
	if reason != "" {
		r.fail(name, reason)
		return ""
	}
	return value
}

// num reads a whole number in lowest to highest.
func (r reader) num(name string, required bool, lowest, highest int, outside string) int {
	if r.failed() {
		return 0
	}
	if !r.has(name) {
		if required {
			r.fail(name, ReasonMissing)
		}
		return 0
	}
	n, reason := r.o.readInt(name)
	if reason == "" && (n < lowest || n > highest) {
		reason = outside
	}
	if reason != "" {
		r.fail(name, reason)
		return 0
	}
	return n
}

// flag reads a true or false field. only restricts the value it may have: nil
// takes both.
func (r reader) flag(name string, required bool, only *bool) (value bool, present bool) {
	if r.failed() {
		return false, false
	}
	if !r.has(name) {
		if required {
			r.fail(name, ReasonMissing)
		}
		return false, false
	}
	v, reason := boolField(r.o[name], time.Time{})
	if reason != "" || (only != nil && v.(bool) != *only) {
		if reason == "" {
			reason = ReasonShape
		}
		r.fail(name, reason)
		return false, false
	}
	return v.(bool), true
}

// set reads a list of strings that check takes, as a set in order. A required
// set may not be empty.
func (r reader) set(name string, required bool, most int, check func(string) string) []string {
	if r.failed() {
		return nil
	}
	if !r.has(name) {
		if required {
			r.fail(name, ReasonMissing)
		}
		return nil
	}
	list, ok := readStrings(r.o[name])
	switch {
	case !ok:
		r.fail(name, ReasonList)
		return nil
	case len(list) > most:
		r.fail(name, ReasonTooMany)
		return nil
	case required && len(list) == 0:
		r.fail(name, ReasonShape)
		return nil
	}
	for _, s := range list {
		if why := check(s); why != "" {
			r.fail(name, why)
			return nil
		}
	}
	return sortedSet(list)
}

// object reads a field that is an object, and returns a reader for it whose
// faults are named name.field. A reader that did not read one is already failed
// or reads nothing, and ok says which.
func (r reader) object(name string, required bool) (sub reader, ok bool) {
	if r.failed() {
		return reader{}, false
	}
	if !r.has(name) {
		if required {
			r.fail(name, ReasonMissing)
		}
		return reader{}, false
	}
	o, isObject := decodeObject(r.o[name])
	if !isObject {
		r.fail(name, ReasonObject)
		return reader{}, false
	}
	return reader{o: o, prefix: r.prefix + name + ".", f: r.f}, true
}

// list reads a field that is a list of objects, at most most long, and returns a
// reader for each. An item that is not an object is refused as the field.
func (r reader) list(name string, most int) []reader {
	if r.failed() || !r.has(name) {
		return nil
	}
	var items []json.RawMessage
	if err := json.Unmarshal(r.o[name], &items); err != nil || isNull(r.o[name]) {
		r.fail(name, ReasonList)
		return nil
	}
	if len(items) > most {
		r.fail(name, ReasonTooMany)
		return nil
	}
	out := make([]reader, 0, len(items))
	for _, item := range items {
		o, ok := decodeObject(item)
		if !ok {
			r.fail(name, ReasonObject)
			return nil
		}
		out = append(out, reader{o: o, prefix: r.prefix + name + ".", f: r.f})
	}
	return out
}

func oneOf(words ...string) func(string) string { return checkOneOf(words...) }

func checkFieldName(s string) string {
	if !fieldNameShape.MatchString(s) {
		return ReasonShape
	}
	if looksSecret(s) {
		return ReasonCredential
	}
	return ""
}

// ValidGap reports whether a report may hold s in not_covered. One gap of
// another form makes the whole report invalid.
func ValidGap(s string) bool { return checkGap(s) == "" }

func checkGap(s string) string {
	if !gapShape.MatchString(s) {
		return ReasonShape
	}
	if looksSecret(s) {
		return ReasonCredential
	}
	return ""
}

func checkAgentID(s string) string {
	if !agentIDShape.MatchString(s) {
		return ReasonShape
	}
	return ""
}

func checkFingerprint(s string) string {
	if _, ok := ParseFingerprint(s); !ok {
		return ReasonFingerprint
	}
	return ""
}

func checkAgentKey(s string) string {
	if form, ok := ParseKey(s); !ok || !IsAgentKeyForm(form) {
		return ReasonKey
	}
	return ""
}

func checkRoleWord(s string) string { return checkOneOf(roles...)(s) }

// checkDate takes a calendar date, YYYY-MM-DD.
func checkDate(s string) string {
	if !dateShape.MatchString(s) {
		return ReasonShape
	}
	if _, err := time.Parse("2006-01-02", s); err != nil {
		return ReasonShape
	}
	return ""
}

// timeIn is a check for a time that is not in the future, as of now.
func timeIn(now time.Time) func(string) string {
	return func(s string) string { return checkTime(s, now) }
}

// readTool reads a report's tool.
func readTool(r reader) *Tool {
	r.only("name", "version", "signatures")
	t := &Tool{
		Name:       r.str("name", true, checkSlug),
		Version:    r.str("version", true, checkVersion),
		Signatures: r.str("signatures", false, checkDate),
	}
	return t
}

// readRun reads a report's run.
func readRun(r reader) *Run {
	r.only("id", "part", "parts", "interactive", "pseudonymized")
	run := &Run{ID: r.str("id", true, func(s string) string {
		if !runIDShape.MatchString(s) {
			return ReasonShape
		}
		return ""
	})}
	// parts bounds part, so it is read once without a fault first.
	bound := maxRunParts
	if n, why := r.o.readInt("parts"); why == "" && n >= 1 && n <= maxRunParts {
		bound = n
	}
	run.Part = r.num("part", true, 1, bound, ReasonShape)
	run.Parts = r.num("parts", true, 1, maxRunParts, ReasonShape)
	run.Interactive, _ = r.flag("interactive", true, nil)
	run.Pseudonymized, _ = r.flag("pseudonymized", false, ptr(true))
	return run
}

// pendingBlocks holds the raw entries of the four lists, and the raw changes
// block, until the observations have been read.
type pendingBlocks struct {
	items   map[string][]json.RawMessage
	changes json.RawMessage
}

// readBlockHeads reads the parts of a version 2 report that refuse it whole: its
// tool, its run, and whether each block is a list of an allowed length.
func readBlockHeads(o object, report *Report, now time.Time) (pendingBlocks, string, string) {
	root := newReader(o, "")
	if sub, ok := root.object("tool", false); ok {
		report.Tool = readTool(sub)
	}
	if sub, ok := root.object("run", false); ok {
		report.Run = readRun(sub)
	}
	if root.failed() {
		return pendingBlocks{}, root.f.field, root.f.reason
	}
	pending := pendingBlocks{items: map[string][]json.RawMessage{}, changes: o[BlockChanges]}
	limits := []struct {
		name string
		most int
	}{{BlockSources, maxSources}, {BlockRecommendations, maxRecommendations}, {BlockAgents, maxAgents}, {BlockSetups, maxSetups}}
	for _, l := range limits {
		raw, present := o[l.name]
		if !present {
			continue
		}
		var items []json.RawMessage
		if err := json.Unmarshal(raw, &items); err != nil || isNull(raw) {
			return pendingBlocks{}, l.name, ReasonList
		}
		if len(items) > l.most {
			return pendingBlocks{}, l.name, ReasonTooMany
		}
		pending.items[l.name] = items
	}
	return pending, "", ""
}

// parse reads each entry of each block alone, keeps the ones that pass in report
// and returns a Refusal for each that does not.
func (p pendingBlocks) parse(report *Report, now time.Time) []Refusal {
	var refused []Refusal
	each := func(block string, read func(r reader)) {
		for i, raw := range p.items[block] {
			o, ok := decodeObject(raw)
			if !ok {
				refused = append(refused, Refusal{Index: i, Block: block, Reason: ReasonObject})
				continue
			}
			r := newReader(o, "")
			read(r)
			if r.failed() {
				refused = append(refused, Refusal{Index: i, Block: block, Field: r.f.field, Reason: r.f.reason})
			}
		}
	}
	each(BlockSources, func(r reader) {
		if e := readSourceEntry(r, now); !r.failed() {
			report.Sources = append(report.Sources, e)
		}
	})
	each(BlockRecommendations, func(r reader) {
		if e := readRecommendation(r); !r.failed() {
			report.Recommendations = append(report.Recommendations, e)
		}
	})
	each(BlockAgents, func(r reader) {
		if e := readAgent(r); !r.failed() {
			report.Agents = append(report.Agents, e)
		}
	})
	each(BlockSetups, func(r reader) {
		if e := readSetup(r); !r.failed() {
			report.Setups = append(report.Setups, e)
		}
	})
	if p.changes != nil {
		c, refusal := readChangesBlock(p.changes, now)
		if refusal != nil {
			return append(refused, *refusal)
		}
		report.Changes = c
	}
	return refused
}

func readSourceEntry(r reader, now time.Time) SourceEntry {
	r.only("id", "roles", "status", "tested", "observations", "gaps", "problem", "last_ok")
	return SourceEntry{
		ID:           r.str("id", true, checkSlug),
		Roles:        r.set("roles", true, len(roles), checkRoleWord),
		Status:       r.str("status", true, oneOf("used", "partial", "failed", "not_connected", "skipped")),
		Tested:       r.str("tested", true, oneOf("live", "untested")),
		Observations: r.num("observations", true, 0, maxCount, ReasonShape),
		Gaps:         r.set("gaps", false, maxEntryGaps, checkGap),
		Problem: r.str("problem", false, oneOf("credential_refused", "unreachable", "rate_limited", "provider_error",
			"timeout", "missing_permission", "not_licensed")),
		LastOK: r.str("last_ok", false, timeIn(now)),
	}
}

func readRecommendation(r reader) Recommendation {
	r.only("column", "agents", "connectors")
	return Recommendation{
		Column:     r.str("column", true, oneOf("found", "owner", "touches", "risks")),
		Agents:     r.num("agents", true, 0, maxCount, ReasonShape),
		Connectors: r.set("connectors", true, 64, checkSlug),
	}
}

// bands and stages are the words of an agent's score band and control stage.
var (
	bands  = []string{"low", "medium", "high"}
	stages = []string{"unconstrained", "observed", "constrained", "isolated"}
)

// touchKinds are the sorts of thing an agent reaches.
var touchKinds = []string{"mcp_server", "oauth_scope", "credential", "host", "cloud_resource", "tool"}

// checkTouchValue is the check of a touch of one kind. A tool is named as a
// platform record's evidence names it, so its name may hold spaces.
func checkTouchValue(kind string) func(string) string {
	switch kind {
	case "oauth_scope":
		return checkScope
	case "host":
		return checkHost
	case "tool":
		return checkShortLabel
	}
	return checkToken
}

func readAgent(r reader) Agent {
	r.only("id", "aliases", "name", "agent_type", "layer", "keys", "primary_key", "fingerprints", "devices", "owner", "unowned",
		"touches", "risks", "score", "band", "factors", "score_partial", "not_checked", "stage", "control", "parts", "parts_read",
		"isolation", "action", "confidence", "sources", "third_party_only", "observations")
	var a Agent
	a.ID = r.str("id", true, checkAgentID)
	a.Aliases = r.set("aliases", false, maxEntryItems, checkAgentID)
	a.Name = r.str("name", true, checkName)
	a.AgentType = r.str("agent_type", true, checkOneOf(agentTypes...))
	a.Layer = r.num("layer", true, 1, 4, ReasonLayer)
	a.Keys = r.set("keys", true, maxEntryItems, checkAgentKey)
	a.PrimaryKey = r.str("primary_key", true, func(string) string { return "" })
	if !r.failed() {
		if want, ok := PrimaryKey(a.Keys); !ok || want != a.PrimaryKey {
			r.fail("primary_key", ReasonShape)
		}
	}
	a.Fingerprints = r.set("fingerprints", false, maxEntryItems, checkFingerprint)
	a.Devices = r.set("devices", false, maxEntryItems, checkDevice)

	if sub, ok := r.object("owner", false); ok {
		a.Owner = readOwner(sub)
	}
	if v, present := r.flag("unowned", false, ptr(true)); present {
		a.Unowned = v
		if a.Owner != nil {
			r.fail("unowned", ReasonShape)
		}
	}
	for _, t := range r.list("touches", maxEntryItems) {
		t.only("kind", "value")
		kind := t.str("kind", true, oneOf(touchKinds...))
		a.Touches = append(a.Touches, Touch{Kind: kind, Value: t.str("value", true, checkTouchValue(kind))})
	}
	for _, x := range r.list("risks", maxEntryItems) {
		x.only("signal", "severity", "sources")
		a.Risks = append(a.Risks, Risk{
			Signal: x.str("signal", true, oneOf("credential_leaked", "credential_reused", "credential_breached", "finding",
				"device_posture", "departed_owner", "cve")),
			Severity: x.str("severity", true, oneOf("low", "medium", "high", "critical")),
			Sources:  x.num("sources", true, 1, maxEntryItems, ReasonShape),
		})
	}
	if r.has("score") {
		score := r.num("score", true, 0, 100, ReasonShape)
		a.Score = &score
	}
	a.Band = r.str("band", false, oneOf(bands...))
	for _, x := range r.list("factors", maxEntryItems) {
		x.only("factor", "points")
		a.Factors = append(a.Factors, Factor{
			Factor: x.str("factor", true, checkFieldName),
			Points: x.num("points", true, -100, 100, ReasonShape),
		})
	}
	a.ScorePartial, _ = r.flag("score_partial", false, ptr(true))
	a.NotChecked = r.set("not_checked", false, maxEntryItems, checkFieldName)
	a.Stage = r.str("stage", false, oneOf(stages...))
	if sub, ok := r.object("control", false); ok {
		sub.only("mechanism", "strength")
		a.Control = &Control{
			Mechanism: sub.str("mechanism", true, checkMechanism),
			Strength:  sub.num("strength", true, 0, 4, ReasonShape),
		}
	}
	a.Parts = readParts(r)
	if read, present := r.flag("parts_read", false, ptr(false)); present {
		a.PartsRead = &read
		if r.has("parts") {
			r.fail("parts_read", ReasonShape)
		}
	}
	if !r.failed() && a.AgentType != "coding_agent" {
		switch {
		case r.has("parts"):
			r.fail("parts", ReasonShape)
		case r.has("parts_read"):
			r.fail("parts_read", ReasonShape)
		}
	}
	if sub, ok := r.object("isolation", false); ok {
		sub.only("level", "source")
		a.Isolation = &Isolation{
			Level:  sub.num("level", true, 1, 5, ReasonShape),
			Source: sub.str("source", false, checkRepoName),
		}
	}
	a.Action = r.str("action", false, oneOf("move_to_constrain", "propose_isolation", "manage_in_trustabl"))
	a.Confidence = r.num("confidence", true, 0, 100, ReasonConfidence)
	a.Sources = r.set("sources", true, maxEntryItems, checkSlug)
	a.ThirdPartyOnly, _ = r.flag("third_party_only", false, ptr(true))
	a.Observations = r.set("observations", true, maxEntryItems, checkSHA256)
	return a
}

func ptr[T any](v T) *T { return &v }

func readOwner(r reader) *Owner {
	r.only("person", "account", "via", "strength")
	o := &Owner{}
	o.Via = r.str("via", true, oneOf("device_owner", "oauth_consent", "delegated_grant", "key_creator", "resource_tag",
		"cloudtrail_creator", "registry", "codeowners", "home_account", "committer"))
	weak := o.Via == "home_account" || o.Via == "committer"
	o.Strength = r.str("strength", true, func(s string) string {
		if why := checkOneOf("strong", "weak")(s); why != "" {
			return why
		}
		if (s == "weak") != weak {
			return ReasonShape
		}
		return ""
	})
	switch {
	case r.failed():
	case !r.has("person") && !r.has("account"):
		r.fail("person", ReasonMissing)
	case r.has("person") && r.has("account"):
		r.fail("account", ReasonShape)
	}
	o.Person = r.str("person", false, checkAddress)
	o.Account = r.str("account", false, func(s string) string {
		if o.Via != "home_account" {
			return ReasonShape
		}
		return checkShortLabel(s)
	})
	return o
}

// readParts reads the parts list of an agent or a setup.
func readParts(r reader) []Part {
	var parts []Part
	for _, x := range r.list("parts", maxEntryItems) {
		x.only("type", "name", "scope", "plugin", "tools", "flags")
		parts = append(parts, Part{
			Type:   x.str("type", true, oneOf("skill", "subagent", "plugin", "hook", "settings", "instructions")),
			Name:   x.str("name", true, checkName),
			Scope:  x.str("scope", true, oneOf("managed", "user", "project", "plugin", "skill")),
			Plugin: x.str("plugin", false, checkShortLabel),
			Tools:  x.set("tools", false, maxEntryTools, checkToolName),
			Flags:  x.set("flags", false, 4, oneOf("shell_any", "approvals_off", "sandbox_off", "auto_approve")),
		})
	}
	return parts
}

func readSetup(r reader) Setup {
	r.only("repo", "client", "parts", "findings")
	s := Setup{
		Repo:   r.str("repo", true, checkRepoName),
		Client: r.str("client", true, checkSignatureID),
	}
	s.Parts = readParts(r)
	if sub, ok := r.object("findings", true); ok {
		sub.only("low", "medium", "high", "critical")
		s.Findings = Findings{
			Low:      sub.num("low", true, 0, maxCount, ReasonShape),
			Medium:   sub.num("medium", true, 0, maxCount, ReasonShape),
			High:     sub.num("high", true, 0, maxCount, ReasonShape),
			Critical: sub.num("critical", true, 0, maxCount, ReasonShape),
		}
	}
	return s
}
