// Package onepassword reads 1Password Device Trust, once named Kolide: the AI
// apps its AI Insights saw, who uses each one, the MCP servers those apps
// connect to, and the people and machines needed to name them.
//
// An MCP connection names an app and a machine, so it is an agent on that
// machine, with its MCP servers. A person's use of an app names a person and no
// machine, so it is a record of the person. No machine is ever guessed from it.
// Use through a browser is the use of a website, never an install.
//
// An app is matched to the products of the signatures bundle by name, together
// with the way it was used: Claude on the command line is Claude Code. An app
// that no product matches keeps the name 1Password gives it, with a lower
// confidence, since 1Password lists it as an AI app.
//
// The company's mark on an app (accepted, rejected, discovered, ignored) is
// kept as its status. It says what was decided, not what is blocked: a rejected
// app is held back only by a separate check an admin has to turn on.
//
// A person joins other sources by address, and a machine by its serial and
// hardware UUID as hashes. A project's path, a repository's name, a device's
// note, a picture's address, a person's name and usernames, and how many
// secrets lie on a disk are never read into the report.
//
// Every call is a GET. The connector is untested: it was built from
// 1Password's public API reference and has not run against a real account.
package onepassword
