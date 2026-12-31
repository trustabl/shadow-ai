package detect

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/trustabl/shadow-ai/connector"
)

// The statuses of a source.
const (
	StatusReady       = "connected"
	StatusMissing     = "missing"
	StatusIncomplete  = "incomplete"
	StatusRefused     = "refused"
	StatusFailed      = "detection failed"
	StatusNotDetected = "not detected"
	StatusLeftOut     = "left out"
	StatusNotNamed    = "not named"
	// StatusNoHosts is a source that reads only hosts (connector.NeedHosts)
	// with none to read: none listed in its hosts setting, none given to the
	// run, and no connected source that finds hosts. The run would skip it.
	StatusNoHosts = "no hosts"
	// StatusNotAllowed is a source that was given something its connector
	// does not use (connector.Spec.Refuses), such as a key when it reads with
	// a role only. The run does not read it.
	StatusNotAllowed = "not allowed"
)

const (
	defaultConcurrency = 4
	defaultDetectTime  = 30 * time.Second
	graceAfterDeadline = programWait + time.Second
	borrowedPrefix     = "TRUSTABL_"
)

// Source is what the survey found for one connector. It never shows a
// credential when printed or logged.
type Source struct {
	ID   string
	Info connector.Info
	// Status is one of the Status constants.
	Status string
	// Why says more about a status that is not connected. It never holds a
	// value.
	Why string
	// Problem is what detection met with a credential it found: set for StatusRefused and
	// StatusFailed, and nil for any other status.
	Problem *connector.Problem
	// NotAllowed names what was given that its connector does not use: a
	// variable, a file or the keychain, and never a value.
	NotAllowed []string
	// Unusable is true when the source is set up, by somebody or by another tool,
	// in a way its connector does not read with (connector.Checker), or with an
	// address over plain http. Why says which, and so does a run, whoever set it up.
	Unusable bool
	// Detected is true when a probe matched or Detect said so.
	Detected bool
	// Asked is true when somebody asked for this source: they gave this tool a
	// setting or a credential for it, if only in part, or named it for the run.
	// What another tool left on the machine is not asking.
	Asked bool
	// Signals are the probes that matched, and those Detect named.
	Signals []connector.Probe
	// Origin, From and Form describe the credential in use, or the one detection met a
	// Problem with. From alone says what a source with no credential reads by, such as a
	// kubeconfig.
	Origin Origin
	From   string
	Form   string
	// Settings are the merged settings, and Elsewhere is the variable that names another
	// server than those found on this machine (connector.Availability.Elsewhere).
	Settings   map[string]string
	Elsewhere  string
	Credential Secret
	// Validated is true when the vendor accepted a credential Detect found.
	Validated bool
	// Scopes and Access come from Detect, and only when its credential is the
	// one in use.
	Scopes []string
	Access connector.Access
	// Skipped is true when the person chose to skip this source before.
	Skipped bool
	// Locked is true when something was stored for this source in the OS keychain,
	// which is locked, with nobody to open it. A note says so.
	Locked bool
	Notes  []string
}

// Borrowed is true when the credential in use is one Detect found on this
// machine and not one given to this tool, or the identity its connector finds
// by itself (connector.Spec.Ambient) for a source nobody set up for this tool.
func (s Source) Borrowed() bool {
	return s.Origin == OriginFound && !strings.HasPrefix(s.From, borrowedPrefix)
}

// Store is the part of the saved state the survey reads and a run writes.
type Store interface {
	Announced(connector string) bool
	MarkAnnounced(connector string) error
	Skipped(connector string) bool
	MarkSkipped(connector string) error
}

// Options sets up a survey.
type Options struct {
	Registry *connector.Registry
	Machine  Machine
	Keyring  Keyring
	Store    Store
	Terminal Terminal
	// Yes means nobody can be asked.
	Yes bool
	// Only limits the survey to these sources. Skip leaves these out. Named
	// are the sources the command line names, which may use a borrowed
	// credential when unattended.
	Only, Skip, Named []string
	Client            *connector.Client
	Log               *slog.Logger
	// Concurrency is how many Detect calls run at once. Zero is 4.
	Concurrency int
	// Timeout limits one Detect call. Zero is 30 seconds.
	Timeout time.Duration
	// Builtin names the sources built into the program that are not
	// connectors, such as its scans. Only, Skip and Named may name them, and
	// the survey reads none of them: an Only list that names nothing else
	// leaves every connector out.
	Builtin []string
	// Hosts are hosts the run reads besides those in a source's hosts
	// setting and those its sources find. A source that reads only hosts is
	// connected when there is one.
	Hosts []string
}

// Plan is the survey's answer: one Source for each connector, in id order.
type Plan struct {
	// CI names the variable that says this is a CI run, or is empty.
	CI string
	// Yes is the --yes flag.
	Yes bool
	// Unattended is true under --yes or in CI.
	Unattended  bool
	Interactive bool
	// Elevated is true when the tool runs as root, SYSTEM or elevated.
	Elevated    bool
	Keychain    bool
	KeychainWhy string
	Sources     []Source

	reg *connector.Registry
}

// Jobs lists the connected sources, in id order, as jobs for the runner. Each
// job has its own copy of the settings and the credential, and never carries
// scopes.
func (p *Plan) Jobs() []connector.Job {
	var jobs []connector.Job
	for _, s := range p.Sources {
		if s.Status != StatusReady || p.reg == nil {
			continue
		}
		c, ok := p.reg.Get(s.ID)
		if !ok {
			continue
		}
		jobs = append(jobs, connector.Job{
			Connector:  c,
			Settings:   maps.Clone(s.Settings),
			Credential: s.Credential.Clone(),
		})
	}
	return jobs
}

// NotAllowed says which sources are not read because of what they were given
// (connector.Spec.Refuses), in one line for each reason. A line names what was
// given, each once, and never holds a value.
func (p *Plan) NotAllowed() []string {
	type group struct{ ids, given []string }
	groups := map[string]*group{}
	var reasons []string
	for _, s := range p.Sources {
		if s.Status != StatusNotAllowed {
			continue
		}
		why := s.Info.Spec.Refuses.Why
		if groups[why] == nil {
			groups[why] = &group{}
			reasons = append(reasons, why)
		}
		g := groups[why]
		g.ids = append(g.ids, s.ID)
		for _, name := range s.NotAllowed {
			if !slices.Contains(g.given, name) {
				g.given = append(g.given, name)
			}
		}
	}
	var lines []string
	for _, why := range reasons {
		g := groups[why]
		verb := " is not connected: "
		if len(g.ids) > 1 {
			verb = " are not connected: "
		}
		lines = append(lines, andList(g.ids)+verb+cannotUse(g.given, why))
	}
	return lines
}

// cannotUse says that a source does not use what it was given, and why.
func cannotUse(given []string, why string) string {
	return andList(given) + " cannot be used: " + why
}

// outcome is what one Detect call came to.
type outcome struct {
	avail connector.Availability
	err   error
	// cause is empty on success, else timeout, panic, a Problem code or error.
	cause string
}

func unknownIDs(reg *connector.Registry, builtin []string, lists ...[]string) error {
	known := append(reg.IDs(), builtin...)
	slices.Sort(known)
	for _, l := range lists {
		for _, id := range l {
			if !slices.Contains(known, id) {
				list := "none"
				if len(known) > 0 {
					list = strings.Join(known, ", ")
				}
				return fmt.Errorf("detect: there is no source with that name. Known sources: %s", list)
			}
		}
	}
	return nil
}

func discardLog() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// causeOf names why a Detect call failed. It never holds the error text.
func causeOf(err error) string {
	var p *connector.Problem
	var api *connector.APIError
	switch {
	case errors.As(err, &p), errors.As(err, &api), errors.Is(err, connector.ErrBudgetSpent),
		errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		return connector.ProblemOf(err).Code
	}
	return "error"
}

// callDetect runs one Detect with its own time limit and a recover, and gives
// up a little after the limit even if the call does not return.
func callDetect(ctx context.Context, c connector.Connector, env connector.Env, timeout time.Duration) outcome {
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	done := make(chan outcome, 1)
	go func() {
		defer func() {
			if recover() != nil {
				done <- outcome{cause: "panic", err: errors.New("detect: the connector panicked")}
			}
		}()
		a, err := c.Detect(cctx, env)
		o := outcome{avail: a, err: err}
		if err != nil {
			o.cause = causeOf(err)
		}
		done <- o
	}()
	timer := time.NewTimer(timeout + graceAfterDeadline)
	defer timer.Stop()
	select {
	case o := <-done:
		return o
	case <-timer.C:
		return outcome{cause: "timeout", err: errors.New("detect: the connector did not answer in time")}
	}
}

func cloneAvail(a connector.Availability) connector.Availability {
	a.Credential = maps.Clone(a.Credential)
	a.Settings = maps.Clone(a.Settings)
	a.Signals = slices.Clone(a.Signals)
	a.Scopes = slices.Clone(a.Scopes)
	return a
}

func mergeSignals(a, b []connector.Probe) []connector.Probe {
	out := slices.Clone(a)
	for _, p := range b {
		if !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	return out
}

// notAllowed names what was given for a source that its connector does not use
// (connector.Spec.Refuses). A variable that is set and blank is not given. No
// file is opened.
func notAllowed(info connector.Info, pr *prober, item *Item) []string {
	var given []string
	stored := false
	for _, f := range info.Spec.Refuses.Fields {
		name := VarName(info.ID, f)
		if pr.matches(connector.Probe{Kind: connector.ProbeEnv, Name: name}) {
			given = append(given, name)
		}
		stored = stored || item != nil && (!blank(item.Settings[f]) || !blank(item.Credential[f]))
	}
	for _, sign := range pr.match(info.Spec.Refuses.Signs) {
		given = append(given, sign.Name)
	}
	if stored {
		given = append(given, "the credential in the OS keychain")
	}
	return given
}

// Survey finds which sources are present and which credential each would
// use. It asks nothing and writes nothing. Sources come back in id order, so
// the plan is the same whatever order the Detect calls finish in.
func Survey(ctx context.Context, o Options) (*Plan, error) {
	reg := o.Registry
	if reg == nil {
		reg, _ = connector.NewRegistry()
	}
	if err := unknownIDs(reg, o.Builtin, o.Only, o.Skip, o.Named); err != nil {
		return nil, err
	}
	log := o.Log
	if log == nil {
		log = discardLog()
	}
	client := o.Client
	if client == nil {
		client = connector.NewClient(connector.ClientOptions{Log: log})
	}
	concurrency := o.Concurrency
	if concurrency <= 0 {
		concurrency = defaultConcurrency
	}
	timeout := o.Timeout
	if timeout <= 0 {
		timeout = defaultDetectTime
	}
	m := o.Machine
	getenv := m.Getenv
	if getenv == nil {
		getenv = func(string) (string, bool) { return "", false }
	}

	plan := &Plan{reg: reg, Yes: o.Yes, Elevated: m.Elevated}
	plan.CI = CIVariable(m.Getenv)
	plan.Unattended = o.Yes || plan.CI != ""
	plan.Interactive = !plan.Unattended && o.Terminal != nil && o.Terminal.Interactive()
	locked := false // a locked keychain still says which sources have an item in it
	if o.Keyring == nil {
		plan.KeychainWhy = "no keychain was given"
	} else {
		plan.Keychain, plan.KeychainWhy = o.Keyring.Available()
		locked = !plan.Keychain && o.Keyring.Locked()
	}

	ids := reg.IDs()
	n := len(ids)
	leftOut := make([]string, n)
	signals := make([][]connector.Probe, n)
	items := make([]*Item, n)
	itemErrs := make([]error, n)
	outcomes := make([]outcome, n)
	pr := newProber(m)
	for i, id := range ids {
		switch {
		case slices.Contains(o.Skip, id):
			leftOut[i] = "left out with --skip"
		case len(o.Only) > 0 && !slices.Contains(o.Only, id):
			leftOut[i] = "not named with --only"
		}
		if leftOut[i] == "" {
			c, _ := reg.Get(id)
			signals[i] = pr.match(c.Info().Probes)
			if plan.Keychain || locked {
				it, err := o.Keyring.Get(id)
				if err == nil {
					items[i] = &it
				}
				itemErrs[i] = err
			}
		}
	}

	sem := make(chan struct{}, concurrency)
	var wg sync.WaitGroup
	for i, id := range ids {
		if leftOut[i] != "" {
			continue
		}
		c, _ := reg.Get(id)
		env := m.Env(id, clientFor(client, c.Info(), getenv, items[i], itemErrs[i]), log)
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			outcomes[i] = callDetect(ctx, c, env, timeout)
		}()
	}
	wg.Wait()

	for i, id := range ids {
		c, _ := reg.Get(id)
		info := c.Info()
		src := Source{ID: id, Info: info}
		if leftOut[i] != "" {
			src.Status, src.Why = StatusLeftOut, leftOut[i]
			plan.Sources = append(plan.Sources, src)
			continue
		}
		out := outcomes[i]
		refused := out.err != nil && out.cause == connector.CodeCredentialRefused
		failed := out.err != nil && !refused
		found := cloneAvail(out.avail)
		if out.err != nil {
			// The address stays where a blank one means another, and so does the variable that
			// names one: a credential given to this tool without it is not for this one (unsaid).
			wasFound, settings := len(found.Credential) > 0 || found.Detected, map[string]string{}
			for _, f := range info.Spec.Settings {
				if v, ok := found.Settings[f.Name]; ok && f.Default != "" {
					settings[f.Name] = v
				}
			}
			found = connector.Availability{Detected: refused && wasFound, Settings: settings, Elsewhere: found.Elsewhere}
		}
		src.Signals = mergeSignals(signals[i], found.Signals)
		src.Detected = len(signals[i]) > 0 || found.Detected || askedFor(info, getenv)
		found.Detected = src.Detected

		item, itemErr := items[i], itemErrs[i]
		src.Locked = errors.Is(itemErr, ErrKeychainLocked)
		if o.Store != nil {
			src.Skipped = o.Store.Skipped(id)
		}
		if given := notAllowed(info, pr, item); len(given) > 0 {
			src.Status, src.NotAllowed = StatusNotAllowed, given
			src.Why = cannotUse(given, info.Spec.Refuses.Why)
			plan.Sources = append(plan.Sources, src)
			continue
		}
		r := resolve(info, getenv, item, itemErr, found)
		named := slices.Contains(o.Only, id) || slices.Contains(o.Named, id)
		if silent := r.status == StatusNotDetected || r.status == StatusMissing && r.why == ""; named && silent && out.err == nil {
			r = r.named(info)
		}
		if field, why := client.CheckAddresses(info.Spec, r.settings); why != "" && r.status == StatusReady {
			r.status, r.why, src.Unusable = StatusIncomplete, r.say(id, field, why), true
			r.form, r.credential = "", nil
		}
		if r.status == StatusReady {
			if why := refusal(c, connector.Input{Settings: maps.Clone(r.settings), Client: client, Log: log}); why != "" {
				r.status, r.why, src.Unusable = StatusIncomplete, why, true
				r.form, r.credential = "", nil
			}
		}

		src.Status, src.Why = r.status, r.why
		src.Origin, src.From, src.Form = r.origin, r.from, r.form
		src.Settings, src.Credential = r.settings, r.credential
		src.Elsewhere = found.Elsewhere
		src.Notes = r.notes
		none := r.status == StatusMissing || r.status == StatusNotDetected
		switch {
		case refused && none:
			src.Status, src.Why = StatusRefused, "the credential found for this source was refused"
			src.Origin, src.From, src.Problem = OriginFound, out.avail.From, connector.ProblemOf(out.err)
		case refused && r.status == StatusReady:
			src.Notes = append(src.Notes, "the credential found for this source was refused")
		case failed && (none || (r.status == StatusReady && r.origin == "")):
			src.Status, src.Why = StatusFailed, out.cause
			src.Problem = connector.ProblemOf(out.err)
			if out.avail.From != "" {
				src.Origin, src.From = OriginFound, out.avail.From
			}
		case failed && r.status == StatusReady:
			src.Notes = append(src.Notes, "detection failed ("+out.cause+")")
		}
		if r.origin == OriginFound {
			src.Validated = found.Validated
			src.Scopes = found.Scopes
			src.Access = found.Access
		}
		src.Asked = named || r.given
		if src.Status == StatusReady && src.Borrowed() && plan.Unattended && !named {
			src.Status = StatusNotNamed
			src.Why = "a borrowed credential runs under --yes or in CI only for a source named with --only"
		}
		// A sign of the vendor is not a credential somebody gave: the
		// connector would go and look for one. So with a person at hand too,
		// it waits until they set the source up, name it, or say yes.
		if src.Status == StatusReady && r.ambient && src.Borrowed() && !named {
			src.Status, src.Origin, src.From = StatusMissing, "", ""
			src.Why = "the " + info.Spec.Ambient + " is used once you set " + RequiredVars(id, info.Spec)
			if src.Skipped {
				src.Why += " or name the source with --only"
			} else {
				src.Why += ", name the source with --only, or say yes when a run asks"
			}
		}
		plan.Sources = append(plan.Sources, src)
	}
	settleHosts(plan.Sources, o.Hosts)
	return plan, nil
}

// clientFor is the client a source is looked for with. Where this tool was given
// another address than the one a blank setting means (connector.Field.Default), by
// variable or with the stored credential, it is held to that address: a login that was
// found may be one for it, and checking it anywhere else would give it away. Where the
// stored address cannot be read, nothing is sent.
func clientFor(client *connector.Client, info connector.Info, getenv func(string) (string, bool), item *Item, itemErr error) *connector.Client {
	for _, f := range info.Spec.Settings {
		if f.Default == "" {
			continue
		}
		at, _ := getenv(VarName(info.ID, f.Name))
		if blank(at) && item != nil {
			at = item.Settings[f.Name]
		}
		if !blank(at) && !sameAddress(at, f.Default) || blank(at) && cannotRead(itemErr) {
			client = client.OnlyTo(at)
		}
	}
	return client
}

// askedFor is true for a source with no credential whose required settings are
// all in variables, or that a variable points at something in one of its ways
// (connector.Spec.Ways). Nothing on a machine has to give such a source away, so
// setting it up is how somebody asks for it. One that finds an identity by itself
// (connector.Spec.Ambient) says so in Detect.
func askedFor(info connector.Info, getenv func(string) (string, bool)) bool {
	if len(info.Spec.Credentials) > 0 || info.Spec.Ambient != "" || getenv == nil {
		return false
	}
	set := map[string]string{}
	required := false
	for _, f := range info.Spec.Settings {
		v, _ := getenv(VarName(info.ID, f.Name))
		set[f.Name] = v
		if f.Required {
			required = true
			if blank(v) {
				return false
			}
		}
	}
	return required || len(info.Spec.WaysIn(set)) > 0
}

// refusal asks a connector whether it would read with in (connector.Checker), and
// returns its words when it would not. One that panics is left for its pass to
// report.
func refusal(c connector.Connector, in connector.Input) (why string) {
	k, ok := c.(connector.Checker)
	if !ok {
		return ""
	}
	defer func() { _ = recover() }()
	if err := k.Check(in); err != nil {
		return connector.ProblemOf(err).Message
	}
	return ""
}

// settleHosts marks each connected source that reads only hosts
// (connector.NeedHosts) StatusNoHosts when it has none to read: none listed
// in its hosts setting, none in hosts, and no connected source that finds
// hosts (connector.FindsHosts). A source so marked is connected again once it
// has one, as when a source that finds hosts was connected at a prompt.
func settleHosts(sources []Source, hosts []string) {
	finder := len(hosts) > 0
	for _, s := range sources {
		if s.Status == StatusReady && connector.FindsHosts(s.Info.Category) {
			finder = true
		}
	}
	for i := range sources {
		s := &sources[i]
		if !slices.Contains(s.Info.Needs, connector.NeedHosts) {
			continue
		}
		// The setting has the need's name, as the run reads it.
		has := finder || len(connector.SplitList(s.Settings[connector.NeedHosts])) > 0
		switch {
		case s.Status == StatusReady && !has:
			s.Status = StatusNoHosts
			s.Why = "no host to read: list hosts in " + VarName(s.ID, connector.NeedHosts) +
				", or connect an identity, cloud or builder source"
		case s.Status == StatusNoHosts && has:
			s.Status, s.Why = StatusReady, ""
		}
	}
}
