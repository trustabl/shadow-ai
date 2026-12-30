package report

import (
	"slices"
	"strings"
	"time"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/schema"
)

// PageVersion is the version of the page data report.html embeds beside the
// report (docs/html-report.md). It changes when a field goes away or changes
// meaning; a new optional field keeps it.
const PageVersion = "1"

// The outcomes of a push, as the page shows them.
const (
	// PushSending: the report was written before the push ended.
	PushSending = "sending"
	// PushSent: the Console took the report.
	PushSent = "sent"
	// PushFailed: the push failed.
	PushFailed = "failed"
)

// Origins of a source's credential, as the page shows them. The detection
// origins (env, keychain, prompt, found, ambient) are used as they are.
const (
	// OriginBuiltIn is a scan the tool does itself: this machine, the code.
	OriginBuiltIn = "built_in"
)

// Page is what the command that ran knows of the run and the report does not
// hold: report.html shows it in its header, footer and sources. It holds no
// credential and no value read from a credential.
type Page struct {
	// Took is how long the run took. Zero when it was not timed.
	Took time.Duration
	// RunBy is who ran the command: the address the machine scan found for
	// the home that ran it, or else that home's account. Empty when the
	// machine was not scanned.
	RunBy string
	// PowerShell is true when the command ran in PowerShell: a command the page gives that
	// sets a variable is then written for it.
	PowerShell bool
	// Repos is how many repositories the code scan read on this machine. The report names only
	// those in which something was found.
	Repos int
	// Push is where the run sends the report, nil when it does not.
	Push *PagePush
	// Sources are the facts of each source, by id.
	Sources map[string]PageSource
	// Names are the display names of the signature ids the report holds,
	// such as a setup's coding agent or a hook's program.
	Names map[string]string
	// BlockingEvents are the hook events that can stop a call, by the
	// signature id of the coding agent.
	BlockingEvents map[string][]string
	// DeviceAliases are the other names of an agent's machines, by agent id:
	// the report has one name for a machine.
	DeviceAliases map[string][]string
	// Apps are the apps that people sign in to: those on the scanned machine, and those
	// that a source saw on machines whose person it does not know.
	Apps []PageApp
	// Setups are the setups for coding agents in the repos the code scans read. The report
	// holds one only when the Analyzer ran, and never the MCP servers in it. SetupsNoName is
	// how many repos more have one: their name is not known, so they are left out.
	Setups       []PageSetup
	SetupsNoName int
}

// PageSetup is what a repo sets up for everyone who opens it with a coding agent.
type PageSetup struct {
	Repo string `json:"repo"`
	// Client is the coding agent, by its signature id.
	Client string `json:"client"`
	// Files is how many files the repo has of each kind of part, such as a skill.
	Files map[string]int `json:"files,omitempty"`
	// Servers are the MCP servers in its settings files, by name.
	Servers []string `json:"servers,omitempty"`
	// Unread is true when there can be more servers: a file was not read in full, or a name
	// in it cannot be shown.
	Unread bool `json:"unread,omitempty"`
}

// PageApp is an app that people sign in to. It may be an agent, and the machine scan
// reports it as a sign of one.
type PageApp struct {
	Name string `json:"name"`
	// Servers are the MCP servers in its settings files, by name.
	Servers []string `json:"servers,omitempty"`
	// Source is the source that saw the app on other machines, and Machines is how many
	// they are. Both are empty for an app on the scanned machine.
	Source   string `json:"source,omitempty"`
	Machines int    `json:"machines,omitempty"`
	// Listed is true when the report lists the app on this machine, or on these, as an
	// agent, because another source does.
	Listed bool `json:"listed,omitempty"`
}

// PageSource is what the page shows of one source beside the report's entry.
type PageSource struct {
	// Name is the source's display name.
	Name string
	// Origin says where its credential came from: a detection origin, or
	// OriginBuiltIn. Empty when it has none.
	Origin string
	// Where is the values of its address settings, such as a domain, a
	// tenant or a region, as given. Never a credential.
	Where string
	// Took is how long its pass took, when Timed.
	Took  time.Duration
	Timed bool
	// Counts says how much of what the pass read it could use, for a source
	// that counts it.
	Counts []connector.Count
	// Standing are the gaps that do not make the source partly read: what it can
	// never see. The others say what this run left out.
	Standing []string
	// Setup is a sentence that says what a source that was not read needs,
	// for one that the connect command cannot set up here. It may name
	// variables and files, and holds no value. Empty for any other source.
	Setup string
	// LeftOut says which flag left the source out of this run, such as "left
	// out with --skip". Such a source may well be set up, whatever Setup says.
	// Empty for any other.
	LeftOut string
}

// PagePush says where the run sends the report and how it went.
type PagePush struct {
	// To is the Console's host, with no path and no credential.
	To string
	// Outcome is PushSending, PushSent or PushFailed.
	Outcome string
}

// pageData is the page data as report.html embeds it, beside the report.
type pageData struct {
	Version    string                `json:"version"`
	Ms         *int64                `json:"ms,omitempty"`
	Machine    string                `json:"machine,omitempty"`
	RunBy      string                `json:"run_by,omitempty"`
	Org        string                `json:"org,omitempty"`
	PowerShell bool                  `json:"powershell,omitempty"`
	Repos      int                   `json:"repos,omitempty"`
	Push       *pushData             `json:"push,omitempty"`
	Sources    map[string]pageSource `json:"sources,omitempty"`
	Names      map[string]string     `json:"names,omitempty"`
	// BlockingEvents are the hook events that can stop a call, by coding agent.
	BlockingEvents map[string][]string `json:"blocking_events,omitempty"`
	Aliases        map[string][]string `json:"device_aliases,omitempty"`
	Apps           []PageApp           `json:"apps,omitempty"`
	Setups         []PageSetup         `json:"setups,omitempty"`
	SetupsNoName   int                 `json:"setups_no_name,omitempty"`
	// Members are, for each agent entry in order, the indexes of its
	// observations in the report's observations.
	Members [][]int `json:"members"`
	// Unlisted are the indexes of the agent observations no entry names.
	Unlisted []int `json:"unlisted"`
}

type pushData struct {
	To      string `json:"to"`
	Outcome string `json:"outcome"`
}

type pageSource struct {
	Name     string            `json:"name"`
	Origin   string            `json:"origin,omitempty"`
	Where    string            `json:"where,omitempty"`
	Ms       *int64            `json:"ms,omitempty"`
	Counts   []connector.Count `json:"counts,omitempty"`
	Standing []string          `json:"standing,omitempty"`
	Setup    string            `json:"setup,omitempty"`
	// LeftOut is why a flag left the source out of the run.
	LeftOut string `json:"left_out,omitempty"`
}

// dataOf builds the page data of the sorted report s.
func dataOf(s *schema.Report, p Page) pageData {
	d := pageData{
		Version:        PageVersion,
		Machine:        machineOf(s),
		RunBy:          p.RunBy,
		Org:            orgOf(p.RunBy),
		PowerShell:     p.PowerShell,
		Repos:          p.Repos,
		Names:          p.Names,
		BlockingEvents: p.BlockingEvents,
		Aliases:        p.DeviceAliases,
		Apps:           p.Apps,
		Setups:         p.Setups,
		SetupsNoName:   p.SetupsNoName,
		Members:        membersOf(s),
		Unlisted:       Unlisted(s),
	}
	if d.Unlisted == nil {
		d.Unlisted = []int{}
	}
	if p.Took > 0 {
		d.Ms = millis(p.Took)
	}
	if p.Push != nil {
		d.Push = &pushData{To: p.Push.To, Outcome: p.Push.Outcome}
	}
	if len(p.Sources) > 0 {
		d.Sources = make(map[string]pageSource, len(p.Sources))
		for id, src := range p.Sources {
			ps := pageSource{Name: src.Name, Origin: src.Origin, Where: src.Where, Counts: src.Counts, Standing: src.Standing, Setup: src.Setup, LeftOut: src.LeftOut}
			if src.Timed {
				ps.Ms = millis(src.Took)
			}
			d.Sources[id] = ps
		}
	}
	return d
}

func millis(d time.Duration) *int64 {
	ms := d.Milliseconds()
	return &ms
}

// machineOf is the name of the machine the run scanned, as its device
// observation gives it, or "" when the machine was not scanned.
func machineOf(s *schema.Report) string {
	for _, o := range s.Observations {
		if o.Kind != schema.KindDevice || o.Connector != "endpoint" {
			continue
		}
		if name, ok := o.Attributes["device"].(string); ok && name != "" {
			return name
		}
		if name, ok := strings.CutPrefix(o.Source, "device:"); ok {
			return name
		}
	}
	return ""
}

// membersOf lists, for each agent entry, the indexes of its observations.
func membersOf(s *schema.Report) [][]int {
	at := map[string]int{}
	for i, id := range contentIDs(s) {
		if id != "" {
			if _, seen := at[id]; !seen {
				at[id] = i
			}
		}
	}
	out := make([][]int, len(s.Agents))
	for i, a := range s.Agents {
		out[i] = []int{}
		for _, id := range a.Observations {
			if j, ok := at[id]; ok {
				out[i] = append(out[i], j)
			}
		}
		slices.Sort(out[i])
	}
	return out
}
