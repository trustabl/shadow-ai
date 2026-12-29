package googletest

import (
	"crypto"
	"time"

	"github.com/trustabl/shadow-ai/connectors/internal/googleauth/googleauthtest"
)

// Values the demo domain uses. Every one is made up, in the made-up domain
// corp.test.
const (
	ServiceAccount = googleauthtest.ServiceAccount
	Admin          = googleauthtest.Admin
	ChatGPTClient  = "123456789012-chatgptdemo0abcdef.apps.googleusercontent.com"
	GrokClient     = "210987654321-grokdemo0fedcba987.apps.googleusercontent.com"
	zoomClient     = "555555555555-zoomdemo.apps.googleusercontent.com"
)

// Scopes are the Admin SDK scopes the connector asks domain-wide delegation
// for: users, people's tokens, and the audit log.
var Scopes = []string{
	"https://www.googleapis.com/auth/admin.directory.user.readonly",
	"https://www.googleapis.com/auth/admin.directory.user.security",
	"https://www.googleapis.com/auth/admin.reports.audit.readonly",
}

// Empty is a domain with no people and an empty audit log, delegation granted.
// A nil publicKey checks no signature.
func Empty(publicKey crypto.PublicKey) *Fake {
	return &Fake{Issuer: googleauthtest.NewIssuer(publicKey, Scopes...)}
}

// Demo is the demo domain at now: Dana granted ChatGPT read access to Drive,
// Sam granted Grok Gmail and Calendar a day ago, and a suspended person's grant
// and an ordinary app's are not agents to find. A nil publicKey checks no
// signature.
func Demo(publicKey crypto.PublicKey, now time.Time) *Fake {
	at := func(ago time.Duration) string { return now.Add(-ago).UTC().Format("2006-01-02T15:04:05.000Z") }
	g := Empty(publicKey)
	g.Users = []map[string]any{
		{"id": "100001", "primaryEmail": "dana@corp.test", "suspended": false},
		{"id": "100002", "primaryEmail": "sam@corp.test", "suspended": false},
		{"id": "100003", "primaryEmail": "gone@corp.test", "suspended": true},
	}
	g.Tokens = map[string][]map[string]any{
		"100001": {
			{"kind": "admin#directory#token", "clientId": ChatGPTClient, "displayText": "ChatGPT", "nativeApp": false, "anonymous": false,
				"scopes": []any{"https://www.googleapis.com/auth/drive.readonly", "openid", "https://www.googleapis.com/auth/userinfo.email"}},
			{"kind": "admin#directory#token", "clientId": zoomClient, "displayText": "Zoom", "nativeApp": false,
				"scopes": []any{"https://www.googleapis.com/auth/calendar.readonly"}},
		},
		"100003": {
			{"kind": "admin#directory#token", "clientId": ChatGPTClient, "displayText": "ChatGPT",
				"scopes": []any{"https://www.googleapis.com/auth/drive.readonly"}},
		},
	}
	g.Activities = []map[string]any{
		{"kind": "admin#reports#activity", "id": map[string]any{"time": at(26 * time.Hour), "uniqueQualifier": "1", "applicationName": "token"},
			"actor": map[string]any{"email": "sam@corp.test", "profileId": "100002"},
			"events": []any{map[string]any{"type": "auth", "name": "authorize", "parameters": []any{
				map[string]any{"name": "client_id", "value": GrokClient},
				map[string]any{"name": "app_name", "value": "Grok"},
				map[string]any{"name": "client_type", "value": "WEB"},
				map[string]any{"name": "scope", "multiValue": []any{"https://www.googleapis.com/auth/gmail.readonly", "https://www.googleapis.com/auth/calendar.readonly"}},
			}}}},
		{"kind": "admin#reports#activity", "id": map[string]any{"time": at(30 * time.Hour), "uniqueQualifier": "2", "applicationName": "token"},
			"actor": map[string]any{"email": "dana@corp.test", "profileId": "100001"},
			"events": []any{map[string]any{"type": "auth", "name": "authorize", "parameters": []any{
				map[string]any{"name": "client_id", "value": zoomClient},
				map[string]any{"name": "app_name", "value": "Zoom"},
				map[string]any{"name": "scope", "multiValue": []any{"https://www.googleapis.com/auth/calendar.readonly"}},
			}}}},
	}
	return g
}
