package correlate

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/trustabl/shadow-ai/schema"
)

// edit returns in after f changed it.
func edit(in Input, f func(*schema.Observation)) Input {
	if in.Observation.Keys != nil {
		in.Observation.Keys = slices.Clone(in.Observation.Keys)
	}
	f(&in.Observation)
	return in
}

// installOn is agentOn for a known tool: a process fingerprint with a signature.
func installOn(connector, name, signature string, keys ...string) Input {
	return edit(agentOn(connector, name, keys...), func(o *schema.Observation) {
		o.Fingerprint = "process:" + signature
		o.Name = signature
	})
}

func run(t *testing.T, inputs []Input) Result {
	t.Helper()
	res, err := Run(inputs, Options{At: testAt, Bundle: embedded(t)})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func sigOf(t *testing.T, r Record) string {
	t.Helper()
	k, ok := schema.PrimaryKey(r.Keys)
	if !ok || !strings.HasPrefix(k, "sig:") {
		t.Fatalf("primary key %q is not a sig key", k)
	}
	return k
}

func TestSigKeyMergesMachineSources(t *testing.T) {
	serial := serialKey("C02ABC123XYZ")
	res := run(t, []Input{
		installOn("endpoint", "dev-0142", "claude-code", serial),
		installOn("fleet", "dev-0142", "claude-code", serial),
	})
	if len(res.Agents) != 1 || len(res.Unlisted) != 0 {
		t.Fatalf("want one record: %+v", res)
	}
	r := res.Agents[0]
	sigOf(t, r)
	if !strings.HasPrefix(r.PrimaryKey, "sig:claude-code@dev_") || !slices.Equal(r.Devices, []string{"dev-0142"}) {
		t.Errorf("primary %q devices %v", r.PrimaryKey, r.Devices)
	}
	if !slices.Equal(r.Sources, []string{"endpoint", "fleet"}) {
		t.Errorf("sources %v", r.Sources)
	}
	if r.Confidence != 96 || r.Layer != 2 || r.AgentType != "personal_agent" || r.Name != "claude-code" {
		t.Errorf("record %+v", r)
	}
	if !slices.Equal(r.Members, []int{0, 1}) || len(r.Observations) != 2 {
		t.Errorf("members %v observations %v", r.Members, r.Observations)
	}
}

func TestConfidenceExact(t *testing.T) {
	serial := serialKey("C02ABC123XYZ")
	with := func(c int, conn string) Input {
		return edit(installOn(conn, "dev-0142", "claude-code", serial), func(o *schema.Observation) { o.Confidence = c })
	}
	res := run(t, []Input{with(90, "endpoint"), with(90, "fleet")})
	if got := res.Agents[0].Confidence; got != 99 {
		t.Errorf("90 and 90 gave %d, want 99", got)
	}
	res = run(t, []Input{with(70, "endpoint"), with(90, "endpoint")})
	if got := res.Agents[0].Confidence; got != 90 {
		t.Errorf("one connector twice gave %d, want 90", got)
	}
}

func TestWeakKeyNeverMerges(t *testing.T) {
	weak := func(name string) Input {
		return edit(agentOn("endpoint", name), func(o *schema.Observation) {
			o.Keys = []string{"process-name:claude"}
		})
	}
	res := run(t, []Input{weak("dev-0142"), weak("dev-0143")})
	if len(res.Agents) != 0 || !slices.Equal(res.Unlisted, []int{0, 1}) {
		t.Fatalf("weak inputs made records or were lost: %+v", res)
	}

	serial := serialKey("C02ABC123XYZ")
	strong := edit(installOn("endpoint", "dev-0142", "claude-code", serial), func(o *schema.Observation) {
		o.Keys = append(o.Keys, "process-name:claude")
	})
	other := edit(weak("dev-0142"), func(o *schema.Observation) {
		o.Connector, o.Collector, o.Confidence = "fleet", "fleet", 80
		o.Keys = append(o.Keys, serial)
	})
	elsewhere := weak("dev-0143")
	res = run(t, []Input{strong, other, elsewhere})
	if len(res.Agents) != 1 || !slices.Equal(res.Agents[0].Members, []int{0, 1}) || !slices.Equal(res.Unlisted, []int{2}) {
		t.Fatalf("support wrong: %+v", res)
	}
	if res.Agents[0].Confidence != 96 {
		t.Errorf("support did not raise confidence: %d", res.Agents[0].Confidence)
	}
}

func oauthKey(client, person string) string { return "oauth:" + client + ":" + person }

func TestGrantsAndInstallsApart(t *testing.T) {
	serial := serialKey("C02ABC123XYZ")
	install := edit(installOn("endpoint", "dev-0142", "claude-desktop", serial), func(o *schema.Observation) {
		o.Person = "dana@corp.test"
	})
	grant := edit(agentOn("okta", "x", oauthKey("client-123", "dana@corp.test")), func(o *schema.Observation) {
		o.Source = "idp:okta"
		o.Layer = 4
		o.Person = "dana@corp.test"
	})
	res := run(t, []Input{install, grant})
	if len(res.Agents) != 2 {
		t.Fatalf("want two records: %+v", res)
	}
	if len(res.Links) != 1 || res.Links[0].Key != "email:dana@corp.test" || len(res.Links[0].Agents) != 2 {
		t.Errorf("links %+v", res.Links)
	}
}

func TestTwoPeoplesGrantsNeverMerge(t *testing.T) {
	app := "entra-app:11111111-2222-3333-4444-555555555555"
	mk := func(person string) Input {
		return edit(agentOn("entra", "x", oauthKey("client-123", person), app), func(o *schema.Observation) {
			o.Source = "idp:entra"
			o.Layer = 4
		})
	}
	res := run(t, []Input{mk("dana@corp.test"), mk("lee@corp.test")})
	if len(res.Agents) != 2 {
		t.Fatalf("two people's grants merged: %+v", res)
	}
	if !slices.Equal(res.NotCovered, []string{"key_conflict.entra-app"}) {
		t.Errorf("gaps %v", res.NotCovered)
	}
	if len(res.Links) != 1 || res.Links[0].Key != app {
		t.Errorf("links %+v", res.Links)
	}
}

// A source that lists only the machine can name it differently too. The record
// has one name for each machine and keeps the others apart.
func TestRecordKeepsOtherMachineNames(t *testing.T) {
	one, two, shared := serialKey("S1"), serialKey("S2"), "platform:acme:agent-1"
	r := run(t, []Input{
		installOn("endpoint", "sams-mbp.local", "claude-code", one),
		deviceObs("fleet", "sam-s-macbook-pro", "", one),
	}).Agents[0]
	if !slices.Equal(r.Devices, []string{"sams-mbp.local"}) || !slices.Equal(r.DeviceAliases, []string{"sam-s-macbook-pro"}) {
		t.Errorf("machines %v, other names %v", r.Devices, r.DeviceAliases)
	}
	// One machine's other name is the name shown for the agent's second one.
	res := run(t, []Input{
		agentOn("endpoint", "macbook-pro", one, shared),
		agentOn("fleet", "b-host", two, shared),
		deviceObs("onepassword", "macbook-pro", "", two),
	})
	if len(res.Agents) != 1 {
		t.Fatalf("%d agents, want one on two machines", len(res.Agents))
	}
	if r = res.Agents[0]; !slices.Equal(r.Devices, []string{"b-host", "macbook-pro"}) || len(r.DeviceAliases) != 0 {
		t.Errorf("machines %v, other names %v", r.Devices, r.DeviceAliases)
	}
}

func TestSigConflictRefused(t *testing.T) {
	serial := serialKey("C02ABC123XYZ")
	shared := "resource:acme:wf-1"
	res := run(t, []Input{
		installOn("endpoint", "dev-0142", "claude-code", serial, shared),
		installOn("endpoint", "dev-0142", "cursor", serial, shared),
	})
	if len(res.Agents) != 2 {
		t.Fatalf("different tools merged: %+v", res)
	}
	if !slices.Equal(res.NotCovered, []string{"key_conflict.resource"}) {
		t.Errorf("gaps %v", res.NotCovered)
	}
	if len(res.Links) != 1 || res.Links[0].Key != shared {
		t.Errorf("links %+v", res.Links)
	}
}

func TestRoleARNIsLink(t *testing.T) {
	role := "arn:aws:iam::123456789012:role/agent-role"
	mk := func(id string) Input {
		return edit(agentOn("cloud", "x", "platform:copilot-studio:"+id, role), func(o *schema.Observation) {
			o.Source = "cluster:prod-1"
			o.Layer = 3
		})
	}
	res := run(t, []Input{mk("a1"), mk("a2")})
	if len(res.Agents) != 2 || len(res.Links) != 1 || res.Links[0].Key != role {
		t.Fatalf("role ARN merged or not linked: %+v", res)
	}
	fn := "arn:aws:lambda:us-east-1:123456789012:function:agent"
	res = run(t, []Input{
		edit(agentOn("cloud", "x", fn), func(o *schema.Observation) { o.Source = "cluster:prod-1"; o.Layer = 3 }),
		edit(agentOn("audit", "x", fn), func(o *schema.Observation) { o.Source = "cluster:prod-1"; o.Layer = 3 }),
	})
	if len(res.Agents) != 1 {
		t.Errorf("an own-resource ARN should merge: %+v", res)
	}
}

func TestCodeKeysLinkOnly(t *testing.T) {
	shared := "resource:acme:wf-1"
	fn := "arn:aws:lambda:us-east-1:123456789012:function:agent"
	code := edit(agentOn("scan", "x", shared, fn), func(o *schema.Observation) {
		o.Source = "repo:github.com/acme/agents"
		o.Layer = 1
		o.Fingerprint = "repo:github.com/acme/agents:src/agent.py#planner"
	})
	runtime := edit(agentOn("cloud", "x", shared, fn), func(o *schema.Observation) {
		o.Source = "cluster:prod-1"
		o.Layer = 3
	})
	res := run(t, []Input{code, runtime})
	if len(res.Agents) != 2 {
		t.Fatalf("code merged with runtime: %+v", res)
	}
	var keys []string
	for _, l := range res.Links {
		keys = append(keys, l.Key)
	}
	if !slices.Equal(keys, []string{fn, shared}) && !slices.Equal(keys, []string{shared, fn}) {
		t.Errorf("links %v", keys)
	}
	for _, r := range res.Agents {
		if code := strings.HasPrefix(r.PrimaryKey, "repo:"); code && slices.Contains(r.Keys, shared) {
			t.Errorf("code record holds a runtime key: %v", r.Keys)
		}
	}
}

func TestPartNamesAnInstallThroughClient(t *testing.T) {
	serial := serialKey("C02ABC123XYZ")
	part := edit(deviceObs("endpoint", "dev-0142", "", serial), func(o *schema.Observation) {
		o.Kind = schema.KindPart
		o.Attributes = schema.Attributes{"client": "claude-desktop"}
	})
	res := run(t, []Input{installOn("fleet", "dev-0142", "claude-desktop", serial), part})
	if len(res.Agents) != 1 || !slices.Equal(res.Agents[0].Members, []int{0, 1}) {
		t.Fatalf("part not joined: %+v", res)
	}
}

func TestRunErrors(t *testing.T) {
	good := installOn("endpoint", "dev-0142", "claude-code", serialKey("C02ABC123XYZ"))
	b := embedded(t)
	cases := map[string]struct {
		in   Input
		opts Options
	}{
		"no time":   {good, Options{Bundle: b}},
		"no bundle": {good, Options{At: testAt}},
		"connector": {edit(good, func(o *schema.Observation) { o.Connector = "" }), Options{At: testAt, Bundle: b}},
		"name":      {edit(good, func(o *schema.Observation) { o.Name = "" }), Options{At: testAt, Bundle: b}},
		"type":      {edit(good, func(o *schema.Observation) { o.AgentType = "nope" }), Options{At: testAt, Bundle: b}},
		"layer":     {edit(good, func(o *schema.Observation) { o.Layer = 5 }), Options{At: testAt, Bundle: b}},
	}
	for name, c := range cases {
		if _, err := Run([]Input{c.in}, c.opts); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

// partOn is a skill of a coding agent found on device:<name>.
func partOn(connector, name, client, skill string, keys ...string) Input {
	return edit(agentOn(connector, name, keys...), func(o *schema.Observation) {
		o.Kind = schema.KindPart
		o.Layer, o.AgentType, o.Name = 0, "", ""
		o.Attributes = schema.Attributes{"part_type": "skill", "client": client, "scope": "user", "name": skill}
	})
}

func TestManyPartsOneInstall(t *testing.T) {
	serial := serialKey("C02ABC123XYZ")
	inputs := []Input{installOn("endpoint", "dev-0142", "claude-code", serial)}
	for n := range 30 {
		inputs = append(inputs, partOn("endpoint", "dev-0142", "claude-code", fmt.Sprintf("skill-%02d", n), serial))
	}
	res := run(t, inputs)
	if len(res.Agents) != 1 || len(res.NotCovered) != 0 || len(res.Unlisted) != 0 {
		t.Fatalf("an install and its parts must stay one record: agents %d gaps %v unlisted %v", len(res.Agents), res.NotCovered, res.Unlisted)
	}
	if got := len(res.Agents[0].Observations); got != 31 {
		t.Errorf("observations %d, want 31", got)
	}
}

func TestAgentKeyCapCountsThings(t *testing.T) {
	shared := "resource:bedrock:shared-endpoint"
	var inputs []Input
	for n := range 21 {
		inputs = append(inputs, edit(agentOn("cloud", "x", fmt.Sprintf("platform:copilot-studio:a%02d", n), shared), func(o *schema.Observation) {
			o.Source = "cluster:prod-1"
			o.Layer = 3
		}))
	}
	res := run(t, inputs)
	if len(res.Agents) != 21 || !slices.Contains(res.NotCovered, schema.GapKeyConflict(schema.KeyResource)) {
		t.Fatalf("a key shared by 21 agents must be refused: agents %d gaps %v", len(res.Agents), res.NotCovered)
	}
}

func TestAgentKeyCapBoundary(t *testing.T) {
	build := func(count int) Result {
		var inputs []Input
		for n := range count {
			inputs = append(inputs, edit(agentOn("cloud", "x", fmt.Sprintf("platform:copilot-studio:a%02d", n), "resource:bedrock:shared-endpoint"), func(o *schema.Observation) {
				o.Source = "cluster:prod-1"
				o.Layer = 3
			}))
		}
		return run(t, inputs)
	}
	at := build(20)
	if len(at.Agents) != 1 || len(at.NotCovered) != 0 {
		t.Errorf("20 agents sharing a key must merge: agents %d gaps %v", len(at.Agents), at.NotCovered)
	}
	over := build(21)
	if len(over.Agents) != 21 || !slices.Contains(over.NotCovered, schema.GapKeyConflict(schema.KeyResource)) {
		t.Errorf("21 agents sharing a key must be refused: agents %d gaps %v", len(over.Agents), over.NotCovered)
	}
}

func TestRefusedKeyLeavesAgentUnlistedWithGap(t *testing.T) {
	// 22 agents each hold every platform key but one: each key has 21
	// holders, so every key is refused and no agent has a key left.
	const n = 22
	var inputs []Input
	for a := range n {
		var keys []string
		for k := range n {
			if k != a {
				keys = append(keys, fmt.Sprintf("platform:copilot-studio:p%02d", k))
			}
		}
		inputs = append(inputs, agentOn("cloud", "x", keys...))
	}
	res := run(t, inputs)
	if len(res.Agents) != 0 || len(res.Unlisted) != n {
		t.Fatalf("agents %d unlisted %d", len(res.Agents), len(res.Unlisted))
	}
	if !slices.Contains(res.NotCovered, schema.GapKeyConflict(schema.KeyPlatform)) {
		t.Errorf("gaps %v", res.NotCovered)
	}
}

func TestKeySharedByManyIsRefusedQuickly(t *testing.T) {
	var inputs []Input
	for n := range 5000 {
		inputs = append(inputs, agentOn("cloud", "x", "platform:copilot-studio:shared", fmt.Sprintf("resource:acme:wf-%d", n)))
	}
	res := run(t, inputs)
	if len(res.Agents) != 5000 || !slices.Contains(res.NotCovered, schema.GapKeyConflict(schema.KeyPlatform)) {
		t.Fatalf("agents %d gaps %v", len(res.Agents), res.NotCovered)
	}
	for _, r := range res.Agents {
		if slices.Contains(r.Keys, "platform:copilot-studio:shared") {
			t.Fatalf("the refused key is on %s", r.ID)
		}
	}
}
