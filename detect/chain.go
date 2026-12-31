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
	// own are the settings this tool was given, by variable or keychain item, and
	// byVar names those that a variable gave. Any other was found on this machine.
	own   map[string]string
	byVar map[string]bool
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

// RequiredVars names the variables of the settings a source needs: "A and B",
// or for one that knows more than one way to say what it reads "A and B, or C".
func RequiredVars(id string, spec connector.Spec) string {
	var names []string
	for _, f := range spec.Settings {
		if f.Required {
			names = append(names, VarName(id, f.Name))
		}
	}
	if len(spec.Ways) == 0 {
		return strings.Join(names, " and ")
	}
	ways := make([]string, len(spec.Ways))
	for i, w := range spec.Ways {
		of := slices.Clone(names)
		for _, name := range w.Needs {
			of = append(of, VarName(id, name))
		}
		ways[i] = strings.Join(of, " and ")
	}
	return strings.Join(ways, ", or ")
}

// FormVars names the variables that give a source its credential in one form:
// the settings the form needs, then its fields. Optional ones are left out.
func FormVars(id string, spec connector.Spec, form connector.CredentialForm) string {
	return missingVars(id, spec, form, nil)
}

// missingVars is FormVars without the settings that have a value already.
func missingVars(id string, spec connector.Spec, form connector.CredentialForm, settings map[string]string) string {
	var names []string
	for _, f := range spec.Settings {
		if (f.Required || slices.Contains(spec.FormSettings[form.Name], f.Name)) && blank(settings[f.Name]) {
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

// goesWith is what of the settings found on this machine goes with own, the ones
// given to this tool, for a source that knows more than one way to say what it
// reads (connector.Spec.Ways). One way never joins another: a cluster somebody
// named by its address is not the one of a kubeconfig that is here too. Where own
// picks something else by the way that was found, such as another context, only
// the settings of that way go with it. The rest, such as a name, is of the one
// that was found.
func goesWith(spec connector.Spec, own, found map[string]string) map[string]string {
	given, here := spec.WaysIn(own), spec.WaysIn(found)
	if len(given) == 0 || len(here) == 0 {
		return found
	}
	if len(given) > 1 || len(here) > 1 || !slices.Equal(given[0].Needs, here[0].Needs) {
		return nil
	}
	if !slices.ContainsFunc(spec.AddressSettings, func(name string) bool { return !blank(own[name]) && blank(found[name]) }) {
		return found
	}
	out := map[string]string{}
	for _, name := range here[0].Settings() {
		if v, ok := found[name]; ok {
			out[name] = v
		}
	}
	return out
}

// say puts what connector.CheckSettings found into words for a person. A value
// that is missing is named by the variable that gives it, but not one of a
// credential that comes from elsewhere: no variable completes that. So is a wrong
// setting that a variable gave. One that was found on this machine is told apart,
// since nobody gave it to this tool. Two settings that do not go together were both
// given to it, since what was found never joins them (goesWith).
func (r resolved) say(id, field, why string) string {
	group, name, _ := strings.Cut(field, ".")
	if rest, missing := strings.CutPrefix(why, "is required"); missing && (group == "settings" || r.origin == OriginEnv) {
		return "set " + VarName(id, name) + rest
	}
	if other, two := strings.CutPrefix(why, "cannot be combined with "); two {
		return VarName(id, name) + " cannot be combined with " + VarName(id, other)
	}
	if group == "settings" && r.byVar[name] {
		return VarName(id, name) + " " + why
	}
	if _, given := r.own[name]; group == "settings" && !given {
		return "the " + name + " found on this machine " + why
	}
	return field + " " + why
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
		r.why = r.say(info.ID, field, why)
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
// one is skipped, and so is what Detect found by another way than the one that
// was set (goesWith). With no credential at all, a source whose connector finds an
// identity by itself (connector.Spec.Ambient) uses that, when something says
// the source is here: a setting given to this tool, or a sign on this machine.
// Any other that was given a setting names the variables it still needs.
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
	r.byVar = map[string]bool{}
	for _, f := range spec.Settings {
		if v, ok := getenv(VarName(id, f.Name)); ok && !blank(v) {
			merged[f.Name], r.byVar[f.Name] = v, true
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

	// The keychain item. again is true when it holds a credential that has to be given
	// once more, which its note says.
	var itemCred Secret
	again := false
	switch {
	case itemErr == nil && item != nil:
		its := settingsOf(spec, item.Settings)
		if name := addressMismatch(spec, merged, its); name != "" {
			if reached && len(item.Credential) > 0 {
				r.notes, again = append(r.notes, "the stored credential was given for another "+name+`; run "trustabl-discover connect `+id+`" again`), true
			}
		} else {
			fill(merged, its)
			itemCred = item.Credential
		}
	case itemErr == nil, errors.Is(itemErr, ErrNotStored):
	case errors.Is(itemErr, ErrItemDamaged):
		r.notes, again = append(r.notes, `the stored credential cannot be read; run "trustabl-discover connect `+id+`" again`), true
	case errors.Is(itemErr, ErrKeychainLocked):
		r.notes, again = append(r.notes, "what was stored for it is in the OS keychain, which is locked"+openLocked), true
	default:
		r.notes = append(r.notes, "the OS keychain did not answer")
	}

	own := maps.Clone(merged)
	r.own = own
	r.given = len(own) > 0 || len(envCred) > 0 || len(itemCred) > 0 ||
		errors.Is(itemErr, ErrItemDamaged) || errors.Is(itemErr, ErrKeychainLocked)

	// What Detect found.
	var foundCred Secret
	fs := goesWith(spec, own, settingsOf(spec, found.Settings))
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
			r.why = r.say(id, field, why)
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
	case !found.Detected && len(own) == 0:
		r.status = StatusNotDetected
	case len(spec.Credentials) == 0:
		r.status = StatusIncomplete
		switch field, why := connector.CheckSettings(spec, merged, nil); {
		case why == "":
			r.status = StatusReady
		case len(spec.Ways) > 0 && len(spec.WaysIn(merged)) == 0:
			r.why = "set " + RequiredVars(id, spec)
		default:
			r.why = r.say(id, field, why)
		}
	default:
		r.status = StatusMissing
		if len(own) > 0 && !again {
			forms := make([]string, len(spec.Credentials))
			for i, form := range spec.Credentials {
				forms[i] = missingVars(id, spec, form, merged)
			}
			r.why = "set " + strings.Join(forms, ", or ")
		}
	}
	return r
}
