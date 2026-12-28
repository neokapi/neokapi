# Performance

Most commands should finish at once, and show their progress when they
cannot. This page sets the latency budgets, records where the time goes today,
and lists the work that closes the gap. `make perf-budget` measures the
budgets on this repository (`scripts/perf-budget.py`, `scripts/perf-budgets.json`).

## Budgets

Measured on this repository: about 1,830 files, 11,000 check units, one target
language. A generated project of about 20,000 files is the second reference
once it exists.

| Kind of command | Budget |
| --- | --- |
| A single-file question (`explain`, `check`, `context <file>`), `version`, `help`, a term or memory lookup | under 100 ms |
| A whole-project command when nothing changed since the last run (`explain`, `status`, `check`, `up --plan`) | under 1 s |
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
| `kapi explain` | 48 s, no output until the end | 11 s |
| `kapi explain <file>` | 1.2 s | 0.18 s |
| `kapi check <file>`, `context <file>` | 0.4 to 0.5 s | 0.1 s |

The after column is `make perf-budget` on main at 27ff4f8b9, warm. Every
whole-project command now shows a progress line on a terminal, at about
0.25 s in an environment with several plugins installed.

Round one removed work that a single run repeated:

- **Review feedback per unit.** `status`, `up --plan` and the ship gate built
  the review feedback for every unit by resolving the whole project and
  opening the project store again, which is quadratic in the number of files.
  One index per walk now serves every unit.
- **Canaries per file.** The voice canary ran once per file. Its outcome
  depends only on the voice profile and the terms, so it now runs once per run.
- **Reads per command.** `kapi explain` read every file, then the check read every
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
- **Progress.** `explain`, `status` and `up --plan` show one progress line: a
  spinner, the current phase, a count where one is known, and the elapsed time.
  A loop inside a command shows as a phase of the command's line.

## What still costs time

- **After an edit.** A change to one file misses the project snapshot, and
  the run then pays the per-file work of a warm run: each file's governance
  and freshness in the check, and every source and translation the review
  queue reads through the parse cache; see [`kapi explain`](#kapi-explain).
- **`kapi status` after an edit.** A served report takes about 0.6 s: the
  units are resolved and the sync, conflict and venue lines are read each
  time. After an edit it runs the bound checks and measures the coverage
  again, about 3 s on this repository.
- **Start-up.** A project command spends about 150 ms before it runs, most of
  it plugin discovery and project setup. A command with nothing to do still
  pays it.
- **`check --ship`.** Its gates check the voice and the terminology over
  every target and source block, then run the bound checks again; about 47 s
  on this repository.

## The work that closes the gap

Measure each step with `make perf-budget` before and after.

1. **A persistent project index.** Done for the directory listings; see
   [The content index](#the-content-index). A git checkout could take its
   file list from the git index.
2. **A check result cache.** Done for a check of the whole project; see
   [The check cache](#the-check-cache), and for the whole result of `explain`
   and `check`, [The project snapshot](#the-project-snapshot).
3. **Cached summaries.** Keep the coverage tally and the review queue per
   collection and locale, keyed by their inputs, and update them as blocks
   change.
4. **A cheaper start-up.** Cache plugin discovery by the plugin directories'
   modification times, and load registries a command does not use lazily.
5. **A long-lived engine, only if steps 1 to 3 fall short.** Kapi Desktop and
   the MCP server already stay running and can hold the index in memory. A
   background process for the command line is the last resort: it brings
   staleness and lifecycle problems of its own.

## The content index

Content resolution keeps each directory's listing in the checkout's state, at
`<checkout>/work/cache/content-index.gob` (`core/project/listings.go`), and
lists a directory from it while the directory is the one recorded: a
directory, not a link, with the same modification time and file number, and a
modification time older than the recording by two seconds. Creating,
removing or renaming an entry changes its directory's modification time, so
only the directories that changed are read. The walk is otherwise the one
`ExpandGlobs` always runs: the excludes, the ignore rules, the claims order
and the link rules apply to the names as they do to names it reads. A
directory swapped for a link changes its parent's listing, which is read
again, and the walk applies the link rules there. The index gives the walk names
and opens nothing. Each directory is stated through a root on its parent,
which the walk keeps open for the directories on its current path, so a link on
the way never leads the check out of the project.

The index is written only when a resolution changed it: a listing read that
differs from the recorded one, a recorded listing that can now be trusted, or
a directory the walk no longer reaches. It joins a cache directory that
another part of kapi made, so a run that only looks (`kapi run --explain`)
creates no state. On this repository it takes the content resolution from
250 ms to about 80 ms. Every surface built on host keeps it
(`project.KeepContentIndex`); `KAPI_NO_CONTENT_INDEX=1` switches it off.

## The project snapshot

`kapi explain` and a check of the whole project keep their result beside a
fingerprint of what it was computed from, at
`<checkout>/work/cache/snapshots.db` (`host/projectsnapshot.go`), and serve
it again while the fingerprint is unchanged. A served run reads no file and
resolves no governance: on this repository, a warm `explain` takes 0.31 s
and a warm `check` 0.46 s, of which decoding the stored report is 0.1 s. The
input files are stated through roots on their directories, a directory at a
time, and the stores through roots on theirs.

**The fingerprint** contains:

- the build (as in the check cache key) and every plugin's fingerprint;
- the project manifest's path and bytes, the working directory, the data and
  configuration directories, the run's format, encoding and source language,
  and every `KAPI_*` variable except `KAPI_CPUPROFILE` and `KAPI_TRACE`;
- the result's own inputs: for `explain`, the content resolution (each file's
  path, format and claiming entries); for `check`, the check cache's run key;
- each file the result reads, by size, modification time and file number:
  the resolved content, every translation the units name, present or not,
  and the ignore files at the root;
- for a project that turns the grammar rule on, the version of its model and
  whether the rule can run;
- every file of the stores: the workspace (the registry, the operation log,
  each project's context store), the configuration directory (named terms
  stores and settings) and the checkout's state apart from its caches. A
  write-ahead log is recorded by its size and header, because it is created each
  time its database opens, and an empty one is left out. A kept or dropped
  rule, a review decision and a `kapi context sync` pull each write the
  operation log, so each changes the fingerprint.

A fingerprint is trusted only when every input is older than it by two
seconds. A result is recorded only from a run whose fingerprint was trusted
and unchanged when it ended, so a run that wrote to a store (usage counts, a
first suggestions pass) records nothing, and the next run records the result.

**Time.** Governance depends on the instant a run resolves it at: a `kapi.yaml`
profile's window, and the `valid_from` and `valid_to` the terms, the graph
edges and the context operations have. A recorded result contains every such
boundary in `kapi.yaml` and the stores, read when the stores change: the
columns of those names in every store database, and the keys of those names
in the JSON of payload and property columns. A result computed at one
instant is served at another only when no boundary lies between them.

**What is served.** For `explain`, the files, the counts, the rules and the
languages line; the suggestions and the steps are read each time. For
`status` (without `--review` or `--ship`), the coverage of each language and
the source readiness, over a fingerprint that contains each unit's source and
translation and the units themselves; the venue, the sync line, the
conflicts and the warnings are read each time. For a
check, the report, with this run's time in its evaluation, and the warnings
the run wrote about content it could not read. The usage counts the check
records are not recorded again, which is right because a snapshot is kept
only from a run that left the stores as it found them.

**Not kept:** a check of named files or of a diff, a check the Overview runs
(it counts blocks from the check's files as they pass), `--target`,
`--voice`, a check in which the plugin of the grammar rule stopped with an
error, and any run with the check cache off. `KAPI_NO_PROJECT_SNAPSHOT=1`
switches the snapshot off alone.

`host/projectsnapshot_test.go` requires a served Overview and a served check
to equal one computed without any cache, and requires a run to compute again
after each change that must miss the snapshot: an edited file of the same size,
an added, renamed and deleted file, a new translation, a changed ignore file
and `kapi.yaml`, a kept rule, a review decision, another build, and a validity
window closing between two runs. `core/project/listings_test.go` tests the
content index for the same equivalence over added, removed and renamed files
and directories, a directory replaced by a file, and a directory replaced by
a link out of the root. `host/statussnapshot_test.go` tests `status` for the
same equivalence, in text and JSON, after a new and a removed translation.

## The check cache

A check of the whole project (`kapi check` with no files, and the check
inside `kapi explain`) keeps each source file's contribution to the report in
the checkout's state, at `<checkout>/work/cache/checks.db`, beside the
parse cache (`host/checkcache.go`). A file whose inputs are unchanged is
replayed: its file is not read and no analyzer runs on it.

**The unit is the file, not the block.** Several results belong to the whole
file: the voice's required patterns apply to the document, comment-layer
checks read the file's comments together, and the analyzer runs and canary
outcomes the report lists are recorded per file. A file is also the unit the
content changes in, so a per-file key is no coarser in practice.

**The key** is in three parts, and an entry is served only when all three
match.

- The run: the build (version, commit and the digest of the executable, so a
  rebuilt binary of the same version misses), the project manifest's bytes, the working
  directory and project root, the source language and encoding, `--format`,
  `--validate`, the length and pattern flags, every installed plugin's
  fingerprint (a plugin can read a format, find a language's comments, or
  leave a file with no reader), the suggestions and rules the usage counts
  read, and, for a run with the grammar rule, the version of its model and
  whether the rule can run.
- The file: its spelling, the format, reader config and comment declaration
  the project binds it to, the producer of that format, and the governance at
  both of its points: the voice profile (`profile.VoiceProfile.Fingerprint`,
  which covers the fields the wire form leaves out), a digest of the concepts
  in the terms store there, the context operations' binding and
  advisory rules, the kept renames, and the coordinates.
- The content: the size and modification time recorded with the entry, when
  they are unchanged and at least two seconds older than the recording;
  otherwise the file's digest.

The context fingerprint the staleness gate computes is not used. It drops
term rules with no replacement and the advisory marking, and both change
what a check reports.

**What an entry contains:** the file's findings, its analyzer runs with their
canary outcomes, the context records, its extraction and analyzer time, its
block counts, the uses of each suggestion's forms in its text, a digest of
each text with a link or a picture and the addresses in it, which the links of
other files' translations are compared with (`host/check_links.go`), the
plugins its reads reached, and the Overview's read of it: the arguments the
reader read it with and how many of its blocks have content. Beside the
entry, in an indexed column, the run records how many of the file's blocks
have a length finding, and whether the run is the project check the map
reads that count from (`projectRun`). On a replay, kapi adds all of these to the
report in the file's place, so the coverage line, the execution log and the
evaluation record are unchanged. The times are those of the run that
recorded the entry.

**Not cached:** a file that fails to read, a file no format claims and whose
comments nothing reads (its check fails without opening it, so it is not
stated either), a check of named files or of a
diff, `--target`, `--voice` (the similarity plugin), and a project check that
needs each file's blocks (`ComputeProjectCheck`). `KAPI_NO_CHECK_CACHE=1`
switches the cache off. Entries another build recorded are deleted when a
run opens the cache.

**Parses:** the table `parses` of the same file has the parse of each text the
grammar rule read (`host/check_grammar_parses.go`), under the text, the plugin
and the version of the model. Another build of kapi reads them too. A run of
named files uses them as well, and a parse that no run reads for 90 days is
deleted.

`host/checkcache_test.go` checks the project cold, warm and with the cache
off, and requires the same report after each change the cache must notice: an
edited file of the same size, a concept added to the terms store, a changed
voice profile, a collection moved to another channel, a check flag, and
another build.

## `kapi explain`

The Overview runs the whole-project check and takes each file's block count
from it: the check reads every file, or replays its entry in the check
cache, which records the read with the findings. A warm look reads no file.
The count is kept in the check cache rather than the parse cache because the
check looks up each file's entry anyway, and its key covers every input of
the read (the build, the plugins, the format binding and its producer, the
source language and the content). A parse cache lookup opens and checks the
whole part log of each file, and a read that fails is not recorded there.

A file no format claims is listed as not read without being read, because
detection by extension is enough. A file whose comments alone the project
declares is read for the count in the check's worker, and the count is
recorded with its entry. A file whose read fails is read again by the
Overview, which shows the reason.

The project's content is resolved once per look, and the languages line, the
rule count and the check use that resolution. The rule count finds each
file's point on a pool of workers and resolves each distinct point once.

**The review queue** is kept in the Overview's project snapshot. Its count
depends on the translations on disk, the decisions in the project store, the
editions the workspace home keeps and the document index, all of which the
fingerprint contains: the translation files by their stamps, the rest by the
stamps of the stores, which a read-only run no longer writes. A queue that
is computed reads its units on a pool of workers, and a project whose
`translate_after` level keeps nothing back reads its sources without judging
their blocks.

Two costs a computed queue paid are gone. The parse cache decoded each
document twice, once to check its part log and once to replay it; a log of
up to 8 MiB now hands the parts its check decoded to the replay. And a unit
with no translation file read its document's key from the workspace home,
which read the whole document index again for each such path; a path that is
not in the index is now looked up in the store alone, and the index is read
again only when the store has it.

`host/look_cache_test.go` runs the Overview with the check cache on and off,
cold and warm, and requires the same Overview, with no file read on the warm
run, after each change that must miss the cache: an edited file, of the same size too,
a kept rule, a review decision, and a new translation file.

## Read-only runs write nothing

Running `explain`, `check` or `status` again on an unchanged project leaves
the workspace and the checkout's state byte for byte as they were. Opening a
project registers it in the workspace (`workspace.Register`), and a
registration that changes nothing writes nothing: the registry is written
when a project is first seen, renamed or opened from a checkout not seen
before, and the last-active time a surface lists projects by is kept to
within `workspace.ActiveResolution` (an hour). So the operation log's
position moves only when the context changed, which makes it usable as a
cache key, and concurrent runs do not wait on the registry's write lock.
`host/readonly_writes_test.go` tests this for `explain`, `check` and `status`,
and `kapi/e2e/up_idempotent_test.go` for a second `kapi up`.

## Rules for new code

- Resolve the project's content once per run and pass it down. A per-file or
  per-unit loop that calls `ResolveContent`, `UnitsFromProject` or
  `OpenProjectState` is the pattern that made `status` quadratic.
- A cache lives for one command run, on the `App` or on a value threaded
  through. Kapi Desktop and the MCP server are long-lived and call the same
  host functions, so process-wide caches go stale there.
- Default text output is a summary for a person, and complete output is
  opt-in: a list that grows with the project prints at most
  `output.SummaryRows` rows in text, with counts and a closing line
  (`output.TextLimit`, `output.WriteNotShown`), and `--all` or `--json`
  gives every row.
- A loop that can run longer than 150 ms takes a progress reporter
  (`App.NewProgress`), or a phase of the command's line (`App.StartProgress`).
- `KAPI_CPUPROFILE=<file>` writes a CPU profile of a command and
  `KAPI_TRACE=<file>` a runtime trace (`go tool trace`). A trace shows time a
  CPU profile does not: waits on locks, channels and system calls.
