package signatures

import (
	"slices"
	"strings"
)

// Row kinds a scanner can ask about.
const (
	RowNPM       = "npm"
	RowPython    = "python"
	RowBrew      = "brew"
	RowPackage   = "package"
	RowSnap      = "snap"
	RowFlatpak   = "flatpak"
	RowExtension = "extension"
	RowJetBrains = "jetbrains"
	RowBrowser   = "browser"
	RowMacApp    = "mac_app"
	RowWinApp    = "win_app"
	RowMSIX      = "msix"
	RowProcess   = "process"
	RowFile      = "file"
	RowConfig    = "config"
)

// Row is one thing a scanner found on a machine.
type Row struct {
	Kind           string `json:"kind"`
	Name           string `json:"name"`
	Publisher      string `json:"publisher"`
	Version        string `json:"version"`
	Path           string `json:"path"`
	ProductVersion string `json:"product_version"`
}

// Match is the product a row belongs to and the version read for it.
type Match struct {
	Product *Product
	Version string
}

// exactField maps a row kind to the name of its exact-name index.
var exactField = map[string]string{
	RowNPM:       "npm",
	RowPython:    "python",
	RowBrew:      "brew",
	RowPackage:   "packages",
	RowSnap:      "snap",
	RowFlatpak:   "flatpak",
	RowExtension: "extensions",
	RowJetBrains: "jetbrains",
	RowBrowser:   "browser",
	RowMacApp:    "mac_apps",
	RowMSIX:      "msix",
}

// Match finds the product a row belongs to. The first candidate wins. A process
// name that several products list, seen at a path no pattern knows, matches
// nothing.
func (b *Bundle) Match(r Row) (Match, bool) {
	c := b.candidates(r)
	if len(c) == 0 {
		return Match{}, false
	}
	return c[0], true
}

// candidates returns every product that matches at the rule tier Match
// decides on, in bundle order.
func (b *Bundle) candidates(r Row) []Match {
	if r.Name == "" && r.Path == "" {
		return nil
	}
	if f, ok := exactField[r.Kind]; ok {
		if r.Name == "" {
			return nil
		}
		name := normName(f, r.Name)
		p := b.exact[f][name]
		if p == nil && r.Kind == RowBrew {
			// Homebrew names a release channel or a version after an @:
			// claude-code@latest is Claude Code.
			base, _, _ := strings.Cut(name, "@")
			p = b.exact[f][base]
		}
		if p != nil {
			return []Match{{Product: p, Version: r.Version}}
		}
		return nil
	}
	switch r.Kind {
	case RowWinApp:
		return b.winAppCandidates(r)
	case RowProcess:
		if c := b.pathCandidates(r); len(c) > 0 {
			return c
		}
		return b.processNameCandidates(r)
	case RowFile:
		return b.pathCandidates(r)
	case RowConfig:
		if r.Path == "" {
			return nil
		}
		path := strings.ToLower(r.Path)
		var out []Match
		for i := range b.Products {
			p := &b.Products[i]
			for _, c := range p.Configs {
				if strings.HasSuffix(path, strings.ToLower(c)) {
					out = append(out, Match{Product: p})
					break
				}
			}
		}
		return out
	}
	return nil
}

func (b *Bundle) winAppCandidates(r Row) []Match {
	if r.Name == "" {
		return nil
	}
	publisher := strings.ToLower(r.Publisher)
	var out []Match
	for i := range b.Products {
		p := &b.Products[i]
		for _, w := range p.winApps {
			if w.name.MatchString(r.Name) && strings.HasPrefix(publisher, w.publisher) {
				out = append(out, Match{Product: p, Version: r.Version})
				break
			}
		}
	}
	return out
}

// pathCandidates tests the row's path against every product's patterns.
func (b *Bundle) pathCandidates(r Row) []Match {
	if r.Path == "" {
		return nil
	}
	var out []Match
	for i := range b.Products {
		p := &b.Products[i]
		for _, re := range p.paths {
			m := re.FindStringSubmatch(r.Path)
			if m == nil {
				continue
			}
			v := ""
			if len(m) > 1 {
				v = m[1]
			}
			if v == "" {
				v = productVersion(p, r)
			}
			out = append(out, Match{Product: p, Version: v})
			break
		}
	}
	return out
}

// processNameCandidates is tier 2: the process name, only when exactly one
// product lists it.
func (b *Bundle) processNameCandidates(r Row) []Match {
	name := baseProgram(r.Name)
	if name == "" {
		name = baseProgram(r.Path)
	}
	if name == "" {
		return nil
	}
	list := b.processes[name]
	if len(list) != 1 {
		return nil
	}
	return []Match{{Product: list[0], Version: productVersion(list[0], r)}}
}

func productVersion(p *Product, r Row) string {
	if p.NoProductVersion {
		return ""
	}
	return r.ProductVersion
}

// baseProgram is the lowercase base name after the last / or \, without .exe.
func baseProgram(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.LastIndexAny(s, `/\`); i >= 0 {
		s = s[i+1:]
	}
	s = strings.ToLower(s)
	return strings.TrimSuffix(s, ".exe")
}

// NormalizePath turns backslashes into slashes and, when the path is inside
// home (compared without regard to case), replaces that part with ~.
func NormalizePath(path, home string) string {
	p := strings.ReplaceAll(path, `\`, "/")
	h := strings.TrimRight(strings.ReplaceAll(home, `\`, "/"), "/")
	if h == "" {
		return p
	}
	if len(p) >= len(h) && strings.EqualFold(p[:len(h)], h) && (len(p) == len(h) || p[len(h)] == '/') {
		return "~" + p[len(h):]
	}
	return p
}

// Grant is what an identity connector knows about an agent a person authorized.
type Grant struct {
	Provider, ClientID, Name string
}

// GrantMatch is the personal agent a grant belongs to.
type GrantMatch struct {
	Agent      *PersonalAgent
	Confidence int
	By         string
}

// How a grant was matched.
const (
	GrantByClientID = "client_id"
	GrantByName     = "name"
	GrantByWord     = "word"
)

// MatchGrant matches by client id (95), then name (85), then a word that only
// one agent has (70).
func (b *Bundle) MatchGrant(g Grant) (GrantMatch, bool) {
	if g.ClientID != "" {
		if a := b.grantIDs[strings.ToLower(strings.TrimSpace(g.Provider))][strings.ToLower(g.ClientID)]; a != nil {
			return GrantMatch{Agent: a, Confidence: 95, By: GrantByClientID}, true
		}
	}
	name := normPersonName(g.Name)
	if name == "" {
		return GrantMatch{}, false
	}
	if a := b.grantNames[name]; a != nil {
		return GrantMatch{Agent: a, Confidence: 85, By: GrantByName}, true
	}
	words := strings.FieldsFunc(name, func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < '0' || r > '9')
	})
	var found *PersonalAgent
	for i := range b.PersonalAgents {
		a := &b.PersonalAgents[i]
		if !hasAnyWord(a.Words, words) {
			continue
		}
		if found != nil {
			return GrantMatch{}, false
		}
		found = a
	}
	if found == nil {
		return GrantMatch{}, false
	}
	return GrantMatch{Agent: found, Confidence: 70, By: GrantByWord}, true
}

func hasAnyWord(have, words []string) bool {
	for _, h := range have {
		if slices.Contains(words, h) {
			return true
		}
	}
	return false
}

// LogMatch is the client that wrote a log record.
type LogMatch struct {
	Product *Product
	Reader  string
	// Event is the event's name, without what the names of all the client's events
	// begin with.
	Event string
}

// MatchLogRecord finds the client that wrote a log record, by the name of its
// logger, which OpenTelemetry calls the scope, or by that of the event.
func (b *Bundle) MatchLogRecord(scope, event string) (LogMatch, bool) {
	if b == nil {
		return LogMatch{}, false
	}
	for i := range b.LogRecords {
		l := &b.LogRecords[i]
		name, its := strings.CutPrefix(event, l.Event)
		if its && l.Event != "" || l.Scope != "" && strings.HasPrefix(scope, l.Scope) {
			return LogMatch{Product: l.product, Reader: l.Reader, Event: name}, true
		}
	}
	return LogMatch{}, false
}

// MatchTracer finds the client that writes spans with the tracer of this name, from a
// service of this name.
func (b *Bundle) MatchTracer(scope, service string) (*Product, bool) {
	if b == nil {
		return nil, false
	}
	for i := range b.Tracers {
		if t := &b.Tracers[i]; t.Scope == scope && slices.Contains(t.Services, service) {
			return t.product, true
		}
	}
	return nil, false
}

// MatchService finds the client that gives its service this name. A service of that
// name can also be another program's, so it takes more than the name to know the client.
func (b *Bundle) MatchService(name string) (*Product, bool) {
	if b == nil {
		return nil, false
	}
	for i := range b.Tracers {
		if t := &b.Tracers[i]; slices.Contains(t.Services, name) {
			return t.product, true
		}
	}
	return nil, false
}

// OwnService tells whether a service of this name can be the client p itself. An agent
// that a company builds with the client has another name. Any name can be the client's
// when the data does not say how it names its service.
func (b *Bundle) OwnService(p *Product, name string) bool {
	if b == nil {
		return true
	}
	known := false
	for i := range b.Tracers {
		if t := &b.Tracers[i]; t.product == p {
			if slices.Contains(t.Services, name) {
				return true
			}
			known = true
		}
	}
	return !known
}

// ProductByID returns the product with this id.
func (b *Bundle) ProductByID(id string) (*Product, bool) {
	for i := range b.Products {
		if b.Products[i].ID == id {
			return &b.Products[i], true
		}
	}
	return nil, false
}

// FrameworkByID returns the framework with this id.
func (b *Bundle) FrameworkByID(id string) (*Framework, bool) {
	for i := range b.Frameworks {
		if b.Frameworks[i].ID == id {
			return &b.Frameworks[i], true
		}
	}
	return nil, false
}

// PersonalAgentForProduct returns the personal agent that lists the product as
// one of its lead signatures.
func (b *Bundle) PersonalAgentForProduct(productID string) (*PersonalAgent, bool) {
	a := b.leads[productID]
	return a, a != nil
}

// FrameworkByPackage finds a framework by its package name in one ecosystem
// (npm, pypi, go, maven or nuget).
func (b *Bundle) FrameworkByPackage(ecosystem, name string) (*Framework, bool) {
	f := b.packages[ecosystem][packageKey(ecosystem, name)]
	return f, f != nil
}

// maxImportLine is how much of a source line is read for import patterns.
const maxImportLine = 4096

// FrameworkByImport finds the first framework with an import pattern for the
// language that matches the line. Only the first 4096 bytes are read.
func (b *Bundle) FrameworkByImport(language, line string) (*Framework, bool) {
	if len(line) > maxImportLine {
		line = line[:maxImportLine]
	}
	for i := range b.Frameworks {
		f := &b.Frameworks[i]
		for _, re := range f.imports[language] {
			if re.MatchString(line) {
				return f, true
			}
		}
	}
	return nil, false
}

// actionName is the name an action has in a step's uses value: owner/repo, or
// owner/repo/path for an action in a folder of its repo, in lowercase and
// without the ref. It is empty for an action of the repo itself (./x), a
// container image (docker://x) and anything else that is not such a name.
func actionName(uses string) string {
	name, _, _ := strings.Cut(strings.TrimSpace(uses), "@")
	if strings.HasPrefix(name, ".") || strings.Contains(name, ":") {
		return ""
	}
	// GitHub reads either slash and skips empty parts.
	parts := strings.FieldsFunc(name, func(r rune) bool { return r == '/' || r == '\\' })
	if len(parts) < 2 {
		return ""
	}
	return strings.ToLower(strings.Join(parts, "/"))
}

// ActionMatch is the agent that the action of a workflow step starts.
type ActionMatch struct {
	Agent *WorkflowAction
	// Action is the action as the bundle writes it, such as owner/repo.
	Action string
	// Ref is the tag, branch or commit the step names, or empty.
	Ref string
}

// MatchAction finds the agent that a workflow step starts. uses is the step's
// uses value; its ref does not count. The caller checks the entry's Job.
func (b *Bundle) MatchAction(uses string) (ActionMatch, bool) {
	m, ok := b.actions[actionName(uses)]
	if !ok {
		return ActionMatch{}, false
	}
	_, m.Ref, _ = strings.Cut(strings.TrimSpace(uses), "@")
	return m, true
}

// AIHostFor finds the AI provider host entry for a host name.
func (b *Bundle) AIHostFor(host string) (*AIHost, bool) {
	h := strings.TrimRight(strings.ToLower(strings.TrimSpace(host)), ".")
	if h == "" {
		return nil, false
	}
	if a := b.hosts[h]; a != nil {
		return a, true
	}
	for _, r := range b.hostPatterns {
		if r.re.MatchString(h) {
			return r.host, true
		}
	}
	return nil, false
}

// EnforcementProgramFor finds the enforcement program a hook command runs.
func (b *Bundle) EnforcementProgramFor(command string) (*EnforcementProgram, bool) {
	words := splitCommand(command)
	for len(words) > 0 && isAssignment(words[0]) {
		words = words[1:]
	}
	if len(words) == 0 {
		return nil, false
	}
	prog := baseProgram(words[0])
	switch prog {
	case "node":
		// node runs the first word after its own flags.
		for _, w := range words[1:] {
			if !strings.HasPrefix(w, "-") {
				return b.programByScript(w)
			}
		}
		return nil, false
	case "npx", "bunx", "pnpx", "uvx":
		prog = ""
		for _, w := range words[1:] {
			if w == "" || strings.HasPrefix(w, "-") {
				continue
			}
			if i := strings.IndexByte(w[1:], '@'); i >= 0 {
				w = w[:i+1]
			}
			prog = strings.ToLower(w)
			break
		}
	}
	if prog == "" {
		return nil, false
	}
	if e := b.programs[prog]; e != nil {
		return e, true
	}
	return b.programByScript(words[0])
}

// programByScript finds the enforcement program that the script at path is. A
// script is known by the end of its path, compared without regard to case or
// slash direction.
func (b *Bundle) programByScript(path string) (*EnforcementProgram, bool) {
	p := "/" + strings.ToLower(strings.ReplaceAll(path, `\`, "/"))
	for i := range b.EnforcementPrograms {
		for _, end := range b.EnforcementPrograms[i].Scripts {
			if strings.HasSuffix(p, "/"+strings.ToLower(end)) {
				return &b.EnforcementPrograms[i], true
			}
		}
	}
	return nil, false
}

// ToolkitForFramework returns the policy toolkit that a framework entry is.
func (b *Bundle) ToolkitForFramework(id string) (*PolicyToolkit, bool) {
	for i := range b.PolicyToolkits {
		if b.PolicyToolkits[i].Framework == id {
			return &b.PolicyToolkits[i], true
		}
	}
	return nil, false
}

// Effects lists, in order and once each, what the toolkit's calls on one line of
// code do. The caller gives lines of files that import the toolkit. Only the first
// 4096 bytes are read.
func (k *PolicyToolkit) Effects(language, line string) []string {
	if len(line) > maxImportLine {
		line = line[:maxImportLine]
	}
	var out []string
	for i := range k.Calls {
		c := &k.Calls[i]
		if c.Language == language && !slices.Contains(out, c.Effect) && c.re.MatchString(line) {
			out = append(out, c.Effect)
		}
	}
	slices.Sort(out)
	return out
}

// Client returns how the toolkit runs in one coding agent.
func (k *PolicyToolkit) Client(productID string) (*ToolkitClient, bool) {
	for i := range k.Clients {
		if k.Clients[i].Client == productID {
			return &k.Clients[i], true
		}
	}
	return nil, false
}

// isAssignment reports whether a word looks like NAME=value.
func isAssignment(w string) bool {
	i := strings.IndexByte(w, '=')
	if i <= 0 {
		return false
	}
	for j := range i {
		c := w[j]
		ok := c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || (j > 0 && c >= '0' && c <= '9')
		if !ok {
			return false
		}
	}
	return true
}

// splitCommand splits a command line into words. Single and double quotes
// group, are removed, and quoted parts join their word. There are no escapes,
// so Windows paths keep their backslashes.
func splitCommand(s string) []string {
	var words []string
	var cur strings.Builder
	in := false
	var quote rune
	for _, r := range s {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
		case r == '\'' || r == '"':
			quote = r
			in = true
		case r == ' ' || r == '\t' || r == '\n' || r == '\r':
			if in {
				words = append(words, cur.String())
				cur.Reset()
				in = false
			}
		default:
			cur.WriteRune(r)
			in = true
		}
	}
	if in {
		words = append(words, cur.String())
	}
	return words
}

// IsJunkDeviceValue reports whether a serial or id is a placeholder that
// must not be used to tell machines apart.
func (b *Bundle) IsJunkDeviceValue(v string) bool {
	return b.junk[strings.ToLower(strings.TrimSpace(v))]
}

// KeyCap is the most records one correlation key may join. A key that would
// join more becomes a link only.
func (b *Bundle) KeyCap() int { return b.Correlation.KeyCap }
