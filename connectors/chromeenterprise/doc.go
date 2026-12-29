// Package chromeenterprise reads the Chrome browsers and profiles a company
// manages, for the AI agents people run as browser extensions. It only reads.
// It acts through a service account that has domain-wide delegation of two
// read-only Chrome Management scopes, as an admin the person setting it up
// names.
//
// What it reads, from the Chrome Management API:
//
//   - GET /v1/customers/{customer}/chromeBrowsers lists the machines whose
//     Chrome is enrolled: each one's name and serial number, the profiles in
//     its browsers, who is signed in to each, and the extensions in it.
//   - GET /v1/customers/{customer}/profiles lists the managed profiles. It adds
//     the people whose machine is not enrolled.
//
// Each request names the fields it wants, so an extension's description and
// home page, a profile's name and folder and a browser's path are never sent
// here. An extension counts only when the run's signatures bundle knows its id.
// Any other is counted and never named.
//
// An extension on an enrolled machine gets the fingerprint and the keys the
// machine scan gives it, so an extension both see is one agent. One in a
// managed profile that is on no enrolled machine is the agent of the person the
// profile belongs to. A profile both lists give is counted once.
//
// What the policy says about an extension is a fact about it and never a
// control: Google's words are that it should be forced or should be blocked,
// not that Chrome did so.
package chromeenterprise
