package connector

import (
	"context"
	"strings"
	"testing"
)

// fake is a connector with a fixed Info, for registry tests.
type fake struct{ info Info }

func (f fake) Info() Info { return f.info }

func (f fake) Detect(context.Context, Env) (Availability, error) { return Availability{}, nil }

func (f fake) Sync(context.Context, Input) (*Output, error) { return &Output{}, nil }

// validInfo is an Info that passes CheckInfo and uses every part of it.
func validInfo() Info {
	return Info{
		ID:       "acme",
		Name:     "Acme Directory",
		Roles:    []Role{RoleFound, RoleIdentity},
		Category: CategoryIdentity,
		Mode:     ModeIncremental,
		Tested:   Tested{Date: "2026-12-01", Tenant: TenantDeveloper},
		Spec: Spec{
			Settings: []Field{{Name: "domain", Required: true}, {Name: "client_id"}},
			Credentials: []CredentialForm{
				{Name: "private-key", Fields: []Field{{Name: "private_key", Required: true}}},
				{Name: "api-token", Fields: []Field{{Name: "api_token", Required: true}}},
			},
			FormSettings:    map[string][]string{"private-key": {"client_id"}},
			AddressSettings: []string{"domain"},
			Refuses: Refusal{Fields: []string{"password"}, Why: "this source reads with a token",
				Signs: []Probe{{Kind: ProbeEnv, Name: "ACME_PASSWORD"}, {Kind: ProbeFile, Name: "~/.acme/password"}}},
		},
		Probes: []Probe{
			{Kind: ProbeCommand, Name: "acme-cli"},
			{Kind: ProbeFile, Name: "~/.acme/config.json", OS: "linux"},
			{Kind: ProbeApp, Name: "Acme Desktop (beta)", OS: "darwin"},
			{Kind: ProbeEnv, Name: "ACME_TOKEN"},
			{Kind: ProbeProcess, Name: "acme-agent", OS: "windows"},
		},
		Gaps:    []string{"acme-audit-log"},
		Needs:   []string{NeedRepos, NeedHosts, NeedPlatform("other")},
		Budgets: []Budget{{API: "directory", Requests: 500}},
	}
}

func wantStrings(t *testing.T, got, want []string) {
	t.Helper()
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("got %q, want %q", got, want)
	}
}
