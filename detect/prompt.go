package detect

import (
	"cmp"
	"context"
	"maps"
	"slices"
	"strings"

	"github.com/trustabl/shadow-ai/connector"
)

// Prepare runs Survey and then, when a person can be asked, announces each
// detected source once and asks once for the credential of each source that
// has none. Nothing is asked under --yes, in CI, or when stdin, stdout and
// stderr are not all terminals. A source with no host to read is announced
// once it has one.
func Prepare(ctx context.Context, o Options) (*Plan, error) {
	plan, err := Survey(ctx, o)
	if err != nil {
		return nil, err
	}
	if !plan.Interactive {
		return plan, nil
	}
	p := &prompter{o: o, plan: plan, term: o.Terminal, getenv: o.Machine.Getenv}
	if p.getenv == nil {
		p.getenv = func(string) (string, bool) { return "", false }
	}
	p.run(ctx)
	// A source that finds hosts may have been connected at a prompt.
	settleHosts(plan.Sources, o.Hosts)
	return plan, nil
}

type prompter struct {
	o      Options
	plan   *Plan
	term   Terminal
	getenv func(string) (string, bool)
	// ended is true once input ended: nothing more is asked.
	ended bool
}

var roleWords = map[connector.Role]string{
	connector.RoleFound:    "agents",
	connector.RoleIdentity: "owners",
	connector.RoleAccess:   "access",
	connector.RoleRisk:     "risks",
	connector.RoleControl:  "controls",
}

func roleList(roles []connector.Role) string {
	var words []string
	for _, r := range roles {
		if w, ok := roleWords[r]; ok {
			words = append(words, w)
		}
	}
	if len(words) == 0 {
		return "nothing"
	}
	return andList(words)
}

// andList joins words as a sentence does: "a", "a and b", "a, b and c".
func andList(words []string) string {
	if len(words) < 2 {
		return strings.Join(words, "")
	}
	return strings.Join(words[:len(words)-1], ", ") + " and " + words[len(words)-1]
}

func (p *prompter) run(ctx context.Context) {
	for i := range p.plan.Sources {
		if ctx.Err() != nil {
			return
		}
		src := &p.plan.Sources[i]
		// A source that needs no identity has nothing to connect, so it is told
		// about once it can run.
		plain := len(src.Info.Spec.Credentials) == 0 && src.Info.Spec.Ambient == ""
		if !src.Detected || src.Status == StatusNoHosts || plain && src.Status != StatusReady {
			continue
		}
		if p.o.Store == nil || !p.o.Store.Announced(src.ID) {
			verb := "Connecting it adds "
			if plain {
				verb = "It adds "
			}
			line := "New: " + src.Info.Name + " detected. " + verb + roleList(src.Info.Roles) + "."
			if ambient := src.Info.Spec.Ambient; ambient != "" && src.Status == StatusReady && src.From == ambient {
				line += " It uses the " + ambient + "."
			}
			p.term.Say(line)
			if p.o.Store != nil {
				_ = p.o.Store.MarkAnnounced(src.ID)
			}
		}
		// Nobody is asked again for what is stored and locked away.
		asked := (src.Status == StatusMissing || src.Status == StatusRefused) && !src.Locked
		if !asked || src.Skipped || p.ended {
			continue
		}
		if src.Info.Spec.Ambient != "" {
			p.offer(src)
		} else if len(src.Info.Spec.Credentials) > 0 {
			p.ask(src)
		}
	}
}

// settingsToAsk lists, in Spec order, the required settings, the form's
// settings and the address settings.
func settingsToAsk(spec connector.Spec, form connector.CredentialForm) []connector.Field {
	want := map[string]bool{}
	for _, f := range spec.Settings {
		if f.Required {
			want[f.Name] = true
		}
	}
	for _, n := range spec.FormSettings[form.Name] {
		want[n] = true
	}
	for _, n := range spec.AddressSettings {
		want[n] = true
	}
	var out []connector.Field
	for _, f := range spec.Settings {
		if want[f.Name] {
			out = append(out, f)
		}
	}
	return out
}

// skip records that the person does not want this source.
func (p *prompter) skip(src *Source) {
	later := ": trustabl-discover connect " + src.ID
	if spec := src.Info.Spec; !p.plan.Keychain || p.o.Keyring == nil {
		later = ", set " + RequiredVars(src.ID, spec)
		if spec.Ambient == "" {
			later = ", set " + FormVars(src.ID, spec, spec.Credentials[0], src.Settings)
		}
	}
	p.term.Say("Skipped. To add it later" + later)
	if p.o.Store != nil {
		_ = p.o.Store.MarkSkipped(src.ID)
	}
	src.Skipped = true
}

// offer asks whether a source may use the identity its connector finds by
// itself. It asks for no key: connect takes one, when the source does. A yes
// is kept with the settings, so it is asked once.
func (p *prompter) offer(src *Source) {
	spec := src.Info.Spec
	var form connector.CredentialForm
	line := src.Info.Name + " detected. It can read with the " + spec.Ambient + "."
	if len(spec.Credentials) > 0 {
		form = spec.Credentials[0]
		line = src.Info.Name + " detected. It needs no key here: it can read with the " + spec.Ambient +
			", which uses the role or profile this machine has."
	}
	p.term.Say(line)
	a, err := p.term.Ask("  Use it? [y/N]: ")
	if err != nil {
		p.ended = true
		return
	}
	switch strings.ToLower(strings.TrimSpace(a)) {
	case "y", "yes":
	default:
		p.skip(src)
		return
	}
	settings, typed, ok := p.askSettings(src, form)
	if !ok {
		return
	}
	p.keep(src, form, settings, typed, map[string]string{}, RequiredVars(src.ID, spec))
}

func (p *prompter) ask(src *Source) {
	info := src.Info
	spec := info.Spec
	form := spec.Credentials[0]
	if len(form.Fields) == 0 {
		return
	}
	p.term.Say(info.Name + " detected. Paste a read-only credential to include it (Enter to skip).")
	// Such as why a credential that is here is left out, so nobody pastes the same one.
	for _, n := range src.Notes {
		p.term.Say("  Note: " + n + ".")
	}

	cred := map[string]string{}
	first := form.Fields[0].Name
	v, err := p.term.AskSecret("  " + first + " (hidden): ")
	if err != nil {
		p.ended = true
		return
	}
	if blank(v) {
		p.skip(src)
		return
	}
	cred[first] = strings.TrimSpace(v)

	settings, typed, ok := p.askSettings(src, form)
	if !ok {
		return
	}
	for _, f := range form.Fields[1:] {
		a, err := p.term.AskSecret("  " + f.Name + " (hidden): ")
		if err != nil {
			p.ended = true
			return
		}
		if a = strings.TrimSpace(a); a != "" {
			cred[f.Name] = a
		}
	}
	p.keep(src, form, settings, typed, cred, FormVars(src.ID, spec, form, typed))
}

// AskSetting asks for one setting, and offers def for an empty answer. When a variable
// (elsewhere) names another server than def, it says so and offers none: the credential
// may be for either (connector.Availability.Elsewhere).
func AskSetting(term Terminal, name, def, elsewhere string) (string, error) {
	prompt := "  " + name + ": "
	switch {
	case elsewhere != "":
		term.Say("  " + elsewhere + " names another server than " + def + ". Which one is the credential for?")
		def = ""
	case def != "":
		prompt = "  " + name + " [" + def + "]: "
	}
	a, err := term.Ask(prompt)
	if err != nil {
		return "", err
	}
	return cmp.Or(strings.TrimSpace(a), def), nil
}

// askSettings asks for the settings a form needs. It returns them merged with
// those the source has, and alone, and false when input ended or the address is not
// known. An address that a variable gives is not asked for, and is among those returned
// alone.
func (p *prompter) askSettings(src *Source, form connector.CredentialForm) (settings, typed map[string]string, ok bool) {
	settings = maps.Clone(src.Settings)
	if settings == nil {
		settings = map[string]string{}
	}
	typed = map[string]string{}
	for _, f := range settingsToAsk(src.Info.Spec, form) {
		if ev, ok := p.getenv(VarName(src.ID, f.Name)); ok && !blank(ev) {
			// The credential is for this address, so it is kept with it.
			if slices.Contains(src.Info.Spec.AddressSettings, f.Name) {
				typed[f.Name] = strings.TrimSpace(ev)
			}
			continue
		}
		elsewhere := ""
		if f.Default != "" {
			elsewhere = src.Elsewhere
		}
		a, err := AskSetting(p.term, f.Name, cmp.Or(src.Settings[f.Name], f.Default), elsewhere)
		if err != nil {
			p.ended = true
			return nil, nil, false
		}
		if a == "" && elsewhere != "" {
			p.term.Say("Not stored: settings." + f.Name + " is required.")
			return nil, nil, false
		}
		if a != "" {
			typed[f.Name] = a
			settings[f.Name] = a
		}
	}
	return settings, typed, true
}

// keep checks what the person gave, stores it in the keychain and connects the
// source. Without a keychain it is used for this run, and toKeep names the
// variables that keep it. A source that takes no credential has an empty form.
func (p *prompter) keep(src *Source, form connector.CredentialForm, settings, typed, cred map[string]string, toKeep string) {
	info := src.Info
	spec := info.Spec
	one := spec
	if form.Name != "" {
		one.Credentials = []connector.CredentialForm{form}
	}
	field, why := connector.CheckSettings(one, settings, cred)
	if why == "" {
		field, why = p.o.Client.CheckAddresses(one, settings)
	}
	if why != "" {
		p.term.Say("Not stored: " + field + " " + why + ".")
		return
	}

	item := Item{Form: form.Name, Settings: typed, Credential: Secret(cred)}
	if p.plan.Keychain && p.o.Keyring != nil {
		if err := p.o.Keyring.Set(src.ID, item); err == nil {
			p.term.Say("Stored in the OS keychain.")
			found := connector.Availability{Detected: src.Detected, Settings: src.Settings}
			r := resolve(info, p.getenv, &item, nil, found)
			src.Status, src.Why, src.Origin, src.From, src.Form = r.status, r.why, r.origin, r.from, r.form
			src.Settings, src.Credential, src.Notes = r.settings, r.credential, r.notes
			src.Validated, src.Scopes, src.Access = false, nil, ""
			return
		}
		p.term.Say("Could not store it in the OS keychain, so it is used for this run only.")
	} else {
		p.term.Say("The OS keychain cannot be used here, so it is used for this run only. Set " +
			toKeep + " to keep it.")
	}
	src.Status, src.Why = StatusReady, ""
	src.Origin, src.From = OriginPrompt, string(OriginPrompt)
	src.Form = connector.FormOf(spec, cred)
	src.Settings, src.Credential = settings, Secret(cred)
	src.Validated, src.Scopes, src.Access = false, nil, ""
}
