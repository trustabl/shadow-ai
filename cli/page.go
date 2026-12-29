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
	push    string // the push address, empty when the run does not push
}

// page gathers the page data of the HTML report.
func (f pageFacts) page() report.Page {
	p := report.Page{
		Took:    f.took,
		RunBy:   f.runBy(),
		Sources: map[string]report.PageSource{},
		Names:   namesOf(f.res.Report, f.bundle),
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
	for _, entry := range f.res.Report.Sources {
		info := infoFor(f.catalog, entry.ID)
		ps := report.PageSource{Name: info.Name, Counts: counts[entry.ID]}
		if ps.Name == "" {
			ps.Name = entry.ID
		}
		switch {
		case entry.ID == "endpoint" || entry.ID == code.ConnectorID:
			ps.Origin = report.OriginBuiltIn
			ps.Took, ps.Timed = f.res.Took[entry.ID]
		default:
			if d, ok := passes[entry.ID]; ok && entry.Status != "skipped" {
				ps.Took, ps.Timed = d, true
			}
			src := detected[entry.ID]
			if src != nil && entry.Status != "skipped" {
				ps.Origin = string(src.Origin)
				ps.Where = whereOf(info, src.Settings)
			}
			switch {
			case src != nil && src.Status == detect.StatusNotAllowed:
				ps.Setup = src.Why + "."
			case entry.Status == "skipped" || entry.Status == connector.StatusNotConnected:
				ps.Setup = roleSetup(info)
				if ps.Setup == "" && f.plan != nil && !f.plan.Keychain {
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
	return "The OS keychain cannot be used here, so set " + credentialVars(info) + "."
}

// credentialVars names the variables that give a source its credential in the
// first form it takes, the one connect names too: the settings that form
// needs, then its fields.
func credentialVars(info connector.Info) string {
	spec, form := info.Spec, info.Spec.Credentials[0]
	var names []string
	for _, f := range spec.Settings {
		if f.Required || slices.Contains(spec.FormSettings[form.Name], f.Name) {
			names = append(names, detect.VarName(info.ID, f.Name))
		}
	}
	for _, f := range form.Fields {
		if f.Required {
			names = append(names, detect.VarName(info.ID, f.Name))
		}
	}
	if last := len(names) - 1; last > 0 {
		return strings.Join(names[:last], ", ") + " and " + names[last]
	}
	return names[0]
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
// setup's coding agent, a part's coding agent, a hook's program.
func namesOf(r *schema.Report, b *signatures.Bundle) map[string]string {
	if r == nil || b == nil {
		return nil
	}
	want := map[string]bool{}
	for _, s := range r.Setups {
		want[s.Client] = true
	}
	for _, o := range r.Observations {
		if o.Kind != schema.KindPart && o.Kind != schema.KindControl {
			continue
		}
		for _, k := range []string{"client", "program"} {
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
