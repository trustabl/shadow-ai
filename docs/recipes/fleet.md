# Fleet

**Not yet run.** This script has not run through Fleet yet. It runs as root on Linux and macOS in this repository's CI, against a local archive and a fake Console; [how they are tested](README.md#how-they-are-tested) says more.

Fleet runs [fleet/trustabl-discover.sh](fleet/trustabl-discover.sh) as root on each Mac once a day. The script:

1. Reads the version on the first line of `trustabl-discover version`, and installs Trustabl Discover only when it differs from `V`, after checking the archive against the SHA-256 beside `V`.
2. Scans the Mac with `endpoint`, into a report file only root can read.
3. Writes an attempt marker, then sends the report to your Console with `push`.
4. Removes its temporary folder and the report when it ends, sent or not.

The report never travels through Fleet, which keeps only the last 10,000 characters of a script's output. The script's folder, `/Library/Application Support/Trustabl Discover`, holds only the program and the marker. The program is unpacked with `--no-same-owner`, so it belongs to root, not to the build user the archive names.

This page is about running the scan through Fleet. To read Fleet's own host inventory as a source, see [connectors/fleet.md](../connectors/fleet.md).

## What you need

- Fleet Premium, for policy automations. A trial is enough to try it.
- fleetd built with `--enable-scripts`. Script execution is off by default.
- Full Disk Access for fleetd, so that macOS lets the scan read the folders of Chrome, Edge and Brave. This has not been tried yet. See [Macs](../deploying-to-employees.md#macs).
- The Console's token for the `discover-endpoint` collector. Every Mac uses the same token, which can only send reports under that name. See [push.md](../push.md).

## Set it up

1. In the script, replace `corp.test` with your staff's email domain and `https://console.corp.test` with your Console's address. Before you scan staff machines, read [deploying-to-employees.md](../deploying-to-employees.md).
2. Add the token as a Fleet custom variable named `TRUSTABL_COLLECTOR_TOKEN`. When Fleet sends the script to a Mac, it writes the token in place of `$FLEET_SECRET_TRUSTABL_COLLECTOR_TOKEN`, so the copy on the Mac holds it while it runs. Fleet masks it in its own views, and the script never prints it.
3. Add the script under Controls > Scripts.
4. Add a policy that passes while the marker is less than a day old, and set its automation to run `trustabl-discover.sh` when a Mac fails it:

   ```sql
   SELECT 1 FROM file
   WHERE path = '/Library/Application Support/Trustabl Discover/last-attempt'
     AND mtime > (SELECT unix_time - 86400 FROM time);
   ```

Fleet has no repeating schedule for scripts, so the policy is the schedule. Fleet checks policies every hour. The policy fails a day after the last attempt, and Fleet runs the script. The script writes the marker before it sends, so the policy passes for a day, then fails anew.

Fleet runs a script automation only when a policy newly fails, up to 3 attempts, and counts again from zero once the policy passes. On a Mac where the script keeps failing before it writes the marker, Fleet stops after 3 attempts. To try again, select Reset policy on the policy's page. Or set `continuous_automations_enabled` on the policy, and Fleet runs the script on every failing result, which can mean every hour on a Mac where it keeps failing.

## What you see

Fleet shows the script's exit code and the end of its output: notes, the scan's summary and the Console's answer, never the token or the report.

| Exit code | Meaning |
|---|---|
| 0 | The report was sent. |
| 3 | No home folder on the Mac could be read. Nothing was sent. |
| 6 | The push failed, for example because the Console refused the token. Nothing was sent. |

When the scan exits 5, part of the Mac was not read: the script still sends what was read. Any other exit code means a step before the scan failed, such as the download, the SHA-256 check or reading the token. When a Mac sends no report for twice `--interval-seconds`, two days here, the Console shows it as not reporting, never as clean.

## Updating

Change `V` and `SHA` together. With each release, the script here is pinned to it, so copy both lines from here, after checking the archive as [verifying-releases.md](../verifying-releases.md) shows.

## Jamf Pro and Intune

The same script runs on Jamf Pro and Intune with another token line, which reads a file only root can read, placed by a small package. Those recipes are added after each has run on a real MDM.
