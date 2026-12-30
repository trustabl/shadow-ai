package repos

import (
	"slices"
	"strings"
	"testing"

	"github.com/trustabl/shadow-ai/connector"
)

func TestInfo_AllPassCheckInfo(t *testing.T) {
	all := All(nil)
	var ids []string
	for _, c := range all {
		info := c.Info()
		if err := connector.CheckInfo(info); err != nil {
			t.Errorf("%s: %v", info.ID, err)
		}
		ids = append(ids, info.ID)
		if info.Category != connector.CategoryCode || !info.Free || info.Mode != connector.ModeSnapshot {
			t.Errorf("%s: category %q, free %v, mode %q", info.ID, info.Category, info.Free, info.Mode)
		}
		want := []connector.Role{connector.RoleFound, connector.RoleIdentity, connector.RoleAccess, connector.RoleRisk, connector.RoleControl}
		if !slices.Equal(info.Roles, want) {
			t.Errorf("%s: roles = %v", info.ID, info.Roles)
		}
		if len(info.Budgets) != 1 || info.Budgets[0].API != info.ID || info.Budgets[0].Requests != 200000 {
			t.Errorf("%s: budgets = %+v", info.ID, info.Budgets)
		}
		if len(info.Gaps) == 0 || len(info.Probes) == 0 || len(info.Spec.Settings) == 0 {
			t.Errorf("%s: the provider's spec, probes or gaps are missing", info.ID)
		}
		// Every pass runs the code scan, so every pass lists its standing limit.
		if !slices.Contains(info.Gaps, GapSetupPartsNotRead) {
			t.Errorf("%s: gaps %v lack %s", info.ID, info.Gaps, GapSetupPartsNotRead)
		}
	}
	if want := []string{"azure-devops", "bitbucket", "github", "gitlab"}; !slices.Equal(ids, want) {
		t.Fatalf("ids = %v, want %v", ids, want)
	}
	reg, err := connector.NewRegistry(all...)
	if err != nil {
		t.Fatal(err)
	}
	if reg == nil {
		t.Fatal("no registry")
	}
}

func TestInfo_ConstructorsMatchIDs(t *testing.T) {
	for id, c := range map[string]*Connector{
		GitHubID: GitHub(nil), GitLabID: GitLab(nil), AzureDevOpsID: AzureDevOps(nil), BitbucketID: Bitbucket(nil),
	} {
		if c.Info().ID != id {
			t.Errorf("%s: id = %s", id, c.Info().ID)
		}
	}
}

func TestParseOrg(t *testing.T) {
	good := []struct{ in, id, name string }{
		{"github:acme", "github", "acme"},
		{"gitlab:acme/platform", "gitlab", "acme/platform"},
		{"azure-devops:acme", "azure-devops", "acme"},
		{"bitbucket:acme", "bitbucket", "acme"},
		{"github: acme ", "github", "acme"},
	}
	for _, g := range good {
		id, name, err := ParseOrg(g.in)
		if err != nil || id != g.id || name != g.name {
			t.Errorf("ParseOrg(%q) = %q, %q, %v", g.in, id, name, err)
		}
	}
	if _, _, err := ParseOrg("bitbucket-dc:x"); err == nil || !strings.Contains(err.Error(), "Bitbucket Data Center is not supported yet") {
		t.Errorf("bitbucket-dc: %v", err)
	}
	for _, bad := range []string{"jira:x", "github:", "github:a,b", "acme", "github:-bad-", "github:ac me"} {
		id, name, err := ParseOrg(bad)
		if err == nil || id != "" || name != "" {
			t.Errorf("ParseOrg(%q) = %q, %q, %v", bad, id, name, err)
			continue
		}
		// The error repeats no value, only the provider word.
		if _, rest, _ := strings.Cut(bad, ":"); len(rest) >= 3 && strings.Contains(err.Error(), rest) {
			t.Errorf("ParseOrg(%q) repeats the value: %v", bad, err)
		}
	}
}
