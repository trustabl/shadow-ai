// Package slack reads a Slack Enterprise organization for personal agents: the
// apps the organization approved, and the audit log's app installs, which say
// who installed which app and with which scopes. It only reads.
//
// It reads two sources, as Slack documents them:
//
//   - admin.apps.approved.list on the Web API lists the apps approved for the
//     organization. Approved is not installed: an approved agent app is one
//     people may install, so it is recorded as the organization's own platform
//     record and claims no grant. It takes an org admin's user token with
//     admin.apps:read. The id of the organization comes from auth.test, and
//     the list is read twice, without and with certified apps.
//   - The Audit Logs API (GET /logs) lists app_installed, app_scopes_expanded,
//     app_resources_added and app_uninstalled entries. Each install of a known
//     agent is its installer's grant, at its own time, unless the app was
//     uninstalled after it. It takes an org Owner's user token with
//     auditlogs:read.
//
// Both belong to Slack's Enterprise plan, which Slack also calls Enterprise
// Grid. A workspace on a lower plan has no API that lists apps by name, so the
// connector reads nothing there and the report says why, as a gap, rather than
// reading as no agents.
//
// Slack fills access only. An approved app becomes an access observation, an
// install becomes an access observation and its grant, and no principal is
// made.
package slack
