package connector

import (
	"context"
	"regexp"
	"slices"
	"sort"
	"strings"
)

// Spec says what a connector takes: its settings, which are not secret and
// are shown back, and its credential, which is sealed and never shown back.
// Requirements and Permissions are for the person setting it up: what the
// provider must have (a licence) and the least the credential must be granted.
type Spec struct {
	Settings []Field
	// Credentials holds the forms a credential may take, any one of which
	// will do: a private key or an API token, say. Each form lists its fields.
	Credentials []CredentialForm
	// FormSettings names the settings a credential form needs on top of the
	// required ones: a private key needs its client id, a token does not.
	FormSettings map[string][]string
	// Ways are the ways to say what to read, for a source that knows more than
	// one, such as a cluster by its address or by a kubeconfig. One of them has
	// to be whole, and settings of two never go together.
	Ways []Way
	// AddressSettings name where the credential is sent, such as a domain or
	// a tenant. Changing one needs the credential given again, so a stored
	// credential never follows an address it was not given for. One that names a
	// server and may be left out has a Field.Default.
	AddressSettings []string
	// Ambient names the identity the connector finds by itself when it is
	// given an empty credential, such as a cloud SDK's default credential
	// chain, or what lets it read without one, such as a server with no
	// sign-in. It is shown to people. Empty means a credential is needed. With
	// it, a credential is empty or whole: a form marks the fields a whole one
	// needs as Required.
	Ambient string
	// Refuses is what the connector does not use though a person may give it.
	Refuses      Refusal
	Requirements []string
	Permissions  []string
}

// Refusal names what a connector does not use though a person may give it,
// such as an access key when it reads with a role only. A source that was
// given any of it is not read: the identity the connector finds by itself
// (Spec.Ambient) never stands in for the one a person gave.
type Refusal struct {
	// Fields are settings and credential fields the Spec does not take. Such
	// a field is given when the source's own variable for it is set.
	Fields []string
	// Signs are the provider's own variables and files. A variable is given
	// when it is set, a file when it is there. No file is opened.
	Signs []Probe
	// Why says how the connector reads instead, for a person, as a sentence
	// with no capital and no full stop.
	Why string
}

// Way is one way to say what a source reads.
type Way struct {
	// Needs are the settings it takes, all of them.
	Needs []string
	// Takes are the settings that may be given beside them.
	Takes []string
}

// Settings are all the settings of the way.
func (w Way) Settings() []string { return slices.Concat(w.Needs, w.Takes) }

// WaysIn lists the ways of the Spec that settings hold a value of.
func (s Spec) WaysIn(settings map[string]string) []Way {
	var in []Way
	for _, w := range s.Ways {
		if firstSet(w.Settings(), settings) != "" {
			in = append(in, w)
		}
	}
	return in
}

// firstSet is the first of the names that settings hold a value of, or "".
func firstSet(names []string, settings map[string]string) string {
	for _, name := range names {
		if strings.TrimSpace(settings[name]) != "" {
			return name
		}
	}
	return ""
}

// CredentialForm is one way to give a connector its credential.
type CredentialForm struct {
	Name   string
	Fields []Field
}

// Field is one setting or credential field.
type Field struct {
	Name     string
	Required bool
	// List means the value is a comma-separated list. An empty item is
	// refused, and Check, if set, takes each item in turn.
	List bool
	// Check says what is wrong with a value, or "". It never repeats the value.
	Check func(string) string
	// Default is the address that an address setting means when it is left out, such as
	// the vendor's public server. A credential that names no address is one for it.
	Default string
	// Here returns the address that this machine is set up for, such as the server that
	// the vendor's own tool uses, or "", and the variable that names another one
	// (Availability.Elsewhere), or "". It never looks for a credential. Nil means that
	// nothing here tells.
	Here func(ctx context.Context, env Env) (address, elsewhere string)
}

// SplitList splits a comma-separated value, trims each item and drops the
// empty ones.
func SplitList(value string) []string {
	var items []string
	for _, item := range strings.Split(value, ",") {
		if item = strings.TrimSpace(item); item != "" {
			items = append(items, item)
		}
	}
	return items
}

// CheckSettings checks settings and a credential against a spec. It returns
// the field at fault and why, or "" for both. A setting the Spec does not
// name is refused, so a credential cannot be kept by mistake as a setting,
// which is shown back. A credential must match one form, whole, and the
// settings that form needs (Spec.FormSettings) must be set. A nil credential
// means the stored one is kept, so it is not checked. An empty one is the same
// as none for a connector that takes no credential, and is fine for one that
// finds an identity by itself (Spec.Ambient).
func CheckSettings(spec Spec, settings, credential map[string]string) (field, reason string) {
	if f, r := checkFields("settings", spec.Settings, settings); r != "" {
		return f, r
	}
	if f, r := checkWays(spec, settings); r != "" {
		return f, r
	}
	if credential == nil {
		return "", ""
	}
	if spec.Ambient != "" && allBlank(credential) {
		return "", ""
	}
	var first [2]string
	for _, form := range spec.Credentials {
		f, r := checkFields("credential", form.Fields, credential)
		if r == "" {
			for _, name := range spec.FormSettings[form.Name] {
				if strings.TrimSpace(settings[name]) == "" {
					return "settings." + name, "is required with this credential"
				}
			}
			return "", ""
		}
		if first[1] == "" {
			first = [2]string{f, r}
		}
	}
	if len(spec.Credentials) == 0 {
		if len(credential) == 0 {
			return "", ""
		}
		return "credential", "this connector takes no credential"
	}
	return first[0], first[1]
}

// checkWays checks that settings hold one of the Spec's ways, whole, and nothing
// of another one.
func checkWays(spec Spec, settings map[string]string) (field, reason string) {
	if len(spec.Ways) == 0 {
		return "", ""
	}
	in := spec.WaysIn(settings)
	switch len(in) {
	case 0:
		ways := make([]string, len(spec.Ways))
		for i, w := range spec.Ways {
			ways[i] = strings.Join(w.Needs, " with ")
		}
		return "settings", "need " + strings.Join(ways, ", or ")
	case 1:
		for _, name := range in[0].Needs {
			if strings.TrimSpace(settings[name]) == "" {
				return "settings." + name, "is required"
			}
		}
		return "", ""
	}
	return "settings." + firstSet(in[1].Settings(), settings), "cannot be combined with " + firstSet(in[0].Settings(), settings)
}

func allBlank(values map[string]string) bool {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return false
		}
	}
	return true
}

// FormOf names the credential form a credential matches, or "".
func FormOf(spec Spec, credential map[string]string) string {
	for _, form := range spec.Credentials {
		if _, r := checkFields("credential", form.Fields, credential); r == "" {
			return form.Name
		}
	}
	return ""
}

func checkFields(group string, fields []Field, values map[string]string) (string, string) {
	known := map[string]bool{}
	for _, f := range fields {
		known[f.Name] = true
	}
	names := make([]string, 0, len(values))
	for name := range values {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if !known[name] {
			if fieldName.MatchString(name) {
				return group + "." + name, "is not a field this connector takes"
			}
			return group, "holds a field this connector does not take"
		}
	}
	for _, f := range fields {
		v, ok := values[f.Name]
		if !ok || strings.TrimSpace(v) == "" {
			if f.Required {
				return group + "." + f.Name, "is required"
			}
			continue
		}
		if why := checkValue(f, v); why != "" {
			return group + "." + f.Name, why
		}
	}
	return "", ""
}

func checkValue(f Field, v string) string {
	if !f.List {
		if f.Check != nil {
			return f.Check(v)
		}
		return ""
	}
	for _, item := range strings.Split(v, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			return "holds an empty item"
		}
		if f.Check != nil {
			if why := f.Check(item); why != "" {
				return why
			}
		}
	}
	return ""
}

var fieldName = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)
