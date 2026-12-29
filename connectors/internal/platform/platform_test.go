package platform

import (
	"errors"
	"fmt"
	"net/url"
	"reflect"
	"strings"
	"testing"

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

func TestRecord(t *testing.T) {
	got, left := Record("litellm", "agt-1", "llm.corp.test", map[string][]string{
		"connectors": {"mcp:github", "model:two words", "mcp:github"}, "tools": {"create issue"}, "knowledge": nil,
	})
	want := schema.Evidence{"kind": "platform_record", "platform": "litellm", "agent_id": "agt-1", "environment": "llm.corp.test",
		"connectors": []string{"mcp:github"}, "tools": []string{"create issue"}}
	if left != 1 || !reflect.DeepEqual(got, want) {
		t.Errorf("Record = %v, %d left out", got, left)
	}
	if got, left = Record("litellm", "agt-1", "two words", nil); left != 1 || got["environment"] != nil {
		t.Errorf("an odd environment: %v, %d left out", got, left)
	}
}
