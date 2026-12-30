package run

import (
	"cmp"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/trustabl/shadow-ai/code"
	"github.com/trustabl/shadow-ai/compare"
	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/endpoint"
	"github.com/trustabl/shadow-ai/repos"
	"github.com/trustabl/shadow-ai/schema"
)

// The next run compares what both runs read, so each source says which places it
// covered and in which of them each observation was found. An agent that is only out
// of view is then not gone, and one that was never looked for is not new.
//
// What a place is made of must stay the same between versions. When it changes,
// everything found there before reads as another place until it lapses.

// scope says which settings of a source name what it reads. Every setting is in it:
// one that does not name what is read is in how.
type scope struct {
	account []string // together they say whose data is read
	each    string   // a list, and each item of it is a place of its own
	kind    string   // the kind of those places
	in      []string // say where those items are
	how     []string
}

// The sources with a way of their own to say what they cover.
const (
	cardsID      = "a2a-cards"
	agent365ID   = "agent-365"
	studioID     = "copilot-studio"
	kubernetesID = "cluster-kubernetes"
)

// declared is how sure it is that a workload is an agent when it says so itself.
const declared = 100

// scopes is every connector but the ones that read AWS. How far back a source of
// traces looks is part of what it reads: a longer look back finds agents that were
// there all along.
var scopes = map[string]scope{
	cardsID:             {each: "hosts", kind: "host"},
	agent365ID:          {account: []string{"tenant_id"}, how: []string{"client_id"}},
	"agentforce":        {account: []string{"my_domain_url"}, how: []string{"client_id", "api_version"}},
	"azure-devops":      {each: "orgs", kind: "org", how: []string{"max_repos"}},
	"bitbucket":         {each: "orgs", kind: "org", how: []string{"max_repos"}},
	"chrome-enterprise": {account: []string{"admin_email", "customer"}},
	kubernetesID:        {account: []string{"name", "api_url", "kubeconfig", "context"}, how: []string{"ca_file", "token_file", "registries"}},
	"contextforge":      {account: []string{"url"}},
	studioID:            {account: []string{"tenant_id", "dataverse"}, how: []string{"client_id"}},
	"entra":             {account: []string{"tenant_id"}, how: []string{"client_id"}},
	"fleet":             {account: []string{"url"}},
	"github":            {each: "orgs", kind: "org", in: []string{"url"}, how: []string{"app_id", "max_repos"}},
	"gitlab":            {each: "orgs", kind: "org", in: []string{"url"}, how: []string{"max_repos"}},
	"google-workspace":  {account: []string{"admin_email", "customer"}},
	"jaeger":            {account: []string{"url", "days"}},
	"litellm":           {account: []string{"url"}},
	"m365":              {account: []string{"tenant_id"}, how: []string{"client_id"}},
	"n8n":               {account: []string{"url"}},
	"okta":              {account: []string{"domain"}, how: []string{"client_id", "key_id"}},
	"onepassword":       {},
	"openai-frontier":   {},
	"opentelemetry":     {account: []string{"path"}},
	"slack":             {},
	"tempo":             {account: []string{"url", "tenant", "days"}},
}

// scopeOf is the scope of a connector. The ones that read AWS are known by how they
// sign in, since they are all pointed at regions in the same way.
func scopeOf(info connector.Info) (scope, bool) {
	has := func(setting string) bool {
		return slices.ContainsFunc(info.Spec.Settings, func(f connector.Field) bool { return f.Name == setting })
	}
	if !has("role_arn") {
		s, ok := scopes[info.ID]
		return s, ok
	}
	s := scope{each: "regions", kind: "region", how: []string{"role_arn", "external_id", "profile"}}
	if has("registries") {
		s.how = append(s.how, "registries")
	}
	return s, true
}

// area is what a run read of one source.
type area struct {
	places []compare.Place
	way    compare.Way
	// tool is the version of the Analyzer, for a source it takes part in.
	tool string
	// of is where an observation was found, and how that was read.
	of func(schema.Observation) ([]compare.Place, compare.Way)
}

// seenRun is what the run told a pass about the sources read before it.
type seenRun struct {
	repos  []string // where an agent was found
	studio bool     // Copilot Studio was read
}

// connectorArea is what one pass covered. scans is what the code scan found in the
// repos that were cloned.
func connectorArea(info connector.Info, settings map[string]string, res connector.Result, seen seenRun, scans []*code.Result) area {
	s, _ := scopeOf(info)
	var found []schema.Observation
	if res.Output != nil {
		found = res.Output.Observations
	}
	item := func(v string) compare.Place {
		return compare.PlaceOf(s.kind, append(valuesOf(settings, s.in), v)...)
	}
	items := listOf(settings, s.each)
	a := area{way: wayOfPass(info, res)}
	for _, v := range items {
		a.places = append(a.places, item(v))
	}
	var of func(schema.Observation) []compare.Place
	switch s.kind {
	case "host":
		// Another source can name a host too. One that was asked and did not say whether
		// it has an agent is read only in part.
		at := func(host string) []compare.Place {
			return []compare.Place{item(tidy(host)), compare.PlaceOf("part", "host", tidy(host))}
		}
		of = func(obs schema.Observation) []compare.Place { return at(strings.TrimPrefix(obs.Source, "a2a:")) }
		if res.Output != nil {
			for _, host := range res.Output.HostsRead {
				a.places = append(a.places, at(host)...)
			}
		}
	case "org":
		return repoArea(a, info, res, scans, items, item)
	case "region":
		account := awsAccount(settings["role_arn"], found)
		regions := a.places
		a.places = append(slices.Clone(regions), account)
		of = func(obs schema.Observation) []compare.Place {
			if id, region := awsPlace(obs); id != "" {
				return []compare.Place{compare.PlaceOf("account", id), item(region)}
			}
			return a.places
		}
	default:
		account := s.accountOf(settings)
		if info.ID == kubernetesID {
			account = s.clusterOf(settings, res.Output)
		}
		a.places = append(a.places, account)
		of = func(schema.Observation) []compare.Place { return []compare.Place{account} }
	}

	// What another source has to say first. A workload whose image names a repo with an
	// agent is one because of that, unless it says so itself. Agent 365 leaves the agents
	// that Copilot Studio built to that source, and lists them under other ids when it was
	// not read.
	needs := func(schema.Observation) (compare.Place, bool) { return "", false }
	switch {
	case slices.Contains(s.how, "registries"):
		if len(listOf(settings, "registries")) > 0 {
			for _, repo := range seen.repos {
				a.places = append(a.places, compare.PlaceOf("from", repo))
			}
		}
		needs = func(obs schema.Observation) (compare.Place, bool) {
			repo, _ := obs.Evidence["source"].(string)
			return compare.PlaceOf("from", repo), obs.Confidence < declared && slices.Contains(seen.repos, repo)
		}
	case info.ID == agent365ID:
		studio := compare.PlaceOf("from", studioID, map[bool]string{true: "read", false: "not read"}[seen.studio])
		a.places = append(a.places, studio)
		needs = func(obs schema.Observation) (compare.Place, bool) {
			return studio, obs.Evidence["built_with"] == studioID || obs.Evidence["platform"] == studioID
		}
	}
	a.of = func(obs schema.Observation) ([]compare.Place, compare.Way) {
		places := of(obs)
		if p, ok := needs(obs); ok {
			places = append(slices.Clone(places), p)
		}
		return places, a.way
	}
	a.places = placeSet(a.places)
	return a
}

// repoArea is what a pass over the repos of organizations covered: a holds them, and
// orgs are their names.
func repoArea(a area, info connector.Info, res connector.Result, scans []*code.Result, orgs []string, place func(string) compare.Place) area {
	all := a.places
	a.places = placeSet(append(slices.Clone(all), partsRead(info.SideGaps, func(gap string) bool {
		return slices.ContainsFunc(res.Gaps, func(g connector.Gap) bool { return g.Name == gap })
	})...))
	gaps := map[string][]string{} // of each repo
	for _, scan := range scans {
		a.tool = cmp.Or(a.tool, scan.AnalyzerVersion)
		for _, r := range scan.Repos {
			gaps[r.Name] = append(gaps[r.Name], degrading(r.Gaps)...)
		}
	}
	// A group can be named beside the one it is in, and the wider one covers it.
	orgs = slices.Clone(orgs)
	slices.SortFunc(orgs, func(a, b string) int { return cmp.Compare(len(a), len(b)) })
	orgOf := func(path string) []compare.Place {
		for _, org := range orgs {
			if strings.HasPrefix(strings.ToLower(path)+"/", org+"/") {
				return []compare.Place{place(org)}
			}
		}
		return slices.Clone(all)
	}
	a.of = func(obs schema.Observation) ([]compare.Place, compare.Way) {
		repo, ok := strings.CutPrefix(obs.Source, "repo:")
		if !ok { // an app that is installed on an organization
			return append(orgOf(strings.TrimPrefix(obs.Fingerprint, "platform:"+info.ID+":")), sidePart(repos.GapInstalledApps)), compare.Full
		}
		_, path, _ := strings.Cut(repo, "/")
		return withPart(orgOf(path), obs), wayOf(gaps[repo])
	}
	return a
}

// leakPlaces is where GitHub said whether a key was leaked in a repo.
func leakPlaces(a area, repo string) []compare.Place {
	places, _ := a.of(schema.Observation{Source: "repo:" + repo})
	return append(places, sidePart(repos.GapLeakedKeys))
}

// codeArea is what the scan of the local repos covered.
func codeArea(res *code.Result) area {
	a := area{way: wayOf(degrading(res.Gaps)), tool: res.AnalyzerVersion}
	type repo struct {
		places []compare.Place
		gaps   []string
	}
	byName := map[string]repo{}
	for _, r := range res.Repos {
		if r.Name == "" {
			continue
		}
		place := compare.PlaceOf("repo", r.Name, folderInRepo(r.Path))
		a.places = append(a.places, place)
		byName[r.Name] = repo{append(byName[r.Name].places, place), append(byName[r.Name].gaps, degrading(r.Gaps)...)}
	}
	a.places = placeSet(append(a.places, partsRead(code.SideGaps(), func(gap string) bool { return slices.Contains(res.Gaps, gap) })...))
	a.of = func(obs schema.Observation) ([]compare.Place, compare.Way) {
		r := byName[strings.TrimPrefix(obs.Source, "repo:")]
		return withPart(slices.Clone(r.places), obs), wayOf(r.gaps)
	}
	return a
}

// folderInRepo is a folder as its repo knows it: "" for all of the repo, else its
// path in it.
func folderInRepo(dir string) string {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return ""
	}
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		abs = real
	}
	for root := abs; ; root = filepath.Dir(root) {
		if _, err := os.Lstat(filepath.Join(root, ".git")); err == nil {
			if rel, err := filepath.Rel(root, abs); err == nil && rel != "." {
				return filepath.ToSlash(rel)
			}
			return ""
		}
		if filepath.Dir(root) == root {
			return ""
		}
	}
}

// machineArea is what the scan of this machine covered. An agent is in every home
// that says something of it, and Windows keeps a part of a home in its registry, which
// can be read while the account is signed in. An administrator's scan reads every home
// there is, so it covers the ones that are no more.
func machineArea(res *endpoint.Result, elevated bool) area {
	machine := machinePlace(res.Machine)
	placesOf := func(h endpoint.Home) []compare.Place {
		path := strings.TrimRight(filepath.ToSlash(h.Path), "/")
		if res.Machine.OS != "linux" {
			path = strings.ToLower(path)
		}
		out := []compare.Place{compare.PlaceOf("home", path)}
		if h.SID != "" && !h.Unloaded {
			out = append(out, compare.PlaceOf("part", "registry", path))
		}
		return out
	}
	a := area{places: []compare.Place{machine}}
	for _, h := range res.Homes {
		a.places = append(a.places, placesOf(h)...)
	}
	if elevated && res.Gaps[endpoint.GapOtherAccounts] == 0 {
		a.places = append(a.places, compare.Every("home"))
		if !slices.ContainsFunc(res.Homes, func(h endpoint.Home) bool { return h.Unloaded }) {
			a.places = append(a.places, compare.Every("part"))
		}
	}
	a.places = placeSet(a.places)
	var gaps []string
	for gap, n := range res.Gaps {
		switch {
		case n <= 0:
		case endpoint.MakesPartial(gap):
			gaps = append(gaps, gap)
		case slices.Contains(unread, gap): // how many, since the scan does not say which
			gaps = append(gaps, gap+"="+strconv.Itoa(n))
		}
	}
	a.way = wayOf(gaps)

	homes := map[string][]compare.Place{} // by client
	add := func(client string, h *endpoint.Home) {
		if h != nil {
			homes[client] = append(homes[client], placesOf(*h)...)
		}
	}
	for _, f := range res.Findings {
		if f.Product != nil {
			add(f.Product.ID, f.Home)
		}
	}
	for _, p := range res.Parts {
		add(p.Client, p.Home)
	}
	for _, m := range res.MCP {
		add(m.Client, m.Home)
	}
	a.of = func(obs schema.Observation) ([]compare.Place, compare.Way) {
		client := strings.TrimPrefix(obs.Fingerprint, "process:")
		return placeSet(append([]compare.Place{machine}, homes[client]...)), a.way
	}
	return a
}

// unread are the gaps of a machine scan that stand for files with something in them that
// it could not read. It counts the machine as read in full all the same.
var unread = []string{endpoint.GapUnparsed, schema.GapSkippedPlaceholder, schema.GapSkippedSpecialFile}

// machinePlace is a machine by its strongest key, and by its name when it has none:
// the ids of its agents are made the same way.
func machinePlace(m endpoint.Machine) compare.Place {
	return compare.PlaceOf("machine", cmp.Or(m.UUIDKey, m.SerialKey, schema.KeyDeviceName+":"+m.Name))
}

// A side gap says that one part of a source was not read, which only matters to what
// is found in that part.
func sidePart(gap string) compare.Place { return compare.PlaceOf("part", gap) }

func partsRead(sideGaps []string, notRead func(gap string) bool) []compare.Place {
	var out []compare.Place
	for _, gap := range sideGaps {
		if !notRead(gap) {
			out = append(out, sidePart(gap))
		}
	}
	return out
}

// withPart is places, and for the agent of a workflow file the part they are read in.
func withPart(places []compare.Place, obs schema.Observation) []compare.Place {
	if obs.Evidence["platform"] == "github-actions" {
		places = append(places, sidePart(code.GapWorkflowFilesNotRead))
	}
	return places
}

// accountOf is whose data the settings say is read.
func (s scope) accountOf(settings map[string]string) compare.Place {
	values := valuesOf(settings, s.account)
	if !slices.ContainsFunc(values, func(v string) bool { return v != "" }) {
		return compare.UnknownAccount
	}
	return compare.PlaceOf("account", values...)
}

// clusterOf is the cluster that was read. A kubeconfig alone does not name it, since
// what it points at can change: then the read does.
func (s scope) clusterOf(settings map[string]string, read *connector.Output) compare.Place {
	switch {
	case cmp.Or(valuesOf(settings, []string{"name", "api_url", "context"})...) != "":
		return s.accountOf(settings)
	case read == nil || read.ClusterRead == "":
		return compare.UnknownAccount
	}
	return s.accountOf(map[string]string{"name": read.ClusterRead, "kubeconfig": settings["kubeconfig"]})
}

// awsAccount is the AWS account of the role that reads, else the one that all that was
// found is in.
func awsAccount(role string, found []schema.Observation) compare.Place {
	id := ""
	if parts := strings.Split(strings.TrimSpace(role), ":"); len(parts) > 4 {
		id = parts[4]
	}
	if id == "" {
		for _, obs := range found {
			switch at, _ := awsPlace(obs); {
			case at == "" || id != "" && at != id:
				return compare.UnknownAccount
			default:
				id = at
			}
		}
	}
	if id == "" {
		return compare.UnknownAccount
	}
	return compare.PlaceOf("account", id)
}

// awsPlace is the account and the region of what an AWS source found.
func awsPlace(obs schema.Observation) (account, region string) {
	if at, ok := strings.CutPrefix(obs.Source, "aws-ecs:"); ok {
		account, region, _ = strings.Cut(at, "/")
		return account, region
	}
	at, _ := obs.Evidence["environment"].(string)
	account, region, ok := strings.Cut(at, ":")
	if !ok {
		return "", ""
	}
	return account, region
}

// valuesOf is the values of some settings, each in one way to write it. A list is in
// order, whatever order it was given in.
func valuesOf(settings map[string]string, names []string) []string {
	var out []string
	for _, name := range names {
		v := strings.TrimSpace(settings[name])
		switch {
		case v == "":
		case name == "path" || name == "kubeconfig":
			if abs, err := filepath.Abs(v); err == nil {
				v = abs
			}
		default:
			v = strings.Join(listOf(settings, name), ",")
		}
		out = append(out, v)
	}
	return out
}

func listOf(settings map[string]string, name string) []string {
	var out []string
	for _, v := range connector.SplitList(settings[name]) {
		out = append(out, tidy(v))
	}
	return sortedSet(out)
}

// tidy is one name for one thing: the address of a host with nothing after it is the
// host.
func tidy(v string) string {
	v = strings.TrimRight(strings.ToLower(strings.TrimSpace(v)), "/")
	if u, err := url.Parse(v); err == nil && u.Scheme == "https" && u.Path == "" && u.RawQuery == "" {
		return u.Host
	}
	return v
}

func placeSet(list []compare.Place) []compare.Place {
	out := slices.Clone(list)
	slices.Sort(out)
	return slices.Compact(out)
}

// cutShort are the reasons of a gap that say a read was cut short, and the names of
// those that give no reason. The next read is never cut in the same place.
var cutShort = []string{
	connector.CodeTimeout, connector.CodeRateLimited, connector.CodeBudgetSpent, connector.CodeUnreachable, connector.CodeProviderError, connector.CodeLimitReached,
	code.GapAnalyzerTimeout, code.GapAnalyzerFailed, code.GapAnalyzerBadOutput, code.GapGitFailed, schema.GapScanDeadline, schema.GapSkippedCap,
}

// wayOf is the way of a read that left out what these gaps say.
func wayOf(gaps []string) compare.Way {
	if slices.ContainsFunc(gaps, func(g string) bool { return slices.Contains(cutShort, g) }) {
		return compare.Flaky
	}
	return compare.WayOf(gaps...)
}

// wayOfPass is how a pass was read. What a connector never reads, and what stands on
// its own, takes nothing from the rest.
func wayOfPass(info connector.Info, res connector.Result) compare.Way {
	var gaps []string
	for _, g := range res.Gaps {
		if slices.Contains(info.Gaps, g.Name) || slices.Contains(info.SideGaps, g.Name) {
			continue
		}
		if slices.Contains(cutShort, g.Reason) {
			return compare.Flaky
		}
		gaps = append(gaps, g.Name)
	}
	return wayOf(gaps)
}

// degrading is the gaps of a code scan that keep something of the agents from being
// read.
func degrading(gaps []string) []string {
	return slices.DeleteFunc(slices.Clone(gaps), func(g string) bool {
		return slices.Contains(code.StandingLimits(), g) || slices.Contains(code.SideGaps(), g)
	})
}

// shownInUse are the sources that only show an agent while it is used: that they do
// not show it another time does not say that it is gone.
var shownInUse = []string{"jaeger", "okta", "opentelemetry", "tempo"}

func inUse(source string, obs schema.Observation) bool {
	switch obs.Evidence["kind"] {
	case "log_event", "process", "network_connection":
		return true
	}
	return slices.Contains(shownInUse, source)
}
