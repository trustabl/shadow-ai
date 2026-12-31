package connector

import (
	"context"
	"errors"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/trustabl/shadow-ai/schema"
	"github.com/trustabl/shadow-ai/signatures"
)

// Role is what an observation says about an agent.
type Role string

// The roles, the same as the report's.
const (
	RoleFound    Role = schema.RoleFound
	RoleIdentity Role = schema.RoleIdentity
	RoleAccess   Role = schema.RoleAccess
	RoleRisk     Role = schema.RoleRisk
	RoleControl  Role = schema.RoleControl
)

// What a connector reads.
const (
	CategoryIdentity = "identity"
	CategorySaaS     = "saas"
	CategoryBuilder  = "builder"
	CategoryCloud    = "cloud"
	CategoryCode     = "code"
	CategoryEndpoint = "endpoint"
	CategoryDevice   = "device"
	CategorySecurity = "security"
	// CategoryGateway is an AI or MCP gateway: agents reach models and tools
	// through it. What it lists is only what goes through it, so it never says
	// all that an agent can reach.
	CategoryGateway = "gateway"
	// CategoryTelemetry is what agents say about themselves as they run.
	CategoryTelemetry = "telemetry"
)

// How a connector reads.
const (
	// ModeSnapshot reads everything each pass.
	ModeSnapshot = "snapshot"
	// ModeIncremental reads what is new since the last pass, from Input.Cursor.
	ModeIncremental = "incremental"
)

// What a phase 2 connector needs from phase 1.
const (
	NeedRepos = "repos"
	NeedHosts = "hosts"
)

// FindsHosts is true for a category whose connectors find hosts for a phase 2
// connector that needs them (NeedHosts): identity, cloud and builder. Their
// records say where agents run or what they reach.
func FindsHosts(category string) bool {
	return category == CategoryIdentity || category == CategoryCloud || category == CategoryBuilder
}

// NeedPlatform is the need for the ids another platform's connector found.
func NeedPlatform(platform string) string { return "platform:" + platform }

// Budget caps the requests one pass may send to one API.
type Budget struct {
	API      string
	Requests int
}

// Info describes a connector before it reads anything.
type Info struct {
	// ID is the connector's name, such as okta. It is the registry key.
	ID string
	// Name is what a person sees.
	Name  string
	Roles []Role
	// Category is one of the Category constants.
	Category string
	// Free is true when the vendor charges nothing for the API it reads.
	Free bool
	// GovernsAgents is true for a platform its vendor runs, where an admin can limit or
	// block the agents it lists. They are controlled there, so the run never proposes to
	// isolate one.
	GovernsAgents bool
	// Mode is ModeSnapshot or ModeIncremental.
	Mode   string
	Tested Tested
	// Spec says what the connector takes from the person setting it up.
	Spec   Spec
	Probes []Probe
	// Gaps is what the connector knows it cannot see, before it reads anything.
	Gaps []string
	// SideGaps are the gaps a pass may name without being partial: each is about
	// something the pass reads beside its agents, so the agents it lists were
	// still read in full, or about what some of its records can never say. A pass
	// that names one lists it like any other.
	SideGaps []string
	// Needs says what it takes from phase 1. When it is not empty the
	// connector runs in phase 2.
	Needs   []string
	Budgets []Budget
}

// Connector reads one source.
type Connector interface {
	// Info describes the connector.
	Info() Info
	// Detect reads local signals only. It may call the vendor's whoami to
	// check a credential it found, and nothing else.
	Detect(ctx context.Context, env Env) (Availability, error)
	// Sync does one pass. It returns an error only when nothing could be
	// read. A part it could not read is a Gap in the output, and the pass
	// goes on.
	Sync(ctx context.Context, in Input) (*Output, error)
}

// Checker is a connector that can tell, before it asks a service anything, that
// it would not read with what it is given: a file the settings name is not there,
// or holds a sign-in that is not used here. Check gets the settings and the client
// that Sync would. It reads those files, calls no service and runs no program. Its
// error is a Problem with the words a pass would give.
type Checker interface {
	Check(in Input) error
}

// The kinds of local signal.
const (
	// ProbeCommand is a program on PATH.
	ProbeCommand = "command"
	// ProbeFile is a file under the home folder, written ~/...
	ProbeFile = "file"
	// ProbeApp is an installed application.
	ProbeApp = "app"
	// ProbeEnv is an environment variable.
	ProbeEnv = "env"
	// ProbeProcess is a running process.
	ProbeProcess = "process"
)

// Probe is one local signal that a connector's source is present.
type Probe struct {
	Kind string
	Name string
	// OS limits the probe to darwin, linux or windows. Empty means any.
	OS string
}

// Availability is what Detect found.
type Availability struct {
	Detected bool
	// Signals are the probes that matched.
	Signals []Probe
	// Credential holds a credential Detect found.
	Credential map[string]string
	// From names where the credential came from: a variable or command name,
	// never a value.
	From string
	// Settings are what Detect found besides, also with no credential. An address among
	// them is the one that the credential is for.
	Settings map[string]string
	// Elsewhere is the variable that names another server than Settings do, or than the
	// one that an address left out means: a variable of a CI job, or of another tool. A
	// credential that comes without an address may be for either of the two.
	Elsewhere string
	// Note says in words why a credential that is here is not given, since it may be for
	// another server than Settings name. It never holds a value.
	Note string
	// Validated is true when the vendor accepted the credential.
	Validated bool
	// Scopes are the scope names the found credential carries, as the vendor
	// reports them. Names only, never a value. doctor shows them; they never
	// go into a report or the interaction log.
	Scopes []string
	// Access is the most the found credential can do. The zero value means
	// unknown. doctor warns on AccessWrite and AccessAdmin; it never goes
	// into a report or the interaction log.
	Access Access
}

// Access is how much a credential can do at its source.
type Access string

// The levels of Access. The zero value means unknown.
const (
	// AccessRead can read only.
	AccessRead Access = "read"
	// AccessWrite can change data.
	AccessWrite Access = "write"
	// AccessAdmin can change settings, users or permissions.
	AccessAdmin Access = "admin"
)

// ErrUnavailable is what ReadFile and Command return when their function is
// not set.
var ErrUnavailable = errors.New("this signal cannot be read here")

// Env is what Detect reads the machine with. Every function may be nil, so a
// test sets only what it needs.
type Env struct {
	GOOS string
	Home string
	// Vars reads an environment variable.
	Vars func(key string) (string, bool)
	// Path finds a program on PATH.
	Path func(file string) (string, error)
	// Files reads a file.
	Files func(path string) ([]byte, error)
	// Commands runs a program and returns what it printed.
	Commands func(ctx context.Context, name string, args ...string) ([]byte, error)
	Client   *Client
	Log      *slog.Logger
}

// Getenv reads an environment variable.
func (e Env) Getenv(key string) (string, bool) {
	if e.Vars == nil {
		return "", false
	}
	return e.Vars(key)
}

// LookPath finds a program on PATH.
func (e Env) LookPath(file string) (string, bool) {
	if e.Path == nil {
		return "", false
	}
	p, err := e.Path(file)
	if err != nil {
		return "", false
	}
	return p, true
}

// ReadFile reads a file, or returns ErrUnavailable.
func (e Env) ReadFile(path string) ([]byte, error) {
	if e.Files == nil {
		return nil, ErrUnavailable
	}
	return e.Files(path)
}

// Command runs a program, or returns ErrUnavailable.
func (e Env) Command(ctx context.Context, name string, args ...string) ([]byte, error) {
	if e.Commands == nil {
		return nil, ErrUnavailable
	}
	return e.Commands(ctx, name, args...)
}

// Logger is the logger to use. It discards everything when Log is nil.
func (e Env) Logger() *slog.Logger {
	if e.Log == nil {
		return slog.New(slog.DiscardHandler)
	}
	return e.Log
}

// Input is what one pass reads with.
type Input struct {
	Settings map[string]string
	// Credential is open only for the length of the pass.
	Credential map[string]string
	// Cursor is where the last pass stopped, as the connector wrote it, or "".
	Cursor string
	Now    time.Time
	// Client sends every request.
	Client *Client
	// Endpoints replaces a vendor's base URLs, for tests against a stand-in
	// server. Empty in production.
	Endpoints map[string]string
	// Signatures is the bundle of known agent products the run was given. It
	// is read only and may be nil, for a connector that matches nothing.
	Signatures *signatures.Bundle
	// Run is what phase 1 found. It is empty in phase 1.
	Run RunView
	Log *slog.Logger
}

// Endpoint is the base URL to use for name: the override with its trailing
// slash trimmed, else def.
func (in Input) Endpoint(name, def string) string {
	if v, ok := in.Endpoints[name]; ok && v != "" {
		return strings.TrimRight(v, "/")
	}
	return def
}

// List is the setting called name, read as a comma-separated list.
func (in Input) List(name string) []string { return SplitList(in.Settings[name]) }

// Output is what one pass found. The runner sets each observation's Connector
// and SchemaVersion. The gaps in Info.Gaps need not be repeated here.
type Output struct {
	Observations []schema.Observation
	// Gaps names what could not be read, and why.
	Gaps []Gap
	// Cursor is where to start next time.
	Cursor string
	// Read counts what the pass read: one for each listing read in full, plus
	// one for each record, kept or not. Zero means nothing could be read.
	Read int
	// Lag is how far behind the source the data is, when the connector can tell.
	Lag time.Duration
	// Unattributed counts records left out because they could not be tied to
	// an agent or a person. A pass with any names a gap for them: LeaveOut does
	// both.
	Unattributed int
	// Apps are the apps people sign in to that the pass found on machines, for a
	// source that does not know who uses a machine. Such an app may be an agent, and
	// the report holds a sign of one only with a person, so the terminal and the
	// HTML report name these.
	Apps []App
	// OwnerNotRead holds the fingerprints of the agents whose owner the pass
	// did not look for, in a connector that fills owners for others. The run
	// says their owner was not checked, not that they have none.
	OwnerNotRead []string
	// RuntimeKnown holds the fingerprints of the agents that the source knows to
	// run in something it can name, such as a cluster's workload, when their
	// records have no place for it. The run counts their runtime as known.
	RuntimeKnown []string
	// RuntimeNotNamed holds the fingerprints of the agents that a platform's list names
	// without saying where they run, as the Agent 365 registry does for a partner's agent.
	// The run takes the platform of any other agent for its runtime.
	RuntimeNotNamed []string
	// Counts says how much of what was read the pass could use, for a source
	// that meets records it does not know. The terminal and the HTML report
	// show them. The report itself has no place for them.
	Counts []Count
	// Notes tell the person who ran the command what to do about something
	// the pass could not read. Only the terminal shows them, because a note
	// may name a file of theirs.
	Notes []string
	// LeakedKeys says, by repo (host/path), how bad the worst key of an AI
	// provider is that the source knows was leaked there and is not dealt with,
	// or "" when it looks for leaks there and knows of none. A repo that is not
	// here was not checked. The run gives the risk to the agents in the repo.
	LeakedKeys map[string]string
	// HostsRead are the hosts that said whether they have an agent, for a source that
	// asks many. A host that did not answer, that asks for a sign-in or whose answer makes
	// no sense is not among them. The run needs it to tell an agent that is gone from one
	// that cannot be seen.
	HostsRead []string
	// ClusterRead names the cluster that was read, for a source that finds its way to
	// one through a file. The run needs it to know the cluster again, also when no agent
	// is left in it.
	ClusterRead string
}

// Count is how many of one thing a pass met. What says it in plain words, such
// as "spans read". It is fixed in the connector's code and never comes from
// what was read.
type Count struct {
	What string `json:"what"`
	N    int    `json:"n"`
}

// App is an app that people sign in to, on one machine: the id of its product in
// the signatures, and the machine as the pass's other records name it. There is one
// for each app and machine, so two machines of one name have one each.
type App struct {
	Product, Device string
}

// Gap is something a pass could not read. Name is what the report lists and
// Reason is a short code, one of the Code constants.
type Gap struct {
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

// AddGap adds a gap once. The first reason for a name stays.
func (o *Output) AddGap(name, reason string) {
	for _, g := range o.Gaps {
		if g.Name == name {
			return
		}
	}
	o.Gaps = append(o.Gaps, Gap{Name: name, Reason: reason})
}

// LeaveOut counts a record of an agent that names no person or machine the report
// can use, and names the gap. The run says how many they are.
func (o *Output) LeaveOut() {
	o.Unattributed++
	o.AddGap(GapRecordsLeftOut, CodePartial)
}

// SortedGaps is a copy of the gaps in name order.
func (o *Output) SortedGaps() []Gap {
	gaps := append([]Gap(nil), o.Gaps...)
	sort.Slice(gaps, func(i, j int) bool { return gaps[i].Name < gaps[j].Name })
	return gaps
}

// The reasons a whole pass failed.
const (
	CodeCredentialRefused = "credential_refused"
	CodeUnreachable       = "unreachable"
	CodeRateLimited       = "rate_limited"
	CodeProviderError     = "provider_error"
	CodeTimeout           = "timeout"
	CodeMissingPermission = "missing_permission"
	CodeNotLicensed       = "not_licensed"
)

// The reasons for a gap.
const (
	// CodeLimitReached means there was more than one pass reads.
	CodeLimitReached  = "limit_reached"
	CodeBudgetSpent   = "budget_spent"
	CodeValuesLeftOut = "values_left_out"
	CodeNotVisible    = "not_visible"
	CodePartial       = "partial"
)

// GapValuesLeftOut is the gap a connector names when it left a value out of
// an agent's evidence, because the schema refused it or a list held more
// than the field takes, so an agent's lists never read as complete when they
// are not. Pair it with CodeValuesLeftOut.
const GapValuesLeftOut = "values-left-out"

// GapRecordsLeftOut is the gap of a pass that left out records of agents, because
// they name no person or machine the report can use. The pass read them all the same,
// so a connector lists it in SideGaps.
const GapRecordsLeftOut = "records-left-out"

// GapRecordsInvalid is the gap of a pass with records that are none under the
// report's own rules, so they are left out: a provider sent an id in a form the
// report does not know, for example. The runner names it, never a connector.
const GapRecordsInvalid = "records-invalid"

// GapNoPublicAPI is the standing gap of a source whose platform publishes no API
// that lists its agents. Such a source reads nothing and cannot be connected. It
// is listed so that the report names the gap.
const GapNoPublicAPI = "no-public-api"

// CodeNotConnected is the code of a job whose settings or credential are
// missing or refused.
const CodeNotConnected = "not_connected"

// RunView is what phase 1 found, for a phase 2 connector to read.
type RunView interface {
	// ReposWithAgents lists the repositories where an agent was found in the code. One
	// that a workflow of the repository starts does not count.
	ReposWithAgents() []string
	// HostsSeen lists hosts that phase 1 saw agents talk to.
	HostsSeen() []string
	// PlatformIDs lists the ids found on one platform.
	PlatformIDs(platform string) []string
	// Synced reports whether the connector with this id read its source.
	Synced(id string) bool
}
