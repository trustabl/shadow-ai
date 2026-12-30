package schema

import (
	"encoding/json"
	"slices"
	"time"
)

// BlockChanges is the name of the changes block, as a Refusal gives it. The
// block is one object, so its refusals have Index 0, and it is refused whole:
// the rest of the report stands.
const BlockChanges = "changes"

// The words of Changes.Status.
const (
	ChangesCompared = "compared"
	// ChangesFirstRun: nothing was stored, so there was nothing to compare with.
	ChangesFirstRun = "first_run"
	// ChangesOff: the run was asked to keep nothing and to compare nothing.
	ChangesOff = "off"
)

// The words of ChangedFact.Fact beside the kinds of a Touch, which are the
// others.
const (
	FactOwner = "owner"
	FactBand  = "band"
	FactStage = "stage"
	// FactPlatform: which sources list the agent.
	FactPlatform = "platform"
)

// ChangeFacts is every word of ChangedFact.Fact, in the order an agent's facts
// are listed.
var ChangeFacts = []string{FactOwner, FactBand, FactStage, FactPlatform, "tool", "mcp_server", "oauth_scope", "cloud_resource", "host", "credential"}

// The words of NotCompared.Why, the ones a person can do most about first.
const (
	WhyFailed       = "failed"
	WhyNotConnected = "not_connected"
	// WhyPartial: the source was only partly read, this time or the last time.
	WhyPartial = "partial"
	// WhyNotRead: the source was left out of this run.
	WhyNotRead = "not_read"
	// WhyOtherPlace: the source was read somewhere else: another account,
	// organization, region, repo or home folder.
	WhyOtherPlace = "other_place"
	// WhyNoAccount: the source does not say which account it read.
	WhyNoAccount = "no_account"
	// WhyUseOnly: the source only shows agents while they are used.
	WhyUseOnly = "use_only"
	// WhyNotNamed: the source was read, and does not name all that the agent reaches,
	// such as the tools of a list that its code makes while it runs.
	WhyNotNamed = "not_named"
	// WhyOtherVersion: only another version of the program or of its detection data
	// had read the source there, and this one may know other agents. The next run
	// can tell.
	WhyOtherVersion = "other_version"
	// WhyFirstRead: no earlier run had read the source there, so what it says of an
	// agent that was known may have been so before.
	WhyFirstRead = "first_read"
)

// ChangeWhys is every word of NotCompared.Why, in that order.
var ChangeWhys = []string{WhyFailed, WhyNotConnected, WhyPartial, WhyNotRead, WhyOtherPlace, WhyNoAccount, WhyUseOnly, WhyNotNamed, WhyOtherVersion, WhyFirstRead}

// Changes says what is new, gone or changed since the last run that kept what
// it saw. Since is when that run was. Oldest is set when a source this run read
// was last read before Since, and is the oldest of those times: that source is
// compared with what it said then. OtherVersion says that the last run was made
// by another version of the program or of its detection data, so this one says
// neither what is new nor what changed. Only a compared block has any of these.
type Changes struct {
	Status       string         `json:"status"`
	Since        string         `json:"since,omitempty"`
	Oldest       string         `json:"oldest,omitempty"`
	OtherVersion bool           `json:"other_version,omitempty"`
	New          []string       `json:"new,omitempty"`
	Changed      []ChangedAgent `json:"changed,omitempty"`
	Gone         []GoneAgent    `json:"gone,omitempty"`
	NotChecked   []NotCompared  `json:"not_checked,omitempty"`
	FirstRead    []FirstRead    `json:"first_read,omitempty"`
}

// ChangedAgent is one agent of the report and what changed of it.
type ChangedAgent struct {
	ID    string        `json:"id"`
	Facts []ChangedFact `json:"facts"`
}

// ChangedFact is one thing that changed. An owner, a band and a stage have Was
// and Now, and an owner has only one of them when nobody was known before, or
// nobody is now. Every other fact has the names Added and Removed.
type ChangedFact struct {
	Fact    string   `json:"fact"`
	Was     string   `json:"was,omitempty"`
	Now     string   `json:"now,omitempty"`
	Added   []string `json:"added,omitempty"`
	Removed []string `json:"removed,omitempty"`
}

// GoneAgent is an agent that is not in the report any more, as it was last known.
// Owner is an address or the name of an account.
type GoneAgent struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	AgentType string   `json:"agent_type"`
	Owner     string   `json:"owner,omitempty"`
	Devices   []string `json:"devices,omitempty"`
	Repo      string   `json:"repo,omitempty"`
	Band      string   `json:"band,omitempty"`
	Sources   []string `json:"sources"`
	LastSeen  string   `json:"last_seen"`
}

// NotCompared says how much one source left open: Agents seen before that are
// not in this report and may still be there, and agents in this report whose
// Changes could not be checked.
type NotCompared struct {
	Source  string `json:"source"`
	Why     string `json:"why"`
	Agents  int    `json:"agents"`
	Changes int    `json:"changes"`
}

// FirstRead says how many agents come from a source, or a place in it, that no
// earlier run had read. They are not new: nobody had looked there. OtherVersion
// says that one had, with another version of the program or of its detection data,
// which may not have known these agents.
type FirstRead struct {
	Source       string `json:"source"`
	OtherVersion bool   `json:"other_version,omitempty"`
	Agents       int    `json:"agents"`
}

// readChangesBlock reads the changes block, or says why it is refused.
func readChangesBlock(raw json.RawMessage, now time.Time) (*Changes, *Refusal) {
	o, ok := decodeObject(raw)
	if !ok {
		return nil, &Refusal{Block: BlockChanges, Reason: ReasonObject}
	}
	r := newReader(o, "")
	c := readChanges(r, now)
	if r.failed() {
		return nil, &Refusal{Block: BlockChanges, Field: r.f.field, Reason: r.f.reason}
	}
	return c, nil
}

func readChanges(r reader, now time.Time) *Changes {
	rest := []string{"since", "oldest", "other_version", "new", "changed", "gone", "not_checked", "first_read"}
	r.only(append([]string{"status"}, rest...)...)
	c := &Changes{Status: r.str("status", true, oneOf(ChangesCompared, ChangesFirstRun, ChangesOff))}
	if c.Status != ChangesCompared {
		for _, name := range rest {
			if r.has(name) {
				r.fail(name, ReasonShape)
			}
		}
		return c
	}
	c.Since = r.str("since", true, timeIn(now))
	c.Oldest = r.str("oldest", false, func(s string) string {
		if why := checkTime(s, now); why != "" {
			return why
		}
		if s >= c.Since {
			return ReasonShape
		}
		return ""
	})
	c.OtherVersion, _ = r.flag("other_version", false, ptr(true))
	c.New = r.set("new", false, maxAgents, checkAgentID)
	for _, x := range r.list("changed", maxAgents) {
		c.Changed = append(c.Changed, readChangedAgent(x))
	}
	for _, x := range r.list("gone", maxAgents) {
		c.Gone = append(c.Gone, readGoneAgent(x, now))
	}
	for _, x := range r.list("not_checked", maxSources*len(ChangeWhys)) {
		x.only("source", "why", "agents", "changes")
		n := NotCompared{
			Source:  x.str("source", true, checkSlug),
			Why:     x.str("why", true, oneOf(ChangeWhys...)),
			Agents:  x.num("agents", true, 0, maxCount, ReasonShape),
			Changes: x.num("changes", true, 0, maxCount, ReasonShape),
		}
		if n.Agents == 0 && n.Changes == 0 {
			x.fail("agents", ReasonShape)
		}
		c.NotChecked = append(c.NotChecked, n)
	}
	for _, x := range r.list("first_read", 2*maxSources) {
		x.only("source", "other_version", "agents")
		f := FirstRead{Source: x.str("source", true, checkSlug), Agents: x.num("agents", true, 1, maxCount, ReasonShape)}
		f.OtherVersion, _ = x.flag("other_version", false, ptr(true))
		c.FirstRead = append(c.FirstRead, f)
	}
	return c
}

func readChangedAgent(r reader) ChangedAgent {
	r.only("id", "facts")
	a := ChangedAgent{ID: r.str("id", true, checkAgentID)}
	if !r.has("facts") {
		r.fail("facts", ReasonMissing)
	}
	facts := r.list("facts", len(ChangeFacts))
	if len(facts) == 0 {
		r.fail("facts", ReasonShape)
	}
	seen := map[string]bool{}
	for _, x := range facts {
		f := readChangedFact(x)
		if seen[f.Fact] {
			x.fail("fact", ReasonShape)
		}
		seen[f.Fact] = true
		a.Facts = append(a.Facts, f)
	}
	return a
}

func readChangedFact(r reader) ChangedFact {
	r.only("fact", "was", "now", "added", "removed")
	f := ChangedFact{Fact: r.str("fact", true, oneOf(ChangeFacts...))}
	switch f.Fact {
	case FactOwner:
		f.Was = r.str("was", false, checkOwnerName)
		f.Now = r.str("now", false, checkOwnerName)
	case FactBand:
		f.Was = r.str("was", true, oneOf(bands...))
		f.Now = r.str("now", true, oneOf(bands...))
	case FactStage:
		f.Was = r.str("was", true, oneOf(stages...))
		f.Now = r.str("now", true, oneOf(stages...))
	default:
		check := checkSlug
		if f.Fact != FactPlatform {
			check = checkTouchValue(f.Fact)
		}
		f.Added = r.set("added", false, maxEntryItems, check)
		f.Removed = r.set("removed", false, maxEntryItems, check)
		for _, name := range []string{"was", "now"} {
			if r.has(name) {
				r.fail(name, ReasonShape)
			}
		}
		if len(f.Added) == 0 && len(f.Removed) == 0 {
			r.fail("added", ReasonMissing)
		}
		return f
	}
	for _, name := range []string{"added", "removed"} {
		if r.has(name) {
			r.fail(name, ReasonShape)
		}
	}
	if f.Was == "" && f.Now == "" {
		r.fail("was", ReasonMissing)
	}
	if f.Was == f.Now {
		r.fail("now", ReasonShape)
	}
	return f
}

func readGoneAgent(r reader, now time.Time) GoneAgent {
	r.only("id", "name", "agent_type", "owner", "devices", "repo", "band", "sources", "last_seen")
	return GoneAgent{
		ID:        r.str("id", true, checkAgentID),
		Name:      r.str("name", true, checkName),
		AgentType: r.str("agent_type", true, oneOf(agentTypes...)),
		Owner:     r.str("owner", false, checkOwnerName),
		Devices:   r.set("devices", false, maxEntryItems, checkDevice),
		Repo:      r.str("repo", false, checkRepoName),
		Band:      r.str("band", false, oneOf(bands...)),
		Sources:   r.set("sources", true, maxEntryItems, checkSlug),
		LastSeen:  r.str("last_seen", true, timeIn(now)),
	}
}

// checkOwnerName takes an owner as one value: a person's address, or the name
// of an account where only the account is known.
func checkOwnerName(s string) string {
	if slices.Contains([]byte(s), '@') && checkAddress(s) == "" {
		return ""
	}
	return checkShortLabel(s)
}
