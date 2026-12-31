package cli

import (
	"cmp"
	"maps"
	"net/url"
	"strings"
	"time"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/signatures"
)

// clientOptions are what every client of a command starts from.
func (d deps) clientOptions() connector.ClientOptions {
	if d.client != nil {
		return *d.client
	}
	return connector.ClientOptions{}
}

// trialRunner tries credentials (connector.Runner.Try) as a run would read with them.
func trialRunner(d deps, b *signatures.Bundle, now func() time.Time) *connector.Runner {
	return &connector.Runner{Client: d.clientOptions(), Endpoints: d.endpoints, Signatures: b, Now: now}
}

// jobFor is the job of a trial, with copies of its own: a trial clears its credential.
func jobFor(c connector.Connector, settings, credential map[string]string) connector.Job {
	return connector.Job{Connector: c, Settings: maps.Clone(settings), Credential: maps.Clone(credential)}
}

const notConnected = "not connected"

// resultOf is how a credential did, in a word or two. A nil p means that it works, and
// access is then what it may do besides reading, where that is known.
func resultOf(p *connector.Problem, access connector.Access) string {
	if p == nil {
		if can := mayAlso(access); can != "" {
			return "works, " + can
		}
		return "works"
	}
	switch p.Code {
	case connector.CodeCredentialRefused:
		return "refused"
	case connector.CodeMissingPermission:
		return "no permission"
	case connector.CodeNotLicensed:
		return "not licensed"
	case connector.CodeUnreachable, connector.CodeTimeout:
		return "no answer"
	case connector.CodeRateLimited:
		return "busy"
	case connector.CodeNotConnected:
		return notConnected
	}
	return "failed"
}

// mayAlso says what a credential may do besides reading, or "" when that is nothing or
// not known.
func mayAlso(access connector.Access) string {
	switch access {
	case connector.AccessWrite:
		return "can change data"
	case connector.AccessAdmin:
		return "has admin rights"
	}
	return ""
}

// reasonFor says why a credential did not work, and what to check. A Problem's message is
// safe to show: a source that has words of its own is quoted, and the words that every
// service shares name this one.
func reasonFor(info connector.Info, settings map[string]string, p *connector.Problem) string {
	name := serviceName(info)
	// These messages say no more than the code does.
	vague := p.Message == "nothing could be read"
	plain := vague || strings.HasPrefix(p.Message, "the provider ") || strings.HasPrefix(p.Message, "the pass ")
	own := p.Message
	if rest, ok := strings.CutPrefix(own, "the provider"); ok {
		own = name + rest
	} else if vague {
		own = name + " gave no answer that Discover can read"
	}
	own = strings.TrimSuffix(own, ".") + "."
	check := "Check that this machine can reach it."
	at := addressOf(info, settings)
	if at != "" {
		check = "Check the address, and that this machine can reach it."
	}
	switch p.Code {
	case connector.CodeCredentialRefused:
		if plain {
			return name + " refused this credential. It may have expired or been revoked."
		}
	case connector.CodeUnreachable, connector.CodeTimeout:
		if plain {
			return cmp.Or(at, name) + " did not answer. " + check
		}
		if strings.HasPrefix(p.Message, "the provider's ") {
			return own + " " + check
		}
	case connector.CodeMissingPermission, connector.CodeNotLicensed:
		switch {
		case !plain:
		case p.Code == connector.CodeNotLicensed:
			own = "the plan of this account does not include what Discover asks for."
		default:
			own = "this credential may not read what Discover asks for."
		}
		return own + " What it needs: " + docsFile(currentBuildInfo().Version, docsPage(info.ID))
	case connector.CodeRateLimited:
		if vague {
			own = name + " asked to slow down."
		}
		return own + " Try again later."
	}
	return own
}

// serviceName is who answers for a source: its name without the words for what is read
// there.
func serviceName(info connector.Info) string {
	for _, what := range []string{" organization repos", " group repos", " workspace repos"} {
		if name, ok := strings.CutSuffix(info.Name, what); ok {
			return name
		}
	}
	return info.Name
}

// addressOf is the server that a source's settings name: its scheme and host, or a domain
// as it was given. It is "" for a service that has one address for everybody, and for a
// setting that names no server, such as a tenant.
func addressOf(info connector.Info, settings map[string]string) string {
	for _, name := range info.Spec.AddressSettings {
		v := strings.TrimSpace(settings[name])
		if u, err := url.Parse(v); err == nil && u.Host != "" && (u.Scheme == "http" || u.Scheme == "https") {
			return u.Scheme + "://" + u.Host
		}
		if name == "domain" && plainName.MatchString(v) {
			return v
		}
	}
	return ""
}
