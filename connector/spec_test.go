package connector

import (
	"strings"
	"testing"
)

func TestCheckSettings(t *testing.T) {
	spec := Spec{
		Settings: []Field{
			{Name: "domain", Required: true, Check: func(v string) string {
				if !strings.HasSuffix(v, ".corp.test") {
					return "must be a corp.test domain"
				}
				return ""
			}},
			{Name: "client_id"},
			{Name: "regions", List: true, Check: func(v string) string {
				if strings.Contains(v, " ") {
					return "must not hold a space"
				}
				return ""
			}},
		},
		Credentials: []CredentialForm{
			{Name: "private_key", Fields: []Field{{Name: "private_key", Required: true}}},
			{Name: "api_token", Fields: []Field{{Name: "api_token", Required: true}}},
		},
	}
	good := map[string]string{"domain": "a.corp.test"}
	with := func(k, v string) map[string]string {
		m := map[string]string{"domain": "a.corp.test"}
		m[k] = v
		return m
	}
	for name, c := range map[string]struct {
		settings, credential map[string]string
		field, reason        string
	}{
		"good, a key":              {map[string]string{"domain": "a.corp.test", "client_id": "x"}, map[string]string{"private_key": "KEY-VALUE-5678"}, "", ""},
		"good, a token":            {good, map[string]string{"api_token": "TOKEN-VALUE-1234"}, "", ""},
		"good, credential kept":    {good, nil, "", ""},
		"a missing setting":        {map[string]string{}, nil, "settings.domain", "is required"},
		"a bad setting":            {map[string]string{"domain": "evil.test"}, nil, "settings.domain", "must be a corp.test domain"},
		"a secret as a setting":    {with("api_token", "TOKEN-VALUE-1234"), nil, "settings.api_token", ""},
		"a field with a bad name":  {with("Bad Name!", "x"), nil, "settings", ""},
		"two forms at once":        {good, map[string]string{"api_token": "TOKEN-VALUE-1234", "private_key": "KEY-VALUE-5678"}, "credential.api_token", ""},
		"a credential of no form":  {good, map[string]string{"password": "PASSWORD-VALUE-9"}, "credential.password", ""},
		"an empty credential form": {good, map[string]string{"api_token": " "}, "credential.api_token", ""},
		"a list that passes":       {with("regions", "us-east-1, eu-west-1"), nil, "", ""},
		"a list, empty item":       {with("regions", "us-east-1,,eu-west-1"), nil, "settings.regions", "holds an empty item"},
		"a list, trailing comma":   {with("regions", "us-east-1,"), nil, "settings.regions", "holds an empty item"},
		"a list, item refused":     {with("regions", "us east"), nil, "settings.regions", "must not hold a space"},
	} {
		t.Run(name, func(t *testing.T) {
			field, why := CheckSettings(spec, c.settings, c.credential)
			if field != c.field {
				t.Fatalf("field %q (%s), want %q", field, why, c.field)
			}
			if (why == "") != (c.field == "") {
				t.Fatalf("reason %q", why)
			}
			if c.reason != "" && why != c.reason {
				t.Errorf("reason %q, want %q", why, c.reason)
			}
			for _, v := range c.credential {
				if strings.TrimSpace(v) != "" && strings.Contains(why, v) {
					t.Errorf("the reason repeats a value: %q", why)
				}
			}
		})
	}
}

func TestCheckSettings_NoCredentialForms(t *testing.T) {
	field, why := CheckSettings(Spec{}, nil, map[string]string{"api_token": "x"})
	if field != "credential" || why == "" {
		t.Errorf("got %q, %q", field, why)
	}
}

func TestFormOf(t *testing.T) {
	spec := Spec{Credentials: []CredentialForm{
		{Name: "private_key", Fields: []Field{{Name: "private_key", Required: true}}},
		{Name: "api_token", Fields: []Field{{Name: "api_token", Required: true}}},
	}}
	if got := FormOf(spec, map[string]string{"api_token": "TOKEN-VALUE-1234"}); got != "api_token" {
		t.Errorf("got %q", got)
	}
	if got := FormOf(spec, map[string]string{"other": "x"}); got != "" {
		t.Errorf("got %q for a credential of no form", got)
	}
}

func TestSplitList(t *testing.T) {
	wantStrings(t, SplitList(" a , b ,,"), []string{"a", "b"})
	if got := SplitList(""); len(got) != 0 {
		t.Errorf("got %q", got)
	}
}

func TestCheckSettings_FormSettings(t *testing.T) {
	spec := Spec{
		Settings: []Field{{Name: "domain", Required: true}, {Name: "client_id"}},
		Credentials: []CredentialForm{
			{Name: "private_key", Fields: []Field{{Name: "private_key", Required: true}}},
			{Name: "token", Fields: []Field{{Name: "api_token", Required: true}}},
		},
		FormSettings: map[string][]string{"private_key": {"client_id"}},
	}
	key := map[string]string{"private_key": "KEY-VALUE-5678"}
	tok := map[string]string{"api_token": "TOKEN-VALUE-1234"}
	field, why := CheckSettings(spec, map[string]string{"domain": "a.corp.test"}, key)
	if field != "settings.client_id" || why != "is required with this credential" {
		t.Errorf("got %q, %q", field, why)
	}
	if field, _ := CheckSettings(spec, map[string]string{"domain": "a.corp.test", "client_id": " "}, key); field != "settings.client_id" {
		t.Errorf("a blank setting passed: %q", field)
	}
	if field, why := CheckSettings(spec, map[string]string{"domain": "a.corp.test", "client_id": "x"}, key); field != "" {
		t.Errorf("got %q, %q", field, why)
	}
	if field, why := CheckSettings(spec, map[string]string{"domain": "a.corp.test"}, tok); field != "" {
		t.Errorf("the token form needs no client id: %q, %q", field, why)
	}
	if field, why := CheckSettings(spec, map[string]string{"domain": "a.corp.test"}, nil); field != "" {
		t.Errorf("a kept credential skips the check: %q, %q", field, why)
	}
}

func TestCheckSettings_EmptyCredentialWithoutForms(t *testing.T) {
	if field, why := CheckSettings(Spec{}, nil, map[string]string{}); field != "" {
		t.Errorf("got %q, %q", field, why)
	}
}

// With an ambient identity an empty credential is fine, and a part of one is
// not. Without one, an empty credential is refused.
func TestCheckSettings_Ambient(t *testing.T) {
	spec := Spec{Credentials: []CredentialForm{{Name: "key", Fields: []Field{{Name: "id", Required: true}, {Name: "secret", Required: true}}}}}
	if _, why := CheckSettings(spec, nil, map[string]string{}); why == "" {
		t.Error("an empty credential passed a spec that needs one")
	}
	spec.Ambient = "the machine's own identity"
	for name, c := range map[string]struct {
		cred map[string]string
		ok   bool
	}{
		"empty": {map[string]string{}, true}, "blank": {map[string]string{"id": " "}, true},
		"half": {map[string]string{"id": "a"}, false}, "whole": {map[string]string{"id": "a", "secret": "b"}, true},
		"unknown": {map[string]string{"other": "a"}, false},
	} {
		if f, why := CheckSettings(spec, nil, c.cred); (why == "") != c.ok {
			t.Errorf("%s: %s %s", name, f, why)
		}
	}
}

// A source that knows two ways to say what it reads needs one of them, whole.
func TestCheckSettings_Ways(t *testing.T) {
	spec := Spec{
		Settings: []Field{{Name: "name"}, {Name: "address"}, {Name: "token_file"}, {Name: "ca_file"}, {Name: "config"}, {Name: "context"}},
		Ways:     []Way{{Needs: []string{"address", "token_file"}, Takes: []string{"ca_file"}}, {Needs: []string{"config"}, Takes: []string{"context"}}},
	}
	for name, c := range map[string]struct {
		settings      map[string]string
		field, reason string
	}{
		"none":                {nil, "settings", "need address with token_file, or config"},
		"none, but a name":    {map[string]string{"name": "x", "config": " "}, "settings", "need address with token_file, or config"},
		"the first":           {map[string]string{"address": "x", "token_file": "x"}, "", ""},
		"the first, with all": {map[string]string{"address": "x", "token_file": "x", "ca_file": "x", "name": "x"}, "", ""},
		"half of the first":   {map[string]string{"address": "x"}, "settings.token_file", "is required"},
		"what may go with it": {map[string]string{"ca_file": "x"}, "settings.address", "is required"},
		"the second":          {map[string]string{"config": "x"}, "", ""},
		"half of the second":  {map[string]string{"context": "x"}, "settings.config", "is required"},
		"both":                {map[string]string{"address": "x", "token_file": "x", "config": "x"}, "settings.config", "cannot be combined with address"},
		"parts of both":       {map[string]string{"ca_file": "x", "context": "x"}, "settings.context", "cannot be combined with ca_file"},
	} {
		if field, reason := CheckSettings(spec, c.settings, nil); field != c.field || reason != c.reason {
			t.Errorf("%s: got %q, %q, want %q, %q", name, field, reason, c.field, c.reason)
		}
	}
}
