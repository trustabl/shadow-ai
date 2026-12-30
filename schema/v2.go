package schema

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Version2 is the version of the observation schema that adds the kinds
// below, keys and attributes. A reader of version 2 reads version 1 too.
const Version2 = "2"

// The kinds a version 2 observation adds to agent and lead.
const (
	KindDevice    = "device"
	KindPrincipal = "principal"
	KindGrant     = "grant"
	KindControl   = "control"
	KindPart      = "part"
)

// The roles of an observation: what a connector says it is for.
const (
	RoleFound    = "found"
	RoleIdentity = "identity"
	RoleAccess   = "access"
	RoleRisk     = "risk"
	RoleControl  = "control"
)

var roles = []string{RoleFound, RoleIdentity, RoleAccess, RoleRisk, RoleControl}

// Attributes is what an observation of a kind other than agent and lead says,
// field by field from the allow list for its kind (attributeSchema). Values are
// strings, whole numbers, booleans, lists of strings and, for rules, an object
// of whole numbers.
type Attributes map[string]any

// observationFieldsV2 is every field a version 2 observation may hold, in the
// order the schema checks them.
var observationFieldsV2 = []string{"schema_version", "kind", "collector", "connector", "role", "source", "observed_at",
	"layer", "agent_type", "name", "fingerprint", "confidence", "evidence", "person", "keys", "attributes"}

// observationFieldsOf is the fields each kind takes.
var observationFieldsOf = map[string][]string{
	KindAgent: {"schema_version", "kind", "collector", "connector", "role", "source", "observed_at",
		"layer", "agent_type", "name", "fingerprint", "confidence", "evidence", "person", "keys"},
	KindLead: {"schema_version", "kind", "collector", "connector", "role", "source", "observed_at",
		"layer", "agent_type", "name", "fingerprint", "confidence", "evidence", "person", "keys"},
	KindDevice:    plainKindFields,
	KindPrincipal: plainKindFields,
	KindGrant:     plainKindFields,
	KindControl:   plainKindFields,
	KindPart:      plainKindFields,
}

var plainKindFields = []string{"schema_version", "kind", "collector", "connector", "role", "source", "observed_at",
	"confidence", "evidence", "keys", "attributes"}

// parseObservationV2 reads one observation of a version 2 report, returning the
// field at fault and why, or an empty reason. Its checks run in this order and
// the first problem refuses the observation: unknown field, schema_version,
// kind, a field the kind does not take, collector, connector, role, source,
// observed_at, the agent fields, confidence, evidence, person, keys, attributes.
func parseObservationV2(raw json.RawMessage, report *Report, now time.Time) (obs Observation, field string, reason string) {
	o, ok := decodeObject(raw)
	if !ok {
		return obs, "", ReasonObject
	}
	if name, found := unknownField(o, observationFieldsV2); found {
		return obs, name, ReasonNotInSchema
	}
	if obs.SchemaVersion, reason = o.readString("schema_version"); reason != "" {
		return obs, "schema_version", reason
	}
	if obs.SchemaVersion != report.SchemaVersion {
		return obs, "schema_version", ReasonVersion
	}
	if obs.Kind, reason = o.readString("kind"); reason != "" {
		return obs, "kind", reason
	}
	taken, known := observationFieldsOf[obs.Kind]
	if !known {
		return obs, "kind", ReasonUnknownValue
	}
	for _, name := range observationFieldsV2 {
		if _, present := o[name]; present && !slices.Contains(taken, name) {
			return obs, name, ReasonNotInSchema
		}
	}
	isAgent := obs.Kind == KindAgent || obs.Kind == KindLead
	if field, reason = readCollector(o, &obs, report); reason != "" {
		return obs, field, reason
	}
	if obs.Connector, reason = o.readString("connector"); reason != "" {
		return obs, "connector", reason
	}
	if reason = checkSlug(obs.Connector); reason != "" {
		return obs, "connector", reason
	}
	if obs.Role, reason = o.readString("role"); reason != "" {
		return obs, "role", reason
	}
	if !slices.Contains(roles, obs.Role) {
		return obs, "role", ReasonUnknownValue
	}
	if field, reason = readSource(o, &obs, report); reason != "" {
		return obs, field, reason
	}
	if field, reason = readObservedAt(o, &obs, now); reason != "" {
		return obs, field, reason
	}
	if isAgent {
		if field, reason = readAgentFields(o, &obs); reason != "" {
			return obs, field, reason
		}
	}
	if field, reason = readConfidence(o, &obs); reason != "" {
		return obs, field, reason
	}
	if obs.Evidence, field, reason = readEvidence(o, now, true); reason != "" {
		return obs, field, reason
	}
	if isAgent {
		if field, reason = readPersonV2(o, &obs); reason != "" {
			return obs, field, reason
		}
	}
	if rawKeys, present := o["keys"]; present {
		if obs.Keys, reason = readKeys(rawKeys); reason != "" {
			return obs, "keys", reason
		}
	}
	if !isAgent {
		rawAttributes, present := o["attributes"]
		if !present {
			return obs, "attributes", ReasonMissing
		}
		if obs.Attributes, field, reason = parseAttributes(obs.Kind, rawAttributes, now); reason != "" {
			return obs, field, reason
		}
	}
	return obs, "", ""
}

// readPersonV2 reads the person of a version 2 agent or lead. A lead needs one,
// as in version 1, unless it is a candidate repo lead (candidateRepoLead).
func readPersonV2(o object, obs *Observation) (string, string) {
	field, reason := readPerson(o, obs)
	if reason == ReasonLeadPerson && candidateRepoLead(o, obs) {
		return "", ""
	}
	return field, reason
}

// candidateRepoLead reports whether a lead may go without a person: it comes
// from a repo, and its keys name a candidate repo. Such a lead says a repo may
// hold an agent before anyone is known to own it. Keys that would be refused
// do not count.
func candidateRepoLead(o object, obs *Observation) bool {
	if obs.Kind != KindLead || !strings.HasPrefix(obs.Source, "repo:") {
		return false
	}
	raw, present := o["keys"]
	if !present {
		return false
	}
	keys, reason := readKeys(raw)
	if reason != "" {
		return false
	}
	for _, k := range keys {
		if form, _ := ParseKey(k); form == KeyRepoCandidate {
			return true
		}
	}
	return false
}

// readKeys reads an observation's keys: a list of at most maxKeys keys, none of
// them a sig, which only a report's agents hold. They are stored as a set in order.
func readKeys(raw json.RawMessage) ([]string, string) {
	list, ok := readStrings(raw)
	if !ok {
		return nil, ReasonList
	}
	if len(list) > maxKeys {
		return nil, ReasonTooMany
	}
	for _, k := range list {
		if form, ok := ParseKey(k); !ok || form == KeySig {
			return nil, ReasonKey
		}
	}
	return sortedSet(list), ""
}

// parseAttributes reads the attributes of an observation of kind, which has the
// fields of attributeSchema[kind] and nothing else.
func parseAttributes(kind string, raw json.RawMessage, now time.Time) (Attributes, string, string) {
	o, ok := decodeObject(raw)
	if !ok {
		return nil, "attributes", ReasonObject
	}
	fields := attributeSchema[kind]
	allowed := make([]string, 0, len(fields))
	for _, f := range fields {
		allowed = append(allowed, f.name)
	}
	if name, found := unknownField(o, allowed); found {
		if name == "" {
			return nil, "attributes", ReasonNotInSchema
		}
		return nil, "attributes." + name, ReasonNotInSchema
	}
	values, field, why := readFields(o, fields, "attributes.", now)
	if why != "" {
		return nil, field, why
	}
	if kind == KindPrincipal {
		_, hasAddress := values["address"]
		_, hasID := values["principal_id"]
		switch {
		case !hasAddress && !hasID:
			return nil, "attributes.address", ReasonMissing
		case hasAddress && hasID:
			return nil, "attributes.principal_id", ReasonShape
		}
	}
	if kind == KindPart {
		if field := misplacedPartField(values); field != "" {
			return nil, "attributes." + field, ReasonShape
		}
	}
	return Attributes(values), "", ""
}

// misplacedPartField is the first field, in table order, that a part holds and
// its part type or scope does not take, or "".
func misplacedPartField(v map[string]any) string {
	partType, _ := v["part_type"].(string)
	scope, _ := v["scope"].(string)
	managed := scope == "managed"
	for _, f := range attributeSchema[KindPart] {
		if _, present := v[f.name]; !present {
			continue
		}
		ok := true
		switch f.name {
		case "event", "handler", "matcher":
			ok = partType == "hook"
		case "rules", "default_mode":
			ok = partType == "settings"
		case "disable_all_hooks", "allow_managed_hooks_only":
			ok = partType == "settings" && managed
		case "managed_source":
			ok = managed && (partType == "settings" || partType == "hook")
		case "control":
			ok = managed && partType == "hook"
		}
		if !ok {
			return f.name
		}
	}
	return ""
}

// evidenceSchemaV2 holds the evidence kinds only version 2 knows. In a version 1
// observation they are not known values.
var evidenceSchemaV2 = map[string][]evidenceField{
	// A record a provider's API returned, by the endpoint that returned it and
	// the record's id, never its body.
	"api_record": {
		{name: "provider", required: true, check: stringField(checkSlug)},
		{name: "endpoint", required: true, check: stringField(checkEndpoint)},
		{name: "record_id", check: stringField(checkOpaque), highEntropy: true},
		{name: "sha256", check: stringField(checkSHA256), highEntropy: true},
	},
}

var endpointRunes = regexp.MustCompile(`^[A-Za-z0-9._~{}:@/-]+$`)

// checkEndpoint takes the path template of an API endpoint: it starts with a /,
// names no empty, . or .. segment, and holds no query or fragment.
func checkEndpoint(s string) string {
	if len(s) > 255 || !strings.HasPrefix(s, "/") || !endpointRunes.MatchString(s) {
		return ReasonShape
	}
	if s != "/" {
		for _, seg := range strings.Split(strings.TrimSuffix(s[1:], "/"), "/") {
			if seg == "" || seg == "." || seg == ".." {
				return ReasonShape
			}
		}
	}
	if looksSecret(s) {
		return ReasonCredential
	}
	return ""
}

// attributeSchema is the allow list for the attributes of each kind that has
// them. Adding a field here fails TestProjection_EveryFieldIsJustified until it
// says why a reviewer needs it.
var attributeSchema = map[string][]evidenceField{
	KindDevice: {
		{name: "device", required: true, check: stringField(checkDevice)},
		{name: "os", check: stringField(checkOneOf("darwin", "windows", "linux"))},
		{name: "os_version", check: stringField(checkVersion)},
		{name: "managed_by", check: stringField(checkSlug)},
		{name: "owner", check: stringField(checkAddress)},
		{name: "posture_failed", check: setField(64, checkSlug)},
	},
	KindPrincipal: {
		{name: "address", check: stringField(checkAddress)},
		{name: "principal_id", check: stringField(checkOpaque), highEntropy: true},
		{name: "principal_type", required: true, check: stringField(checkOneOf("person", "service_account", "application", "agent_identity"))},
		{name: "provider", required: true, check: stringField(checkSlug)},
		{name: "status", check: stringField(checkOneOf("active", "suspended", "deprovisioned"))},
	},
	KindGrant: {
		{name: "provider", required: true, check: stringField(checkSlug)},
		{name: "client_id", required: true, check: stringField(checkClientID), highEntropy: true},
		{name: "scopes", check: scopesField},
		{name: "person", check: stringField(checkAddress)},
		{name: "granted_at", check: timeField},
		{name: "admin_consent", check: boolField},
		{name: "app", check: stringField(checkShortLabel)},
	},
	KindControl: {
		{name: "mechanism", required: true, check: stringField(checkMechanism)},
		{name: "strength", required: true, check: intField(0, 4)},
		{name: "mode", required: true, check: stringField(checkOneOf("observe", "enforce"))},
		{name: "target", check: stringField(checkTargetKey)},
	},
	KindPart: {
		{name: "part_type", required: true, check: stringField(checkOneOf("skill", "subagent", "plugin", "hook", "settings", "instructions"))},
		{name: "client", required: true, check: stringField(checkSignatureID)},
		{name: "scope", required: true, check: stringField(checkOneOf("managed", "user", "project", "plugin", "skill"))},
		{name: "name", required: true, check: stringField(checkName)},
		{name: "managed_source", check: stringField(checkOneOf("mdm", "file", "user_policy"))},
		{name: "plugin", check: stringField(checkShortLabel)},
		{name: "marketplace", check: stringField(checkShortLabel)},
		{name: "marketplace_source", check: stringField(checkShortLabel)},
		{name: "model", check: stringField(checkShortLabel)},
		{name: "event", check: stringField(checkShortLabel)},
		{name: "version", check: stringField(checkVersion)},
		{name: "enabled", check: boolField},
		{name: "tools", check: setField(64, checkToolName)},
		{name: "handler", check: stringField(checkOneOf("command", "http", "mcp_tool", "prompt", "agent"))},
		{name: "matcher", check: stringField(checkMatcher)},
		{name: "program", check: stringField(checkSlug)},
		{name: "control", check: boolField},
		{name: "rules", check: rulesField},
		{name: "default_mode", check: stringField(checkSlug)},
		{name: "disable_all_hooks", check: boolField},
		{name: "allow_managed_hooks_only", check: boolField},
		{name: "flags", check: setField(4, checkOneOf("shell_any", "approvals_off", "sandbox_off", "auto_approve"))},
	},
}

// checkDevice takes a device name, as a source does.
func checkDevice(s string) string {
	if !deviceShape.MatchString(s) {
		return ReasonDevice
	}
	if looksSecret(s) {
		return ReasonCredential
	}
	return ""
}

// checkAddress takes an address, as a person is.
func checkAddress(s string) string {
	if len(s) > 320 || !addressShape.MatchString(s) || credentialMark(s) {
		return ReasonAddress
	}
	return ""
}

func checkMechanism(s string) string {
	return checkOneOf("agt", "hooks", "mcp-gateway", "openshell", "strands-box", "vendor-policy", "identity")(s)
}

// checkTargetKey takes a key an agent can be known by, other than a sig.
func checkTargetKey(s string) string {
	if form, ok := ParseKey(s); !ok || !IsAgentKeyForm(form) || form == KeySig {
		return ReasonKey
	}
	return ""
}

// checkSignatureID takes a signature's id, the shape of a process fingerprint's.
func checkSignatureID(s string) string {
	if !signatureShape.MatchString(s) {
		return ReasonShape
	}
	if looksSecret(s) {
		return ReasonCredential
	}
	return ""
}

func checkName(s string) string {
	return checkLabel(s, maxNameLen)
}

// checkToolName takes a tool's name. It never holds a call's arguments, which
// is where a command line would be, so no parenthesis.
func checkToolName(s string) string {
	if why := checkShortLabel(s); why != "" {
		return why
	}
	if strings.Contains(s, "(") {
		return ReasonShape
	}
	return ""
}

// checkMatcher takes the pattern a hook matches tool names with: 1 to 128
// printable ASCII characters, no <.
func checkMatcher(s string) string {
	if s == "" || len(s) > 128 {
		return ReasonShape
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] > 0x7e || s[i] == '<' {
			return ReasonShape
		}
	}
	if looksSecret(s) {
		return ReasonCredential
	}
	return ""
}

const maxRuleCount = 1_000_000

var ruleCounts = []string{"allow", "ask", "deny"}

// rulesField reads how many permission rules a settings file holds: an object
// of exactly allow, ask and deny, each a count, never the rules.
func rulesField(raw json.RawMessage, _ time.Time) (any, string) {
	o, ok := decodeObject(raw)
	if !ok {
		return nil, ReasonObject
	}
	if _, found := unknownField(o, ruleCounts); found {
		return nil, ReasonShape
	}
	out := map[string]any{}
	for _, name := range ruleCounts {
		value, present := o[name]
		if !present {
			return nil, ReasonShape
		}
		n, why := wholeNumber(value)
		if why != "" {
			return nil, why
		}
		if n < 0 || n > maxRuleCount {
			return nil, ReasonShape
		}
		out[name] = n
	}
	return out, ""
}
