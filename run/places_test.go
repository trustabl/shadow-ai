package run

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/trustabl/shadow-ai/code"
	"github.com/trustabl/shadow-ai/compare"
	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connectors/all"
	"github.com/trustabl/shadow-ai/endpoint"
	"github.com/trustabl/shadow-ai/repos"
	"github.com/trustabl/shadow-ai/schema"
	"github.com/trustabl/shadow-ai/signatures"
)

// Every setting of every connector says what is read or how. A new one has to be
// decided: when it names what is read and nothing says so, a run with another value
// makes agents look gone.
func TestScopes_EverySetting(t *testing.T) {
	known := map[string]bool{}
	for _, c := range all.Connectors() {
		info := c.Info()
		known[info.ID] = true
		s, ok := scopeOf(info)
		if !ok {
			t.Errorf("nothing says what %s covers", info.ID)
			continue
		}
		var names []string
		for _, f := range info.Spec.Settings {
			names = append(names, f.Name)
			if f.Name == s.each && !f.List {
				t.Errorf("%s: %s is no list", info.ID, f.Name)
			}
		}
		decided := slices.Concat(s.account, s.in, s.how)
		if s.each != "" {
			decided = append(decided, s.each)
		}
		slices.Sort(names)
		slices.Sort(decided)
		if !slices.Equal(names, decided) {
			t.Errorf("%s has the settings %v, and what is said of them is of %v", info.ID, names, decided)
		}
	}
	for id := range scopes {
		if !known[id] {
			t.Errorf("there is no connector %s", id)
		}
	}
}

// sourceInfo is what the connector with this id says of itself.
func sourceInfo(id string) connector.Info {
	for _, c := range all.Connectors() {
		if c.Info().ID == id {
			return c.Info()
		}
	}
	return connector.Info{ID: id}
}

// covered is what a pass with these settings covers.
func covered(id string, settings map[string]string, gaps ...connector.Gap) area {
	return connectorArea(sourceInfo(id), settings, connector.Result{ID: id, Gaps: gaps}, seenRun{}, nil)
}

func covers(a, b area) bool {
	return !slices.ContainsFunc(b.places, func(p compare.Place) bool { return !slices.Contains(a.places, p) })
}

func TestConnectorArea_Settings(t *testing.T) {
	set := func(kv ...string) map[string]string {
		m := map[string]string{}
		for i := 0; i < len(kv); i += 2 {
			m[kv[i]] = kv[i+1]
		}
		return m
	}
	for _, c := range []struct {
		name, id string
		a, b     map[string]string
		aHasB    bool
		bHasA    bool
	}{
		{"one way to write it", "fleet", set("url", "https://Fleet.corp.test/"), set("url", " https://fleet.corp.test"), true, true},
		{"another server", "fleet", set("url", "https://fleet.corp.test"), set("url", "https://fleet2.corp.test"), false, false},
		{"another sign-in", "okta", set("domain", "acme.okta.test", "client_id", "a"), set("domain", "acme.okta.test", "client_id", "b"), true, true},
		{"two that together say it", "tempo", set("url", "https://t.corp.test", "tenant", "a"), set("url", "https://t.corp.test", "tenant", "b"), false, false},
		{"a longer look back", "jaeger", set("url", "https://j.corp.test", "days", "7"), set("url", "https://j.corp.test", "days", "30"), false, false},
		{"organizations in any order", "github", set("orgs", "Acme, acme-labs"), set("orgs", "acme-labs,acme"), true, true},
		{"one organization more", "github", set("orgs", "acme,acme-labs"), set("orgs", "acme"), true, false},
		{"another server of theirs", "github", set("orgs", "acme"), set("orgs", "acme", "url", "https://github.corp.test"), false, false},
		{"fewer repos", "github", set("orgs", "acme"), set("orgs", "acme", "max_repos", "5"), true, true},
		{"a host in full and by name", "a2a-cards", set("hosts", "agents.corp.test,b.corp.test:8443"), set("hosts", "https://Agents.corp.test/"), true, false},
		{"another cluster", "cluster-kubernetes", set("name", "prod", "api_url", "https://a.corp.test"), set("name", "dev", "api_url", "https://a.corp.test"), false, false},
		{"environments in any order", "copilot-studio", set("tenant_id", "t", "dataverse", "a.corp.test,b.corp.test"), set("tenant_id", "t", "dataverse", "b.corp.test,a.corp.test"), true, true},
		{"one environment less", "copilot-studio", set("tenant_id", "t", "dataverse", "a.corp.test,b.corp.test"), set("tenant_id", "t", "dataverse", "b.corp.test"), false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			a, b := covered(c.id, c.a), covered(c.id, c.b)
			if len(a.places) == 0 || len(b.places) == 0 {
				t.Fatalf("places %v and %v", a.places, b.places)
			}
			if covers(a, b) != c.aHasB || covers(b, a) != c.bHasA {
				t.Errorf("the first covers the second: %v, and the second the first: %v\n%v\n%v", covers(a, b), covers(b, a), a.places, b.places)
			}
		})
	}
	// Nothing says whose data these read.
	for _, a := range []area{covered("slack", nil), covered("agent-365", set("client_id", "a")), covered("cluster-kubernetes", set("kubeconfig", "/home/dana/.kube/config")), covered("no-such-source", set("url", "https://x.corp.test"))} {
		if !slices.Contains(a.places, compare.UnknownAccount) {
			t.Errorf("places %v, want an account that is not known", a.places)
		}
	}
	if a := covered("a2a-cards", nil); len(a.places) != 0 {
		t.Errorf("no host was asked for, and %v are covered", a.places)
	}
}

func TestConnectorArea_Way(t *testing.T) {
	gap := func(name, reason string) connector.Gap { return connector.Gap{Name: name, Reason: reason} }
	always := gap(repos.GapDefaultBranchOnly, connector.CodeNotVisible)
	set := map[string]string{"orgs": "acme"}
	if w := covered("github", set, always, gap(repos.GapWorkflowFilesNotRead, connector.CodePartial)).way; w != compare.Full {
		t.Errorf("way = %q, want read in full", w)
	}
	denied := covered("github", set, always, gap("repos-not-listed", connector.CodeMissingPermission)).way
	if denied == compare.Full || denied == compare.Flaky || denied != covered("github", set, gap("repos-not-listed", connector.CodeMissingPermission)).way {
		t.Errorf("way = %q", denied)
	}
	for _, g := range []connector.Gap{gap("repos-not-listed", connector.CodeRateLimited), gap(gapPassTimeout, connector.CodeTimeout), gap(code.GapAnalyzerTimeout, connector.CodePartial), gap("repos-over-limit", connector.CodeLimitReached)} {
		if w := covered("github", set, gap("a", connector.CodePartial), g).way; w != compare.Flaky {
			t.Errorf("%s for %s: way = %q, want one that is like no other", g.Name, g.Reason, w)
		}
	}
}

// placesIn is where an observation was found, and it fails when the source does not
// cover it.
func placesIn(t *testing.T, a area, obs schema.Observation) []compare.Place {
	t.Helper()
	places, _ := a.of(obs)
	if len(places) == 0 {
		t.Fatalf("%s is nowhere", obs.Fingerprint)
	}
	for _, p := range places {
		if !slices.Contains(a.places, p) {
			t.Errorf("%s was found at %s, which was not read: %v", obs.Fingerprint, p, a.places)
		}
	}
	return places
}

func TestConnectorArea_Repos(t *testing.T) {
	row := func(repo string, evidence schema.Evidence) schema.Observation {
		return schema.Observation{Kind: schema.KindAgent, Source: "repo:" + repo, Fingerprint: "repo:" + repo + ":a.py#x", Evidence: evidence}
	}
	inFlow := schema.Evidence{"kind": "platform_record", "platform": "github-actions"}
	app := schema.Observation{Kind: schema.KindAgent, Source: "saas:github", Fingerprint: "platform:github:acme/12"}
	scans := []*code.Result{
		{AnalyzerVersion: "0.1.13", Repos: []code.RepoResult{{Name: "github.com/acme/app"}}},
		{Repos: []code.RepoResult{{Name: "github.com/acme/other", Gaps: []string{code.GapAnalyzerTimeout}}}},
		{Repos: []code.RepoResult{{Name: "github.com/acme/third", Gaps: []string{code.GapAnalyzerNotInstalled, code.GapSetupPartsNotRead}}}},
	}
	github := func(orgs string, gaps ...string) area {
		res := connector.Result{ID: repos.GitHubID}
		for _, g := range gaps {
			res.Gaps = append(res.Gaps, connector.Gap{Name: g, Reason: connector.CodeMissingPermission})
		}
		return connectorArea(repos.GitHub(nil).Info(), map[string]string{"orgs": orgs}, res, seenRun{}, scans)
	}

	both, one := github("Acme,acme-labs"), github("acme")
	if both.tool != "0.1.13" {
		t.Errorf("tool = %q", both.tool)
	}
	mine, theirs := placesIn(t, both, row("github.com/acme/app", nil)), placesIn(t, both, row("github.com/acme-labs/app", nil))
	if slices.Equal(mine, theirs) || !slices.Equal(mine, placesIn(t, one, row("github.com/acme/app", nil))) {
		t.Errorf("two organizations are %v and %v", mine, theirs)
	}
	for repo, want := range map[string]func(compare.Way) bool{
		"app":   func(w compare.Way) bool { return w == compare.Full },
		"other": func(w compare.Way) bool { return w == compare.Flaky },
		"third": func(w compare.Way) bool { return w == compare.WayOf(code.GapAnalyzerNotInstalled) },
	} {
		if _, w := both.of(row("github.com/acme/"+repo, nil)); !want(w) {
			t.Errorf("%s was read in the way %q", repo, w)
		}
	}

	// What stands on its own can fail on its own, and takes only its agents along.
	for gap, obs := range map[string]schema.Observation{repos.GapWorkflowFilesNotRead: row("github.com/acme/app", inFlow), repos.GapInstalledApps: app} {
		places := placesIn(t, one, obs)
		failed := github("acme", gap)
		if !slices.ContainsFunc(places, func(p compare.Place) bool { return !slices.Contains(failed.places, p) }) {
			t.Errorf("%s: %s is still covered", gap, obs.Fingerprint)
		}
		placesIn(t, failed, row("github.com/acme/app", nil))
	}

	// A group can be named beside the one it is in.
	gitlab := connectorArea(repos.GitLab(nil).Info(), map[string]string{"orgs": "acme/team,acme"}, connector.Result{ID: repos.GitLabID}, seenRun{}, nil)
	placesIn(t, gitlab, row("gitlab.com/acme/team/app", nil))
	placesIn(t, gitlab, row("gitlab.com/acme/app", nil))
	// A repo of no organization that was asked for could be from any of them.
	if places := placesIn(t, both, row("github.com/moved/app", nil)); len(places) != 2 {
		t.Errorf("places %v, want both organizations", places)
	}
}

func TestConnectorArea_Clouds(t *testing.T) {
	const repo = "github.com/acme/agents"
	pod := schema.Observation{Kind: schema.KindAgent, Source: "cluster:prod-1", Evidence: schema.Evidence{"kind": "workload"}}
	built := schema.Observation{Kind: schema.KindAgent, Source: "cluster:prod-1", Evidence: schema.Evidence{"kind": "workload", "source": repo}}
	cluster := func(settings map[string]string, seen seenRun, found ...schema.Observation) area {
		return connectorArea(connector.Info{ID: "cluster-kubernetes"}, settings, connector.Result{ID: "cluster-kubernetes", Output: &connector.Output{Observations: found}}, seen, nil)
	}
	named := map[string]string{"name": "prod-1", "registries": "ghcr.io"}
	with, without := cluster(named, seenRun{repos: []string{repo}}, pod, built), cluster(named, seenRun{}, pod)
	placesIn(t, with, pod)
	placesIn(t, without, pod)
	// A workload that is an agent only because its repo has one is not looked for when
	// that repo was not read, or when no label is.
	places := placesIn(t, with, built)
	for name, a := range map[string]area{"no repo": without, "no registry": cluster(map[string]string{"name": "prod-1"}, seenRun{repos: []string{repo}}, pod)} {
		if !slices.ContainsFunc(places, func(p compare.Place) bool { return !slices.Contains(a.places, p) }) {
			t.Errorf("%s: the workload is still covered", name)
		}
	}
	// It can be one for another reason: it says so itself, or it has a provider's key. Then
	// it does not matter what is known of the repo that its image names.
	declared, keyed := built, built
	declared.Confidence, keyed.Confidence = 100, 70
	if places := placesIn(t, with, declared); !slices.Equal(places, placesIn(t, with, pod)) {
		t.Errorf("a declared agent is in %v", places)
	}
	placesIn(t, without, keyed)
	placesIn(t, cluster(named, seenRun{repos: []string{"github.com/acme/other"}}, keyed), keyed)
	// A kubeconfig does not say which cluster it leads to. The read does, also when it
	// finds nothing there.
	read := func(name string, found ...schema.Observation) []compare.Place {
		return connectorArea(connector.Info{ID: "cluster-kubernetes"}, map[string]string{"kubeconfig": "/home/dana/.kube/config"},
			connector.Result{ID: "cluster-kubernetes", Output: &connector.Output{Observations: found, ClusterRead: name}}, seenRun{}, nil).places
	}
	if full, empty := read("prod-1", pod), read("prod-1"); !slices.Equal(full, empty) || slices.Contains(full, compare.UnknownAccount) {
		t.Errorf("places %v and %v", full, empty)
	}
	if one, other := read("prod-1"), read("lab"); slices.Equal(one, other) {
		t.Errorf("two clusters are one place: %v", one)
	}
	if places := read(""); !slices.Contains(places, compare.UnknownAccount) {
		t.Errorf("places %v", places)
	}

	task := func(account, region string) schema.Observation {
		return schema.Observation{Kind: schema.KindAgent, Source: "aws-ecs:" + account + "/" + region, Evidence: schema.Evidence{"kind": "workload"}}
	}
	runtime := schema.Observation{Kind: schema.KindAgent, Source: "platform:bedrock-agentcore", Evidence: schema.Evidence{"kind": "platform_record", "environment": "111122223333:us-east-1"}}
	aws := func(id, role string, found ...schema.Observation) area {
		return connectorArea(sourceInfo(id), map[string]string{"regions": "us-east-1,eu-west-1", "role_arn": role},
			connector.Result{ID: id, Output: &connector.Output{Observations: found}}, seenRun{}, nil)
	}
	const role = "arn:aws:iam::111122223333:role/reader"
	seen, asked := aws("cloud-ecs", "", task("111122223333", "us-east-1")), aws("cloud-ecs", role)
	if !slices.Equal(seen.places, asked.places) || slices.Contains(seen.places, compare.UnknownAccount) {
		t.Errorf("places %v and %v", seen.places, asked.places)
	}
	east, west := placesIn(t, asked, task("111122223333", "us-east-1")), placesIn(t, asked, task("111122223333", "eu-west-1"))
	if slices.Equal(east, west) {
		t.Errorf("two regions are %v", east)
	}
	placesIn(t, aws("bedrock-agentcore", role), runtime)
	if none := aws("cloud-ecs", ""); !slices.Contains(none.places, compare.UnknownAccount) {
		t.Errorf("places %v, want an account that is not known", none.places)
	}
}

// Agent 365 lists an agent built with Copilot Studio by itself, under another id,
// when Copilot Studio was not read.
func TestConnectorArea_CopilotStudio(t *testing.T) {
	plain := schema.Observation{Kind: schema.KindAgent, Evidence: schema.Evidence{"kind": "platform_record", "platform": "agent-365"}}
	built := schema.Observation{Kind: schema.KindAgent, Evidence: schema.Evidence{"kind": "platform_record", "platform": "agent-365", "built_with": "copilot-studio"}}
	joined := schema.Observation{Kind: schema.KindAgent, Evidence: schema.Evidence{"kind": "platform_record", "platform": "copilot-studio"}}
	a := func(studio bool) area {
		return connectorArea(connector.Info{ID: "agent-365"}, map[string]string{"tenant_id": "t"}, connector.Result{ID: "agent-365"}, seenRun{studio: studio}, nil)
	}
	with, without := a(true), a(false)
	if !slices.Equal(placesIn(t, with, plain), placesIn(t, without, plain)) {
		t.Error("an agent of its own depends on Copilot Studio")
	}
	for _, obs := range []schema.Observation{built, joined} {
		if slices.Equal(placesIn(t, with, obs), placesIn(t, without, obs)) {
			t.Error("an agent built with Copilot Studio does not depend on it")
		}
	}
}

func TestConnectorArea_CardHosts(t *testing.T) {
	card := func(host string) schema.Observation {
		return schema.Observation{Kind: schema.KindAgent, Source: "a2a:" + host, Fingerprint: "platform:a2a:" + host}
	}
	a := connectorArea(connector.Info{ID: "a2a-cards"}, map[string]string{"hosts": "agents.corp.test,https://B.corp.test:8443,shut.corp.test"},
		connector.Result{ID: "a2a-cards", Output: &connector.Output{
			Observations: []schema.Observation{card("agents.corp.test"), card("seen.corp.test")},
			HostsRead:    []string{"agents.corp.test", "b.corp.test:8443", "seen.corp.test", "none.corp.test"},
		}}, seenRun{}, nil)
	for _, host := range []string{"agents.corp.test", "b.corp.test:8443", "seen.corp.test", "none.corp.test"} {
		placesIn(t, a, card(host))
	}
	// One that did not say whether it has a card was asked, and one that nobody named
	// was not.
	covered := func(host string) int {
		places, _ := a.of(card(host))
		return len(places) - len(slices.DeleteFunc(places, func(p compare.Place) bool { return slices.Contains(a.places, p) }))
	}
	if shut, other := covered("shut.corp.test"), covered("other.corp.test"); shut != 1 || other != 0 {
		t.Errorf("%d places of the host that did not say and %d of the other are covered, want 1 and 0", shut, other)
	}
}

func TestInUse(t *testing.T) {
	is := func(source, kind string) bool {
		return inUse(source, schema.Observation{Evidence: schema.Evidence{"kind": kind}})
	}
	for _, source := range []string{"okta", "opentelemetry", "jaeger", "tempo"} {
		if !is(source, "oauth_grant") {
			t.Errorf("%s only shows what is used", source)
		}
	}
	for kind, want := range map[string]bool{"process": true, "log_event": true, "network_connection": true, "file": false, "oauth_grant": false, "platform_record": false} {
		if is("google-workspace", kind) != want {
			t.Errorf("%s shows use: %v, want %v", kind, !want, want)
		}
	}
}

func TestCodeArea(t *testing.T) {
	root := t.TempDir()
	for _, dir := range []string{".git", "services/billing", "services/mail"} {
		if err := os.MkdirAll(filepath.Join(root, filepath.FromSlash(dir)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	const app = "github.com/acme/app"
	scan := func(repos ...code.RepoResult) area {
		res := &code.Result{AnalyzerVersion: "0.1.13", Repos: repos}
		for _, r := range repos {
			res.Gaps = append(res.Gaps, r.Gaps...)
		}
		return codeArea(res)
	}
	in := func(sub, name string, gaps ...string) code.RepoResult {
		return code.RepoResult{Path: filepath.Join(root, filepath.FromSlash(sub)), Name: name, Gaps: gaps}
	}
	row := schema.Observation{Kind: schema.KindAgent, Source: "repo:" + app, Fingerprint: "repo:" + app + ":a.py#x"}
	flow := row
	flow.Evidence = schema.Evidence{"kind": "platform_record", "platform": "github-actions"}

	whole, part := scan(in("", app)), scan(in("services/billing", app))
	if whole.tool != "0.1.13" || slices.Equal(placesIn(t, whole, row), placesIn(t, part, row)) {
		t.Errorf("a repo and a folder of it are both %v", whole.places)
	}
	if !slices.Equal(whole.places, scan(in(".", app)).places) {
		t.Error("one folder by two names is two places")
	}
	if other := scan(in("", "github.com/acme/other")); slices.Equal(whole.places, other.places) {
		t.Error("two repos are one place")
	}
	// Two folders of one repo: a row does not say which of them it is from.
	if two := placesIn(t, scan(in("services/billing", app), in("services/mail", app)), row); len(two) != 2 {
		t.Errorf("places %v", two)
	}
	// A repo with no name has no agent in the report that another run could find again.
	if none := scan(in("", "", code.GapRepoNoRemote)); len(none.places) != 1 || none.way == compare.Full {
		t.Errorf("places %v, way %q", none.places, none.way)
	}

	odd := scan(in("", app, code.GapWorkflowFilesNotRead, code.GapSetupPartsNotRead))
	if _, w := odd.of(row); w != compare.Full || odd.way != compare.Full {
		t.Errorf("ways %q and %q, want read in full", w, odd.way)
	}
	placesIn(t, odd, row)
	if places := placesIn(t, whole, flow); !slices.ContainsFunc(places, func(p compare.Place) bool { return !slices.Contains(odd.places, p) }) {
		t.Error("the agents in workflow files are still covered")
	}
	mixed := scan(in("", app), in("services/mail", "github.com/acme/mail", code.GapAnalyzerTimeout))
	if _, w := mixed.of(row); w != compare.Full || mixed.way != compare.Flaky {
		t.Errorf("ways %q and %q: the scan of one repo was cut short", w, mixed.way)
	}
}

// What Windows keeps of an account in the registry can be read while it is signed in.
func TestMachineArea_SignedOut(t *testing.T) {
	home := func(name string, signedOut bool) endpoint.Home {
		return endpoint.Home{Account: name, Path: "C:/Users/" + name, SID: "S-1-5-21-" + name, Unloaded: signedOut}
	}
	scan := func(homes ...endpoint.Home) area {
		res := &endpoint.Result{Machine: endpoint.Machine{Name: "pc-1", OS: "windows"}, Homes: homes}
		for i, h := range homes {
			res.Findings = append(res.Findings, endpoint.Finding{Product: &signatures.Product{ID: h.Account}, Home: &homes[i]})
		}
		return machineArea(res, true)
	}
	of := func(a area, client string) []compare.Place {
		return placesIn(t, a, schema.Observation{Kind: schema.KindAgent, Fingerprint: "process:" + client})
	}
	missing := func(a area, places []compare.Place) []compare.Place {
		return slices.DeleteFunc(slices.Clone(places), func(p compare.Place) bool {
			kind, _, _ := strings.Cut(string(p), ":")
			return slices.Contains(a.places, p) || slices.Contains(a.places, compare.Every(kind))
		})
	}
	in, out := scan(home("dana", false), home("lee", false)), scan(home("dana", true), home("lee", false))
	if got := missing(out, of(in, "dana")); len(got) != 1 || !strings.HasPrefix(string(got[0]), "part:") {
		t.Errorf("without dana's registry %v of %v was not read, want the part that holds it", got, of(in, "dana"))
	}
	if got := missing(out, of(in, "lee")); len(got) != 0 {
		t.Errorf("without dana's registry %v of lee was not read", got)
	}
	if got := missing(in, of(out, "dana")); len(got) != 0 || len(of(out, "dana")) != 2 {
		t.Errorf("dana's agent is at %v while the account is signed out", of(out, "dana"))
	}
	// An account that is no more has none. While one is signed out, that is not known.
	if got := missing(scan(home("lee", false)), of(in, "dana")); len(got) != 0 {
		t.Errorf("without the account of dana, %v was not read", got)
	}
	if got := missing(scan(home("lee", true)), of(in, "dana")); len(got) != 1 {
		t.Errorf("without the account of dana, and with lee signed out, %v was not read", got)
	}
}

func TestMachineArea(t *testing.T) {
	dana, lee := &endpoint.Home{Account: "dana", Path: "/Users/dana"}, &endpoint.Home{Account: "lee", Path: "/Users/lee"}
	product := func(id string) *signatures.Product { return &signatures.Product{ID: id} }
	scan := func(elevated bool, gaps map[string]int, homes ...endpoint.Home) area {
		return machineArea(&endpoint.Result{
			Machine: endpoint.Machine{Name: "mac-1", OS: "darwin", UUIDKey: "device-uuid:1"}, Homes: homes, Gaps: gaps,
			Findings: []endpoint.Finding{{Product: product("claude"), Home: dana}, {Product: product("cursor")}, {}},
			MCP:      []endpoint.MCPUse{{Client: "claude", Home: lee}},
			Parts:    []endpoint.Part{{Client: "cursor", Home: dana}},
		}, elevated)
	}
	agent := func(id string) schema.Observation {
		return schema.Observation{Kind: schema.KindAgent, Fingerprint: "process:" + id}
	}
	every := scan(true, nil, *dana, *lee)
	device := placesIn(t, every, schema.Observation{Kind: schema.KindDevice})
	if len(device) != 1 {
		t.Errorf("the machine is at %v", device)
	}
	claude, cursor := placesIn(t, every, agent("claude")), placesIn(t, every, agent("cursor"))
	if len(claude) != 3 || len(cursor) != 2 {
		t.Errorf("claude is at %v and cursor at %v, want the machine and every home that says something of it", claude, cursor)
	}
	all := compare.Every("home")
	if !slices.Contains(every.places, all) {
		t.Errorf("places %v, want every home there is", every.places)
	}
	for name, a := range map[string]area{"one account": scan(false, nil, *dana), "a home on the network": scan(true, map[string]int{endpoint.GapOtherAccounts: 1}, *dana)} {
		if slices.Contains(a.places, all) {
			t.Errorf("%s: places %v", name, a.places)
		}
	}
	for gap, want := range map[string]compare.Way{endpoint.GapOtherAccounts: compare.Full, schema.GapScanDeadline: compare.Flaky, schema.GapSkippedCap: compare.Flaky, schema.GapReadDenied("config"): compare.WayOf(schema.GapReadDenied("config"))} {
		a := scan(true, map[string]int{gap: 2}, *dana)
		if _, w := a.of(agent("claude")); a.way != want || w != want {
			t.Errorf("%s: ways %q and %q, want %q", gap, a.way, w, want)
		}
	}
	// A file that nobody can make sense of can hold anything, and one more of them more.
	read := scan(true, nil, *dana)
	for _, gap := range []string{endpoint.GapUnparsed, schema.GapSkippedPlaceholder, schema.GapSkippedSpecialFile} {
		one, two := scan(true, map[string]int{gap: 1}, *dana), scan(true, map[string]int{gap: 2}, *dana)
		if one.way == read.way || one.way == two.way || one.way != scan(true, map[string]int{gap: 1, endpoint.GapServerPolicy: 1}, *dana).way {
			t.Errorf("%s: ways %q and %q", gap, one.way, two.way)
		}
	}
	// The same folder name on another system is another folder.
	if machinePlace(endpoint.Machine{Name: "a"}) == machinePlace(endpoint.Machine{Name: "a", SerialKey: "device-serial:1"}) ||
		machinePlace(endpoint.Machine{Name: "a", UUIDKey: "device-uuid:1"}) != machinePlace(endpoint.Machine{Name: "b", UUIDKey: "device-uuid:1"}) {
		t.Error("a machine is known by its strongest key, and by its name only without one")
	}
}
