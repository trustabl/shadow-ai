package signatures

import (
	"bytes"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// fixtures is testdata/rows.json: rows as a reader sees them on a real
// machine, each with the one entry it must resolve to.
type fixtures struct {
	Products []struct {
		Row     Row    `json:"row"`
		Want    string `json:"want"`
		Version string `json:"version"`
	} `json:"products"`
	Negative []Row `json:"negative"`
	Grants   []struct {
		Grant struct {
			Provider string `json:"provider"`
			ClientID string `json:"client_id"`
			Name     string `json:"name"`
		} `json:"grant"`
		Want string `json:"want"`
		By   string `json:"by"`
	} `json:"grants"`
	FrameworkPackages []struct {
		Ecosystem string `json:"ecosystem"`
		Name      string `json:"name"`
		Want      string `json:"want"`
	} `json:"framework_packages"`
	FrameworkImports []struct {
		Language string `json:"language"`
		Line     string `json:"line"`
		Want     string `json:"want"`
	} `json:"framework_imports"`
	AIHosts []struct {
		Host string `json:"host"`
		Want string `json:"want"`
	} `json:"ai_hosts"`
	HookCommands []struct {
		Command string `json:"command"`
		Want    string `json:"want"`
	} `json:"hook_commands"`
	// NegativeImports are lines no framework may claim, such as a local
	// package that shares a framework's module name.
	NegativeImports []struct {
		Language string `json:"language"`
		Line     string `json:"line"`
	} `json:"negative_imports"`
	// NegativePackages are packages no framework may claim, such as a command
	// line tool whose name is close to a framework's.
	NegativePackages []struct {
		Ecosystem string `json:"ecosystem"`
		Name      string `json:"name"`
	} `json:"negative_packages"`
	// WorkflowSteps are uses values of workflow steps, as people write them.
	WorkflowSteps []struct {
		Uses string `json:"uses"`
		Want string `json:"want"`
	} `json:"workflow_steps"`
	// NegativeWorkflowSteps are uses values no workflow action may claim, such as
	// a helper action in the same repo as a listed one.
	NegativeWorkflowSteps []string `json:"negative_workflow_steps"`
	// ToolkitCalls are lines of code that call a policy toolkit, as its documents
	// or its source write them, with what the calls do. Lines with no effect call
	// it for something else, or only look like a call.
	ToolkitCalls []struct {
		Mechanism string   `json:"mechanism"`
		Language  string   `json:"language"`
		Effect    string   `json:"effect"`
		Lines     []string `json:"lines"`
	} `json:"toolkit_calls"`
}

func loadData(t *testing.T) (*Bundle, fixtures) {
	t.Helper()
	b, err := Embedded()
	if err != nil {
		t.Fatalf("embedded bundle: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join("testdata", "rows.json"))
	if err != nil {
		t.Fatal(err)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var f fixtures
	if err := dec.Decode(&f); err != nil {
		t.Fatalf("rows.json: %v", err)
	}
	return b, f
}

func TestData_EveryEntryNamesASource(t *testing.T) {
	b, _ := loadData(t)
	check := func(what string, sources []string) {
		t.Helper()
		if len(sources) == 0 {
			t.Errorf("%s names no source", what)
		}
		for _, s := range sources {
			if !strings.HasPrefix(s, "https://") {
				t.Errorf("%s: source %q is not https", what, s)
			}
		}
	}
	for _, p := range b.Products {
		check("product "+p.ID, p.Sources)
		for i, l := range p.Layouts {
			check("product "+p.ID+" layout "+strconv.Itoa(i), l.Sources)
		}
	}
	for _, a := range b.PersonalAgents {
		check("personal agent "+a.ID, a.Sources)
	}
	for _, fw := range b.Frameworks {
		check("framework "+fw.ID, fw.Sources)
	}
	for _, a := range b.WorkflowActions {
		check("workflow action "+a.ID, a.Sources)
	}
	for _, s := range b.SecretTypes {
		check("secret type "+s.Type, s.Sources)
	}
	for i, c := range b.MCPConfigs {
		check("mcp config "+strconv.Itoa(i)+" ("+c.Path+")", c.Sources)
	}
	for _, h := range b.AIHosts {
		check("ai host "+h.Host, h.Sources)
	}
	for _, e := range b.EnforcementPrograms {
		check("enforcement program "+e.ID, e.Sources)
	}
	for _, k := range b.PolicyToolkits {
		for i, c := range k.Calls {
			check("toolkit "+k.Mechanism+" call "+strconv.Itoa(i), c.Sources)
		}
		for i, p := range k.Policies {
			check("toolkit "+k.Mechanism+" policy "+strconv.Itoa(i), p.Sources)
		}
		for _, c := range k.Clients {
			check("toolkit "+k.Mechanism+" client "+c.Client, c.Sources)
		}
	}
	for _, o := range b.OwnerFields {
		check("owner field "+o.ID, o.Sources)
	}
	for _, l := range b.LogRecords {
		check("log records of "+l.Client, l.Sources)
	}
}

func TestData_EveryPatternCompiles(t *testing.T) {
	b, _ := loadData(t)
	compile := func(what, p string) {
		t.Helper()
		if _, err := regexp.Compile("(?i)" + p); err != nil {
			t.Errorf("%s: %q: %v", what, p, err)
		}
	}
	for _, p := range b.Products {
		for _, pat := range p.Paths {
			compile(p.ID+" paths", pat)
		}
		for _, w := range p.WinApps {
			compile(p.ID+" win_apps", w.Name)
		}
	}
	for _, fw := range b.Frameworks {
		for lang, pats := range fw.Imports {
			for _, pat := range pats {
				compile(fw.ID+" imports "+lang, pat)
			}
		}
	}
	for _, k := range b.PolicyToolkits {
		for _, c := range k.Calls {
			compile(k.Mechanism+" calls "+c.Language, c.Pattern)
		}
	}
}

func TestData_EveryEntryMatchesAFixtureRow(t *testing.T) {
	b, f := loadData(t)

	matched := map[string]bool{}
	for _, fx := range f.Products {
		if m, ok := b.Match(fx.Row); ok && m.Product.ID == fx.Want {
			matched[fx.Want] = true
		}
	}
	for _, p := range b.Products {
		if !matched[p.ID] {
			t.Errorf("product %s matches no fixture row", p.ID)
		}
	}

	agents := map[string]bool{}
	for _, fx := range f.Grants {
		g := Grant{Provider: fx.Grant.Provider, ClientID: fx.Grant.ClientID, Name: fx.Grant.Name}
		if m, ok := b.MatchGrant(g); ok && m.Agent.ID == fx.Want {
			agents[fx.Want] = true
		}
	}
	// An agent known to the connectors by id, name or word needs a grant
	// fixture. One known only through its lead products is reached through
	// them, and those have fixture rows of their own.
	for _, a := range b.PersonalAgents {
		byGrant := len(a.ClientIDs) > 0 || len(a.Names) > 0 || len(a.Words) > 0
		switch {
		case byGrant && !agents[a.ID]:
			t.Errorf("personal agent %s matches no grant fixture", a.ID)
		case !byGrant && len(a.LeadSignatures) == 0:
			t.Errorf("personal agent %s has no lead product, client id, name or word", a.ID)
		}
	}

	frameworks := map[string]bool{}
	for _, fx := range f.FrameworkPackages {
		if fw, ok := b.FrameworkByPackage(fx.Ecosystem, fx.Name); ok && fw.ID == fx.Want {
			frameworks[fx.Want] = true
		}
	}
	for _, fx := range f.FrameworkImports {
		if fw, ok := b.FrameworkByImport(fx.Language, fx.Line); ok && fw.ID == fx.Want {
			frameworks[fx.Want] = true
		}
	}
	for _, fw := range b.Frameworks {
		if !frameworks[fw.ID] {
			t.Errorf("framework %s matches no fixture", fw.ID)
		}
	}

	// Every listed action needs a step of its own, not only every entry.
	steps := map[string]bool{}
	for _, fx := range f.WorkflowSteps {
		if m, ok := b.MatchAction(fx.Uses); ok && m.Agent.ID == fx.Want {
			steps[actionName(fx.Uses)] = true
		}
	}
	for _, a := range b.WorkflowActions {
		for _, name := range a.Actions {
			if !steps[actionName(name)] {
				t.Errorf("workflow action %s: %s matches no fixture step", a.ID, name)
			}
		}
	}

	hosts := map[string]bool{}
	for _, fx := range f.AIHosts {
		if h, ok := b.AIHostFor(fx.Host); ok && h.Host == fx.Want {
			hosts[fx.Want] = true
		}
	}
	for _, h := range b.AIHosts {
		if !hosts[h.Host] {
			t.Errorf("ai host %s matches no fixture", h.Host)
		}
	}

	programs := map[string]bool{}
	for _, fx := range f.HookCommands {
		if e, ok := b.EnforcementProgramFor(fx.Command); ok && e.ID == fx.Want {
			programs[fx.Want] = true
		}
	}
	for _, e := range b.EnforcementPrograms {
		if !programs[e.ID] {
			t.Errorf("enforcement program %s matches no fixture", e.ID)
		}
	}

	// Every pattern, not only every entry, must match something real: a
	// pattern that compiles and never matches is a silent gap.
	for _, p := range b.Products {
		for _, pat := range p.Paths {
			re := regexp.MustCompile("(?i)" + pat)
			found := false
			for _, fx := range f.Products {
				if fx.Want == p.ID && re.MatchString(fx.Row.Path) {
					found = true
				}
			}
			if !found {
				t.Errorf("product %s: path pattern %q matches no fixture row", p.ID, pat)
			}
		}
		for _, w := range p.WinApps {
			re := regexp.MustCompile("(?i)" + w.Name)
			found := false
			for _, fx := range f.Products {
				if fx.Want == p.ID && fx.Row.Kind == RowWinApp && re.MatchString(fx.Row.Name) {
					found = true
				}
			}
			if !found {
				t.Errorf("product %s: win_apps pattern %q matches no fixture row", p.ID, w.Name)
			}
		}
	}
	for _, fw := range b.Frameworks {
		for lang, pats := range fw.Imports {
			for _, pat := range pats {
				re := regexp.MustCompile("(?i)" + pat)
				found := false
				for _, fx := range f.FrameworkImports {
					if fx.Want == fw.ID && fx.Language == lang && re.MatchString(fx.Line) {
						found = true
					}
				}
				if !found {
					t.Errorf("framework %s: %s import pattern %q matches no fixture line", fw.ID, lang, pat)
				}
			}
		}
	}
}

// Every call pattern matches a line from the toolkit's documents or source, and
// every such line has just the effects its fixture names.
func TestData_ToolkitCalls(t *testing.T) {
	b, f := loadData(t)
	for _, k := range b.PolicyToolkits {
		for _, c := range k.Calls {
			re := regexp.MustCompile("(?i)" + c.Pattern)
			found := false
			for _, fx := range f.ToolkitCalls {
				if fx.Mechanism == k.Mechanism && fx.Language == c.Language && slices.Contains(strings.Fields(fx.Effect), c.Effect) {
					found = found || slices.ContainsFunc(fx.Lines, re.MatchString)
				}
			}
			if !found {
				t.Errorf("toolkit %s: %s call %q matches no fixture line", k.Mechanism, c.Language, c.Pattern)
			}
		}
		for _, fx := range f.ToolkitCalls {
			if fx.Mechanism != k.Mechanism {
				continue
			}
			for _, line := range fx.Lines {
				if got := strings.Join(k.Effects(fx.Language, line), " "); got != fx.Effect {
					t.Errorf("toolkit %s: %s line %q: effects %q, want %q", k.Mechanism, fx.Language, line, got, fx.Effect)
				}
			}
		}
	}
}

// AGT is known as a control by its own calls, policies and clients. That a
// framework could be held by it is a different list, and neither follows from the
// other.
func TestData_GovernanceToolkit(t *testing.T) {
	b, _ := loadData(t)
	k, ok := b.ToolkitForFramework("agent-governance-toolkit")
	if !ok || k.Mechanism != "agt" {
		t.Fatalf("no toolkit for the framework entry: %+v %v", k, ok)
	}
	fw, _ := b.FrameworkByID(k.Framework)
	if len(fw.Enforcement) != 0 {
		t.Errorf("the toolkit itself reads as something that could be held: %v", fw.Enforcement)
	}
	c, ok := k.Client("claude")
	if !ok {
		t.Fatal("no entry for claude")
	}
	if e, ok := b.EnforcementProgramFor("node /opt/agent-governance-claude-code/hooks/pre-tool-use.mjs"); !ok || e.ID != c.Program || e.Trustabl {
		t.Errorf("its hook runs %+v %v, want %s", e, ok, c.Program)
	}
}

func TestData_NoFixtureRowMatchesTwoEntries(t *testing.T) {
	b, f := loadData(t)
	for _, fx := range f.Products {
		cands := b.candidates(fx.Row)
		var ids []string
		for _, c := range cands {
			ids = append(ids, c.Product.ID)
		}
		if len(ids) != 1 || ids[0] != fx.Want {
			t.Errorf("row %+v: candidates %v, want only %s", fx.Row, ids, fx.Want)
			continue
		}
		m, ok := b.Match(fx.Row)
		if !ok || m.Product.ID != fx.Want || m.Version != fx.Version {
			t.Errorf("row %+v: Match gave %v %q, want %s %q", fx.Row, ok, matchID(m), fx.Want, fx.Version)
		}
	}
	for _, row := range f.Negative {
		if m, ok := b.Match(row); ok {
			t.Errorf("negative row %+v matched %s", row, m.Product.ID)
		}
	}
	for _, fx := range f.Grants {
		g := Grant{Provider: fx.Grant.Provider, ClientID: fx.Grant.ClientID, Name: fx.Grant.Name}
		m, ok := b.MatchGrant(g)
		if !ok || m.Agent.ID != fx.Want || m.By != fx.By {
			t.Errorf("grant %+v: got %v, want %s by %s", g, m, fx.Want, fx.By)
		}
	}
	for _, fx := range f.FrameworkPackages {
		fw, ok := b.FrameworkByPackage(fx.Ecosystem, fx.Name)
		if !ok || fw.ID != fx.Want {
			t.Errorf("package %s %s: want %s", fx.Ecosystem, fx.Name, fx.Want)
		}
	}
	// Imports take the first framework in bundle order, so a framework built
	// on another (LangGraph on LangChain) is listed first. Each line must
	// resolve to its own framework under that rule.
	for _, fx := range f.FrameworkImports {
		fw, ok := b.FrameworkByImport(fx.Language, fx.Line)
		if !ok || fw.ID != fx.Want {
			got := ""
			if ok {
				got = fw.ID
			}
			t.Errorf("%s line %q: got framework %q, want %s", fx.Language, fx.Line, got, fx.Want)
		}
	}
	for _, fx := range f.NegativeImports {
		if fw, ok := b.FrameworkByImport(fx.Language, fx.Line); ok {
			t.Errorf("%s line %q matched framework %s", fx.Language, fx.Line, fw.ID)
		}
	}
	for _, fx := range f.NegativePackages {
		if fw, ok := b.FrameworkByPackage(fx.Ecosystem, fx.Name); ok {
			t.Errorf("package %s %s matched framework %s", fx.Ecosystem, fx.Name, fw.ID)
		}
	}
	for _, fx := range f.WorkflowSteps {
		if m, ok := b.MatchAction(fx.Uses); !ok || m.Agent.ID != fx.Want {
			t.Errorf("step %q: got %q, want %s", fx.Uses, m.Action, fx.Want)
		}
	}
	for _, uses := range f.NegativeWorkflowSteps {
		if m, ok := b.MatchAction(uses); ok {
			t.Errorf("step %q matched workflow action %s", uses, m.Agent.ID)
		}
	}
	for _, fx := range f.AIHosts {
		var hits []string
		for _, h := range b.AIHosts {
			if hostCovers(h.Host, fx.Host) {
				hits = append(hits, h.Host)
			}
		}
		if len(hits) != 1 || hits[0] != fx.Want {
			t.Errorf("host %s: entries %v, want only %s", fx.Host, hits, fx.Want)
		}
		if h, ok := b.AIHostFor(fx.Host); !ok || h.Host != fx.Want {
			t.Errorf("host %s: AIHostFor did not give %s", fx.Host, fx.Want)
		}
	}
	for _, fx := range f.HookCommands {
		e, ok := b.EnforcementProgramFor(fx.Command)
		if !ok || e.ID != fx.Want {
			t.Errorf("hook command %q: want %s", fx.Command, fx.Want)
		}
	}
}

// hostCovers reports whether the bundle's host entry covers host, by the
// format's rule: a star stands for one or more characters inside one label.
func hostCovers(entry, host string) bool {
	if !strings.Contains(entry, "*") {
		return entry == host
	}
	re := "^" + strings.ReplaceAll(regexp.QuoteMeta(entry), `\*`, `[a-z0-9-]+`) + "$"
	return regexp.MustCompile(re).MatchString(host)
}

func matchID(m Match) string {
	if m.Product == nil {
		return ""
	}
	return m.Product.ID
}

func TestData_ClaudeCodeManagedSources(t *testing.T) {
	b, _ := loadData(t)
	claude, ok := b.ProductByID("claude")
	if !ok {
		t.Fatal("no claude product")
	}
	sources := map[string]bool{}
	fileOS := map[string]bool{}
	for _, l := range claude.Layouts {
		if l.Scope != "managed" {
			continue
		}
		sources[l.ManagedSource] = true
		if l.ManagedSource == "file" && l.Kind == "file" {
			for _, o := range l.OS {
				fileOS[o] = true
			}
		}
	}
	for _, s := range []string{"file", "mdm", "user_policy"} {
		if !sources[s] {
			t.Errorf("claude has no managed source %s", s)
		}
	}
	for _, o := range []string{"darwin", "linux", "windows"} {
		if !fileOS[o] {
			t.Errorf("claude has no managed settings file for %s", o)
		}
	}
	if !slices.Contains(claude.BlockingHookEvents, "PreToolUse") {
		t.Error("claude: PreToolUse is not a blocking hook event")
	}
	codex, ok := b.ProductByID("codex")
	if !ok {
		t.Fatal("no codex product")
	}
	if !slices.ContainsFunc(codex.Layouts, func(l Layout) bool {
		return l.Scope == "user" && strings.HasSuffix(l.Path, "/config.toml")
	}) {
		t.Error("codex has no user config.toml layout")
	}
}

// TestData_MachineLayouts holds which parts of each agent have a place on each
// system, so a place that goes missing for one of them is noticed.
func TestData_MachineLayouts(t *testing.T) {
	b, _ := loadData(t)
	want := []struct {
		product, reader, parts string
		but                    map[string]string // system: the parts it has no place for
	}{
		{"claude", "claude", "instructions/managed instructions/user marketplaces/user plugins/user settings/managed settings/user skill/user subagent/user", nil},
		{"codex", "codex", "hooks/managed hooks/user instructions/user settings/managed settings/user skill/managed skill/user subagent/user", map[string]string{"windows": "skill/managed"}},
		{"cursor", "cursor", "hooks/managed hooks/user plugins/user settings/user skill/user subagent/user", nil},
		{"gemini-cli", "gemini", "instructions/user plugins/user policy/managed policy/user settings/managed settings/user skill/user subagent/user", nil},
		{"github-copilot", "copilot", "hooks/managed hooks/user instructions/user plugins/user settings/managed settings/user skill/user subagent/user", nil},
	}
	read := map[string]bool{}
	for _, w := range want {
		read[w.product] = true
		p, ok := b.ProductByID(w.product)
		if !ok || p.Reader != w.reader {
			t.Errorf("%s: reader %q, want %q", w.product, p.Reader, w.reader)
			continue
		}
		for _, system := range osNames {
			got := map[string]bool{}
			for _, l := range p.Layouts {
				if (l.Scope == "user" || l.Scope == "managed") && (len(l.OS) == 0 || slices.Contains(l.OS, system)) {
					got[l.Part+"/"+l.Scope] = true
				}
			}
			for _, part := range strings.Fields(w.parts) {
				if missing := part == w.but[system]; got[part] == missing {
					t.Errorf("%s on %s: %s has a place: %v", w.product, system, part, got[part])
				}
				delete(got, part)
			}
			for part := range got {
				t.Errorf("%s on %s: %s is not expected", w.product, system, part)
			}
		}
	}
	for _, p := range b.Products {
		if p.Reader != "" && !read[p.ID] {
			t.Errorf("%s has a reader this test does not know", p.ID)
		}
	}
}

// TestData_GitHubApps holds that every app id of GitHub's is a number, since the
// name in an app's address can pass to another app.
func TestData_GitHubApps(t *testing.T) {
	b, _ := loadData(t)
	apps := 0
	for _, a := range b.PersonalAgents {
		for _, id := range a.ClientIDs["github"] {
			apps++
			if n, err := strconv.ParseInt(id, 10, 64); err != nil || n <= 0 || strconv.FormatInt(n, 10) != id {
				t.Errorf("personal agent %s: %q is not an app id", a.ID, id)
			}
		}
	}
	if apps == 0 {
		t.Error("no GitHub app is listed")
	}
}

// TestData_MCPElsewhere holds the rule that the run says a client has no MCP
// server only when the scan read every place the client takes servers from. A
// client whose plugins no reader takes has mcp_elsewhere. The clients in inFull
// keep their servers in the listed places alone.
func TestData_MCPElsewhere(t *testing.T) {
	b, _ := loadData(t)
	inFull := map[string]bool{"claude-desktop": true, "cline": true, "roo-code": true, "continue": true, "warp-agent": true}
	listed := map[string]bool{}
	for _, c := range b.MCPConfigs {
		listed[c.Client] = true
	}
	for _, p := range b.Products {
		switch {
		case p.MCPElsewhere && !listed[p.ID]:
			t.Errorf("%s: mcp_elsewhere says nothing for a client with no mcp_configs entry", p.ID)
		case listed[p.ID] && p.Reader == "" && !p.MCPElsewhere && !inFull[p.ID]:
			t.Errorf("%s: set mcp_elsewhere when plugins, skills or another tool's file can give it MCP servers", p.ID)
		}
	}
}

// TestData_NoDetectionListInGoCode holds the rule that no detection list
// lives in Go code: no string literal in the module's code equals a name,
// host, path or program the bundle holds.
func TestData_NoDetectionListInGoCode(t *testing.T) {
	b, _ := loadData(t)
	terms := map[string]bool{}
	add := func(s string) {
		if s = strings.ToLower(s); len(s) >= 8 {
			terms[s] = true
		}
	}
	for _, p := range b.Products {
		for _, list := range [][]string{p.Npm, p.Python, p.Brew, p.Packages, p.Snap, p.Flatpak, p.Extensions, p.MacApps, p.MSIX, p.JetBrains, p.Browser, p.Configs} {
			for _, s := range list {
				add(s)
			}
		}
	}
	for _, c := range b.MCPConfigs {
		add(c.Path)
	}
	for _, l := range b.LogRecords {
		add(l.Scope)
		add(l.Event)
	}
	for _, h := range b.AIHosts {
		if !strings.Contains(h.Host, "*") {
			add(h.Host)
		}
	}
	for _, e := range b.EnforcementPrograms {
		for _, list := range [][]string{e.Programs, e.Scripts} {
			for _, s := range list {
				add(s)
			}
		}
	}
	for _, k := range b.PolicyToolkits {
		for _, p := range k.Policies {
			// A key that needs a value is a common word, such as one that every
			// Kubernetes file has.
			if len(p.Values) == 0 {
				add(p.Key)
			}
			for _, s := range p.Values {
				add(s)
			}
		}
		for _, c := range k.Clients {
			for _, s := range []string{c.Plugin, c.Policy, c.PolicyEnv} {
				add(s)
			}
		}
	}
	for _, fw := range b.Frameworks {
		for _, names := range fw.Packages {
			for _, s := range names {
				add(s)
			}
		}
	}
	for _, a := range b.WorkflowActions {
		for _, s := range a.Actions {
			add(s)
		}
	}
	// A key type is compared as written: in capitals the same words are the name
	// of an environment variable, which is not GitHub's name for the key.
	secretTypes := map[string]bool{}
	for _, s := range b.SecretTypes {
		secretTypes[s.Type] = true
	}

	// allowed names a bundle term one package must hold as a literal, and
	// that package's directory; the term anywhere else still fails.
	// "bedrock-agentcore" is the AgentCore connector's id and the name AWS
	// signs AgentCore requests for (SigV4). "continue" is the name of an
	// editor plugin, and also the Kubernetes API's paging field. "windsurf" is
	// a Linux package, and also the editor an extension was found in. A
	// Copilot plugin keeps its MCP servers in a file named like a project's.
	allowed := map[string]string{
		".github/mcp.json":  "endpoint",
		".mcp.json":         "endpoint",
		"bedrock-agentcore": "connectors/agentcore",
		"continue":          "connectors/kubernetes",
		"windsurf":          "endpoint",
	}
	for lit := range allowed {
		if !terms[lit] {
			t.Errorf("%q is allowed but is no longer a bundle term; remove it from allowed", lit)
		}
	}

	root := ".."
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			name := d.Name()
			if path != root && (name == "testdata" || strings.HasPrefix(name, ".")) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		ast.Inspect(file, func(n ast.Node) bool {
			lit, ok := n.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			s, err := strconv.Unquote(lit.Value)
			if err != nil || !terms[strings.ToLower(s)] && !secretTypes[s] {
				return true
			}
			if dir, ok := allowed[s]; ok && strings.HasPrefix(filepath.ToSlash(path), "../"+dir+"/") {
				return true
			}
			t.Errorf("%s: %q is detection data; it belongs in signatures.json", fset.Position(lit.Pos()), s)
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
