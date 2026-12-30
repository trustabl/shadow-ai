package chromeenterprise

import "testing"

func TestPermission(t *testing.T) {
	for in, want := range map[string]string{
		"tabs":                           "tabs",
		"<all_urls>":                     "all sites",
		"*://*/*":                        "all sites",
		"https://*/*":                    "all sites",
		"https://*.corp.test/*":          "corp.test",
		"https://wiki.corp.test/a/b?c=d": "wiki.corp.test",
		"https://wiki.corp.test?c=d":     "wiki.corp.test",
		"http://localhost:3000/*":        "localhost:3000",
		"file:///home/dana/*":            "local files",
		"chrome://favicon/":              "chrome://favicon",
	} {
		if got := permission(in); got != want {
			t.Errorf("permission(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestStatus(t *testing.T) {
	for want, e := range map[string]extension{
		"installed-by-admin-policy-says-force":    {InstallType: "ADMIN", Policy: "CONFIGURED_APP_POLICY_SHOULD_FORCE"},
		"installed-normally":                      {InstallationType: "NORMAL", Policy: "CONFIGURED_APP_POLICY_NONE"},
		"loaded-unpacked-turned-off":              {InstallationType: "DEVELOPMENT", IsDisabled: true},
		"sideloaded-policy-says-block-turned-off": {InstallType: "SIDELOAD", Policy: "CONFIGURED_APP_POLICY_SHOULD_BLOCK", Disabled: true},
		"installed-several-ways":                  {InstallType: "MULTIPLE"},
		"installed-another-way":                   {InstallType: "OTHER"},
		"install-way-not-given":                   {InstallType: "INSTALLATION_TYPE_UNSPECIFIED"},
		"install-way-not-given-policy-says-block": {Policy: "CONFIGURED_APP_POLICY_SHOULD_BLOCK"},
	} {
		if got := e.status(); got != want {
			t.Errorf("status %q, want %q", got, want)
		}
	}
}

func TestBrowser(t *testing.T) {
	for in, want := range map[string]string{
		"CHANNEL_STABLE": "chrome", "CHANNEL_BETA": "chrome_beta", "CHANNEL_DEV": "chrome_dev", "CHANNEL_CANARY": "chrome_canary",
		"canary": "chrome_canary", "CHANNEL_UNSPECIFIED": "chrome", "": "chrome",
	} {
		if got := browser(in); got != want {
			t.Errorf("browser(%q) = %q, want %q", in, got, want)
		}
	}
}
