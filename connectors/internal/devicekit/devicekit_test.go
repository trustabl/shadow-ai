package devicekit

import (
	"slices"
	"strings"
	"testing"

	"github.com/trustabl/shadow-ai/connector/connectortest"
	"github.com/trustabl/shadow-ai/schema"
	"github.com/trustabl/shadow-ai/signatures"
)

func TestName(t *testing.T) {
	tests := []struct {
		name string
		raws []string
		want string
		ok   bool
	}{
		{"fqdn", []string{"Mac-0142.corp.test."}, "mac-0142.corp.test", true},
		{"second name", []string{"", "SRV-0012"}, "srv-0012", true},
		{"cleaned first name before the second", []string{"bad name!", "Dana's Mac"}, "bad-name-", true},
		{"leading dashes cut", []string{"  ", "--Win 0077"}, "win-0077", true},
		{"none", nil, "", false},
	}
	for _, tc := range tests {
		got, ok := Name(tc.raws...)
		if got != tc.want || ok != tc.ok {
			t.Errorf("%s: Name = %q, %v; want %q, %v", tc.name, got, ok, tc.want, tc.ok)
		}
	}
	if got, ok := Name(strings.Repeat("a", 300)); ok {
		if len(got) > 253 {
			t.Errorf("long name is %d bytes", len(got))
		}
		if _, valid := schema.ParseKey("device-name:" + got); !valid {
			t.Errorf("long name %q is not a valid key", got)
		}
	}
}

func TestKeys(t *testing.T) {
	b, err := signatures.Embedded()
	if err != nil {
		t.Fatal(err)
	}
	const serial = "device-serial:fbf6bd81298995a363f1418b2941bb4c995696c93f3a27e2cb83d7703b030927"
	const uuid = "device-uuid:da64b0898de3cfd2c7d08e7cdfdd073f8aaf7ad6926587dc0d6c75b35839f10b"
	for raw, want := range map[string]string{
		" C02ABC123XYZ\n": serial, "c02abc123xyz": serial, "  ": "", "To be filled by O.E.M.": "", "0": "",
	} {
		if got := SerialKey(b, raw); got != want {
			t.Errorf("SerialKey(%q) = %q, want %q", raw, got, want)
		}
	}
	for raw, want := range map[string]string{
		"4C4C4544-0035-4B10-8044-B2C04F4E4D32": uuid, "4c4c4544-0035-4b10-8044-b2c04f4e4d32 ": uuid, "": "",
		"00000000-0000-0000-0000-000000000000": "", "FFFFFFFF-FFFF-FFFF-FFFF-FFFFFFFFFFFF": "",
	} {
		if got := UUIDKey(b, raw); got != want {
			t.Errorf("UUIDKey(%q) = %q, want %q", raw, got, want)
		}
	}
	got := Keys(uuid, "device-name:mac-0142", "", serial, uuid)
	if want := []string{"device-name:mac-0142", serial, uuid}; !slices.Equal(got, want) {
		t.Errorf("Keys = %v, want %v", got, want)
	}
}

func TestOSVersion(t *testing.T) {
	for in, want := range map[string]string{
		"15.2":               "15.2",
		"macOS 14.5.0":       "14.5.0",
		"Ubuntu 24.04.1 LTS": "24.04.1",
		"Windows 11 Enterprise 23H2 10.0.22631.3880": "10.0.22631.3880",
		"Debian GNU/Linux 12":                        "12",
		"":                                           "",
	} {
		if got := OSVersion(in); got != want {
			t.Errorf("OSVersion(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestObservedAt(t *testing.T) {
	now := connectortest.Now
	tests := []struct {
		raws []string
		want string
	}{
		{[]string{"2026-01-14T08:00:00.123456Z"}, "2026-01-14T08:00:00Z"},
		{[]string{"0001-01-01T00:00:00Z", "2026-01-10T00:00:00+08:00"}, "2026-01-09T16:00:00Z"},
		{[]string{"2027-01-01T00:00:00Z"}, "2026-01-15T09:30:00Z"},
		{[]string{"garbage"}, "2026-01-15T09:30:00Z"},
		{nil, "2026-01-15T09:30:00Z"},
	}
	for _, tc := range tests {
		if got := ObservedAt(now, tc.raws...); got != tc.want {
			t.Errorf("ObservedAt(%q) = %q, want %q", tc.raws, got, tc.want)
		}
	}
}
