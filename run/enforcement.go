package run

import (
	"slices"
	"strings"

	"github.com/trustabl/shadow-ai/code"
	"github.com/trustabl/shadow-ai/correlate"
	"github.com/trustabl/shadow-ai/schema"
	"github.com/trustabl/shadow-ai/signatures"
)

// inBrowser reports whether an agent on a machine is a browser, or an extension
// of one: a personal agent whose product can do nothing but work in a browser.
func inBrowser(b *signatures.Bundle, rec correlate.Record) bool {
	if b == nil || rec.AgentType != "personal_agent" {
		return false
	}
	for _, id := range clientsOf(rec.Keys) {
		if p, ok := b.ProductByID(id); ok && slices.Equal(p.Capabilities, []string{"browser"}) {
			return true
		}
	}
	return false
}

// enforcementPoint reports whether the bundle names something that can
// enforce policy on this agent: its client product, its personal agent (only
// for an agent of that type), or the framework its code uses.
func enforcementPoint(b *signatures.Bundle, rec correlate.Record, codeAgents []code.Agent) bool {
	if b == nil {
		return false
	}
	for _, id := range clientsOf(rec.Keys) {
		if p, ok := b.ProductByID(id); ok && len(p.Enforcement) > 0 {
			return true
		}
	}
	if rec.AgentType == "personal_agent" {
		grants := []signatures.Grant{}
		for _, k := range rec.Keys {
			rest, ok := strings.CutPrefix(k, schema.KeyOAuthClient+":")
			if !ok {
				continue
			}
			if provider, client, ok := strings.Cut(rest, ":"); ok {
				grants = append(grants, signatures.Grant{Provider: provider, ClientID: client, Name: rec.Name})
			}
		}
		if len(grants) == 0 {
			grants = append(grants, signatures.Grant{Name: rec.Name})
		}
		for _, g := range grants {
			if m, ok := b.MatchGrant(g); ok && len(m.Agent.Enforcement) > 0 {
				return true
			}
		}
	}
	for _, a := range codeAgents {
		if f, ok := b.FrameworkByID(strings.ReplaceAll(a.SDK, "_", "-")); ok && len(f.Enforcement) > 0 {
			return true
		}
	}
	return false
}
