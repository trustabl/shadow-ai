package schema

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func TestKeepEvidenceValues(t *testing.T) {
	kept, leftOut := KeepEvidenceValues("platform_record", "tools", []string{"Send an email (V2)", "rm -rf / ; echo $HOME", "Notify the team", "Send an email (V2)"})
	if want := []string{"Notify the team", "Send an email (V2)"}; !reflect.DeepEqual(kept, want) {
		t.Errorf("kept = %v, want %v", kept, want)
	}
	if leftOut != 1 {
		t.Errorf("leftOut = %d, want 1: a repeat is not left out, a refused value is", leftOut)
	}

	kept, leftOut = KeepEvidenceValues("platform_record", "knowledge", []string{"sharepoint:corp.test", "SharePoint:Bad"})
	if want := []string{"sharepoint:corp.test"}; !reflect.DeepEqual(kept, want) {
		t.Errorf("kept = %v, want %v", kept, want)
	}
	if leftOut != 1 {
		t.Errorf("leftOut = %d, want 1", leftOut)
	}

	kept, leftOut = KeepEvidenceValues("platform_record", "nothing", []string{"x"})
	if kept != nil || leftOut != 1 {
		t.Errorf("unknown field: kept = %v, leftOut = %d, want nil and 1", kept, leftOut)
	}
	kept, leftOut = KeepEvidenceValues("no_such_kind", "tools", []string{"x", "y"})
	if kept != nil || leftOut != 2 {
		t.Errorf("unknown kind: kept = %v, leftOut = %d, want nil and 2", kept, leftOut)
	}

	token := "gh" + "p_" + strings.Repeat("Ab1", 12)
	kept, _ = KeepEvidenceValues("platform_record", "tools", []string{token})
	if kept != nil {
		t.Errorf("a credential is not a tool's name, kept = %v", kept)
	}

	endpoints := make([]string, 23)
	for i := range endpoints {
		endpoints[i] = fmt.Sprintf("jsonrpc:agent-%02d.corp.test", i)
	}
	kept, leftOut = KeepEvidenceValues("agent_card", "endpoints", endpoints)
	if len(kept) != 20 || leftOut != 3 {
		t.Errorf("endpoints: kept %d, leftOut %d, want 20 and 3", len(kept), leftOut)
	}

	many := make([]string, maxPlatformItems+3)
	for i := range many {
		many[i] = fmt.Sprintf("Tool %03d", i)
	}
	kept, leftOut = KeepEvidenceValues("platform_record", "tools", many)
	if len(kept) != maxPlatformItems || leftOut != 3 {
		t.Errorf("past the cap: kept %d, leftOut %d, want %d and 3", len(kept), leftOut, maxPlatformItems)
	}
}

// Connectors write version 2 observations, so a kind only version 2 knows must be
// found, as well as a version 1 kind.
func TestEvidenceFieldCheck_FindsBothVersions(t *testing.T) {
	if evidenceFieldCheck("platform_record", "tools") == nil {
		t.Error("a version 1 kind's list field was not found")
	}
	if evidenceFieldCheck("api_record", "provider") == nil {
		t.Error("a version 2 kind's field was not found")
	}
	if evidenceFieldCheck("api_record", "tools") != nil {
		t.Error("a field the kind does not have was found")
	}
	if evidenceFieldCheck("no_such_kind", "provider") != nil {
		t.Error("a kind the schema does not have was found")
	}
}

func TestKeepEvidenceValue(t *testing.T) {
	cases := []struct {
		kind, field, value string
		want               bool
	}{
		{"platform_record", "platform", "copilot-studio", true},
		{"platform_record", "platform", "Bad Platform!", false},
		{"platform_record", "nothing", "x", false},
		{"platform_record", "tools", "Notify the team", false},
		{"no_such_kind", "platform", "x", false},
		{"api_record", "provider", "acme", true},
		{"api_record", "provider", "ACME Corp;", false},
		{"api_record", "endpoint", "/v1/agents/{id}", true},
		{"api_record", "endpoint", "/v1/agents?x=1", false},
		{"api_record", "nothing", "acme", false},
	}
	for _, c := range cases {
		if got := KeepEvidenceValue(c.kind, c.field, c.value); got != c.want {
			t.Errorf("KeepEvidenceValue(%q, %q, %q) = %v, want %v", c.kind, c.field, c.value, got, c.want)
		}
	}
}

func TestKeepAttributeValue(t *testing.T) {
	for _, c := range []struct {
		kind, field string
		value       any
		want        bool
	}{
		{KindDevice, "device", "lp-0142", true},
		{KindDevice, "device", "a name with spaces", false},
		{KindDevice, "nothing", "x", false},
		{KindPart, "tools", []string{"Read", "Grep"}, true},
		{KindPart, "tools", "Read", false},
		{"no_such_kind", "device", "x", false},
		{KindDevice, "device", func() {}, false},
	} {
		if got := KeepAttributeValue(c.kind, c.field, c.value); got != c.want {
			t.Errorf("KeepAttributeValue(%q, %q, %T) = %v, want %v", c.kind, c.field, c.value, got, c.want)
		}
	}
}

func TestNameOr(t *testing.T) {
	cases := []struct {
		fallback string
		names    []string
		want     string
	}{
		{"id", []string{"", "HR helper", "hrHelper"}, "HR helper"},
		{"id", []string{"Bot {{name}}", "hrHelper"}, "hrHelper"},
		{"id", []string{"", "   "}, "id"},
		{"id", nil, "id"},
		{"id", []string{"  Dana's bot  "}, "Dana's bot"},
	}
	for _, c := range cases {
		if got := NameOr(c.fallback, c.names...); got != c.want {
			t.Errorf("NameOr(%q, %q) = %q, want %q", c.fallback, c.names, got, c.want)
		}
	}
	long := make([]byte, maxNameLen+1)
	for i := range long {
		long[i] = 'a'
	}
	if got := NameOr("id", string(long)); got != "id" {
		t.Errorf("a name past the limit was kept")
	}
}

// A tool touch takes the name the evidence takes, spaces and all. The other
// kinds stay as strict as they were, and no kind takes a secret.
func TestKeepTouch(t *testing.T) {
	for _, tc := range []struct {
		kind, value string
		want        bool
	}{
		{"tool", "Send an email (V2)", true},
		{"tool", "lookup_order", true},
		{"tool", "rm -rf / ; echo $HOME", false},
		{"tool", "ghp_" + strings.Repeat("a", 36), false},
		{"tool", "", false},
		{"mcp_server", "two words", false},
		{"credential", "openAiApi", true},
		{"credential", "ghp_" + strings.Repeat("a", 36), false},
		{"host", "orders.corp.test", true},
		{"host", "orders.corp.test/path", false},
		{"cloud_resource", "lambda:orders-lookup", true},
		{"oauth_scope", "files:read", true},
		{"door", "x", false},
	} {
		if got := KeepTouch(tc.kind, tc.value); got != tc.want {
			t.Errorf("KeepTouch(%q, %q) = %v, want %v", tc.kind, tc.value, got, tc.want)
		}
	}
}
