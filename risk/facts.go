package risk

import (
	"time"

	"github.com/trustabl/shadow-ai/schema"
)

// OwnerTier is how sure we are about who owns an agent.
type OwnerTier int

const (
	// OwnerNone means no owner is known. It is the zero value.
	OwnerNone OwnerTier = iota
	// OwnerWeak means an owner is guessed from a weak hint.
	OwnerWeak
	// OwnerStrong means an owner is read from a strong source.
	OwnerStrong
	// OwnerConfirmed means a person confirmed the owner.
	OwnerConfirmed
)

// Check is the result of looking for one kind of danger.
type Check int

const (
	// NotChecked means no source could look. It is the zero value, so a caller
	// that forgets a field never reads clean.
	NotChecked Check = iota
	// NoneFound means a source looked and found nothing.
	NoneFound
	// Found means a source looked and found it.
	Found
)

// Kinds of risk signal.
const (
	SignalCredentialLeaked   = "credential_leaked"
	SignalCredentialReused   = "credential_reused"
	SignalCredentialBreached = "credential_breached"
	SignalFinding            = "finding"
	SignalDevicePosture      = "device_posture"
	SignalDepartedOwner      = "departed_owner"
	SignalCVE                = "cve"
)

// signalKinds lists every kind of risk signal.
var signalKinds = []string{
	SignalCredentialLeaked, SignalCredentialReused, SignalCredentialBreached,
	SignalFinding, SignalDevicePosture, SignalDepartedOwner, SignalCVE,
}

// Severities of a risk signal.
const (
	SeverityLow      = "low"
	SeverityMedium   = "medium"
	SeverityHigh     = "high"
	SeverityCritical = "critical"
)

// Facts is everything the score needs to know about one agent. The caller
// fills it in from what the sources saw. The caller must set Confidence, since
// its zero value scores 0.
type Facts struct {
	// Owner is how sure we are about the owner. The caller sets it from the
	// owner sources.
	Owner OwnerTier
	// Controls is what the sources show about the agent's controls. The caller
	// sets it. With no source, the stage is not checked.
	Controls Controls
	// TrustablContract is true when the agent has a contract in code, a live
	// bind or an approval. The caller sets it. It zeroes the no_contract points.
	TrustablContract bool
	// Privileged says whether the agent has privileged access. The caller sets
	// it after classifying scopes, flags, tools and grants.
	Privileged Check
	// SensitiveReach says whether the agent reaches sensitive data or systems.
	// The caller sets it the same way.
	SensitiveReach Check
	// Risks are the risk signals found for the agent. Sources set them. A
	// severity counts only when it is one of low, medium, high or critical,
	// spelled exactly; any other adds nothing.
	Risks []schema.Risk
	// SignalsChecked lists the kinds of risk signal a source read in full, not
	// the kinds it missed. A kind that cannot apply is listed too. The caller
	// sets it.
	SignalsChecked []string
	// FirstSeen is when the agent was first seen. A zero time counts as the
	// longest time ungoverned.
	FirstSeen time.Time
	// LastGoverned is when a control last governed the agent. It restarts the
	// ungoverned clock when later than FirstSeen. The caller sets it.
	LastGoverned time.Time
	// Retired is true when the agent was retired. A retired agent scores 0.
	Retired bool
	// Confidence is how sure we are the agent is real, 0 to 100. A zero
	// confidence scores 0, as a Console does, so the caller always sets it.
	Confidence int
	// AgentType is the kind of agent, such as a coding agent. The caller sets it.
	AgentType string
	// OnPersonsMachine is true when the agent runs on a person's own machine.
	OnPersonsMachine bool
	// InBrowser is true when the agent is a browser on a person's machine, or
	// is only an extension of one. The caller sets it.
	InBrowser bool
	// VendorHosted is true when the agent runs at its vendor, as ChatGPT does for
	// the people who sign in to it, and nothing shows it on a machine. The caller
	// sets it.
	VendorHosted bool
	// OnPlatform is true when a platform lists the agent where an admin can limit or
	// block it, as Copilot Studio does, and nothing shows it running anywhere else. The
	// caller sets it.
	OnPlatform bool
	// EnforcementPoint is true when something sits in the agent's path that can
	// enforce a control.
	EnforcementPoint bool
	// RuntimeKnown is true when the agent's runtime is known.
	RuntimeKnown bool
	// Repo is the repository the agent was found in. Any repo address is taken
	// (a URL, an ssh address or host/path) and written lowercase as host/path.
	// A value that is not a repo address counts as no repo.
	Repo string
	// FrameworkDetected is true when the agent's framework was identified.
	FrameworkDetected bool
}
