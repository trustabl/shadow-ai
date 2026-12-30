package pseudonym

import (
	"regexp"
	"slices"
	"strings"

	"github.com/trustabl/shadow-ai/schema"
)

// stays are the fields that keep their value: words from a list that the schema or
// this tool fixes, times and what identifies the run. Every field that is not here
// and has no rule of its own is searched for names, so a new one is too.
var stays = readWords(strings.ToLower(`
	Report.SchemaVersion Report.ReportedAt
	Tool.Name Tool.Version Tool.Signatures Run.ID
	SourceEntry.ID SourceEntry.Roles SourceEntry.Status SourceEntry.Tested SourceEntry.Problem SourceEntry.LastOK
	Recommendation.Column Recommendation.Connectors
	Observation.SchemaVersion Observation.Kind Observation.ObservedAt Observation.AgentType Observation.Connector Observation.Role
	Agent.AgentType Agent.Band Agent.NotChecked Agent.Stage Agent.Action Agent.Sources
	Owner.Via Owner.Strength Touch.Kind Risk.Signal Risk.Severity Factor.Factor Control.Mechanism
	Part.Type Part.Scope Part.Flags Setup.Client
	evidence.kind evidence.repo_file.sdk evidence.repo_file.language evidence.repo_file.commit
	evidence.oauth_grant.provider evidence.oauth_grant.granted_at evidence.log_event.provider evidence.log_event.at
	evidence.platform_record.platform evidence.agent_card.auth evidence.agent_card.signature
	evidence.api_record.provider
	attributes.device.os attributes.device.managed_by
	attributes.principal.principal_type attributes.principal.provider attributes.principal.status
	attributes.grant.provider attributes.grant.granted_at
	attributes.control.mechanism attributes.control.mode
	attributes.part.part_type attributes.part.client attributes.part.scope attributes.part.managed_source
	attributes.part.handler attributes.part.flags`))

// namedByPeople are the fields that hold a name somebody at the company chose.
var namedByPeople = map[string]bool{"Observation.Name": true, "Agent.Name": true, "Part.Name": true, "attributes.part.name": true}

// field is the value of one field of the report with stand-ins in it.
func (p *pass) field(name, s string) string {
	if s == "" {
		return s
	}
	switch {
	case strings.HasPrefix(name, "evidence.") && name != "evidence.kind":
		name = "evidence." + p.evidence() + strings.TrimPrefix(name, "evidence")
	case strings.HasPrefix(name, "attributes."):
		name = "attributes." + p.obs.Kind + strings.TrimPrefix(name, "attributes")
	}
	if stays[strings.ToLower(name)] {
		return s
	}
	k := p.r.key
	if name == "Observation.Name" {
		switch {
		case p.obs.Kind == schema.KindDevice:
			return k.machine(s)
		case p.obs.Kind == schema.KindPrincipal && p.obs.Attributes["principal_type"] == "person":
			return p.r.person(s)
		}
	}
	switch name {
	case "Report.Machine", "Report.ExpectedMachines", "Agent.Devices", "attributes.device.device":
		return k.machine(s)
	case "Observation.Person", "Owner.Person", "attributes.device.owner", "attributes.principal.address", "attributes.grant.person":
		return p.r.person(s)
	case "Owner.Account":
		return p.r.person(bareAccount(s))
	case "Report.Collector", "Observation.Collector":
		return p.fit(name, p.r.sweep(s, reading{}))
	case "Observation.Source":
		return p.source(s)
	case "Observation.Keys", "Agent.Keys", "Agent.PrimaryKey", "attributes.control.target":
		return p.agentKey(s)
	case "Observation.Fingerprint", "Agent.Fingerprints":
		return p.fingerprint(s)
	case "Agent.ID", "Agent.Aliases":
		if now, ok := p.r.made[s]; ok {
			return now
		}
		return k.agentID(s)
	case "Agent.Observations":
		if now, ok := p.observations[s]; ok {
			return now
		}
		return k.digest(s)
	case "Setup.Repo", "Isolation.Source", "evidence.workload.source":
		return p.r.repo(s)
	case "Report.NotCovered", "SourceEntry.Gaps":
		return p.gap(s)
	case "evidence.repo_file.path":
		return p.repoPath(s)
	case "evidence.platform_record.agent_id":
		platform, _ := p.obs.Evidence["platform"].(string)
		return p.fit(name, p.vendorID(platform, s))
	case "evidence.workload.workload":
		return p.fit(name, p.r.sweep(p.hashes(s, false), reading{}))
	case "attributes.principal.principal_id":
		return p.fit(name, p.principalID(s))
	case "evidence.api_record.record_id":
		return p.fit(name, p.recordID(s))
	case "evidence.log_event.event_id":
		return k.id(s)
	case "evidence.api_record.sha256", "evidence.file.sha256":
		return k.digest(s)
	}
	d, now := reading{own: p.own}, s
	if namedByPeople[name] {
		d = p.nameReading(s, p.about)
	}
	if name == "Observation.Name" || name == "Agent.Name" {
		now = p.hashes(s, p.traced) // its id is there when its name does not fit
	}
	now = p.r.sweep(now, d)
	if now == s {
		return s
	}
	return p.fit(name, now)
}

// nameReading is how to read the name of what a is about. A name that is a
// product's, whole, is the product's.
func (p *pass) nameReading(name string, a about) reading {
	return reading{own: a.own, named: a.named && !p.r.productNames[squeeze(name)]}
}

// fit is now, or a stand-in for the whole value when the schema does not take it
// any more. A name in it can make a value too long.
func (p *pass) fit(name, now string) string {
	if p.takes(name, now) {
		return now
	}
	whole := p.r.key.whole(now)
	for _, start := range []string{"", "~/", "/"} { // some fields take a path alone
		if p.takes(name, start+whole) {
			return start + whole
		}
	}
	return whole
}

// takes reports whether a field of the report takes a value.
func (p *pass) takes(name, s string) bool {
	if field, ok := strings.CutPrefix(name, "evidence."+p.evidence()+"."); ok {
		if schema.KeepEvidenceValue(p.evidence(), field, s) {
			return true
		}
		kept, _ := schema.KeepEvidenceValues(p.evidence(), field, []string{s})
		return len(kept) == 1
	}
	if field, ok := strings.CutPrefix(name, "attributes."+p.obs.Kind+"."); ok {
		return schema.KeepAttributeValue(p.obs.Kind, field, s) || schema.KeepAttributeValue(p.obs.Kind, field, []string{s})
	}
	switch name {
	case "Observation.Name", "Agent.Name", "Part.Name":
		return schema.NameOr("", s) != ""
	case "Part.Plugin":
		return schema.KeepAttributeValue(schema.KindPart, "plugin", s)
	case "Part.Tools":
		return schema.KeepAttributeValue(schema.KindPart, "tools", []string{s})
	case "Touch.Value":
		return true // what it is a touch of decides, and agent checks it
	case "Report.Collector", "Observation.Collector":
		return schema.ValidCollector(s)
	}
	return len(s) <= 64
}

// evidence is the kind of evidence of the observation being written.
func (p *pass) evidence() string {
	kind, _ := p.obs.Evidence["kind"].(string)
	return kind
}

// person stands for a person as the report writes one.
func (r *Replacer) person(s string) string {
	if wholeAddress.MatchString(s) {
		return r.key.address(s)
	}
	return r.key.name(s)
}

// source is where something was seen, with the machine or the repo in it
// replaced.
func (p *pass) source(s string) string {
	scheme, value, ok := strings.Cut(s, ":")
	if !ok {
		return p.r.sweep(s, reading{})
	}
	switch scheme {
	case "device":
		value = p.r.key.machine(value)
	case "repo":
		value = p.r.repo(value)
	case "service":
		value = p.r.sweep(p.hashes(value, true), reading{})
	default:
		value = p.r.sweep(value, reading{})
	}
	if len(value) > 255 {
		value = p.r.key.whole(value)
	}
	return scheme + ":" + value
}

// gap is the code of something that was not read. After a dot it can hold a name
// that somebody chose: wsl.dana-dev is a Linux system on dana's machine.
func (p *pass) gap(s string) string {
	now := p.r.sweep(s, reading{})
	if schema.ValidGap(now) {
		return now
	}
	whole := p.r.key.whole(s)
	if head, _, ok := strings.Cut(now, "."); ok && schema.ValidGap(head+"."+whole) {
		return head + "." + whole
	}
	return whole
}

// repo is a repo's name, host/owner/name.
func (r *Replacer) repo(s string) string {
	now := r.sweep(s, reading{})
	if _, ok := schema.ParseKey("repo:" + now); ok {
		return now
	}
	whole := r.key.whole(s)
	return Domain + "/" + whole + "/" + whole
}

// repoPath is the path of a file in a repo.
func (p *pass) repoPath(s string) string {
	now := p.r.sweep(s, reading{})
	if schema.KeepEvidenceValue("repo_file", "path", now) {
		return now
	}
	return p.r.key.whole(s)
}

// agentKey is a key with stand-ins in it. It has the same form as before.
func (p *pass) agentKey(s string) string {
	form, ok := schema.ParseKey(s)
	if !ok {
		return p.r.sweep(s, reading{})
	}
	k := p.r.key
	prefix, value, _ := strings.Cut(s, ":")
	provider, id, _ := strings.Cut(value, ":")
	var now, whole string
	switch form {
	case schema.KeyEmail:
		return prefix + ":" + k.address(value)
	case schema.KeyDisplayName, schema.KeyDeviceSerial, schema.KeyDeviceUUID:
		return prefix + ":" + k.digest(s)
	case schema.KeyDeviceName:
		return prefix + ":" + k.machine(value)
	case schema.KeyDeviceMDM, schema.KeyCred, schema.KeyGrant:
		return prefix + ":" + provider + ":" + k.id(id)
	case schema.KeyImage, schema.KeyEntraApp:
		return s
	case schema.KeyEntraObject:
		if now, ok := p.r.idStandIn(value); ok {
			return prefix + ":" + now
		}
		return s
	case schema.KeySig:
		at := strings.LastIndex(s, "@")
		return s[:at+1] + k.deviceID(s[at+1:])
	case schema.KeyRepoCandidate:
		return prefix + ":" + p.r.repo(value)
	case schema.KeyRepo:
		return p.repoKey(s)
	case schema.KeyOAuth:
		at := strings.LastIndex(value, ":")
		client := p.r.sweep(value[:at], reading{})
		now = prefix + ":" + client + ":" + k.address(value[at+1:])
		whole = prefix + ":" + k.whole(client) + ":" + k.address(value[at+1:])
	case schema.KeyARN:
		now = p.arn(s)
		whole = "arn:aws:iam:::" + k.whole(s)
	case schema.KeyPlatform, schema.KeyResource:
		now = prefix + ":" + provider + ":" + p.vendorID(provider, id)
		whole = prefix + ":" + provider + ":" + k.whole(id)
	case schema.KeyOAuthClient:
		now = prefix + ":" + provider + ":" + p.r.sweep(id, reading{})
		whole = prefix + ":" + provider + ":" + k.whole(id)
	default:
		now = prefix + ":" + p.r.sweep(value, reading{})
		whole = prefix + ":" + k.whole(value)
	}
	if again, ok := schema.ParseKey(now); ok && again == form {
		return now
	}
	return whole
}

// repoKey is the key of an agent in a repo's file.
func (p *pass) repoKey(s string) string {
	_, value, _ := strings.Cut(s, ":")
	repo, file, _ := strings.Cut(value, ":")
	file, symbol, has := strings.Cut(file, "#")
	now := "repo:" + p.r.repo(repo) + ":" + p.repoPath(file)
	if !has {
		return now
	}
	swept := now + "#" + p.r.sweep(symbol, reading{})
	if _, ok := schema.ParseFingerprint(swept); ok {
		return swept
	}
	return now + "#" + p.r.key.whole(symbol)
}

func (p *pass) fingerprint(s string) string {
	fp, ok := schema.ParseFingerprint(s)
	switch {
	case !ok:
		return p.r.sweep(s, reading{})
	case fp.Kind == schema.FingerprintRepo:
		return p.repoKey(s)
	case fp.Kind == schema.FingerprintBinary:
		return s
	case fp.Kind == schema.FingerprintProcess:
		prefix, name, _ := strings.Cut(s, ":")
		now := prefix + ":" + p.r.sweep(name, reading{})
		if _, ok := schema.ParseFingerprint(now); ok {
			return now
		}
		return prefix + ":" + p.r.key.whole(name)
	}
	return p.agentKey(s)
}

// vendorID is the id a platform gave something. Where it says which person or
// machine that belongs to, theirs is replaced. The rest is the vendor's.
func (p *pass) vendorID(provider, id string) string {
	if now, ok := p.r.idStandIn(id); ok {
		return now
	}
	if head, ok := chromeProfile(provider, id); ok {
		return p.r.key.id(head) + p.r.sweep(id[len(head):], reading{})
	}
	if strings.HasPrefix(id, "arn:") {
		return p.arn(id)
	}
	head, tail := splitVendorID(provider, id)
	head = p.r.sweep(p.hashes(head, traceSources[provider]), reading{})
	if tail == "" {
		return head
	}
	return head + p.r.key.id(tail)
}

// arn is an AWS name with the IAM user or the session in it replaced.
func (p *pass) arn(s string) string {
	if m := arnPerson.FindStringSubmatchIndex(s); m != nil {
		return p.r.sweep(s[:m[2]], reading{}) + p.r.person(s[m[2]:m[3]])
	}
	return p.r.sweep(s, reading{})
}

// principalID is the id of who holds access.
func (p *pass) principalID(s string) string {
	if _, tail := splitPersonID(s); tail != "" || p.obs.Attributes["principal_type"] != "person" {
		return p.vendorID("", s)
	}
	return p.r.key.id(s)
}

// recordID is the id of the record a fact was read from. It stays when a key
// that names nobody has it too.
func (p *pass) recordID(s string) string {
	for _, k := range slices.Concat(p.obs.Keys, []string{p.obs.Fingerprint}) {
		if strings.Contains(k, s) && p.agentKey(k) == k {
			return s
		}
	}
	return p.r.key.id(s)
}

// The hashes that connectors write in place of a name that does not fit.
var (
	cutName     = regexp.MustCompile(`^[^/]{119}-([0-9a-f]{8})$`)
	hashedName  = regexp.MustCompile(`sha256-([0-9a-f]{16})`)
	hashedTrace = regexp.MustCompile(`(?:^|^agent |[/@])([0-9a-f]{16}|[0-9a-f]{8})(?:[/@]|$)`)
)

// traceSources are the sources that read traces. An agent has no id of its own there,
// so its id is made of names, each with a hash in its place when it does not fit.
var traceSources = map[string]bool{"jaeger": true, "opentelemetry": true, "tempo": true}

// hashes replaces the hashes in an id that a connector made from a name. In an id made
// of names from traces, more of its parts can be one.
func (p *pass) hashes(id string, ofTraces bool) string {
	replace := func(s string, shape *regexp.Regexp) string {
		for at := 0; ; {
			m := shape.FindStringSubmatchIndex(s[at:])
			if m == nil {
				return s
			}
			from, to := at+m[2], at+m[3]
			s = s[:from] + p.r.key.hex(kindDigest, s[from:to], to-from) + s[to:]
			at = to
		}
	}
	id = replace(id, hashedName)
	if ofTraces {
		id = replace(id, hashedTrace)
	}
	parts := strings.Split(id, "/")
	for i, part := range parts {
		parts[i] = replace(part, cutName)
	}
	return strings.Join(parts, "/")
}
