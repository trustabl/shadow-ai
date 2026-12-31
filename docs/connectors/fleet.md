# Fleet

Source id `fleet`. Fills: found. Mode: snapshot.

**Live-tested on 2026-12-17 against a self-hosted Fleet.** The live check ran against Fleet 5.0.0, free, with an API-only user that has the Observer role. Fleet held 27 test hosts (Linux, macOS and Windows) enrolled through its osquery API by a test client, so the listing ran over two pages. Its tests also run against a fake server built from the vendor's documented API. If you run it on another version, please [send feedback](#feedback).

It reads a Fleet server's hosts and the software installed on them. Each host becomes a device. Each installed product the signatures bundle knows as an agent ([the list](../endpoint.md#which-agents-it-knows)) becomes an agent found on that device. Fleet's inventory holds installed software only, so this connector finds agents that are installed. It cannot see their parts or what is running.

## What it reads

- `GET /api/v1/fleet/hosts`, 25 hosts per page, with the software inventory (`populate_software=without_vulnerability_details`, no issues): per host, the id, hostname, computer name, UUID, hardware serial, platform, OS version, last seen time, software update time and software rows (name, version, source, vendor, extension id, the product an extension is for, browser, installed paths).

A host is named by its hostname, else its computer name, cleaned until the report takes it. A host with no usable name is left out (`records-left-out`). The serial and the hardware UUID are kept only as hashes, never raw. An empty serial, a known placeholder or an all-F UUID is left out, so two machines never meet through a value they share. Fleet's own host id is kept as a key. Home folders in installed paths are written as `~`. A value the report does not take is left out.

It reads these software sources: apps, programs, deb and rpm packages, Homebrew, npm, Python, VS Code extensions, JetBrains plugins, Chrome and Firefox extensions, and Go binaries. Other sources are ignored. It never runs a live query. Fleet stores each Python package of a Linux host as `python3-` and the package's name, lowercased, so the connector drops that prefix before it matches the name; macOS and Windows hosts keep the package's own name.

An app that people sign in to, such as the ChatGPT desktop app, may be an agent too. The report takes such an app only with the person who uses it, and Fleet does not name one, so `report.json` has no record of it. The terminal summary, the overview and the Sources tab name each such app with the number of machines it is on. They count the machines where another source lists the app as an agent apart, and never name a machine.

## Set it up

You need a Fleet server, free or Premium, and an API-only user for it.

| Field | Variable | Needed | What it is |
|---|---|---|---|
| url | `TRUSTABL_FLEET_URL` | yes | The address of your Fleet server, such as `https://fleet.corp.test`. It must start with `https://`, since the token is never sent over plain http, name a host, and hold no user name, password, query or fragment. |
| token | `TRUSTABL_FLEET_TOKEN` | yes | The API-only user's token, on one line with no spaces, at most 4,096 bytes. |

Detect reads the default context of fleetctl's config, `~/.fleet/config`, for an address and a token. It joins the context's `url-prefix` to the address. It checks the token with one call to `GET /api/v1/fleet/me`, and it never reads the answer. An `http://` address is not called or used, and `doctor` says so. It does not use the `rootca` or `tls-skip-verify` settings, and certificate checks are never skipped. It also notices the `fleetctl` command as a sign. Run `trustabl-discover connect fleet` to store a credential in the keychain.

## Least permissions

An API-only user with the Observer role, global or on a team. The code names that role and says it can read and nothing more. With a team role, check that the user can see all the hosts you want read (not verified). A broader role would add nothing the connector uses, and the code does not refuse or warn on one.

## Footprint

| Call | How many per run | Notes |
|---|---|---|
| `GET /api/v1/fleet/hosts` | `ceil(hosts / 25) + 1` | One per page of 25 hosts, plus one empty page that ends the read. A server may send fewer per page, which means more pages. |
| `GET /api/v1/fleet/me` | 0 | Sent only by Detect, once, to check a token found in the fleetctl config. |

There is no token request. Total: `ceil(hosts / 25) + 1`, plus any retry of a busy answer. The request budget for the API `fleet` is 5,000 per pass, which is about 124,975 hosts at 25 per page. The code has no page cap other than the budget. Paging also stops when a page brings no host id not seen before.

Each run reads every host again (snapshot). It keeps no cursor. If a page after the first fails, the run keeps the hosts it has and names a gap. A failure on the first page fails the run.

## Audit events

The connector sends the host list request with the token, one request per page. It sends only reads. Whether Fleet records these reads in its own activity log is not verified. Check your Fleet activity log after a first run.

## What it cannot see

- `agent-parts`: Fleet's inventory cannot see the parts of an agent, such as skills and hooks.
- `mcp-configs`: Fleet's inventory cannot see MCP configurations.
- `processes`: Fleet's inventory cannot see running processes.
- `hosts`: the host list could not be read in full. The reason is `budget_spent`, `partial` (a page brought no new host) or the error code of the failed page.
- `host-software`: a host listed no software rows (reason `not_visible`), so nothing on it can be matched.
- `records-left-out`: a host with an agent or such an app on it has no name the report can use, so it is left out.
- `values-left-out`: some evidence values (a path, a publisher, a version) were left out because the report does not take them.

## Feedback

Run `trustabl-discover feedback fleet`. It writes `./trustabl-discover-feedback/fleet-<date>.log` and prints a link to open an issue with the source, version and status filled in. The file lists what the connector's last recorded pass sent: methods, path templates, page counts, retries, statuses, error codes and durations, never a header, body, token, host or record id. A run keeps a record of every pass that reached its source, and the file is built from the last one. Read the file before you share it. Nothing is uploaded.
