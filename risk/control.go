package risk

import "github.com/trustabl/shadow-ai/schema"

// Mechanisms the package writes itself.
const (
	MechanismHooks        = "hooks"
	MechanismVendorPolicy = "vendor-policy"
)

// Stages of an agent's control.
const (
	StageUnconstrained = "unconstrained"
	StageObserved      = "observed"
	StageConstrained   = "constrained"
	StageIsolated      = "isolated"
)

// Names the package adds to not_checked for control.
const (
	NotCheckedStage        = "stage"
	NotCheckedServerPolicy = "server_managed_policy"
)

// reportMechanisms is the list of mechanisms a report takes.
var reportMechanisms = map[string]bool{
	"agt": true, "hooks": true, "mcp-gateway": true, "openshell": true,
	"strands-box": true, "vendor-policy": true, "identity": true,
}

// Program is the enforcement program a hook runs.
type Program int

const (
	// ProgramNone means no program the signature list knows as an enforcement
	// point. It is the zero value.
	ProgramNone Program = iota
	// ProgramThirdParty means a third party's enforcement program.
	ProgramThirdParty
	// ProgramTrustabl means Trustabl's policy program.
	ProgramTrustabl
)

// Hook is one hook in the managed settings, as the caller classified it with
// the signature list. Only a command hook runs a program, so the caller gives
// any other handler ProgramNone.
type Hook struct {
	// CanBlock is true when the hook's event can stop an action, such as
	// PreToolUse.
	CanBlock bool
	// Program is the enforcement program the hook runs.
	Program Program
}

// Managed is what a coding agent's managed settings hold: the settings its
// user cannot change. Hooks and rules a user or a project sets never come in
// here, because they count for nothing.
type Managed struct {
	// AllRead is true when every local managed source was read. A source that
	// was not read can override one that was, so only then is a control claimed.
	// When it is false and no control is in force from any source, the stage is
	// not checked, even when Controls.Read is true.
	AllRead bool
	// Hooks are the hooks in the managed settings.
	Hooks []Hook
	// HooksOff is true when the managed settings turn every hook off.
	HooksOff bool
	// DeniesWholeTool is true when a managed deny rule denies a whole tool. A
	// deny scoped to some commands is not a boundary.
	DeniesWholeTool bool
}

// Controls is what the sources show about an agent's controls.
type Controls struct {
	// Managed is nil for any agent that is not a coding agent on a machine.
	Managed *Managed
	// Enforced are controls other sources show in force. A Console passes its
	// proven policy: strength 3 in place, 4 in an isolated sandbox.
	Enforced []schema.Control
	// Observed are the mechanisms other sources show that stop nothing, as far as
	// they can tell, such as a policy that only logs. Each is strength 1.
	Observed []string
	// Read is true when a source that sees the agent's controls, other than its
	// managed settings, read it in full.
	Read bool
}

// governance is the control, stage and gaps worked out from Controls.
type governance struct {
	control    *schema.Control
	strength   int
	stage      string
	notChecked []string
}

// better reports whether strength s with mechanism m beats the best so far.
// Equal strengths go to the smaller mechanism, so input order never matters.
func better(s int, m string, bestS int, bestM string) bool {
	if s != bestS {
		return s > bestS
	}
	return s > 0 && m < bestM
}

// managedControl returns the strongest control the managed settings give.
func managedControl(m Managed) (strength int, mechanism string) {
	consider := func(s int, mech string) {
		if better(s, mech, strength, mechanism) {
			strength, mechanism = s, mech
		}
	}
	if !m.HooksOff {
		for _, h := range m.Hooks {
			if !h.CanBlock {
				continue
			}
			switch h.Program {
			case ProgramTrustabl:
				consider(3, MechanismHooks)
			case ProgramThirdParty:
				consider(2, MechanismHooks)
			}
		}
	}
	if m.DeniesWholeTool {
		consider(2, MechanismVendorPolicy)
	}
	return strength, mechanism
}

// stageOf gives the stage for a control strength.
func stageOf(strength int) string {
	switch {
	case strength <= 0:
		return StageUnconstrained
	case strength == 1:
		return StageObserved
	case strength < 4:
		return StageConstrained
	default:
		return StageIsolated
	}
}

// controlOf works out the strongest control and the stage. When no source saw
// the controls, the stage is empty and not_checked names it. Managed settings
// that were not all read could hide a control, so with none in force from any
// source the stage is not checked either. A control that is only observed is not
// in force.
func controlOf(c Controls) governance {
	checked := c.Read
	best, bestMech := 0, ""
	consider := func(s int, m string) {
		if better(s, m, best, bestMech) {
			best, bestMech = s, m
		}
	}
	if c.Managed != nil && c.Managed.AllRead {
		checked = true
		s, m := managedControl(*c.Managed)
		consider(s, m)
	}
	for _, e := range c.Enforced {
		if e.Strength < 1 || e.Strength > 4 || !reportMechanisms[e.Mechanism] {
			continue
		}
		checked = true
		consider(e.Strength, e.Mechanism)
	}
	for _, m := range c.Observed {
		if reportMechanisms[m] {
			checked = true
			consider(1, m)
		}
	}
	inForce := best > 1
	if !checked || (c.Managed != nil && !c.Managed.AllRead && !inForce) {
		return governance{notChecked: []string{NotCheckedStage}}
	}
	g := governance{strength: best, stage: stageOf(best)}
	if best > 0 {
		g.control = &schema.Control{Mechanism: bestMech, Strength: best}
	}
	if !inForce && c.Managed != nil && c.Managed.AllRead {
		g.notChecked = []string{NotCheckedServerPolicy}
	}
	return g
}
