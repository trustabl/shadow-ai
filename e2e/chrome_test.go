package e2e

import (
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connectors/chromeenterprise"
	"github.com/trustabl/shadow-ai/connectors/chromeenterprise/chrometest"
	"github.com/trustabl/shadow-ai/connectors/google/googletest"
	"github.com/trustabl/shadow-ai/endpoint"
	"github.com/trustabl/shadow-ai/risk"
	"github.com/trustabl/shadow-ai/schema"
)

const (
	chromeHost   = "WS-0302"
	chromeSerial = "FIXTURESN0302"
	nanobrowser  = "imbddededgmcgfhfpcjmijokokekbkal"
)

// chromeMachine is a Windows machine on which dana has Claude for Chrome.
func chromeMachine(t *testing.T) *endpoint.Env {
	t.Helper()
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		"C/Users/dana/AppData/Local/Google/Chrome/User Data/Default/Extensions/" + claudeChrome + "/1.0.40_0/manifest.json": `{}`,
	})
	return &endpoint.Env{
		OS: "windows", Root: root, Hostname: chromeHost,
		SystemDrive: "C:", ProgramFiles: "C:/Program Files", ProgramData: "C:/ProgramData",
		Current:   endpoint.Home{Account: "dana", Path: "C:/Users/dana", Person: true},
		Processes: func() ([]endpoint.Process, error) { return nil, nil },
		Firmware:  func() (string, string, error) { return chromeSerial, "", nil },
	}
}

// chromeSees is a company's managed Chrome. It lists the same machine twice, as
// one that was set up anew and enrolled again is, and two managed profiles of
// lee, who has an AI extension in each and no enrolled machine.
func chromeSees(t *testing.T, o *org) {
	t.Helper()
	keyJSON, pub := googletest.ServiceAccountKey(t)
	chrome := chrometest.Demo(pub, o.now)
	at := o.now.Add(-2 * time.Hour)
	enrolled := func(id string) map[string]any {
		m := chrometest.Machine(id, chromeHost, "Windows", "10.0.26100", at, chrometest.BrowserProfile(chrometest.Dana, at,
			chrometest.Extension(claudeChrome, "1.0.40", "ADMIN", "SHOULD_FORCE", false, "scripting", "tabs", "<all_urls>")))
		m["serialNumber"] = strings.ToLower(chromeSerial)
		return m
	}
	chrome.Records = map[string][]map[string]any{
		chrometest.Browsers: {enrolled("b-0302-first"), enrolled("b-0302-again")},
		chrometest.Profiles: {
			chrometest.Profile("p-0302-1", chrometest.Lee, chrometest.LeeID, at,
				chrometest.ProfileExtension(nanobrowser, "0.1.13", "NORMAL", false, "tabs")),
			chrometest.Profile("p-0302-2", chrometest.Lee, chrometest.LeeID, at,
				chrometest.ProfileExtension(nanobrowser, "0.1.13", "NORMAL", false, "tabs")),
		},
	}
	srv := httptest.NewServer(chrome.Handler())
	t.Cleanup(srv.Close)
	o.endpoints["google-oauth"], o.endpoints["chrome-management"] = srv.URL, srv.URL
	o.jobs = []connector.Job{{Connector: chromeenterprise.New(),
		Settings:   map[string]string{"admin_email": googletest.Admin},
		Credential: map[string]string{"service_account_key": keyJSON}}}
}

// An extension that the machine scan and Chrome both find on one machine is one
// agent, also when the machine is enrolled twice. One in a managed profile on
// no known machine is one agent of its person. Both stay in the browser: none
// is proposed for isolation.
func TestRun_ChromeAndTheMachineScan(t *testing.T) {
	o, _ := base(t)
	o.machine = chromeMachine(t)
	chromeSees(t, &o)
	out := discover(t, o)
	if out.exit != 0 {
		t.Errorf("exit %d, want 0\n%s", out.exit, out.stderr)
	}
	byID := map[string]schema.Observation{}
	for _, ob := range out.report.Observations {
		byID[ob.ContentSHA256()] = ob
	}
	for _, want := range []struct {
		name, person     string
		sources, devices []string
		status           string
	}{
		{"Claude for Chrome", chrometest.Dana, []string{"chrome-enterprise", "endpoint"}, []string{strings.ToLower(chromeHost)},
			"installed-by-admin-policy-says-force"},
		{"Nanobrowser", chrometest.Lee, []string{"chrome-enterprise"}, nil, "installed-normally"},
	} {
		var got []schema.Agent
		for _, a := range out.report.Agents {
			if a.Name == want.name {
				got = append(got, a)
			}
		}
		if len(got) != 1 {
			t.Errorf("%s: %d agents, want one", want.name, len(got))
			continue
		}
		a := got[0]
		if !slices.Equal(a.Sources, want.sources) || !slices.Equal(a.Devices, want.devices) {
			t.Errorf("%s: sources %v on %v, want %v on %v", want.name, a.Sources, a.Devices, want.sources, want.devices)
		}
		if a.Owner == nil || a.Owner.Person != want.person {
			t.Errorf("%s: owner %+v, want %s", want.name, a.Owner, want.person)
		}
		if a.Action != risk.ActionMoveToConstrain {
			t.Errorf("%s: action %q, want %q", want.name, a.Action, risk.ActionMoveToConstrain)
		}
		var statuses []string
		for _, id := range a.Observations {
			if s, ok := byID[id].Evidence["status"].(string); ok && !slices.Contains(statuses, s) {
				statuses = append(statuses, s)
			}
		}
		if !slices.Equal(statuses, []string{want.status}) {
			t.Errorf("%s: status %v, want %s", want.name, statuses, want.status)
		}
	}
	checkJSON(t, out)
}
