package correlate

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/trustabl/shadow-ai/schema"
)

const imageKey = "image:sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

func withClaim(in Input, c Claim) Input {
	in.Owner = c
	return in
}

func wantOwner(t *testing.T, r Record, want schema.Owner) {
	t.Helper()
	if r.Owner == nil || *r.Owner != want {
		t.Errorf("owner %+v, want %+v", r.Owner, want)
	}
}

func codeRow(person string, keys ...string) Input {
	return edit(agentOn("scan", "x", keys...), func(o *schema.Observation) {
		o.Source = "repo:github.com/acme/agents"
		o.Layer = 1
		o.Person = person
		o.Fingerprint = "repo:github.com/acme/agents:src/agent.py#planner"
	})
}

func workload(keys ...string) Input {
	return edit(agentOn("cloud", "x", keys...), func(o *schema.Observation) {
		o.Source = "cluster:prod-1"
		o.Layer = 3
		o.Name = "planner"
	})
}

func TestPlainRunSuggestsHomeAccount(t *testing.T) {
	in := withClaim(installOn("endpoint", "dev-0142", "claude", serialKey("C02ABC123XYZ")), Claim{Via: "home_account", Account: "dana"})
	res := run(t, []Input{in})
	if len(res.Agents) != 1 {
		t.Fatalf("%+v", res)
	}
	wantOwner(t, res.Agents[0], schema.Owner{Account: "dana", Via: "home_account", Strength: "weak"})
	if !res.Agents[0].OwnerChecked {
		t.Error("a claim counts as checked")
	}
}

func TestRootRunSeveralHomes(t *testing.T) {
	serial := serialKey("C02ABC123XYZ")
	danaHome := withClaim(installOn("endpoint", "dev-0142", "claude", serial), Claim{Via: "home_account", Person: "dana@corp.test", Account: "dana"})
	leeHome := withClaim(installOn("endpoint", "dev-0142", "codex", serial), Claim{Via: "home_account", Account: "lee"})
	res := run(t, []Input{danaHome, leeHome})
	if len(res.Agents) != 2 {
		t.Fatalf("%+v", res)
	}
	for _, r := range res.Agents {
		switch {
		case slices.ContainsFunc(r.Keys, func(k string) bool { return len(k) > 10 && k[:10] == "sig:claude" }):
			wantOwner(t, r, schema.Owner{Person: "dana@corp.test", Via: "home_account", Strength: "weak"})
		default:
			wantOwner(t, r, schema.Owner{Account: "lee", Via: "home_account", Strength: "weak"})
		}
	}
}

func TestTwoHomesOneToolOneRecord(t *testing.T) {
	serial := serialKey("C02ABC123XYZ")
	a := withClaim(installOn("endpoint", "dev-0142", "claude", serial), Claim{Via: "home_account", Account: "lee"})
	b := withClaim(installOn("fleet", "dev-0142", "claude", serial), Claim{Via: "home_account", Account: "dana"})
	res := run(t, []Input{a, b})
	if len(res.Agents) != 1 {
		t.Fatalf("%+v", res)
	}
	wantOwner(t, res.Agents[0], schema.Owner{Account: "dana", Via: "home_account", Strength: "weak"})
}

func TestDeviceOwnerBeatsHome(t *testing.T) {
	serial := serialKey("C02ABC123XYZ")
	home := withClaim(installOn("endpoint", "dev-0142", "claude", serial), Claim{Via: "home_account", Account: "lee"})
	res := run(t, []Input{home, deviceObs("jamf", "dev-0142", "dana@corp.test", serial)})
	if len(res.Agents) != 1 {
		t.Fatalf("%+v", res)
	}
	wantOwner(t, res.Agents[0], schema.Owner{Person: "dana@corp.test", Via: "device_owner", Strength: "strong"})
}

// OwnerFrom is every input that names the owner of an agent, whatever it says they
// are to it. While one of them still does, the agent has not lost its owner. When
// nobody owns it, it is every input that looked.
func TestOwnerFrom(t *testing.T) {
	serial := serialKey("C02ABC123XYZ")
	home := func(source, person, account string) Input {
		return withClaim(installOn(source, "dev-0142", "claude", serial), Claim{Via: "home_account", Person: person, Account: account})
	}
	device := func(source, owner string) Input { return deviceObs(source, "dev-0142", owner, serial) }
	looked := func(in Input) Input {
		in.OwnerLooked = true
		return in
	}
	for _, c := range []struct {
		name   string
		inputs []Input
		want   []int // of the first agent that is not code
	}{
		{"nobody looked", []Input{agentOn("okta", "x", "resource:acme:wf-1")}, nil},
		{"two looked and found nobody", []Input{looked(agentOn("okta", "x", "resource:acme:wf-1")), agentOn("n8n", "x", "resource:acme:wf-1"), looked(agentOn("entra", "x", "resource:acme:wf-1"))}, []int{0, 2}},
		{"nobody in the code it runs", []Input{workload(imageKey, "resource:acme:wf-1"), codeRow("", imageKey), looked(codeRow("", imageKey))}, []int{2}},
		{"one found somebody", []Input{looked(agentOn("okta", "x", imageKey, "resource:acme:wf-1")), codeRow("dana@corp.test", imageKey)}, []int{1}},
		{"two agree and one does not", []Input{home("endpoint", "", "dana"), home("fleet", "", "lee"), home("santa", "", "dana")}, []int{0, 2}},
		{"the records of its machine", []Input{device("jamf", "dana@corp.test"), home("endpoint", "", "lee"), device("fleet", "lee@corp.test"), device("intune", "dana@corp.test")}, []int{0, 3}},
		{"its machine and itself", []Input{home("endpoint", "dana@corp.test", "dana"), device("jamf", "dana@corp.test")}, []int{0, 1}},
		{"the code it runs", []Input{workload(imageKey, "resource:acme:wf-1"), codeRow("dana@corp.test", imageKey), codeRow("dana@corp.test", imageKey)}, []int{1, 2}},
		{"itself, whatever its code says", []Input{edit(workload(imageKey, "resource:acme:wf-1"), func(o *schema.Observation) {
			o.Person, o.Evidence = "lee@corp.test", schema.Evidence{"kind": "platform_record", "person_roles": []string{"owner"}}
		}), codeRow("dana@corp.test", imageKey)}, []int{0}},
	} {
		t.Run(c.name, func(t *testing.T) {
			for _, r := range run(t, c.inputs).Agents {
				if r.Layer == 1 {
					continue
				}
				if !slices.Equal(r.OwnerFrom, c.want) || r.Owner == nil && r.OwnerChecked != (c.want != nil) {
					t.Errorf("owner %+v from %v, want it from %v", r.Owner, r.OwnerFrom, c.want)
				}
				return
			}
			t.Fatal("no agent")
		})
	}
}

func TestPersonDomainWrittenAsDeviceOwner(t *testing.T) {
	in := withClaim(installOn("endpoint", "dev-0142", "claude", serialKey("C02ABC123XYZ")), Claim{Via: "person_domain", Person: "dana@corp.test"})
	res := run(t, []Input{in})
	wantOwner(t, res.Agents[0], schema.Owner{Person: "dana@corp.test", Via: "device_owner", Strength: "strong"})
}

func TestDerivedOwners(t *testing.T) {
	grantAgent := agentOn("okta", "x", "resource:acme:wf-1")
	grant := edit(grantAgent, func(o *schema.Observation) {
		o.Kind = schema.KindGrant
		o.Attributes = schema.Attributes{"person": "lee@corp.test"}
	})
	grant.Observation.Name, grant.Observation.AgentType, grant.Observation.Layer = "", "", 0
	oauthOkta := edit(agentOn("okta", "x", oauthKey("client-1", "dana@corp.test")), func(o *schema.Observation) { o.Layer = 4 })
	oauthEntra := edit(agentOn("entra", "x", oauthKey("client-2", "lee@corp.test")), func(o *schema.Observation) { o.Layer = 4 })
	machine := edit(installOn("endpoint", "dev-0142", "claude", serialKey("C02ABC123XYZ")), func(o *schema.Observation) { o.Person = "dana@corp.test" })
	cases := map[string]struct {
		inputs []Input
		want   schema.Owner
	}{
		"grant person": {[]Input{agentOn("cloud", "x", "resource:acme:wf-1"), grant}, schema.Owner{Person: "lee@corp.test", Via: "oauth_consent", Strength: "strong"}},
		"oauth key":    {[]Input{oauthOkta}, schema.Owner{Person: "dana@corp.test", Via: "oauth_consent", Strength: "strong"}},
		"entra":        {[]Input{oauthEntra}, schema.Owner{Person: "lee@corp.test", Via: "delegated_grant", Strength: "strong"}},
		"code row":     {[]Input{codeRow("lee@corp.test")}, schema.Owner{Person: "lee@corp.test", Via: "codeowners", Strength: "strong"}},
		"machine":      {[]Input{machine}, schema.Owner{Person: "dana@corp.test", Via: "home_account", Strength: "weak"}},
	}
	for name, c := range cases {
		res := run(t, c.inputs)
		if len(res.Agents) != 1 {
			t.Errorf("%s: %+v", name, res)
			continue
		}
		wantOwner(t, res.Agents[0], c.want)
	}
}

// A platform record that says what its person is to the agent gives an owner:
// one of its owners, or one of its sponsors when no observation of the agent
// names an owner. A person with no role is not an owner.
func TestPlatformPeopleOwnTheAgent(t *testing.T) {
	person := func(address string, roles ...string) Input {
		return edit(agentOn("agent-365", "x", "platform:entra-agent-id:agt-1"), func(o *schema.Observation) {
			o.Source, o.Layer, o.Person = "platform:agent-365", 4, address
			o.Evidence = schema.Evidence{"kind": "platform_record", "platform": "entra-agent-id", "agent_id": "agt-1"}
			if len(roles) > 0 {
				o.Evidence["person_roles"] = roles
			}
		})
	}
	decoded := person("lee@corp.test")
	decoded.Observation.Evidence["person_roles"] = []any{"owner"}
	cases := map[string]struct {
		inputs []Input
		want   string
	}{
		"roles read back from JSON": {[]Input{person("dana@corp.test", "sponsor"), decoded}, "lee@corp.test"},
		"an owner before a sponsor": {[]Input{person("dana@corp.test", "sponsor"), person("lee@corp.test", "owner")}, "lee@corp.test"},
		"the first of two owners":   {[]Input{person("lee@corp.test", "owner"), person("kim@corp.test", "owner", "sponsor")}, "kim@corp.test"},
		"a sponsor alone":           {[]Input{person("dana@corp.test", "sponsor")}, "dana@corp.test"},
		"another role":              {[]Input{person("dana@corp.test", "manager")}, ""},
		"no role":                   {[]Input{person("dana@corp.test")}, ""},
	}
	for name, c := range cases {
		res := run(t, c.inputs)
		if len(res.Agents) != 1 {
			t.Errorf("%s: %+v", name, res)
			continue
		}
		if c.want == "" {
			if res.Agents[0].Owner != nil {
				t.Errorf("%s: owner %+v, want none", name, res.Agents[0].Owner)
			}
			continue
		}
		wantOwner(t, res.Agents[0], schema.Owner{Person: c.want, Via: "registry", Strength: "strong"})
	}
}

// The person who holds an agent's API key owns it, before the owner a registry
// names: a key is in use, a registry's owner is only written down.
func TestKeyHolderOwnsTheAgent(t *testing.T) {
	record := func(connector, address, role string) Input {
		return edit(agentOn(connector, "x", "platform:litellm:llm.corp.test/agt-1"), func(o *schema.Observation) {
			o.Source, o.Layer, o.Person = "platform:"+connector, 2, address
			o.Evidence = schema.Evidence{"kind": "platform_record", "platform": connector, "agent_id": "agt-1", "person_roles": []string{role}}
		})
	}
	for name, inputs := range map[string][]Input{
		"alone":               {record("litellm", "dana@corp.test", "key-holder")},
		"before a registry's": {record("agent-365", "lee@corp.test", "owner"), record("litellm", "dana@corp.test", "key-holder")},
	} {
		res := run(t, inputs)
		if len(res.Agents) != 1 {
			t.Errorf("%s: %+v", name, res)
			continue
		}
		wantOwner(t, res.Agents[0], schema.Owner{Person: "dana@corp.test", Via: "key_creator", Strength: "strong"})
	}
}

// The person whose machine an agent is on owns it, also when the source cannot
// name the machine.
func TestDeviceOwnerRoleOwnsTheAgent(t *testing.T) {
	use := func(id, source string, keys ...string) Input {
		return edit(agentOn("onepassword", "x", keys...), func(o *schema.Observation) {
			o.Source, o.Person, o.Fingerprint = source, "dana@corp.test", "platform:onepassword:"+id
			o.Evidence = schema.Evidence{"kind": "platform_record", "platform": "onepassword", "agent_id": id, "person_roles": []string{"device-owner"}}
		})
	}
	for name, in := range map[string]Input{
		"no machine": use("app/chatgpt/person/32", "saas:onepassword"),
		"a machine":  use("tool/claude/device/502", "device:dev-0142", serialKey("C02ABC123XYZ")),
	} {
		res := run(t, []Input{in})
		if len(res.Agents) != 1 {
			t.Errorf("%s: %+v", name, res)
			continue
		}
		wantOwner(t, res.Agents[0], schema.Owner{Person: "dana@corp.test", Via: "device_owner", Strength: "strong"})
	}
}

func TestExplicitClaimReplacesDerived(t *testing.T) {
	in := withClaim(codeRow("lee@corp.test"), Claim{Via: "committer", Person: "dana@corp.test"})
	res := run(t, []Input{in})
	wantOwner(t, res.Agents[0], schema.Owner{Person: "dana@corp.test", Via: "committer", Strength: "weak"})
}

func TestOwnerNotChecked(t *testing.T) {
	in := installOn("endpoint", "dev-0142", "claude", serialKey("C02ABC123XYZ"))
	r := run(t, []Input{in}).Agents[0]
	var a schema.Agent
	r.Fill(&a)
	if a.Owner != nil || a.Unowned || !slices.Equal(a.NotChecked, []string{"owner"}) {
		t.Errorf("not looked: %+v", a)
	}
	looked := in
	looked.OwnerLooked = true
	r = run(t, []Input{looked}).Agents[0]
	a = schema.Agent{NotChecked: []string{"owner"}}
	r.Fill(&a)
	if a.Owner != nil || !a.Unowned || len(a.NotChecked) != 0 {
		t.Errorf("looked: %+v", a)
	}
}

func TestCodeOwnerFlowsToRuntime(t *testing.T) {
	code := codeRow("dana@corp.test", imageKey)
	code.Owner = Claim{Via: "codeowners", Person: "dana@corp.test"}
	res := run(t, []Input{code, workload(imageKey, "resource:acme:wf-1")})
	if len(res.Agents) != 2 {
		t.Fatalf("%+v", res)
	}
	var codeRec, runtime Record
	for _, r := range res.Agents {
		if r.PrimaryKey[:5] == "repo:" {
			codeRec = r
		} else {
			runtime = r
		}
	}
	if codeRec.Repo != "github.com/acme/agents" || runtime.Repo != "github.com/acme/agents" {
		t.Errorf("repos %q %q", codeRec.Repo, runtime.Repo)
	}
	wantOwner(t, runtime, schema.Owner{Person: "dana@corp.test", Via: "codeowners", Strength: "strong"})
	if !runtime.OwnerChecked {
		t.Error("runtime takes the check of its code")
	}
	found := false
	for _, l := range res.Links {
		if l.Key == imageKey && len(l.Agents) == 2 {
			found = true
		}
	}
	if !found {
		t.Errorf("links %+v", res.Links)
	}
}

func TestWorkloadNamesRepo(t *testing.T) {
	w := edit(workload("resource:acme:wf-1"), func(o *schema.Observation) {
		o.Evidence = schema.Evidence{"kind": "workload", "source": "https://github.com/Acme/Agents.git"}
	})
	res := run(t, []Input{w})
	if res.Agents[0].Repo != "github.com/acme/agents" || res.Agents[0].Owner != nil {
		t.Errorf("%+v", res.Agents[0])
	}
}

func TestLeadNamesRepo(t *testing.T) {
	lead := edit(agentOn("mail", "x", imageKey, "repo:github.com/acme/agents"), func(o *schema.Observation) {
		o.Kind = schema.KindLead
		o.Person = "lee@corp.test"
		o.Name, o.AgentType, o.Layer = "", "", 0
	})
	res := run(t, []Input{workload(imageKey, "resource:acme:wf-1"), lead})
	if len(res.Agents) != 1 || res.Agents[0].Repo != "github.com/acme/agents" || res.Agents[0].Owner != nil {
		t.Errorf("%+v", res.Agents)
	}
}

func TestClaimErrors(t *testing.T) {
	bad := map[string]Claim{
		"via":         {Via: "boss", Person: "dana@corp.test"},
		"person":      {Via: "codeowners", Person: "not an address"},
		"account":     {Via: "home_account", Account: "dana\nlee"},
		"account via": {Via: "codeowners", Account: "dana"},
		"empty":       {Via: "home_account"},
		"domain":      {Via: "person_domain", Account: "dana"},
		"via only":    {Person: "dana@corp.test"},
	}
	for name, c := range bad {
		if checkClaim(c) == nil {
			t.Errorf("%s accepted", name)
		}
	}
	for _, c := range []Claim{{}, {Via: "home_account", Account: "dana"}, {Via: "committer", Person: "dana@corp.test"}} {
		if err := checkClaim(c); err != nil {
			t.Errorf("%+v: %v", c, err)
		}
	}
	in := withClaim(installOn("endpoint", "dev-0142", "claude", serialKey("C02ABC123XYZ")), Claim{Via: "boss", Person: "dana@corp.test"})
	if _, err := Run([]Input{in}, Options{At: testAt, Bundle: embedded(t)}); err == nil {
		t.Error("Run took a bad claim")
	}
}

// richReport files every record of a rich run into a report and parses it.
func parseFilled(t *testing.T, recs []Record) *schema.Report {
	t.Helper()
	var agents []schema.Agent
	for _, r := range recs {
		var a schema.Agent
		r.Fill(&a)
		agents = append(agents, a)
	}
	raw, err := json.Marshal(map[string]any{
		"schema_version": "2", "collector": "discover", "reported_at": testAt.Format("2006-01-02T15:04:05Z"),
		"observations": []any{}, "agents": agents,
	})
	if err != nil {
		t.Fatal(err)
	}
	rep, refused := schema.ParseReport(raw, testAt)
	if len(refused) != 0 || rep == nil {
		t.Fatalf("refused %+v", refused)
	}
	if len(rep.Agents) != len(recs) {
		t.Fatalf("%d agents, want %d", len(rep.Agents), len(recs))
	}
	return rep
}

func TestFillParses(t *testing.T) {
	inputs := append(richInputs(),
		withClaim(installOn("endpoint", "dev-0144", "codex", serialKey("C02GHI789RST")), Claim{Via: "home_account", Account: "lee"}),
		codeRow("dana@corp.test", imageKey),
		workload(imageKey, "resource:acme:wf-9"),
	)
	res := run(t, inputs)
	if len(res.Agents) < 6 {
		t.Fatalf("only %d records", len(res.Agents))
	}
	parseFilled(t, res.Agents)
}

func TestFillKeepsOtherNotChecked(t *testing.T) {
	r := run(t, []Input{installOn("endpoint", "dev-0142", "claude", serialKey("C02ABC123XYZ"))}).Agents[0]
	touches := []schema.Touch{{Kind: "host", Value: "example.com"}}
	a := schema.Agent{NotChecked: []string{"touches", "risks"}, Touches: touches, Stage: "observed"}
	r.Fill(&a)
	if !slices.Equal(a.NotChecked, []string{"owner", "risks", "touches"}) || a.Stage != "observed" || len(a.Touches) != 1 {
		t.Errorf("%+v", a)
	}
	r.Owner = &schema.Owner{Account: "dana", Via: "home_account", Strength: "weak"}
	r.Fill(&a)
	if !slices.Equal(a.NotChecked, []string{"risks", "touches"}) || a.Owner == nil || a.Unowned {
		t.Errorf("%+v", a)
	}
	a.Owner.Account = "changed"
	if r.Owner.Account != "dana" {
		t.Error("Fill shared the owner")
	}
}

func TestFillCaps(t *testing.T) {
	// A chain of 1001 observations, each sharing a key with the next, is one
	// record of 1001 observations and 1002 keys.
	var inputs []Input
	for i := range 1001 {
		inputs = append(inputs, agentOn("cloud", "x", fmt.Sprintf("resource:acme:c%04d", i), fmt.Sprintf("resource:acme:c%04d", i+1)))
	}
	res := run(t, inputs)
	if len(res.Agents) != 1 || len(res.Agents[0].Observations) != 1001 || len(res.Agents[0].Keys) != 1002 {
		t.Fatalf("%d records: %+v", len(res.Agents), res.Agents)
	}
	r := res.Agents[0]
	rep := parseFilled(t, res.Agents)
	got := rep.Agents[0]
	if len(got.Observations) != 1000 || len(got.Keys) != 1000 || got.PrimaryKey != r.PrimaryKey || !slices.Contains(got.Keys, r.PrimaryKey) {
		t.Errorf("kept %d observations, %d keys, primary %s", len(got.Observations), len(got.Keys), got.PrimaryKey)
	}

	// A primary key that sorts last is still kept.
	r.PrimaryKey = "repo:github.com/acme/agents:src/z.py#zeta"
	r.Keys = []string{r.PrimaryKey}
	for i := range 1100 {
		r.Keys = append(r.Keys, fmt.Sprintf("process-name:p%04d", i))
	}
	got = parseFilled(t, []Record{r}).Agents[0]
	if len(got.Keys) != 1000 || !slices.Contains(got.Keys, r.PrimaryKey) {
		t.Errorf("kept %d keys, primary kept %v", len(got.Keys), slices.Contains(got.Keys, r.PrimaryKey))
	}
}

func TestPersonIsNotACodeLink(t *testing.T) {
	code := codeRow("dana@corp.test")
	install := edit(installOn("endpoint", "dev-0142", "claude-code", serialKey("C02ABC123XYZ")), func(o *schema.Observation) {
		o.Person = "dana@corp.test"
	})
	lead := edit(agentOn("mail", "x", "repo:github.com/acme/other"), func(o *schema.Observation) {
		o.Kind = schema.KindLead
		o.Person = "dana@corp.test"
		o.Name, o.AgentType, o.Layer = "", "", 0
	})
	res := run(t, []Input{code, install, lead})
	if len(res.Agents) != 2 {
		t.Fatalf("%+v", res.Agents)
	}
	for _, r := range res.Agents {
		if strings.HasPrefix(r.PrimaryKey, "repo:") {
			continue
		}
		if r.Repo != "" {
			t.Errorf("a shared person lent the repo %q", r.Repo)
		}
		if r.Owner != nil && r.Owner.Via != "home_account" {
			t.Errorf("owner %+v is not the install's own", r.Owner)
		}
	}
}

func TestOwnerLookedOnlyReadsUnowned(t *testing.T) {
	in := installOn("endpoint", "dev-0142", "claude-code", serialKey("C02ABC123XYZ"))
	in.OwnerLooked = true
	res := run(t, []Input{in})
	var a schema.Agent
	res.Agents[0].Fill(&a)
	if !a.Unowned || a.Owner != nil || slices.Contains(a.NotChecked, "owner") {
		t.Errorf("%+v", a)
	}
}
