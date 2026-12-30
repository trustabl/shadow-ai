package schema

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
)

// Version1 is the version of the observation schema this package reads.
const Version1 = "1"

// The kinds of observation. A lead is a sighting tied to a person that is not
// an agent record: a desktop client for a personal agent, until an identity or
// SaaS signal shows that agent reaching company tools (a lead is
// not an agent record). A lead is stored and makes no agent. In version 2 a
// lead may also name a repo that may hold an agent, with no person yet.
const (
	KindAgent = "agent"
	KindLead  = "lead"
)

// agentTypes name the kinds of agent, which is what decides how an agent can
// move, plus MCP servers.
var agentTypes = []string{"code_agent", "coding_agent", "workload", "builder_agent", "personal_agent", "mcp_server"}

// The limits on one report.
const (
	// MaxObservations is the most observations one report may carry. A
	// collector with more sends more reports.
	MaxObservations = 1000
	// maxExpectedMachines and maxNotCovered bound the lists a report may carry.
	maxExpectedMachines = 10000
	maxNotCovered       = 64
	maxScopes           = 256
	// clockSkew is how far ahead of this clock a time may be.
	clockSkew = 5 * time.Minute
	// DefaultIntervalSeconds is how often a collector is expected to report
	// until it says otherwise: the default re-scan is daily.
	DefaultIntervalSeconds = 86400
	minIntervalSeconds     = 60
	maxIntervalSeconds     = 30 * 86400
	// maxLagSeconds bounds how far behind its source a report may say it is.
	maxLagSeconds = 7 * 86400

	maxNameLen = 200
	maxPathLen = 512
	// maxFingerprintLen is in bytes: the fingerprint sits in a unique index.
	maxFingerprintLen = 1024
)

// earliest is before any agent this schema could list. A time before it is a
// zero value or a broken clock, and would move an agent's first sighting for good.
var earliest = time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)

// WholeReport is the Index of a Refusal that refuses a whole report.
const WholeReport = -1

// Why something is refused. A reason names no value it read, because a refusal
// is sent back to the collector and kept on the coverage record, and the value
// may be the very thing that should not be repeated. The golden set pins these.
const (
	ReasonJSON          = "is not a JSON object"
	ReasonMissing       = "is missing"
	ReasonNotInSchema   = "is not in the schema"
	ReasonString        = "must be a string"
	ReasonWholeNumber   = "must be a whole number"
	ReasonObject        = "must be an object"
	ReasonList          = "must be a list"
	ReasonVersion       = "is not a schema version this Console reads"
	ReasonUnknownValue  = "is not a known value"
	ReasonNotTheReports = "differs from the report's"
	ReasonLayer         = "must be 1, 2, 3 or 4"
	ReasonConfidence    = "must be from 0 to 100"
	ReasonTime          = "must be a UTC time to the second, such as 2026-11-09T02:14:00Z"
	ReasonFuture        = "is in the future"
	ReasonTooOld        = "is before 2020"
	ReasonShape         = "is not in the form the schema allows"
	ReasonTooLong       = "is too long"
	ReasonTooMany       = "holds more than one report may"
	ReasonAddress       = "must be a lowercase address"
	ReasonLeadPerson    = "is required on a lead"
	ReasonSource        = "must be scheme:value"
	ReasonDevice        = "must be a lowercase device name"
	ReasonFingerprint   = "is not a fingerprint in a form the schema allows"
	ReasonPath          = "must be an absolute path with forward slashes, or start with ~/, and must not climb with .."
	ReasonRepoPath      = "must be relative to the repo, with forward slashes, and must not climb with .."
	ReasonHomePath      = "names a home directory: write it from ~/"
	ReasonCredential    = "looks like a credential"
	ReasonInterval      = "must be from 60 seconds to 30 days"
	ReasonLag           = "must be from 0 seconds to 7 days"
)

// Refusal says why an observation, or a whole report, was refused: which
// field, and why. Index is the observation's place in the report as sent, or
// WholeReport. For an entry of one of a version 2 report's blocks (BlockAgents
// and the others), Block names the block and Index is the entry's place in it.
type Refusal struct {
	Index  int    `json:"index"`
	Block  string `json:"block,omitempty"`
	Field  string `json:"field"`
	Reason string `json:"reason"`
}

// Text is the refusal in a line, for the coverage record.
func (r Refusal) Text() string {
	if r.Field == "" {
		return r.Reason
	}
	return r.Field + " " + r.Reason
}

// Evidence is what makes a reviewer believe an observation: one object of a
// kind evidenceSchema lists, holding only the fields that kind allows. Values
// are strings, whole numbers and lists of strings.
type Evidence map[string]any

// Observation is one thing a collector saw (schema version 1 or 2). It stands alone:
// everything needed to read it is on it, so a list of them can leave the receiver
// as they are.
type Observation struct {
	SchemaVersion string `json:"schema_version"`
	// Kind is KindAgent or KindLead.
	Kind      string `json:"kind"`
	Collector string `json:"collector"`
	// Source is where it was seen, as scheme:value: device:lp-0142,
	// repo:github.com/acme/agents, idp:okta, cluster:prod-1. A device source
	// is what coverage counts as a machine.
	Source string `json:"source"`
	// ObservedAt is a UTC time to the second, as 2026-11-09T02:14:00Z.
	ObservedAt string `json:"observed_at"`
	// Layer is the discovery layer: 1 in code, 2 with no repo, 3 on a
	// builder platform, 4 vendor-hosted personal.
	Layer     int    `json:"layer,omitempty"`
	AgentType string `json:"agent_type,omitempty"`
	Name      string `json:"name,omitempty"`
	// Fingerprint is the dedupe key: see ParseFingerprint for its forms.
	Fingerprint string `json:"fingerprint,omitempty"`
	// Confidence is how sure the collector is, from 0 to 100, as a whole number:
	// a float is one more thing two stacks can write differently.
	Confidence int      `json:"confidence"`
	Evidence   Evidence `json:"evidence"`
	// Person is the address of the person it is tied to, if any. Required on a
	// lead, except a version 2 lead for a candidate repo.
	Person string `json:"person,omitempty"`
	// Connector, Role, Keys and Attributes are schema version 2's. Connector is
	// the connector that produced the observation and Role what it is for: one
	// of the Role values. Keys are the observation's keys, a set (see ParseKey).
	// Attributes are what a device, principal, grant, control or part observation
	// says, from the allow list for its kind.
	Connector  string     `json:"connector,omitempty"`
	Role       string     `json:"role,omitempty"`
	Keys       []string   `json:"keys,omitempty"`
	Attributes Attributes `json:"attributes,omitempty"`
}

// Report is one request on the collector route: what one collector has to say
// at one time. It is more than a list of observations because of what coverage
// needs to be honest: a machine with nothing on it has still reported, and a
// machine that has never reported can only be listed if something said it exists.
type Report struct {
	SchemaVersion string `json:"schema_version"`
	Collector     string `json:"collector"`
	// ReportedAt is when the collector ran. It is the coverage record's last
	// report time, so a report held in a queue for three days does not make a
	// machine read as reporting today.
	ReportedAt string `json:"reported_at"`
	// Machine is the machine this report speaks for, when it speaks for one. It
	// counts as reported even with no observations.
	Machine string `json:"machine,omitempty"`
	// IntervalSeconds is how often this collector should report. A collector
	// silent for twice that reads as not reporting. Absent keeps what it was.
	IntervalSeconds int `json:"interval_seconds,omitempty"`
	// LagSeconds is how far behind its source this report can be: a change made
	// in the last LagSeconds may not be in it. Microsoft's agent inventory, for
	// one, shows a change up to 20 minutes late. 0 says the source is read live,
	// and absent keeps what it was.
	LagSeconds *int `json:"lag_seconds,omitempty"`
	// ExpectedMachines adds machines this collector should hear from, for
	// instance from the customer's MDM. One that never reports is listed as not
	// reporting. A set, in order. It only adds, so coverage never reads better
	// because a list came back short.
	ExpectedMachines []string `json:"expected_machines,omitempty"`
	// NotCovered names what this collector knows it cannot see, for instance
	// ["azure-devops","gitlab"]. A set, in order. Absent keeps what it was, and
	// an empty list clears it.
	NotCovered   *[]string     `json:"not_covered,omitempty"`
	Observations []Observation `json:"observations"`
	// Tool, Run and the fields below are schema version 2's: which tool made the
	// report, which run and which part of it this is, the blocks that say what the
	// run found (see blocks.go), and what changed since the last run, nil when the
	// tool does not compare runs (see changes.go).
	Tool            *Tool            `json:"tool,omitempty"`
	Run             *Run             `json:"run,omitempty"`
	Sources         []SourceEntry    `json:"sources,omitempty"`
	Recommendations []Recommendation `json:"recommendations,omitempty"`
	Agents          []Agent          `json:"agents,omitempty"`
	Setups          []Setup          `json:"setups,omitempty"`
	Changes         *Changes         `json:"changes,omitempty"`
}

// Canonical is the observation in canonical form: RFC 8785 for the values the
// schema allows, which are strings, whole numbers and lists. These are the bytes
// a collector in another language compares against the golden set.
func (o Observation) Canonical() ([]byte, error) {
	return canonicalJSON(o)
}

// Canonical is the report in canonical form.
func (r Report) Canonical() ([]byte, error) {
	return canonicalJSON(r)
}

// ContentSHA256 is the observation's identity: the hash of its canonical form
// without its time. The same thing seen again later is the same observation
// seen again, so a daily scan of a machine that has not changed adds no rows, and
// the row keeps the first and last time instead. Anything else that differs, a
// new version in the evidence for one, is a new observation.
func (o Observation) ContentSHA256() string {
	doc, err := canonicalJSON(o)
	if err != nil {
		// Nothing a parsed observation holds can fail to encode.
		panic("schema: encoding an observation: " + err.Error())
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(doc, &fields); err != nil {
		panic("schema: reading an observation back: " + err.Error())
	}
	delete(fields, "observed_at")
	doc, err = canonicalJSON(fields)
	if err != nil {
		panic("schema: encoding an observation: " + err.Error())
	}
	sum := sha256.Sum256(doc)
	return hex.EncodeToString(sum[:])
}

// canonicalJSON encodes v with its object keys sorted, no white space and
// nothing escaped that RFC 8785 leaves alone. Whole numbers stay as written. Go's
// encoder and RFC 8785 agree on everything the schema lets through: the keys are
// ASCII, and the text fields refuse the control and line-separator characters
// the two escape differently.
func canonicalJSON(v any) ([]byte, error) {
	first, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(first))
	dec.UseNumber()
	var generic any
	if err := dec.Decode(&generic); err != nil {
		return nil, err
	}
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(generic); err != nil {
		return nil, err
	}
	return bytes.TrimRight(out.Bytes(), "\n"), nil
}

// MaxScopes is the most scopes one grant's evidence may name.
const MaxScopes = maxScopes

// ValidScopes is the scopes of list the schema takes as a grant's, as a set in
// order and at most MaxScopes of them, and how many it left out. A collector sends
// these rather than lose the whole observation over one scope it cannot hold.
func ValidScopes(list []string) ([]string, int) {
	var out []string
	dropped := 0
	for _, s := range sortedSet(list) {
		if s == "" {
			continue
		}
		raw, err := json.Marshal([]string{s})
		if err != nil {
			dropped++
			continue
		}
		if _, why := scopesField(raw, time.Time{}); why != "" || len(out) == MaxScopes {
			dropped++
			continue
		}
		out = append(out, s)
	}
	return out, dropped
}

// ValidAddress reports whether s is an address the schema takes as a person: a
// lowercase address with nothing in it that marks a credential. A built-in
// collector checks a person with it before it sends one.
func ValidAddress(s string) bool {
	return len(s) <= 320 && addressShape.MatchString(s) && !credentialMark(s)
}

// MachineOf is the machine a source names, or "" for a source that is not a
// device.
func MachineOf(source string) string {
	if name, ok := strings.CutPrefix(source, "device:"); ok {
		return name
	}
	return ""
}

var (
	collectorShape = regexp.MustCompile(`^[a-z][a-z0-9-]{0,62}$`)
	gapShape       = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
	deviceShape    = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,252}$`)
	sourceShape    = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}:[A-Za-z0-9._/@:+-]{1,255}$`)
	addressShape   = regexp.MustCompile(`^[a-z0-9][a-z0-9._%+'-]*@[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$`)
	fieldNameShape = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)
	timeShape      = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z$`)
)

// object is a JSON object not yet read, field by field.
type object map[string]json.RawMessage

// decodeObject reads raw as one JSON object, and nothing after it.
func decodeObject(raw []byte) (object, bool) {
	var o object
	if err := json.Unmarshal(raw, &o); err != nil || o == nil {
		return nil, false
	}
	return o, true
}

// unknownField returns the first field o holds that allowed does not, in sorted
// order, and whether there is one. A name is given back only when it could be a
// field's name, so a field named for what it hides repeats nothing.
func unknownField(o object, allowed []string) (string, bool) {
	var unknown []string
	for name := range o {
		if !slices.Contains(allowed, name) {
			unknown = append(unknown, name)
		}
	}
	if len(unknown) == 0 {
		return "", false
	}
	sort.Strings(unknown)
	if fieldNameShape.MatchString(unknown[0]) && !looksSecret(unknown[0]) {
		return unknown[0], true
	}
	return "", true
}

// readString reads a string field. reason is "" when it is there and a string.
func (o object) readString(name string) (value string, reason string) {
	raw, ok := o[name]
	if !ok {
		return "", ReasonMissing
	}
	if err := json.Unmarshal(raw, &value); err != nil || isNull(raw) {
		return "", ReasonString
	}
	return value, ""
}

// readInt reads a whole number. A fraction, an exponent or a quoted number is
// refused.
func (o object) readInt(name string) (value int, reason string) {
	raw, ok := o[name]
	if !ok {
		return 0, ReasonMissing
	}
	return wholeNumber(raw)
}

func wholeNumber(raw json.RawMessage) (int, string) {
	if !wholeNumberShape.Match(raw) {
		return 0, ReasonWholeNumber
	}
	var value int
	if err := json.Unmarshal(raw, &value); err != nil {
		return 0, ReasonWholeNumber
	}
	return value, ""
}

var wholeNumberShape = regexp.MustCompile(`^-?[0-9]{1,15}$`)

func isNull(raw json.RawMessage) bool {
	return string(bytes.TrimSpace(raw)) == "null"
}

// readStrings reads a list of strings.
func readStrings(raw json.RawMessage) ([]string, bool) {
	var list []string
	if err := json.Unmarshal(raw, &list); err != nil || isNull(raw) {
		return nil, false
	}
	return list, true
}

// checkTime says what is wrong with a time, or "". A time is UTC, to the second, so
// one moment has one spelling, and a time in the evidence, which is part of what
// makes an observation the same one, cannot make the same fact look like two.
func checkTime(value string, now time.Time) string {
	t, ok := parseTime(value)
	if !ok {
		return ReasonTime
	}
	if t.After(now.Add(clockSkew)) {
		return ReasonFuture
	}
	if t.Before(earliest) {
		return ReasonTooOld
	}
	return ""
}

func parseTime(value string) (time.Time, bool) {
	if !timeShape.MatchString(value) {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return time.Time{}, false
	}
	return t, true
}

// Millis is a time the schema accepted, in epoch milliseconds.
func Millis(value string) int64 {
	t, ok := parseTime(value)
	if !ok {
		return 0
	}
	return t.UnixMilli()
}

var reportFields = []string{"schema_version", "collector", "reported_at", "machine", "interval_seconds", "lag_seconds", "expected_machines", "not_covered", "observations"}

// ParseReport reads the bytes of a report of either version. It looks at
// schema_version only to pick a path: the string "2" takes the version 2 path,
// and anything else takes ParseReportV1's, so a report in any other version is
// refused by its version.
func ParseReport(raw []byte, now time.Time) (*Report, []Refusal) {
	if o, ok := decodeObject(raw); ok {
		if v, reason := o.readString("schema_version"); reason == "" && v == Version2 {
			return readReport(raw, now, Version2, parseObservationV2)
		}
	}
	return ParseReportV1(raw, now)
}

// ParseReportV1 reads the bytes of a report as a reader that knows version 1
// only does: a version 2 report is refused whole. It returns the report holding
// the observations that passed, and a Refusal for each that did not. A problem
// with the report itself refuses all of it: the report is nil and there is one
// Refusal, with Index WholeReport. Observations are checked one at a time and
// each is refused for the first thing wrong with it, in the schema's order.
func ParseReportV1(raw []byte, now time.Time) (*Report, []Refusal) {
	return readReport(raw, now, Version1, parseObservation)
}

// readReport is the report's own checks, shared by both versions, with the
// version it reads and the observation parser of that version.
func readReport(raw []byte, now time.Time, version string, observation func(json.RawMessage, *Report, time.Time) (Observation, string, string)) (*Report, []Refusal) {
	whole := func(field, reason string) (*Report, []Refusal) {
		return nil, []Refusal{{Index: WholeReport, Field: field, Reason: reason}}
	}
	o, ok := decodeObject(raw)
	if !ok {
		return whole("", ReasonJSON)
	}
	fields := reportFields
	if version == Version2 {
		fields = reportFieldsV2
	}
	if name, found := unknownField(o, fields); found {
		return whole(name, ReasonNotInSchema)
	}

	report := &Report{}
	var reason string
	if report.SchemaVersion, reason = o.readString("schema_version"); reason != "" {
		return whole("schema_version", reason)
	}
	if report.SchemaVersion != version {
		return whole("schema_version", ReasonVersion)
	}
	if report.Collector, reason = o.readString("collector"); reason != "" {
		return whole("collector", reason)
	}
	if !collectorShape.MatchString(report.Collector) || looksSecret(report.Collector) {
		return whole("collector", ReasonShape)
	}
	if report.ReportedAt, reason = o.readString("reported_at"); reason != "" {
		return whole("reported_at", reason)
	}
	if reason = checkTime(report.ReportedAt, now); reason != "" {
		return whole("reported_at", reason)
	}
	if _, present := o["machine"]; present {
		if report.Machine, reason = o.readString("machine"); reason != "" {
			return whole("machine", reason)
		}
		if !validDevice(report.Machine) {
			return whole("machine", ReasonDevice)
		}
	}
	if _, present := o["interval_seconds"]; present {
		if report.IntervalSeconds, reason = o.readInt("interval_seconds"); reason != "" {
			return whole("interval_seconds", reason)
		}
		if report.IntervalSeconds < minIntervalSeconds || report.IntervalSeconds > maxIntervalSeconds {
			return whole("interval_seconds", ReasonInterval)
		}
	}
	if _, present := o["lag_seconds"]; present {
		lag, reason := o.readInt("lag_seconds")
		if reason != "" {
			return whole("lag_seconds", reason)
		}
		if lag < 0 || lag > maxLagSeconds {
			return whole("lag_seconds", ReasonLag)
		}
		report.LagSeconds = &lag
	}
	if raw, present := o["expected_machines"]; present {
		list, isList := readStrings(raw)
		if !isList {
			return whole("expected_machines", ReasonList)
		}
		if len(list) > maxExpectedMachines {
			return whole("expected_machines", ReasonTooMany)
		}
		for _, m := range list {
			if !validDevice(m) {
				return whole("expected_machines", ReasonDevice)
			}
		}
		report.ExpectedMachines = sortedSet(list)
	}
	if raw, present := o["not_covered"]; present {
		list, isList := readStrings(raw)
		if !isList {
			return whole("not_covered", ReasonList)
		}
		if len(list) > maxNotCovered {
			return whole("not_covered", ReasonTooMany)
		}
		for _, gap := range list {
			if !gapShape.MatchString(gap) || looksSecret(gap) {
				return whole("not_covered", ReasonShape)
			}
		}
		gaps := sortedSet(list)
		report.NotCovered = &gaps
	}
	var blocks pendingBlocks
	if version == Version2 {
		var field, why string
		if blocks, field, why = readBlockHeads(o, report, now); why != "" {
			return whole(field, why)
		}
	}
	rawList, present := o["observations"]
	if !present {
		return whole("observations", ReasonMissing)
	}
	var items []json.RawMessage
	if err := json.Unmarshal(rawList, &items); err != nil || isNull(rawList) {
		return whole("observations", ReasonList)
	}
	if len(items) > MaxObservations {
		return whole("observations", ReasonTooMany)
	}

	report.Observations = []Observation{}
	var refused []Refusal
	for i, item := range items {
		obs, field, why := observation(item, report, now)
		if why != "" {
			refused = append(refused, Refusal{Index: i, Field: field, Reason: why})
			continue
		}
		report.Observations = append(report.Observations, obs)
	}
	if version == Version2 {
		refused = append(refused, blocks.parse(report, now)...)
	}
	return report, refused
}

// sortedSet is list in order with its repeats gone.
func sortedSet(list []string) []string {
	out := slices.Clone(list)
	slices.Sort(out)
	return slices.Compact(out)
}

func validDevice(name string) bool {
	return deviceShape.MatchString(name) && !looksSecret(name)
}

// ValidPerson reports whether the schema takes s as an observation's person, so a
// connector can leave out an address it would refuse rather than lose the agent.
func ValidPerson(s string) bool {
	return len(s) <= 320 && addressShape.MatchString(s) && !credentialMark(s)
}

// ValidAgentType reports whether the schema knows s as a kind of agent, so a
// bundle can be checked against the same list the observations are.
func ValidAgentType(s string) bool {
	return slices.Contains(agentTypes, s)
}

// ValidCollector reports whether the schema takes s as a report's collector,
// so a command can refuse a collector name before it runs.
func ValidCollector(s string) bool {
	return collectorShape.MatchString(s) && !looksSecret(s)
}

var observationFields = []string{"schema_version", "kind", "collector", "source", "observed_at", "layer", "agent_type", "name", "fingerprint", "confidence", "evidence", "person"}

// parseObservation reads one observation of report, returning the field at
// fault and why, or an empty reason.
func parseObservation(raw json.RawMessage, report *Report, now time.Time) (obs Observation, field string, reason string) {
	o, ok := decodeObject(raw)
	if !ok {
		return obs, "", ReasonObject
	}
	if name, found := unknownField(o, observationFields); found {
		return obs, name, ReasonNotInSchema
	}
	if obs.SchemaVersion, reason = o.readString("schema_version"); reason != "" {
		return obs, "schema_version", reason
	}
	if obs.SchemaVersion != Version1 {
		return obs, "schema_version", ReasonVersion
	}
	if obs.Kind, reason = o.readString("kind"); reason != "" {
		return obs, "kind", reason
	}
	if obs.Kind != KindAgent && obs.Kind != KindLead {
		return obs, "kind", ReasonUnknownValue
	}
	if field, reason = readCollector(o, &obs, report); reason != "" {
		return obs, field, reason
	}
	if field, reason = readSource(o, &obs, report); reason != "" {
		return obs, field, reason
	}
	if field, reason = readObservedAt(o, &obs, now); reason != "" {
		return obs, field, reason
	}
	if field, reason = readAgentFields(o, &obs); reason != "" {
		return obs, field, reason
	}
	if field, reason = readConfidence(o, &obs); reason != "" {
		return obs, field, reason
	}
	if obs.Evidence, field, reason = readEvidence(o, now, false); reason != "" {
		return obs, field, reason
	}
	if field, reason = readPerson(o, &obs); reason != "" {
		return obs, field, reason
	}
	return obs, "", ""
}

// The readers below are the checks of one observation field or group, in the
// form both versions use. Each returns the field at fault and why, or "".

func readCollector(o object, obs *Observation, report *Report) (string, string) {
	var reason string
	if obs.Collector, reason = o.readString("collector"); reason != "" {
		return "collector", reason
	}
	if obs.Collector != report.Collector {
		return "collector", ReasonNotTheReports
	}
	return "", ""
}

func readSource(o object, obs *Observation, report *Report) (string, string) {
	var reason string
	if obs.Source, reason = o.readString("source"); reason != "" {
		return "source", reason
	}
	if reason = checkSource(obs.Source, report.Machine); reason != "" {
		return "source", reason
	}
	return "", ""
}

func readObservedAt(o object, obs *Observation, now time.Time) (string, string) {
	var reason string
	if obs.ObservedAt, reason = o.readString("observed_at"); reason != "" {
		return "observed_at", reason
	}
	if reason = checkTime(obs.ObservedAt, now); reason != "" {
		return "observed_at", reason
	}
	return "", ""
}

// readAgentFields reads layer, agent_type, name and fingerprint.
func readAgentFields(o object, obs *Observation) (string, string) {
	var reason string
	if obs.Layer, reason = o.readInt("layer"); reason != "" {
		return "layer", reason
	}
	if obs.Layer < 1 || obs.Layer > 4 {
		return "layer", ReasonLayer
	}
	if obs.AgentType, reason = o.readString("agent_type"); reason != "" {
		return "agent_type", reason
	}
	if !slices.Contains(agentTypes, obs.AgentType) {
		return "agent_type", ReasonUnknownValue
	}
	if obs.Name, reason = o.readString("name"); reason != "" {
		return "name", reason
	}
	if reason = checkLabel(obs.Name, maxNameLen); reason != "" {
		return "name", reason
	}
	if obs.Fingerprint, reason = o.readString("fingerprint"); reason != "" {
		return "fingerprint", reason
	}
	if _, ok := ParseFingerprint(obs.Fingerprint); !ok {
		return "fingerprint", ReasonFingerprint
	}
	return "", ""
}

func readConfidence(o object, obs *Observation) (string, string) {
	var reason string
	if obs.Confidence, reason = o.readInt("confidence"); reason != "" {
		return "confidence", reason
	}
	if obs.Confidence < 0 || obs.Confidence > 100 {
		return "confidence", ReasonConfidence
	}
	return "", ""
}

func readEvidence(o object, now time.Time, v2 bool) (Evidence, string, string) {
	rawEvidence, present := o["evidence"]
	if !present {
		return nil, "evidence", ReasonMissing
	}
	return parseEvidenceIn(rawEvidence, now, v2)
}

// readPerson reads the person, and holds a lead to having one.
func readPerson(o object, obs *Observation) (string, string) {
	var reason string
	if _, present := o["person"]; present {
		if obs.Person, reason = o.readString("person"); reason != "" {
			return "person", reason
		}
		if len(obs.Person) > 320 || !addressShape.MatchString(obs.Person) || credentialMark(obs.Person) {
			return "person", ReasonAddress
		}
	}
	if obs.Kind == KindLead && obs.Person == "" {
		return "person", ReasonLeadPerson
	}
	return "", ""
}

// checkSource says what is wrong with a source. A report that speaks for one
// machine carries only that machine's device sightings, or coverage would credit
// a machine that never reported.
func checkSource(source, machine string) string {
	if !sourceShape.MatchString(source) {
		if strings.HasPrefix(source, "device:") {
			return ReasonDevice
		}
		return ReasonSource
	}
	if looksSecret(source) {
		return ReasonCredential
	}
	if device := MachineOf(source); device != "" {
		if !deviceShape.MatchString(device) {
			return ReasonDevice
		}
		if machine != "" && device != machine {
			return ReasonNotTheReports
		}
	}
	return ""
}
