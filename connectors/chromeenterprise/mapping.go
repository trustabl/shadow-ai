package chromeenterprise

import (
	"cmp"
	"slices"
	"strings"

	"github.com/trustabl/shadow-ai/connectors/internal/devicekit"
	"github.com/trustabl/shadow-ai/schema"
	"github.com/trustabl/shadow-ai/signatures"
)

// confidenceDevice is how sure a record of an enrolled browser makes the
// machine.
const confidenceDevice = 90

// machineSeen is an enrolled machine, for a managed profile on it to join.
type machineSeen struct {
	source string
	keys   []string
	// given holds the extensions the browser list gave, by person, and people
	// the profiles of each person here.
	given  map[string]bool
	people map[string]*profilesSeen
	// counted says that Google counts extensions here, listed or not.
	counted bool
}

// profilesSeen counts one person's profiles on a machine by whether they list
// extensions. A profile can be in both lists.
type profilesSeen struct {
	listed, silent int // in the browser list, with some and with none
	told, quiet    int // in the profile list, with some and with none
}

func (at *machineSeen) of(person string) *profilesSeen {
	s := at.people[person]
	if s == nil {
		s = &profilesSeen{}
		at.people[person] = s
	}
	return s
}

// unreported is how many of the profiles list no extensions in either list.
func (s *profilesSeen) unreported() int {
	if s.listed > 0 {
		// One in the profile list may be the one that is listed here.
		return s.silent
	}
	return max(s.silent-s.told, s.quiet)
}

// addMachine adds an enrolled machine and each AI extension in its browsers.
func (p *pass) addMachine(m machine) {
	p.out.Read++
	name, ok := devicekit.Name(m.Name)
	if !ok {
		p.out.Unattributed++
		p.unnamed++
		return
	}
	if m.Identifiers.Collision {
		p.shared++
	}
	serial := devicekit.SerialKey(p.bundle, m.serial())
	own := ""
	if serial == "" {
		p.noSerial++
		// Chrome's own id is a key only here. A machine that enrolled twice has
		// one serial and two of these, and two would keep it from joining.
		own = "device-mdm:" + ID + ":" + m.PermanentID
		if _, ok := schema.ParseKey(own); !ok {
			own = ""
		}
	}
	keys := devicekit.Keys("device-name:"+name, serial, own)
	at := p.machines[strings.Join(keys, " ")]
	if at == nil {
		at = &machineSeen{source: "device:" + name, keys: keys, given: map[string]bool{}, people: map[string]*profilesSeen{}}
		p.machines[strings.Join(keys, " ")] = at
	}
	if m.PermanentID != "" {
		p.byID[m.PermanentID] = at
	}
	at.counted = at.counted || m.ExtensionCount != "" && m.ExtensionCount != "0"

	profiles := 0
	for _, b := range m.Browsers {
		for _, prof := range b.Profiles {
			profiles++
			p.out.Read += len(prof.Extensions)
			person := address(prof.Email)
			if len(prof.Extensions) == 0 {
				at.of(person).silent++
				continue
			}
			at.of(person).listed++
			seenAt := devicekit.ObservedAt(p.in.Now, prof.ReportedAt, b.ReportedAt, m.ReportedAt, m.ActiveAt)
			for _, e := range prof.Extensions {
				at.given[person+" "+e.ID] = true
				p.onMachine(at, person, browser(b.Channel), seenAt, e)
			}
		}
	}
	if profiles == 0 {
		at.of("").silent++
	}
	for person := range at.people {
		p.placePerson(name, person, at)
	}

	attrs := schema.Attributes{"device": name}
	if os := m.os(); os != "" {
		attrs["os"] = os
	}
	if v := devicekit.OSVersion(m.OSVersion); v != "" {
		attrs["os_version"] = v
	}
	if owner := address(m.AnnotatedUser); owner != "" {
		attrs["owner"] = owner
	}
	record := schema.Evidence{"kind": "api_record", "provider": ID, "endpoint": "/v1/customers/{customer}/chromeBrowsers"}
	if schema.KeepEvidenceValue("api_record", "record_id", m.PermanentID) {
		record["record_id"] = m.PermanentID
	}
	p.out.Observations = append(p.out.Observations, schema.Observation{
		Kind:       schema.KindDevice,
		Role:       schema.RoleFound,
		Source:     at.source,
		ObservedAt: devicekit.ObservedAt(p.in.Now, m.ActiveAt, m.ReportedAt),
		Confidence: confidenceDevice,
		Evidence:   record,
		Keys:       slices.Clone(keys),
		Attributes: attrs,
	})
}

// placePerson notes that a person is signed in on a machine with this name. Two
// machines with one name and one person tell nothing apart, so neither stays.
func (p *pass) placePerson(name, person string, at *machineSeen) {
	if person == "" {
		return
	}
	k := name + " " + person
	if other, taken := p.byPerson[k]; taken && other != at {
		at = nil
	}
	p.byPerson[k] = at
}

// addProfile adds the AI extensions of a managed profile: on its machine when
// the browser list gave that, else on the person it belongs to. An extension
// the browser list gave for the same person and machine is not added again.
func (p *pass) addProfile(prof profile) {
	extensions := prof.Reporting.Extensions
	p.out.Read += 1 + len(extensions)
	if prof.phone() {
		return
	}
	person := address(prof.Email)
	at := p.byID[prof.Device.ID]
	if at == nil {
		if name, ok := devicekit.Name(prof.Device.Machine, prof.Device.Hostname); ok {
			at = p.byPerson[name+" "+person]
		}
	}
	if at == nil {
		if len(extensions) == 0 {
			p.silent++
		}
		for _, e := range extensions {
			p.onPerson(prof, person, e)
		}
		return
	}
	if len(extensions) == 0 {
		at.of(person).quiet++
		return
	}
	at.of(person).told++
	seenAt := devicekit.ObservedAt(p.in.Now, prof.ReportedAt)
	for _, e := range extensions {
		if !at.given[person+" "+e.ID] {
			p.onMachine(at, person, browser(prof.Channel), seenAt, e)
		}
	}
}

// product is the agent an extension is, or nil. An extension that is a known
// product but no agent is counted as left out.
func (p *pass) product(e extension) *signatures.Product {
	m, ok := p.bundle.Match(signatures.Row{Kind: signatures.RowBrowser, Name: e.ID})
	if !ok || m.Product == nil {
		return nil
	}
	if m.Product.Kind != "agent" {
		p.out.Unattributed++
		return nil
	}
	return m.Product
}

// onMachine adds one extension in one profile on a machine: what the machine
// scan also writes, then what only Chrome says.
func (p *pass) onMachine(at *machineSeen, person, browser, seenAt string, e extension) {
	prod := p.product(e)
	if prod == nil {
		return
	}
	found := schema.Evidence{"kind": "browser_extension", "extension": e.ID, "browser": browser}
	if schema.KeepEvidenceValue("browser_extension", "version", e.Version) {
		found["version"] = e.Version
	}
	for _, evidence := range []schema.Evidence{found, p.record(e)} {
		o := agent(prod, "process:"+prod.ID, at.source, seenAt, evidence)
		o.Person, o.Keys = person, slices.Clone(at.keys)
		p.out.Observations = append(p.out.Observations, o)
	}
}

// onPerson adds one extension in a managed profile on no machine the browser
// list gave. It is that person's agent, wherever they sign in.
func (p *pass) onPerson(prof profile, person string, e extension) {
	prod := p.product(e)
	if prod == nil {
		return
	}
	id := "platform:" + ID + ":" + cmp.Or(prof.UserID, prof.PermanentID) + "/" + e.ID
	if _, ok := schema.ParseFingerprint(id); !ok || person == "" {
		p.out.Unattributed++
		p.unnamed++
		return
	}
	evidence := p.record(e)
	// Google says the profile belongs to this person.
	evidence["person_roles"] = []string{"owner"}
	o := agent(prod, id, "saas:"+ID, devicekit.ObservedAt(p.in.Now, prof.ReportedAt), evidence)
	o.Person, o.Keys = person, []string{id}
	p.out.Observations = append(p.out.Observations, o)
}

func agent(prod *signatures.Product, fingerprint, source, seenAt string, evidence schema.Evidence) schema.Observation {
	return schema.Observation{
		Kind:        schema.KindAgent,
		Role:        schema.RoleFound,
		Source:      source,
		ObservedAt:  seenAt,
		Layer:       prod.Layer,
		AgentType:   prod.AgentType,
		Name:        prod.Name,
		Fingerprint: fingerprint,
		Confidence:  prod.Confidence,
		Evidence:    evidence,
	}
}

// record is what only Chrome says about an extension: the permissions it asks
// for, how it was installed, what the policy says and whether it is off.
func (p *pass) record(e extension) schema.Evidence {
	const kind = "platform_record"
	evidence := schema.Evidence{"kind": kind, "platform": ID, "agent_id": e.ID, "status": e.status()}
	set := func(field string, values []string) {
		kept, left := schema.KeepEvidenceValues(kind, field, values)
		p.leftOut += left
		if len(kept) > 0 {
			evidence[field] = kept
		}
	}
	if e.Version != "" {
		set("versions", []string{e.Version})
	}
	asks := make([]string, len(e.Permissions))
	for i, name := range e.Permissions {
		asks[i] = permission(name)
	}
	set("tools", asks)
	return evidence
}

// installed says how an extension got in, by Google's install type. A normal
// install is one by a person, or one that came with the browser.
var installed = map[string]string{
	"ADMIN":       "installed-by-admin",
	"NORMAL":      "installed-normally",
	"DEVELOPMENT": "loaded-unpacked",
	"SIDELOAD":    "sideloaded",
	"MULTIPLE":    "installed-several-ways",
	"OTHER":       "installed-another-way",
}

// status says how the extension was installed, then what the policy says, then
// that it is off. Who turned it off is left open: Google says it was the person
// in one of the two lists only.
func (e extension) status() string {
	s := cmp.Or(installed[cmp.Or(e.InstallType, e.InstallationType)], "install-way-not-given")
	switch e.Policy {
	case "CONFIGURED_APP_POLICY_SHOULD_FORCE":
		s += "-policy-says-force"
	case "CONFIGURED_APP_POLICY_SHOULD_BLOCK":
		s += "-policy-says-block"
	}
	if e.Disabled || e.IsDisabled {
		s += "-turned-off"
	}
	return s
}

// permission is a permission as the report shows it: its name, or the host of
// an address pattern, never the path.
func permission(name string) string {
	if name == "<all_urls>" {
		return "all sites"
	}
	scheme, rest, isAddress := strings.Cut(name, "://")
	if !isAddress {
		return name
	}
	host := rest
	if i := strings.IndexAny(rest, "/?#"); i >= 0 {
		host = rest[:i]
	}
	switch {
	case scheme == "file":
		return "local files"
	case host == "*":
		return "all sites"
	case scheme == "chrome":
		return "chrome://" + host
	}
	return strings.TrimPrefix(host, "*.")
}

// browser is a Chrome channel as the machine scan names it.
func browser(channel string) string {
	switch strings.TrimPrefix(strings.ToLower(channel), "channel_") {
	case "beta":
		return "chrome_beta"
	case "dev":
		return "chrome_dev"
	case "canary":
		return "chrome_canary"
	}
	return "chrome"
}

// address is v as an address the report takes, or "".
func address(v string) string {
	if v = strings.ToLower(strings.TrimSpace(v)); schema.ValidAddress(v) {
		return v
	}
	return ""
}
