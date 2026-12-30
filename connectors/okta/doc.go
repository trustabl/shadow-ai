// Package okta reads an Okta org for personal agents: the OAuth consents
// people gave to agent clients, and their sign-ins to agent apps, taken from
// the System Log. It only reads, and asks for the least Okta allows:
// okta.logs.read, and okta.apps.read to name the clients.
//
// What it reads, from Okta's management API:
//
//   - GET /api/v1/apps, to name each OAuth client and app (label, name, client id);
//   - GET /api/v1/logs, for app.oauth2.as.consent.grant and
//     app.oauth2.consent.grant (a person consented to a client's scopes) and
//     user.authentication.sso (a person signed in to an app): the last 90
//     days newest first, or polled on from the cursor a pass is given.
//
// An event becomes an observation only when the run's signatures bundle names
// the client or app as a personal agent's, and only when its person is an
// address. Anything else is someone's use of an ordinary app, which a pass has
// no business keeping. The program gives a pass no cursor, so every pass of a
// run reads the System Log's last 90 days, which is all Okta keeps, newest
// first, a page budget at a time, and names the backlog as a gap when it stops
// before the oldest.
//
// Each agent is a found observation. A consent also becomes a grant
// observation (access), and each person tied to an agent a principal
// observation (identity), so a pass fills three roles.
package okta
