package all_test

import (
	"errors"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connectors/all"
	"github.com/trustabl/shadow-ai/connectors/internal/awsread"
	"github.com/trustabl/shadow-ai/connectors/kubernetes/kubetest"
	"github.com/trustabl/shadow-ai/detect"
	"github.com/trustabl/shadow-ai/detect/detecttest"
)

// v1 is every connector the first version ships, in id order.
var v1 = []string{
	"a2a-cards", "agent-365", "agentforce", "azure-devops", "bedrock-agentcore",
	"bitbucket", "chrome-enterprise", "cloud-ecs", "cluster-kubernetes",
	"contextforge", "copilot-studio", "entra", "fleet", "github", "gitlab",
	"google-workspace", "jaeger", "litellm", "m365", "n8n", "okta", "onepassword",
	"openai-frontier", "opentelemetry", "slack", "tempo",
}

func TestRegistry_Builds(t *testing.T) {
	reg, err := all.Registry()
	if err != nil {
		t.Fatal(err)
	}
	if got, want := len(reg.IDs()), len(all.Connectors()); got != want {
		t.Errorf("registry holds %d connectors, the list holds %d", got, want)
	}
}

func TestRegistry_VarNamesAreUnique(t *testing.T) {
	for name, registry := range map[string]func() (*connector.Registry, error){"Registry": all.Registry, "RolesOnlyRegistry": all.RolesOnlyRegistry} {
		reg, err := registry()
		if err != nil {
			t.Fatal(err)
		}
		if err := detect.CheckVarNames(reg); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// plain is an Info without its functions, which cannot be compared.
func plain(info connector.Info) connector.Info {
	info.Spec.Settings = slices.Clone(info.Spec.Settings)
	for i := range info.Spec.Settings {
		info.Spec.Settings[i].Check, info.Spec.Settings[i].Here = nil, nil
	}
	info.Spec.Credentials = slices.Clone(info.Spec.Credentials)
	for i, form := range info.Spec.Credentials {
		fields := slices.Clone(form.Fields)
		for j := range fields {
			fields[j].Check = nil
		}
		info.Spec.Credentials[i].Fields = fields
	}
	return info
}

// The image's registry has the same sources in the same words, but for each
// that would read with the AWS default credential chain. That one takes no
// key there. A source that is added with the chain has to be in both.
func TestRolesOnlyRegistry(t *testing.T) {
	reg, err := all.Registry()
	if err != nil {
		t.Fatal(err)
	}
	roles, err := all.RolesOnlyRegistry()
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(roles.IDs(), reg.IDs()) {
		t.Fatalf("sources %v, want %v", roles.IDs(), reg.IDs())
	}
	var aws []string
	for _, c := range reg.All() {
		before := c.Info()
		other, _ := roles.Get(before.ID)
		after := other.Info()
		if before.Spec.Ambient != awsread.Ambient {
			if !reflect.DeepEqual(plain(before), plain(after)) {
				t.Errorf("%s differs: %+v", before.ID, after)
			}
			continue
		}
		aws = append(aws, before.ID)
		if len(after.Spec.Credentials) != 0 || len(after.Spec.Refuses.Fields) == 0 || after.Spec.Ambient == before.Spec.Ambient {
			t.Errorf("%s still takes a key: %+v", before.ID, after.Spec)
		}
	}
	if !slices.Equal(aws, []string{"bedrock-agentcore", "cloud-ecs"}) {
		t.Errorf("sources that read AWS: %v", aws)
	}
}

func TestConnectors_EveryV1Source(t *testing.T) {
	var ids []string
	for _, c := range all.Connectors() {
		ids = append(ids, c.Info().ID)
	}
	if !slices.Equal(ids, v1) {
		t.Errorf("connectors in this order:\n%v\nwant:\n%v", ids, v1)
	}
}

// liveChecks are the connectors that have run against a real account, with the
// day and the kind of account. A live status needs that run first, so a
// connector joins this list only with its live check.
var liveChecks = map[string]connector.Tested{
	"a2a-cards":          {Date: "2026-12-17", Tenant: connector.TenantSelfHosted},
	"agentforce":         {Date: "2026-12-17", Tenant: connector.TenantDeveloper},
	"bitbucket":          {Date: "2026-12-17", Tenant: connector.TenantFree},
	"cluster-kubernetes": {Date: "2026-12-17", Tenant: connector.TenantSelfHosted},
	"contextforge":       {Date: "2026-12-30", Tenant: connector.TenantSelfHosted},
	"fleet":              {Date: "2026-12-17", Tenant: connector.TenantSelfHosted},
	"github":             {Date: "2026-12-17", Tenant: connector.TenantFree},
	"gitlab":             {Date: "2026-12-17", Tenant: connector.TenantFree},
	"jaeger":             {Date: "2026-12-30", Tenant: connector.TenantSelfHosted},
	"litellm":            {Date: "2026-12-30", Tenant: connector.TenantSelfHosted},
	"n8n":                {Date: "2026-12-18", Tenant: connector.TenantSelfHosted},
	"okta":               {Date: "2026-12-18", Tenant: connector.TenantFree},
	"opentelemetry":      {Date: "2026-12-30", Tenant: connector.TenantSelfHosted},
	"tempo":              {Date: "2026-12-30", Tenant: connector.TenantSelfHosted},
}

func TestConnectors_LiveOnlyAfterALiveCheck(t *testing.T) {
	for _, c := range all.Connectors() {
		info := c.Info()
		want, checked := liveChecks[info.ID]
		if info.Tested != want {
			t.Errorf("%s: Tested = %+v, want %+v", info.ID, info.Tested, want)
		}
		if checked && !info.Tested.Live() {
			t.Errorf("%s had its live check but is not live", info.ID)
		}
	}
}

// The report page has its own list of the gateways, whose agents it words as the
// gateway's, of the sources of traces, whose records it shows as what an agent was
// seen using, and of the platforms that govern their agents, which it names as the place
// to control one.
func TestConnectors_ThePageKnowsEveryGatewayAndTraceSource(t *testing.T) {
	js, err := os.ReadFile("../../report/html/core.js")
	if err != nil {
		t.Fatal(err)
	}
	for list, holds := range map[string]func(connector.Info) bool{
		"GATEWAYS":      func(info connector.Info) bool { return info.Category == connector.CategoryGateway },
		"TRACE_SOURCES": func(info connector.Info) bool { return info.Category == connector.CategoryTelemetry },
		"PLATFORMS":     func(info connector.Info) bool { return info.GovernsAgents },
	} {
		named := regexp.MustCompile(`const ` + list + ` = \[(.*)\]`).FindSubmatch(js)
		if named == nil {
			t.Fatalf("core.js has no %s", list)
		}
		var ids []string
		for _, c := range all.Connectors() {
			if info := c.Info(); holds(info) {
				ids = append(ids, "'"+info.ID+"'")
			}
		}
		if want := strings.Join(ids, ", "); string(named[1]) != want {
			t.Errorf("%s in core.js is %s, want %s", list, named[1], want)
		}
	}
}

// A container or a CI runner shows no sign of a source but this tool's own variables for
// it. Setting them must be enough to have the source looked at.
func TestConnectors_FoundByTheirOwnVariables(t *testing.T) {
	for name, registry := range map[string]func() (*connector.Registry, error){"Registry": all.Registry, "RolesOnlyRegistry": all.RolesOnlyRegistry} {
		reg, err := registry()
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range reg.All() {
			info := c.Info()
			vars := map[string]string{}
			for _, f := range info.Spec.Settings {
				vars[detect.VarName(info.ID, f.Name)] = "x"
			}
			for _, form := range info.Spec.Credentials {
				for _, f := range form.Fields {
					vars[detect.VarName(info.ID, f.Name)] = "x"
				}
			}
			if len(vars) == 0 {
				continue // it reads nothing, as OpenAI Frontier
			}
			one, err := connector.NewRegistry(c)
			if err != nil {
				t.Fatal(err)
			}
			plan, err := detect.Survey(t.Context(), detect.Options{
				Registry: one, Machine: detecttest.Machine{GOOS: "linux", Vars: vars}.Machine(), Keyring: detecttest.MockKeyring(t),
			})
			if err != nil {
				t.Fatal(err)
			}
			if s := plan.Sources[0]; s.Status == detect.StatusNotDetected {
				t.Errorf("%s: %s is %s with every variable of it set", name, info.ID, s.Status)
			}
		}
	}
}

func TestConnectors_FreshValues(t *testing.T) {
	a, b := all.Connectors(), all.Connectors()
	if len(a) != len(b) {
		t.Fatalf("two calls gave %d and %d connectors", len(a), len(b))
	}
	for i := range a {
		if sameValue(a[i], b[i]) {
			t.Errorf("connector %s is shared between two calls", a[i].Info().ID)
		}
	}
	var _ []connector.Connector = a
}

// sameValue is true when two connectors are one pointer to a value that can
// hold state. A type of size zero is never the same value: the Go spec says
// that pointers to distinct zero-size variables may or may not be equal
// (Comparison operators), and such a value holds no state to share.
func sameValue(a, b connector.Connector) bool {
	va, vb := reflect.ValueOf(a), reflect.ValueOf(b)
	if va.Kind() != reflect.Pointer || vb.Kind() != reflect.Pointer {
		return false
	}
	if va.Type().Elem().Size() == 0 {
		return false
	}
	return va.Pointer() == vb.Pointer()
}

// A source that takes no credential is set up by its variables, so they are enough on
// a machine that shows no other sign of it, such as a container.
func TestConnectors_VariablesAloneSetASourceUp(t *testing.T) {
	config := kubetest.File(t, "config", []byte("current-context: lab\n"+
		"contexts:\n- name: lab\n  context:\n    cluster: lab\n    user: reader\n"+
		"clusters:\n- name: lab\n  cluster:\n    server: https://k8s.corp.test:6443\n"+
		"users:\n- name: reader\n  user:\n    token: "+kubetest.SampleToken+"\n"))
	setups := map[string][]map[string]string{
		"a2a-cards": {{"hosts": "agents.corp.test"}},
		"cluster-kubernetes": {
			{"api_url": "https://k8s.corp.test:6443", "token_file": kubetest.TokenFile(t, kubetest.SampleToken)},
			{"kubeconfig": config},
		},
		"opentelemetry": {{"path": t.TempDir()}},
	}
	for _, c := range all.Connectors() {
		info := c.Info()
		if len(info.Spec.Credentials) > 0 || info.Spec.Ambient != "" || len(info.Spec.Settings) == 0 {
			continue
		}
		if got, want := len(setups[info.ID]), max(1, len(info.Spec.Ways)); got != want {
			t.Errorf("%s: %d ways to set it up are tried here, want %d", info.ID, got, want)
		}
		reg, err := connector.NewRegistry(c)
		if err != nil {
			t.Fatal(err)
		}
		for _, settings := range setups[info.ID] {
			vars := map[string]string{}
			for name, value := range settings {
				vars[detect.VarName(info.ID, name)] = value
			}
			p, err := detect.Survey(t.Context(), detect.Options{Registry: reg, Machine: detecttest.Machine{GOOS: "linux", Vars: vars}.Machine(),
				Keyring: detecttest.BrokenKeyring(t, errors.New("no keychain"))})
			if err != nil {
				t.Fatal(err)
			}
			if s := p.Sources[0]; s.Status != detect.StatusReady {
				t.Errorf("%s with %v: %s (%s)", info.ID, settings, s.Status, s.Why)
			}
		}
	}
}
