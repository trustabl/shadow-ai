package fleet

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connector/connectortest"
	"github.com/trustabl/shadow-ai/schema"
)

const queryPrefix = "disable_issues=true&order_direction=asc&order_key=id&page="
const querySuffix = "&per_page=25&populate_software=without_vulnerability_details"

func pageLine(page string) string {
	return "GET /api/v1/fleet/hosts?" + queryPrefix + page + querySuffix
}

func load(t *testing.T, name string) connectortest.Recording {
	t.Helper()
	rec, err := connectortest.LoadRecording(os.DirFS("testdata"), name)
	if err != nil {
		t.Fatalf("LoadRecording(%s): %v", name, err)
	}
	return rec
}

// onlyReads fails the test when the server saw anything but a read of the
// host list.
func onlyReads(t *testing.T, srv *connectortest.Server) {
	t.Helper()
	for _, line := range srv.Requests() {
		if !strings.HasPrefix(line, "GET /api/v1/fleet/hosts") && !strings.HasPrefix(line, "GET /fleet/api/v1/fleet/hosts") {
			t.Errorf("unexpected request %q", line)
		}
	}
}

func syncOnce(t *testing.T, rec connectortest.Recording, settings map[string]string) (*connector.Output, *connectortest.Server, error) {
	t.Helper()
	srv := connectortest.NewServer(t, rec)
	if settings == nil {
		settings = map[string]string{"url": srv.URL}
	}
	in := connectortest.Input(settings, map[string]string{"token": rec.Token})
	out, err := New().Sync(context.Background(), in)
	onlyReads(t, srv)
	return out, srv, err
}

func gapOf(out *connector.Output, name string) (string, bool) {
	for _, g := range out.Gaps {
		if g.Name == name {
			return g.Reason, true
		}
	}
	return "", false
}

func runOne(t *testing.T, srv *connectortest.Server, cred map[string]string) connector.Result {
	t.Helper()
	runner := connector.Runner{Client: connectortest.Options(), Now: func() time.Time { return connectortest.Now }}
	results, err := runner.Run(context.Background(), []connector.Job{{
		Connector:  New(),
		Settings:   map[string]string{"url": srv.URL},
		Credential: cred,
	}})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(results) != 1 {
		t.Fatalf("results = %d", len(results))
	}
	return results[0]
}

func TestRegistry(t *testing.T) {
	if _, err := connector.NewRegistry(New()); err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
}

func TestRun_ReplayedFleet(t *testing.T) {
	rec := load(t, "hosts.json")
	srv := connectortest.NewServer(t, rec)
	res := runOne(t, srv, map[string]string{"token": rec.Token})
	onlyReads(t, srv)
	if res.Status != connector.StatusUsed {
		t.Fatalf("status = %q, problem %+v", res.Status, res.Problem)
	}
	out := res.Output
	if out.Read != 19 {
		t.Errorf("Read = %d, want 19", out.Read)
	}
	if want := []connector.App{{Product: "claude-desktop", Device: "mac-0142"}}; !slices.Equal(out.Apps, want) || out.Unattributed != 0 {
		t.Errorf("apps = %v, want %v, %d left out", out.Apps, want, out.Unattributed)
	}
	if len(out.Gaps) != 0 {
		t.Errorf("pass gaps = %v, want none", out.Gaps)
	}
	var names []string
	for _, g := range res.Gaps {
		names = append(names, g.Name)
	}
	slices.Sort(names)
	if !slices.Equal(names, []string{"agent-parts", "mcp-configs", "processes"}) {
		t.Errorf("gaps = %v", names)
	}
	connectortest.Check(t, New().Info(), out)

	devices := map[string]schema.Observation{}
	agents := map[string][]string{}
	for _, o := range out.Observations {
		switch o.Kind {
		case schema.KindDevice:
			devices[deviceOf(o)] = o
		case schema.KindAgent:
			agents[o.Fingerprint] = append(agents[o.Fingerprint], o.Source)
		}
	}
	for _, d := range []string{"mac-0142", "win-0077", "srv-0012"} {
		if _, ok := devices[d]; !ok {
			t.Errorf("no device %s", d)
		}
	}
	if win, ok := devices["win-0077"]; ok {
		want := []string{"device-mdm:fleet:102", "device-name:win-0077"}
		got := slices.Clone(win.Keys)
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("win keys = %v, want %v", got, want)
		}
	}
	if !slices.Contains(agents["process:aider"], "device:win-0077") {
		t.Errorf("aider sources = %v", agents["process:aider"])
	}
	cursor := agents["process:cursor"]
	if !slices.Contains(cursor, "device:win-0077") || !slices.Contains(cursor, "device:srv-0012") {
		t.Errorf("cursor sources = %v", cursor)
	}
	// Fleet stores a Linux host's Python packages as python3-<name>.
	if !slices.Contains(agents["process:open-interpreter"], "device:srv-0012") {
		t.Errorf("open-interpreter sources = %v", agents["process:open-interpreter"])
	}
	if !slices.Contains(agents["process:github-mcp-server"], "device:srv-0012") {
		t.Errorf("github-mcp-server sources = %v", agents["process:github-mcp-server"])
	}

	eps := res.Interactions.Endpoints()
	if len(eps) != 1 || eps[0].Method != "GET" || eps[0].Template != "/api/v1/fleet/hosts" || eps[0].Requests != 2 {
		t.Errorf("endpoints = %+v", eps)
	}
}

// The agents on a host with no usable name are left out. The source says so, and how many
// they are.
func TestRun_HostWithNoName(t *testing.T) {
	rec := inline(hostsPath, 200, `{"hosts": [{"id": 7, "hostname": "", "computer_name": " ", "platform": "darwin", "software": [{"name": "Cursor.app", "source": "apps"}, {"name": "Codex.app", "source": "apps"}]}]}`)
	rec.Exchanges = append(rec.Exchanges, inline(hostsPath, 200, `{"hosts": []}`).Exchanges...)
	for i := range rec.Exchanges {
		_, rec.Exchanges[i].Query, _ = strings.Cut(pageLine(strconv.Itoa(i)), "?")
	}
	res := runOne(t, connectortest.NewServer(t, rec), map[string]string{"token": rec.Token})
	if res.Status != connector.StatusUsed || !slices.Contains(res.Output.Gaps, connector.Gap{Name: connector.GapRecordsLeftOut, Reason: connector.CodePartial}) {
		t.Errorf("status %q, problem %+v, gaps %v", res.Status, res.Problem, res.Output)
	}
	if want := []connector.Count{{What: "records of agents that name no usable person or machine", N: 2}}; !slices.Equal(res.Output.Counts, want) {
		t.Errorf("counts %v, want %v", res.Output.Counts, want)
	}
	connectortest.Check(t, New().Info(), res.Output)
}

func TestSync_Requests(t *testing.T) {
	_, srv, err := syncOnce(t, load(t, "hosts.json"), nil)
	if err != nil {
		t.Fatalf("Sync: %v", err)
	}
	want := []string{pageLine("0"), pageLine("1")}
	if got := srv.Requests(); !slices.Equal(got, want) {
		t.Errorf("requests = %v, want %v", got, want)
	}
}

func TestSync_RefusedToken(t *testing.T) {
	rec := load(t, "hosts.json")
	srv := connectortest.NewServer(t, rec)
	in := connectortest.Input(map[string]string{"url": srv.URL}, map[string]string{"token": "wrong-token-value"})
	_, err := New().Sync(context.Background(), in)
	if err == nil {
		t.Fatal("want an error")
	}
	if p := connector.ProblemOf(err); p == nil || p.Code != connector.CodeCredentialRefused {
		t.Errorf("problem = %+v", p)
	}
	if strings.Contains(err.Error(), "wrong-token-value") || strings.Contains(err.Error(), srv.URL) {
		t.Errorf("error repeats a secret or the address: %v", err)
	}
	onlyReads(t, srv)
}

func inline(path string, status int, body string) connectortest.Recording {
	return connectortest.Recording{
		Token: "fleet-test-token",
		Exchanges: []connectortest.Exchange{{
			Method: "GET", Path: path, Status: status, Body: json.RawMessage(body),
		}},
	}
}

func TestSync_Forbidden(t *testing.T) {
	rec := inline(hostsPath, 403, `{"message":"forbidden","errors":[{"name":"base","reason":"forbidden"}]}`)
	_, _, err := syncOnce(t, rec, nil)
	if p := connector.ProblemOf(err); p == nil || p.Code != connector.CodeMissingPermission {
		t.Errorf("err = %v, problem = %+v", err, p)
	}
}

func TestSync_NotAHostList(t *testing.T) {
	_, _, err := syncOnce(t, inline(hostsPath, 200, `{}`), nil)
	if p := connector.ProblemOf(err); p == nil || p.Code != connector.CodeProviderError {
		t.Errorf("err = %v, problem = %+v", err, p)
	}
}

func TestSync_EmptyFleet(t *testing.T) {
	rec := inline(hostsPath, 200, `{"hosts": []}`)
	out, _, err := syncOnce(t, rec, nil)
	if err != nil {
		t.Fatalf("Sync: %v", err)
	}
	if out.Read != 1 || len(out.Observations) != 0 || len(out.Gaps) != 0 {
		t.Errorf("out = read %d, obs %d, gaps %v", out.Read, len(out.Observations), out.Gaps)
	}
	srv := connectortest.NewServer(t, rec)
	res := runOne(t, srv, map[string]string{"token": rec.Token})
	if res.Status != connector.StatusUsed {
		t.Errorf("status = %q", res.Status)
	}
}

func TestRun_LaterPageFails(t *testing.T) {
	rec := load(t, "hosts-page-error.json")
	srv := connectortest.NewServer(t, rec)
	res := runOne(t, srv, map[string]string{"token": rec.Token})
	onlyReads(t, srv)
	if res.Status != connector.StatusPartial {
		t.Fatalf("status = %q, problem %+v", res.Status, res.Problem)
	}
	if r, ok := gapOf(res.Output, "hosts"); !ok || r != connector.CodeProviderError {
		t.Errorf("hosts gap = %q, %v", r, ok)
	}
	var found bool
	for _, o := range res.Output.Observations {
		if o.Kind == schema.KindDevice && deviceOf(o) == "mac-0300" {
			found = true
		}
	}
	if !found {
		t.Error("the page 0 host was lost")
	}
}

func TestRun_HostWithoutSoftware(t *testing.T) {
	rec := load(t, "hosts-no-software.json")
	srv := connectortest.NewServer(t, rec)
	res := runOne(t, srv, map[string]string{"token": rec.Token})
	onlyReads(t, srv)
	if res.Status != connector.StatusPartial {
		t.Fatalf("status = %q, problem %+v", res.Status, res.Problem)
	}
	if r, ok := gapOf(res.Output, "host-software"); !ok || r != connector.CodeNotVisible {
		t.Errorf("host-software gap = %q, %v", r, ok)
	}
}

func TestSync_ServerIgnoresPage(t *testing.T) {
	out, srv, err := syncOnce(t, load(t, "hosts-repeat.json"), nil)
	if err != nil {
		t.Fatalf("Sync: %v", err)
	}
	if r, ok := gapOf(out, "hosts"); !ok || r != connector.CodePartial {
		t.Errorf("hosts gap = %q, %v", r, ok)
	}
	if n := len(srv.Requests()); n != 2 {
		t.Errorf("requests = %d, want 2", n)
	}
	devices := 0
	for _, o := range out.Observations {
		if o.Kind == schema.KindDevice {
			devices++
		}
	}
	if devices != 1 {
		t.Errorf("devices = %d, want 1: a repeated page must not be mapped again", devices)
	}
}

func TestSync_HostsWithoutIDsStop(t *testing.T) {
	rec := connectortest.Recording{Token: "fleet-test-token", Exchanges: []connectortest.Exchange{{
		Method: "GET",
		Path:   hostsPath,
		Status: 200,
		Body:   json.RawMessage(`{"hosts": [{"hostname": "mac-0142", "platform": "darwin", "software": [{"name": "codex", "version": "0.40.0", "source": "homebrew_packages"}]}]}`),
	}}}
	out, srv, err := syncOnce(t, rec, nil)
	if err != nil {
		t.Fatalf("Sync: %v", err)
	}
	if n := len(srv.Requests()); n != 1 {
		t.Errorf("requests = %d, want 1", n)
	}
	if r, ok := gapOf(out, "hosts"); !ok || r != connector.CodePartial {
		t.Errorf("hosts gap = %q, %v", r, ok)
	}
	if len(out.Observations) != 0 || out.Read != 0 {
		t.Errorf("observations = %d, Read = %d, want none", len(out.Observations), out.Read)
	}
}

func TestSync_ShortPagesKeepPaging(t *testing.T) {
	out, srv, err := syncOnce(t, load(t, "hosts-short-pages.json"), nil)
	if err != nil {
		t.Fatalf("Sync: %v", err)
	}
	devices := 0
	for _, o := range out.Observations {
		if o.Kind == schema.KindDevice {
			devices++
		}
	}
	if devices != 3 {
		t.Errorf("devices = %d, want 3", devices)
	}
	if out.Read != 10 {
		t.Errorf("Read = %d, want 10", out.Read)
	}
	if n := len(srv.Requests()); n != 3 {
		t.Errorf("requests = %d, want 3", n)
	}
	if len(out.Gaps) != 0 {
		t.Errorf("gaps = %v", out.Gaps)
	}
}

func TestSync_BudgetSpent(t *testing.T) {
	rec := load(t, "hosts.json")
	srv := connectortest.NewServer(t, rec)
	opts := connectortest.Options()
	opts.Budgets = []connector.Budget{{API: "fleet", Requests: 1}}
	in := connectortest.Input(map[string]string{"url": srv.URL}, map[string]string{"token": rec.Token})
	in.Client = connector.NewClient(opts)
	out, err := New().Sync(context.Background(), in)
	if err != nil {
		t.Fatalf("Sync: %v", err)
	}
	if r, ok := gapOf(out, "hosts"); !ok || r != connector.CodeBudgetSpent {
		t.Errorf("hosts gap = %q, %v", r, ok)
	}
	if len(out.Observations) == 0 {
		t.Error("page 0 hosts were lost")
	}
	onlyReads(t, srv)
}

func TestSync_URLPrefix(t *testing.T) {
	rec := inline("/fleet"+hostsPath, 200, `{"hosts": [{"id": 1, "hostname": "mac-0142", "platform": "darwin", "software": []}]}`)
	srv := connectortest.NewServer(t, rec)
	in := connectortest.Input(map[string]string{"url": srv.URL + "/fleet"}, map[string]string{"token": rec.Token})
	out, err := New().Sync(context.Background(), in)
	if err != nil {
		t.Fatalf("Sync: %v", err)
	}
	if len(out.Observations) != 1 {
		t.Errorf("observations = %d, want 1", len(out.Observations))
	}
	onlyReads(t, srv)
}

func TestSync_PlainHTTPRefused(t *testing.T) {
	rec := load(t, "hosts.json")
	srv := connectortest.NewServer(t, rec)
	in := connectortest.Input(map[string]string{"url": srv.URL}, map[string]string{"token": rec.Token})
	in.Client = connector.NewClient(connector.ClientOptions{})
	_, err := New().Sync(context.Background(), in)
	if p := connector.ProblemOf(err); p == nil || p.Code != connector.CodeUnreachable {
		t.Errorf("err = %v, problem = %+v", err, p)
	}
	if err != nil && strings.Contains(err.Error(), srv.URL) {
		t.Errorf("error repeats the address: %v", err)
	}
	if n := len(srv.Requests()); n != 0 {
		t.Errorf("requests = %d, want 0", n)
	}
}

func TestRun_NoCredential(t *testing.T) {
	srv := connectortest.NewServer(t, load(t, "hosts.json"))
	res := runOne(t, srv, nil)
	if res.Status != connector.StatusNotConnected {
		t.Errorf("status = %q", res.Status)
	}
}

func TestHostsURL(t *testing.T) {
	srv := connectortest.NewServer(t, load(t, "hosts.json"))
	base, err := connectortest.Client().BaseURL(srv.URL + "/fleet")
	if err != nil {
		t.Fatal(err)
	}
	want := srv.URL + "/fleet/api/v1/fleet/hosts?" + queryPrefix + "3" + querySuffix
	if got := hostsURL(base, 3); got != want {
		t.Errorf("hostsURL = %q, want %q", got, want)
	}
}

func TestGapReason(t *testing.T) {
	if got := gapReason(errors.Join(errors.New("x"), connector.ErrBudgetSpent)); got != connector.CodeBudgetSpent {
		t.Errorf("budget = %q", got)
	}
	if got := gapReason(connector.Problemf(connector.CodeUnreachable, "x")); got != connector.CodeUnreachable {
		t.Errorf("unreachable = %q", got)
	}
	if got := gapReason(errors.New("plain")); got != connector.CodeProviderError {
		t.Errorf("plain = %q", got)
	}
}

func deviceOf(o schema.Observation) string {
	s, _ := o.Attributes["device"].(string)
	return s
}
