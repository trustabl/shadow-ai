package run

import (
	"context"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/code"
	"github.com/trustabl/shadow-ai/compare"
	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connector/connectortest"
	"github.com/trustabl/shadow-ai/endpoint"
	"github.com/trustabl/shadow-ai/repos"
	"github.com/trustabl/shadow-ai/schema"
	"github.com/trustabl/shadow-ai/state"
)

// says is a source of a test: what it is asked for and what it answers.
type says struct {
	id       string
	settings map[string]string
	agents   []schema.Observation
	hosts    []string // that said whether they have an agent
	cluster  string   // that was read
	gap      string
	err      error
}

// n8n is a source that reads its server in full.
func n8n(agents ...schema.Observation) says {
	return says{id: "n8n", settings: map[string]string{"url": "https://n8n.corp.test"}, agents: agents}
}

// salesforce is another one.
func salesforce(agents ...schema.Observation) says {
	return says{id: "agentforce", settings: map[string]string{"my_domain_url": "https://acme.my.corp.test"}, agents: agents}
}

// listed is an agent as a platform lists it. keys tie it to what another one says.
func listed(platform, id string, tools []string, keys ...string) schema.Observation {
	fp := "platform:" + platform + ":" + id
	evidence := schema.Evidence{"kind": "platform_record", "platform": platform, "agent_id": id}
	if len(tools) > 0 {
		evidence["tools"] = tools
	}
	return schema.Observation{
		Kind: schema.KindAgent, Source: "platform:" + platform, ObservedAt: "2026-01-15T09:00:00Z", Layer: 3, AgentType: "builder_agent",
		Name: "Bot " + id, Fingerprint: fp, Confidence: 90, Evidence: evidence, Role: schema.RoleFound, Keys: append([]string{fp}, keys...),
	}
}

// asked is a run that asks these sources.
func asked(sources ...says) func(*testing.T, *Options) {
	return func(t *testing.T, o *Options) {
		for _, s := range sources {
			f := connectortest.NewFake(s.id)
			f.Meta.Spec.Settings = []connector.Field{{Name: "url"}, {Name: "my_domain_url"}, {Name: "domain"}, {Name: "kubeconfig"}, {Name: "hosts", List: true}}
			f.Meta.Roles = append(f.Meta.Roles, connector.RoleAccess)
			f.SyncFunc = func(context.Context, connector.Input) (*connector.Output, error) {
				if s.err != nil {
					return nil, s.err
				}
				out := &connector.Output{Read: 1, Observations: slices.Clone(s.agents), HostsRead: s.hosts, ClusterRead: s.cluster}
				if s.gap != "" {
					out.AddGap(s.gap, connector.CodeMissingPermission)
				}
				return out, nil
			}
			o.Jobs = append(o.Jobs, connector.Job{Connector: f, Settings: s.settings})
			o.Catalog = append(o.Catalog, f.Info())
		}
	}
}

// inTurn makes the runs one after the other, a day apart and with one state, and
// gives what the last one says and its report. What is kept goes through a file in
// between.
func inTurn(t *testing.T, runs ...func(*testing.T, *Options)) (*schema.Changes, *schema.Report) {
	t.Helper()
	st := state.New()
	var kept []byte
	var changes *schema.Changes
	var report *schema.Report
	for i, change := range runs {
		o := options(t)
		o.State, o.Now = st, o.Now.AddDate(0, 0, i)
		change(t, &o)
		res, err := Discover(context.Background(), o)
		if err != nil {
			t.Fatal(err)
		}
		var old *compare.Set
		if kept != nil {
			if old, err = compare.Decode(kept); err != nil {
				t.Fatal(err)
			}
		}
		var next *compare.Set
		changes, _, next = compare.Compare(old, res.Seen)
		if kept, err = next.Encode(); err != nil {
			t.Fatal(err)
		}
		report = res.Report
	}
	return changes, report
}

// said is what a changes block says, by the names of the agents.
type said struct {
	added, gone []string
	changed     map[string][]schema.ChangedFact
	open        []schema.NotCompared
	first       []schema.FirstRead
}

func readChanges(c *schema.Changes, r *schema.Report) said {
	names := map[string]string{}
	for _, a := range r.Agents {
		names[a.ID] = a.Name
	}
	out := said{open: c.NotChecked, first: c.FirstRead}
	for _, id := range c.New {
		out.added = append(out.added, names[id])
	}
	for _, a := range c.Gone {
		out.gone = append(out.gone, a.Name)
	}
	for _, a := range c.Changed {
		if out.changed == nil {
			out.changed = map[string][]schema.ChangedFact{}
		}
		out.changed[names[a.ID]] = a.Facts
	}
	slices.Sort(out.added)
	slices.Sort(out.gone)
	return out
}

func wantSaid(t *testing.T, want said, runs ...func(*testing.T, *Options)) {
	t.Helper()
	changes, report := inTurn(t, runs...)
	if got := readChanges(changes, report); changes.Status != schema.ChangesCompared || !reflect.DeepEqual(got, want) {
		t.Errorf("%s:\n got %+v\nwant %+v", changes.Status, got, want)
	}
}

func notChecked(source, why string, agents, changes int) schema.NotCompared {
	return schema.NotCompared{Source: source, Why: why, Agents: agents, Changes: changes}
}

func TestSeen_NewGoneAndChanged(t *testing.T) {
	one, two, three := listed("n8n", "1", []string{"mail"}), listed("n8n", "2", nil), listed("n8n", "3", nil)
	first := asked(n8n(one, two), salesforce())
	changes, _ := inTurn(t, first)
	if want := (&schema.Changes{Status: schema.ChangesFirstRun}); !reflect.DeepEqual(changes, want) {
		t.Errorf("the first run says %+v", changes)
	}
	wantSaid(t, said{}, first, first)
	wantSaid(t, said{added: []string{"Bot 3"}, gone: []string{"Bot 2"}, changed: map[string][]schema.ChangedFact{"Bot 1": {{Fact: "tool", Added: []string{"files"}, Removed: []string{"mail"}}}}},
		first, asked(n8n(listed("n8n", "1", []string{"files"}), three), salesforce()))

	// Nothing is gone from a source that did not say all of it, and what is there is
	// news all the same.
	refused := connector.Problemf(connector.CodeCredentialRefused, "the token was refused")
	for name, tc := range map[string]struct {
		source says
		status string
		why    string
	}{
		"it failed":           {says{id: "n8n", err: refused}, "", schema.WhyFailed},
		"it was left out":     {salesforce(), "", schema.WhyNotRead},
		"it was partly read":  {says{id: "n8n", settings: n8n().settings, gap: "some-flows"}, "", schema.WhyPartial},
		"it is another one":   {says{id: "n8n", settings: map[string]string{"url": "https://n8n2.corp.test"}}, "", schema.WhyOtherPlace},
		"it is not connected": {says{}, connector.StatusNotConnected, schema.WhyNotConnected},
		"it is skipped":       {says{}, "skipped", schema.WhyNotRead},
	} {
		t.Run(name, func(t *testing.T) {
			next := asked(tc.source)
			if tc.status != "" {
				next = func(_ *testing.T, o *Options) {
					o.Catalog = append(o.Catalog, connector.Info{ID: "n8n"})
					o.Skips = []Skip{{ID: "n8n", Status: tc.status}}
				}
			}
			wantSaid(t, said{open: []schema.NotCompared{notChecked("n8n", tc.why, 2, 0)}}, asked(n8n(one, two)), next)
			// And they are still known when the source is read again.
			wantSaid(t, said{gone: []string{"Bot 2"}}, asked(n8n(one, two)), next, asked(n8n(one)))
		})
	}
}

// An agent that its host describes is gone when the host says that it has none, and not
// when it asks for a sign-in now.
func TestSeen_CardHosts(t *testing.T) {
	ask := func(hosts string, read []string, cards ...string) func(*testing.T, *Options) {
		s := says{id: cardsID, settings: map[string]string{"hosts": hosts}, hosts: read}
		for _, h := range cards {
			fp := "platform:a2a:" + h
			s.agents = append(s.agents, schema.Observation{
				Kind: schema.KindAgent, Source: "a2a:" + h, ObservedAt: "2026-01-15T09:00:00Z", Layer: 3, AgentType: "builder_agent", Name: "Card " + h, Fingerprint: fp,
				Confidence: 95, Evidence: schema.Evidence{"kind": "agent_card", "host": h, "signature": "unsigned", "extended_card": false}, Role: schema.RoleFound, Keys: []string{fp},
			})
		}
		return asked(s)
	}
	const a, b = "a.corp.test", "b.corp.test"
	both := ask(a+","+b, []string{a, b}, a, b)
	wantSaid(t, said{gone: []string{"Card " + b}}, both, ask(a+","+b, []string{a, b}, a))
	wantSaid(t, said{open: []schema.NotCompared{notChecked(cardsID, schema.WhyPartial, 1, 0)}}, both, ask(a+","+b, []string{a}, a))
	wantSaid(t, said{open: []schema.NotCompared{notChecked(cardsID, schema.WhyOtherPlace, 1, 0)}}, both, ask(a, []string{a}, a))
	wantSaid(t, said{added: []string{"Card " + b}}, ask(a+","+b, []string{a, b}, a), both)
	wantSaid(t, said{first: []schema.FirstRead{{Source: cardsID, Agents: 1}}}, ask(a+","+b, []string{a}, a), both)
}

// The last agent of a cluster is gone when the cluster has none any more, and not when
// the kubeconfig leads to another cluster now.
func TestSeen_Cluster(t *testing.T) {
	read := func(cluster string, agents ...schema.Observation) func(*testing.T, *Options) {
		return asked(says{id: kubernetesID, settings: map[string]string{"kubeconfig": "/home/dana/.kube/config"}, cluster: cluster, agents: agents})
	}
	lab := read("lab", listed(kubernetesID, "1", nil))
	wantSaid(t, said{gone: []string{"Bot 1"}}, lab, read("lab"))
	wantSaid(t, said{open: []schema.NotCompared{notChecked(kubernetesID, schema.WhyOtherPlace, 1, 0)}}, lab, read("prod"))
}

// What only one source says of an agent is compared when that source was read.
func TestSeen_WhoSaysWhat(t *testing.T) {
	const key = "resource:acme:wf-1"
	n, f := listed("n8n", "1", []string{"mail", "files"}, key), listed("agentforce", "1", []string{"mail", "shell"}, key)
	both := asked(n8n(n), salesforce(f))
	changes, report := inTurn(t, both)
	if len(report.Agents) != 1 || len(report.Agents[0].Touches) != 3 || changes.Status != schema.ChangesFirstRun {
		t.Fatalf("agents %+v", report.Agents)
	}
	name := report.Agents[0].Name
	wantSaid(t, said{open: []schema.NotCompared{notChecked("agentforce", schema.WhyNotRead, 0, 1)}}, both, asked(n8n(n)))
	wantSaid(t, said{changed: map[string][]schema.ChangedFact{name: {{Fact: "tool", Removed: []string{"shell"}}}}},
		both, asked(n8n(n), salesforce(listed("agentforce", "1", []string{"mail"}, key))))
	wantSaid(t, said{changed: map[string][]schema.ChangedFact{name: {{Fact: "platform", Removed: []string{"agentforce"}}, {Fact: "tool", Removed: []string{"shell"}}}}},
		both, asked(n8n(n), salesforce()))
}

// Traces write the name of an MCP server in their own way, and the report takes the form
// that people gave it when another source knows that. It is one server all the same.
func TestSeen_ServerInTwoForms(t *testing.T) {
	of := func(id string, servers ...string) says {
		o := listed(id, "support", nil, "resource:kubernetes:lab/agents/deployment/support/app")
		o.Evidence["connectors"] = servers
		return says{id: id, settings: map[string]string{"url": "https://" + id + ".corp.test"}, agents: []schema.Observation{o}}
	}
	traces, vault := of("tempo", "mcp:Team_notes_v2"), of(usageSource, "mcp:Team-notes.v2")
	quiet, bare := of("tempo", "model:gpt-5"), of(usageSource, "model:gpt-5")
	both := asked(traces, vault)
	changes := func(facts ...schema.ChangedFact) said {
		return said{changed: map[string][]schema.ChangedFact{"Bot support": facts}}
	}
	wantSaid(t, said{}, both, both)
	wantSaid(t, said{open: []schema.NotCompared{notChecked(usageSource, schema.WhyNotRead, 0, 1)}}, both, asked(traces))
	wantSaid(t, said{}, both, asked(traces), both)
	wantSaid(t, said{}, both, asked(traces, bare))
	wantSaid(t, said{}, asked(traces, bare), both)
	// It is gone only when the traces were read too, and do not show it.
	wantSaid(t, said{}, both, asked(bare))
	wantSaid(t, changes(schema.ChangedFact{Fact: "mcp_server", Removed: []string{"Team-notes.v2"}}), both, asked(quiet, bare))
	wantSaid(t, changes(schema.ChangedFact{Fact: "mcp_server", Added: []string{"Team-notes.v2"}}), asked(quiet, bare), both)
	wantSaid(t, changes(schema.ChangedFact{Fact: "mcp_server", Added: []string{"Team_notes_v2"}}), asked(quiet, bare), asked(traces, bare))
}

// An owner who is only known from the code that an agent runs is not lost while that
// code is not read. The points for having none come from it too.
func TestSeen_WhatTheCodeSays(t *testing.T) {
	const image = "image:sha256:4bd1d4cd32a4a2a5fe5f3f1d8c1e0f0a6b7c8d9e0f1a2b3c4d5e6f7a8b9c0d1e"
	inCode := func(person string) schema.Observation {
		const fp = "repo:github.com/acme/app:src/a.py#agt_1"
		return schema.Observation{
			Kind: schema.KindAgent, Source: "repo:github.com/acme/app", ObservedAt: "2026-01-15T09:00:00Z", Layer: 1, AgentType: "code_agent",
			Name: "planner", Fingerprint: fp, Confidence: 100, Role: schema.RoleFound, Person: person,
			Evidence: schema.Evidence{"kind": "repo_file", "language": "python", "path": "src/a.py", "sdk": "openai_agents", "start_line": 3},
			Keys:     []string{"repo:github.com/acme/app", fp, image},
		}
	}
	for name, person := range map[string]string{"an owner": "dana@corp.test", "no owner": ""} {
		t.Run(name, func(t *testing.T) {
			code := salesforce(inCode(person))
			run := n8n(listed("n8n", "1", nil, image))
			looks := func(sources ...says) func(*testing.T, *Options) {
				return func(t *testing.T, o *Options) {
					asked(sources...)(t, o)
					for i := range o.Jobs {
						if f := o.Jobs[i].Connector.(*connectortest.Fake); f.Meta.ID == "agentforce" {
							f.Meta.Roles = append(f.Meta.Roles, connector.RoleIdentity)
							o.Catalog[len(o.Catalog)-len(o.Jobs)+i] = f.Meta
						}
					}
				}
			}
			_, report := inTurn(t, looks(code, run))
			bot := agentOf(t, report, "Bot 1")
			if (bot.Owner != nil) != (person != "") || bot.Unowned != (person == "") {
				t.Fatalf("owner %+v, unowned %v", bot.Owner, bot.Unowned)
			}
			changes, report := inTurn(t, looks(code, run), looks(run))
			got := readChanges(changes, report)
			if len(got.changed)+len(got.gone)+len(got.added) > 0 {
				t.Errorf("without the code: %+v", got)
			}
		})
	}
}

// Time alone changes nothing.
func TestSeen_Time(t *testing.T) {
	long := func(t *testing.T, o *Options) {
		asked(n8n(listed("n8n", "1", nil)))(t, o)
		o.Now = o.Now.AddDate(0, 0, 60)
	}
	changes, report := inTurn(t, asked(n8n(listed("n8n", "1", nil))), long)
	if points(report.Agents[0], "time_ungoverned") == 0 {
		t.Fatalf("the test has no points for time: %+v", report.Agents[0].Factors)
	}
	if got := readChanges(changes, report); !reflect.DeepEqual(got, said{}) {
		t.Errorf("60 days later: %+v", got)
	}
}

// local is a run over these repos on this machine.
func local(inputs ...code.RepoInput) func(*testing.T, *Options) {
	return func(_ *testing.T, o *Options) { o.Repos = inputs }
}

func TestSeen_LocalRepos(t *testing.T) {
	claude, warden := map[string]string{"claude.yml": writesWorkflow}, map[string]string{"warden.yml": silentWorkflow}
	app := code.RepoInput{Path: workflowRepo(t, claude), Name: "github.com/acme/app"}
	other := code.RepoInput{Path: workflowRepo(t, warden), Name: "github.com/acme/other"}
	place := []schema.NotCompared{notChecked(code.ConnectorID, schema.WhyOtherPlace, 1, 0)}
	first := []schema.FirstRead{{Source: code.ConnectorID, Agents: 1}}
	wantSaid(t, said{open: place, first: first}, local(app), local(other))
	wantSaid(t, said{first: first}, local(app), local(app, other))
	wantSaid(t, said{open: place}, local(app, other), local(app))

	both := maps.Clone(claude)
	maps.Copy(both, warden)
	more := code.RepoInput{Path: workflowRepo(t, both), Name: app.Name}
	wantSaid(t, said{added: []string{"Warden (warden)"}}, local(app), local(more))
	wantSaid(t, said{gone: []string{"Warden (warden)"}}, local(more), local(app))
	// One file that cannot be read may hide an agent.
	both["warden.yml"] = "a: b: c\n"
	odd := code.RepoInput{Path: workflowRepo(t, both), Name: app.Name}
	wantSaid(t, said{open: []schema.NotCompared{notChecked(code.ConnectorID, schema.WhyPartial, 1, 0)}}, local(more), local(odd))
	// A permission it gained is what changed.
	fewer := map[string]string{"claude.yml": "on: push\njobs:\n  claude:\n    permissions: {issues: write}\n    steps:\n      - uses: anthropics/claude-code-action@v1\n"}
	wantSaid(t, said{changed: map[string][]schema.ChangedFact{"Claude Code Action (claude)": {{Fact: "oauth_scope", Added: []string{"contents:write", "pull-requests:write"}, Removed: []string{"issues:write"}}}}},
		local(code.RepoInput{Path: workflowRepo(t, fewer), Name: app.Name}), local(app))
}

func TestNamesAll(t *testing.T) {
	for _, c := range []struct {
		a    code.Agent
		want bool
	}{
		{code.Agent{}, true},
		{code.Agent{Tools: []string{"get_weather"}, HostedTools: []string{"WebSearchTool"}, MCPServers: []string{"MCPServerStdio"}}, true},
		{code.Agent{Tools: []string{"get_weather"}, Unlisted: true}, false},
		// The report lists no name like this.
		{code.Agent{Tools: []string{"/home/dana/run.sh"}}, false},
		{code.Agent{HostedTools: []string{"/home/dana/run.sh"}}, false},
		{code.Agent{MCPServers: []string{"/home/dana/run.sh"}}, false},
	} {
		if got := namesAll(c.a); got != c.want {
			t.Errorf("%+v: %v", c.a, got)
		}
	}
}

// A workflow file that leaves the permissions to the settings of the repo does not say
// that its agent has none.
func TestSeen_PermissionsNotGiven(t *testing.T) {
	in := func(permissions string) func(*testing.T, *Options) {
		return func(t *testing.T, o *Options) {
			file := "on: push\njobs:\n  claude:\n    " + permissions + "\n    steps:\n      - uses: anthropics/claude-code-action@v1\n"
			local(code.RepoInput{Path: workflowRepo(t, map[string]string{"claude.yml": file}), Name: "github.com/acme/app"})(t, o)
		}
	}
	writes, reads, silent := in("permissions: {contents: write, issues: write}"), in("permissions: {contents: read}"), in("")
	scopes := func(added, removed []string) said {
		return said{changed: map[string][]schema.ChangedFact{"Claude Code Action (claude)": {{Fact: "oauth_scope", Added: added, Removed: removed}}}}
	}
	both, counted := []string{"contents:write", "issues:write"}, said{open: []schema.NotCompared{notChecked(code.ConnectorID, schema.WhyNotNamed, 0, 1)}}
	wantSaid(t, scopes(nil, both), writes, reads)
	wantSaid(t, counted, writes, silent)
	wantSaid(t, said{}, writes, silent, silent)
	wantSaid(t, said{}, writes, silent, writes)
	wantSaid(t, scopes(nil, both), writes, silent, reads)
	wantSaid(t, counted, silent, writes)
	wantSaid(t, said{}, reads, silent)
}

func TestSeen_GitHub(t *testing.T) {
	apps := map[string]string{"/orgs/acme/installations": `{"total_count": 1, "installations": [{"app_id": 1236702, "app_slug": "claude",
		"repository_selection": "all", "permissions": {"contents": "write"}, "created_at": "2026-01-04T03:02:01Z"}]}`}
	noApps := map[string]string{"/orgs/acme/installations": `{"total_count": 0, "installations": []}`}
	hub := func(answers map[string]string) func(*testing.T, *Options) {
		return func(t *testing.T, o *Options) { withGitHub(t, githubAnswers(answers))(o) }
	}
	const app = "Claude (installed on acme)"
	wantSaid(t, said{gone: []string{app}}, hub(apps), hub(noApps))
	wantSaid(t, said{added: []string{app}}, hub(noApps), hub(apps))
	// Without the permission GitHub does not say which apps there are.
	wantSaid(t, said{open: []schema.NotCompared{notChecked(repos.GitHubID, schema.WhyPartial, 1, 0)}}, hub(apps), hub(nil))
	wantSaid(t, said{first: []schema.FirstRead{{Source: repos.GitHubID, Agents: 1}}}, hub(nil), hub(apps))

	// A leaked key raises the score. When GitHub is not asked for it, it does not go.
	leak := map[string]string{
		"/orgs/acme/repos":                  `[{"full_name": "acme/app", "default_branch": "main", "size": 4, "security_and_analysis": {"secret_scanning": {"status": "enabled"}}}]`,
		"/orgs/acme/secret-scanning/alerts": `[{"number": 7, "state": "open", "secret_type": "anthropic_api_key", "validity": "active", "repository": {"full_name": "acme/app"}}]`,
	}
	clean := maps.Clone(leak)
	clean["/orgs/acme/secret-scanning/alerts"] = `[]`
	dir := workflowRepo(t, map[string]string{"claude.yml": writesWorkflow})
	withRepo := func(answers map[string]string) func(*testing.T, *Options) {
		return func(t *testing.T, o *Options) {
			o.Repos = []code.RepoInput{{Path: dir, Name: "github.com/acme/app"}}
			if answers != nil {
				hub(answers)(t, o)
			}
		}
	}
	const agent = "Claude Code Action (claude)"
	_, leaked := inTurn(t, withRepo(leak))
	_, not := inTurn(t, withRepo(clean))
	was, is := agentOf(t, not, agent).Band, agentOf(t, leaked, agent).Band
	if was == is {
		t.Fatalf("the band is %s with the key and without it", is)
	}
	wantSaid(t, said{changed: map[string][]schema.ChangedFact{agent: {{Fact: "band", Was: was, Now: is}}}}, withRepo(clean), withRepo(leak))
	// An hour later the band is lower without the key. A day later the time that nobody
	// looked after the agent makes up for it, and nobody sees a difference.
	hourLater := func(run func(*testing.T, *Options)) func(*testing.T, *Options) {
		return func(t *testing.T, o *Options) {
			run(t, o)
			o.Now = o.Now.AddDate(0, 0, -1).Add(time.Hour)
		}
	}
	notAllowed := map[string]string{"/orgs/acme/repos": leak["/orgs/acme/repos"]}
	wantSaid(t, said{open: []schema.NotCompared{notChecked(repos.GitHubID, schema.WhyNotRead, 0, 1)}}, withRepo(leak), hourLater(withRepo(nil)))
	wantSaid(t, said{open: []schema.NotCompared{notChecked(repos.GitHubID, schema.WhyPartial, 0, 1)}}, withRepo(leak), hourLater(withRepo(notAllowed)))
	wantSaid(t, said{}, withRepo(leak), withRepo(nil))
}

// machineOf is a run over a copy of the machine of the endpoint package's fixture.
func machineOf(root string, elevated bool) func(*testing.T, *Options) {
	return func(t *testing.T, o *Options) {
		o.Machine = fixtureMachine(t)
		o.Machine.Root, o.Machine.Elevated = root, elevated
	}
}

// copied is a copy of the files of a fixture machine.
func copied(t *testing.T, system string) string {
	t.Helper()
	root := t.TempDir()
	if err := os.CopyFS(root, os.DirFS(filepath.Join("..", "endpoint", "testdata", system, "root"))); err != nil {
		t.Fatal(err)
	}
	return root
}

// A file that the scan cannot make sense of can still hold what it held before.
func TestSeen_BrokenFile(t *testing.T) {
	whole, broken, less := copied(t, "darwin"), copied(t, "darwin"), copied(t, "darwin")
	for root, text := range map[string]string{broken: `{"mcpServers": {`, less: `{}`} {
		if err := os.WriteFile(filepath.Join(root, "Users", "dana", ".claude.json"), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.RemoveAll(filepath.Join(root, "Users", "dana", ".gemini")); err != nil {
			t.Fatal(err)
		}
	}
	a, b, c := machineOf(whole, true), machineOf(broken, true), machineOf(less, true)
	open := said{open: []schema.NotCompared{notChecked("endpoint", schema.WhyPartial, 2, 1)}}
	wantSaid(t, open, a, b)
	wantSaid(t, open, a, b, b)
	wantSaid(t, said{}, b, b)
	wantSaid(t, said{}, a, b, a)
	news := said{gone: []string{"Gemini CLI", "GitHub MCP server"}, changed: map[string][]schema.ChangedFact{"Claude Code": {{Fact: "mcp_server", Removed: []string{"docs", "github"}}}}}
	wantSaid(t, news, a, c)
	wantSaid(t, news, a, b, c)
}

// registry is what the registry of a fixture machine holds.
type registry map[string]map[string]string

func (r registry) SubKeys(root, path string) ([]string, error) {
	var out []string
	above := strings.TrimRight(root+`\`+path, `\`) + `\`
	for key := range r {
		if len(key) > len(above) && strings.EqualFold(key[:len(above)], above) {
			name, _, _ := strings.Cut(key[len(above):], `\`)
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

func (r registry) Values(root, path string, _ ...string) (map[string]string, error) {
	for key, values := range r {
		if strings.EqualFold(key, root+`\`+path) {
			return values, nil
		}
	}
	return map[string]string{}, nil
}

// Windows shows what is in the registry of an account only while it is signed in. An
// app that nothing else knows of is not gone because of that.
func TestSeen_SignedOut(t *testing.T) {
	const dana, lee = "S-1-5-21-1000-1000-1000-1001", "S-1-5-21-1000-1000-1000-1002"
	without := func(r registry, part string) {
		maps.DeleteFunc(r, func(key string, _ map[string]string) bool { return strings.Contains(key, part) })
	}
	machine := func(root string, change func(registry)) func(*testing.T, *Options) {
		return func(t *testing.T, o *Options) {
			data, err := os.ReadFile(filepath.Join("..", "endpoint", "testdata", "windows", "registry.json"))
			if err != nil {
				t.Fatal(err)
			}
			keys := registry{}
			if err := json.Unmarshal(data, &keys); err != nil {
				t.Fatal(err)
			}
			keys[`HKU\`+lee+`\Software\Contoso`] = map[string]string{}
			keys[`HKU\`+dana+`\Software\Microsoft\Windows\CurrentVersion\Uninstall\{cursor}`] = map[string]string{"DisplayName": "Cursor (User)", "DisplayVersion": "2.4.7", "Publisher": "Anysphere"}
			change(keys)
			o.Machine = &endpoint.Env{
				OS: "windows", Root: root, Elevated: true, Hostname: "Corp-PC", SystemDrive: "C:", ProgramFiles: "C:/Program Files", ProgramData: "C:/ProgramData",
				Current: endpoint.Home{Account: "lee", Path: "C:/Users/lee", Person: true}, Registry: keys,
				Processes: func() ([]endpoint.Process, error) { return nil, nil },
			}
		}
	}
	files := copied(t, "windows")
	in := machine(files, func(registry) {})
	out := machine(files, func(r registry) { without(r, `HKU\`+dana) })
	removed := machine(files, func(r registry) { without(r, `{cursor}`) })

	wantSaid(t, said{}, in, in)
	wantSaid(t, said{gone: []string{"Cursor"}}, in, removed)
	wantSaid(t, said{open: []schema.NotCompared{notChecked("endpoint", schema.WhyPartial, 1, 0)}}, in, out)
	wantSaid(t, said{}, in, out, in)
	wantSaid(t, said{gone: []string{"Cursor"}}, in, out, removed)
	wantSaid(t, said{first: []schema.FirstRead{{Source: "endpoint", Agents: 1}}}, out, in)

	// When the account is no more, all that was in it is gone.
	less := copied(t, "windows")
	if err := os.RemoveAll(filepath.Join(less, "C", "Users", "dana")); err != nil {
		t.Fatal(err)
	}
	changes, _ := inTurn(t, in, machine(less, func(r registry) { without(r, dana) }))
	if len(changes.Gone) < 2 || len(changes.NotChecked)+len(changes.New) > 0 {
		t.Errorf("without the account: %+v", changes)
	}
}

func TestSeen_Homes(t *testing.T) {
	whole, less := copied(t, "darwin"), copied(t, "darwin")
	// One agent is in the home of the other person only.
	for _, root := range []string{whole, less} {
		if err := os.Rename(filepath.Join(root, "Users", "dana", ".gemini"), filepath.Join(root, "Users", "lee", ".gemini")); err != nil {
			t.Fatal(err)
		}
	}
	wantSaid(t, said{}, machineOf(whole, true), machineOf(whole, true))

	_, all := inTurn(t, machineOf(whole, true))
	_, mine := inTurn(t, machineOf(whole, false))
	if len(mine.Agents) == 0 || len(mine.Agents) >= len(all.Agents) {
		t.Fatalf("%d agents in one home, and %d in all", len(mine.Agents), len(all.Agents))
	}
	// As one person, the scan does not see what is in the other homes.
	changes, _ := inTurn(t, machineOf(whole, true), machineOf(whole, false))
	if len(changes.Gone)+len(changes.New)+len(changes.Changed) > 0 || !slices.ContainsFunc(changes.NotChecked, func(n schema.NotCompared) bool { return n.Why == schema.WhyOtherPlace && n.Agents > 0 }) {
		t.Errorf("one home after all of them: %+v", changes)
	}
	changes, _ = inTurn(t, machineOf(whole, false), machineOf(whole, true))
	if len(changes.Gone)+len(changes.New)+len(changes.Changed) > 0 || len(changes.FirstRead) == 0 {
		t.Errorf("all homes after one of them: %+v", changes)
	}
	// An administrator's scan does, also that a home is no more.
	if err := os.RemoveAll(filepath.Join(less, "Users", "lee")); err != nil {
		t.Fatal(err)
	}
	changes, report := inTurn(t, machineOf(whole, true), machineOf(less, true))
	if len(changes.Gone) == 0 || len(changes.Gone) != len(all.Agents)-len(report.Agents) || len(changes.NotChecked)+len(changes.New) > 0 {
		t.Errorf("a home less: %+v", changes)
	}
}

// Every agent of a report is in what the next run compares with, as the report shows
// it, and no real path or address of a person is.
func TestSeen_IsTheReport(t *testing.T) {
	dir := workflowRepo(t, map[string]string{"claude.yml": writesWorkflow, "warden.yml": silentWorkflow})
	o := options(t)
	asked(n8n(listed("n8n", "1", []string{"mail"})), says{id: "okta", settings: map[string]string{"domain": "acme.okta.test"}, agents: []schema.Observation{listed("okta", "2", nil)}})(t, &o)
	o.Machine, o.Repos = fixtureMachine(t), []code.RepoInput{{Path: dir, Name: "github.com/acme/app"}}
	res, err := Discover(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Seen.Reads) != len(res.Report.Sources) || !res.Seen.At.Equal(o.Now) || res.Seen.Rules == "" {
		t.Errorf("run %v by %q, %d reads for %d sources", res.Seen.At, res.Seen.Rules, len(res.Seen.Reads), len(res.Report.Sources))
	}
	seen := map[string]compare.Agent{}
	for _, a := range res.Seen.Agents {
		seen[a.ID] = a
	}
	if len(seen) != len(res.Report.Agents) || len(seen) < 5 {
		t.Fatalf("%d agents for the %d of the report", len(seen), len(res.Report.Agents))
	}
	for _, a := range res.Report.Agents {
		s := seen[a.ID]
		var from []string
		for _, x := range s.Seen {
			from = append(from, x.Source)
		}
		var touches []schema.Touch
		for _, x := range s.Touches {
			touches = append(touches, schema.Touch{Kind: x.Kind, Value: x.Value})
		}
		if s.Name != a.Name || s.Type != a.AgentType || s.Band != a.Band || s.Stage != a.Stage || !slices.Equal(s.Devices, a.Devices) || !slices.Equal(from, a.Sources) || !slices.Equal(touches, a.Touches) {
			t.Errorf("%+v is kept as %+v", a, s)
		}
		if owner := a.Owner; (owner == nil) != (s.Owner == "") || owner != nil && s.Owner != owner.Person && s.Owner != owner.Account {
			t.Errorf("the owner of %s is kept as %q", a.Name, s.Owner)
		}
		if s.Seen[0].Source == "okta" != s.Seen[0].Use && len(s.Seen) == 1 {
			t.Errorf("%s is shown in use: %v", a.Name, s.Seen[0].Use)
		}
	}
	// Other detection data finds other things, whatever date it carries.
	custom := *o.Bundle
	custom.Products = custom.Products[1:]
	if rulesOf(o.ToolVersion, &custom) == res.Seen.Rules || rulesOf("1.0.0", o.Bundle) == res.Seen.Rules || rulesOf(o.ToolVersion, embeddedBundle(t)) != res.Seen.Rules {
		t.Error("the same rules by two names, or two by one")
	}
}
