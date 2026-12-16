---
sidebar_position: 1
title: 'Note: CLI conventions'
sidebar_label: CLI conventions
description: "The four questions every kapi command answers the same way (input, output, exit code, project mode), the command surface and its deliberate exceptions, the single config verb, and the kapi module layout."
architecture: ../../architecture/surfaces/kapi-cli.md
---

# CLI conventions

Implements [the kapi CLI](../../architecture/surfaces/kapi-cli.md).

Every kapi command answers the same four questions the same way: how it takes
input, how it emits output, what its exit code means, and what it does inside a
project. Tests enforce these contracts
(`cli/conventions_test.go`, `host/inputs_test.go`), so a new command that
breaks one fails the build.

## 1. Input {#1-input}

One resolver, `host.App.ResolveInputs` (`host/inputs.go`), backs every command
that takes file inputs. Three rules:

**Globs expand in-process.** `kapi inspect --stats 'src/**'` behaves identically on zsh,
bash and PowerShell, and whether or not the shell expanded the pattern first; a
shell-expanded list of concrete paths is just the resolved form of the same
input. Expansion uses doublestar, so `**` is recursive (which `filepath.Glob`
cannot express) and `{a,b}` alternates. A wildcard never descends into a
dot-directory; naming one (`.github/**/*.yml`) opts back in.

**Directories are content, not errors.** A directory argument expands to the
regular files beneath it, skipping hidden directories and editor junk (`~$…`
Office lock files, `._…` AppleDouble stubs). The toolbox utilities that emulate
a Unix filter (`kgrep`, `kcat`, `ksed`) keep the POSIX requirement of a
recursion flag (`-r`, and `-R` on `ksed`, where sed's `-r` means extended
regexps), because they are deliberate emulations of tools whose muscle memory
includes it.

**No input never means "block on the terminal".** Given nothing, a content verb
uses the project's tracked content set when a recipe is in scope; otherwise it
reads standard input only when stdin is actually redirected. On an interactive
terminal it reports how to give it input and exits `2`. Standard input is always
available explicitly as `-`.

## 2. Output {#2-output}

One axis, `--output-format`, with the values `text` (alias `table`), `json` and
`yaml`; `--json` and `--text` are shorthands, and `--jq <expr>` implies JSON.
Resolution is in `host/output.ResolveFormat`, and every structured result
type implements `FormatText` for the human rendering. `text` is a table for
listings and a labeled summary for single records.

`-o` is **not** the format flag. Across the tree `-o` means an output *path* or
path template (`kapi extract -o work.kpz`, `kapi memory export -o memory.tmx`,
the `{dir}{name}{ext}{lang}` template on `kapi exec <tool>`), and that meaning
is consistent, so the format axis keeps the unambiguous long spelling.

`--print-ops` is the one flag that swaps the result for a change set: on
`ksed`, on the flow verbs (`translate`, `pseudo-translate`, `run`, `up`), on
`kapi exec` for a tool that writes, and on `kapi apply` itself, it writes no
file and prints the kapi.change/v1 change set to stdout, which `kapi apply`
applies as printed.

Progress for anything that can exceed a second goes to **stderr**
(`host/progressstep.go`), so stdout stays exactly the machine-readable result:
`kapi inspect --stats --output-format json 'src/**' > out.json` writes only JSON. It stays
silent below `ProgressDelay`, is suppressed by `--quiet`, and degrades to plain
append-only lines on a pipe.

## 3. Exit codes {#3-exit-codes}

`host/exitcode.go` defines the whole vocabulary; no command invents another.

| Code | Meaning |
| --- | --- |
| 0 | success |
| 1 | operational error |
| 2 | usage error: bad flags, unreadable input, no input |
| 3 | quality gate unmet (`ErrQualityGate`) |
| 4 | a check did not run (`ErrCheckNotRun`): no content checked, or an analyzer missed its canary |
| 5 | a backend could not be reached (`ExitUnreachable`): the context backend `kapi context sync` shares through, or a change set's backend; nothing changed |
| 130 | interrupted (SIGINT) |

The grep-family utilities additionally use `1` for "no match", which is their
namesakes' contract.

## 4. Project vs ad-hoc {#4-project-vs-ad-hoc}

`ResolveProjectPath` is the single discovery path: `-p/--project` flag →
`KAPI_NO_PROJECT` opt-out → `KAPI_PROJECT` env → git-style upward walk for
`kapi.yaml`. A command is one of:

- **project-required** (`up`, `status`, `ls`, `add`, `rm`, `check --ship`):
  errors without a recipe;
- **project-or-workspace** (`extract`, `merge`): a project supplies the
  content, or a `.kpz` workspace stands in for one (`extract <sources> -o
  work.kpz`, `merge work.kpz -o out/`);
- **project-preferred** (`check`, `inspect`, `translate`,
  `pseudo-translate`, `run`): uses the project's content when given nothing,
  works ad-hoc on named files;
- **ad-hoc** (`formats`, `tools`, `flows`, `plugin`, `models`, `config`
  subcommands, the toolbox): no project involved, except that `ksed` reads a
  file under the root of the project discovery finds as `kapi apply` reads it,
  so the change set it prints applies as printed.

## Command surface {#command-surface}

Content checks and release gates have separate response shapes. Ordinary
`check` emits `kapi.check/v2`; `check --ship` groups findings under project gates.
The release checker resolves source-only content separately from source/target
pairs, including in mixed projects. Explicit files that match a declared target
retain that pairing; other named files receive source checks with their declared
reader configuration.

The terminology and rule-based release gates include `coverage.files` and
`coverage.blocks`, counting inspected content. Each gate carries a `verdict`
(`passed`, `failed` or `did_not_run`) decided by `check.Report.Decide`: a gate
with zero blocks, or whose analyzers all missed or had no canary, did not run,
and the run exits `4` whether or not `--no-fail` is set. `pass` is true only for
`passed`. Source rule checks retain `execution.analyzers`, including unsupported
semantic guidance, through the same source-check implementation as ordinary
`check`. Target coverage and staleness continue to use actual source/target pairs.

| Command | Input | Glob / dir | Format axis | Project | Non-zero exits |
| --- | --- | --- | --- | --- | --- |
| `up` | none | none | text·json·yaml | required | 1 |
| `status` | none | none | text·json·yaml | required | none (always 0) |
| `check [files…]` | positional | yes | text·json·yaml | preferred | 3 gate, 4 did not run, 1 op |
| `check --ship` | positional | yes | text·json·yaml | required | 3 gate, 4 did not run |
| `inspect [files…]` | positional, stdin | yes | text·json·yaml (+`--jsonl` stream; `--stats` prints counts) | preferred | 2 per-file |
| `translate [files…]` | positional, `-i` | yes | text·json·yaml | preferred | 1 |
| `pseudo-translate [files…]` | positional, `-i` | yes | text·json·yaml | preferred | 1 |
| `run [flow]` | `-i` | yes | text·json·yaml | preferred | 1 |
| `extract` | project content, or positional + `-o <kpz>` | yes | text·json·yaml | required, or a `.kpz` workspace | 1 |
| `merge` | `-i` (file, glob, dir), or a `.kpz` workspace | yes | text·json·yaml | required, or a `.kpz` workspace | 1 |
| `apply [changeset]` | positional or stdin | none | text·json·yaml (`--json`: kapi.change-result/v1; `--print-ops`: the change set) | preferred | 2 does not decode, 3 refused or partial, 5 unreachable |
| `pack` / `unpack` | positional archive | none | text·json·yaml | preferred / none | 1 |
| `add` / `ls` / `rm` | positional patterns | yes | text·json·yaml | required | 1 |
| `exec <tool> <files…>` | positional | yes | text·json·yaml | memory + terms bound from project | 1 |
| `kcat` / `kgrep` / `kconv` | positional, stdin | globs yes, dirs need `-r` | text·json·yaml | none | 2; kgrep 1 = no match |
| `ksed` | positional, stdin | globs yes, dirs need `-R` | documents (`--print-ops`: a change set) | discovery: a project's file is read as `apply` reads it | 2 |
| `kdiff a [b]` | 1–2 positional | none | text·json·yaml | none | 1 differ |
| `flows` / `tools` / `formats` | none | none | text·json·yaml | none | 1 |
| `plugin …` | positional name | none | text·json·yaml | none | 1; doctor 1 unhealthy |
| `models …` | positional model | none | text·json·yaml | none | 1 |
| `memory …` / `terms …` | positional / `--name`,`--local`,`--file` | `import-dir` walks | text·json·yaml | resource flags | 1 |
| `voice …` | positional / `--input-text` / stdin | none | text·json·yaml | profile flags | 3 min-score |
| `credentials …` | positional name | none | text·json·yaml | none | 1 |
| `config …` | positional key/value | none | text·json·yaml | positional form: required | 1 |
| `version` / `update` / `telemetry` / `completion` | none | none | text·json·yaml | none | 1 |
| `mcp` | protocol streams | none | protocol | preferred | 1 |

### Deliberate exceptions {#deliberate-exceptions}

Three departures are intentional and documented rather than fixed:

- **`kgrep`/`kcat` require `-r`, and `ksed` `-R`, for directories.** They are explicit
  emulations of POSIX tools, and matching their contract is what makes them
  useful.
- **`kgrep` exits 1 on no-match.** Same reason.
- **`kapi status` always exits 0.** Target-language drift is pending work, not
  failure, so the reporting command never fails on it. `kapi check --ship` is
  the explicit enforcement point; see
  [the convergence model](/kapi/convergence).

## One config verb {#one-config-verb}

`kapi config` is the only configuration command. A plugin does not ship its own:
it declares a key namespace in its manifest
(`capabilities.config_namespaces`), and kapi routes `kapi config set
<namespace>.<key> …` to that plugin's own global config file with the prefix
stripped, the same file and key the plugin already reads. `kapi config list`
spans kapi's own keys and every installed plugin's namespace.

`KAPI_CONFIG_DIR` contains plugin config files too
(`$KAPI_CONFIG_DIR/<plugin>/<plugin>.yaml`), so the in-repo isolation contract
covers namespaced writes.

## Binary layout {#binary-layout}

The `kapi` module is laid out as follows:

```
kapi/
├── go.mod                   # module github.com/neokapi/neokapi/kapi
├── cmd/kapi/                # root command wiring + telemetry reporter
├── cmd/kapi-wasm-cli/       # the browser build; registers cli.BrowserCommandSet
├── mcptools/                # the hand-authored MCP porcelain
├── preset/                  # built-in preset definitions
└── e2e/                     # end-to-end suite over the built binary
```
