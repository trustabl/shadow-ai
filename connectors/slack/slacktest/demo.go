package slacktest

import "time"

// The demo organization's app ids. They are the ids the signatures bundle
// knows Claude's and ChatGPT's Slack apps by.
const (
	DemoClaudeApp  = "A08SF47R6P4"
	DemoChatGPTApp = "A0DEMOCHATGPT"
	DemoEnterprise = "E0DEMOACME"
	DemoWorkspace  = "T0DEMOACME"
)

// Demo is the demo organization on acme's Enterprise plan: Claude's Slack app
// is approved for it, and lee installed a ChatGPT app with channel and user
// scopes and a bot, then widened them. An approved ordinary app and an install of one are
// not agents to find. now is the time the entries are placed against, and token
// the one the server accepts.
func Demo(token string, now time.Time) *Fake {
	unix := func(ago time.Duration) int { return int(now.Add(-ago).Unix()) }
	at := func(kind, id string) map[string]any {
		return map[string]any{"location": map[string]any{"type": kind, "id": id, "name": "acme", "domain": "acme"}}
	}
	return &Fake{
		Token:        token,
		Enterprise:   true,
		EnterpriseID: DemoEnterprise,
		ApprovedApps: []map[string]any{
			{"app": map[string]any{"id": DemoClaudeApp, "name": "Claude", "developer_type": "third_party", "is_internal": false},
				"scopes":       []any{map[string]any{"name": "chat:write", "token_type": "bot"}, map[string]any{"name": "channels:history", "token_type": "bot"}},
				"date_updated": unix(400 * time.Hour)},
			{"app": map[string]any{"id": "A0DEMOJIRA", "name": "Jira Cloud", "developer_type": "third_party"},
				"scopes": []any{map[string]any{"name": "links:read", "token_type": "bot"}}},
		},
		Entries: []map[string]any{
			{"id": "e1", "date_create": unix(20 * time.Hour), "action": "app_installed", "context": at("workspace", DemoWorkspace),
				"actor":  map[string]any{"type": "user", "user": map[string]any{"id": "W0LEE", "name": "lee", "email": "lee@corp.test"}},
				"entity": map[string]any{"type": "app", "app": map[string]any{"id": DemoChatGPTApp, "name": "ChatGPT", "is_distributed": true, "scopes": []any{"channels:history", "users:read"}, "bot_scopes": []any{"chat:write", "users:read"}}}},
			{"id": "e2", "date_create": unix(10 * time.Hour), "action": "app_scopes_expanded", "context": at("workspace", DemoWorkspace),
				"actor":  map[string]any{"type": "user", "user": map[string]any{"id": "W0LEE", "name": "lee", "email": "lee@corp.test"}},
				"entity": map[string]any{"type": "app", "app": map[string]any{"id": DemoChatGPTApp, "name": "ChatGPT", "scopes": []any{"files:read"}}}},
			{"id": "e3", "date_create": unix(5 * time.Hour), "action": "app_installed", "context": at("workspace", DemoWorkspace),
				"actor":  map[string]any{"type": "user", "user": map[string]any{"id": "W0SAM", "name": "sam", "email": "sam@corp.test"}},
				"entity": map[string]any{"type": "app", "app": map[string]any{"id": "A0DEMOPOLLY", "name": "Polly", "scopes": []any{"commands"}}}},
		},
	}
}
