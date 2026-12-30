package e2e

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"runtime/metrics"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/code"
	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/correlate"
	"github.com/trustabl/shadow-ai/report"
	"github.com/trustabl/shadow-ai/report/pushtest"
	"github.com/trustabl/shadow-ai/run"
	"github.com/trustabl/shadow-ai/schema"
	"github.com/trustabl/shadow-ai/signatures"
	"github.com/trustabl/shadow-ai/state"
)

// sizeVariable names the number of agents TestRunSize makes. It is unset in
// a normal test run, so the measurement is skipped.
const sizeVariable = "DISCOVER_RUN_SIZE"

// agentsPerUnit is how many agents one unit of the synthetic org holds.
const agentsPerUnit = 4

// TestRunSize measures one large synthetic run: steps 4 to 6 of a run
// (correlation, the score and the report) and the writing of the JSON, SARIF
// and HTML reports, then a push of the result to a stand-in Console and the
// HTML report written again to say how the push went. It prints one line of
// numbers. Run it once per size, each in its own process, as
// docs/run-size.md says: the peak memory the system reports is the peak of
// the whole process.
func TestRunSize(t *testing.T) {
	n, err := strconv.Atoi(os.Getenv(sizeVariable))
	if err != nil || n < agentsPerUnit {
		t.Skipf("set %s to the number of agents to measure", sizeVariable)
	}
	b := embedded(t)
	at := bundleDay(t, b).AddDate(0, 0, 3)
	g := syntheticOrg(b, at, n/agentsPerUnit)

	runtime.GC()
	mem := watchMemory()
	start := time.Now()
	last := start
	laps := map[string]time.Duration{}
	lap := func(step string) {
		now := time.Now()
		laps[step] = now.Sub(last)
		last = now
	}
	built, err := run.Build(g, lap)
	if err != nil {
		t.Fatal(err)
	}
	final := built.Report
	dir := filepath.Join(t.TempDir(), report.DefaultDir)
	// One write of every format, as the command does: it builds every file
	// before it writes any, so the files are in memory together.
	written, err := report.Write(final, report.Options{Dir: dir, Formats: report.DefaultFormats(), Schema: 2, Now: at})
	if err != nil {
		t.Fatal(err)
	}
	lap("write")
	total := time.Since(start)
	heap, held := mem.stop()
	system := peakSystemMemory()

	if len(final.Agents) != len(g.Observations)/6*agentsPerUnit {
		t.Fatalf("%d agents from %d observations: the synthetic org merged", len(final.Agents), len(g.Observations))
	}
	sizes := map[string]int64{}
	for _, p := range written.Paths {
		info, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		sizes[filepath.Ext(p)] = info.Size()
	}
	// GitHub code scanning takes a SARIF file of at most 10 MB gzipped, with
	// at most 25,000 results in a run.
	sarif := readWritten(t, written, ".sarif")
	var zipped bytes.Buffer
	zw := gzip.NewWriter(&zipped)
	if _, err := zw.Write(sarif); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	var log struct {
		Runs []struct {
			Results []json.RawMessage `json:"results"`
		} `json:"runs"`
	}
	if err := json.Unmarshal(sarif, &log); err != nil || len(log.Runs) != 1 {
		t.Fatalf("SARIF: %v", err)
	}

	// The push goes after the memory is read: the stand-in Console keeps
	// every row in this process.
	console := pushtest.New(t, pushtest.Options{
		Tokens: map[string]string{runCollector: collectorToken},
		Now:    func() time.Time { return at },
	})
	pushStart := time.Now()
	pushed, err := report.Push(t.Context(), final, report.PushOptions{
		URL: console.URL + pushtest.Path, Token: collectorToken, Now: at, Sleep: noSleep,
	})
	if err != nil {
		t.Fatalf("push: %v", err)
	}
	pushTime := time.Since(pushStart)
	if len(pushed.Refused) > 0 {
		t.Fatalf("the Console refused %d observations", len(pushed.Refused))
	}
	// After a push the command writes the HTML report again, alone, so the
	// page says how the push went. That write is the HTML report's own time.
	page := report.Page{Push: &report.PagePush{To: console.URL, Outcome: report.PushSent}}
	htmlStart := time.Now()
	if _, err := report.Write(final, report.Options{Dir: dir, Formats: []report.Format{report.FormatHTML}, Now: at, Page: page}); err != nil {
		t.Fatalf("HTML again: %v", err)
	}
	htmlTime := time.Since(htmlStart)

	fmt.Printf("run-size agents=%d observations=%d total=%s correlate=%s score=%s finish=%s write=%s "+
		"json_bytes=%d sarif_bytes=%d sarif_gzip_bytes=%d sarif_results=%d html_bytes=%d heap_peak=%d go_held_peak=%d system_peak=%d "+
		"push=%s push_parts=%d push_accepted=%d html_again=%s os=%s arch=%s cpus=%d go=%s\n",
		len(final.Agents), len(final.Observations), total.Round(time.Millisecond),
		laps["correlate"].Round(time.Millisecond), laps["score"].Round(time.Millisecond),
		laps["finish"].Round(time.Millisecond), laps["write"].Round(time.Millisecond),
		sizes[".json"], sizes[".sarif"], zipped.Len(), len(log.Runs[0].Results), sizes[".html"], heap, held, system,
		pushTime.Round(time.Millisecond), pushed.Parts, pushed.Accepted, htmlTime.Round(time.Millisecond),
		runtime.GOOS, runtime.GOARCH, runtime.NumCPU(), runtime.Version())
}

// syntheticOrg is an org of units, each a person with four agents: a
// personal agent they signed in to (Entra), a builder agent (Copilot
// Studio), a coding agent on their machine (Fleet) and an agent in code (the
// code scan), plus the person and the machine themselves. Each observation has
// the shape the connector that names it gives, and every agent has keys of its
// own, so nothing merges. One agent in code in five has a high finding.
func syntheticOrg(b *signatures.Bundle, at time.Time, units int) run.Gathered {
	const (
		claudeClient = "0c1a0de0-0000-4000-8000-000000000001"
		environment  = "5e000000-0000-4000-8000-000000000001"
	)
	stamp := at.Format(time.RFC3339)
	cat := catalog()
	g := run.Gathered{
		At: at, RunID: runID(at), Collector: runCollector, ToolVersion: "0.0.0-dev",
		Bundle: b, State: state.New(), Catalog: cat,
		Observations: make([]schema.Observation, 0, 6*units),
		From:         make([]run.Source, 0, 6*units),
		InCode:       map[string]code.Agent{},
	}
	counts := map[string]int{}
	looks := func(id string) bool { return hasRole(infoOf(cat, id).Roles, connector.RoleIdentity) }
	add := func(id string, o schema.Observation, claim correlate.Claim, looked bool) {
		o.SchemaVersion, o.Collector, o.ObservedAt, o.Connector = schema.Version2, runCollector, stamp, id
		g.Observations = append(g.Observations, o)
		g.From = append(g.From, run.Source{ID: id, Claim: claim, Looked: looked})
		counts[id]++
	}
	guid := func(kind, i int) string { return fmt.Sprintf("%08x-0000-4000-8000-%012x", kind, i) }

	for i := range units {
		person := fmt.Sprintf("user%d@corp.test", i)
		host := fmt.Sprintf("host-%d", i)
		device := []string{
			fmt.Sprintf("device-mdm:fleet:%d", i),
			"device-name:" + host,
			fmt.Sprintf("device-uuid:%x", sha256.Sum256([]byte(host))),
		}
		repo := fmt.Sprintf("github.com/acme/service-%d", i/10)
		path := fmt.Sprintf("src/agents/agent_%d.py", i)
		fp := fmt.Sprintf("repo:%s:%s#agt_%08x", repo, path, i)

		add("entra", schema.Observation{
			Kind: schema.KindPrincipal, Source: "idp:entra-corp.test", Confidence: 90,
			Evidence: schema.Evidence{"endpoint": "/users", "kind": "api_record", "provider": "entra"},
			Role:     schema.RoleIdentity, Keys: []string{"email:" + person, "entra-object:" + guid(1, i)},
			Attributes: schema.Attributes{"address": person, "principal_type": "person", "provider": "entra"},
		}, correlate.Claim{}, looks("entra"))
		add("entra", schema.Observation{
			Kind: schema.KindAgent, Source: "idp:entra-corp.test", Layer: 4, AgentType: "personal_agent",
			Name: "Claude", Fingerprint: "oauth:" + claudeClient + ":" + person, Confidence: 95,
			Evidence: schema.Evidence{"client_id": claudeClient, "kind": "oauth_grant", "provider": "entra",
				"scopes": []any{"Files.Read.All", "User.Read"}},
			Person: person, Role: schema.RoleFound,
			Keys: []string{"oauth-client:entra:" + claudeClient, "oauth:" + claudeClient + ":" + person},
		}, correlate.Claim{}, looks("entra"))
		platform := "platform:copilot-studio:" + environment + "/" + guid(2, i)
		add("copilot-studio", schema.Observation{
			Kind: schema.KindAgent, Source: "platform:copilot-studio", Layer: 3, AgentType: "builder_agent",
			Name: fmt.Sprintf("Service desk agent %d", i), Fingerprint: platform, Confidence: 100,
			Evidence: schema.Evidence{"agent_id": guid(2, i), "connectors": []any{"shared_office365"},
				"environment": environment, "kind": "platform_record", "platform": "copilot-studio",
				"tools": []any{"shared_office365/SendEmailV2"}},
			Role: schema.RoleFound, Keys: []string{platform},
		}, correlate.Claim{}, looks("copilot-studio"))
		add("fleet", schema.Observation{
			Kind: schema.KindDevice, Source: "device:" + host, Confidence: 90,
			Evidence: schema.Evidence{"endpoint": "/api/v1/fleet/hosts", "kind": "api_record", "provider": "fleet",
				"record_id": strconv.Itoa(i)},
			Role: schema.RoleFound, Keys: slices.Clone(device),
			Attributes: schema.Attributes{"device": host, "managed_by": "fleet", "os": "linux", "os_version": "24.04.1"},
		}, correlate.Claim{}, looks("fleet"))
		add("fleet", schema.Observation{
			Kind: schema.KindAgent, Source: "device:" + host, Layer: 2, AgentType: "coding_agent",
			Name: "Aider", Fingerprint: "process:aider", Confidence: 90,
			Evidence: schema.Evidence{"kind": "python_package", "package": "aider-chat", "version": "0.70.0"},
			Role:     schema.RoleFound, Keys: slices.Clone(device),
		}, correlate.Claim{}, looks("fleet"))
		add(code.ConnectorID, schema.Observation{
			Kind: schema.KindAgent, Source: "repo:" + repo, Layer: 1, AgentType: "code_agent",
			Name: fmt.Sprintf("agent_%d", i), Fingerprint: fp, Confidence: 100,
			Evidence: schema.Evidence{"kind": "repo_file", "language": "python", "path": path,
				"sdk": "openai_agents", "start_line": 3},
			Person: person, Role: schema.RoleFound, Keys: []string{"repo:" + repo, fp},
		}, correlate.Claim{Via: "codeowners", Person: person}, true)
		a := code.Agent{AllRead: true, RulesRun: true}
		if i%5 == 0 {
			a.Findings.High = 1
		}
		g.InCode[fp] = a
	}

	for _, info := range cat {
		if n := counts[info.ID]; n > 0 {
			roles := make([]string, len(info.Roles))
			for i, r := range info.Roles {
				roles[i] = string(r)
			}
			slices.Sort(roles)
			g.Sources = append(g.Sources, schema.SourceEntry{
				ID: info.ID, Roles: roles, Status: connector.StatusUsed, Tested: info.Tested.Status(),
				Observations: n, Gaps: []string{}, LastOK: stamp,
			})
		} else if info.ID != "endpoint" {
			g.Sources = append(g.Sources, report.SkippedEntry(info, ""))
		}
	}
	return g
}

// memoryWatch samples the Go runtime's memory while a run goes.
type memoryWatch struct {
	done       chan struct{}
	wg         sync.WaitGroup
	heap, held uint64
}

// watchMemory starts sampling: the heap's objects, and all the memory the Go
// runtime holds from the system and has not given back.
func watchMemory() *memoryWatch {
	w := &memoryWatch{done: make(chan struct{})}
	samples := []metrics.Sample{
		{Name: "/memory/classes/heap/objects:bytes"},
		{Name: "/memory/classes/total:bytes"},
		{Name: "/memory/classes/heap/released:bytes"},
	}
	read := func() {
		metrics.Read(samples)
		w.heap = max(w.heap, samples[0].Value.Uint64())
		w.held = max(w.held, samples[1].Value.Uint64()-samples[2].Value.Uint64())
	}
	w.wg.Add(1)
	go func() {
		defer w.wg.Done()
		tick := time.NewTicker(2 * time.Millisecond)
		defer tick.Stop()
		for {
			read()
			select {
			case <-w.done:
				read()
				return
			case <-tick.C:
			}
		}
	}()
	return w
}

// stop ends the sampling and returns the peaks, in bytes.
func (w *memoryWatch) stop() (heap, held uint64) {
	close(w.done)
	w.wg.Wait()
	return w.heap, w.held
}
