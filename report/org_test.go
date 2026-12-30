package report

import "testing"

// A company's own domain is the company. A mail provider's and a code host's no-reply
// address are not, or the page would tell people to read agents.<provider>.
func TestOrgOf(t *testing.T) {
	for _, domain := range []string{"corp.test", "eng.corp.test", "corp.co.uk", "outlook.corp.test", "live.corp.com", "live.cloud", "corp.mail.ru", "notgmail.com", "noreplies.test"} {
		if got := orgOf("dana@" + domain); got != domain {
			t.Errorf("orgOf an address at %s = %q, want the domain", domain, got)
		}
	}
	for _, domain := range []string{"gmail.com", "Gmail.com", "outlook.com", "hotmail.co.uk", "yahoo.com.br", "live.fr", "gmx.net", "icloud.com", "proton.me", "qq.com",
		"users.noreply.github.com", "users.noreply.gitlab.com", "noreply.codeberg.org", "no-reply.corp.test"} {
		if got := orgOf("dana@" + domain); got != "" {
			t.Errorf("orgOf an address at %s = %q, want none", domain, got)
		}
	}
	for _, runBy := range []string{"", "dana", "dana@localhost"} {
		if got := orgOf(runBy); got != "" {
			t.Errorf("orgOf(%q) = %q, want none", runBy, got)
		}
	}
}
