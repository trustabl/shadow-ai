package report

import (
	"cmp"
	"fmt"
	"io"
	"slices"
	"strings"
	"unicode"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/schema"
	"github.com/trustabl/shadow-ai/signatures"
)

// clean replaces every control character, format character (bidi overrides,
// zero width marks) and line or paragraph separator with a question mark, so
// a name from a repo or a source cannot move the cursor, recolor the
// terminal or reorder the text.
func clean(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp) {
			return '?'
		}
		return r
	}, s)
}

// columnLabel names a recommendation column. A column this build does not
// know is printed as given.
func columnLabel(c string) string {
	switch c {
	case "found":
		return "Found"
	case "owner":
		return "Owner"
	case "touches":
		return "Touches"
	case "risks":
		return "Risks"
	}
	return clean(c)
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

func bandWord(band string) string {
	switch band {
	case "high":
		return "High"
	case "medium":
		return "Medium"
	case "low":
		return "Low"
	}
	return "Not scored"
}

// pseudonymized reports whether r says that its names are stand-ins.
func pseudonymized(r *schema.Report) bool { return r.Run != nil && r.Run.Pseudonymized }

// NoFullDiskAccess says what to do about folders that macOS keeps from the scan.
const NoFullDiskAccess = "macOS did not let this program read some folders, such as those of Chrome, Edge or Brave. " +
	"The app that runs it usually needs Full Disk Access (System Settings, Privacy & Security)."

// Summary prints what the run found and what it could not see: how much was
// read, the agents by band, what changed since the last run, what was not
// checked, the sources, the connectors that would fill blank columns, and
// where the files went.
// Missing data is said as missing, never as clean.
func Summary(w io.Writer, r *schema.Report, page Page, out Written, catalog []connector.Info) error {
	var b strings.Builder
	line := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }
	if r == nil {
		r = &schema.Report{}
	}

	// A status this build does not know counts as failed, so it is never
	// dropped from the summary.
	byStatus := map[string][]string{}
	statusOf := map[string]string{}
	for _, s := range r.Sources {
		st := s.Status
		switch st {
		case "used", "partial", "failed", "not_connected", "skipped":
		default:
			st = "failed"
		}
		byStatus[st] = append(byStatus[st], s.ID)
		statusOf[s.ID] = s.Status
	}
	used := len(byStatus["used"])
	ran := used + len(byStatus["partial"]) + len(byStatus["failed"])
	switch {
	case ran == 0:
		line("Partial view: no source was read.")
	case used < ran:
		line("Partial view: %d of %d sources read in full.", used, ran)
	}

	days, dated := signaturesAge(r)
	if dated {
		line("Detection data: %s, %d %s old.", clean(r.Tool.Signatures), days, plural(days, "day", "days"))
		if days > signatures.MaxAgeDays {
			line("Warning: the detection data is %d days old. Load a newer bundle with --signatures FILE.", days)
		}
	} else {
		line("Detection data: date unknown.")
	}

	unlisted := len(Unlisted(r))
	total := len(r.Agents) + unlisted
	if total == 0 {
		line("Agents: none found in what was read.")
	} else {
		var high, medium, low, unscored int
		partial := map[string]int{}
		for _, a := range r.Agents {
			switch a.Band {
			case "high":
				high++
			case "medium":
				medium++
			case "low":
				low++
			default:
				unscored++
			}
			if a.ScorePartial {
				switch a.Band {
				case "high", "medium", "low":
					partial[a.Band]++
				default:
					partial[""]++
				}
			}
		}
		line("Agents: %d (High %d, Medium %d, Low %d)", total, high, medium, low)
		var partialParts []string
		for _, band := range []string{"high", "medium", "low", ""} {
			if n := partial[band]; n > 0 {
				partialParts = append(partialParts, fmt.Sprintf("%s %d", bandWord(band), n))
			}
		}
		if len(partialParts) > 0 {
			line("  Scores shown as \"at least\" (some factors not checked): %s", strings.Join(partialParts, ", "))
		}
		if unscored > 0 {
			line("  Not scored: %d", unscored)
		}
		if unlisted > 0 {
			line("  Low confidence, no id: %d", unlisted)
		}
	}
	for _, l := range changeLines(r) {
		line("%s", l)
	}

	few := func(names []string) string {
		named := strings.Join(names[:min(len(names), 3)], ", ")
		if n := len(names) - 3; n > 0 {
			named += fmt.Sprintf(" and %d more", n)
		}
		return named
	}
	unlistedIn := func(what string, names []string) {
		if len(names) > 0 {
			line("%s not listed here: %d (%s)", what, len(names), few(names))
		}
	}
	unlistedIn("Repos that may hold agents", maybeRepos(r))
	unlistedIn("Apps on this machine that may be agents", maybeApps(page, ""))
	for _, id := range appSources(page) {
		unlistedIn("Apps on machines in "+cmp.Or(clean(page.Sources[id].Name), clean(id))+" that may be agents", maybeApps(page, id))
	}
	if servers, repos, more := repoServers(page); repos > 0 {
		atLeast := ""
		if more {
			atLeast = "at least "
		}
		line("MCP servers that repos set up for coding agents: %s%d in %d %s (%s)", atLeast, len(servers), repos, plural(repos, "repo", "repos"), few(servers))
	}

	notChecked := map[string]int{}
	var unowned, ownerUnknown, weak int
	for _, a := range r.Agents {
		for _, n := range sortedStrings(a.NotChecked) {
			notChecked[n]++
		}
		switch {
		case a.Unowned:
			unowned++
		case a.Owner == nil:
			ownerUnknown++
		case a.Owner.Strength == "weak":
			weak++
		}
	}
	if len(notChecked) > 0 {
		names := make([]string, 0, len(notChecked))
		for n := range notChecked {
			names = append(names, n)
		}
		slices.Sort(names)
		parts := make([]string, len(names))
		for i, n := range names {
			parts[i] = fmt.Sprintf("%s %d", clean(n), notChecked[n])
		}
		line("Not checked: %s", strings.Join(parts, ", "))
	}
	var owners []string
	if unowned > 0 {
		owners = append(owners, fmt.Sprintf("%d unowned", unowned))
	}
	if ownerUnknown > 0 {
		owners = append(owners, fmt.Sprintf("%d not checked", ownerUnknown))
	}
	if weak > 0 {
		owners = append(owners, fmt.Sprintf("%d suggested only", weak))
	}
	if len(owners) > 0 {
		line("Owners: %s", strings.Join(owners, ", "))
	}

	problems := map[string]string{}
	for _, s := range r.Sources {
		problems[s.ID] = s.Problem
	}
	for _, g := range []struct{ status, label string }{
		{"used", "used"}, {"partial", "partly read"}, {"failed", "failed"},
		{"not_connected", "not connected"}, {"skipped", "skipped"},
	} {
		ids := sortedStrings(byStatus[g.status])
		if len(ids) == 0 {
			continue
		}
		for i, id := range ids {
			ids[i] = clean(id)
			if g.status == "failed" && problems[id] != "" {
				ids[i] += " (" + clean(problems[id]) + ")"
			}
		}
		line("Sources %s: %s", g.label, strings.Join(ids, ", "))
	}
	if slices.ContainsFunc(r.Sources, func(s schema.SourceEntry) bool { return slices.Contains(s.Gaps, schema.GapNoFullDiskAccess) }) {
		line("%s", NoFullDiskAccess)
	}

	var untested []string
	for _, s := range r.Sources {
		if s.Tested == "untested" && (s.Status == "used" || s.Status == "partial" || s.Status == "failed") {
			untested = append(untested, clean(s.ID))
		}
	}
	if len(untested) > 0 {
		slices.Sort(untested)
		line("Untested, use at your own risk: %s (never run against a real account)", strings.Join(untested, ", "))
	}

	free := map[string]bool{}
	for _, info := range catalog {
		free[info.ID] = info.Free
	}
	known := func(id string) bool {
		return slices.ContainsFunc(catalog, func(i connector.Info) bool { return i.ID == id })
	}
	for _, rec := range r.Recommendations {
		var connect, fix []string
		for _, id := range rec.Connectors {
			switch statusOf[id] {
			case "failed":
				fix = append(fix, id)
			case "partial":
				fix = append(fix, id)
			default:
				connect = append(connect, id)
			}
		}
		slices.SortStableFunc(connect, func(x, y string) int {
			// Free ones first, then the rest, then ids the catalog does not know.
			rank := func(id string) int {
				switch {
				case !known(id):
					return 2
				case free[id]:
					return 0
				}
				return 1
			}
			return cmp.Or(cmp.Compare(rank(x), rank(y)), cmp.Compare(x, y))
		})
		slices.Sort(fix)
		fixNames := make([]string, len(fix))
		for i, id := range fix {
			fixNames[i] = clean(id) + " (failed)"
			if statusOf[id] == "partial" {
				fixNames[i] = clean(id) + " (partly read)"
			}
		}
		if len(connect) == 0 && len(fixNames) == 0 {
			continue
		}
		var head string
		if rec.Column == "found" && total == 0 {
			head = "No agents found."
			if len(connect) > 0 {
				head += " To look further, " + howToRead(connect, free, false) + "."
			}
		} else {
			blank := "blank"
			if rec.Column == "owner" && weak > 0 {
				blank = "blank or only suggested"
			}
			head = fmt.Sprintf("%s is %s for %d of %d %s.", columnLabel(rec.Column), blank, rec.Agents, total,
				plural(total, "agent", "agents"))
			if how := howToRead(connect, free, true); how != "" {
				head += " " + strings.ToUpper(how[:1]) + how[1:] + "."
			}
		}
		if len(fixNames) > 0 {
			head += " Fix: " + strings.Join(fixNames, ", ") + "."
		}
		line("%s", head)
	}

	for _, p := range out.Paths {
		line("Report: %s", clean(p))
	}
	holds := "names people and devices"
	if pseudonymized(r) {
		holds = "lists your agents and their risks"
		line("Pseudonymized: the names of people, accounts and machines in the report are stand-ins.")
	}
	if out.InWorkTree {
		line("Warning: the report folder is inside a git work tree. The report %s: keep it out of commits.", holds)
	}
	_, err := io.WriteString(w, b.String())
	return err
}

// maxNamed is how many sources to connect one line of the summary names.
const maxNamed = 8

// howToRead says how the next run gets to read these sources too, which this one did
// not. The code scan and the machine scan are part of this program, so they are run and
// never connected. seen says that there are agents: it is their repos and machines that
// were not read.
func howToRead(ids []string, free map[string]bool, seen bool) string {
	var ways, names []string
	more := 0
	for _, id := range ids {
		switch {
		case id == "code" && seen:
			ways = append(ways, "scan their repos with --repo")
		case id == "code":
			ways = append(ways, "scan a repo with --repo")
		case id == "endpoint" && seen:
			ways = append(ways, `run "trustabl-discover endpoint" on their machines, for a report of each`)
		case id == "endpoint":
			ways = append(ways, "scan this machine too")
		case len(names) == maxNamed:
			more++
		case free[id]:
			names = append(names, clean(id)+" (free)")
		default:
			names = append(names, clean(id))
		}
	}
	if len(names) == 0 {
		return strings.Join(ways, " or ")
	}
	connect := "connect: " + strings.Join(names, ", ")
	if more > 0 {
		connect += fmt.Sprintf(" and %d more (trustabl-discover sources lists them)", more)
	}
	if len(ways) == 0 {
		return connect
	}
	return strings.Join(ways, ", ") + ", or " + connect
}

// gateScoreNote follows the gate's first line. The gate scores an agent
// without the time it has gone without governance (risk.AssessForGate), so
// its score can be lower than the report's, and an agent the report puts in a
// band can miss that band here. It shows also when no agent met the threshold.
const gateScoreNote = "Gate scores leave out the time an agent has gone without governance, so they can be lower than the report's.\n"

// Gate prints the result of --fail-on: how many agents met the threshold,
// a note that its scores leave out the time without governance, then one
// line for each agent with its score, band and top risk. A partial score
// reads "at least". An agent whose risks were not checked says so, and is
// never shown as having none. At the end it says which agents were counted, when
// that is not every one.
func Gate(w io.Writer, threshold string, met []schema.Agent, scope GateScope) error {
	var b strings.Builder
	t := clean(threshold)
	if len(met) == 0 {
		fmt.Fprintf(&b, "Gate --fail-on %s: no agent met it.\n", t)
	} else {
		fmt.Fprintf(&b, "Gate --fail-on %s: %d %s met it.\n", t, len(met), plural(len(met), "agent", "agents"))
	}
	b.WriteString(gateScoreNote)
	for _, a := range met {
		score := "not scored"
		if a.Score != nil {
			score = fmt.Sprintf("score %d", *a.Score)
			if a.ScorePartial {
				score = fmt.Sprintf("score at least %d", *a.Score)
			}
			score += ", " + bandWord(a.Band)
		}
		var risk string
		switch {
		case len(a.Risks) > 0:
			top := topRisk(a.Risks)
			risk = fmt.Sprintf("top risk: %s, %s", top.Signal, top.Severity)
		case slices.Contains(a.NotChecked, "risks"):
			risk = "risks not checked"
		default:
			risk = "no risks found"
		}
		fmt.Fprintf(&b, "  %s %s (%s): %s; %s\n", clean(a.ID), clean(a.Name), clean(a.AgentType), score, clean(risk))
	}
	for _, l := range scope.lines() {
		b.WriteString(l + "\n")
	}
	_, err := io.WriteString(w, b.String())
	return err
}

func topRisk(risks []schema.Risk) schema.Risk {
	rank := func(s string) int {
		i := slices.Index([]string{"critical", "high", "medium", "low"}, s)
		if i < 0 {
			return 4
		}
		return i
	}
	return slices.MinFunc(risks, func(x, y schema.Risk) int {
		return cmp.Or(cmp.Compare(rank(x.Severity), rank(y.Severity)), cmp.Compare(x.Signal, y.Signal))
	})
}

// maybeApps are the apps that may be agents and that the report does not list, as a source
// saw them on machines, or on this one when source is empty.
func maybeApps(page Page, source string) []string {
	var out []string
	for _, app := range page.Apps {
		if app.Listed || app.Source != source {
			continue
		}
		name := clean(app.Name)
		if source != "" {
			name += fmt.Sprintf(" on %d %s", app.Machines, plural(app.Machines, "machine", "machines"))
		}
		out = append(out, name)
	}
	return out
}

// appSources are the sources that saw such apps on machines, in order.
func appSources(page Page) []string {
	var out []string
	for _, app := range page.Apps {
		if app.Source != "" && !slices.Contains(out, app.Source) {
			out = append(out, app.Source)
		}
	}
	return out
}

// repoServers are the MCP servers that repos set up for coding agents, by name, and how
// many repos set one up. more is true when there can be others.
func repoServers(page Page) (servers []string, repos int, more bool) {
	with := map[string]bool{}
	for _, s := range page.Setups {
		more = more || s.Unread
		for _, name := range s.Servers {
			with[s.Repo] = true
			servers = append(servers, clean(name))
		}
	}
	slices.Sort(servers)
	return slices.Compact(servers), len(with), more
}

// maybeRepos are the repos that may hold agents the report does not list, by name.
func maybeRepos(r *schema.Report) []string {
	var out []string
	for _, o := range r.Observations {
		if repo, ok := strings.CutPrefix(o.Source, "repo:"); ok && o.Kind == schema.KindLead {
			out = append(out, clean(repo))
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}
