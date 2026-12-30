package correlate

import (
	"encoding/json"
	"math/rand"
	"slices"
	"testing"

	"github.com/trustabl/shadow-ai/schema"
)

func richInputs() []Input {
	serial, uuid := serialKey("C02ABC123XYZ"), uuidKey("4C4C4544-0035-4B10-8044-B2C04F4E4D32")
	app := "entra-app:11111111-2222-3333-4444-555555555555"
	grantFor := func(person string) Input {
		return edit(agentOn("entra", "x", oauthKey("client-123", person), app), func(o *schema.Observation) {
			o.Source = "idp:entra"
			o.Layer = 4
			o.Person = person
		})
	}
	code := edit(agentOn("scan", "x", "resource:acme:wf-1"), func(o *schema.Observation) {
		o.Source = "repo:github.com/acme/agents"
		o.Layer = 1
		o.Fingerprint = "repo:github.com/acme/agents:src/agent.py#planner"
	})
	weak := edit(agentOn("endpoint", "dev-0143"), func(o *schema.Observation) { o.Keys = []string{"process-name:claude"} })
	return []Input{
		installOn("endpoint", "dev-0142", "claude-code", serial),
		installOn("fleet", "dev-0142-mdm", "claude-code", uuid),
		installOn("jamf", "dev-0142", "claude-code", serial, uuid),
		installOn("endpoint", "dev-0143", "claude-desktop", serialKey("C02DEF456UVW")),
		grantFor("dana@corp.test"),
		grantFor("lee@corp.test"),
		code,
		edit(agentOn("cloud", "x", "resource:acme:wf-1", "arn:aws:iam::123456789012:role/agent-role"), func(o *schema.Observation) {
			o.Source = "cluster:prod-1"
			o.Layer = 3
		}),
		weak,
		deviceObs("jamf", "dev-0142", "dana@corp.test", serial, uuid),
	}
}

// ownedInputs holds a device with an owner, code and its runtime, a lead,
// explicit claims and an input a source looked at in full.
func ownedInputs() []Input {
	serial, serial2 := serialKey("C02ABC123XYZ"), serialKey("C02DEF456UVW")
	img := "image:sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	code := withClaim(codeRow("dana@corp.test", img), Claim{Via: "codeowners", Person: "dana@corp.test"})
	lead := edit(agentOn("mail", "x", img, "repo:github.com/acme/agents"), func(o *schema.Observation) {
		o.Kind = schema.KindLead
		o.Person = "lee@corp.test"
		o.Name, o.AgentType, o.Layer = "", "", 0
	})
	looked := installOn("fleet", "dev-0152", "claude-desktop", serialKey("C02GHI789RST"))
	looked.OwnerLooked = true
	return []Input{
		deviceObs("jamf", "dev-0150", "dana@corp.test", serial),
		installOn("endpoint", "dev-0150", "claude-code", serial),
		withClaim(installOn("endpoint", "dev-0151", "claude-code", serial2), Claim{Via: "home_account", Account: "lee"}),
		withClaim(installOn("fleet", "dev-0151", "claude-desktop", serial2), Claim{Via: "person_domain", Person: "lee@corp.test"}),
		code,
		workload(img, "resource:acme:wf-9"),
		lead,
		looked,
	}
}

func TestOrderIndependent(t *testing.T) {
	for name, base := range map[string][]Input{"rich": richInputs(), "owned": ownedInputs()} {
		t.Run(name, func(t *testing.T) { checkOrderIndependent(t, base) })
	}
}

func checkOrderIndependent(t *testing.T, base []Input) {
	view := func(inputs []Input) []byte {
		res := run(t, inputs)
		ids := func(members []int) []string {
			var out []string
			for _, m := range members {
				out = append(out, inputs[m].Observation.ContentSHA256())
			}
			slices.Sort(out)
			return out
		}
		type rec struct {
			Record
			Members, OwnerFrom []string
			Entry              schema.Agent
		}
		var out struct {
			Agents     []rec
			Links      []Link
			NotCovered []string
			Unlisted   []string
		}
		for _, r := range res.Agents {
			m, o := ids(r.Members), ids(r.OwnerFrom)
			var entry schema.Agent
			r.Fill(&entry)
			r.Members, r.OwnerFrom = nil, nil
			out.Agents = append(out.Agents, rec{r, m, o, entry})
		}
		out.Links, out.NotCovered, out.Unlisted = res.Links, res.NotCovered, ids(res.Unlisted)
		b, err := json.Marshal(out)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	want := view(base)
	for seed := int64(1); seed <= 50; seed++ {
		shuffled := slices.Clone(base)
		rand.New(rand.NewSource(seed)).Shuffle(len(shuffled), func(i, j int) { shuffled[i], shuffled[j] = shuffled[j], shuffled[i] })
		if got := view(shuffled); string(got) != string(want) {
			t.Fatalf("seed %d changed the result:\n%s\n%s", seed, got, want)
		}
	}
}
