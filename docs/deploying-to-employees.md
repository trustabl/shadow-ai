# Deploying to employees

This page is for the people who run Trustabl Discover on staff machines, for example from a device management tool. It lists what a machine report says about people and devices, gives a notice you can adapt to tell staff, and covers how long to keep reports.

Rules on scanning staff machines differ by country and by employer. Check yours with your legal or privacy team before you start. This page is not legal advice.

## What a machine report holds

`trustabl-discover endpoint` prints one report on stdout. It names the machine, and it can name the people who use it.

| What | Where in the report | When it is there |
|---|---|---|
| The device name | `machine`, the `source` of each observation (`device:<name>`), the `device-name:` key and the device observation | Always. It is the host name, lower-cased, or the name given with `--machine`. |
| The operating system and its version | The device observation | Always. |
| A hashed serial number and hardware id | The `device-serial:` and `device-uuid:` keys | When the system gives them; on macOS the hardware id only. Each is a SHA-256 hash. The serial number and the id themselves are never in the report. |
| A person's address | `person` on agents and leads | When one is known (see "Who is named"). |
| The AI tools found | Agents, leads, parts and controls | Always: product names and versions, where they were found, process and extension names, which browser or editor an AI extension or plugin is in, skill, subagent, plugin, instruction file and MCP server names, hook events, permission rule counts and settings flags. Paths in a home are written with `~/` for the home folder. |

A report never holds the content of a file, the text of a skill or subagent, a hook's command line, a process's command line or environment, an MCP server's environment values, or API keys and tokens. [endpoint.md](endpoint.md) lists what each reader looks at.

In a browser, the scan looks only for AI extensions it knows. It never opens history, bookmarks, cookies, saved passwords or sign-in data, and an extension it does not know is not in the report.

The last line on stderr is a summary of counts and codes, such as `endpoint: 18 observations, 2 homes read; not covered: ...`. It names no person and no account.

## Who is named

- `--person ADDRESS` names the person who owns the machine. With one person account on the machine, that person owns the device and everything found on it. With several, they own only the machine-wide items.
- `--person-domain DOMAIN` names each account by its account name and the domain, so the account `dana` is `dana@corp.test`.
- With neither, the items in an account's home take the git email set in that home, if there is one.
- A personal AI assistant app that no person can be tied to is left out of the report, and the summary counts it as `lead_without_person`.

From a device management tool, pass the address of the machine's assigned user with `--person`, or your mail domain with `--person-domain` when account names match mail names. "Who owns what" in [endpoint.md](endpoint.md) has the full rules.

## Macs

macOS 27 keeps the folders of Chrome, Edge and Brave from a program without Full Disk Access, also when it runs as root ([endpoint.md](endpoint.md#full-disk-access-on-a-mac) says more). The scan then says so, names `no_full_disk_access` in its own report, and exits with 5.

On managed Macs, the program that starts the scan gets this access from a Privacy Preferences Policy Control profile: the payload `com.apple.TCC.configuration-profile-policy`, with the service `SystemPolicyAllFiles`. That program is the agent of your device management tool. Fleet's guide has such a profile for its agent, under [Grant full disk access to osquery on macOS](https://fleetdm.com/guides/enroll-hosts#grant-full-disk-access-to-osquery-on-macos).

**Not tried yet.** The scan ran with Full Disk Access given by hand in System Settings, and not through a profile. To see whether it works on your Macs, read what the scan prints on stderr, which most tools keep as the output of a script: without the access it has a note on Full Disk Access. A Console does not show it, because every machine sends the same list of gaps ([push.md](push.md)).

## Leave the names out

With `--pseudonymize`, the report has a stand-in for each person, account and machine, and the two hashed ids are made with a key. The same person and the same machine have the same stand-in in every report made with that key. Set one key for all machines, in `TRUSTABL_PSEUDONYM_KEY`, and keep it as you keep a password: whoever has it can find out who a stand-in is.

A report like that can still be data about people. [pseudonymize.md](pseudonymize.md) says what it protects against and what it does not.

## The reminder

When `--person` or `--person-domain` is set, `endpoint` prints one line on stderr before its summary. It names the flags that were given:

```
note: the report names people (--person-domain), and staff may need to be told about the scan. See https://github.com/trustabl/shadow-ai/blob/main/docs/deploying-to-employees.md
```

With `--pseudonymize`, the line says that the report has a stand-in for each person. A release build links this page as it stands at that release. The summary stays the last line on stderr.

## A notice for staff

Adapt this notice and send it before the first scan. Fill in the parts in brackets, and leave out what does not apply.

```text
Subject: AI tools on company machines

From [date], [company] will run Trustabl Discover on company machines
[once a day]. It lists the AI tools that are installed or running on each
machine: apps, coding assistants, and AI extensions in editors and browsers,
with their versions.
For coding assistants it also lists how they are set up, such as the names
of their plugins and skills, and whether approval prompts are turned off.

Each report holds the machine's name, its operating system, and [the work
email address of the person who uses it]. Discover reads names and settings
only. It does not read the contents of your files, and it does not keep
command lines, passwords, API keys or tokens. In your browser it looks only
for known AI extensions. It does not open your history, bookmarks, cookies or
saved passwords.

We use the reports to [keep a list of the AI tools in use at the company and
who owns each one]. They go to [team or system], and we keep them for
[period].

Questions: [contact].
```

## Retention

- `endpoint` keeps nothing on the machine. It prints its report on stdout and writes no file, no copy and no state. Only with `--pseudonymize`, and no key in `TRUSTABL_PSEUDONYM_KEY`, does it keep the key it made, and a note in the [state](state.md) folder of where the key is. Whoever keeps the report decides how long it lives. The discovery run is different: it writes report files and keeps [state](state.md) on the machine, which names agents, their owners and machines so that the next run can say what changed. With `--no-compare` it keeps only the ids and keys of agents.
- From a device management tool, write the report to a file that only root can read, push it from there, and delete the file when the script ends. Then the report sits neither on the machine nor in the tool's script log. [push.md](push.md) covers the push.
- A report pushed to a Trustabl Console is kept there. Ask the Console's operator how long it keeps them.
- Pick a period, put it in the notice, and delete older reports. For a daily scan, the newest report of each machine says what is on it now. Older ones only show history.
- Reports name people and devices. Keep them where only the people who need them can read them.
