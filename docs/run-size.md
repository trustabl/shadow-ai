# Run size

How large a run Trustabl Discover v1 handles, what it costs in time, memory and disk, and the limits that set the ceiling.

## What v1 supports

Runs of up to **100,000 agents**, the largest size measured. Larger runs are not measured.

At that size the run's own work (correlating, scoring, and writing the JSON, SARIF and HTML reports) took 56 to 91 seconds and at most 3.6 GiB of memory. The JSON report was 166 MiB and the HTML report 167 MiB. The time the connectors take to read your sources comes on top, with about 7 seconds for each 100,000 records to check them against the report format: a connector's pass may run up to 10 minutes, a pass over the repos of a large org up to 6 hours, and the machine scan 5 minutes.

Time and memory grow in a straight line with the number of agents: each agent adds just under a millisecond and about 35 KiB of memory. The HTML report takes a quarter to a third of both: without it (`--format json,sarif`), two runs of 100,000 agents on Windows took 60 and 65 seconds and at most 2.41 GiB.

[`--pseudonymize`](pseudonymize.md) adds about half a millisecond for each agent, and a little more when the sources know thousands of people. It was measured up to 8,000 agents.

## Measured

The run's own work, a push of the result to a stand-in Console on the same machine, and the files it wrote. Each agent came with one and a half observations on average.

| Agents | Observations | Time | Peak memory | Push (parts) | HTML again |
|---:|---:|---:|---:|---:|---:|
| 1,000 | 1,500 | 1.0 s | 111 MiB | 0.3 s (1) | 0.3 s |
| 10,000 | 15,000 | 8.8 s | 411 MiB | 2.5 s (10) | 2.4 s |
| 25,000 | 37,500 | 21.6 s | 847 MiB | 7.0 s (25) | 7.3 s |
| 50,000 | 75,000 | 45.4 s | 1.61 GiB | 15.7 s (50) | 14.3 s |
| 100,000 | 150,000 | 91.3 s | 3.20 GiB | 25.2 s (100) | 26.3 s |

Time is the run's own work, up to the three reports on disk. After a push, the command writes the HTML report once more, on its own, so the page says how the push went. HTML again is that write, and about what the HTML report adds to Time.

| Agents | JSON | HTML | SARIF | SARIF, gzipped | SARIF results |
|---:|---:|---:|---:|---:|---:|
| 1,000 | 1.6 MiB | 1.8 MiB | 443 KiB | 18 KiB | 250 |
| 10,000 | 16.5 MiB | 16.8 MiB | 4.3 MiB | 151 KiB | 2,500 |
| 25,000 | 41.4 MiB | 41.7 MiB | 10.7 MiB | 371 KiB | 6,250 |
| 50,000 | 82.8 MiB | 83.4 MiB | 21.3 MiB | 734 KiB | 12,500 |
| 100,000 | 166.1 MiB | 167.0 MiB | 42.7 MiB | 1.4 MiB | 25,000 |

That is Windows 11 on a 12-core Intel Core i7-12700K (20 threads) with 32 GB of memory and an NVMe SSD, built with Go 1.26.8, on December 17, 2026. A second run at 100,000 agents took 83.5 seconds and 3.37 GiB, so allow for some spread.

On Linux (WSL 2, Ubuntu, on the same machine, limited to 8 GB):

| Agents | Time | Peak memory | Push | HTML again |
|---:|---:|---:|---:|---:|
| 1,000 | 0.6 s | 57 MiB | 0.2 s | 0.2 s |
| 10,000 | 5.5 s | 343 MiB | 1.5 s | 1.6 s |
| 25,000 | 13.6 s | 870 MiB | 4.0 s | 3.9 s |
| 50,000 | 27.6 s | 1.65 GiB | 7.9 s | 8.1 s |
| 100,000 | 55.9 s | 3.56 GiB | 15.8 s | 15.3 s |

The file sizes are the same on both.

Peak memory is what the operating system reports for the whole process at its peak: the peak working set on Windows, the peak resident set on Linux.

## The files

- **JSON** grows by about 1.7 KB for each agent at this mix. An agent seen by more sources carries more observations, and each observation adds to the file. `push FILE` reads a report of at most 256 MiB: about 150,000 agents at this mix, and fewer when agents carry more observations.
- **HTML** holds the JSON report whole, beside the page's own data, style and script, so it is the size of the JSON file plus 0.2 to 0.9 MiB. Writing it takes about as long as writing the JSON and SARIF files together, and a run with `--push` writes it twice. How long a browser takes to open a page this large is not measured. `--format json,sarif` leaves it out.
- **SARIF** holds one result for each agent declared in code, each possible agent in code that no key could name, and each repo setup with findings. Every other agent goes into the run's properties, without names. [GitHub code scanning](https://docs.github.com/en/code-security/code-scanning/integrating-with-code-scanning/sarif-support-for-code-scanning) refuses a SARIF file over 10 MB gzipped, or a run with more than 25,000 results. A report with more than 25,000 of those results therefore cannot be uploaded to code scanning. At this mix, 100,000 agents make exactly 25,000. Code scanning also keeps only the 5,000 most severe results of a run, which at this mix is reached at 20,000 agents. The gzipped sizes above come from made-up names that repeat. Real names and paths compress less, so expect a larger file.
- **The push** sends at most 1,000 observations and 2 MiB in one request: those are the schema's limits for one report sent. The local report is one file that holds every observation, so a push sends it in parts, one for each 1,000 agents and leads in these runs. The times above are for a Console on the same machine. Over a network, each part adds its round trip.

## How it was measured

The measurement runs the build step of the run command, which joins what was found into agents, scores them and finishes the report, and then writes the JSON, SARIF and HTML reports in one step, as the command does: every file is built before any is written. After the push it writes the HTML report again, as the command does after a push. The test is `TestRunSize` in `e2e/size_test.go`.

The organization is made up. Each unit is one person with four agents: a personal agent they signed in to through Entra, a Copilot Studio agent, a coding agent on their machine as Fleet lists it, and an agent in a repo. The observations have the shapes those connectors give, and every agent has keys of its own, so none of them merge. One agent in code in five has a high finding.

Not measured here: the time the connectors take to read real sources, the machine scan, the code scan and the Analyzer, and how long a browser takes to open the HTML report.

## Run it yourself

Run one size per process, because peak memory is the peak of the whole process:

```
DISCOVER_RUN_SIZE=100000 go test ./e2e/ -run TestRunSize -count=1 -v -timeout 30m
```

`DISCOVER_RUN_SIZE` is the number of agents, a multiple of 4. The test prints one line with every number in the tables. Without the variable, the test is skipped.
