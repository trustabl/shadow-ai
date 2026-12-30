package correlate

import (
	"time"

	"github.com/trustabl/shadow-ai/schema"
	"github.com/trustabl/shadow-ai/signatures"
	"github.com/trustabl/shadow-ai/state"
)

// Claim is a source's statement of who owns something. Via is one of the
// schema's owner words, or person_domain for an address matched by a person
// domain.
type Claim struct{ Via, Person, Account string }

// Input is one observation with what its source says about its owner.
type Input struct {
	Observation schema.Observation
	Owner       Claim // zero: none given; only agent, principal, grant, control and part inputs are read, a device's owner comes from its owner attribute
	OwnerLooked bool  // a source that can see an owner read this in full
}

// Options are what a run needs besides its inputs.
type Options struct {
	At     time.Time
	Bundle *signatures.Bundle
	State  *state.State // nil: state.New()
}

// Link joins two or more agents that share a key which does not merge them.
type Link struct {
	Key    string
	Agents []string // ids, sorted, two or more
}

// Record is one agent instance.
type Record struct {
	ID, PrimaryKey, Name, AgentType, Repo                       string
	Aliases, Keys, Fingerprints, Devices, Sources, Observations []string
	DeviceAliases                                               []string // other names of its machines, sorted; Devices has one for each
	Layer, Confidence                                           int
	Owner                                                       *schema.Owner
	OwnerFrom                                                   []int // indexes of the inputs that name Owner, ascending; they need not be members
	OwnerChecked                                                bool
	FirstSeen                                                   time.Time
	Members                                                     []int // input indexes, ascending
}

// Result is what a run found.
type Result struct {
	Agents     []Record // sorted by ID
	Links      []Link   // sorted by Key
	NotCovered []string // sorted set of key_conflict gaps
	// Unlisted holds the kind-agent inputs in no record: found agents with
	// no key that can name a record (weak keys only, or every merge key
	// refused). Callers must show them and never drop them; a refused key
	// also adds its key_conflict gap to NotCovered.
	Unlisted []int // ascending
}
