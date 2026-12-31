package schema

import (
	"strings"
	"testing"
)

// goodKeys is one acceptable key of every form.
func goodKeys() map[string]string {
	return map[string]string{
		KeyEmail:         "email:dana@corp.test",
		KeyDisplayName:   "display-name:" + strings.Repeat("ab", 32),
		KeyDeviceSerial:  "device-serial:" + strings.Repeat("cd", 32),
		KeyDeviceUUID:    "device-uuid:" + strings.Repeat("ef", 32),
		KeyDeviceMDM:     "device-mdm:jamf:1234",
		KeyDeviceName:    "device-name:lp-0142",
		KeySig:           "sig:claude-code@dev_0123456789abcdef",
		KeyProcessName:   "process-name:claude",
		KeyOAuth:         "oauth:0oa19bntll839dKi6698:dana@corp.test",
		KeyOAuthClient:   "oauth-client:okta:0oa19bntll839dKi6698",
		KeyEntraObject:   "entra-object:1b7313c4-05d0-4a08-88e3-7b76c003a0a2",
		KeyEntraApp:      "entra-app:00001111-aaaa-2222-bbbb-3333cccc4444",
		KeyARN:           "arn:aws:iam::123456789012:role/agent-runner",
		KeyResource:      "resource:github:repo-7731",
		KeyPlatform:      "platform:copilot-studio:cr123_supportAgent",
		KeyRepo:          "repo:github.com/acme/agents:src/agents/support.py#agt_1a2b3c4d",
		KeyRepoCandidate: "repo:github.com/acme/agents",
		KeyImage:         "image:sha256:" + strings.Repeat("9f", 32),
		KeyCred:          "cred:github:tok-7731",
		KeyGrant:         "grant:okta:gr-7731",
	}
}

func TestParseKey(t *testing.T) {
	for form, key := range goodKeys() {
		got, ok := ParseKey(key)
		assertTrue(t, ok, key)
		assertEqual(t, form, got, key)
	}

	bad := map[string]string{
		"an uppercase email":               "email:Dana@corp.test",
		"a short digest":                   "device-serial:" + strings.Repeat("ab", 31),
		"a serial that is not hex":         "device-serial:C02XK1ABJG5H",
		"a name that is not hashed":        "display-name:Dana Reyes",
		"a doubled arn":                    "arn:arn:aws:iam::123456789012:role/x",
		"an arn in another partition word": "arn:azure:iam::123456789012:role/x",
		"a capital in a repo host":         "repo:GitHub.com/acme/agents",
		"a repo with .git":                 "repo:github.com/acme/agents.git",
		"a repo key with no agent id":      "repo:github.com/acme/agents:src/a.py",
		"an empty part":                    "device-mdm::1234",
		"an empty value":                   "email:",
		"no colon":                         "email",
		"an unknown form":                  "serial:C02XK1ABJG5H",
		"sig with a bad device id":         "sig:claude-code@dev_xyz",
		"sig with no device id":            "sig:claude-code",
		"a guid in capitals":               "entra-app:00001111-AAAA-2222-BBBB-3333CCCC4444",
		"an image that is not a digest":    "image:registry.corp.test/agents/support:1.2.3",
		"a platform with no id":            "platform:copilot-studio",
		"an oauth key with a bad address":  "oauth:0oa19bntll839dKi6698:Dana",
		"a credential in a key":            "cred:github:" + "ghp" + "_AbCdEfGhIjKlMnOpQrStUvWxYz0123456789",
		"a key over 1,024 bytes":           "repo:github.com/acme/agents:" + strings.Repeat("a", 997),
		"a repo path that climbs":          "repo:github.com/acme/agents:../x#y",
	}
	assertEqual(t, 1025, len(bad["a key over 1,024 bytes"]), "the long key is 1,025 bytes")
	for name, key := range bad {
		form, ok := ParseKey(key)
		assertFalse(t, ok, name)
		assertEqual(t, "", form, name)
	}
}

func TestIsAgentKeyForm(t *testing.T) {
	for _, form := range []string{KeySig, KeyProcessName, KeyOAuth, KeyOAuthClient, KeyEntraObject, KeyEntraApp, KeyARN, KeyResource, KeyPlatform, KeyRepo, KeyImage} {
		assertTrue(t, IsAgentKeyForm(form), form)
	}
	for _, form := range []string{KeyEmail, KeyDisplayName, KeyDeviceSerial, KeyDeviceUUID, KeyDeviceMDM, KeyDeviceName, KeyRepoCandidate, KeyCred, KeyGrant, "nonsense"} {
		assertFalse(t, IsAgentKeyForm(form), form)
	}
}

func TestPrimaryKey(t *testing.T) {
	keys := goodKeys()
	got, ok := PrimaryKey([]string{keys[KeyOAuth], keys[KeySig], keys[KeyRepo], keys[KeyEntraApp], keys[KeyEmail]})
	assertTrue(t, ok)
	assertEqual(t, keys[KeyRepo], got, "repo ranks first")

	got, _ = PrimaryKey([]string{keys[KeyOAuth], keys[KeySig], keys[KeyPlatform], keys[KeyEntraApp]})
	assertEqual(t, keys[KeyEntraApp], got, "entra-app beats platform, sig and oauth")

	got, _ = PrimaryKey([]string{keys[KeyOAuth], keys[KeySig]})
	assertEqual(t, keys[KeySig], got, "sig beats oauth")

	got, _ = PrimaryKey([]string{keys[KeyOAuth]})
	assertEqual(t, keys[KeyOAuth], got)

	// platform, arn and resource share a rank: the smallest key wins.
	got, _ = PrimaryKey([]string{keys[KeyResource], keys[KeyPlatform], keys[KeyARN]})
	assertEqual(t, keys[KeyARN], got, "ties go to the smallest key in byte order")
	got, _ = PrimaryKey([]string{keys[KeyPlatform], keys[KeyResource]})
	assertEqual(t, keys[KeyPlatform], got)

	two := []string{"repo:github.com/acme/zeta:a.py#x", "repo:github.com/acme/alpha:a.py#x"}
	got, _ = PrimaryKey(two)
	assertEqual(t, "repo:github.com/acme/alpha:a.py#x", got)

	// Keys that do not parse never rank.
	got, ok = PrimaryKey([]string{"repo:GitHub.com/acme/x:a.py", keys[KeyOAuth]})
	assertTrue(t, ok)
	assertEqual(t, keys[KeyOAuth], got)

	// Forms with no rank give nothing.
	for _, none := range [][]string{nil, {keys[KeyEmail], keys[KeyProcessName], keys[KeyImage], keys[KeyOAuthClient], keys[KeyRepoCandidate]}} {
		got, ok = PrimaryKey(none)
		assertFalse(t, ok)
		assertEqual(t, "", got)
	}
}

func TestAgentID(t *testing.T) {
	assertEqual(t, "dsc_dca78e0eb9e72357", AgentID("repo:github.com/acme/agents:src/agents/support.py#agt_1a2b3c4d"))
	assertEqual(t, "dev_6903ccd7703c19f5", DeviceID("device-name:lp-0142"))
	assertNotEqual(t, AgentID("x"), DeviceID("x"), "the prefix is part of what is hashed")
}

// A gap passes version 1's rule, which has no room for a colon, and a Console
// that reads version 1 refuses a whole report over one bad gap.
func TestGaps_PassV1GapRule(t *testing.T) {
	gaps := []string{GapSignaturesStale, GapSkippedSpecialFile, GapSkippedPlaceholder, GapSkippedCap, GapScanDeadline, GapNoFullDiskAccess, GapReadDenied("home")}
	for form := range goodKeys() {
		gaps = append(gaps, GapKeyConflict(form))
	}
	assertTrue(t, len(gaps) <= maxNotCovered)
	for _, gap := range gaps {
		report, refused := ParseReportV1(mustJSON(t, map[string]any{
			"schema_version": "1", "collector": "endpoint-osquery", "reported_at": "2026-11-09T02:15:00Z",
			"not_covered": []any{gap}, "observations": []any{},
		}), testNow)
		assertEmpty(t, refused, gap)
		requireNotNil(t, report, gap)
		assertEqual(t, []string{gap}, *report.NotCovered)
	}
	assertEqual(t, "read_denied.home", GapReadDenied("home"))
	assertEqual(t, "key_conflict.arn", GapKeyConflict(KeyARN))
}

// TestParseKey_RefusesACredential plants a marked credential in each key form
// that holds free text. None of them may become a key.
func TestParseKey_RefusesACredential(t *testing.T) {
	forms := map[string]func(string) string{
		KeyARN:           func(s string) string { return "arn:aws:iam::123456789012:user/" + s },
		"bare " + KeyARN: func(s string) string { return "arn:aws:iam::123456789012:" + s },
		KeyResource:      func(s string) string { return "resource:aws:" + s },
		KeyCred:          func(s string) string { return "cred:github:" + s },
		KeyGrant:         func(s string) string { return "grant:okta:" + s },
		KeyDeviceMDM:     func(s string) string { return "device-mdm:jamf:" + s },
		KeyDeviceName:    func(s string) string { return "device-name:" + s },
		KeyProcessName:   func(s string) string { return "process-name:" + s },
		KeyOAuthClient:   func(s string) string { return "oauth-client:okta:" + s },
		KeySig:           func(s string) string { return "sig:" + s + "@dev_0123456789abcdef" },
		KeyPlatform:      func(s string) string { return "platform:copilot-studio:" + s },
		KeyRepo:          func(s string) string { return "repo:github.com/acme/agents:src/a.py#" + s },
		KeyEmail:         func(s string) string { return "email:" + s },
		KeyRepoCandidate: func(s string) string { return "repo:github.com/acme/" + s },
	}
	for _, secret := range plantedSecrets {
		if !markedSecret(secret) {
			continue
		}
		for form, key := range forms {
			_, ok := ParseKey(key(secret))
			assertTrue(t, !ok, "a credential became a %s key", form)
		}
	}
}
