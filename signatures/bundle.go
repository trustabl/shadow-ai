package signatures

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/trustabl/shadow-ai/schema"
)

// Bundle is the parsed signatures file. It is read only after Parse returns.
type Bundle struct {
	Format              int                  `json:"format"`
	Version             string               `json:"version"`
	Products            []Product            `json:"products"`
	PersonalAgents      []PersonalAgent      `json:"personal_agents"`
	Frameworks          []Framework          `json:"frameworks"`
	WorkflowActions     []WorkflowAction     `json:"workflow_actions"`
	MCPConfigs          []MCPConfig          `json:"mcp_configs"`
	AIHosts             []AIHost             `json:"ai_hosts"`
	SecretTypes         []SecretType         `json:"secret_types"`
	EnforcementPrograms []EnforcementProgram `json:"enforcement_programs"`
	PolicyToolkits      []PolicyToolkit      `json:"policy_toolkits"`
	Correlation         Correlation          `json:"correlation"`
	OwnerFields         []OwnerField         `json:"owner_fields"`
	LogRecords          []LogRecords         `json:"log_records"`
	Tracers             []Tracer             `json:"tracers"`

	date time.Time

	// Indexes built once by Parse.
	exact        map[string]map[string]*Product // field, then normalized name
	processes    map[string][]*Product          // process name, every product that lists it
	grantIDs     map[string]map[string]*PersonalAgent
	grantNames   map[string]*PersonalAgent
	leads        map[string]*PersonalAgent
	packages     map[string]map[string]*Framework
	actions      map[string]ActionMatch // by the name actionName gives
	hosts        map[string]*AIHost
	hostPatterns []hostRule
	programs     map[string]*EnforcementProgram
	junk         map[string]bool
}

type hostRule struct {
	re   *regexp.Regexp
	host *AIHost
}

// Product is one agent, or one lead that points at an agent, and the ways it
// shows up on a machine.
type Product struct {
	ID                 string   `json:"id"`
	Name               string   `json:"name"`
	Vendor             string   `json:"vendor"`
	Kind               string   `json:"kind"`
	Layer              int      `json:"layer"`
	AgentType          string   `json:"agent_type"`
	Confidence         int      `json:"confidence"`
	Capabilities       []string `json:"capabilities"`
	Enforcement        []string `json:"enforcement"`
	Npm                []string `json:"npm"`
	Python             []string `json:"python"`
	Brew               []string `json:"brew"`
	Packages           []string `json:"packages"`
	Snap               []string `json:"snap"`
	Flatpak            []string `json:"flatpak"`
	Extensions         []string `json:"extensions"`
	MacApps            []string `json:"mac_apps"`
	MSIX               []string `json:"msix"`
	JetBrains          []string `json:"jetbrains"`
	Browser            []string `json:"browser"`
	Process            []string `json:"process"`
	WinApps            []WinApp `json:"win_apps"`
	Publisher          string   `json:"publisher"`
	Configs            []string `json:"configs"`
	Paths              []string `json:"paths"`
	NoProductVersion   bool     `json:"no_product_version"`
	Reader             string   `json:"reader"`
	Layouts            []Layout `json:"layouts"`
	BlockingHookEvents []string `json:"blocking_hook_events"`
	Sources            []string `json:"sources"`
	Note               string   `json:"note"`

	paths   []*regexp.Regexp
	winApps []winAppRule
}

type winAppRule struct {
	name      *regexp.Regexp
	publisher string
}

// WinApp matches an installed Windows app by display name and, when it is not
// empty, the start of the publisher.
type WinApp struct {
	Name      string `json:"name"`
	Publisher string `json:"publisher"`
}

// Layout says where one part of a coding agent lives.
type Layout struct {
	Part          string   `json:"part"`
	Scope         string   `json:"scope"`
	ManagedSource string   `json:"managed_source"`
	OS            []string `json:"os"`
	Kind          string   `json:"kind"`
	Path          string   `json:"path"`
	Domain        string   `json:"domain"`
	Key           string   `json:"key"`
	Value         string   `json:"value"`
	Format        string   `json:"format"`
	Defaults      bool     `json:"defaults"`
	Shared        bool     `json:"shared"`
	Sources       []string `json:"sources"`
}

// PersonalAgent is an agent a person signs in to, with the names the
// connectors know it by.
type PersonalAgent struct {
	ID             string              `json:"id"`
	Name           string              `json:"name"`
	Vendor         string              `json:"vendor"`
	LeadSignatures []string            `json:"lead_signatures"`
	ClientIDs      map[string][]string `json:"client_ids"`
	Names          []string            `json:"names"`
	Words          []string            `json:"words"`
	Enforcement    []string            `json:"enforcement"`
	Sources        []string            `json:"sources"`
	Note           string              `json:"note"`
}

// Framework is an agent framework or an MCP SDK, found by its packages and
// imports.
type Framework struct {
	ID          string              `json:"id"`
	Name        string              `json:"name"`
	Vendor      string              `json:"vendor"`
	Kind        string              `json:"kind"`
	Packages    map[string][]string `json:"packages"`
	Imports     map[string][]string `json:"imports"`
	Enforcement []string            `json:"enforcement"`
	Sources     []string            `json:"sources"`
	Note        string              `json:"note"`

	imports map[string][]*regexp.Regexp
}

// WorkflowAction is an agent that a step of a GitHub Actions workflow starts.
type WorkflowAction struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Vendor string `json:"vendor"`
	// Actions are the actions that start it, as owner/repo or owner/repo/path.
	Actions []string `json:"actions"`
	// Job, when set, is the id of the one job in which the action starts the
	// agent. A generated workflow can use the same action in its other jobs.
	Job         string   `json:"job"`
	Enforcement []string `json:"enforcement"`
	Sources     []string `json:"sources"`
	Note        string   `json:"note"`
}

// SecretType is a kind of AI provider key, by the name GitHub's secret scanning
// has for it.
type SecretType struct {
	Type     string   `json:"type"`
	Provider string   `json:"provider"`
	Sources  []string `json:"sources"`
}

// MCPConfig says where a client keeps its MCP servers. With Types, an entry
// under Key is a server only when its "type" is one of them.
type MCPConfig struct {
	Client  string   `json:"client"`
	Scope   string   `json:"scope"`
	OS      []string `json:"os"`
	Path    string   `json:"path"`
	Format  string   `json:"format"`
	Key     string   `json:"key"`
	Types   []string `json:"types"`
	Sources []string `json:"sources"`
}

// AIHost is a host name that belongs to an AI provider.
type AIHost struct {
	Host     string   `json:"host"`
	Provider string   `json:"provider"`
	Sources  []string `json:"sources"`
}

// EnforcementProgram is a program that enforces policy on agents.
type EnforcementProgram struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Vendor   string   `json:"vendor"`
	Trustabl bool     `json:"trustabl"`
	Programs []string `json:"programs"`
	// Scripts are the ends of the paths of the scripts it is, for a program that
	// node runs.
	Scripts []string `json:"scripts"`
	Agents  []string `json:"agents"`
	Sources []string `json:"sources"`
}

// PolicyToolkit is a toolkit that holds agents to a policy from the inside: a team
// calls it in an agent's code, or adds it to a coding agent. Having it is no
// control. A call that uses it, a policy file or a client that runs it is.
type PolicyToolkit struct {
	// Mechanism is the control it is, by the name a report has for it.
	Mechanism string `json:"mechanism"`
	// Framework is the entry whose packages and imports show that code has it.
	Framework string          `json:"framework"`
	Calls     []ToolkitCall   `json:"calls"`
	Policies  []ToolkitPolicy `json:"policies"`
	Clients   []ToolkitClient `json:"clients"`
}

// What a toolkit's call does with the policy's answer.
const (
	// EffectBlocks is a call that stops what the policy denies.
	EffectBlocks = "blocks"
	// EffectDecides is a call that returns the answer. Only the code around it can
	// stop anything.
	EffectDecides = "decides"
	// EffectLogs is a call that puts the toolkit in a mode that stops nothing.
	EffectLogs = "logs"
)

// ToolkitCall is a call in code that imports the toolkit. Its pattern is compared
// with one line.
type ToolkitCall struct {
	Language string   `json:"language"`
	Effect   string   `json:"effect"`
	Pattern  string   `json:"pattern"`
	Sources  []string `json:"sources"`

	re *regexp.Regexp
}

// ToolkitPolicy is a policy file, known by a key at its top level. Without
// RulesKey the file shows that there is a policy, and not what it does.
type ToolkitPolicy struct {
	Key string `json:"key"`
	// Values are the values Key takes in a policy file. With none listed, any does.
	Values []string `json:"values"`
	// DefaultKey is what happens to a call that no rule matches. A policy without
	// it denies the call.
	DefaultKey string `json:"default_key"`
	RulesKey   string `json:"rules_key"`
	// ActionKeys are the keys that can hold a rule's action. The first one a rule
	// has counts, and a rule with none denies.
	ActionKeys []string `json:"action_keys"`
	// Passes are the actions that let a call through.
	Passes []string `json:"passes"`
	// LimitKey is a rule's rate limit, which can stop a call whatever its action is.
	LimitKey string `json:"limit_key"`
	// EnabledKey turns a rule off when it is false.
	EnabledKey string `json:"enabled_key"`
	// ExtendsKey names other policies that this one adds to.
	ExtendsKey string   `json:"extends_key"`
	Sources    []string `json:"sources"`
}

// ToolkitClient is how the toolkit runs in one coding agent.
type ToolkitClient struct {
	Client string `json:"client"`
	// Program is the enforcement program a hook of the client runs.
	Program string `json:"program"`
	// Plugin is the client's plugin that brings the hooks, as plugin@marketplace.
	Plugin string `json:"plugin"`
	// Policy is the policy file in a home, and PolicyEnv the variable that names
	// another one. Without a file the toolkit enforces the policy it comes with.
	Policy    string `json:"policy"`
	PolicyEnv string `json:"policy_env"`
	// ModeKey is the policy file's mode, and LogModes the modes that stop nothing.
	ModeKey  string   `json:"mode_key"`
	LogModes []string `json:"log_modes"`
	Sources  []string `json:"sources"`
}

// Correlation holds the settings that decide when two observations are one.
type Correlation struct {
	JunkValues []string `json:"junk_values"`
	KeyCap     int      `json:"key_cap"`
}

// OwnerField says where a machine's owner can be read.
type OwnerField struct {
	ID      string   `json:"id"`
	Files   []string `json:"files"`
	Format  string   `json:"format"`
	Key     string   `json:"key"`
	Sources []string `json:"sources"`
}

// LogRecords says how the log records that a client sends over OpenTelemetry are
// told from those of other programs, and which reader takes them. One of two signs
// is enough: Scope is how the name of its logger begins, and Event how the names of
// its events begin. The name of the service is no sign: anyone can change it.
type LogRecords struct {
	Client  string   `json:"client"`
	Reader  string   `json:"reader"`
	Scope   string   `json:"scope"`
	Event   string   `json:"event"`
	Sources []string `json:"sources"`

	product *Product
}

// Tracer is how a client writes its spans: with a tracer of this name, which
// OpenTelemetry calls the scope, from a service with one of these names. It takes
// both. An agent that a company builds with the client's SDK has the same tracer, and
// is told apart by the name the company gives its service, also in log records.
type Tracer struct {
	Client   string   `json:"client"`
	Scope    string   `json:"scope"`
	Services []string `json:"services"`
	Sources  []string `json:"sources"`

	product *Product
}

var (
	idShape       = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
	processShape  = regexp.MustCompile(`^[a-z0-9][a-z0-9._+-]{0,63}$`)
	hookShape     = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9]{0,63}$`)
	personalShape = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)
	wordShape     = regexp.MustCompile(`^[a-z0-9]+$`)
	domainShape   = regexp.MustCompile(`^[a-z0-9-]+(\.[a-z0-9-]+)+$`)
	regKeyShape   = regexp.MustCompile(`^HK(LM|CU)\\[A-Za-z0-9 _.\\-]+(\\\*)?$`)
	mcpKeyShape   = regexp.MustCompile(`^([A-Za-z0-9_-]+|\*)$`)
	mcpTypeShape  = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)
	providerShape = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)
	actionShape   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,38}(?:/[A-Za-z0-9_.-]{1,100}){1,8}$`)
	jobShape      = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_-]{0,99}$`)
	secretShape   = regexp.MustCompile(`^[a-z0-9]+(?:_[a-z0-9]+)*$`)
	programShape  = regexp.MustCompile(`^[a-z0-9@][a-z0-9@/._+-]{0,127}$`)
	ownerKeyShape = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)
	envShape      = regexp.MustCompile(`^[A-Z_][A-Z0-9_]{0,63}$`)
	pluginShape   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,99}@[A-Za-z0-9][A-Za-z0-9._-]{0,99}$`)
	msixShape     = regexp.MustCompile(`^[A-Za-z0-9.-]{3,50}_[0-9a-hjkmnp-tv-z]{13}$`)
	hostLabel     = regexp.MustCompile(`^[a-z0-9*-]+$`)
	logSignShape  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{3,127}$`)
	pep503Runs    = regexp.MustCompile(`[-_.]+`)
	spaceRuns     = regexp.MustCompile(`\s+`)
)

var (
	capabilityNames  = []string{"shell", "file_write", "network", "browser", "mcp_client", "computer_use"}
	enforcementNames = []string{"hooks", "mcp_gateway", "agt", "identity"}
	// toolkitMechanisms are the controls a toolkit can be, as a report names them.
	toolkitMechanisms = []string{"agt"}
	osNames           = []string{"darwin", "linux", "windows"}
	exactFields       = []string{"npm", "python", "brew", "packages", "snap", "flatpak", "extensions", "mac_apps", "msix", "jetbrains", "browser"}
	packageSystems    = []string{"npm", "pypi", "go", "maven", "nuget"}
	importLanguages   = []string{"python", "javascript", "go", "java", "csharp"}
)

// perr is a problem with the bundle at one location.
func perr(loc, format string, args ...any) error {
	reason := fmt.Sprintf(format, args...)
	if loc == "" {
		return fmt.Errorf("signatures: %s", reason)
	}
	return fmt.Errorf("signatures: %s: %s", loc, reason)
}

func at(loc string, i int) string { return fmt.Sprintf("%s[%d]", loc, i) }

func field(loc, name string) string {
	if loc == "" {
		return name
	}
	return loc + "." + name
}

// Parse reads a bundle strictly. It refuses unknown and repeated keys, checks
// every field, and compiles every pattern once. It returns the first problem
// it finds, with the field's location.
func Parse(raw []byte) (*Bundle, error) {
	if len(raw) > MaxSize {
		return nil, perr("", "larger than 4 MiB")
	}
	if err := checkDuplicateKeys(raw); err != nil {
		return nil, perr("", "%v", err)
	}
	var tree any
	if err := json.Unmarshal(raw, &tree); err != nil {
		return nil, perr("", "%v", err)
	}
	if _, ok := tree.(map[string]any); !ok {
		return nil, perr("", "the bundle must be a JSON object")
	}
	if err := checkUnknown("", tree, reflect.TypeFor[Bundle]()); err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var b Bundle
	if err := dec.Decode(&b); err != nil {
		return nil, perr("", "%v", err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, perr("", "data after the bundle")
	}
	if err := b.validate(); err != nil {
		return nil, err
	}
	return &b, nil
}

// checkUnknown walks the decoded JSON against the Go type and names the
// location of the first key the type does not have.
func checkUnknown(loc string, v any, t reflect.Type) error {
	switch t.Kind() {
	case reflect.Struct:
		m, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		known := map[string]reflect.Type{}
		for i := 0; i < t.NumField(); i++ {
			f := t.Field(i)
			if f.PkgPath != "" {
				continue
			}
			if name, _, _ := strings.Cut(f.Tag.Get("json"), ","); name != "" && name != "-" {
				known[name] = f.Type
			}
		}
		for _, k := range sortedKeys(m) {
			ft, ok := known[k]
			if !ok {
				return perr(loc, "unknown key %q", k)
			}
			if err := checkUnknown(field(loc, k), m[k], ft); err != nil {
				return err
			}
		}
	case reflect.Slice:
		arr, ok := v.([]any)
		if !ok {
			return nil
		}
		for i, e := range arr {
			if err := checkUnknown(at(loc, i), e, t.Elem()); err != nil {
				return err
			}
		}
	}
	return nil
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// Text rules.

func printable(s string, min, max int) bool {
	if len(s) < min || len(s) > max {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] > 0x7e {
			return false
		}
	}
	return true
}

func checkLabel(loc, s string, required bool) error {
	if s == "" && !required {
		return nil
	}
	if !printable(s, 1, 128) || strings.Contains(s, "<") {
		return perr(loc, "must be 1 to 128 printable ASCII characters without <")
	}
	return nil
}

func checkNote(loc, s string) error {
	if !printable(s, 0, 512) {
		return perr(loc, "must be at most 512 printable ASCII characters")
	}
	return nil
}

func checkSources(loc string, list []string) error {
	if len(list) < 1 || len(list) > 12 {
		return perr(loc, "needs 1 to 12 sources")
	}
	seen := map[string]bool{}
	for i, s := range list {
		l := at(loc, i)
		u, err := url.Parse(s)
		if err != nil || u.Scheme != "https" || u.Host == "" || !printable(s, 1, 512) {
			return perr(l, "must be an https URL with a host, at most 512 characters")
		}
		if seen[s] {
			return perr(l, "repeats an earlier source")
		}
		seen[s] = true
	}
	return nil
}

func checkOneOf(loc string, list, allowed []string) error {
	seen := map[string]bool{}
	for i, s := range list {
		if !slices.Contains(allowed, s) {
			return perr(at(loc, i), "%q is not one of %s", s, strings.Join(allowed, ", "))
		}
		if seen[s] {
			return perr(at(loc, i), "repeats %q", s)
		}
		seen[s] = true
	}
	return nil
}

func checkEnum(loc, s string, allowed ...string) error {
	if !slices.Contains(allowed, s) {
		return perr(loc, "%q is not one of %s", s, strings.Join(allowed, ", "))
	}
	return nil
}

func checkID(loc, id string) error {
	if !idShape.MatchString(id) {
		return perr(loc, "%q must match %s", id, idShape)
	}
	if _, ok := schema.ParseFingerprint("process:" + id); !ok {
		return perr(loc, "%q is not accepted in a process fingerprint", id)
	}
	return nil
}

// Patterns.

// compilePattern compiles p as a case-insensitive RE2 pattern with at most one
// capture group. The pattern may not set its own flags or name a group.
func compilePattern(loc, p string) (*regexp.Regexp, error) {
	if len(p) < 1 || len(p) > 512 {
		return nil, perr(loc, "must be 1 to 512 characters")
	}
	if hasFlagGroup(p) {
		return nil, perr(loc, "only (?: groups are allowed; a pattern may not set flags or name a group")
	}
	re, err := regexp.Compile("(?i)" + p)
	if err != nil {
		return nil, perr(loc, "does not compile: %v", err)
	}
	if re.NumSubexp() > 1 {
		return nil, perr(loc, "has %d capture groups; at most one is allowed", re.NumSubexp())
	}
	return re, nil
}

// hasFlagGroup reports whether p holds a "(?" that is not "(?:", skipping
// escaped characters and character classes.
func hasFlagGroup(p string) bool {
	inClass := false
	for i := 0; i < len(p); i++ {
		switch c := p[i]; {
		case c == '\\':
			i++
		case inClass:
			if c == ']' {
				inClass = false
			}
		case c == '[':
			inClass = true
			if i+1 < len(p) && p[i+1] == '^' {
				i++
			}
			if i+1 < len(p) && p[i+1] == ']' {
				i++
			}
		case c == '(' && i+1 < len(p) && p[i+1] == '?':
			if i+2 >= len(p) || p[i+2] != ':' {
				return true
			}
		}
	}
	return false
}

// Path templates.

func checkPathTemplate(loc, p, scope string) error {
	if !printable(p, 1, 256) || strings.ContainsRune(p, '\\') {
		return perr(loc, "must be 1 to 256 printable ASCII characters with forward slashes")
	}
	if strings.HasSuffix(p, "/") {
		return perr(loc, "must not end with /")
	}
	for seg := range strings.SplitSeq(strings.TrimPrefix(p, "/"), "/") {
		switch {
		case seg == "":
			return perr(loc, "must not hold an empty segment")
		case seg == "." || seg == "..":
			return perr(loc, "must not hold a %q segment", seg)
		case strings.Contains(seg, "**"):
			return perr(loc, "must not hold **")
		}
	}
	switch scope {
	case "user":
		if !strings.HasPrefix(p, "~/") {
			return perr(loc, "a user path must start with ~/")
		}
	case "project", "local":
		if strings.HasPrefix(p, "/") || strings.HasPrefix(p, "~") || strings.HasPrefix(p, "%") {
			return perr(loc, "a %s path must be relative", scope)
		}
	case "managed":
		if !strings.HasPrefix(p, "/") && !strings.HasPrefix(p, "%ProgramFiles%/") && !strings.HasPrefix(p, "%ProgramData%/") {
			return perr(loc, "a managed path must start with /, %%ProgramFiles%%/ or %%ProgramData%%/")
		}
	}
	return nil
}

// Normalizers shared with the matcher.

func pep503(s string) string {
	return pep503Runs.ReplaceAllString(strings.ToLower(strings.TrimSpace(s)), "-")
}

func normName(field, s string) string {
	if field == "python" || field == "pypi" {
		return pep503(s)
	}
	return strings.ToLower(strings.TrimSpace(s))
}

// packageKey is how a package name is compared within its ecosystem: a Go
// module path as written, since case is part of it; the others without
// regard to case, and PyPI names after PEP 503.
func packageKey(ecosystem, name string) string {
	if ecosystem == "go" {
		return strings.TrimSpace(name)
	}
	return normName(ecosystem, name)
}

func normPersonName(s string) string {
	return spaceRuns.ReplaceAllString(strings.ToLower(strings.TrimSpace(s)), " ")
}

// Validation.

func (b *Bundle) validate() error {
	if b.Format != FormatVersion {
		return perr("format", "this build reads format %d, the file is format %d; update trustabl-discover", FormatVersion, b.Format)
	}
	d, err := time.Parse("2006-01-02", b.Version)
	if err != nil {
		return perr("version", "%q is not a date as YYYY-MM-DD", b.Version)
	}
	b.date = d
	if len(b.Products) == 0 {
		return perr("products", "needs at least one product")
	}
	b.exact = map[string]map[string]*Product{}
	for _, f := range exactFields {
		b.exact[f] = map[string]*Product{}
	}
	b.processes = map[string][]*Product{}
	b.grantIDs = map[string]map[string]*PersonalAgent{}
	b.grantNames = map[string]*PersonalAgent{}
	b.leads = map[string]*PersonalAgent{}
	b.packages = map[string]map[string]*Framework{}
	b.actions = map[string]ActionMatch{}
	b.hosts = map[string]*AIHost{}
	b.programs = map[string]*EnforcementProgram{}
	b.junk = map[string]bool{}

	productIDs := map[string]bool{}
	configs := map[string]string{}
	for i := range b.Products {
		if err := b.validateProduct(at("products", i), &b.Products[i], productIDs, configs); err != nil {
			return err
		}
	}
	if err := b.validatePersonalAgents(productIDs); err != nil {
		return err
	}
	if err := b.validateFrameworks(); err != nil {
		return err
	}
	if err := b.validateWorkflowActions(); err != nil {
		return err
	}
	for i := range b.MCPConfigs {
		if err := validateMCPConfig(at("mcp_configs", i), &b.MCPConfigs[i], productIDs); err != nil {
			return err
		}
	}
	if err := b.validateHosts(); err != nil {
		return err
	}
	if err := b.validateSecretTypes(); err != nil {
		return err
	}
	if err := b.validatePrograms(productIDs); err != nil {
		return err
	}
	if err := b.validateToolkits(productIDs); err != nil {
		return err
	}
	if err := b.validateCorrelation(); err != nil {
		return err
	}
	if err := b.validateOwnerFields(); err != nil {
		return err
	}
	if err := b.validateLogRecords(); err != nil {
		return err
	}
	return b.validateTracers()
}

func (b *Bundle) validateProduct(loc string, p *Product, ids map[string]bool, configs map[string]string) error {
	if err := checkID(field(loc, "id"), p.ID); err != nil {
		return err
	}
	if ids[p.ID] {
		return perr(field(loc, "id"), "%q is used by an earlier product", p.ID)
	}
	ids[p.ID] = true
	if err := checkLabel(field(loc, "name"), p.Name, true); err != nil {
		return err
	}
	if err := checkLabel(field(loc, "vendor"), p.Vendor, false); err != nil {
		return err
	}
	if err := checkLabel(field(loc, "publisher"), p.Publisher, false); err != nil {
		return err
	}
	if err := checkEnum(field(loc, "kind"), p.Kind, schema.KindAgent, schema.KindLead); err != nil {
		return err
	}
	if p.Layer < 1 || p.Layer > 4 {
		return perr(field(loc, "layer"), "%d is not 1 to 4", p.Layer)
	}
	if !schema.ValidAgentType(p.AgentType) {
		return perr(field(loc, "agent_type"), "%q is not an agent type the schema knows", p.AgentType)
	}
	if p.Confidence < 1 || p.Confidence > 100 {
		return perr(field(loc, "confidence"), "%d is not 1 to 100", p.Confidence)
	}
	if err := checkOneOf(field(loc, "capabilities"), p.Capabilities, capabilityNames); err != nil {
		return err
	}
	if err := checkOneOf(field(loc, "enforcement"), p.Enforcement, enforcementNames); err != nil {
		return err
	}
	lists := map[string][]string{
		"npm": p.Npm, "python": p.Python, "brew": p.Brew, "packages": p.Packages,
		"snap": p.Snap, "flatpak": p.Flatpak, "extensions": p.Extensions, "mac_apps": p.MacApps,
		"msix": p.MSIX, "jetbrains": p.JetBrains, "browser": p.Browser,
	}
	names := 0
	for _, f := range exactFields {
		names += len(lists[f])
		for j, name := range lists[f] {
			l := at(field(loc, f), j)
			if !printable(name, 1, 214) {
				return perr(l, "must be 1 to 214 printable ASCII characters")
			}
			if f == "msix" && !msixShape.MatchString(name) {
				return perr(l, "%q is not a package family name, Name_PublisherId", name)
			}
			key := normName(f, name)
			if other := b.exact[f][key]; other != nil {
				return perr(l, "%q is already listed by product %q", name, other.ID)
			}
			b.exact[f][key] = p
		}
	}
	for j, name := range p.Process {
		l := at(field(loc, "process"), j)
		if !processShape.MatchString(name) || strings.HasSuffix(name, ".exe") {
			return perr(l, "%q must match %s and not end in .exe", name, processShape)
		}
		if slices.Contains(p.Process[:j], name) {
			return perr(l, "repeats %q", name)
		}
		b.processes[name] = append(b.processes[name], p)
	}
	for j, w := range p.WinApps {
		l := at(field(loc, "win_apps"), j)
		re, err := compilePattern(field(l, "name"), w.Name)
		if err != nil {
			return err
		}
		if !printable(w.Publisher, 0, 64) || w.Publisher != strings.ToLower(w.Publisher) {
			return perr(field(l, "publisher"), "must be lowercase printable ASCII, at most 64 characters")
		}
		p.winApps = append(p.winApps, winAppRule{name: re, publisher: w.Publisher})
	}
	for j, c := range p.Configs {
		l := at(field(loc, "configs"), j)
		if !printable(c, 2, 256) || c[0] != '/' || strings.ContainsRune(c, '\\') {
			return perr(l, "must start with / and be 2 to 256 printable characters without a backslash")
		}
		key := strings.ToLower(c)
		if other, ok := configs[key]; ok {
			return perr(l, "%q is already listed by product %q", c, other)
		}
		configs[key] = p.ID
	}
	for j, pat := range p.Paths {
		re, err := compilePattern(at(field(loc, "paths"), j), pat)
		if err != nil {
			return err
		}
		p.paths = append(p.paths, re)
	}
	if names+len(p.Process)+len(p.WinApps)+len(p.Configs)+len(p.Paths) == 0 {
		return perr(loc, "needs at least one way to be recognized")
	}
	onMachine := false
	for i := range p.Layouts {
		l := &p.Layouts[i]
		if err := validateLayout(at(field(loc, "layouts"), i), l); err != nil {
			return err
		}
		onMachine = onMachine || l.Scope == "user" || l.Scope == "managed"
	}
	switch {
	case onMachine:
		if err := checkEnum(field(loc, "reader"), p.Reader, "claude", "codex", "copilot", "cursor", "gemini"); err != nil {
			return err
		}
	case p.Reader != "":
		return perr(field(loc, "reader"), "only a product with a user or managed layout has a reader")
	}
	seen := map[string]bool{}
	for j, ev := range p.BlockingHookEvents {
		l := at(field(loc, "blocking_hook_events"), j)
		if !hookShape.MatchString(ev) {
			return perr(l, "%q must match %s", ev, hookShape)
		}
		if seen[ev] {
			return perr(l, "repeats %q", ev)
		}
		seen[ev] = true
	}
	if err := checkSources(field(loc, "sources"), p.Sources); err != nil {
		return err
	}
	return checkNote(field(loc, "note"), p.Note)
}

func validateLayout(loc string, l *Layout) error {
	if err := checkEnum(field(loc, "part"), l.Part, "settings", "skill", "subagent", "plugins", "marketplaces", "hooks", "policy", "instructions"); err != nil {
		return err
	}
	if err := checkEnum(field(loc, "scope"), l.Scope, "user", "project", "local", "managed"); err != nil {
		return err
	}
	switch {
	case l.Scope == "managed":
		if err := checkEnum(field(loc, "managed_source"), l.ManagedSource, "file", "mdm", "user_policy"); err != nil {
			return err
		}
	case l.ManagedSource != "":
		return perr(field(loc, "managed_source"), "only a managed layout has a managed_source")
	}
	if l.Defaults && (l.Part != "settings" || l.Scope != "managed") {
		return perr(field(loc, "defaults"), "only managed settings can be defaults")
	}
	if l.Shared && (l.Part != "skill" || l.Scope != "user") {
		return perr(field(loc, "shared"), "only a person's skills can be shared by several clients")
	}
	if err := checkOneOf(field(loc, "os"), l.OS, osNames); err != nil {
		return err
	}
	if err := checkEnum(field(loc, "kind"), l.Kind, "file", "folder", "plist", "registry"); err != nil {
		return err
	}
	if err := checkEnum(field(loc, "format"), l.Format, "json", "jsonc", "toml", "markdown", "plist"); err != nil {
		return err
	}
	only := func(os string) bool { return len(l.OS) == 1 && l.OS[0] == os }
	switch l.Kind {
	case "file", "folder":
		if l.Domain != "" || l.Key != "" || l.Value != "" {
			return perr(loc, "a %s layout takes a path only", l.Kind)
		}
		p := l.Path
		if l.Kind == "file" && (l.Scope == "user" || l.Scope == "managed") {
			// One ** segment stands for any number of folders. It comes after two
			// folders at least, so that nothing walks a whole home or drive.
			if before, after, ok := strings.Cut(p, "/**/"); ok && strings.Count(before, "/") >= 2 {
				p = before + "/" + after
			}
		}
		if err := checkPathTemplate(field(loc, "path"), p, l.Scope); err != nil {
			return err
		}
	case "plist":
		if l.Path != "" || l.Key != "" || l.Value != "" {
			return perr(loc, "a plist layout takes a domain only")
		}
		if !domainShape.MatchString(l.Domain) {
			return perr(field(loc, "domain"), "%q must be a reverse-DNS name", l.Domain)
		}
		if !only("darwin") {
			return perr(field(loc, "os"), `a plist layout must have os ["darwin"]`)
		}
	case "registry":
		if l.Path != "" || l.Domain != "" {
			return perr(loc, "a registry layout takes a key and a value only")
		}
		if !regKeyShape.MatchString(l.Key) {
			return perr(field(loc, "key"), "%q must be a HKLM or HKCU registry key", l.Key)
		}
		if err := checkLabel(field(loc, "value"), l.Value, true); err != nil {
			return err
		}
		if !only("windows") {
			return perr(field(loc, "os"), `a registry layout must have os ["windows"]`)
		}
	}
	return checkSources(field(loc, "sources"), l.Sources)
}

func (b *Bundle) validatePersonalAgents(productIDs map[string]bool) error {
	seen := map[string]bool{}
	for i := range b.PersonalAgents {
		a := &b.PersonalAgents[i]
		loc := at("personal_agents", i)
		if !personalShape.MatchString(a.ID) {
			return perr(field(loc, "id"), "%q must match %s", a.ID, personalShape)
		}
		if seen[a.ID] {
			return perr(field(loc, "id"), "%q is used by an earlier personal agent", a.ID)
		}
		seen[a.ID] = true
		if err := checkLabel(field(loc, "name"), a.Name, true); err != nil {
			return err
		}
		if err := checkLabel(field(loc, "vendor"), a.Vendor, false); err != nil {
			return err
		}
		for j, s := range a.LeadSignatures {
			l := at(field(loc, "lead_signatures"), j)
			if !productIDs[s] {
				return perr(l, "%q is not a product id", s)
			}
			if other := b.leads[s]; other != nil {
				return perr(l, "%q is already the lead of personal agent %q", s, other.ID)
			}
			b.leads[s] = a
		}
		for _, p := range sortedKeys(a.ClientIDs) {
			pl := field(field(loc, "client_ids"), p)
			if !personalShape.MatchString(p) {
				return perr(pl, "the provider name must match %s", personalShape)
			}
			for j, id := range a.ClientIDs[p] {
				l := at(pl, j)
				if err := checkLabel(l, id, true); err != nil {
					return err
				}
				if b.grantIDs[p] == nil {
					b.grantIDs[p] = map[string]*PersonalAgent{}
				}
				key := strings.ToLower(id)
				if other := b.grantIDs[p][key]; other != nil {
					return perr(l, "%q is already an id of personal agent %q", id, other.ID)
				}
				b.grantIDs[p][key] = a
			}
		}
		for j, n := range a.Names {
			l := at(field(loc, "names"), j)
			if err := checkLabel(l, n, true); err != nil {
				return err
			}
			key := normPersonName(n)
			if other := b.grantNames[key]; other != nil {
				return perr(l, "%q is already a name of personal agent %q", n, other.ID)
			}
			b.grantNames[key] = a
		}
		for j, w := range a.Words {
			if !wordShape.MatchString(w) {
				return perr(at(field(loc, "words"), j), "%q must match %s", w, wordShape)
			}
		}
		if err := checkOneOf(field(loc, "enforcement"), a.Enforcement, enforcementNames); err != nil {
			return err
		}
		if err := checkSources(field(loc, "sources"), a.Sources); err != nil {
			return err
		}
		if err := checkNote(field(loc, "note"), a.Note); err != nil {
			return err
		}
	}
	return nil
}

func (b *Bundle) validateFrameworks() error {
	seen := map[string]bool{}
	for i := range b.Frameworks {
		f := &b.Frameworks[i]
		loc := at("frameworks", i)
		if err := checkID(field(loc, "id"), f.ID); err != nil {
			return err
		}
		if seen[f.ID] {
			return perr(field(loc, "id"), "%q is used by an earlier framework", f.ID)
		}
		seen[f.ID] = true
		if err := checkLabel(field(loc, "name"), f.Name, true); err != nil {
			return err
		}
		if err := checkLabel(field(loc, "vendor"), f.Vendor, false); err != nil {
			return err
		}
		if err := checkEnum(field(loc, "kind"), f.Kind, "agent_framework", "mcp_sdk"); err != nil {
			return err
		}
		count := 0
		for _, sys := range sortedKeys(f.Packages) {
			sl := field(field(loc, "packages"), sys)
			if !slices.Contains(packageSystems, sys) {
				return perr(sl, "%q is not one of %s", sys, strings.Join(packageSystems, ", "))
			}
			for j, name := range f.Packages[sys] {
				l := at(sl, j)
				if !printable(name, 1, 214) {
					return perr(l, "must be 1 to 214 printable ASCII characters")
				}
				if sys == "maven" && strings.Count(name, ":") != 1 {
					return perr(l, "a maven name must hold exactly one :")
				}
				key := packageKey(sys, name)
				if b.packages[sys] == nil {
					b.packages[sys] = map[string]*Framework{}
				}
				if other := b.packages[sys][key]; other != nil {
					return perr(l, "%q is already listed by framework %q", name, other.ID)
				}
				b.packages[sys][key] = f
				count++
			}
		}
		f.imports = map[string][]*regexp.Regexp{}
		for _, lang := range sortedKeys(f.Imports) {
			ll := field(field(loc, "imports"), lang)
			if !slices.Contains(importLanguages, lang) {
				return perr(ll, "%q is not one of %s", lang, strings.Join(importLanguages, ", "))
			}
			for j, pat := range f.Imports[lang] {
				re, err := compilePattern(at(ll, j), pat)
				if err != nil {
					return err
				}
				f.imports[lang] = append(f.imports[lang], re)
				count++
			}
		}
		if count == 0 {
			return perr(loc, "needs at least one package or import")
		}
		if err := checkOneOf(field(loc, "enforcement"), f.Enforcement, enforcementNames); err != nil {
			return err
		}
		if err := checkSources(field(loc, "sources"), f.Sources); err != nil {
			return err
		}
		if err := checkNote(field(loc, "note"), f.Note); err != nil {
			return err
		}
	}
	return nil
}

func (b *Bundle) validateWorkflowActions() error {
	seen := map[string]bool{}
	for i := range b.WorkflowActions {
		a := &b.WorkflowActions[i]
		loc := at("workflow_actions", i)
		if err := checkID(field(loc, "id"), a.ID); err != nil {
			return err
		}
		// Both ids name what an agent in code is built with.
		if _, ok := b.FrameworkByID(a.ID); ok || seen[a.ID] {
			return perr(field(loc, "id"), "%q is used by a framework or an earlier workflow action", a.ID)
		}
		seen[a.ID] = true
		if err := checkLabel(field(loc, "name"), a.Name, true); err != nil {
			return err
		}
		if err := checkLabel(field(loc, "vendor"), a.Vendor, false); err != nil {
			return err
		}
		if len(a.Actions) == 0 {
			return perr(field(loc, "actions"), "needs at least one action")
		}
		for j, name := range a.Actions {
			l := at(field(loc, "actions"), j)
			if !actionShape.MatchString(name) {
				return perr(l, "%q is not owner/repo or owner/repo/path", name)
			}
			key := actionName(name)
			if other, ok := b.actions[key]; ok {
				return perr(l, "%q is already listed by workflow action %q", name, other.Agent.ID)
			}
			b.actions[key] = ActionMatch{Agent: a, Action: name}
		}
		if a.Job != "" && !jobShape.MatchString(a.Job) {
			return perr(field(loc, "job"), "%q must match %s", a.Job, jobShape)
		}
		if err := checkOneOf(field(loc, "enforcement"), a.Enforcement, enforcementNames); err != nil {
			return err
		}
		if err := checkSources(field(loc, "sources"), a.Sources); err != nil {
			return err
		}
		if err := checkNote(field(loc, "note"), a.Note); err != nil {
			return err
		}
	}
	return nil
}

func (b *Bundle) validateSecretTypes() error {
	seen := map[string]bool{}
	for i := range b.SecretTypes {
		s := &b.SecretTypes[i]
		loc := at("secret_types", i)
		if !secretShape.MatchString(s.Type) || len(s.Type) > 100 {
			return perr(field(loc, "type"), "%q must match %s and be at most 100 characters", s.Type, secretShape)
		}
		if seen[s.Type] {
			return perr(field(loc, "type"), "%q is listed twice", s.Type)
		}
		seen[s.Type] = true
		if !providerShape.MatchString(s.Provider) {
			return perr(field(loc, "provider"), "%q must match %s", s.Provider, providerShape)
		}
		if err := checkSources(field(loc, "sources"), s.Sources); err != nil {
			return err
		}
	}
	return nil
}

func validateMCPConfig(loc string, c *MCPConfig, productIDs map[string]bool) error {
	if !productIDs[c.Client] {
		return perr(field(loc, "client"), "%q is not a product id", c.Client)
	}
	if err := checkEnum(field(loc, "scope"), c.Scope, "user", "project", "managed"); err != nil {
		return err
	}
	if err := checkOneOf(field(loc, "os"), c.OS, osNames); err != nil {
		return err
	}
	if err := checkPathTemplate(field(loc, "path"), c.Path, c.Scope); err != nil {
		return err
	}
	if err := checkEnum(field(loc, "format"), c.Format, "json", "jsonc", "json5", "toml", "yaml", "mcpb"); err != nil {
		return err
	}
	if c.Format == "mcpb" && c.Scope != "user" {
		return perr(field(loc, "format"), "mcpb is for the scope user only")
	}
	segs := strings.Split(c.Key, ".")
	if len(segs) > 8 {
		return perr(field(loc, "key"), "has more than 8 segments")
	}
	for _, s := range segs {
		if !mcpKeyShape.MatchString(s) {
			return perr(field(loc, "key"), "%q is not a dotted path of names or *", c.Key)
		}
	}
	types := field(loc, "types")
	if len(c.Types) > 8 {
		return perr(types, "has more than 8 types")
	}
	for i, t := range c.Types {
		if !mcpTypeShape.MatchString(t) {
			return perr(at(types, i), "%q must match %s", t, mcpTypeShape)
		}
		if slices.Contains(c.Types[:i], t) {
			return perr(at(types, i), "repeats %q", t)
		}
	}
	return checkSources(field(loc, "sources"), c.Sources)
}

// validateLogRecords also refuses a sign that begins with another one: a record
// with the longer one would be of two clients.
func (b *Bundle) validateLogRecords() error {
	for i := range b.LogRecords {
		l, loc := &b.LogRecords[i], at("log_records", i)
		p, ok := b.ProductByID(l.Client)
		if !ok {
			return perr(field(loc, "client"), "%q is not a product id", l.Client)
		}
		l.product = p
		if err := checkEnum(field(loc, "reader"), l.Reader, "claude", "codex", "gemini"); err != nil {
			return err
		}
		if l.Scope == "" && l.Event == "" {
			return perr(loc, "needs a scope or an event")
		}
		for _, sign := range []string{l.Scope, l.Event} {
			if sign != "" && !logSignShape.MatchString(sign) {
				return perr(loc, "%q must match %s", sign, logSignShape)
			}
		}
		for _, other := range b.LogRecords[:i] {
			if other.Client == l.Client {
				return perr(field(loc, "client"), "%q is listed twice", l.Client)
			}
			for _, signs := range [][2]string{{l.Scope, other.Scope}, {l.Event, other.Event}} {
				if one, of := signs[0], signs[1]; one != "" && of != "" && (strings.HasPrefix(one, of) || strings.HasPrefix(of, one)) {
					return perr(loc, "%q and %q of %q begin the same way", one, of, other.Client)
				}
			}
		}
		if err := checkSources(field(loc, "sources"), l.Sources); err != nil {
			return err
		}
	}
	return nil
}

func (b *Bundle) validateTracers() error {
	seen, whose := map[string]bool{}, map[string]string{}
	for i := range b.Tracers {
		t, loc := &b.Tracers[i], at("tracers", i)
		p, ok := b.ProductByID(t.Client)
		if !ok {
			return perr(field(loc, "client"), "%q is not a product id", t.Client)
		}
		t.product = p
		if seen[t.Scope] {
			return perr(field(loc, "scope"), "%q is listed twice", t.Scope)
		}
		seen[t.Scope] = true
		if len(t.Services) == 0 {
			return perr(field(loc, "services"), "needs at least one service")
		}
		for _, name := range append([]string{t.Scope}, t.Services...) {
			if !logSignShape.MatchString(name) {
				return perr(loc, "%q must match %s", name, logSignShape)
			}
		}
		for _, name := range t.Services {
			if client, ok := whose[name]; ok && client != t.Client {
				return perr(field(loc, "services"), "%q is also a service of %q", name, client)
			}
			whose[name] = t.Client
		}
		if err := checkSources(field(loc, "sources"), t.Sources); err != nil {
			return err
		}
	}
	return nil
}

func (b *Bundle) validateHosts() error {
	seen := map[string]bool{}
	for i := range b.AIHosts {
		h := &b.AIHosts[i]
		loc := at("ai_hosts", i)
		if err := checkHost(field(loc, "host"), h.Host); err != nil {
			return err
		}
		if seen[h.Host] {
			return perr(field(loc, "host"), "%q is listed twice", h.Host)
		}
		seen[h.Host] = true
		if !providerShape.MatchString(h.Provider) {
			return perr(field(loc, "provider"), "%q must match %s", h.Provider, providerShape)
		}
		if err := checkSources(field(loc, "sources"), h.Sources); err != nil {
			return err
		}
		if !strings.Contains(h.Host, "*") {
			b.hosts[h.Host] = h
			continue
		}
		re := "^" + strings.ReplaceAll(regexp.QuoteMeta(h.Host), `\*`, "[a-z0-9-]+") + "$"
		b.hostPatterns = append(b.hostPatterns, hostRule{re: regexp.MustCompile(re), host: h})
	}
	return nil
}

func checkHost(loc, h string) error {
	if len(h) < 1 || len(h) > 253 || h != strings.ToLower(h) {
		return perr(loc, "must be a lowercase host of 1 to 253 characters")
	}
	if strings.Count(h, "*") > 1 {
		return perr(loc, "may hold at most one *")
	}
	labels := strings.Split(h, ".")
	for i, l := range labels {
		if !hostLabel.MatchString(l) {
			return perr(loc, "%q is not a host label of a-z, 0-9, - and *", l)
		}
		if strings.Contains(l, "*") && i >= len(labels)-2 {
			return perr(loc, "a * may not sit in the last two labels")
		}
	}
	return nil
}

func (b *Bundle) validatePrograms(productIDs map[string]bool) error {
	ids := map[string]bool{}
	owner := map[string]string{}
	for i := range b.EnforcementPrograms {
		e := &b.EnforcementPrograms[i]
		loc := at("enforcement_programs", i)
		if err := checkID(field(loc, "id"), e.ID); err != nil {
			return err
		}
		if ids[e.ID] {
			return perr(field(loc, "id"), "%q is used by an earlier entry", e.ID)
		}
		ids[e.ID] = true
		if err := checkLabel(field(loc, "name"), e.Name, true); err != nil {
			return err
		}
		if err := checkLabel(field(loc, "vendor"), e.Vendor, false); err != nil {
			return err
		}
		if n := len(e.Programs) + len(e.Scripts); n < 1 || n > 8 {
			return perr(loc, "needs 1 to 8 programs and scripts")
		}
		for j, p := range e.Programs {
			l := at(field(loc, "programs"), j)
			if !programShape.MatchString(p) {
				return perr(l, "%q must match %s", p, programShape)
			}
			if other, ok := owner[p]; ok {
				return perr(l, "%q is already listed by %q", p, other)
			}
			owner[p] = e.ID
			b.programs[p] = e
		}
		for j, p := range e.Scripts {
			l := at(field(loc, "scripts"), j)
			if err := checkPathTemplate(l, p, "project"); err != nil {
				return err
			}
			if !strings.Contains(p, "/") || strings.Contains(p, "*") {
				return perr(l, "must name a folder and a file, without *")
			}
			key := strings.ToLower(p)
			if other, ok := owner[key]; ok {
				return perr(l, "%q is already listed by %q", p, other)
			}
			owner[key] = e.ID
		}
		for j, a := range e.Agents {
			if !productIDs[a] {
				return perr(at(field(loc, "agents"), j), "%q is not a product id", a)
			}
		}
		if err := checkSources(field(loc, "sources"), e.Sources); err != nil {
			return err
		}
	}
	return nil
}

func (b *Bundle) validateToolkits(productIDs map[string]bool) error {
	seen := map[string]bool{}
	for i := range b.PolicyToolkits {
		k := &b.PolicyToolkits[i]
		loc := at("policy_toolkits", i)
		if err := checkEnum(field(loc, "mechanism"), k.Mechanism, toolkitMechanisms...); err != nil {
			return err
		}
		if seen[k.Mechanism] {
			return perr(field(loc, "mechanism"), "%q is used by an earlier toolkit", k.Mechanism)
		}
		seen[k.Mechanism] = true
		fw, ok := b.FrameworkByID(k.Framework)
		if !ok {
			return perr(field(loc, "framework"), "%q is not a framework id", k.Framework)
		}
		if len(k.Calls)+len(k.Policies)+len(k.Clients) == 0 {
			return perr(loc, "needs at least one call, policy or client")
		}
		for j := range k.Calls {
			if err := validateToolkitCall(at(field(loc, "calls"), j), &k.Calls[j], fw); err != nil {
				return err
			}
		}
		for j := range k.Policies {
			if err := validateToolkitPolicy(at(field(loc, "policies"), j), &k.Policies[j]); err != nil {
				return err
			}
		}
		clients := map[string]bool{}
		for j := range k.Clients {
			c := &k.Clients[j]
			l := at(field(loc, "clients"), j)
			if !productIDs[c.Client] {
				return perr(field(l, "client"), "%q is not a product id", c.Client)
			}
			if clients[c.Client] {
				return perr(field(l, "client"), "%q is listed twice", c.Client)
			}
			clients[c.Client] = true
			if err := b.validateToolkitClient(l, c); err != nil {
				return err
			}
		}
	}
	return nil
}

func validateToolkitCall(loc string, c *ToolkitCall, fw *Framework) error {
	if err := checkEnum(field(loc, "language"), c.Language, importLanguages...); err != nil {
		return err
	}
	// A call counts only in a file that imports the toolkit.
	if len(fw.Imports[c.Language]) == 0 {
		return perr(field(loc, "language"), "framework %q has no %s import", fw.ID, c.Language)
	}
	if err := checkEnum(field(loc, "effect"), c.Effect, EffectBlocks, EffectDecides, EffectLogs); err != nil {
		return err
	}
	re, err := compilePattern(field(loc, "pattern"), c.Pattern)
	if err != nil {
		return err
	}
	c.re = re
	return checkSources(field(loc, "sources"), c.Sources)
}

func validateToolkitPolicy(loc string, p *ToolkitPolicy) error {
	if !ownerKeyShape.MatchString(p.Key) {
		return perr(field(loc, "key"), "%q must match %s", p.Key, ownerKeyShape)
	}
	for j, v := range p.Values {
		if err := checkLabel(at(field(loc, "values"), j), v, true); err != nil {
			return err
		}
	}
	rules := []struct {
		name string
		set  bool
	}{
		{"default_key", p.DefaultKey != ""}, {"action_keys", len(p.ActionKeys) > 0}, {"passes", len(p.Passes) > 0},
	}
	for _, r := range rules {
		switch {
		case p.RulesKey == "" && r.set:
			return perr(field(loc, "rules_key"), "is needed to read %s", r.name)
		case p.RulesKey != "" && !r.set:
			return perr(field(loc, r.name), "is needed to read the rules")
		}
	}
	return checkSources(field(loc, "sources"), p.Sources)
}

func (b *Bundle) validateToolkitClient(loc string, c *ToolkitClient) error {
	if c.Program == "" && c.Plugin == "" {
		return perr(loc, "needs a program or a plugin")
	}
	if c.Program != "" && !slices.ContainsFunc(b.EnforcementPrograms, func(e EnforcementProgram) bool { return e.ID == c.Program }) {
		return perr(field(loc, "program"), "%q is not the id of an enforcement program", c.Program)
	}
	if c.Plugin != "" && !pluginShape.MatchString(c.Plugin) {
		return perr(field(loc, "plugin"), "%q must match %s", c.Plugin, pluginShape)
	}
	if c.Policy != "" {
		if err := checkPathTemplate(field(loc, "policy"), c.Policy, "user"); err != nil {
			return err
		}
	}
	if c.PolicyEnv != "" && !envShape.MatchString(c.PolicyEnv) {
		return perr(field(loc, "policy_env"), "%q must match %s", c.PolicyEnv, envShape)
	}
	if c.ModeKey != "" && len(c.LogModes) == 0 {
		return perr(field(loc, "log_modes"), "is needed to read the mode")
	}
	if len(c.LogModes) > 0 && !ownerKeyShape.MatchString(c.ModeKey) {
		return perr(field(loc, "mode_key"), "%q must match %s", c.ModeKey, ownerKeyShape)
	}
	return checkSources(field(loc, "sources"), c.Sources)
}

func (b *Bundle) validateCorrelation() error {
	c := &b.Correlation
	for i, v := range c.JunkValues {
		l := at("correlation.junk_values", i)
		if err := checkLabel(l, v, true); err != nil {
			return err
		}
		key := strings.ToLower(strings.TrimSpace(v))
		if b.junk[key] {
			return perr(l, "%q repeats an earlier value", v)
		}
		b.junk[key] = true
	}
	if c.KeyCap < 1 || c.KeyCap > 1000 {
		return perr("correlation.key_cap", "%d is not 1 to 1000", c.KeyCap)
	}
	return nil
}

func (b *Bundle) validateOwnerFields() error {
	ids := map[string]bool{}
	for i := range b.OwnerFields {
		o := &b.OwnerFields[i]
		loc := at("owner_fields", i)
		if err := checkID(field(loc, "id"), o.ID); err != nil {
			return err
		}
		if ids[o.ID] {
			return perr(field(loc, "id"), "%q is used by an earlier entry", o.ID)
		}
		ids[o.ID] = true
		if len(o.Files) < 1 || len(o.Files) > 4 {
			return perr(field(loc, "files"), "needs 1 to 4 files")
		}
		for j, f := range o.Files {
			if err := checkPathTemplate(at(field(loc, "files"), j), f, "user"); err != nil {
				return err
			}
		}
		if err := checkEnum(field(loc, "format"), o.Format, "gitconfig"); err != nil {
			return err
		}
		if !ownerKeyShape.MatchString(o.Key) {
			return perr(field(loc, "key"), "%q must match %s", o.Key, ownerKeyShape)
		}
		if err := checkSources(field(loc, "sources"), o.Sources); err != nil {
			return err
		}
	}
	return nil
}
