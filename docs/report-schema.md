# Report schema

This page is for people who write or read Trustabl Discover reports. It says what a report holds, how versions work, and which version the tool sends.

## What a report holds

A report is one JSON document. It says which collector made it and when. It holds a list of observations, which are the things the collector saw: an agent, a lead (a sign that an agent exists), and in version 2 also devices, principals, grants, controls and parts. Each observation carries its own evidence. The Go package in `schema/` reads and checks reports.

A lead names the person it is tied to. In version 2 one kind of lead may leave the person out: a lead from a repo (its source starts with `repo:`) whose keys include a candidate repo key (`repo:<host/path>`). Such a lead says a repo may hold an agent before anyone is known to own it. Version 1 still needs the person, so the version 1 form of a report leaves such a lead out and counts it.

In version 2, a `run` block says which run made the report. It has `"pseudonymized": true` when the names of people, accounts and machines in the report are stand-ins, and leaves the field out when they are the real names. The addresses of such a report end with `pseudonymized.invalid`, a domain that does not exist. See [pseudonymize.md](pseudonymize.md).

In version 2, a `changes` block says what changed since the last run. The version 1 form leaves it out. [run.md](run.md#new-changed-and-gone-agents) says what counts as new, changed and gone. A field with nothing to say is left out, and all but `status` are only in a block that is `compared`.

| Field | What it holds |
|---|---|
| `status` | `compared`; `first_run`, when there was nothing to compare with; or `off`, with `--no-compare`. |
| `since` | When the last run was. |
| `oldest` | Set when a source of this run was not read by the last one. Such a source is compared with what it said before, and this is the oldest of those times. |
| `other_version` | `true` when the last run was made by another version of Discover or of its detection data. |
| `new` | The ids of the new agents. |
| `changed` | The `id` of each agent that changed, and its `facts`. A `fact` is `owner`, `band`, `stage`, `platform` (the sources that list it) or a kind of touch, such as `tool`. The first three have `was` and `now`, and an owner has only one of them when nobody was known before or is now. The others have `added` and `removed`. |
| `gone` | Each agent that is gone, as it was last known: its `id`, `name`, `agent_type`, `owner`, `devices`, `repo`, `band`, the `sources` that listed it, and when one of them last did, as `last_seen`. |
| `not_checked` | For each `source` and reason, how many agents of earlier runs are not in the report and may still be there (`agents`), and how many agents of the report may have changed (`changes`). `why` is `failed`, `not_connected`, `partial`, `not_read`, `other_place`, `no_account`, `use_only` (it shows an agent only while it is used), `not_named` (it does not name all that the agent reaches, such as a tool that is only known while the code runs), `other_version`, or `first_read` (no earlier run had read it there, so what it says of an agent may be old). |
| `first_read` | For each `source`, how many `agents` it found where no earlier run had looked. With `other_version`, only another version had. |

## Versions

The schema has whole-number versions, written as strings: "1" and "2".

Version 1 is frozen. Version 2 adds to it: new observation kinds, new fields, new evidence and key forms, and report blocks. Each version 2 observation must also name its connector and role. Every rule of version 1 still holds in version 2, except that a lead for a candidate repo may leave the person out (see above).

Each version has a golden set in `schema/testdata/v1` and `schema/testdata/v2`. These are the exact bytes a writer or reader in any language can test against. To check a set without Go:

```sh
cd schema/testdata/v2 && sha256sum -c digests.txt && sha256sum digests.txt
```

The last line is the digest of the set. It must match the digest pinned in the tests of the `schema` package.

The HTML report holds the version 2 report beside page data with its own version. See [html-report.md](html-report.md).

## Later additions

A version is frozen when a release first writes it. After that, its golden set and its digest never change.

Anything a frozen version does not take goes into the next version. That means a field, a kind, an evidence kind, a key form, or a value in a closed list. The next version keeps every rule of the one before it.

## What a Console accepts

The tool pushes the version 1 form of a report. Every Console reads it. [push.md](push.md) says how a push works.

A Console that reads only version 1 refuses a version 2 report whole. It refuses it by the first field it does not know, or by the version. Once a Console reads version 2, its version refusal names the versions it reads. This build always sends the version 1 form, so a version refusal stops the push. A version refusal that names no versions means the Console reads version 1 only.

## How long version 1 stays

A Console reads version 1 for at least 12 months after the first Console release that reads version 2. It keeps reading it for as long as a supported collector still sends it.

## Limits per request

One request holds at most 1,000 observations and 2 MiB. The tool splits a larger report into parts.
