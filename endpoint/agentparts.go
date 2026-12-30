package endpoint

import (
	"errors"
	"regexp"
	"sort"
	"strings"

	"github.com/trustabl/shadow-ai/endpoint/internal/jsonc"
	"github.com/trustabl/shadow-ai/endpoint/internal/safefs"
	"github.com/trustabl/shadow-ai/endpoint/parts"
	"github.com/trustabl/shadow-ai/schema"
	"github.com/trustabl/shadow-ai/signatures"
)

// Part is one part of a coding agent: a settings source, hook, skill,
// subagent, plugin or instruction file. Attrs holds only names and declared
// settings.
type Part struct {
	Client   string
	Home     *Home             // nil for a machine-wide part
	Evidence string            // path in report form
	Attrs    schema.Attributes // part_type, client, scope, name, then the optional fields
}

// Control is a control a managed policy proves (spec 5.8).
type Control struct {
	Client, Mechanism, Target, Evidence string
	Strength                            int
	LogsOnly                            bool // it stops nothing: its mode is "observe"
}

// Setup is the effective view of one client for one home, or for the machine
// (Home nil). Claude Code and Codex have a view of their own; for the others
// Flags says what their settings switch off together.
type Setup struct {
	Client string
	Home   *Home
	Claude *parts.Effective
	Codex  *parts.CodexEffective
	Flags  []string // the flags of a settings part, judged over all sources
	// ManagedRead is true when every local managed source of the client was
	// read, and what they hold back is known.
	ManagedRead bool

	// Unseen is true when a person can switch approvals off where the scan did
	// not look, or in a file of this home it could not read. With no flag, it is
	// then not known that nothing is switched off.
	Unseen bool
	// NoLocalPolicy is true when no managed source on the machine holds a
	// policy. One that only a server holds may still be in force.
	NoLocalPolicy bool
}

// agentOut collects what the part readers produce.
type agentOut struct {
	parts    []Part
	controls []Control
	setups   []Setup
	uses     []MCPUse

	partTally, useTally tally
}

// agentParts reads the parts of every product the bundle gives a layout.
func (s *scanner) agentParts() ([]Part, []Control, []Setup, []MCPUse) {
	var out agentOut
	for i := range s.bundle.Products {
		p := &s.bundle.Products[i]
		partsBefore, controlsBefore := len(out.parts), len(out.controls)
		switch p.Reader {
		case "claude":
			s.claudeParts(p, &out)
			s.allInstructions(p, &out)
		case "codex":
			s.codexParts(p, &out)
		case "copilot":
			s.copilotParts(p, &out)
		case "cursor":
			s.cursorParts(p, &out)
		case "gemini":
			s.geminiParts(p, &out)
		}
		keepControlMarks(out.parts[partsBefore:], out.controls[controlsBefore:])
	}
	return out.parts, out.controls, out.setups, out.uses
}

// layouts returns the layouts of a part and scope that apply on this OS.
func (s *scanner) layouts(p *signatures.Product, part, scope string) []signatures.Layout {
	var out []signatures.Layout
	for _, l := range p.Layouts {
		if l.Part == part && l.Scope == scope && osMatches(l.OS, s.env.OS) {
			out = append(out, l)
		}
	}
	return out
}

// programFunc maps a hook command line to the bundle's enforcement program.
func (s *scanner) programFunc() parts.ProgramFunc {
	return func(command string) (string, bool) {
		if e, ok := s.bundle.EnforcementProgramFor(command); ok {
			return e.ID, e.Trustabl
		}
		return "", false
	}
}

// agentKey is the process-name key of a product's agent, or "" when it has
// no process name or the schema refuses the key.
func agentKey(p *signatures.Product) string {
	if p == nil || len(p.Process) == 0 {
		return ""
	}
	key := schema.KeyProcessName + ":" + strings.ToLower(p.Process[0])
	if _, ok := schema.ParseKey(key); !ok {
		return ""
	}
	return key
}

type readState int

const (
	readOK readState = iota
	readMissing
	readFailed
)

// readBytes reads a whole file. A refusal is already counted by safefs.
func (s *scanner) readBytes(p, class string) ([]byte, readState) {
	data, err := s.fs.ReadFile(p, class)
	if err != nil {
		if errors.Is(err, safefs.ErrNotExist) {
			return nil, readMissing
		}
		return nil, readFailed
	}
	s.noteManaged(p, class)
	return data, readOK
}

// readJSONDoc reads a settings file as one JSON object (comments allowed).
func (s *scanner) readJSONDoc(p, class string) (map[string]any, readState) {
	data, st := s.readBytes(p, class)
	if st != readOK {
		return nil, st
	}
	return s.parseJSONDoc(data)
}

// parseJSONDoc reads such a file's text. An editor makes a settings file before
// anything is in it, and that one says no more than one that is not there.
func (s *scanner) parseJSONDoc(data []byte) (map[string]any, readState) {
	if jsonc.Blank(data) {
		return nil, readMissing
	}
	doc, err := jsonc.Object(data)
	if err != nil {
		s.fs.Count(GapUnparsed, 1)
		return nil, readFailed
	}
	return doc, readOK
}

// keepLabel applies the label rule, counting a refusal.
func (s *scanner) keepLabel(v string, max int) bool {
	if validLabel(v, max) {
		return true
	}
	s.fs.Count(GapLabel, 1)
	return false
}

// keepTools returns the valid, unique, sorted tool names and counts the rest.
func (s *scanner) keepTools(tools []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, t := range tools {
		if !validTool(t) {
			s.fs.Count(GapLabel, 1)
			continue
		}
		if !seen[t] {
			seen[t] = true
			out = append(out, t)
		}
	}
	sort.Strings(out)
	return out
}

func newAttrs(client, partType, scope, name string) schema.Attributes {
	return schema.Attributes{"part_type": partType, "client": client, "scope": scope, "name": name}
}

var modeShape = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)

// matcherOK is the schema's matcher rule: printable ASCII, no "<", up to 128.
func matcherOK(m string) bool {
	if m == "" || len(m) > 128 {
		return false
	}
	for i := 0; i < len(m); i++ {
		if m[i] < 0x20 || m[i] > 0x7e || m[i] == '<' {
			return false
		}
	}
	return true
}

// hookPart builds one hook part. A hook with an unusable event is dropped.
// namePrefix is "" or "<skill> ". enabled false is written only when off, and
// control true only on a managed hook that can hold the agent back.
func (s *scanner) hookPart(client string, h parts.Hook, scope, managedSource, namePrefix, plugin string, off bool) (schema.Attributes, bool) {
	if !s.keepLabel(h.Event, 128) {
		return nil, false
	}
	name := namePrefix + h.Event
	if !s.keepLabel(name, 200) {
		return nil, false
	}
	a := newAttrs(client, "hook", scope, name)
	a["event"] = h.Event
	a["handler"] = h.Handler
	if h.Matcher != "" {
		if matcherOK(h.Matcher) {
			a["matcher"] = h.Matcher
		} else {
			s.fs.Count(GapLabel, 1)
		}
	}
	if h.Program != "" {
		a["program"] = h.Program
	}
	if managedSource != "" {
		a["managed_source"] = managedSource
	}
	if plugin != "" {
		a["plugin"] = plugin
	}
	if off = off || h.Off; off {
		a["enabled"] = false
	}
	if p, ok := s.bundle.ProductByID(client); ok && scope == "managed" && !off && s.hookStrength(p, h) > 0 {
		a["control"] = true
	}
	return a, true
}

// registryHive is the hive file that holds a machine-wide registry key.
func (s *scanner) registryHive() string {
	drive := s.env.SystemDrive
	if drive == "" {
		drive = "C:"
	}
	return strings.TrimRight(drive, "/\\") + "/Windows/System32/config/SOFTWARE"
}

// splitKey splits a registry key at its first backslash.
func splitKey(key string) (root, path string) {
	root, path, _ = strings.Cut(key, `\`)
	return root, path
}
