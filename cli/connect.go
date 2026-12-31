package cli

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/detect"
)

const nothingStored = "no answer was given, so nothing was stored"

// newConnectCommand tries the credential of one source and stores it in the OS keychain.
// It needs a person at a terminal: no secret is taken from a flag or a pipe. It never
// runs detection, so only the service the credential is for hears of it.
func newConnectCommand(now func() time.Time, d deps) *cobra.Command {
	var formName string
	cmd := &cobra.Command{
		Use:   "connect ID",
		Short: "Try the credential of a source and store it in the OS keychain",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			reg, err := d.registry()
			if err != nil {
				return err
			}
			// The argument is never echoed: it may be a token pasted by mistake.
			c, ok := reg.Get(args[0])
			if !ok {
				if line := scanUse(args[0]); line != "" {
					fmt.Fprintln(cmd.OutOrStdout(), line)
					return nil
				}
				return errors.New(unknownSource(reg))
			}
			info := c.Info()
			if slices.Contains(info.Gaps, connector.GapNoPublicAPI) {
				fmt.Fprintln(cmd.OutOrStdout(), info.Name+" publishes no API that lists its agents, so there is nothing to connect.")
				return nil
			}
			spec := info.Spec
			if len(spec.Credentials) == 0 {
				line := info.ID + " takes no credential."
				how := cmp.Or(roleSetup(info), settingsSetup(info))
				if how == "" && slices.Contains(info.Needs, connector.NeedHosts) {
					how = "List the hosts to read in " + detect.VarName(info.ID, connector.NeedHosts) + "."
				}
				if how != "" {
					line += " " + how
				}
				fmt.Fprintln(cmd.OutOrStdout(), line)
				return nil
			}
			chosen := spec.Credentials[0]
			if formName != "" {
				f, ok := formByName(spec, formName)
				if !ok {
					return unknownForm(info)
				}
				chosen = f
			}
			term := d.terminal(cmd.ErrOrStderr())
			if !term.Interactive() {
				return fmt.Errorf("connect asks for the credential, so it needs a terminal. In scripts and CI, set %s instead", formVars(info, chosen, nil))
			}
			kr := d.keyring(true)
			if ok, why := kr.Available(); !ok {
				return fmt.Errorf("the OS keychain cannot be used here (%s), so nothing can be stored. Set %s instead", why, formVars(info, chosen, nil))
			}
			bundle, err := loadSignatures(cmd)
			if err != nil {
				return err
			}
			if formName == "" && len(spec.Credentials) > 1 {
				chosen, err = askForm(term, info)
				if err != nil {
					return err
				}
			}

			stored, err := kr.Get(info.ID)
			if err != nil {
				stored = detect.Item{}
			}
			m := d.machine()
			getenv := m.Getenv
			settings := map[string]string{}
			for _, f := range settingsToAsk(spec, chosen) {
				def := ""
				if getenv != nil {
					if v, ok := getenv(detect.VarName(info.ID, f.Name)); ok {
						def = strings.TrimSpace(v)
					}
				}
				if def == "" {
					def = stored.Settings[f.Name]
				}
				elsewhere := ""
				if def == "" && f.Here != nil {
					def, elsewhere = f.Here(cmd.Context(), m.Env(info.ID, nil, nil))
				}
				a, err := detect.AskSetting(term, f.Name, cmp.Or(def, f.Default), elsewhere)
				if err != nil {
					return errors.New(nothingStored)
				}
				if a == "" && elsewhere != "" {
					return fmt.Errorf("settings.%s is required, so nothing was stored", f.Name)
				}
				if a != "" {
					settings[f.Name] = a
				}
			}
			cred := map[string]string{}
			defer clear(cred)
			if spec.Ambient != "" {
				term.Say("Leave the key empty to use the " + spec.Ambient + ".")
			}
			for _, f := range chosen.Fields {
				a, err := term.AskSecret("  " + f.Name + " (hidden): ")
				if err != nil {
					return errors.New(nothingStored)
				}
				if a = strings.TrimSpace(a); a != "" {
					cred[f.Name] = a
				}
			}

			one := spec
			one.Credentials = []connector.CredentialForm{chosen}
			field, why := connector.CheckSettings(one, settings, cred)
			if why == "" {
				field, why = (*connector.Client)(nil).CheckAddresses(one, settings)
			}
			if why != "" {
				return fmt.Errorf("%s %s, so nothing was stored", field, why)
			}
			keyless := len(cred) == 0
			p := connector.ProblemOf(trialRunner(d, bundle, now).Try(cmd.Context(), jobFor(c, withVariables(info, settings, getenv), cred)))
			if cmd.Context().Err() != nil {
				return &exitError{code: ExitError, msg: "stopped, so nothing was stored"}
			}
			if p != nil {
				why := reasonFor(info, settings, p)
				if at := addressOf(info, settings); at == "" || !strings.HasPrefix(why, at) {
					why = capital(why)
				}
				term.Say(why)
				a, err := term.Ask("Store it anyway? [y/N]: ")
				if a = strings.ToLower(strings.TrimSpace(a)); err != nil || a != "y" && a != "yes" {
					return &exitError{code: ExitError, msg: "nothing was stored"}
				}
			}
			err = kr.Set(info.ID, detect.Item{Form: chosen.Name, Settings: settings, Credential: detect.Secret(cred)})
			clear(cred)
			switch {
			case err == nil:
			case errors.Is(err, detect.ErrItemTooLarge):
				return fmt.Errorf("the credential is too large for the OS keychain. Set %s instead", formVars(info, chosen, settings))
			case errors.Is(err, detect.ErrKeychainTimeout):
				return errors.New(`the OS keychain did not answer in time, so the credential may not be stored. To check: discover connections ` + info.ID)
			case errors.Is(err, detect.ErrNoKeychain):
				return fmt.Errorf("the OS keychain cannot be used here, so nothing was stored. Set %s instead", formVars(info, chosen, settings))
			default:
				return errors.New("the OS keychain would not take the credential, so nothing was stored")
			}
			stdout := cmd.OutOrStdout()
			switch {
			case p != nil:
				fmt.Fprintln(stdout, "It is stored in the OS keychain. To try it again: discover connections "+info.ID)
			case keyless && spec.Ambient != "":
				fmt.Fprintln(stdout, "It works with the "+spec.Ambient+". The settings are stored in the OS keychain.")
			default:
				fmt.Fprintln(stdout, serviceName(info)+" took this credential. It is stored in the OS keychain.")
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&formName, "form", "", "use the credential form called `NAME`")
	return cmd
}

// withVariables adds the settings that connect does not ask for and that a run would
// take from variables, such as the tenant of a trace store.
func withVariables(info connector.Info, settings map[string]string, getenv func(string) (string, bool)) map[string]string {
	all := maps.Clone(settings)
	for _, f := range info.Spec.Settings {
		if _, typed := all[f.Name]; typed || getenv == nil {
			continue
		}
		if v, ok := getenv(detect.VarName(info.ID, f.Name)); ok && strings.TrimSpace(v) != "" {
			all[f.Name] = strings.TrimSpace(v)
		}
	}
	return all
}

// newDisconnectCommand removes a stored credential. It accepts any valid id,
// so an item left by a removed connector can still go.
func newDisconnectCommand(d deps) *cobra.Command {
	return &cobra.Command{
		Use:   "disconnect ID",
		Short: "Remove the credential of a source from the OS keychain",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id := args[0]
			if !connector.ValidID(id) {
				return errors.New("that is not a source name")
			}
			reg, err := d.registry()
			if err != nil {
				return err
			}
			_, known := reg.Get(id)
			kr := d.keyring(true)
			if ok, why := kr.Available(); !ok {
				return fmt.Errorf("the OS keychain cannot be used here (%s), so nothing was removed", why)
			}
			out := cmd.OutOrStdout()
			switch err := kr.Delete(id); {
			case err == nil:
				if known {
					fmt.Fprintf(out, "Removed the %s credential from the OS keychain. A credential in %s* variables or a CLI session is still used; pass --skip %s to leave it out of a run.\n", id, detect.VarPrefix(id), id)
				} else {
					fmt.Fprintln(out, "Removed the credential stored under that name.")
				}
			case errors.Is(err, detect.ErrNotStored):
				if known {
					fmt.Fprintf(out, "No credential is stored for %s.\n", id)
				} else {
					fmt.Fprintln(out, "No credential is stored under that name.")
				}
			case errors.Is(err, detect.ErrKeychainTimeout):
				return errors.New(`the OS keychain did not answer in time, so the credential may still be stored. Run "discover disconnect" again`)
			default:
				return errors.New("the OS keychain would not remove the credential")
			}
			return nil
		},
	}
}

func unknownSource(reg *connector.Registry) string {
	ids := reg.IDs()
	if len(ids) == 0 {
		return "there is no source with that name. No connectors are built into this version."
	}
	return "there is no source with that name. Known sources: " + strings.Join(ids, ", ")
}

func formByName(spec connector.Spec, name string) (connector.CredentialForm, bool) {
	for _, f := range spec.Credentials {
		if f.Name == name {
			return f, true
		}
	}
	return connector.CredentialForm{}, false
}

func formNames(spec connector.Spec) string {
	names := make([]string, len(spec.Credentials))
	for i, f := range spec.Credentials {
		names[i] = f.Name
	}
	return strings.Join(names, ", ")
}

func unknownForm(info connector.Info) error {
	return fmt.Errorf("%s has no credential form with that name. Forms: %s", info.ID, formNames(info.Spec))
}

// formVars names the variables that give what connect would store. A source
// that can do without a key is set up by its settings, and the key's variables
// are named too: the settings alone would run it as another identity. settings are what
// was typed.
func formVars(info connector.Info, form connector.CredentialForm, settings map[string]string) string {
	if info.Spec.Ambient == "" {
		return detect.FormVars(info.ID, info.Spec, form, settings)
	}
	vars := make([]string, len(form.Fields))
	for i, f := range form.Fields {
		vars[i] = detect.VarName(info.ID, f.Name)
	}
	return detect.RequiredVars(info.ID, info.Spec) + ", and to use a key " + strings.Join(vars, " and ") + ","
}

func askForm(term detect.Terminal, info connector.Info) (connector.CredentialForm, error) {
	forms := formNames(info.Spec)
	first := info.Spec.Credentials[0].Name
	term.Say(info.Name + " takes one of these credentials: " + forms + ".")
	a, err := term.Ask("Which one? [" + first + "]: ")
	if err != nil {
		return connector.CredentialForm{}, errors.New(nothingStored)
	}
	if a = strings.TrimSpace(a); a == "" {
		a = first
	}
	f, ok := formByName(info.Spec, a)
	if !ok {
		return connector.CredentialForm{}, unknownForm(info)
	}
	return f, nil
}

// settingsToAsk lists, in Spec order, the required settings, the form's
// settings and the address settings, each once.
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
