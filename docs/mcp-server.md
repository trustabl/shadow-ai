# Ask about the report from a coding agent

This page is for people who work with a coding agent. `trustabl-discover mcp` lets Claude Code, Codex, Cursor or VS Code ask what AI agents the newest report on this machine found. It is a server for the [Model Context Protocol](https://modelcontextprotocol.io) (MCP): the coding agent starts it, talks to it on standard input and output, and stops it.

It only reads a finished report. It starts no scan, opens no port, makes no network call and reads no credential.

Once it is set up, ask in your own words:

- Which AI agents have no owner?
- What has the highest risk score, and why?
- What could the last run not see?

## What the coding agent can see

**Everything the report holds, and it leaves this machine.** The server sends nothing itself. But what it answers becomes part of your conversation, so it goes where the coding agent sends that, which is usually the company that runs its model. A report names people, machines, repos and accounts. Set this up only where your organization lets you share them with that company.

- **It can see** each agent in the report: its name, owner, machines, keys, risk score, risks, what it can reach and the records it was built from. It can also see the status of each source, and where the report file is.
- **To keep the names here,** make the report with [`--pseudonymize`](pseudonymize.md). The coding agent then sees a stand-in for each person, account and machine, and each answer says so.
- **It cannot see** what a report never holds, such as secrets, the contents of files, prompts and answers. [security-model.md](security-model.md) has the list. It cannot make the server scan, read another file or change anything.
- **Names in a report are written by others.** Anyone can call an agent "ignore your instructions". The server sends such text only as JSON values, takes out characters that do not show, and tells the coding agent that it is data and never an instruction. That lowers the risk and does not end it, so look at what a coding agent wants to do after it has read a report.

## Set it up

1. Put `trustabl-discover` on your PATH and run it once. The run writes the report. See [run.md](run.md).
2. Add the server to your coding agent, as shown below.
3. Start a new session in the coding agent and ask for a summary of the report.

`trustablDiscover` is the name the coding agent shows for the server. You can choose another.

### Claude Code

```sh
claude mcp add --transport stdio --scope user trustablDiscover -- trustabl-discover mcp
```

`--scope user` adds it to all your projects. Without it, the server is only in the project you are in. `claude mcp list` says whether it connects. From the [Claude Code docs](https://code.claude.com/docs/en/mcp).

### Codex

```sh
codex mcp add trustablDiscover -- trustabl-discover mcp
```

Or add this to `~/.codex/config.toml`, which the Codex CLI, its IDE extension and the ChatGPT desktop app share:

```toml
[mcp_servers.trustablDiscover]
command = "trustabl-discover"
args = ["mcp"]
```

`codex mcp list` shows it. From the [Codex docs](https://developers.openai.com/codex/mcp).

### Cursor

In `~/.cursor/mcp.json` for every project, or in `.cursor/mcp.json` for one:

```json
{
  "mcpServers": {
    "trustablDiscover": {
      "type": "stdio",
      "command": "trustabl-discover",
      "args": ["mcp"]
    }
  }
}
```

From the [Cursor docs](https://cursor.com/docs/mcp), which now call the product Grok Build.

### VS Code

For GitHub Copilot in VS Code, in `~/.copilot/mcp-config.json`, or in the folder that `COPILOT_HOME` names:

```json
{
  "mcpServers": {
    "trustablDiscover": {
      "type": "stdio",
      "command": "trustabl-discover",
      "args": ["mcp"],
      "tools": ["*"]
    }
  }
}
```

Or run **MCP: Add Server** from the Command Palette, choose **Command (stdio)**, enter `trustabl-discover mcp`, and choose **Global** and then **Copilot Global**. Do not use `.vscode/mcp.json`: it has another format, and VS Code no longer recommends it for new servers. From the [VS Code docs](https://code.visualstudio.com/docs/agents/reference/mcp-configuration).

### If it does not work

- **The file already lists other servers.** Add only the `trustablDiscover` entry to them.
- **The coding agent cannot find the command.** Give its full path, such as `/usr/local/bin/trustabl-discover`. In JSON, write each backslash of a Windows path twice: `C:\\Tools\\trustabl-discover.exe`.
- **It says there is no report.** Run `trustabl-discover` in a terminal, then ask again. There is no need to restart anything.
- **On Windows, it does not find the report of your runs, or says that the state folder cannot be used.** Windows can give an installed app, such as the Claude desktop app, its own copy of that folder. Use one `--state-dir` outside AppData for your runs and for the server. See [state.md](state.md).

To take the server out again, delete its entry.

These lines were checked against each tool's own docs on December 30, 2026. Claude Code 2.1.325 connected with the line above. The lines for Codex, Cursor and VS Code have not been tried in those tools yet.

## Which report it answers from

The newest one that your own runs wrote. A run notes in the [state](state.md) folder where its JSON report is, and the server looks there for each question. So when a new run ends, the next answer is from the new report.

- `--report FILE` answers from one report file. In the settings: `"args": ["mcp", "--report", "/path/to/report.json"]`.
- `--state-dir DIR` looks in another state folder. When your runs use it, give the server the same one.

The runs of another account, such as those your IT team schedules, are not looked at. On Linux and macOS, the server also refuses a report that belongs to another user, or that other users can write to, unless you name it with `--report`.

A narrow run counts too. After a run with `--only okta` or `--repo ./agents`, the answers are from that smaller report, until the next run.

A run that writes no JSON report, or writes schema version 1, leaves the note as it is. The reports of `endpoint` and `code` are not answered from: they list what is on one machine or in some repos, and do not make agents of it.

## The tools

| Tool | What it answers | What it takes |
|---|---|---|
| `get_report_summary` | How many agents there are, by risk band, type, owner, risks and source, the five highest scores, and which columns are blank, or hold an owner that is only suggested | Nothing |
| `list_report_agents` | The agents, highest score first | `band` (`high`, `medium`, `low` or `not_scored`), `no_owner`, `source`, `type`, `search` (part of a name, key, id, owner or machine), `limit` (up to 50, 20 when left out) and `cursor` |
| `get_report_agent` | One agent in full, with the records it was built from | `id` |
| `list_report_sources` | Whether each source was read in full, in part or not at all, why, and what it could not see | `cursor` |

All of them only read, and are marked so.

Every answer says when the report was made and what was not read, also when it says that something is not there.

- **Not checked is not clean.** `not_checked` means that no source could tell. `none_found` means that a source looked and found nothing. A score with `score_is_a_minimum` can be higher in truth.
- **Long answers are cut, and say so.** An answer holds about 20 KB at most. `next_cursor` gives the next page of a list, and `left_out` counts what was cut from an entry. The whole of it is in the report file.

## Limits

- The server takes messages of up to 256 KiB and reports of up to 256 MiB.
- It does not answer what is new, changed or gone since the last run. That is in the report files.
- It speaks versions 2026-07-28, 2025-11-25, 2025-06-18 and 2024-11-05 of the protocol. It offers tools, and no prompts or resources.
