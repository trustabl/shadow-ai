package e2e

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/e2e/fakeorg"
	"github.com/trustabl/shadow-ai/report"
	"github.com/trustabl/shadow-ai/report/pushtest"
)

// samplesVariable names the folder TestHTMLSamples writes to.
const samplesVariable = "TRUSTABL_HTML_SAMPLES"

// plantedName is a script an agent's name could carry. The page must show it
// as text.
const plantedName = `</script><script>window.planted=1</script><img src=x onerror="window.planted=2">`

// TestHTMLSamples writes the HTML report of three runs to the folder the
// variable names: the whole fixture org, pushed to a stand-in Console
// (full.html); this machine and a repo, with no tool connected (local.html);
// and a run that read nothing (nothing.html). planted.html is the whole org's
// report with a script planted in an agent's name. The accessibility check
// in CI reads them. Without the variable the test is skipped.
func TestHTMLSamples(t *testing.T) {
	dir := os.Getenv(samplesVariable)
	if dir == "" {
		t.Skip(samplesVariable + " names no folder")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	b := embedded(t)
	now := bundleDay(t, b).AddDate(0, 0, 3)
	html := []string{"--format", "json,sarif,html"}
	keep := func(out outcome, name string) {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(filepath.Dir(out.written.Paths[0]), report.FileHTML))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	fake := fakeorg.Start(t, now)
	console := pushtest.New(t, pushtest.Options{
		Tokens: map[string]string{runCollector: collectorToken},
		Now:    func() time.Time { return now },
	})
	full := discover(t, org{
		now: now, bundle: b,
		jobs: fake.Jobs, endpoints: fake.Endpoints, hosts: fake.Hosts, client: fake.Client, vendors: fake.Vendors,
		machine:  machineAt(t, hostname),
		repos:    []string{copyRepo(t)},
		analyzer: useFakeAnalyzer(t),
		push:     console.URL, token: collectorToken,
		args: html,
	})
	keep(full, "full.html")

	keep(discover(t, org{
		now: now, bundle: b,
		machine:  machineAt(t, hostname),
		repos:    []string{copyRepo(t)},
		analyzer: useFakeAnalyzer(t),
		args:     html,
	}), "local.html")

	keep(discover(t, org{now: now, bundle: b, args: html}), "nothing.html")

	r := full.report
	// The agent table opens with the highest scores, a page at a time, so the
	// planted name goes on an agent of the first page.
	top := 0
	for i, a := range r.Agents {
		if a.Score != nil && (r.Agents[top].Score == nil || *a.Score > *r.Agents[top].Score) {
			top = i
		}
	}
	r.Agents[top].Name = plantedName
	page, err := report.HTML(r, report.Page{})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "planted.html"), page, 0o600); err != nil {
		t.Fatal(err)
	}
}
