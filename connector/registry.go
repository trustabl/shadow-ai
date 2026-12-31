package connector

import (
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

var (
	idPattern       = regexp.MustCompile(`^[a-z][a-z0-9-]{0,62}$`)
	gapNamePattern  = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
	codePattern     = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)
	formNamePattern = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)
	budgetAPI       = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)
	programName     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	envName         = regexp.MustCompile(`^[A-Z][A-Z0-9_]{0,63}$`)
	appName         = regexp.MustCompile(`^[A-Za-z0-9 .()_-]{1,64}$`)
)

// ValidID reports whether id can name a connector.
func ValidID(id string) bool { return idPattern.MatchString(id) }

// ValidGapName reports whether name can be listed as a gap in a report.
func ValidGapName(name string) bool { return gapNamePattern.MatchString(name) }

// ValidCode reports whether code can be a gap reason.
func ValidCode(code string) bool { return codePattern.MatchString(code) }

// InfoError says which part of a connector's Info is wrong.
type InfoError struct {
	ID     string
	Field  string
	Reason string
}

func (e *InfoError) Error() string {
	return "connector " + e.ID + ": " + e.Field + " " + e.Reason
}

// CheckInfo returns the first problem in info, or nil.
func CheckInfo(info Info) error {
	bad := func(field, format string, args ...any) error {
		return &InfoError{ID: info.ID, Field: field, Reason: fmt.Sprintf(format, args...)}
	}
	if !ValidID(info.ID) {
		return bad("id", "must be a lowercase name of letters, digits and hyphens")
	}
	if why := checkName(info.Name); why != "" {
		return bad("name", "%s", why)
	}
	if len(info.Roles) == 0 {
		return bad("roles", "needs at least one role")
	}
	for i, r := range info.Roles {
		if !slices.Contains(allRoles, r) {
			return bad("roles", "holds an unknown role")
		}
		if slices.Contains(info.Roles[:i], r) {
			return bad("roles", "lists %s twice", r)
		}
	}
	if !slices.Contains(categories, info.Category) {
		return bad("category", "is not a known category")
	}
	if info.Mode != ModeSnapshot && info.Mode != ModeIncremental {
		return bad("mode", "must be snapshot or incremental")
	}
	if why := checkTested(info.Tested); why != "" {
		return bad("tested", "%s", why)
	}
	if why := checkSpec(info.Spec); why != "" {
		return bad("spec", "%s", why)
	}
	for _, p := range info.Probes {
		if why := checkProbe(p); why != "" {
			return bad("probes", "%s", why)
		}
	}
	for i, g := range info.Gaps {
		if !ValidGapName(g) {
			return bad("gaps", "holds a name that is not valid")
		}
		if slices.Contains(info.Gaps[:i], g) {
			return bad("gaps", "lists %s twice", g)
		}
	}
	for i, g := range info.SideGaps {
		if !ValidGapName(g) {
			return bad("side gaps", "holds a name that is not valid")
		}
		if slices.Contains(info.Gaps, g) || slices.Contains(info.SideGaps[:i], g) {
			return bad("side gaps", "lists %s twice", g)
		}
	}
	for i, n := range info.Needs {
		if !validNeed(n) {
			return bad("needs", "holds a need that is not valid")
		}
		if slices.Contains(info.Needs[:i], n) {
			return bad("needs", "lists %s twice", n)
		}
	}
	seen := map[string]bool{}
	for _, b := range info.Budgets {
		if !budgetAPI.MatchString(b.API) {
			return bad("budgets", "holds an API name that is not valid")
		}
		if seen[b.API] {
			return bad("budgets", "lists %s twice", b.API)
		}
		seen[b.API] = true
		if b.Requests < 1 || b.Requests > 1_000_000 {
			return bad("budgets", "needs 1 to 1000000 requests for %s", b.API)
		}
	}
	return nil
}

var (
	allRoles   = []Role{RoleFound, RoleIdentity, RoleAccess, RoleRisk, RoleControl}
	categories = []string{CategoryIdentity, CategorySaaS, CategoryBuilder, CategoryCloud,
		CategoryCode, CategoryEndpoint, CategoryDevice, CategorySecurity, CategoryGateway,
		CategoryTelemetry}
	probeKinds = []string{ProbeCommand, ProbeFile, ProbeApp, ProbeEnv, ProbeProcess}
)

func checkName(name string) string {
	if n := utf8.RuneCountInString(name); n < 1 || n > 64 {
		return "must be 1 to 64 characters"
	}
	if strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return "must not hold a control character"
	}
	if strings.TrimSpace(name) != name {
		return "must not start or end with a space"
	}
	return ""
}

func checkTested(t Tested) string {
	if t == (Tested{}) {
		return ""
	}
	if t.Date == "" || t.Tenant == "" {
		return "needs both a date and a tenant"
	}
	if d, err := time.Parse("2006-01-02", t.Date); err != nil || d.Format("2006-01-02") != t.Date {
		return "needs a date as YYYY-MM-DD"
	}
	if !slices.Contains(tenants, t.Tenant) {
		return "holds a tenant that is not known"
	}
	return ""
}

func checkSpec(spec Spec) string {
	settings, why := checkFieldNames("setting", spec.Settings)
	if why != "" {
		return why
	}
	forms := map[string]bool{}
	for _, form := range spec.Credentials {
		if !formNamePattern.MatchString(form.Name) {
			return "holds a credential form with a name that is not valid"
		}
		if forms[form.Name] {
			return "lists the credential form " + form.Name + " twice"
		}
		forms[form.Name] = true
		if len(form.Fields) == 0 {
			return "has the credential form " + form.Name + " with no fields"
		}
		if _, why := checkFieldNames("credential field", form.Fields); why != "" {
			return why
		}
	}
	formNames := make([]string, 0, len(spec.FormSettings))
	for form := range spec.FormSettings {
		formNames = append(formNames, form)
	}
	sort.Strings(formNames)
	for _, form := range formNames {
		names := spec.FormSettings[form]
		if !forms[form] {
			return "names the form settings of " + form + ", which is not a form"
		}
		for _, n := range names {
			if !settings[n] {
				return "needs the setting " + n + " for a form, which is not a setting"
			}
		}
	}
	for _, n := range spec.AddressSettings {
		if !settings[n] {
			return "names the address setting " + n + ", which is not a setting"
		}
	}
	for _, f := range spec.Settings {
		switch {
		case f.Default == "":
		case f.Required || !slices.Contains(spec.AddressSettings, f.Name):
			return "has a default for " + f.Name + ", which is not an address that may be left out"
		case f.Check != nil && f.Check(f.Default) != "":
			return "has a default for " + f.Name + " that is not valid"
		}
	}
	if why := checkSpecWays(spec, settings); why != "" {
		return why
	}
	return checkRefusal(spec, settings)
}

// checkSpecWays checks Spec.Ways: two or more, for a source that takes no
// credential, each with settings it needs, and no setting in two of them or
// required whatever the way.
func checkSpecWays(spec Spec, settings map[string]bool) string {
	switch {
	case len(spec.Ways) == 0:
		return ""
	case len(spec.Ways) == 1:
		return "holds one way to say what to read: make its settings required"
	case len(spec.Credentials) > 0 || spec.Ambient != "":
		return "holds ways to say what to read beside a credential"
	}
	required := map[string]bool{}
	for _, f := range spec.Settings {
		required[f.Name] = f.Required
	}
	seen := map[string]bool{}
	for _, w := range spec.Ways {
		if len(w.Needs) == 0 {
			return "holds a way to say what to read that needs no setting"
		}
		for _, n := range w.Settings() {
			switch {
			case !settings[n]:
				return "names the setting " + n + " for a way to say what to read, which is not a setting"
			case required[n]:
				return "requires the setting " + n + ", which only one way to say what to read has"
			case seen[n]:
				return "names the setting " + n + " twice in the ways to say what to read"
			}
			seen[n] = true
		}
	}
	return ""
}

// checkRefusal checks Spec.Refuses: each field has a valid name and is not one
// the Spec takes, each sign is a variable or a file, and a person is told why.
func checkRefusal(spec Spec, settings map[string]bool) string {
	r := spec.Refuses
	if (len(r.Fields) > 0 || len(r.Signs) > 0) != (strings.TrimSpace(r.Why) != "") {
		return "refuses something with no reason, or gives a reason and refuses nothing"
	}
	for _, n := range r.Fields {
		if !fieldName.MatchString(n) {
			return "refuses a field with a name that is not valid"
		}
		taken := settings[n]
		for _, form := range spec.Credentials {
			taken = taken || slices.ContainsFunc(form.Fields, func(f Field) bool { return f.Name == n })
		}
		if taken {
			return "refuses the field " + n + ", which it takes"
		}
	}
	for _, p := range r.Signs {
		if p.Kind != ProbeEnv && p.Kind != ProbeFile {
			return "refuses a sign that is not a variable or a file"
		}
		if why := checkProbe(p); why != "" {
			return why
		}
	}
	return ""
}

func checkFieldNames(kind string, fields []Field) (map[string]bool, string) {
	seen := map[string]bool{}
	for _, f := range fields {
		if !fieldName.MatchString(f.Name) {
			return nil, "holds a " + kind + " with a name that is not valid"
		}
		if seen[f.Name] {
			return nil, "lists the " + kind + " " + f.Name + " twice"
		}
		seen[f.Name] = true
	}
	return seen, ""
}

func checkProbe(p Probe) string {
	if !slices.Contains(probeKinds, p.Kind) {
		return "holds a probe of an unknown kind"
	}
	if !slices.Contains([]string{"", "darwin", "linux", "windows"}, p.OS) {
		return "holds a probe for an unknown OS"
	}
	ok := false
	switch p.Kind {
	case ProbeCommand, ProbeProcess:
		ok = programName.MatchString(p.Name)
	case ProbeEnv:
		ok = envName.MatchString(p.Name)
	case ProbeApp:
		ok = appName.MatchString(p.Name)
	case ProbeFile:
		ok = validFileProbe(p.Name)
	}
	if !ok {
		return "holds a " + p.Kind + " probe with a name that is not valid"
	}
	return ""
}

func validFileProbe(name string) bool {
	if len(name) > 255 || !(strings.HasPrefix(name, "~/") || strings.HasPrefix(name, "/")) {
		return false
	}
	if strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return false
	}
	return !slices.Contains(strings.Split(name, "/"), "..")
}

func validNeed(n string) bool {
	if n == NeedRepos || n == NeedHosts {
		return true
	}
	platform, ok := strings.CutPrefix(n, "platform:")
	return ok && ValidID(platform)
}

// Registry is the set of connectors, by id.
type Registry struct {
	byID map[string]Connector
	ids  []string
}

// NewRegistry lists connectors. It refuses a nil connector, an Info that
// fails CheckInfo and an id used twice.
func NewRegistry(connectors ...Connector) (*Registry, error) {
	r := &Registry{byID: map[string]Connector{}}
	for i, c := range connectors {
		if c == nil {
			return nil, fmt.Errorf("connector %d is nil", i)
		}
		info := c.Info()
		if err := CheckInfo(info); err != nil {
			return nil, err
		}
		if _, dup := r.byID[info.ID]; dup {
			return nil, fmt.Errorf("connector %s is registered twice", info.ID)
		}
		r.byID[info.ID] = c
		r.ids = append(r.ids, info.ID)
	}
	sort.Strings(r.ids)
	return r, nil
}

// Get returns the connector with this id.
func (r *Registry) Get(id string) (Connector, bool) {
	c, ok := r.byID[id]
	return c, ok
}

// All returns the connectors in id order. The slice is a copy.
func (r *Registry) All() []Connector {
	all := make([]Connector, 0, len(r.ids))
	for _, id := range r.ids {
		all = append(all, r.byID[id])
	}
	return all
}

// IDs returns the ids in order. The slice is a copy.
func (r *Registry) IDs() []string { return append([]string(nil), r.ids...) }
