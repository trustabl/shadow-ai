package cli

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/trustabl/shadow-ai/endpoint"
	"github.com/trustabl/shadow-ai/report"
	"github.com/trustabl/shadow-ai/schema"
)

// localEnv reads this machine. Tests replace it.
var localEnv = endpoint.LocalEnv

// toolVersionShape is what the schema accepts as a tool version.
var toolVersionShape = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z.+_~-]{0,63}$`)

const fallbackToolVersion = "0.0.0-dev"

func usageError(format string, args ...any) error {
	return &exitError{code: ExitError, msg: fmt.Sprintf(format, args...)}
}

func newEndpointCommand(now func() time.Time, d deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "endpoint",
		Short: "Scan this machine for AI agents",
		Long: "Scan this machine for AI agents, and print one report on stdout.\n\n" +
			"The scan reads names and settings only, never the contents of your files,\n" +
			"and installs nothing. Run it as an administrator to read every account.\n" +
			"With --person or --person-domain the report names people, and a note on\n" +
			"stderr says that staff may need to be told. With --pseudonymize it holds a\n" +
			"stand-in for each person, account and machine instead.\n" +
			"A one-line summary goes to stderr. With --push the report is also sent to a\n" +
			"Trustabl Console, with the collector token from TRUSTABL_COLLECTOR_TOKEN.\n\n" +
			"Exit codes: 0 read in full, 2 bad usage, 3 no home could be read, 5 report\n" +
			"printed but part of the machine was not read in full, 6 the push failed.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return withNames(cmd, d, func(n *names) error { return runEndpoint(cmd, now, d, n) })
		},
	}
	f := cmd.Flags()
	f.String("machine", "", "device name to report; default is this machine's host name")
	f.String("person", "", "address of the person who owns this machine")
	f.String("person-domain", "", "mail domain; each account name plus this domain is that account's person")
	f.String("at", "", "report time as RFC 3339 UTC to the second; default is now")
	f.Int("interval-seconds", 0, "how often this report repeats, in seconds; 0 leaves it out")
	f.String("schema", "2", "report schema version, 1 or 2")
	f.String("collector", "discover-endpoint", "collector name to put in the report and push under")
	f.Bool(pseudonymFlag, false, pseudonymUsage)
	f.String("push", "", "send the report to the Trustabl Console at `URL` (token in TRUSTABL_COLLECTOR_TOKEN)")
	f.String("osqueryi", "", "ignored in this build")
	f.Bool("print-pack", false, "ignored in this build")
	return cmd
}

func runEndpoint(cmd *cobra.Command, now func() time.Time, d deps, n *names) error {
	f := cmd.Flags()
	stderr := cmd.ErrOrStderr()
	machine, _ := f.GetString("machine")
	person, _ := f.GetString("person")
	domain, _ := f.GetString("person-domain")
	atText, _ := f.GetString("at")
	interval, _ := f.GetInt("interval-seconds")
	schemaFlag, _ := f.GetString("schema")
	collector, _ := f.GetString("collector")
	pushTo, _ := f.GetString("push")

	person = strings.ToLower(strings.TrimSpace(person))
	if person != "" && !schema.ValidPerson(person) {
		return usageError("--person is not a valid address")
	}
	domain = strings.ToLower(strings.TrimSpace(domain))
	if domain != "" && !schema.ValidPerson("x@"+domain) {
		return usageError("--person-domain is not a valid mail domain")
	}
	at := now().UTC().Truncate(time.Second)
	if atText != "" {
		t, err := time.Parse(time.RFC3339, atText)
		if err != nil || t.Nanosecond() != 0 || t.Location() != time.UTC {
			return usageError("--at must be an RFC 3339 UTC time to the second, such as 2026-12-15T09:30:00Z")
		}
		at = t.UTC()
	}
	if interval < 0 {
		return usageError("--interval-seconds must not be negative")
	}
	if schemaFlag != "1" && schemaFlag != "2" {
		return usageError("--schema must be 1 or 2")
	}
	if machine != "" {
		if _, err := endpoint.DeviceName(machine); err != nil {
			return usageError("--machine is not a valid device name")
		}
	}
	if err := checkCollector(collector); err != nil {
		return err
	}
	var target pushTarget
	if f.Changed("push") {
		t, err := checkPush("--push", pushTo)
		if err != nil {
			return err
		}
		target = t
	}
	if f.Changed("osqueryi") {
		fmt.Fprintln(stderr, "note: --osqueryi is ignored in this release; this build runs no helper programs")
	}
	if f.Changed("print-pack") {
		fmt.Fprintln(stderr, "note: --print-pack is ignored in this release; this build runs no helper programs")
	}

	b, err := loadSignatures(cmd)
	if err != nil {
		return err
	}
	warnIfStale(stderr, b, now())
	info := endpointScanInfo()
	if err := n.prepare(cmd, d, b); err != nil {
		return err
	}

	env, err := d.endpoint()
	if err != nil {
		return fmt.Errorf("reading this machine: %w", err)
	}
	n.learnEnv(env)
	if machine == "" {
		if _, err := endpoint.DeviceName(env.Hostname); err != nil {
			return usageError("this machine's host name is not a valid device name; pass --machine")
		}
	}
	res, err := endpoint.Scan(cmd.Context(), endpoint.Options{
		Bundle: b, Env: env, Machine: machine, Person: person, PersonDomain: domain,
		Now: now,
	})
	if errors.Is(err, endpoint.ErrNoReadableHome) {
		return &exitError{code: ExitNoMachine, msg: "no home on this machine could be read"}
	}
	if err != nil {
		return err
	}
	if res.Gaps[schema.GapNoFullDiskAccess] > 0 {
		fmt.Fprintln(stderr, "note: "+report.NoFullDiskAccess)
	}

	out, err := endpoint.BuildReport(res, endpoint.ReportOptions{
		Collector: collector,
		At:        at,
		Interval:  interval,
		Tool:      schema.Tool{Name: "trustabl-discover", Version: toolVersion(), Signatures: b.Version},
		Stale:     b.Stale(now()),
		Now:       now(),
		Tested:    info.Tested.Status(),
	})
	if err != nil {
		return err
	}

	report := out.Report
	if n != nil {
		// The run block is where a report says that it is pseudonymized.
		id, err := d.runID()
		if err != nil {
			return err
		}
		named := *report
		named.Run = &schema.Run{ID: id, Part: 1, Parts: 1}
		n.learnHomes(res)
		report = n.report(&named)
	}
	if schemaFlag == "1" {
		v1, _ := schema.V1Form(report, now())
		if v1 == nil {
			return fmt.Errorf("the report has no version 1 form")
		}
		// Version 1 holds agents and leads only, so parts, controls and the
		// device are left out; V1Form drops them without a refusal.
		if left := len(report.Observations) - len(v1.Observations); left > 0 {
			fmt.Fprintf(stderr, "note: %d observations are not in schema version 1 and were left out\n", left)
		}
		report = v1
	}
	canon, err := report.Canonical()
	if err != nil {
		return err
	}
	if _, err := n.stdout(cmd).Write(append(canon, '\n')); err != nil {
		return err
	}
	// The notes and the push go before the summary, which stays the last
	// line: an MDM keeps only the last line of a script's output.
	var namedBy []string
	if person != "" {
		namedBy = append(namedBy, "--person")
	}
	if domain != "" {
		namedBy = append(namedBy, "--person-domain")
	}
	if len(namedBy) > 0 {
		holds := "names people"
		if n != nil {
			holds = "has a stand-in for each person"
		}
		fmt.Fprintf(stderr, "note: the report %s (%s), and staff may need to be told about the scan. See %s\n",
			holds, strings.Join(namedBy, " and "), docsFile(currentBuildInfo().Version, "docs/deploying-to-employees.md"))
	}
	untestedNotice(stderr, info)
	pushFailed := false
	if f.Changed("push") {
		line, err := sendReport(cmd, report, target, collector, now())
		if err != nil {
			fmt.Fprintf(stderr, "trustabl-discover: %v\n", err)
			pushFailed = true
		} else {
			fmt.Fprintln(stderr, line)
		}
	}
	fmt.Fprintln(stderr, out.Summary.Line())
	switch {
	case !out.Summary.Complete:
		return &exitError{code: ExitPartial}
	case pushFailed:
		return &exitError{code: ExitPushFailed}
	}
	return nil
}
