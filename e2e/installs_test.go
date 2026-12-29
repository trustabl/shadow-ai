package e2e

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connector/connectortest"
	"github.com/trustabl/shadow-ai/connectors/fleet"
	"github.com/trustabl/shadow-ai/endpoint"
	"github.com/trustabl/shadow-ai/risk"
	"github.com/trustabl/shadow-ai/schema"
)

const (
	installsHost   = "ws-0301"
	installsSerial = "FIXTURESN0301"
	claudeChrome   = "fcoeoabgfenejglbffodgkkbkcdhcgfn"
	gleanFirefox   = "315f61e5-f0ce-4d6e-a521-70e8da512405"
	junieFolder    = ".local/share/JetBrains/IntelliJIdea2026.3/junie"
	unknownChrome  = "abcdefghijklmnopabcdefghijklmnop"
)

// jar is a plugin's jar that holds the descriptor xml.
func jar(t *testing.T, xml string) string {
	t.Helper()
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	w, err := z.Create("META-INF/plugin.xml")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte(xml)); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

// installedMachine is a Linux machine on which dana has an AI browser, an
// extension in Chrome, an add-on in Firefox and a plugin in a JetBrains
// editor, beside an extension and a plugin the signatures do not know.
func installedMachine(t *testing.T) *endpoint.Env {
	t.Helper()
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		"etc/os-release":                  "VERSION_ID=\"24.04\"\n",
		"sys/class/dmi/id/product_serial": installsSerial + "\n",
		"var/lib/dpkg/status":             "Package: browseros\nStatus: install ok installed\nVersion: 0.36.2\n",
		"home/dana/.config/google-chrome/Default/Extensions/" + claudeChrome + "/1.0.40_0/manifest.json": `{}`,
		"home/dana/.config/google-chrome/Default/Extensions/" + unknownChrome + "/2.0.0_0/manifest.json": `{}`,
		"home/dana/.mozilla/firefox/x1y2.default-release/extensions.json": `{"schemaVersion":37,"addons":[` +
			`{"id":"{` + gleanFirefox + `}","version":"2.5.0","type":"extension","active":true}]}`,
		"home/dana/" + junieFolder + "/lib/junie.jar": jar(t,
			`<idea-plugin><id>org.jetbrains.junie</id><name>Junie, the AI coding agent by JetBrains</name>`+
				`<version>262.1.2</version><vendor>JetBrains</vendor></idea-plugin>`),
		"home/dana/.local/share/JetBrains/IntelliJIdea2026.3/acme/lib/acme.jar": jar(t,
			`<idea-plugin><id>test.corp.acme</id><name>Acme inner tools</name><version>1.0</version></idea-plugin>`),
	})
	return &endpoint.Env{
		OS: "linux", Root: root, Elevated: true, Hostname: installsHost,
		Current:   endpoint.Home{Account: "dana", Path: "/home/dana", Person: true},
		Processes: func() ([]endpoint.Process, error) { return nil, nil },
	}
}

// fleetSees is a Fleet server that lists the same machine and the same
// software, as Fleet writes it: a Firefox id keeps its braces, a plugin has a
// name and no id, and each path is written out in full.
func fleetSees(t *testing.T) connector.Job {
	t.Helper()
	type software struct {
		ID           int      `json:"id"`
		Name         string   `json:"name"`
		Version      string   `json:"version"`
		Source       string   `json:"source"`
		Vendor       string   `json:"vendor,omitempty"`
		ExtensionID  string   `json:"extension_id,omitempty"`
		ExtensionFor string   `json:"extension_for,omitempty"`
		Paths        []string `json:"installed_paths,omitempty"`
	}
	host, err := json.Marshal(map[string]any{"hosts": []any{map[string]any{
		"id": 301, "hostname": installsHost, "display_name": installsHost, "computer_name": installsHost,
		"uuid": "aaaaaaaa-1111-4222-8333-444444444444", "hardware_serial": installsSerial,
		"platform": "ubuntu", "os_version": "Ubuntu 24.04.1 LTS", "status": "online", "team_id": nil,
		"seen_time": "2026-12-30T08:00:00Z", "software_updated_at": "2026-12-30T07:00:00Z",
		"software": []software{
			{ID: 1, Name: "browseros", Version: "0.36.2", Source: "deb_packages"},
			{ID: 2, Name: "Claude", Version: "1.0.40", Source: "chrome_extensions", ExtensionID: claudeChrome, ExtensionFor: "chrome"},
			{ID: 3, Name: "Glean", Version: "2.5.0", Source: "firefox_addons", ExtensionID: "{" + gleanFirefox + "}", ExtensionFor: "firefox"},
			{ID: 4, Name: "Junie, the AI coding agent by JetBrains", Version: "262.1.2", Source: "jetbrains_plugins", Vendor: "JetBrains",
				ExtensionFor: "IntelliJIdea", Paths: []string{"/home/dana/" + junieFolder}},
		},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	const token = "fixture-fleet-token-0002"
	page := func(n int, body string) connectortest.Exchange {
		return connectortest.Exchange{Method: "GET", Path: "/api/v1/fleet/hosts", Status: 200, Body: json.RawMessage(body),
			Query: fmt.Sprintf("disable_issues=true&order_direction=asc&order_key=id&page=%d&per_page=25&populate_software=without_vulnerability_details", n)}
	}
	srv := connectortest.NewServer(t, connectortest.Recording{Token: token,
		Exchanges: []connectortest.Exchange{page(0, string(host)), page(1, `{"hosts":[]}`)}})
	return connector.Job{Connector: fleet.New(), Settings: map[string]string{"url": srv.URL}, Credential: map[string]string{"token": token}}
}

func ownerAccount(a schema.Agent) string {
	if a.Owner == nil {
		return ""
	}
	return a.Owner.Account
}

// What a person installed in a browser or an editor is an agent on their
// machine like any other: named, with its version and where it is, tied to
// the account and the machine, in every report. An extension or a plugin the
// signatures do not know is in none of them.
func TestRun_BrowserAndEditorInstalls(t *testing.T) {
	installs := []struct {
		name, agentType, account string
		evidence                 schema.Evidence
	}{
		{"BrowserOS", "personal_agent", "",
			schema.Evidence{"kind": "installed_app", "app": "browseros", "version": "0.36.2"}},
		{"Claude for Chrome", "coding_agent", "dana",
			schema.Evidence{"kind": "browser_extension", "extension": claudeChrome, "version": "1.0.40", "browser": "chrome"}},
		{"Glean browser extension", "personal_agent", "dana",
			schema.Evidence{"kind": "browser_extension", "extension": gleanFirefox, "version": "2.5.0", "browser": "firefox"}},
		{"Junie", "coding_agent", "dana",
			schema.Evidence{"kind": "installed_app", "app": "Junie, the AI coding agent by JetBrains", "version": "262.1.2",
				"publisher": "JetBrains", "path": "~/" + junieFolder}},
	}
	for _, withFleet := range []bool{false, true} {
		t.Run(fmt.Sprintf("with Fleet %v", withFleet), func(t *testing.T) {
			o, _ := base(t)
			o.machine = installedMachine(t)
			sources := []string{"endpoint"}
			if withFleet {
				o.jobs = []connector.Job{fleetSees(t)}
				sources = append(sources, "fleet")
			}
			out := discover(t, o)
			if out.exit != 0 {
				t.Errorf("exit %d, want 0\n%s", out.exit, out.stderr)
			}
			byID := map[string]schema.Observation{}
			for _, ob := range out.report.Observations {
				byID[ob.ContentSHA256()] = ob
			}
			for _, want := range installs {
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
				if a.AgentType != want.agentType || !slices.Equal(a.Sources, sources) {
					t.Errorf("%s: type %q, sources %v; want %q, %v", want.name, a.AgentType, a.Sources, want.agentType, sources)
				}
				// None of them is moved into a sandbox: each works where the
				// person does.
				if a.Action != risk.ActionMoveToConstrain {
					t.Errorf("%s: action %q, want %q", want.name, a.Action, risk.ActionMoveToConstrain)
				}
				if account := ownerAccount(a); account != want.account {
					t.Errorf("%s: account %q, want %q", want.name, account, want.account)
				}
				if !slices.Equal(a.Devices, []string{installsHost}) {
					t.Errorf("%s: devices %v, want %s", want.name, a.Devices, installsHost)
				}
				if len(a.Observations) != len(sources) {
					t.Errorf("%s: %d observations, want one from each of %v", want.name, len(a.Observations), sources)
				}
				for _, id := range a.Observations {
					ob := byID[id]
					if g, w := fmt.Sprint(ob.Evidence), fmt.Sprint(want.evidence); g != w {
						t.Errorf("%s from %s: evidence %s, want %s", want.name, ob.Connector, g, w)
					}
				}
			}
			page := string(readWritten(t, out.written, ".html"))
			// Version 1 of the report, for a Console that reads no other.
			v1, _ := schema.V1Form(out.report, out.at)
			if v1 == nil {
				t.Fatal("the report has no version 1 form")
			}
			for _, want := range installs {
				if !strings.Contains(page, `"`+want.name+`"`) {
					t.Errorf("the page does not name %s", want.name)
				}
				if !slices.ContainsFunc(v1.Observations, func(ob schema.Observation) bool {
					return ob.Name == want.name && fmt.Sprint(ob.Evidence) == fmt.Sprint(want.evidence)
				}) {
					t.Errorf("version 1 of the report does not have %s", want.name)
				}
			}
			checkJSON(t, out)
			for _, ext := range []string{".json", ".html", ".sarif"} {
				text := string(readWritten(t, out.written, ext))
				for _, unknown := range []string{unknownChrome, "test.corp.acme", "Acme inner tools"} {
					if strings.Contains(text, unknown) || strings.Contains(out.stdout+out.stderr, unknown) {
						t.Errorf("the %s report or the terminal names %s, which the signatures do not know", ext, unknown)
					}
				}
			}
		})
	}
}
