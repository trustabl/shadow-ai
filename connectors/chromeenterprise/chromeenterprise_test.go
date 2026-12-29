package chromeenterprise_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connector/connectortest"
	"github.com/trustabl/shadow-ai/connectors/chromeenterprise"
	"github.com/trustabl/shadow-ai/connectors/chromeenterprise/chrometest"
	"github.com/trustabl/shadow-ai/connectors/internal/goldentest"
	"github.com/trustabl/shadow-ai/connectors/internal/googleauth"
	"github.com/trustabl/shadow-ai/connectors/internal/googleauth/googleauthtest"
	"github.com/trustabl/shadow-ai/schema"
	"github.com/trustabl/shadow-ai/signatures"
)

// The extensions of the test's own bundle, beside the sample's.
const (
	personalID = "bcdefghijklmnopabcdefghijklmnopa" // a personal agent
	serverID   = "cdefghijklmnopabcdefghijklmnopab" // a tool server, which is no agent
)

func bundle(t *testing.T) *signatures.Bundle {
	t.Helper()
	product := func(id, name, kind, agentType, extension string) string {
		return fmt.Sprintf(`{"id":%q,"name":%q,"vendor":"Demo","kind":%q,"layer":2,"agent_type":%q,"confidence":60,"browser":[%q],"sources":["https://example.com/"]}`,
			id, name, kind, agentType, extension)
	}
	b, err := signatures.Parse([]byte(`{"format":1,"version":"2026-01-01","products":[` + strings.Join([]string{
		product("claude-chrome", "Claude for Chrome", "agent", "coding_agent", chrometest.ClaudeID),
		product("demo-browser-agent", "Demo Browser Agent", "agent", "personal_agent", personalID),
		product("demo-tool-server", "Demo Tool Server", "lead", "mcp_server", serverID),
	}, ",") + `],"personal_agents":[],"frameworks":[],"mcp_configs":[],"ai_hosts":[],"enforcement_programs":[],
	"correlation":{"junk_values":["To be filled by O.E.M."],"key_cap":20},"owner_fields":[]}`))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// setup starts the sample company, changed by change, and returns an input for
// it with the log it writes.
func setup(t *testing.T, change func(*chrometest.Fake)) (connector.Input, *chrometest.Fake, *bytes.Buffer) {
	t.Helper()
	file, public := googleauthtest.ServiceAccountKey(t)
	f := chrometest.Demo(public, connectortest.Now)
	if change != nil {
		change(f)
	}
	srv := httptest.NewServer(f.Handler())
	t.Cleanup(srv.Close)
	in := connectortest.Input(map[string]string{"admin_email": googleauthtest.Admin}, map[string]string{"service_account_key": file})
	in.Endpoints = map[string]string{googleauth.API: srv.URL, chromeenterprise.API: srv.URL}
	in.Signatures = bundle(t)
	var log bytes.Buffer
	in.Log = slog.New(slog.NewTextHandler(&log, nil))
	return in, f, &log
}

func sync(t *testing.T, in connector.Input) *connector.Output {
	t.Helper()
	out, err := chromeenterprise.New().Sync(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	connectortest.Check(t, chromeenterprise.New().Info(), out)
	return out
}

// lines writes each observation on one line, sorted.
func lines(t *testing.T, out *connector.Output) []string {
	t.Helper()
	var all []string
	for _, o := range out.Observations {
		said, about := o.Evidence, strings.Join([]string{o.Fingerprint, o.Person}, " ")
		if o.Kind == schema.KindDevice {
			said, about = schema.Evidence(o.Attributes), fmt.Sprint(len(o.Keys), " keys")
		}
		raw, err := json.Marshal(said)
		if err != nil {
			t.Fatal(err)
		}
		all = append(all, fmt.Sprintf("%s %s %s %s", o.Kind, o.Source, about, raw))
	}
	slices.Sort(all)
	return all
}

func gaps(out *connector.Output) string {
	var all []string
	for _, g := range out.SortedGaps() {
		all = append(all, g.Name+"="+g.Reason)
	}
	return strings.Join(all, " ")
}

func wantLines(t *testing.T, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestSync(t *testing.T) {
	in, f, _ := setup(t, nil)
	out := sync(t, in)
	wantLines(t, lines(t, out), []string{
		`agent device:sams-macbook-pro.local process:claude-chrome sam@corp.test {"agent_id":"fcoeoabgfenejglbffodgkkbkcdhcgfn","kind":"platform_record","platform":"chrome-enterprise","status":"installed-normally-policy-says-block-turned-off","tools":["corp.test","scripting"],"versions":["1.0.31"]}`,
		`agent device:sams-macbook-pro.local process:claude-chrome sam@corp.test {"browser":"chrome","extension":"fcoeoabgfenejglbffodgkkbkcdhcgfn","kind":"browser_extension","version":"1.0.31"}`,
		`agent device:win-0077 process:claude-chrome dana@corp.test {"agent_id":"fcoeoabgfenejglbffodgkkbkcdhcgfn","kind":"platform_record","platform":"chrome-enterprise","status":"installed-by-admin-policy-says-force","tools":["all sites","debugger","nativeMessaging","scripting","tabs"],"versions":["1.0.36"]}`,
		`agent device:win-0077 process:claude-chrome dana@corp.test {"browser":"chrome","extension":"fcoeoabgfenejglbffodgkkbkcdhcgfn","kind":"browser_extension","version":"1.0.36"}`,
		`agent saas:chrome-enterprise platform:chrome-enterprise:100000000000000000002/fcoeoabgfenejglbffodgkkbkcdhcgfn lee@corp.test {"agent_id":"fcoeoabgfenejglbffodgkkbkcdhcgfn","kind":"platform_record","person_roles":["owner"],"platform":"chrome-enterprise","status":"installed-normally","tools":["scripting","tabs"],"versions":["1.0.36"]}`,
		`device device:build-07 2 keys {"device":"build-07","os":"linux","os_version":"6.8.0"}`,
		`device device:sams-macbook-pro.local 2 keys {"device":"sams-macbook-pro.local","os":"darwin","os_version":"15.2.0"}`,
		`device device:win-0077 2 keys {"device":"win-0077","os":"windows","os_version":"10.0.26100","owner":"dana@corp.test"}`,
	})
	if got, want := gaps(out), "chrome-extensions-unreported=not_visible chrome-serials=not_visible"; got != want {
		t.Errorf("gaps %s, want %s", got, want)
	}
	// Two lists, three machines, three profiles and six extensions, two of them
	// known to nobody.
	if out.Read != 14 || out.Unattributed != 0 {
		t.Errorf("read %d, unattributed %d", out.Read, out.Unattributed)
	}
	asked := f.Asked()
	if len(asked) != 2 || asked[0].Get("pageSize") != "50" || asked[1].Get("pageSize") != "200" || asked[1].Get("orderBy") != "profile_id" {
		t.Errorf("asked %v", asked)
	}
}

// Whatever the server sends, nothing of what the source must not keep is in the
// output or the log, nor is the name or the id of an extension nobody knows.
func TestSync_NeverKept(t *testing.T) {
	in, _, log := setup(t, func(f *chrometest.Fake) { f.EveryField = true })
	out := sync(t, in)
	raw, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	for _, never := range []string{chrometest.Private, chrometest.UnknownID, "PF3KX0AB", "FIXTURESN0001", "/wiki"} {
		if strings.Contains(string(raw), never) || strings.Contains(log.String(), never) {
			t.Errorf("%q is in the output or the log", never)
		}
	}
	for _, person := range []string{chrometest.Dana, chrometest.Lee, chrometest.Sam} {
		if strings.Contains(log.String(), person) {
			t.Errorf("%q is in the log", person)
		}
	}
}

func TestSync_ProfileInBothLists(t *testing.T) {
	const id = "b1f0a0e2-0001-4c11-9a01-000000000001"
	at := connectortest.Now
	claude := chrometest.ProfileExtension(chrometest.ClaudeID, "1.0.36", "ADMIN", false, "tabs")
	personal := chrometest.ProfileExtension(personalID, "3.0", "NORMAL", false)
	agents := func(profiles ...map[string]any) (found []string) {
		in, _, _ := setup(t, func(f *chrometest.Fake) { f.Records[chrometest.Profiles] = profiles })
		for _, o := range sync(t, in).Observations {
			if o.Kind == schema.KindAgent && o.Person == chrometest.Dana {
				found = append(found, fmt.Sprintf("%s %s %s", o.Source, o.Fingerprint, o.Evidence["kind"]))
			}
		}
		slices.Sort(found)
		return found
	}
	onMachine := []string{
		"device:win-0077 process:claude-chrome browser_extension", "device:win-0077 process:claude-chrome platform_record",
	}
	withPersonal := append(slices.Clone(onMachine),
		"device:win-0077 process:demo-browser-agent browser_extension", "device:win-0077 process:demo-browser-agent platform_record")
	dana := func(profileID, machineID, machine string, extensions ...map[string]any) map[string]any {
		return chrometest.On(chrometest.Profile(profileID, chrometest.Dana, chrometest.DanaID, at, extensions...), machineID, machine)
	}
	for _, tc := range []struct {
		name     string
		profiles []map[string]any
		want     []string
	}{
		{"joined by the machine's id", []map[string]any{dana("p1", id, "other", claude)}, onMachine},
		{"joined by its name and the person", []map[string]any{dana("p1", "no-such-id", "win-0077", claude)}, onMachine},
		{"adds what the browser list did not give", []map[string]any{dana("p1", id, "WIN-0077", claude, personal)}, withPersonal},
		{"two profiles there say the same", []map[string]any{dana("p1", id, "WIN-0077", personal), dana("p2", id, "WIN-0077", personal)}, withPersonal},
		{"on a machine that is not enrolled", []map[string]any{dana("p1", "no-such-id", "WIN-0099", claude)},
			append(slices.Clone(onMachine), "saas:chrome-enterprise platform:chrome-enterprise:"+chrometest.DanaID+"/"+chrometest.ClaudeID+" platform_record")},
	} {
		t.Run(tc.name, func(t *testing.T) { wantLines(t, agents(tc.profiles...), tc.want) })
	}
}

func TestSync_ProfileWithoutMachine(t *testing.T) {
	at := connectortest.Now
	claude := chrometest.ProfileExtension(chrometest.ClaudeID, "1.0.36", "NORMAL", false)
	phone := chrometest.Profile("p5", "ana@corp.test", "105", at)
	phone["osPlatformType"] = "iOS"
	in, _, _ := setup(t, func(f *chrometest.Fake) {
		f.Records[chrometest.Browsers] = nil
		f.Records[chrometest.Profiles] = []map[string]any{
			chrometest.Profile("p1", chrometest.Lee, chrometest.LeeID, at, claude),
			chrometest.Profile("p2", chrometest.Lee, chrometest.LeeID, at, claude),
			chrometest.Profile("p3", "kim@corp.test", "", at, claude),
			chrometest.Profile("p4", "", "104", at, claude),
			phone,
			chrometest.Profile("p6", "ana@corp.test", "105", at, chrometest.ProfileExtension(serverID, "1", "NORMAL", false)),
		}
	})
	out := sync(t, in)
	var ids []string
	for _, o := range out.Observations {
		ids = append(ids, o.Fingerprint+" "+o.Person)
	}
	wantLines(t, ids, []string{
		"platform:chrome-enterprise:" + chrometest.LeeID + "/" + chrometest.ClaudeID + " lee@corp.test",
		"platform:chrome-enterprise:p3/" + chrometest.ClaudeID + " kim@corp.test",
	})
	// The profile with no address, which is a gap too, and the tool server.
	if out.Unattributed != 2 || gaps(out) != "chrome-unnamed=partial" {
		t.Errorf("unattributed %d, gaps %s", out.Unattributed, gaps(out))
	}
}

// Google's own sample answer lists machines without their browsers. That is
// never a company with no extensions.
func TestSync_NothingReported(t *testing.T) {
	in, _, log := setup(t, func(f *chrometest.Fake) {
		for _, m := range f.Records[chrometest.Browsers] {
			delete(m, "browsers")
		}
		f.Records[chrometest.Profiles] = nil
	})
	out := sync(t, in)
	if got, want := gaps(out), "chrome-extensions-not-listed=partial chrome-extensions-unreported=not_visible chrome-serials=not_visible"; got != want || len(out.Observations) != 3 {
		t.Errorf("gaps %s, want %s; %d observations", got, want, len(out.Observations))
	}
	if !strings.Contains(log.String(), "3 Chrome profiles or machines list no extensions") || !strings.Contains(log.String(), "2 machines have extensions that Google counts") {
		t.Errorf("log %s", log)
	}
}

// A machine that reports no browser is covered for a managed profile on it that
// reports itself, and for no other profile there. The order of the profiles
// changes nothing.
func TestSync_Unreported(t *testing.T) {
	const id = "b1f0a0e2-0001-4c11-9a01-000000000001"
	at := connectortest.Now
	claude := chrometest.ProfileExtension(chrometest.ClaudeID, "1.0.36", "ADMIN", false)
	dana := func(extensions ...map[string]any) map[string]any {
		return chrometest.On(chrometest.Profile("p1", chrometest.Dana, chrometest.DanaID, at, extensions...), id, "WIN-0077")
	}
	listed := chrometest.Extension(chrometest.ClaudeID, "1.0.36", "ADMIN", "NONE", false)
	for _, tc := range []struct {
		name     string
		browsers []map[string]any
		profiles []map[string]any
		missing  bool
	}{
		{"the browser list has them", []map[string]any{chrometest.BrowserProfile(chrometest.Dana, at, listed)}, []map[string]any{dana()}, false},
		{"the profile list has them", []map[string]any{chrometest.BrowserProfile(chrometest.Dana, at)}, []map[string]any{dana(claude)}, false},
		{"neither has them", []map[string]any{chrometest.BrowserProfile(chrometest.Dana, at)}, []map[string]any{dana()}, true},
		{"another profile there reports none", []map[string]any{chrometest.BrowserProfile(chrometest.Dana, at), chrometest.BrowserProfile("", at)}, []map[string]any{dana(claude)}, true},
		{"the machine lists no profile", nil, []map[string]any{dana(claude)}, true},
		{"one of two that only the profile list has", []map[string]any{chrometest.BrowserProfile(chrometest.Lee, at, listed)}, []map[string]any{dana(), dana(claude)}, true},
		{"one of two that the browser list has as one", []map[string]any{chrometest.BrowserProfile(chrometest.Dana, at)}, []map[string]any{dana(), dana(claude)}, true},
	} {
		for range 2 {
			in, _, _ := setup(t, func(f *chrometest.Fake) {
				m := chrometest.Machine(id, "WIN-0077", "Windows", "10.0.26100", at, tc.browsers...)
				m["serialNumber"] = "PF3KX0AB"
				f.Records = map[string][]map[string]any{chrometest.Browsers: {m}, chrometest.Profiles: tc.profiles}
			})
			if got := strings.Contains(gaps(sync(t, in)), chromeenterprise.GapUnreported); got != tc.missing {
				t.Errorf("%s: gap %v, want %v", tc.name, got, tc.missing)
			}
			slices.Reverse(tc.profiles)
		}
	}
}

func TestSync_ListsNotRead(t *testing.T) {
	missing := func(name string) string { return name + "=missing_permission" }
	for _, tc := range []struct {
		name   string
		change func(*chrometest.Fake)
		gaps   []string
		agents int
		says   string
	}{
		{"one scope delegated: browsers", func(f *chrometest.Fake) { f.Delegated = chrometest.Scopes[:1] }, []string{missing("chrome-profiles")}, 4, "delegation of chrome.management.profiles.readonly"},
		{"one scope delegated: profiles", func(f *chrometest.Fake) { f.Delegated = chrometest.Scopes[1:] }, []string{missing("chrome-browsers")}, 2, "delegation of chrome.management.browsers.readonly"},
		{"the API is off", func(f *chrometest.Fake) { f.Disabled = true }, []string{missing("chrome-browsers"), missing("chrome-profiles")}, 0, "The Chrome Management API is not enabled"},
		{"my_customer is not taken", func(f *chrometest.Fake) { f.NoAlias = map[string]bool{chrometest.Profiles: true} }, []string{"chrome-profiles=provider_error"}, 4, "set customer to the account's customer ID"},
		{"a later page fails", func(f *chrometest.Fake) { f.PageSize, f.FailFrom = 1, map[string]int{chrometest.Browsers: 2} }, []string{"chrome-browsers=provider_error"}, 3, "could not be read this pass"},
		{"the same page again", func(f *chrometest.Fake) { f.Repeat = map[string]bool{chrometest.Profiles: true} }, []string{"chrome-profiles=partial"}, 5, "the same page"},
	} {
		in, _, log := setup(t, tc.change)
		out := sync(t, in)
		agents := map[string]bool{}
		for i, o := range out.Observations {
			if o.Kind == schema.KindAgent {
				agents[lines(t, &connector.Output{Observations: out.Observations[i : i+1]})[0]] = true
			}
		}
		for _, want := range tc.gaps {
			if !strings.Contains(gaps(out), want) {
				t.Errorf("%s: gaps %s, want %s", tc.name, gaps(out), want)
			}
		}
		if len(agents) != tc.agents || !strings.Contains(log.String(), tc.says) {
			t.Errorf("%s: %d agent observations, want %d; log %s", tc.name, len(agents), tc.agents, log)
		}
	}
}

func TestSync_RefusedKey(t *testing.T) {
	_, other := googleauthtest.ServiceAccountKey(t)
	in, _, _ := setup(t, func(f *chrometest.Fake) { f.PublicKey = other })
	_, err := chromeenterprise.New().Sync(context.Background(), in)
	if err == nil || connector.ProblemOf(err).Code != connector.CodeCredentialRefused {
		t.Errorf("err %v, want %s", err, connector.CodeCredentialRefused)
	}
}

func TestSync_Machines(t *testing.T) {
	at := connectortest.Now
	machine := func(id, name, platform string, more map[string]any) map[string]any {
		m := chrometest.Machine(id, name, platform, "1.0", at)
		for k, v := range more {
			m[k] = v
		}
		return m
	}
	in, _, _ := setup(t, func(f *chrometest.Fake) {
		f.Records = map[string][]map[string]any{chrometest.Browsers: {
			machine("m-1", "WIN-1", "WINDOWS", map[string]any{"serialNumber": "PF3KX0AB", "annotatedUser": "Dana, second floor"}),
			// The same machine, enrolled again.
			machine("m-2", "WIN-1", "WINDOWS", map[string]any{"serialNumber": "pf3kx0ab "}),
			machine("m-3", "WIN-3", "WINDOWS", map[string]any{"serialNumber": "To be filled by O.E.M."}),
			machine("m-4", "MAC-4", "MAC", map[string]any{"virtualDeviceId": "C02ABC123XYZ"}),
			machine("m-5", "MAC-5", "MAC", map[string]any{"virtualDeviceId": "5e0b1c4a-59d5-4a55-8bb7-6f0c2f1d9a10"}),
			machine("m-6", "WIN-6", "WINDOWS", map[string]any{"virtualDeviceId": "C02ABC123XYZ", "deviceIdentifiersHistory": map[string]any{"deviceIdCollision": true}}),
			machine("m-7", "", "LINUX", nil),
		}}
	})
	out := sync(t, in)
	forms := map[string][]string{}
	for _, o := range out.Observations {
		var keys []string
		for _, k := range o.Keys {
			form, _ := schema.ParseKey(k)
			keys = append(keys, form)
		}
		forms[o.Source] = keys
		if _, ok := o.Attributes["owner"]; ok {
			t.Errorf("%s: a note that is no address became an owner", o.Source)
		}
	}
	bySerial, byID := []string{"device-name", "device-serial"}, []string{"device-mdm", "device-name"}
	want := map[string][]string{"device:win-1": bySerial, "device:win-3": byID, "device:mac-4": bySerial, "device:mac-5": byID, "device:win-6": byID}
	if fmt.Sprint(forms) != fmt.Sprint(want) {
		t.Errorf("keys %v, want %v", forms, want)
	}
	if out.Unattributed != 1 || !strings.Contains(gaps(out), "chrome-shared-machines=partial chrome-unnamed=partial") {
		t.Errorf("unattributed %d, gaps %s", out.Unattributed, gaps(out))
	}
}

// Every Chrome extension id in the built-in signatures is one the report takes.
func TestKnownExtensionsFit(t *testing.T) {
	b, err := signatures.Embedded()
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, p := range b.Products {
		for _, id := range p.Browser {
			if len(id) != 32 || strings.ContainsAny(id, "@{") {
				continue // a Firefox id
			}
			n++
			_, fits := schema.ParseFingerprint("platform:chrome-enterprise:" + chrometest.LeeID + "/" + id)
			if !fits || !schema.KeepEvidenceValue("browser_extension", "extension", id) || !schema.KeepEvidenceValue("platform_record", "agent_id", id) {
				t.Errorf("%s: the report does not take its extension id", p.ID)
			}
		}
	}
	if n == 0 {
		t.Error("the signatures hold no Chrome extension")
	}
}

func TestInfo(t *testing.T) {
	info := chromeenterprise.New().Info()
	if err := connector.CheckInfo(info); err != nil {
		t.Fatal(err)
	}
	if info.Tested != (connector.Tested{}) || slices.Contains(info.Roles, connector.RoleAccess) {
		t.Errorf("tested %v, roles %v", info.Tested, info.Roles)
	}
}

func TestDetect(t *testing.T) {
	file, public := googleauthtest.ServiceAccountKey(t)
	path := filepath.Join(t.TempDir(), "sa.json")
	env := connectortest.FakeEnv{GOOS: "linux", Vars: map[string]string{"GOOGLE_APPLICATION_CREDENTIALS": path}, Files: map[string][]byte{path: []byte(file)}}.Env()
	env.Client = goldentest.RoutedClient(t, chrometest.Demo(public, connectortest.Now).Handler())
	av, err := chromeenterprise.New().Detect(context.Background(), env)
	if err != nil || !av.Detected || !av.Validated || av.From != "GOOGLE_APPLICATION_CREDENTIALS" {
		t.Errorf("detected %v, validated %v, from %q, err %v", av.Detected, av.Validated, av.From, err)
	}
}
