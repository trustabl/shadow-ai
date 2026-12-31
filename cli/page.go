package cli

import (
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/trustabl/shadow-ai/code"
	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/detect"
	"github.com/trustabl/shadow-ai/endpoint"
	"github.com/trustabl/shadow-ai/report"
	"github.com/trustabl/shadow-ai/repos"
	discover "github.com/trustabl/shadow-ai/run"
	"github.com/trustabl/shadow-ai/schema"
	"github.com/trustabl/shadow-ai/signatures"
)

// pageFacts are what the run knows that the HTML report shows and the report
// does not hold.
type pageFacts struct {
	res     *discover.Result
	plan    *detect.Plan
	catalog []connector.Info
	bundle  *signatures.Bundle
	env     *endpoint.Env // the machine scanned, nil when none was
	took    time.Duration
	push    string                   // the push address, empty when the run does not push
	leftOut func(scan string) string // why a flag left a built-in scan out, or empty
	// powershell says whether the page gives its commands for PowerShell.
	powershell bool
}

// onPowerShell reports whether a command on m is typed into PowerShell: on Windows, unless
// this one came from Git Bash or another MSYS2 shell, which sets MSYSTEM.
func onPowerShell(m detect.Machine) bool {
	msystem := ""
	if m.Getenv != nil {
		msystem, _ = m.Getenv("MSYSTEM")
	}
	return m.GOOS == "windows" && msystem == ""
}

// page gathers the page data of the HTML report.
func (f pageFacts) page() report.Page {
	p := report.Page{
		Took:           f.took,
		RunBy:          f.runBy(),
		PowerShell:     f.powershell,
		Sources:        map[string]report.PageSource{},
		Names:          namesOf(f.res.Report, f.res.Setups, f.bundle),
		BlockingEvents: blockingEvents(f.res.Report, f.bundle),
		DeviceAliases:  f.res.DeviceAliases,
		Apps:           f.res.Apps,
		Setups:         f.res.Setups,
		SetupsNoName:   f.res.SetupsNoName,
	}
	if f.res.Code != nil {
		p.Repos = len(f.res.Code.Repos)
	}
	if f.push != "" {
		p.Push = &report.PagePush{To: pushHost(f.push), Outcome: report.PushSending}
	}
	detected := map[string]*detect.Source{}
	if f.plan != nil {
		for i := range f.plan.Sources {
			detected[f.plan.Sources[i].ID] = &f.plan.Sources[i]
		}
	}
	passes := map[string]time.Duration{}
	counts := map[string][]connector.Count{}
	for _, pass := range f.res.Passes {
		passes[pass.ID] += pass.Duration
		if pass.Output != nil && len(pass.Output.Counts) > 0 {
			counts[pass.ID] = pass.Output.Counts
		}
	}
	if f.res.Code != nil && f.res.Code.InTests() > 0 {
		counts[code.ConnectorID] = []connector.Count{{What: repos.CountInTests, N: f.res.Code.InTests()}}
	}
	for _, entry := range f.res.Report.Sources {
		info := infoFor(f.catalog, entry.ID)
		ps := report.PageSource{Name: info.Name, Counts: counts[entry.ID], Standing: slices.Concat(info.Gaps, info.SideGaps)}
		if ps.Name == "" {
			ps.Name = entry.ID
		}
		switch {
		case entry.ID == "endpoint" || entry.ID == code.ConnectorID:
			ps.Origin = report.OriginBuiltIn
			ps.Took, ps.Timed = f.res.Took[entry.ID]
			if entry.Status == "skipped" {
				ps.LeftOut = f.leftOut(entry.ID)
			}
		default:
			if d, ok := passes[entry.ID]; ok && entry.Status != "skipped" {
				ps.Took, ps.Timed = d, true
			}
			src := detected[entry.ID]
			if src != nil && entry.Status != "skipped" {
				ps.Origin = string(src.Origin)
				ps.Where = whereOf(info, src.Settings)
			}
			if src != nil && src.Status == detect.StatusLeftOut && entry.Status == "skipped" {
				ps.LeftOut = src.Why
			}
			switch {
			case src != nil && src.Status == detect.StatusNotAllowed:
				ps.Setup = src.Why + "."
			case entry.Status == "skipped" || entry.Status == connector.StatusNotConnected:
				ps.Setup = roleSetup(info)
				switch {
				case ps.Setup != "":
				case src != nil && src.Locked:
					ps.Setup = sentence(whyNot(*src))
				case src != nil && src.Status == detect.StatusIncomplete && (src.Unusable || len(info.Spec.Ways) > 0):
					ps.Setup = sentence(src.Why)
				case len(info.Spec.Ways) > 0:
					// The page has a command of its own for a source with one thing to set.
					ps.Setup = settingsSetup(info)
				case f.plan != nil && !f.plan.Keychain:
					ps.Setup = variableSetup(info)
				}
			}
		}
		p.Sources[entry.ID] = ps
	}
	return p
}

// runBy is who ran the command: the address the machine scan found for the
// home that ran it, or else that home's account.
func (f pageFacts) runBy() string {
	if f.env == nil || f.res.Machine == nil {
		return ""
	}
	cur := f.env.Current
	for _, home := range f.res.Machine.Homes {
		if home.Path == cur.Path && home.Owner.Person != "" {
			return home.Owner.Person
		}
	}
	return cur.Account
}

// sentence is a reason as a sentence of its own.
func sentence(why string) string {
	if why == "" {
		return ""
	}
	return strings.TrimSuffix(capital(why), ".") + "."
}

// capital starts a text with a capital letter.
func capital(s string) string {
	if s == "" {
		return ""
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// variableSetup says how to set up a source where the OS keychain cannot be
// used, so connect cannot store its credential. It is empty for a source that
// takes no credential, and for a repo host, which --org sets up.
func variableSetup(info connector.Info) string {
	switch {
	case len(info.Spec.Credentials) == 0 || info.Category == connector.CategoryCode:
		return ""
	case info.Spec.Ambient != "":
		return ambientSetup(info)
	}
	return "The OS keychain cannot be used here, so set " + detect.FormVars(info.ID, info.Spec, info.Spec.Credentials[0], nil) + "."
}

func infoFor(catalog []connector.Info, id string) connector.Info {
	for _, info := range catalog {
		if info.ID == id {
			return info
		}
	}
	return connector.Info{ID: id}
}

// whereOf is where a source's credential is sent, from its address
// settings: a domain, a tenant or a region as given, and an address's host.
// Any other value is left out, such as a file path, a query or a user name,
// so the page holds no local path and never a credential.
func whereOf(info connector.Info, settings map[string]string) string {
	var out []string
	for _, name := range info.Spec.AddressSettings {
		v := strings.TrimSpace(settings[name])
		if u, err := url.Parse(v); err == nil && (u.Scheme == "http" || u.Scheme == "https") {
			v = u.Host
		} else if !plainName.MatchString(v) {
			continue
		}
		if v != "" && !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	return strings.Join(out, ", ")
}

// plainName is a domain, tenant, region or host name as a setting gives it:
// letters, digits, dots, hyphens and underscores.
var plainName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,252}$`)

// pushHost is the host of a push address, with no path and no credential.
func pushHost(address string) string {
	u, err := url.Parse(address)
	if err != nil || u.Host == "" {
		return ""
	}
	return u.Host
}

// namesOf gives the display name of each signature id the report holds: a
// setup's coding agent, a part's coding agent, a hook's program, a control's
// mechanism.
func namesOf(r *schema.Report, setups []report.PageSetup, b *signatures.Bundle) map[string]string {
	if r == nil || b == nil {
		return nil
	}
	want := map[string]bool{}
	for _, s := range r.Setups {
		want[s.Client] = true
	}
	for _, s := range setups {
		want[s.Client] = true
	}
	for _, o := range r.Observations {
		if o.Kind != schema.KindPart && o.Kind != schema.KindControl {
			continue
		}
		for _, k := range []string{"client", "program", "mechanism"} {
			if v, ok := o.Attributes[k].(string); ok && v != "" {
				want[v] = true
			}
		}
	}
	names := map[string]string{}
	for _, p := range b.Products {
		if want[p.ID] && p.Name != "" {
			names[p.ID] = p.Name
		}
	}
	for _, p := range b.EnforcementPrograms {
		if want[p.ID] && p.Name != "" {
			names[p.ID] = p.Name
		}
	}
	return names
}

// blockingEvents gives, for each coding agent whose parts the report holds, the
// hook events that can stop a call.
func blockingEvents(r *schema.Report, b *signatures.Bundle) map[string][]string {
	if r == nil || b == nil {
		return nil
	}
	events := map[string][]string{}
	for _, o := range r.Observations {
		client, _ := o.Attributes["client"].(string)
		if o.Kind != schema.KindPart || client == "" || events[client] != nil {
			continue
		}
		if p, ok := b.ProductByID(client); ok && len(p.BlockingHookEvents) > 0 {
			events[client] = p.BlockingHookEvents
		}
	}
	return events
}
