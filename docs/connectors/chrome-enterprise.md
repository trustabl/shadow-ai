# Chrome Enterprise

Source id `chrome-enterprise`. Fills: found, identity. Mode: snapshot.

**Untested, use at your own risk.** This connector has never run against a real Google account. Its tests run against a fake server built from the vendor's documented API. If you run it, please [send feedback](#feedback).

It reads the Chrome browsers and profiles your company manages, for AI agents that people run as browser extensions. For each one it says who is signed in, on which machine, which version, which permissions it asks for and how it was installed. An extension counts only when its id is in the signatures bundle. Any other extension is counted and never named.

An extension that the machine scan or Fleet also finds on the same machine is one agent, not two.

## What it reads

- `GET /v1/customers/{customer}/chromeBrowsers` (50 per page): the machines whose Chrome is enrolled. For each machine: Google's id for it, the id Chrome enrolled with, its name, serial number, system and version, when it last reported and was last active, the user an admin noted for it, how many extensions Google counts on it, and whether Google marks the record as shared by several machines. For each profile in its browsers: the channel, the signed-in address, when it last reported, and each extension's id, version, permissions, install type, whether it is off and what the policy says about it.
- `GET /v1/customers/{customer}/profiles` (200 per page, in the order of their ids): the managed profiles. For each: its id, the person's address and Directory id, the id and name of its machine when that is enrolled, the system, the channel, when it last reported, and each extension's id, version, permissions, install type and whether it is off.
- `POST /token` on Google's OAuth server: access tokens for the service account.

Each request names the fields it wants, so Google does not send the rest. An extension's name, description and home page, a profile's name and folder, and a browser's path are never asked for. Serial numbers go into the report as hashes only.

## How an extension is shown

- **The machine.** Machines are matched with other sources by serial number, never by name. Chrome sends a serial number from Windows. On a Mac, the id Chrome enrolls with is the Mac's serial number, so that is used. Chrome sends none from Linux.
- **The person.** The address signed in to the profile, which can be a personal one. On a machine this person is a suggested owner, unless an admin noted an address as the machine's user in the Admin console: then that person is the owner.
- **A managed profile on a machine that is not enrolled, or was not read.** The extension is listed once for the person the profile belongs to, with no machine. A profile that is in both lists is counted once.
- **Permissions.** What the extension asks for, optional permissions included. A permission for every address reads "all sites". An address pattern is shown as its host, never its path.
- **Status.** How it was installed, then what the policy says, then whether it is off:

| In the JSON report | What Google says |
|---|---|
| `installed-by-admin` | Installed by policy. |
| `installed-normally` | Installed by a person, or it came with the browser. |
| `loaded-unpacked` | Loaded from a folder, as a developer does. |
| `sideloaded` | Installed from outside Chrome, as another program on the machine can do. |
| `installed-several-ways`, `installed-another-way`, `install-way-not-given` | Several install types, one with no name of its own, or none given. |
| `...-policy-says-force`, `...-policy-says-block` | The policy says the extension should be forced, or should be blocked. |
| `...-turned-off` | The extension is off. Google's reference says of the profile list that the person turned it off, and of the browser list only that it is off. |

The HTML page says the same in words.

A policy that says an extension should be blocked is not listed as a control. Google's field says what the policy wants, not that Chrome did it.

## Set it up

1. **Turn on reporting.** Chrome sends its extensions only where reporting is on, and it is off by default. In the Google Admin console, turn on managed browser reporting for enrolled machines (the policy `CloudReportingEnabled`) and managed profile reporting for managed profiles (`CloudProfileReportingEnabled`, Chrome 130 or newer). Chrome then sends a report every 24 hours unless you set another time.
2. **Make a service account.** You need a Google Cloud project with the Chrome Management API enabled, and a service account with a JSON key. The one you made for [Google Workspace](google-workspace.md) works here too.
3. **Delegate the two scopes** below to it, in the Admin console under Security > Access and data control > API controls > Domain-wide delegation.
4. **Name an admin for it to act as.** For the browser list, Google asks for the privilege Services > Chrome Management > Settings > Managed Browsers, where Read is enough. Its pages do not say which privilege the profile list needs.

| Field | Variable | Needed | What it is |
|---|---|---|---|
| admin_email | `TRUSTABL_CHROME_ENTERPRISE_ADMIN_EMAIL` | yes | The address of the admin the service account acts as, in lowercase. |
| customer | `TRUSTABL_CHROME_ENTERPRISE_CUSTOMER` | no | `my_customer` (the default) or the account's customer ID. |
| service_account_key | `TRUSTABL_CHROME_ENTERPRISE_SERVICE_ACCOUNT_KEY` | yes | The service account's JSON key file, as Google downloads it, with an RSA private key. |

Google's pages say `my_customer` works for the browser list and do not say it for the profile list. If the profiles cannot be read, set `customer` to the account's customer ID.

The connector never uses the `token_uri` in a key file. The token endpoint is always Google's.

Detect finds a key only: the file named by `GOOGLE_APPLICATION_CREDENTIALS`, else gcloud's `application_default_credentials.json` (in `CLOUDSDK_CONFIG` or the default gcloud folder). It uses a file only when it is a service account key, so a person's own credentials file is passed over. It returns no admin address: you give that. With a client it checks the key with one token request for the service account itself, and keeps nothing from the answer. It also notices the file that enrolls Chrome on Linux and on a Mac as a sign that Chrome is managed. It does not read that file. Run `trustabl-discover connect chrome-enterprise` to store a credential in the keychain.

## Least permissions

Delegate exactly these two scopes:

- `https://www.googleapis.com/auth/chrome.management.browsers.readonly`
- `https://www.googleapis.com/auth/chrome.management.profiles.readonly`

Each list asks for its own token, so with one scope delegated the other list is a gap and the first is still read. The connector asks for nothing broader and sends only reads.

## Footprint

| Call | How many per run | Notes |
|---|---|---|
| `POST /token` | 2 | One for each list. A refusal is not retried except a busy answer. |
| `GET /v1/customers/{customer}/chromeBrowsers` | 1 for each 50 machines | More if Google sends fewer per page. |
| `GET /v1/customers/{customer}/profiles` | 1 for each 200 profiles | More if Google sends fewer per page. |

A company with 5,000 enrolled machines and 5,000 managed profiles takes about 127 requests. A busy answer that is tried again counts as a request. The request budgets are 10 for the API `google-oauth` and 3,000 for `chrome-management` per pass. Every run reads both lists from the start.

## Audit events

The connector requests access tokens as the admin it acts as and reads the two lists. It sends only reads. Whether Google records these reads in its own audit log is not verified. Check your Admin console audit log after a first run.

## What it cannot see

- `chrome-unmanaged`: other browsers, such as Edge, Brave or Firefox, and Chrome that is not enrolled and has no managed profile. This is always listed.
- `chrome-extensions-unreported`: some machines or profiles list no extensions. Chrome sends them only where reporting is on, and only for a profile in use, so this does not mean there are none.
- `chrome-extensions-not-listed`: Google counts extensions on some machines and does not list them, so they were not read. Please [send feedback](#feedback) if you see this.
- `chrome-browsers`: the enrolled machines could not be read, or not to the end of the list. Delegate the browser scope, and act as an admin who may read managed browsers. Also named when the Chrome Management API is not enabled. An extension on a machine that was not read can still come from the profile list. It is then listed by person with no machine, and shows twice when another source finds it on that machine.
- `chrome-profiles`: the same for the managed profiles, with the profile scope.
- `chrome-serials`: some machines have no serial number, as every Linux machine does. One that another source lists too shows twice.
- `chrome-unnamed`: a machine has no name, or an AI extension is in a managed profile that gives no address. The report needs one or the other, so these are left out.
- `chrome-shared-machines`: Google marks a record as one that may stand for several machines. Machines copied from one image look like this.
- `values-left-out`: some versions or permissions were left out because the report does not take them.

Not verified, because it has never run against a real account:

- Google's own sample answer for the browser list shows neither the browsers nor the serial number, though its reference says the list has both. A run that meets this names `chrome-extensions-not-listed`.
- That on a Mac the id Chrome enrolls with is the serial number is read from Chromium's source code, not from Google's API pages.

## Feedback

Run `trustabl-discover feedback chrome-enterprise`. It writes `./trustabl-discover-feedback/chrome-enterprise-<date>.log` and prints a link to open an issue with the source, version and status filled in. The file lists what the connector's last recorded pass sent: methods, path templates, page counts, retries, statuses, error codes and durations, never a header, body, token, host or record id. A run keeps a record of every pass that reached its source, and the file is built from the last one. Read the file before you share it. Nothing is uploaded.
