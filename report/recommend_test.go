package report

import (
	"fmt"
	"reflect"
	"slices"
	"testing"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/schema"
)

func TestRecommend_Sample(t *testing.T) {
	r := sampleReport()
	got := Recommend(r, sampleCatalog())
	want := []schema.Recommendation{
		{Column: "owner", Agents: 3, Connectors: []string{"endpoint"}},
		{Column: "touches", Agents: 2, Connectors: []string{"endpoint"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Recommend:\n got  %+v\n want %+v", got, want)
	}
}

// blankOwners builds n agents of which blank have no owner checked.
func blankOwners(n, blank int) *schema.Report {
	r := &schema.Report{}
	for i := 0; i < n; i++ {
		a := schema.Agent{ID: fmt.Sprintf("dsc_%016x", i)}
		if i < blank {
			a.NotChecked = []string{"owner"}
			a.Sources = []string{"okta"}
		}
		r.Agents = append(r.Agents, a)
	}
	return r
}

func TestRecommend_Threshold(t *testing.T) {
	cat := sampleCatalog()
	if got := Recommend(blankOwners(8, 1), cat); len(got) != 0 {
		t.Errorf("1 of 8 blank gave %+v, want none", got)
	}
	got := Recommend(blankOwners(8, 2), cat)
	if len(got) != 1 || got[0].Column != "owner" || got[0].Agents != 2 {
		t.Errorf("2 of 8 blank gave %+v, want one owner entry with 2 agents", got)
	}
}

func TestRecommend_NoAgents(t *testing.T) {
	// A source that can read nothing is no place to look.
	closed := connector.Info{ID: "closed", Roles: []connector.Role{connector.RoleFound}, Gaps: []string{connector.GapNoPublicAPI}}
	got := Recommend(&schema.Report{}, append(sampleCatalog(), closed))
	want := []schema.Recommendation{{Column: "found", Agents: 0,
		Connectors: []string{"code", "endpoint", "fleet", "github", "google-workspace"}}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Recommend:\n got  %+v\n want %+v", got, want)
	}
	r := &schema.Report{}
	for _, id := range []string{"code", "endpoint", "fleet", "github", "google-workspace"} {
		r.Sources = append(r.Sources, schema.SourceEntry{ID: id, Status: "used"})
	}
	if got := Recommend(r, sampleCatalog()); len(got) != 0 {
		t.Errorf("every found connector used gave %+v, want none", got)
	}
}

func TestRecommend_NoConnectorLeft(t *testing.T) {
	// The agent in code is blank in risks, and only github can fill it here.
	r := sampleReport()
	r.Agents[0].NotChecked = []string{"risks"}
	hasRisks := func(recs []schema.Recommendation) bool {
		return slices.ContainsFunc(recs, func(rec schema.Recommendation) bool { return rec.Column == "risks" })
	}
	if recs := Recommend(r, sampleCatalog()); !hasRisks(recs) {
		t.Fatalf("no risks entry while github can fill it: %+v", recs)
	}
	r.Sources = append(r.Sources, schema.SourceEntry{ID: "github", Status: "used"})
	if recs := Recommend(r, sampleCatalog()); hasRisks(recs) {
		t.Errorf("risks column kept with no connector left: %+v", recs)
	}
}

func TestRecommend_CapsAt64(t *testing.T) {
	var cat []connector.Info
	for i := 0; i < 70; i++ {
		cat = append(cat, connector.Info{
			ID: fmt.Sprintf("c%03d", i), Roles: []connector.Role{connector.RoleFound},
			Free: i >= 6, // c000 to c005 are paid and fall outside the cap
		})
	}
	got := Recommend(&schema.Report{}, cat)
	if len(got) != 1 || len(got[0].Connectors) != 64 {
		t.Fatalf("got %+v, want one entry with 64 connectors", got)
	}
	for _, id := range got[0].Connectors {
		if id < "c006" {
			t.Errorf("paid connector %s kept over a free one", id)
		}
	}
}

func TestRecommend_NoChange(t *testing.T) {
	r := sampleReport()
	before := len(r.Sources)
	Recommend(r, sampleCatalog())
	if len(r.Sources) != before || r.Recommendations != nil {
		t.Error("Recommend changed its input")
	}
}

// Each kind of agent, alone in a report, against a catalog with a source or two of
// each kind.
func TestRecommend_NamesOnlySourcesThatCanFill(t *testing.T) {
	cat := []connector.Info{
		{ID: "endpoint", Category: connector.CategoryEndpoint, Free: true,
			Roles: []connector.Role{connector.RoleFound, connector.RoleIdentity, connector.RoleAccess, connector.RoleControl}},
		{ID: "github", Category: connector.CategoryCode, Free: true,
			Roles: []connector.Role{connector.RoleFound, connector.RoleIdentity, connector.RoleAccess, connector.RoleRisk, connector.RoleControl}},
		{ID: "gitlab", Category: connector.CategoryCode, Free: true,
			Roles: []connector.Role{connector.RoleFound, connector.RoleIdentity, connector.RoleAccess, connector.RoleRisk, connector.RoleControl}},
		{ID: "fleet", Category: connector.CategoryDevice, Free: true,
			Roles: []connector.Role{connector.RoleFound, connector.RoleControl}},
		{ID: "okta", Category: connector.CategoryIdentity,
			Roles: []connector.Role{connector.RoleFound, connector.RoleIdentity, connector.RoleAccess}},
		{ID: "onepassword", Category: connector.CategoryDevice,
			Roles: []connector.Role{connector.RoleFound, connector.RoleIdentity, connector.RoleAccess}},
		{ID: "agentforce", Category: connector.CategoryBuilder,
			Roles: []connector.Role{connector.RoleFound, connector.RoleAccess}},
		{ID: "bedrock-agentcore", Category: connector.CategoryCloud,
			Roles: []connector.Role{connector.RoleFound, connector.RoleAccess}},
		{ID: "litellm", Category: connector.CategoryGateway, Free: true,
			Roles: []connector.Role{connector.RoleFound, connector.RoleAccess, connector.RoleControl}},
		{ID: "contextforge", Category: connector.CategoryGateway, Free: true,
			Roles: []connector.Role{connector.RoleFound, connector.RoleIdentity, connector.RoleAccess}},
	}
	cases := []struct {
		name  string
		agent schema.Agent
		want  []schema.Recommendation
	}{
		{"coding agent only the fleet lists", schema.Agent{
			ID: "dsc_00000000000000a1", AgentType: "coding_agent", Devices: []string{"ws-0142"},
			Sources: []string{"fleet"}, ThirdPartyOnly: true, NotChecked: []string{"owner", "touches", "risks"}},
			[]schema.Recommendation{
				{Column: "found", Agents: 1, Connectors: []string{"endpoint"}},
				{Column: "owner", Agents: 1, Connectors: []string{"endpoint"}},
				{Column: "touches", Agents: 1, Connectors: []string{"endpoint"}},
			}},
		{"agent in code", schema.Agent{
			ID: "dsc_00000000000000b2", AgentType: "code_agent", Sources: []string{"github"},
			Keys:       []string{"repo:github.com/acme/agents:src/a.py#agt_1a2b3c4d"},
			NotChecked: []string{"owner", "touches", "risks"}},
			[]schema.Recommendation{
				{Column: "owner", Agents: 1, Connectors: []string{"github"}},
				{Column: "risks", Agents: 1, Connectors: []string{"github"}},
			}},
		{"agent in a workflow file", schema.Agent{
			ID: "dsc_00000000000000b3", AgentType: "code_agent", Sources: []string{"code"},
			Keys:       []string{"repo:github.com/acme/agents:.github/workflows/claude.yml#agt_1a2b3c4d"},
			NotChecked: []string{"touches", "risks"}},
			[]schema.Recommendation{{Column: "risks", Agents: 1, Connectors: []string{"github"}}}},
		{"builder agent", schema.Agent{
			ID: "dsc_00000000000000c3", AgentType: "builder_agent", Sources: []string{"agentforce"},
			NotChecked: []string{"owner", "touches", "risks"}},
			[]schema.Recommendation{{Column: "touches", Agents: 1, Connectors: []string{"agentforce"}}}},
		{"AgentCore gateway", schema.Agent{
			ID: "dsc_00000000000000c4", AgentType: "mcp_server", Sources: []string{"bedrock-agentcore"},
			Keys:       []string{"arn:aws:bedrock-agentcore:us-east-1:111122223333:gateway/support-a1b2c3d4e5"},
			NotChecked: []string{"touches"}},
			[]schema.Recommendation{{Column: "touches", Agents: 1, Connectors: []string{"bedrock-agentcore"}}}},
		{"AgentCore runtime", schema.Agent{
			ID: "dsc_00000000000000c5", AgentType: "workload", Sources: []string{"bedrock-agentcore"},
			Keys:       []string{"arn:aws:bedrock-agentcore:us-east-1:111122223333:runtime/support-Ab3dE5gH7j"},
			NotChecked: []string{"touches"}}, nil},
		{"agent behind a gateway", schema.Agent{
			ID: "dsc_00000000000000c6", AgentType: "workload", Sources: []string{"litellm"},
			NotChecked: []string{"owner", "touches"}},
			[]schema.Recommendation{{Column: "touches", Agents: 1, Connectors: []string{"litellm"}}}},
		{"agent a gateway calls", schema.Agent{
			ID: "dsc_00000000000000c7", AgentType: "workload", Sources: []string{"contextforge"},
			NotChecked: []string{"touches"}}, nil},
		{"MCP server of a gateway", schema.Agent{
			ID: "dsc_00000000000000c8", AgentType: "mcp_server", Sources: []string{"contextforge"},
			NotChecked: []string{"touches"}},
			[]schema.Recommendation{{Column: "touches", Agents: 1, Connectors: []string{"contextforge"}}}},
		{"personal agent", schema.Agent{
			ID: "dsc_00000000000000d4", AgentType: "personal_agent", Sources: []string{"okta"},
			NotChecked: []string{"owner", "touches"}},
			[]schema.Recommendation{
				{Column: "owner", Agents: 1, Connectors: []string{"okta"}},
				{Column: "touches", Agents: 1, Connectors: []string{"okta"}},
			}},
		// 1Password can name who uses an app, and never lists all it touches.
		{"app a person uses", schema.Agent{
			ID: "dsc_00000000000000d5", AgentType: "personal_agent", Sources: []string{"onepassword"},
			NotChecked: []string{"owner", "touches"}},
			[]schema.Recommendation{{Column: "owner", Agents: 1, Connectors: []string{"onepassword"}}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := Recommend(&schema.Report{Agents: []schema.Agent{tc.agent}}, cat)
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("Recommend:\n got  %+v\n want %+v", got, tc.want)
			}
		})
	}
}

// A provider reads the repos on its own host. Any other host is a company's own server,
// which may be GitHub Enterprise Server or a self-managed GitLab.
func TestRecommend_CodeSourceOfTheRepo(t *testing.T) {
	var cat []connector.Info
	for _, id := range []string{"azure-devops", "bitbucket", "code", "github", "gitlab"} {
		cat = append(cat, connector.Info{ID: id, Category: connector.CategoryCode, Free: true, Roles: []connector.Role{connector.RoleIdentity, connector.RoleRisk}})
	}
	for _, tc := range []struct {
		repo string
		want []string
	}{
		{"github.com/acme/agents", []string{"code", "github"}},
		{"gitlab.com/acme/agents", []string{"code", "gitlab"}},
		{"bitbucket.org/acme/agents", []string{"bitbucket", "code"}},
		{"dev.azure.com/acme/core/_git/agents", []string{"azure-devops", "code"}},
		{"ssh.dev.azure.com/v3/acme/core/agents", []string{"azure-devops", "code"}},
		{"acme.visualstudio.com/core/_git/agents", []string{"azure-devops", "code"}},
		{"git.corp.test/acme/agents", []string{"code", "github", "gitlab"}},
		{"notgithub.com/acme/agents", []string{"code", "github", "gitlab"}},
	} {
		a := schema.Agent{ID: "dsc_00000000000000b4", AgentType: "code_agent", Sources: []string{"code"},
			Keys: []string{"repo:" + tc.repo + ":src/a.py#agt_1a2b3c4d"}, NotChecked: []string{"owner"}}
		want := []schema.Recommendation{{Column: "owner", Agents: 1, Connectors: tc.want}}
		if got := Recommend(&schema.Report{Agents: []schema.Agent{a}}, cat); !reflect.DeepEqual(got, want) {
			t.Errorf("%s:\n got  %+v\n want %+v", tc.repo, got, want)
		}
	}
}
