package e2e

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/cli"
	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/detect"
	"github.com/trustabl/shadow-ai/detect/detecttest"
	"github.com/trustabl/shadow-ai/endpoint"
	"github.com/trustabl/shadow-ai/schema"
)

// TestMCP_FixtureOrg does one whole run over the fixture org and then asks the
// mcp command about it, as a coding agent does. The answers must hold what the
// report holds, and the command must not reach the network, the machine or the
// keychain.
func TestMCP_FixtureOrg(t *testing.T) {
	o, fake := base(t)
	o.jobs, o.machine, o.repos, o.stateDir = fake.Jobs, machineAt(t, hostname), []string{copyRepo(t)}, t.TempDir()
	r := discover(t, o).report
	onlyFakes(t, nil) // from here on every address is a stray one

	agents := map[string]schema.Agent{}
	seenBy := map[string]int{}
	for _, a := range r.Agents {
		agents[a.ID] = a
		for _, id := range a.Sources {
			seenBy[id]++
		}
	}
	if len(agents) < 50 {
		t.Fatalf("the run found %d agents, too few to test with", len(agents))
	}

	t.Run("the pages hold every agent once", func(t *testing.T) {
		last, cursor := 101, ""
		left := len(agents)
		for left > 0 {
			var page struct {
				Matched int
				Agents  []struct {
					ID, Name, Band, Owner string
					Score                 *int
				}
				Next string `json:"next_cursor"`
			}
			askMCP(t, o, []string{mcpCall("list_report_agents", `{"limit":25`+cursor+`}`)}, &page)
			if page.Matched != len(agents) || len(page.Agents) == 0 {
				t.Fatalf("matched %d, want %d, with %d rows on the page", page.Matched, len(agents), len(page.Agents))
			}
			for _, row := range page.Agents {
				a, ok := agents[row.ID]
				if !ok || row.Name != a.Name || row.Band != a.Band || row.Score == nil || *row.Score != *a.Score {
					t.Errorf("the row %+v is not the agent %+v", row, a)
					continue
				}
				if *row.Score > last {
					t.Errorf("%s has a score of %d and comes after %d", row.Name, *row.Score, last)
				}
				if a.Owner != nil && row.Owner != a.Owner.Person && row.Owner != a.Owner.Account {
					t.Errorf("%s: the owner is %q, want %+v", row.Name, row.Owner, a.Owner)
				}
				last = *row.Score
			}
			left -= len(page.Agents)
			cursor = `,"cursor":"` + page.Next + `"`
			if (page.Next == "") != (left == 0) {
				t.Fatalf("%d agents are left and the next cursor is %q", left, page.Next)
			}
		}
	})

	t.Run("each agent comes with all that was seen of it", func(t *testing.T) {
		var lines []string
		var answers []any
		type answer struct {
			Agent     schema.Agent
			Sightings []struct{ Connector string }
			LeftOut   map[string]int `json:"left_out"`
		}
		for _, a := range r.Agents {
			lines = append(lines, mcpCall("get_report_agent", `{"id":"`+a.ID+`"}`))
			answers = append(answers, &answer{})
		}
		askMCP(t, o, lines, answers...)
		for i, a := range r.Agents {
			got := answers[i].(*answer)
			if got.Agent.ID != a.ID || got.Agent.PrimaryKey != a.PrimaryKey || !slices.Equal(got.Agent.NotChecked, a.NotChecked) {
				t.Errorf("asked for %s, got %+v", a.ID, got.Agent)
			}
			if n := len(got.Sightings) + got.LeftOut["sightings"]; n != len(a.Observations) || len(got.Sightings) == 0 {
				t.Errorf("%s: %d sightings and %v left out, want %d", a.Name, len(got.Sightings), got.LeftOut, len(a.Observations))
			}
			for _, s := range got.Sightings {
				if !slices.Contains(a.Sources, s.Connector) {
					t.Errorf("%s: a sighting of %s, want only %v", a.Name, s.Connector, a.Sources)
				}
			}
		}
	})

	t.Run("the sources and the summary", func(t *testing.T) {
		var sources struct {
			Sources []struct {
				ID, Name, Status string
				Agents           int
				Gaps             []string
			}
		}
		var summary struct {
			Report struct {
				MadeAt string `json:"made_at"`
			}
			Agents struct{ Total int }
		}
		askMCP(t, o, []string{mcpCall("list_report_sources", `{}`), mcpCall("get_report_summary", `{}`)}, &sources, &summary)
		if len(sources.Sources) != len(r.Sources) {
			t.Fatalf("%d sources, want %d", len(sources.Sources), len(r.Sources))
		}
		status := map[string]string{"used": "read_in_full", "partial": "read_in_part"}
		for i, s := range r.Sources {
			got, want := sources.Sources[i], s.Status
			if w, ok := status[want]; ok {
				want = w
			}
			if got.ID != s.ID || got.Status != want || !slices.Equal(got.Gaps, s.Gaps) || got.Agents != seenBy[s.ID] {
				t.Errorf("got %+v, want %+v with %d agents", got, s, seenBy[s.ID])
			}
			if got.Name != infoOf(catalog(), s.ID).Name {
				t.Errorf("%s is called %q", s.ID, got.Name)
			}
		}
		if summary.Agents.Total != len(agents) || summary.Report.MadeAt != r.ReportedAt {
			t.Errorf("%d agents at %s, want %d at %s", summary.Agents.Total, summary.Report.MadeAt, len(agents), r.ReportedAt)
		}
	})
}

func mcpCall(tool, args string) string {
	return fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":%q,"arguments":%s}}`, tool, args)
}

// askMCP runs the mcp command over the state folder of o, with lines as its
// input, and reads the answer of each tool into the next one of answers.
func askMCP(t *testing.T, o org, lines []string, answers ...any) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	exit := cli.RunWith([]string{"mcp", "--state-dir", o.stateDir}, &stdout, &stderr, cli.Hooks{
		Now:      func() time.Time { return o.now.Add(time.Hour) },
		Registry: func() (*connector.Registry, error) { return tracedRegistry(o.image) },
		Machine: func() detect.Machine {
			t.Error("the command looked for sources on the machine")
			return detecttest.Machine{}.Machine()
		},
		Keyring: func(bool) detect.Keyring {
			t.Error("the command opened the keychain")
			return detecttest.MockKeyring(t)
		},
		Terminal: func(io.Writer) detect.Terminal { return &detecttest.Terminal{Off: true} },
		Endpoint: func() (endpoint.Env, error) {
			t.Error("the command scanned the machine")
			return endpoint.Env{}, errors.New("not in this test")
		},
		Client: &o.client,
		Stdin:  strings.NewReader(strings.Join(lines, "\n") + "\n"),
	})
	if exit != cli.ExitOK || stderr.Len() > 0 {
		t.Fatalf("exit code %d, stderr %q", exit, stderr.String())
	}
	dec := json.NewDecoder(&stdout)
	for i, into := range answers {
		var a struct {
			Result struct {
				Content []struct{ Text string }
				IsError bool
			}
		}
		if err := dec.Decode(&a); err != nil || len(a.Result.Content) != 1 || a.Result.IsError {
			t.Fatalf("answer %d: %+v, %v", i+1, a, err)
		}
		if err := json.Unmarshal([]byte(a.Result.Content[0].Text), into); err != nil {
			t.Fatalf("answer %d: %v", i+1, err)
		}
	}
	if dec.More() {
		t.Errorf("there is more on stdout than the %d answers", len(answers))
	}
}
