# Microsoft Intune

**Not yet run.** These scripts have not run through Intune yet. In this repository's CI, the macOS and Linux scripts run as root against a local archive and a fake Console, and the Windows script installs its task and lets it run as SYSTEM; [how they are tested](README.md#how-they-are-tested) says more.

Each script scans the machine once a day as root, or as SYSTEM on Windows, and sends the report to your Console. Each installs Trustabl Discover when the version differs from `V`, after checking the archive against the SHA-256 beside it, writes the report where only root can read it (on Windows, SYSTEM and Administrators), writes an attempt marker, sends the report, and removes it when it ends. Intune shows only whether a script succeeded or failed, so the report never travels through Intune.

Every script reads the token from a file that only root can read (on Windows, SYSTEM and Administrators), never from the script itself: Intune asks that scripts hold no secrets, and admins can read a script after it is uploaded. Every machine uses the same token, the Console's token for the `discover-endpoint` collector, which can only send reports under that name. See [push.md](../push.md).

In each script, replace `corp.test` with your staff's email domain and `https://console.corp.test` with your Console's address. Before you scan staff machines, read [deploying-to-employees.md](../deploying-to-employees.md).

## macOS

[intune/trustabl-discover-macos.sh](intune/trustabl-discover-macos.sh) is the [Jamf Pro](jamf.md) script: it reads the token from `/Library/Trustabl/collector-token`.

1. Build the token package as the [Jamf Pro page](jamf.md#set-it-up) shows, and add it under Apps > macOS as a macOS app (PKG).
2. Add the script under Devices > Scripts and remediations > Platform scripts, as a macOS shell script, with Run script as signed-in user set to No and Script frequency set to Every 1 day.

Macs check in about every 8 hours, so the script runs at the first check-in a day after its last run.

## Linux

[intune/trustabl-discover-linux.sh](intune/trustabl-discover-linux.sh) installs the x86-64 build in `/opt/trustabl-discover` and reads the token from `/etc/trustabl/collector-token`.

1. Place the token in `/etc/trustabl/collector-token`, owned by root with mode 600, with the tool you use to configure machines or in the machine image.
2. Add the script under Devices > Scripts and remediations > Platform scripts > Add > Linux, with Execution context set to Root and Execution frequency set to Every 1 day.

## Windows

Intune runs a Windows platform script only once, so [intune/trustabl-discover-windows.ps1](intune/trustabl-discover-windows.ps1) installs a task that runs the daily job as SYSTEM: every day after 10:00, with a random delay of up to two hours, at the first chance after a missed day, and on battery too. It keeps the program, the job script `daily.ps1`, the token and the marker in `C:\Program Files\Trustabl Discover`, which only SYSTEM and Administrators can open, and runs the job once as soon as it is installed.

1. Package [intune/collector-token-install.cmd](intune/collector-token-install.cmd) with a file named `collector-token` beside it, holding the token, as a Win32 app (`IntuneWinAppUtil.exe -c <folder> -s collector-token-install.cmd -o <output>`). Add it under Apps > Windows with the install command `collector-token-install.cmd`, the install behavior System, and a detection rule for the file `C:\Program Files\Trustabl Discover\collector-token`. The command limits the folder to SYSTEM and Administrators before it copies the token in.
2. Add the script under Devices > Scripts and remediations > Platform scripts, for Windows 10 and later, with Run this script using the logged on credentials set to No and Run script in 64 bit PowerShell Host set to Yes.

The task's last run result, in Task Scheduler on the machine, is the job's exit code. If your tenant has licences for Remediations (Enterprise E3 or E5, Education A3 or A5, or VDA), a remediation can run the job daily without a task, but it keeps at most 2,048 characters of output.

## Exit codes

| Exit code | Meaning |
|---|---|
| 0 | The report was sent. |
| 3 | No home folder on the machine could be read. Nothing was sent. |
| 6 | The push failed, for example because the Console refused the token. Nothing was sent. |

When the scan exits 5, part of the machine was not read: the script still sends what was read. Any other exit code means a step before the scan failed, such as the download or the SHA-256 check, or the token file was missing. When a machine sends no report for two days, twice `--interval-seconds`, the Console shows it as not reporting, never as clean.

## Updating

Change `V` and `SHA` together, in the macOS and Linux scripts and in the Windows script's job. With each release, the scripts here are pinned to it, so copy both lines from here, after checking the archive as [verifying-releases.md](../verifying-releases.md) shows. When you upload a changed Windows script, Intune runs it again, which updates the job and the task.
