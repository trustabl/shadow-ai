# Pseudonymized reports

This page is for people who want to keep or share a report that does not say who the people in it are. With `--pseudonymize`, every person, account and machine gets a stand-in for its name:

```
trustabl-discover --pseudonymize
trustabl-discover --pseudonymize --push https://console.example.com
trustabl-discover endpoint --pseudonymize > machine-report.json
trustabl-discover code --repo ./agents --pseudonymize > code-report.json
```

The run reads, joins and scores with the real names, as always. It then puts the stand-ins in, once, before it writes, prints or sends the report. So the agents, counts, scores and owners are the same as without the flag. The same person has the same stand-in in every source and in every run with the same key, so you can still see that one person owns five agents.

**Pseudonymized is not anonymous.** The report still says what real people run, and somebody who knows the company can work some of it out. Read [what it does not protect against](#what-it-does-not-protect-against) before you send one on.

## What is replaced

| What | Without the flag | With it |
|---|---|---|
| An address | `dana@corp.test` | `p-hvhrsdvtrkqg@pseudonymized.invalid` |
| An account | `dana` | `p-vhxkhhjtgsdq` |
| A person's name in a text, such as an agent's name or a path | `Dana's weekly reports` | `p-vhxkhhjtgsdq's weekly reports` |
| A machine's name | `danas-mbp.local` | `m-hpgshmstjqwc.local` |
| The id a service gave a person, a machine or a grant | `201` | `id-nfwwwmgshbcz` |
| The hash of a serial number, a hardware id, or a name that does not fit an agent's id | A plain hash | A hash made with the key |
| An id the report made from any of these | `dsc_` and 16 characters | `dsc_` and 16 others |

This holds for everything the command makes: the JSON, SARIF and HTML files, what it prints, what it pushes, and the reports of `endpoint` and `code`. [`mcp`](mcp-server.md) answers from the report, so a coding agent gets the stand-ins too.

A field that names a person, an account or a machine is always replaced. Every other text is searched, such as the names of agents, tools, skills, files and repos. What goes is:

- **The names the run knows.** They come from what the sources answered, the accounts of the machine, the commits and CODEOWNERS files of the repos it scans, and the report itself. They are found the way people write them: `dana.smith`, `Dana Smith`, `danaSmith`, `dsmith` and `danas-bot`.
- **Any address,** and the account in the path of any home folder.
- **The serial number of a machine,** and the id a service gave a person or a machine.
- **A word written as somebody's,** such as the first word of `Kevin's helper`.

A shared mailbox and the account of a bot count as a person: `hr-team@corp.test` gets a stand-in like any other address. So does an owner in a tag, unless it reads as a team or as the company: `platform-team`, `acme-core`, or plain words with no first name among them, such as `Core Banking`.

The report says that it is pseudonymized: in `run.pseudonymized` of the JSON, in a property of the SARIF run, at the top of the HTML page and in the summary. Schema version 1, which a push sends and `--schema 1` writes, has no field for it. There, only the domain `pseudonymized.invalid` shows it.

## What stays

- **What the report is about:** products, tools, MCP servers, repos, files, scores, times and counts, and the names of agents apart from a person's name in them.
- **The company:** its name, domains, organizations, tenants and cloud accounts, also when it is called after a person.
- **Ids that name nobody:** those of apps, agents, commits, images and programs, and the addresses of servers.
- **Plain words that are names too.** Somebody called Grant is replaced where the text shows that a person is meant, as in `Grant's notes` or `Grant Hill`, and in the names of what belongs to Grant. `Grant access` stays.

## The key

Every stand-in is made with a secret key. The run takes the first of these:

1. **The variable `TRUSTABL_PSEUDONYM_KEY`.** It needs at least 32 characters and no spaces. `openssl rand -hex 32` makes a good one.
2. **The key an earlier run kept.** It is in the OS keychain, as the item `pseudonym-key` of the service `trustabl-discover`. Where the keychain cannot be used, as on a machine with none or over SSH on a Mac, it is in the file `pseudonym.key` in the [state](state.md) folder, which only you can read.
3. **A new key,** which the run keeps in the same place. It says so on stderr.

A run that cannot read the kept key, as from a scheduled job with the keychain locked, or cannot keep a new one, uses a key for that run alone. It says so on stderr: the stand-ins in its report match those of no other report. Do the first run with a new `--state-dir` where the keychain is open. If it is locked then, that folder gets a key of its own.

- **Each account on each machine has a key of its own.** To give a person one stand-in in the reports of many machines or CI jobs, set the same variable everywhere.
- **Keep the key as you keep a password.** Somebody with the key and a list of your people can find out who each stand-in is. Never send it along with a report. No output holds it.
- **To start again with other stand-ins,** set the variable to another key, or take the kept one away: `trustabl-discover disconnect pseudonym-key` removes it from the keychain. If the key is in the state folder, delete `pseudonym.key`. The next run makes a new key.

## What it protects against

Somebody who has only the report cannot tell who a stand-in is. Trying every name, address or serial number does not help, because that takes the key.

## What it does not protect against

- **Another report of the same company with the names in it.** What is the same in both, such as an agent's name, its repo or a time, shows who is who.
- **Somebody who can look things up.** Whoever can read a repo sees who wrote a file in it. Whoever can sign in to a service sees who made an app there.
- **A small group.** When few people could be meant, their agents can give them away.
- **A name the run was never told.** An agent called `Smithers` keeps its name when no source, account or address has that name. `endpoint` and `code` know only the names on that machine or in those repos, so they find fewer than a whole run does. Of a repo that the run clones from an organization, it knows who made the newest commit and who is in CODEOWNERS, and not who else wrote in it.
- **A spelling nobody can foresee:** a nickname, a code such as `dsm42` that no source gives as an account, or a name that a language bends, such as `Ewy` for `Ewa`.
- **A plain word or a product that is also a name,** where the text does not show that a person is meant.

Privacy laws can still treat a pseudonymized report as data about people. Ask your legal or privacy team before you rely on it.

## Good to know

- **The real names stay on this machine.** The [state](state.md) folder keeps them, because the next run joins on them and compares with them. The flag changes nothing there, so you can use it in one run and not in the next.
- **An agent that is gone loses more of its name.** The people it was called after may be gone as well, so nothing tells the run who they are. Every word of its name that is not a plain word, a product or your company gets a stand-in. The same goes for a tool, a scope or a host that no agent in the report has any more.
- **To compare two of these reports yourself,** make both with the same key. Only then does an agent have the same id in both.
- **The paths a run prints have stand-ins too.** Look for the files in the folder you gave with `--out`, or in `trustabl-discover-report`.
- **A path in the SARIF file that held a name leads to no file any more.** A tool that shows the code beside a result cannot do so for that one.
- **Send a Console one kind of report.** It takes a stand-in for a person or a machine like any other. If it also gets reports with the real names, it lists everybody twice.
- **`push` sends a file as it is.** Make the file with `--pseudonymize` first.
- **Two names have two stand-ins,** also when they mean the same: an account and an address, or two names of one machine. What the report joins with the real names stays joined. Two accounts that differ only in dots, dashes, capitals or accents share one: `jo.an` and `joan`.
- **A push goes under the name you give with `--collector`,** as you typed it, because the token belongs to that name. Do not put a person's name in it.
- **What the run prints before it has read the sources,** such as a question about a credential, can leave out only the names it knows by then: yours and this machine's.
