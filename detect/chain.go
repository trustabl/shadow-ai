package detect

import (
	"errors"
	"maps"
	"slices"
	"strings"

	"github.com/trustabl/shadow-ai/connector"
)

// Origin says where a credential came from.
type Origin string

// The origins of a credential.
const (
	OriginEnv      Origin = "env"
	OriginKeychain Origin = "keychain"
	OriginPrompt   Origin = "prompt"
	OriginFound    Origin = "found"
	// OriginAmbient is no credential at all: the source was set up for this
	// tool without one, and its connector finds an identity by itself
	// (connector.Spec.Ambient).
	OriginAmbient Origin = "ambient"
)

// resolved is what the chain settled on for one connector.
type resolved struct {
	settings   map[string]string
	credential Secret
	origin     Origin
	from       string
	form       string
	why        string
	status     string
	// ambient is true when no credential was given and the connector's own
	// identity (connector.Spec.Ambient) would be used.
	ambient bool
	// given is true when this tool was given a setting or a credential for the
	// source, also when it cannot use it.
	given bool
	notes []string
}

func blank(s string) bool { return strings.TrimSpace(s) == "" }

// settingsOf keeps the settings the Spec names. Blank values stay, so an
// empty address still counts as a difference.
func settingsOf(spec connector.Spec, in map[string]string) map[string]string {
	out := map[string]string{}
	for _, f := range spec.Settings {
		if v, ok := in[f.Name]; ok {
			out[f.Name] = v
		}
	}
	return out
}

// addressMismatch returns the first address setting the link came with that
// differs from the value already merged. An empty value counts as a
// difference. It returns "" when they agree.
func addressMismatch(spec connector.Spec, merged, link map[string]string) string {
	for _, name := range spec.AddressSettings {
		lv, ok := link[name]
		if !ok {
			continue
		}
		if mv := merged[name]; mv != "" && mv != lv {
			return name
		}
	}
	return ""
}

// fill adds the values the merged settings do not have yet.
func fill(merged, link map[string]string) {
	for k, v := range link {
		if merged[k] == "" && !blank(v) {
			merged[k] = v
		}
	}
}

// formSpec narrows the Spec to the credential form the fields fit, or to the
// form they fit best, so a problem names the form the person was filling in.
func formSpec(spec connector.Spec, cred map[string]string) connector.Spec {
	if len(spec.Credentials) == 0 {
		return spec
	}
	pick := -1
	if name := connector.FormOf(spec, cred); name != "" {
		for i, f := range spec.Credentials {
			if f.Name == name {
				pick = i
			}
		}
	}
	if pick < 0 {
		best := -1
		for i, form := range spec.Credentials {
			score := 0
			for _, f := range form.Fields {
				if _, ok := cred[f.Name]; ok {
					score++
				}
			}
			if score > best {
				best, pick = score, i
			}
		}
	}
	out := spec
	out.Credentials = []connector.CredentialForm{spec.Credentials[pick]}
	return out
}

// RequiredVars names the variables of the settings a source needs.
func RequiredVars(id string, spec connector.Spec) string {
	var names []string
	for _, f := range spec.Settings {
		if f.Required {
			names = append(names, VarName(id, f.Name))
		}
	}
	return strings.Join(names, " and ")
}

// FormVars names the variables that give a source its credential in one form:
// the settings the form needs, then its fields. Optional ones are left out.
func FormVars(id string, spec connector.Spec, form connector.CredentialForm) string {
	var names []string
	for _, f := range spec.Settings {
		if f.Required || slices.Contains(spec.FormSettings[form.Name], f.Name) {
			names = append(names, VarName(id, f.Name))
		}
	}
	for _, f := range form.Fields {
		if f.Required {
			names = append(names, VarName(id, f.Name))
		}
	}
	return andList(names)
}

// hasRequired is true when every setting the Spec requires has a value.
func hasRequired(spec connector.Spec, settings map[string]string) bool {
	for _, f := range spec.Settings {
		if f.Required && blank(settings[f.Name]) {
			return false
		}
	}
	return true
}

// resolveAmbient settles a source that was given no credential and whose
// connector can find an identity by itself. own are the settings given to this
// tool, by variable or keychain item, and merged those and the found ones.
//
// The source was set up for this tool when own holds every required setting:
// its identity is then OriginAmbient. When a required setting was only found
// on this machine, nobody named the source, so the identity is a found one,
// and the rule for borrowed credentials holds (see Survey).
func (r resolved) resolveAmbient(info connector.Info, own, merged map[string]string) resolved {
	spec := info.Spec
	if !hasRequired(spec, merged) {
		r.status = StatusMissing
		r.why = "to use the " + spec.Ambient + ", set " + RequiredVars(info.ID, spec)
		return r
	}
	if field, why := connector.CheckSettings(spec, merged, map[string]string{}); why != "" {
		r.status = StatusIncomplete
		r.why = field + " " + why
		return r
	}
	r.status, r.ambient, r.from = StatusReady, true, spec.Ambient
	r.origin = OriginFound
	if len(own) > 0 && hasRequired(spec, own) {
		r.origin = OriginAmbient
	}
	return r
}

// resolve runs the chain for one connector: variables, then the keychain
// item, then what Detect found. A credential comes whole from the first link
// that has any of its fields, and an incomplete one is reported, never
// completed from a later link. Settings merge field by field in the same
// order. A link that came with an address setting different from the merged
// one is skipped. With no credential at all, a source whose connector finds an
// identity by itself (connector.Spec.Ambient) uses that, when something says
// the source is here: a setting given to this tool, or a sign on this machine.
// getenv must be the machine's own, not the one given to
// Detect.
func resolve(info connector.Info, getenv func(string) (string, bool), item *Item, itemErr error, found connector.Availability) resolved {
	spec := info.Spec
	id := info.ID
	var r resolved
	if getenv == nil {
		getenv = func(string) (string, bool) { return "", false }
	}

	merged := map[string]string{}
	for _, f := range spec.Settings {
		if v, ok := getenv(VarName(id, f.Name)); ok && !blank(v) {
			merged[f.Name] = v
		}
	}
	envCred := Secret{}
	var envNames []string
	seen := map[string]bool{}
	for _, form := range spec.Credentials {
		for _, f := range form.Fields {
			if seen[f.Name] {
				continue
			}
			seen[f.Name] = true
			if v, ok := getenv(VarName(id, f.Name)); ok && !blank(v) {
				envCred[f.Name] = v
				envNames = append(envNames, VarName(id, f.Name))
			}
		}
	}
	reached := len(envCred) == 0

	// The keychain item.
	var itemCred Secret
	switch {
	case itemErr == nil && item != nil:
		its := settingsOf(spec, item.Settings)
		if name := addressMismatch(spec, merged, its); name != "" {
			if reached && len(item.Credential) > 0 {
				r.notes = append(r.notes, "the stored credential was given for another "+name+`; run "trustabl-discover connect `+id+`" again`)
			}
		} else {
			fill(merged, its)
			itemCred = item.Credential
		}
	case itemErr == nil, errors.Is(itemErr, ErrNotStored):
	case errors.Is(itemErr, ErrItemDamaged):
		r.notes = append(r.notes, `the stored credential cannot be read; run "trustabl-discover connect `+id+`" again`)
	default:
		r.notes = append(r.notes, "the OS keychain did not answer")
	}

	own := maps.Clone(merged)
	r.given = len(own) > 0 || len(envCred) > 0 || len(itemCred) > 0 || errors.Is(itemErr, ErrItemDamaged)

	// What Detect found.
	var foundCred Secret
	fs := settingsOf(spec, found.Settings)
	if name := addressMismatch(spec, merged, fs); name != "" {
		if reached && len(itemCred) == 0 && len(found.Credential) > 0 {
			r.notes = append(r.notes, "the credential found on this machine was given for another "+name)
		}
	} else {
		fill(merged, fs)
		foundCred = found.Credential
	}

	choose := func(origin Origin, from string, cred map[string]string) resolved {
		r.origin, r.from = origin, from
		r.settings = merged
		if field, why := connector.CheckSettings(formSpec(spec, cred), merged, cred); why != "" {
			r.status = StatusIncomplete
			r.why = field + " " + why
			return r
		}
		r.status = StatusReady
		r.form = connector.FormOf(spec, cred)
		r.credential = Secret(maps.Clone(cred))
		return r
	}

	switch {
	case len(envCred) > 0:
		return choose(OriginEnv, strings.Join(envNames, ", "), envCred)
	case len(itemCred) > 0:
		return choose(OriginKeychain, "OS keychain", itemCred)
	case len(foundCred) > 0:
		return choose(OriginFound, found.From, foundCred)
	}

	r.settings = merged
	switch {
	case spec.Ambient != "" && (found.Detected || len(own) > 0):
		// An item that could not be read may hold a key: another identity
		// never stands in for it.
		if itemErr != nil && !errors.Is(itemErr, ErrNotStored) {
			r.status = StatusIncomplete
			r.why, r.notes = strings.Join(r.notes, "; "), nil
			return r
		}
		return r.resolveAmbient(info, own, merged)
	case !found.Detected:
		r.status = StatusNotDetected
	case len(spec.Credentials) == 0:
		if field, why := connector.CheckSettings(spec, merged, nil); why != "" {
			r.status = StatusIncomplete
			r.why = field + " " + why
		} else {
			r.status = StatusReady
		}
	default:
		r.status = StatusMissing
	}
	return r
}
