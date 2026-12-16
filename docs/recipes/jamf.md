# Jamf Pro

**Not yet run.** This script has not run through Jamf Pro yet. It runs as root on Linux and macOS in this repository's CI, against a local archive and a fake Console; [how they are tested](README.md#how-they-are-tested) says more.

Jamf Pro runs [jamf/trustabl-discover.sh](jamf/trustabl-discover.sh) as root on each Mac once a day. It is the [Fleet](fleet.md) script with another token line, and works the same way: it installs Trustabl Discover when the version differs from `V`, after checking the archive against the SHA-256 beside it, scans the Mac into a report file only root can read, writes an attempt marker, sends the report to your Console, and removes the report when it ends. Its folder, `/Library/Application Support/Trustabl Discover`, holds only the program and the marker.

The script reads the token from `/Library/Trustabl/collector-token`, a file only root can read, placed by a small package. It does not take the token as a script parameter, because Jamf Pro passes parameters as arguments, which other processes on the Mac may read while the script runs.

## What you need

- The Console's token for the `discover-endpoint` collector. Every Mac uses the same token, which can only send reports under that name. See [push.md](../push.md).
- A way to build a package on a Mac, for the token.

## Set it up

1. Build the token package on a Mac, from a file named `collector-token` that holds the token alone on one line:

   ```sh
   mkdir token-root
   cp collector-token token-root/collector-token
   chmod 600 token-root/collector-token
   pkgbuild --root token-root --install-location /Library/Trustabl \
     --identifier com.example.trustabl.collector-token --version 1 \
     --ownership recommended trustabl-collector-token.pkg
   ```

   Upload it under Settings > Computer management > Packages, and install it on the Macs with a policy.
2. In the script, replace `corp.test` with your staff's email domain and `https://console.corp.test` with your Console's address. Before you scan staff machines, read [deploying-to-employees.md](../deploying-to-employees.md).
3. Add the script under Settings > Computer management > Scripts.
4. Add a policy that runs the script, with the Recurring Check-in trigger and the execution frequency Once every day, scoped to the Macs to scan.

## What you see

The policy log shows the script's exit code and output: notes, the scan's summary and the Console's answer, never the token or the report.

| Exit code | Meaning |
|---|---|
| 0 | The report was sent. |
| 3 | No home folder on the Mac could be read. Nothing was sent. |
| 6 | The push failed, for example because the Console refused the token. Nothing was sent. |

When the scan exits 5, part of the Mac was not read: the script still sends what was read. Any other exit code means a step before the scan failed, such as the download or the SHA-256 check, or the token file was missing. When a Mac sends no report for two days, twice `--interval-seconds`, the Console shows it as not reporting, never as clean.

## Updating

Change `V` and `SHA` together. With each release, the script here is pinned to it, so copy both lines from here, after checking the archive as [verifying-releases.md](../verifying-releases.md) shows. To change the token, build the package again with a higher `--version`.
