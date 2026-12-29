package run

import (
	"strings"

	"github.com/trustabl/shadow-ai/code"
	"github.com/trustabl/shadow-ai/correlate"
	"github.com/trustabl/shadow-ai/schema"
	"github.com/trustabl/shadow-ai/signatures"
)

// enforcementPoint reports whether the bundle names something that can
// enforce policy on this agent: its client product, its personal agent (only
// for an agent of that type), the framework its code uses, or the action that
// starts it from a workflow.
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
		if a.Workflow != nil {
			if m, ok := b.MatchAction(a.Workflow.Action); ok && len(m.Agent.Enforcement) > 0 {
				return true
			}
			continue
		}
		if f, ok := b.FrameworkByID(strings.ReplaceAll(a.SDK, "_", "-")); ok && len(f.Enforcement) > 0 {
			return true
		}
	}
	return false
}
