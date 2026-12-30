package onepassword

import (
	"strings"
	"unicode"

	"github.com/trustabl/shadow-ai/signatures"
)

// The ways 1Password says an app was used.
const (
	byBrowser = "browser"
	byCommand = "cli"
	byDesktop = "desktop_app"
	byEditor  = "ide_extension"
)

const (
	// matchConfidence is how sure a match by name is.
	matchConfidence = 85
	// listedConfidence is how sure an agent is that only 1Password's own list of
	// AI apps vouches for.
	listedConfidence = 60
	// toolLayer and personalLayer are the layers of a tool that runs on a
	// machine and of an agent its vendor hosts for a person.
	toolLayer     = 2
	personalLayer = 4
)

const (
	typeCoding   = "coding_agent"
	typePersonal = "personal_agent"
	typeServer   = "mcp_server"
)

// target is what an app, or a tool found inside one, is in the report.
type target struct {
	// tool is a program that runs on a machine and is told apart from the app it
	// was found in, such as Claude Code in Claude.
	tool bool
	// signature is the product's id in the signatures bundle, or blank.
	signature string

	name, agentType   string
	layer, confidence int
}

// matcher finds what an app stands for, by its name and the way it was used. It
// compares whole names and never a part of one, so an app that only holds a
// product's name is not taken for the product.
type matcher struct {
	tools    map[string]*signatures.Product       // the agents that run on a machine, by name
	commands map[string]*signatures.Product       // those named for a command line, by the name without CLI or Agent
	personal map[string]*signatures.PersonalAgent // the agents a person signs in to, by name
	coding   map[string][]*signatures.Product     // the coding agents of a vendor
	desktop  map[string]*signatures.Product       // a personal agent's desktop app, by the agent's id
}

func newMatcher(b *signatures.Bundle) *matcher {
	m := &matcher{
		tools: map[string]*signatures.Product{}, commands: map[string]*signatures.Product{},
		personal: map[string]*signatures.PersonalAgent{},
		coding:   map[string][]*signatures.Product{}, desktop: map[string]*signatures.Product{},
	}
	for i := range b.Products {
		p := &b.Products[i]
		if p.Kind != "agent" || p.AgentType == typeServer {
			continue
		}
		words := wordsOf(p.Name)
		add(m.tools, p, words, append(wordsOf(p.Vendor), words...))
		if n := len(words) - 1; n > 0 && (words[n] == "cli" || words[n] == "agent") {
			add(m.commands, p, words[:n])
		}
		// An extension of a browser is not what a command line or an editor runs.
		if p.AgentType == typeCoding && len(p.Browser) == 0 {
			m.coding[p.Vendor] = append(m.coding[p.Vendor], p)
		}
	}
	for i := range b.PersonalAgents {
		a := &b.PersonalAgents[i]
		words := wordsOf(a.Name)
		add(m.personal, a, words, append(wordsOf(a.Vendor), words...))
		for _, name := range a.Names {
			add(m.personal, a, wordsOf(name))
		}
		for _, id := range a.LeadSignatures {
			if p, ok := b.ProductByID(id); ok && m.desktop[a.ID] == nil {
				m.desktop[a.ID] = p
			}
		}
	}
	return m
}

// add files v under each name, unless the name is taken.
func add[T any](in map[string]*T, v *T, names ...[]string) {
	for _, words := range names {
		if name := strings.Join(words, ""); name != "" && in[name] == nil {
			in[name] = v
		}
	}
}

// wordsOf is a name's words, in lower case.
func wordsOf(name string) []string {
	return strings.FieldsFunc(strings.ToLower(name), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
}

// useWords say how an app is used and are no part of its name. The word app
// alone does not say how: a phone has apps too.
var useWords = map[string]string{
	"browser": byBrowser, "web": byBrowser, "website": byBrowser,
	"chrome": byBrowser, "edge": byBrowser, "firefox": byBrowser, "safari": byBrowser,
	"cli": byCommand, "terminal": byCommand,
	"extension": byEditor, "plugin": byEditor, "ide": byEditor,
	"desktop": byDesktop, "app": "",
}

// lookup finds a name in a table as it is, then without the words at its end
// that only say how an app is used, as in Codex CLI or the ChatGPT desktop app.
func lookup[T any](in map[string]*T, name string) *T {
	for words := wordsOf(name); len(words) > 0; words = words[:len(words)-1] {
		if v := in[strings.Join(words, "")]; v != nil {
			return v
		}
		if _, use := useWords[words[len(words)-1]]; !use {
			break
		}
	}
	return nil
}

// wayOf is the way of use a text names, such as "Desktop app", or blank. An MCP
// connection gives its surface as free text. A text that names a browser is use
// in one whatever else it says, so an extension of Chrome is no install.
func wayOf(text string) string {
	way := ""
	for _, w := range wordsOf(text) {
		switch found := useWords[w]; {
		case found == byBrowser:
			return found
		case way == "":
			way = found
		}
	}
	return way
}

// visited is an app as a website or a service: the agent of its vendor a person
// signs in to. It is never something installed, so a coding tool's website is a
// personal agent too.
func (m *matcher) visited(name string) target {
	if a := lookup(m.personal, name); a != nil {
		return target{name: a.Name, agentType: typePersonal, layer: personalLayer, confidence: matchConfidence}
	}
	return target{name: name, agentType: typePersonal, layer: personalLayer, confidence: listedConfidence}
}

// installed is an app used outside a browser. surface is what 1Password calls
// the tool it was used through and way the way of use; either may be blank.
func (m *matcher) installed(name, surface, way string) target {
	if wayOf(way) == "" {
		way = wayOf(surface)
	}
	agent, tool := lookup(m.personal, name), m.tool(name, way)
	vendor := ""
	switch {
	case tool != nil:
		vendor = tool.Vendor
	case agent != nil:
		vendor = agent.Vendor
	}
	// A surface that names a tool of the app's own vendor is that tool, such as
	// Claude Code in Claude. Another vendor's is what the app was used in, such as
	// an editor. A vendor that is not known is no vendor in common.
	if s := m.tool(surface, way); s != nil && vendor != "" && s.Vendor == vendor {
		tool = s
	}
	runs := way == byCommand || way == byEditor
	if tool == nil && agent != nil && runs {
		tool = m.codingOf(agent)
	}
	switch {
	case tool != nil:
		return product(tool, true)
	case agent != nil && way == byDesktop && m.desktop[agent.ID] != nil:
		return product(m.desktop[agent.ID], false)
	case runs:
		t := m.visited(name)
		t.tool, t.agentType, t.layer = true, typeCoding, toolLayer
		return t
	}
	return m.visited(name)
}

// codingOf is the coding agent that an agent a person signs in to is on the
// command line or in an editor, or nil when it stands for itself. Amazon Q
// Developer is the one its name begins with. Claude, which has a desktop app
// beside it, is Claude Code, its vendor's only one. An agent that is a coding
// tool of its own has no such app, and one that is a desktop app itself, as
// WorkBuddy is, has none beside it.
func (m *matcher) codingOf(agent *signatures.PersonalAgent) *signatures.Product {
	of := m.coding[agent.Vendor]
	for _, p := range of {
		if strings.HasPrefix(agent.Name, p.Name) {
			return p
		}
	}
	if app := m.desktop[agent.ID]; len(of) == 1 && app != nil && app.Name != agent.Name {
		return of[0]
	}
	return nil
}

// tool is the agent a name stands for, among those that run on a machine. On
// the command line Gemini is Gemini CLI, and Cursor is Cursor Agent and not the
// editor.
func (m *matcher) tool(name, way string) *signatures.Product {
	if way == byCommand {
		if p := lookup(m.commands, name); p != nil {
			return p
		}
	}
	return lookup(m.tools, name)
}

func product(p *signatures.Product, tool bool) target {
	return target{
		tool: tool, signature: p.ID, name: p.Name, agentType: p.AgentType,
		layer: p.Layer, confidence: min(p.Confidence, matchConfidence),
	}
}

// surfaceSlug is a way of use as the report writes it, or blank.
func surfaceSlug(way string) string {
	switch way {
	case byBrowser, byCommand, byDesktop, byEditor:
		return strings.ReplaceAll(way, "_", "-")
	}
	return ""
}
