package platform

import (
	"errors"
	"fmt"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connector/connectortest"
	"github.com/trustabl/shadow-ai/schema"
)

func TestGapReason(t *testing.T) {
	cases := []struct {
		err  error
		want string
	}{
		{fmt.Errorf("listing: %w", connector.ErrBudgetSpent), connector.CodeBudgetSpent},
		{&connector.APIError{Status: 403}, connector.CodeMissingPermission},
		{fmt.Errorf("reading: %w", &connector.APIError{Status: 401}), connector.CodeCredentialRefused},
		{connector.Problemf(connector.CodeUnreachable, "down"), connector.CodeUnreachable},
		{errors.New("something"), connector.CodeProviderError},
		{nil, connector.CodePartial},
	}
	for _, tc := range cases {
		if got := GapReason(tc.err); got != tc.want {
			t.Errorf("GapReason(%v) = %q, want %q", tc.err, got, tc.want)
		}
	}
}

func TestPlainAllowed(t *testing.T) {
	if !PlainAllowed(connectortest.Client()) {
		t.Error("a test client sends plain http")
	}
	if PlainAllowed(connector.NewClient(connector.ClientOptions{})) {
		t.Error("a default client does not send plain http")
	}
	if PlainAllowed(nil) {
		t.Error("no client allows nothing")
	}
}

func TestCheckURL(t *testing.T) {
	good := []string{"https://server.corp.test", "http://127.0.0.1:8080/prefix"}
	for _, v := range good {
		if why := CheckURL(v); why != "" {
			t.Errorf("CheckURL(%q) = %q, want none", v, why)
		}
	}
	bad := []string{
		"server.corp.test",
		"ftp://server.corp.test",
		"https://u:p@server.corp.test",
		"https://server.corp.test/?a=1",
		"https://server.corp.test/#x",
		"https://",
		"https://server.corp.test/a b",
	}
	for _, v := range bad {
		why := CheckURL(v)
		if why == "" {
			t.Errorf("CheckURL(%q) gave no reason", v)
		}
		if strings.Contains(why, v) {
			t.Errorf("CheckURL(%q) repeats its input: %q", v, why)
		}
	}
	// A host with its port is the likeliest slip, and no URL at all.
	for _, v := range []string{"server.corp.test", "server.corp.test:6443", "10.0.0.1:6443"} {
		if why := CheckURL(v); why != "must start with https://" {
			t.Errorf("CheckURL(%q) = %q", v, why)
		}
	}
}

func TestCheckToken(t *testing.T) {
	if why := CheckToken("abcDEF123+/="); why != "" {
		t.Errorf("CheckToken good = %q", why)
	}
	bad := []string{"two words", "line\nbreak", strings.Repeat("a", 4097)}
	for _, v := range bad {
		why := CheckToken(v)
		if why == "" {
			t.Errorf("CheckToken(%.10q) gave no reason", v)
		}
		if strings.Contains(why, v) {
			t.Errorf("CheckToken(%.10q) repeats its input", v)
		}
	}
}

func TestInstance(t *testing.T) {
	for address, want := range map[string]string{
		"https://Server.corp.test":            "server.corp.test",
		"https://server.corp.test:8443/":      "server.corp.test:8443",
		"https://server.corp.test/One/two///": "server.corp.test/one/two",
	} {
		base, err := url.Parse(address)
		if err != nil {
			t.Fatal(err)
		}
		if got := Instance(base); got != want {
			t.Errorf("Instance(%q) = %q, want %q", address, got, want)
		}
	}
}

func TestPlace(t *testing.T) {
	for _, tc := range []struct {
		names []string
		want  string
	}{
		{nil, "gw.corp.test"},
		{[]string{"", "  ", "&"}, "gw.corp.test"},
		{[]string{"platform", "t-1"}, "gw.corp.test/platform"},
		{[]string{"Data  Platform (EMEA)", "t-1"}, "gw.corp.test/Data-Platform-EMEA"},
		{[]string{"Dana's Team", "t-1"}, "gw.corp.test/Dana-s-Team"},
		{[]string{"../../etc", "t-1"}, "gw.corp.test/..-..-etc"},
		{[]string{"Équipe données", "t-1"}, "gw.corp.test/t-1"},
		{[]string{strings.Repeat("x", 200), "t-1"}, "gw.corp.test/t-1"},
	} {
		if got := Place("gw.corp.test", tc.names...); got != tc.want {
			t.Errorf("Place(%q) = %q, want %q", tc.names, got, tc.want)
		}
	}
}

func TestRecord(t *testing.T) {
	now := time.Date(2026, 1, 15, 9, 30, 0, 0, time.FixedZone("", 3600))
	got, left, ok := Record("litellm", "llm.corp.test", "agt-1", "llm.corp.test/ops", now, map[string][]string{
		"connectors": {"mcp:github", "model:two words", "mcp:github"}, "tools": {"create issue"}, "knowledge": nil,
	})
	want := schema.Observation{
		Source: "platform:litellm", ObservedAt: "2026-01-15T08:30:00Z", Fingerprint: "platform:litellm:llm.corp.test/agt-1",
		Evidence: schema.Evidence{"kind": "platform_record", "platform": "litellm", "agent_id": "agt-1", "environment": "llm.corp.test/ops",
			"connectors": []string{"mcp:github"}, "tools": []string{"create issue"}},
		Keys: []string{"platform:litellm:llm.corp.test/agt-1"},
	}
	if !ok || left != 1 || !reflect.DeepEqual(got, want) {
		t.Errorf("Record = %+v, %d left out, %t", got, left, ok)
	}
	if got, left, ok = Record("litellm", "llm.corp.test", "agt-1", "two words", now, nil); !ok || left != 1 || got.Evidence["environment"] != nil {
		t.Errorf("an odd place: %v, %d left out, %t", got, left, ok)
	}
	if _, left, ok = Record("litellm", "llm.corp.test", "two words", "llm.corp.test", now, nil); ok || left != 1 {
		t.Errorf("an odd id: %d left out, %t", left, ok)
	}
}

func TestListed(t *testing.T) {
	var out connector.Output
	if !Listed(&out, "whole", 3, "", nil) || out.Read != 4 || len(out.Gaps) != 0 {
		t.Errorf("a whole listing: %+v", out)
	}
	if Listed(&out, "cut", 2, connector.CodePartial, nil) || Listed(&out, "refused", 1, connector.CodePartial, &connector.APIError{Status: 403}) {
		t.Error("a listing that was not read in full counts as whole")
	}
	want := []connector.Gap{{Name: "cut", Reason: connector.CodePartial}, {Name: "refused", Reason: connector.CodeMissingPermission}}
	if out.Read != 7 || !reflect.DeepEqual(out.Gaps, want) {
		t.Errorf("Read %d, gaps %+v", out.Read, out.Gaps)
	}
}
