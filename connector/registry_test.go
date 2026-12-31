package connector

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/schema"
)

func TestValidID(t *testing.T) {
	for _, id := range []string{"okta", "aws-securityhub", "a", strings.Repeat("a", 63)} {
		if !ValidID(id) {
			t.Errorf("%q should be valid", id)
		}
	}
	for _, id := range []string{"", "1password-events", "Okta", "okta_x", "-okta", "okta.x", strings.Repeat("a", 64)} {
		if ValidID(id) {
			t.Errorf("%q should be refused", id)
		}
	}
}

// withAddress gives an Info the setting url as its one address.
func withAddress(i *Info, f Field) {
	f.Name = "url"
	i.Spec.Settings = append(i.Spec.Settings, f)
	i.Spec.AddressSettings = []string{"url"}
}

func needsHTTPS(v string) string {
	if !strings.HasPrefix(v, "https://") {
		return "must start with https://"
	}
	return ""
}

func TestCheckInfo(t *testing.T) {
	if err := CheckInfo(validInfo()); err != nil {
		t.Fatalf("a valid Info was refused: %v", err)
	}
	hosted := validInfo()
	withAddress(&hosted, Field{Default: "https://acme.test", Check: needsHTTPS})
	if err := CheckInfo(hosted); err != nil {
		t.Fatalf("an address with a default was refused: %v", err)
	}
	cases := map[string]struct {
		field  string
		change func(*Info)
	}{
		"id":                 {"id", func(i *Info) { i.ID = "Acme" }},
		"name empty":         {"name", func(i *Info) { i.Name = "" }},
		"name long":          {"name", func(i *Info) { i.Name = strings.Repeat("n", 65) }},
		"name control":       {"name", func(i *Info) { i.Name = "Acme\nDirectory" }},
		"name leading space": {"name", func(i *Info) { i.Name = " Acme" }},
		"name trailing":      {"name", func(i *Info) { i.Name = "Acme " }},
		"no roles":           {"roles", func(i *Info) { i.Roles = nil }},
		"unknown role":       {"roles", func(i *Info) { i.Roles = []Role{"boss"} }},
		"role twice":         {"roles", func(i *Info) { i.Roles = []Role{RoleRisk, RoleRisk} }},
		"category":           {"category", func(i *Info) { i.Category = "other" }},
		"mode":               {"mode", func(i *Info) { i.Mode = "" }},
		"tested date only":   {"tested", func(i *Info) { i.Tested = Tested{Date: "2026-12-01"} }},
		"tested tenant only": {"tested", func(i *Info) { i.Tested = Tested{Tenant: TenantOwn} }},
		"tested bad date":    {"tested", func(i *Info) { i.Tested = Tested{"2026-13-01", TenantOwn} }},
		"tested bad tenant":  {"tested", func(i *Info) { i.Tested = Tested{"2026-12-01", "acme-prod"} }},
		"setting name":       {"spec", func(i *Info) { i.Spec.Settings[0].Name = "Domain" }},
		"setting twice":      {"spec", func(i *Info) { i.Spec.Settings[1].Name = "domain" }},
		"credential field":   {"spec", func(i *Info) { i.Spec.Credentials[0].Fields[0].Name = "1key" }},
		"credential twice": {"spec", func(i *Info) {
			i.Spec.Credentials[0].Fields = append(i.Spec.Credentials[0].Fields, Field{Name: "private_key"})
		}},
		"form name":         {"spec", func(i *Info) { i.Spec.Credentials[0].Name = "Key" }},
		"form twice":        {"spec", func(i *Info) { i.Spec.Credentials[1].Name = "private-key" }},
		"form no fields":    {"spec", func(i *Info) { i.Spec.Credentials[0].Fields = nil }},
		"form settings key": {"spec", func(i *Info) { i.Spec.FormSettings = map[string][]string{"nope": {"client_id"}} }},
		"form settings val": {"spec", func(i *Info) { i.Spec.FormSettings = map[string][]string{"api-token": {"nope"}} }},
		"address setting":   {"spec", func(i *Info) { i.Spec.AddressSettings = []string{"nope"} }},
		"default, required": {"spec", func(i *Info) { withAddress(i, Field{Required: true, Default: "https://acme.test"}) }},
		"default, refused":  {"spec", func(i *Info) { withAddress(i, Field{Default: "acme.test", Check: needsHTTPS}) }},
		"default, no address": {"spec", func(i *Info) {
			withAddress(i, Field{Default: "https://acme.test"})
			i.Spec.AddressSettings = nil
		}},
		"refused no reason":  {"spec", func(i *Info) { i.Spec.Refuses.Why = " " }},
		"refused nothing":    {"spec", func(i *Info) { i.Spec.Refuses.Fields, i.Spec.Refuses.Signs = nil, nil }},
		"refused field name": {"spec", func(i *Info) { i.Spec.Refuses.Fields = []string{"Password"} }},
		"refused setting":    {"spec", func(i *Info) { i.Spec.Refuses.Fields = []string{"domain"} }},
		"refused credential": {"spec", func(i *Info) { i.Spec.Refuses.Fields = []string{"api_token"} }},
		"refused command":    {"spec", func(i *Info) { i.Spec.Refuses.Signs[0] = Probe{Kind: ProbeCommand, Name: "acme-cli"} }},
		"refused variable":   {"spec", func(i *Info) { i.Spec.Refuses.Signs[0].Name = "acme_password" }},
		"probe kind":         {"probes", func(i *Info) { i.Probes[0].Kind = "magic" }},
		"probe os":           {"probes", func(i *Info) { i.Probes[0].OS = "plan9" }},
		"probe command":      {"probes", func(i *Info) { i.Probes[0].Name = "-x" }},
		"probe process":      {"probes", func(i *Info) { i.Probes[4].Name = "a b" }},
		"probe env":          {"probes", func(i *Info) { i.Probes[3].Name = "acme_token" }},
		"probe app":          {"probes", func(i *Info) { i.Probes[2].Name = "Acme/Desktop" }},
		"probe file root":    {"probes", func(i *Info) { i.Probes[1].Name = ".acme/config" }},
		"probe file dots":    {"probes", func(i *Info) { i.Probes[1].Name = "~/a/../b" }},
		"probe file control": {"probes", func(i *Info) { i.Probes[1].Name = "~/a\tb" }},
		"probe file long":    {"probes", func(i *Info) { i.Probes[1].Name = "~/" + strings.Repeat("a", 254) }},
		"gap name":           {"gaps", func(i *Info) { i.Gaps = []string{"Bad Gap"} }},
		"gap twice":          {"gaps", func(i *Info) { i.Gaps = []string{"a", "a"} }},
		"side gap name":      {"side gaps", func(i *Info) { i.SideGaps = []string{"Bad Gap"} }},
		"side gap twice":     {"side gaps", func(i *Info) { i.SideGaps = []string{"a", "a"} }},
		"side gap is a gap":  {"side gaps", func(i *Info) { i.Gaps, i.SideGaps = []string{"a"}, []string{"a"} }},
		"need":               {"needs", func(i *Info) { i.Needs = []string{"everything"} }},
		"need platform":      {"needs", func(i *Info) { i.Needs = []string{"platform:Bad"} }},
		"need twice":         {"needs", func(i *Info) { i.Needs = []string{NeedRepos, NeedRepos} }},
		"budget api":         {"budgets", func(i *Info) { i.Budgets[0].API = "Dir" }},
		"budget twice":       {"budgets", func(i *Info) { i.Budgets = append(i.Budgets, i.Budgets[0]) }},
		"budget zero":        {"budgets", func(i *Info) { i.Budgets[0].Requests = 0 }},
		"budget huge":        {"budgets", func(i *Info) { i.Budgets[0].Requests = 1_000_001 }},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			info := validInfo()
			c.change(&info)
			var ie *InfoError
			if err := CheckInfo(info); !errors.As(err, &ie) || ie.Field != c.field {
				t.Fatalf("got %v, want an InfoError for %q", err, c.field)
			}
		})
	}
}

func TestInfoError_Text(t *testing.T) {
	err := &InfoError{ID: "acme", Field: "mode", Reason: "must be snapshot or incremental"}
	if got := err.Error(); got != "connector acme: mode must be snapshot or incremental" {
		t.Errorf("got %q", got)
	}
}

func TestTested(t *testing.T) {
	var zero Tested
	if zero.Live() || zero.Status() != "untested" {
		t.Errorf("zero value: live %v, status %q", zero.Live(), zero.Status())
	}
	live := Tested{"2026-12-01", TenantDeveloper}
	if !live.Live() || live.Status() != "live" {
		t.Errorf("live: %v, %q", live.Live(), live.Status())
	}
}

func TestNewRegistry(t *testing.T) {
	named := func(id string) Connector {
		info := validInfo()
		info.ID = id
		return fake{info}
	}
	r, err := NewRegistry(named("zeta"), named("acme"), named("mid"))
	if err != nil {
		t.Fatal(err)
	}
	wantStrings(t, r.IDs(), []string{"acme", "mid", "zeta"})
	all := r.All()
	if len(all) != 3 || all[0].Info().ID != "acme" || all[2].Info().ID != "zeta" {
		t.Errorf("All is not in id order")
	}
	if c, ok := r.Get("mid"); !ok || c.Info().ID != "mid" {
		t.Error("Get mid")
	}
	if _, ok := r.Get("none"); ok {
		t.Error("Get found a connector that is not there")
	}
	// The slices are copies.
	r.IDs()[0] = "changed"
	r.All()[0] = nil
	wantStrings(t, r.IDs(), []string{"acme", "mid", "zeta"})
	if r.All()[0] == nil {
		t.Error("All returned the registry's own slice")
	}

	bad := validInfo()
	bad.ID = "bad-one"
	bad.Mode = "never"
	for name, c := range map[string]struct {
		in   []Connector
		want string
	}{
		"nil":       {[]Connector{named("acme"), nil}, ""},
		"invalid":   {[]Connector{fake{bad}}, "bad-one"},
		"duplicate": {[]Connector{named("acme"), named("acme")}, "acme"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := NewRegistry(c.in...); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("err %v, want it to name %q", err, c.want)
			}
		})
	}
}

func TestRoles_MatchSchema(t *testing.T) {
	for got, want := range map[Role]string{
		RoleFound: schema.RoleFound, RoleIdentity: schema.RoleIdentity, RoleAccess: schema.RoleAccess,
		RoleRisk: schema.RoleRisk, RoleControl: schema.RoleControl,
	} {
		if string(got) != want {
			t.Errorf("role %q, schema %q", got, want)
		}
	}
}

// ValidGapName must agree with the report's own rule on shape.
func TestGapName_MatchesReportRule(t *testing.T) {
	at := time.Date(2026, 1, 15, 9, 30, 0, 0, time.UTC)
	for _, name := range []string{"okta-system-log", "read_denied.home", "a", "-x", "X", "a b", "a:b", strings.Repeat("a", 65)} {
		raw := `{"schema_version":"1","collector":"discover","reported_at":"2026-01-15T09:30:00Z","not_covered":["` + name + `"],"observations":[]}`
		report, _ := schema.ParseReport([]byte(raw), at)
		if taken := report != nil; taken != ValidGapName(name) {
			t.Errorf("%q: the report takes it %v, ValidGapName says %v", name, taken, ValidGapName(name))
		}
	}
}

func TestValidCode(t *testing.T) {
	for code, want := range map[string]bool{"not_visible": true, "a": true, "Bad": false, "a-b": false, "": false, strings.Repeat("a", 33): false} {
		if ValidCode(code) != want {
			t.Errorf("%q: want %v", code, want)
		}
	}
}

func TestCheckInfo_Ways(t *testing.T) {
	info := func(ways ...Way) Info {
		i := validInfo()
		i.Spec = Spec{Settings: []Field{{Name: "domain", Required: true}, {Name: "address"}, {Name: "config"}, {Name: "context"}}, Ways: ways}
		return i
	}
	address, config := Way{Needs: []string{"address"}}, Way{Needs: []string{"config"}, Takes: []string{"context"}}
	if err := CheckInfo(info(address, config)); err != nil {
		t.Errorf("two ways were refused: %v", err)
	}
	keyed := info(address, config)
	keyed.Spec.Credentials = validInfo().Spec.Credentials
	ambient := info(address, config)
	ambient.Spec.Ambient = "role of this machine"
	for name, i := range map[string]Info{
		"only one":                 info(address),
		"one that needs nothing":   info(address, Way{Takes: []string{"config"}}),
		"a name that is not known": info(address, Way{Needs: []string{"nope"}}),
		"a setting in two":         info(address, Way{Needs: []string{"config"}, Takes: []string{"address"}}),
		"a required setting":       info(address, Way{Needs: []string{"domain"}}),
		"beside a credential":      keyed,
		"beside an identity":       ambient,
	} {
		if err := CheckInfo(i); err == nil {
			t.Errorf("%s: passed", name)
		}
	}
}
