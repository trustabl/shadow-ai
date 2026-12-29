package onepasswordtest

import "time"

// The demo company's machine that Fleet's recording holds too, so a run with
// both finds one machine.
const (
	DemoSerial = "FIXTURESN0001"
	DemoUUID   = "aaaaaaaa-1111-4222-8333-444444444444"
)

// Private marks every value the demo account holds that a report must not. A
// test looks for it in all a pass writes.
const Private = "private-marker"

// Demo is acme's account. sam has Claude's desktop app and Cursor on a Mac, each
// with MCP servers. dana uses Claude in a browser and as Claude Code on a
// Windows machine, and Granola, which the signatures bundle does not know. lee
// uses ChatGPT in a browser alone, and has a machine with no AI on it. Grammarly
// is ignored. now is the time the use is placed against, and key the one the
// account takes.
func Demo(key string, now time.Time) *Fake {
	at := func(ago time.Duration) string { return now.Add(-ago).UTC().Format(time.RFC3339) }
	who := func(id string) map[string]any {
		return map[string]any{"identifier": id, "link": "https://api.example.com/people/" + id}
	}
	device := func(id string) map[string]any {
		return map[string]any{"identifier": id, "link": "https://api.example.com/devices/" + id}
	}
	app := func(id, slug, name, status string, people, visits, desktop int, last string) map[string]any {
		return map[string]any{"id": id, "slug": slug, "app_name": name, "app_status": status, "people_count": people,
			"total_usage_count": visits + desktop, "browser_visits_count": visits, "desktop_usage_count": desktop, "repo_count": 1, "last_used": last}
	}
	surface := func(name, kind string, uses int, last string) map[string]any {
		return map[string]any{"name": name, "type": kind, "repository": Private + "/repository", "repo_path": "/Users/" + Private,
			"total_usage_count": uses, "last_used": last}
	}
	usage := func(id, person string, visits, desktop int, last string, surfaces ...any) map[string]any {
		return map[string]any{"id": id, "person": who(person), "name": Private + " name", "total_usage_count": visits + desktop,
			"browser_visits_count": visits, "desktop_usage_count": desktop, "repo_count": 1, "mcp_connections_count": 1,
			"on_disk_secrets_count": 3, "last_used": last, "top_interaction_surfaces": surfaces}
	}
	server := func(name string, connections int) map[string]any {
		return map[string]any{"id": name, "server_name": name, "connections_count": connections, "people_count": connections,
			"last_detected": at(time.Hour), "connected_apps_count": 1, "connected_apps": []any{}}
	}
	connection := func(id, person, on, slug, name, status, surface string, last string) map[string]any {
		return map[string]any{"id": id, "person": who(person), "person_name": Private + " name", "device": device(on),
			"host_app_slug": slug, "host_app_name": name, "host_app_status": status, "interaction_surface": surface,
			"transport": "stdio", "last_detected": last}
	}
	person := func(id, address string) map[string]any {
		return map[string]any{"id": id, "name": Private + " name", "email": address, "created_at": at(9000 * time.Hour),
			"usernames": []any{Private + "-username"}}
	}
	machine := func(id, name, kind, os, serial, uuid, owner string, last string) map[string]any {
		return map[string]any{"id": id, "name": name, "device_type": kind, "operating_system": os, "serial": serial,
			"hardware_uuid": uuid, "hardware_model": "model", "note": Private + " note", "auth_state": "Good",
			"product_image_url": "https://images.example.com/" + Private, "last_seen_at": last, "registered_owner_info": who(owner)}
	}
	return &Fake{
		Key: key,
		Apps: []map[string]any{
			app("1", "claude", "Claude", "accepted", 2, 14, 60, at(time.Hour)),
			app("2", "cursor", "Cursor", "discovered", 1, 0, 25, at(2*time.Hour)),
			app("3", "chatgpt", "ChatGPT", "rejected", 1, 9, 0, at(3*time.Hour)),
			app("4", "granola", "Granola", "discovered", 1, 0, 4, at(4*time.Hour)),
			app("5", "grammarly", "Grammarly", "ignored", 0, 0, 0, ""),
		},
		Usages: map[string][]map[string]any{
			"claude": {
				usage("11", "31", 0, 40, at(time.Hour), surface("Claude Desktop", "desktop_app", 40, at(time.Hour))),
				usage("12", "32", 14, 20, at(5*time.Hour), surface("Claude Code CLI", "cli", 20, at(5*time.Hour)), surface("Chrome", "browser", 14, at(6*time.Hour))),
			},
			"cursor":  {usage("13", "31", 0, 25, at(2*time.Hour), surface("Cursor", "desktop_app", 25, at(2*time.Hour)))},
			"chatgpt": {usage("14", "33", 9, 0, at(3*time.Hour), surface("Safari", "browser", 9, at(3*time.Hour)))},
			"granola": {usage("15", "32", 0, 4, at(4*time.Hour), surface("Granola", "desktop_app", 4, at(4*time.Hour)))},
		},
		Servers: []map[string]any{server("Google Drive", 1), server("acme/tickets", 1), server("github", 2), server("old-notes", 0)},
		Connections: map[string][]map[string]any{
			"Google Drive": {connection("21", "31", "501", "claude", "Claude", "accepted", "Desktop app", at(time.Hour))},
			"acme/tickets": {connection("22", "31", "501", "cursor", "Cursor", "discovered", "Desktop app", at(2*time.Hour))},
			"github": {
				connection("23", "31", "501", "cursor", "Cursor", "discovered", "Desktop app", at(3*time.Hour)),
				connection("24", "32", "502", "claude", "Claude", "accepted", "CLI", at(5*time.Hour)),
			},
		},
		People: []map[string]any{person("31", "Sam@Corp.test"), person("32", "dana@corp.test"), person("33", "lee@corp.test"), person("34", "kim@corp.test")},
		Devices: []map[string]any{
			machine("501", "Sam’s MacBook Pro", "Mac", "macOS Sequoia 15.2.0", DemoSerial, DemoUUID, "31", at(time.Hour)),
			machine("502", "DANA-WIN11", "Windows", "Windows 11 Pro 10.0.26100", "FIXTURESN0002", "cccccccc-1111-4222-8333-444444444444", "32", at(5*time.Hour)),
			machine("503", "lee-desk", "Linux", "Ubuntu 24.04.1 LTS", "FIXTURESN0003", "dddddddd-1111-4222-8333-444444444444", "33", at(7*time.Hour)),
		},
	}
}
