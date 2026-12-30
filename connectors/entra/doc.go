// Package entra reads a Microsoft Entra ID tenant for personal agents: the
// delegated permissions people and admins granted to agent apps, and people's
// sign-ins to them. This connector only reads. With a client secret its app
// registration needs only read permissions of Microsoft Graph, granted by an
// admin as application permissions. With a Graph access token (the one
// az account get-access-token gives) it reads what that signed-in person may.
//
// It reads, from Microsoft Graph v1.0:
//
//   - GET /oauth2PermissionGrants: every delegated grant (Directory.Read.All);
//   - GET /servicePrincipals/{id}: the app behind a grant, for its app id and
//     name (Application.Read.All);
//   - GET /users/{id}: the person who granted (User.Read.All);
//   - GET /auditLogs/signIns: interactive sign-ins of the last 7 days, newest
//     first (AuditLog.Read.All), which needs Microsoft Entra ID P1 or P2.
//     Without the licence Graph refuses, and the report names the licence as
//     missing.
//
// A grant or a sign-in becomes an observation only when the signatures bundle
// names the app as a personal agent. A grant one person gave is tied to that
// person. A grant an admin gave for everyone (consent type AllPrincipals) has no
// person: it is recorded once for the tenant, as platform:entra:<appId>, and the
// people who use it show through their sign-ins.
//
// A read Graph refuses (401 or 403) is a gap in the output and the pass goes
// on. Only a client secret the token endpoint refuses fails the pass, since
// then nothing can be read.
//
// The Microsoft 365 connector shares this package's token, address and refusal
// helpers (GraphToken, GraphBase, Denied) and its Spec.
package entra
