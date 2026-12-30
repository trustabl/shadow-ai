package oktatest

import (
	"crypto"
	"time"
)

// Ids the demo org uses, for tests that look them up.
const (
	DemoClientID   = "0oa9demoapiservice"
	DemoChatGPTApp = "0oa1chatgptsaml"
	DemoClaudeApp  = "0oa2claudeoidc"
	DemoSalesforce = "0oa3salesforce"
	DemoGrokker    = "0oa4grokker"
)

// Consent is a consent event as Okta logs one, taken from a real org's System
// Log. The person is the actor. client.id is null, because the client there is
// the person's browser. The one target is the grant, named for its scope, and
// its detail entry holds the app (Okta's key is publicclientapp), the
// authorization server and the person.
func Consent(uuid, published, login, clientID, scope string) map[string]any {
	person := "00u" + login[:3]
	return map[string]any{"uuid": uuid, "published": published, "eventType": "app.oauth2.as.consent.grant",
		"outcome": map[string]any{"result": "SUCCESS"},
		"actor":   map[string]any{"id": person, "type": "User", "alternateId": login, "displayName": login},
		"client":  map[string]any{"id": nil},
		"target": []any{map[string]any{"id": "oag" + uuid, "type": "ConsentGrant", "alternateId": nil, "displayName": scope,
			"detailEntry": map[string]any{"authorizationserver": "aus1corp", "publicclientapp": clientID, "user": person}}}}
}

// Demo is the demo org, a made-up one for the domain corp.test: a SAML ChatGPT
// Enterprise app, an OIDC Claude app whose custom authorization server people
// consent to, Salesforce, and an app whose name only looks like an agent's.
// Times are relative to now, so a pass at that time sees them. It takes the key
// the service app's assertions verify with, or nil for any, and has no API
// token: set APIToken to take one.
func Demo(publicKey crypto.PublicKey, now time.Time) *Fake {
	at := func(ago time.Duration) string { return now.Add(-ago).UTC().Format("2006-01-02T15:04:05.000Z") }
	user := func(login string) map[string]any {
		return map[string]any{"id": "00u" + login[:3], "type": "User", "alternateId": login, "displayName": login}
	}
	app := func(id, label string) map[string]any {
		return map[string]any{"id": id, "type": "AppInstance", "alternateId": label, "displayName": label}
	}
	return &Fake{
		ClientID:      DemoClientID,
		PublicKey:     publicKey,
		Now:           now,
		GrantedScopes: []string{"okta.logs.read", "okta.apps.read"},
		Apps: []map[string]any{
			{"id": DemoChatGPTApp, "name": "chatgpt_enterprise", "label": "ChatGPT Enterprise", "status": "ACTIVE", "signOnMode": "SAML_2_0"},
			{"id": DemoClaudeApp, "name": "oidc_client", "label": "Claude", "status": "ACTIVE", "signOnMode": "OPENID_CONNECT",
				"credentials": map[string]any{"oauthClient": map[string]any{"client_id": DemoClaudeApp}}},
			{"id": DemoSalesforce, "name": "salesforce", "label": "Salesforce.com", "status": "ACTIVE", "signOnMode": "SAML_2_0"},
			{"id": DemoGrokker, "name": "grokker", "label": "Grokker Analytics", "status": "ACTIVE", "signOnMode": "SAML_2_0"},
		},
		Events: []map[string]any{
			Consent("e-001", at(72*time.Hour), "dana@corp.test", DemoClaudeApp, "mcp.read"),
			Consent("e-002", at(71*time.Hour), "dana@corp.test", DemoClaudeApp, "tickets.read"),
			{"uuid": "e-003", "published": at(48 * time.Hour), "eventType": "user.authentication.sso",
				"outcome": map[string]any{"result": "SUCCESS"}, "actor": user("sam@corp.test"),
				"target": []any{app(DemoChatGPTApp, "ChatGPT Enterprise"), user("sam@corp.test")}},
			{"uuid": "e-004", "published": at(2 * time.Hour), "eventType": "user.authentication.sso",
				"outcome": map[string]any{"result": "SUCCESS"}, "actor": user("sam@corp.test"),
				"target": []any{app(DemoChatGPTApp, "ChatGPT Enterprise")}},
			{"uuid": "e-005", "published": at(3 * time.Hour), "eventType": "user.authentication.sso",
				"outcome": map[string]any{"result": "SUCCESS"}, "actor": user("sam@corp.test"),
				"target": []any{app(DemoSalesforce, "Salesforce.com")}},
			{"uuid": "e-006", "published": at(1 * time.Hour), "eventType": "user.authentication.sso",
				"outcome": map[string]any{"result": "SUCCESS"}, "actor": map[string]any{"id": "00usvc", "type": "User", "alternateId": "svc-batch", "displayName": "Batch"},
				"target": []any{app(DemoChatGPTApp, "ChatGPT Enterprise")}},
			{"uuid": "e-007", "published": at(5 * time.Hour), "eventType": "user.authentication.sso",
				"outcome": map[string]any{"result": "SUCCESS"}, "actor": user("lee@corp.test"),
				"target": []any{app(DemoGrokker, "Grokker Analytics")}},
		},
	}
}
