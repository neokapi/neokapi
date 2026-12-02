# Performance

kapi should answer most commands at once, and say what it is doing when it
cannot. This page sets the latency budgets, records where the time goes today,
and lists the work that closes the gap. `make perf-budget` measures the
budgets on this repository (`scripts/perf-budget.py`, `scripts/perf-budgets.json`).

## Budgets

Measured on this repository: about 1,830 files, 11,000 check units, one target
language. A generated project of about 20,000 files is the second reference
once it exists.

| Kind of command | Budget |
| --- | --- |
| A single-file question (`look`, `check`, `context <file>`), `version`, `help`, a term or memory lookup | under 100 ms |
| A whole-project command when nothing changed since the last run (`look`, `status`, `check`, `up --plan`) | under 1 s |
| The same commands after an edit | proportional to what changed, not to the project's size |
| A cold run (first run, after a rule change, after an upgrade) | uses every core |
| Any command that runs longer than 150 ms on a terminal | shows a progress line within 150 ms |

A warm measurement follows a run of the same command with nothing changed. A
cold one starts with the checkout's state removed (`$KAPI_DATA_DIR/checkouts`).
`make perf-budget` reports by default; `PERF_ENFORCE=1` fails on a measurement
over budget.

## Where the time went (2026-12-02)

Measured on this repository with kapi built from main before the first round
of fixes, then after it.

| Command | Before | After round one |
| --- | --- | --- |
| `kapi status` | 6 min 28 s, no output until the end | 4.9 s |
| `kapi up --plan` | over 6 min, no output | 1.1 s |
| `kapi check --ship` | about 10 min, no output | 47 s |
| `kapi check` | 28 s | 4.7 s |
| `kapi look` | 48 s, no output until the end | 11 s |
| `kapi look <file>` | 1.2 s | 0.18 s |
| `kapi check <file>`, `context <file>` | 0.4 to 0.5 s | 0.1 s |

The after column is `make perf-budget` on main at 27ff4f8b9, warm. Every
whole-project command now shows a progress line on a terminal, at about
0.25 s in an environment with several plugins installed.

Round one removed work that a single run repeated:

- **Review feedback per unit.** `status`, `up --plan` and the ship gate built
  the review feedback for every unit by resolving the whole project and
  opening the project store again, which is quadratic in the number of files.
  One index per walk now answers every unit.
- **Canaries per file.** The voice canary ran once per file. Its outcome
  depends only on the voice profile and the terms, so it now runs once per run.
- **Reads per command.** `kapi look` read every file, then the check read every
  file again. Each file is now read once and handed to the check.
- **One file, whole tree.** A single-file command walked the whole tree to find
  the file's collection. It now matches the file against the collection
  patterns and reads only the directories on the way to it.
- **The check loop.** The check walked files one at a time, ran each tool
  through a goroutine and three channels per block, resolved each file's
  governance point about eleven times, and copied every concept for every
  terms lookup. Files are now checked on a pool of workers and reported in
  their original order, tools are called directly, governance points are
  resolved once per run, and terms lookups are cached.
- **Progress.** `look`, `status` and `up --plan` show one progress line: a
  spinner, the current phase, a count where one is known, and the elapsed time.
  A loop inside a command shows as a phase of the command's line.

## What still costs time

- **Every run starts from zero above the parse cache.** The parse cache
  (content hash, modification time and size per file) replays an unchanged
  file instead of parsing it. Nothing else is kept between runs: the content
  resolution, the check findings, the coverage tally and the review queue are
  computed again each time, so a warm `kapi look` still checks every unit.
- **Start-up.** A project command spends about 150 ms before it runs, most of
  it plugin discovery and project setup. A command with nothing to do still
  pays it.
- **`check --ship`.** Its gates check the voice and the terminology over
  every target and source block, then run the bound checks again; about 47 s
  on this repository.

## The work that closes the gap

Each step is judged by `make perf-budget` before and after.

1. **A persistent project index.** Keep the file inventory in the checkout's
   state: each file's modification time, size and collection. A directory
   whose modification time has not changed is not read again, and a git
   checkout can take its file list from the git index. Single-file commands
   and the content resolution become near-free.
2. **A check result cache.** Keep each block's findings, keyed by the block's
   content hash and a fingerprint of the rules that apply to it at its point.
   The context fingerprint the staleness gate already computes is that
   fingerprint. An unchanged block under unchanged rules is not checked again,
   and a rule change invalidates only the blocks it covers.
3. **Cached summaries.** Keep the coverage tally and the review queue per
   collection and locale, keyed by their inputs, and update them as blocks
   change.
4. **A cheaper start-up.** Cache plugin discovery by the plugin directories'
   modification times, and load registries a command does not use lazily.
5. **A long-lived engine, only if steps 1 to 3 fall short.** Kapi Desktop and
   the MCP server already stay running and can hold the index in memory. A
   background process for the command line is the last resort: it brings
   staleness and lifecycle problems of its own.

## Rules for new code

- Resolve the project's content once per run and pass it down. A per-file or
  per-unit loop that calls `ResolveContent`, `UnitsFromProject` or
  `OpenProjectState` is the pattern that made `status` quadratic.
- A cache lives for one command run, on the `App` or on a value threaded
  through. Kapi Desktop and the MCP server are long-lived and call the same
  host functions, so process-wide caches go stale there.
- A loop that can run longer than 150 ms takes a progress reporter
  (`App.NewProgress`), or a phase of the command's line (`App.StartProgress`).
- `KAPI_CPUPROFILE=<file>` writes a CPU profile of a command and
  `KAPI_TRACE=<file>` a runtime trace (`go tool trace`). A trace shows time a
  CPU profile does not: waits on locks, channels and system calls.
