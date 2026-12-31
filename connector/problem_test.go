package connector

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestProblem_ErrorIsTheMessage(t *testing.T) {
	p := Problemf(CodeUnreachable, "waited %d times", 3)
	if p.Error() != "waited 3 times" || p.Code != CodeUnreachable {
		t.Fatalf("%+v", p)
	}
}

// fmt asks the nil Problem in a struct for its message. Without one of its own that is a
// memory fault. Go recovers from it, but not on every Windows machine.
func TestProblem_NilHasNoFault(t *testing.T) {
	var p *Problem
	if got := p.Error(); got != "<nil>" {
		t.Errorf("Error() = %q", got)
	}
	if got := fmt.Sprintf("%+v", Result{}); !strings.Contains(got, "Problem:<nil>") {
		t.Errorf("a result with no problem prints %s", got)
	}
}

func TestIsProblemCode(t *testing.T) {
	for _, c := range []string{CodeCredentialRefused, CodeUnreachable, CodeRateLimited, CodeProviderError, CodeTimeout, CodeMissingPermission, CodeNotLicensed} {
		if !IsProblemCode(c) {
			t.Errorf("%s should be a problem code", c)
		}
	}
	for _, c := range []string{"", CodeNotConnected, "canceled", "permission_missing", "Unreachable"} {
		if IsProblemCode(c) {
			t.Errorf("%q should not be a problem code", c)
		}
	}
}

func TestProblemOf_SaysNoMoreThanItKnows(t *testing.T) {
	p := ProblemOf(errors.New(`Get "https://x.corp.test/api/v1/logs?after=CURSOR": dial tcp: lookup failed`))
	if p.Code != CodeProviderError || strings.Contains(p.Message, "CURSOR") || strings.Contains(p.Message, "corp.test") {
		t.Fatalf("%+v", p)
	}
	p = ProblemOf(&APIError{Method: "GET", Template: "/api/v1/apps", Status: 403, Code: "E0000006", Scope: "okta.apps.read"})
	if p.Code != CodeMissingPermission || !strings.Contains(p.Message, "needs okta.apps.read") {
		t.Fatalf("%+v", p)
	}
}

func TestProblemOf_Kinds(t *testing.T) {
	cases := []struct {
		name string
		err  error
		code string
		msg  string
	}{
		{"problem code kept", Problemf(CodeNotLicensed, "no plan"), CodeNotLicensed, "no plan"},
		{"not connected kept", Problemf(CodeNotConnected, "no key"), CodeNotConnected, "no key"},
		{"other code becomes provider_error", Problemf("permission_missing", "words kept"), CodeProviderError, "words kept"},
		{"wrapped problem", fmt.Errorf("step: %w", Problemf(CodeTimeout, "slow")), CodeTimeout, "slow"},
		{"api error", &APIError{Status: 401}, CodeCredentialRefused, ""},
		{"deadline", context.DeadlineExceeded, CodeTimeout, "the pass ran out of time"},
		{"wrapped deadline", fmt.Errorf("x: %w", context.DeadlineExceeded), CodeTimeout, "the pass ran out of time"},
		{"canceled", context.Canceled, CodeTimeout, "the run was stopped"},
		{"budget spent", fmt.Errorf("api %q: %w", "graph", ErrBudgetSpent), CodeRateLimited, "the pass's request budget is spent"},
		{"unknown", errors.New("boom https://h.corp.test/?k=secret"), CodeProviderError, "the connector failed for a reason it did not name"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := ProblemOf(tc.err)
			if p == nil || p.Code != tc.code {
				t.Fatalf("got %+v, want code %s", p, tc.code)
			}
			if tc.msg != "" && p.Message != tc.msg {
				t.Fatalf("message %q, want %q", p.Message, tc.msg)
			}
			if strings.Contains(p.Message, "secret") {
				t.Fatalf("message leaks: %q", p.Message)
			}
		})
	}
	if ProblemOf(nil) != nil {
		t.Fatal("nil error should give no problem")
	}
}
