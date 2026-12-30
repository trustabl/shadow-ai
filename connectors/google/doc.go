// Package google reads a Google Workspace domain for personal agents: the
// OAuth tokens people granted to agent apps, and the grants in the token audit
// log. It only reads. It acts through a service account that has domain-wide
// delegation of read-only Admin SDK scopes, as an admin the person setting it
// up names.
//
// What it reads, from the Admin SDK:
//
//   - The Directory API: GET /admin/directory/v1/users lists the people, and
//     GET /admin/directory/v1/users/{id}/tokens gives each person's current
//     grants (client id, display text, scopes). A pass reads the first thousand
//     people, so a larger domain is only partly covered and the pass says so
//     with a gap.
//   - The Reports API: GET /admin/reports/v1/activity/users/all/applications/token
//     lists the authorize events, that is who granted which client which
//     scopes, and when. It is read a week at a time, newest first, back to 180
//     days, which is as far as Google answers. An event is history: whether its
//     grant is still in place is for the tokens read to say.
//
// A grant becomes an observation only when the run's signatures bundle names
// the client as a personal agent's, and only when it is tied to a person's
// address. Each agent is a found observation. Each grant also becomes a grant
// observation (access), and each person tied to an agent a principal
// observation (identity), so a pass fills three roles.
package google
