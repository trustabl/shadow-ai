package connectortest

import (
	"encoding/json"
	"fmt"
	"slices"
	"testing"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/schema"
)

// Check fails the test once for each problem CheckOutput finds.
func Check(t testing.TB, info connector.Info, out *connector.Output) {
	t.Helper()
	for _, p := range CheckOutput(info, out) {
		t.Errorf("%s", p)
	}
}

// CheckOutput lists what is wrong with an output, as a runner and the report
// would see it. Each problem names the place and the reason, and never
// repeats a value.
func CheckOutput(info connector.Info, out *connector.Output) []string {
	var problems []string
	add := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }

	if err := connector.CheckInfo(info); err != nil {
		add("info: %v", err)
	}
	if out == nil {
		add("output: there is none")
		return problems
	}

	seen := map[string]bool{}
	for i, g := range out.Gaps {
		if !connector.ValidGapName(g.Name) {
			add("gap %d: name is not a valid gap name", i)
		}
		if !connector.ValidCode(g.Reason) {
			add("gap %d: reason is not a valid code", i)
		}
		if seen[g.Name] {
			add("gap %d: name is already listed", i)
		}
		seen[g.Name] = true
	}
	for i, c := range out.Counts {
		if !connector.ValidCount(c) {
			add("count %d: its words or its number cannot be shown", i)
		}
	}
	if slices.ContainsFunc(out.Gaps, func(g connector.Gap) bool { return g.Name == connector.GapRecordsLeftOut }) && !slices.Contains(info.SideGaps, connector.GapRecordsLeftOut) {
		add("gap %s: the connector does not list it in SideGaps", connector.GapRecordsLeftOut)
	}
	if out.Unattributed > 0 && !slices.ContainsFunc(out.Gaps, func(g connector.Gap) bool { return !slices.Contains(info.Gaps, g.Name) }) {
		add("unattributed: records were left out and no gap says so")
	}
	for i, a := range out.Apps {
		if a.Product == "" || a.Device == "" {
			add("app %d: it names no product or no machine", i)
		}
	}
	if len(out.Observations) > 0 && out.Read == 0 {
		add("read: the output has observations but Read is 0")
	}

	roles := make([]string, len(info.Roles))
	for i, r := range info.Roles {
		roles[i] = string(r)
	}
	obs := make([]schema.Observation, len(out.Observations))
	for i, o := range out.Observations {
		if o.Connector != "" && o.Connector != info.ID {
			add("observation %d: connector is not the connector's id", i)
		}
		if !slices.Contains(roles, o.Role) {
			add("observation %d: role is not one of the connector's roles", i)
		}
		o.Collector = "discover"
		o.SchemaVersion = schema.Version2
		if o.Connector == "" {
			o.Connector = info.ID
		}
		obs[i] = o
	}

	gapNames := make([]string, len(out.Gaps))
	for i, g := range out.Gaps {
		gapNames[i] = g.Name
	}
	report := schema.Report{
		SchemaVersion: schema.Version2,
		Collector:     "discover",
		ReportedAt:    Now.Format("2006-01-02T15:04:05Z"),
		Observations:  obs,
		Sources: []schema.SourceEntry{{
			ID:           info.ID,
			Roles:        roles,
			Status:       "used",
			Tested:       info.Tested.Status(),
			Observations: len(obs),
			Gaps:         gapNames,
		}},
	}
	raw, err := json.Marshal(report)
	if err != nil {
		add("report: cannot be written")
		return problems
	}
	_, refusals := schema.ParseReport(raw, Now)
	for _, r := range refusals {
		switch {
		case r.Index == schema.WholeReport:
			add("report: %s", refusalText(r))
		case r.Block != "":
			add("%s entry %d: %s", r.Block, r.Index, refusalText(r))
		default:
			add("observation %d: %s", r.Index, refusalText(r))
		}
	}
	return problems
}

func refusalText(r schema.Refusal) string {
	if r.Field == "" {
		return r.Reason
	}
	return r.Field + ": " + r.Reason
}
