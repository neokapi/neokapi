---
sidebar_position: 1
title: 'Note: CLI conventions'
sidebar_label: CLI conventions
description: "The four conventions every kapi command follows (input, output, exit code, project mode), the command surface and its intentional exceptions, the single config verb, and the kapi module layout."
architecture: ../../architecture/surfaces/kapi-cli.md
---

# CLI conventions

Implements [the kapi CLI](../../architecture/surfaces/kapi-cli.md).

Every kapi command follows the same four conventions: how it takes input, how
it writes output, what its exit code means, and how it behaves inside a
project. Tests enforce these contracts
(`cli/conventions_test.go`, `host/inputs_test.go`), so a new command that
breaks one fails the build.

## 1. Input {#1-input}

One resolver, `host.App.ResolveInputs` (`host/inputs.go`), backs every command
that takes file inputs. Three rules:

**Globs expand in-process.** `kapi inspect --stats 'src/**'` behaves identically on zsh,
bash and PowerShell, and whether or not the shell expanded the pattern first. A
shell-expanded list of concrete paths is the resolved form of the same input.
Expansion uses doublestar, so `**` is recursive (which `filepath.Glob` cannot
express) and `{a,b}` alternates. A wildcard never descends into a
dot-directory. A pattern that spells out the dot-directory (`.github/**/*.yml`)
does descend into it.

**Directories expand to their files.** A directory argument expands to the
regular files beneath it, skipping hidden directories and editor junk (`~$…`
Office lock files, `._…` AppleDouble stubs). The toolbox utilities that emulate
a Unix filter (`kgrep`, `kcat`, `ksed`) keep the POSIX requirement of a
recursion flag (`-r`, and `-R` on `ksed`, where sed's `-r` means extended
regexps). They emulate those tools on purpose, and users of those tools expect
the flag.

**Missing input never blocks on the terminal.** With no input, a content verb
uses the project's tracked content set when a recipe is in scope. Otherwise it
reads standard input, but only when stdin is redirected. On an interactive
terminal it prints how to give it input and exits `2`. Standard input is always
available explicitly as `-`.

## 2. Output {#2-output}

One flag, `--output-format`, sets the output format. Its values are `text`
(alias `table`), `json` and `yaml`. `--json` and `--text` are shorthands, and
`--jq <expr>` implies JSON.
Resolution is in `host/output.ResolveFormat`, and every structured result
type implements `FormatText` for the human rendering. `text` is a table for
listings and a labeled summary for single records.

Across the tree, `-o` sets an output *path* or path template
(`kapi extract -o work.kpz`, `kapi memory export -o memory.tmx`, the
`{dir}{name}{ext}{lang}` template on `kapi exec <tool>`). Because that meaning
is consistent, the format flag uses the unambiguous long spelling.

`--print-ops` is the only flag that replaces the result with a change set. It
works on `ksed`, on the flow verbs (`translate`, `pseudo-translate`, `run`,
`up`), on `kapi exec` for a tool that writes, and on `kapi apply` itself. With
the flag, the command writes no file. It prints the kapi.change/v1 change set to
stdout, and `kapi apply` can apply that output as printed.

Progress for anything that can exceed a second goes to **stderr**
(`host/progressstep.go`), so stdout stays exactly the machine-readable result:
`kapi inspect --stats --output-format json 'src/**' > out.json` writes only JSON. Progress
output stays silent below `ProgressDelay` and is suppressed by `--quiet`. On a
pipe it falls back to plain append-only lines. `KAPI_NO_PROGRESS` set to any
non-empty value hides progress lines for the whole process and keeps every
other stderr message, which `--quiet` does not
(`host/internal/progressswitch`). The end-to-end suite and the Makefile's
`$(KAPI_ISO_ENV)` set it, so a test that compares stderr does not depend on
the runner's speed. In-process tests use `progresstest.Hide`.

## 3. Exit codes {#3-exit-codes}

`host/exitcode.go` defines every exit code. No command uses a code outside this
list.

| Code | Meaning |
| --- | --- |
| 0 | success |
| 1 | operational error |
| 2 | usage error: bad flags, unreadable input, no input |
| 3 | quality gate unmet (`ErrQualityGate`) |
| 4 | a check did not run (`ErrCheckNotRun`): no content checked, or an analyzer missed its canary |
| 5 | a backend could not be reached (`ExitUnreachable`): the context backend that `kapi context sync` uses, or a change set's backend; nothing changed |
| 130 | interrupted (SIGINT) |

The grep-family utilities also use `1` for "no match", as the standard grep
tools do.

## 4. Project vs ad-hoc {#4-project-vs-ad-hoc}

`ResolveProjectPath` is the single discovery path: `-p/--project` flag →
`KAPI_NO_PROJECT` opt-out → `KAPI_PROJECT` env → git-style upward walk for
`kapi.yaml`. A command is one of:

- **project-required** (`up`, `status`, `ls`, `add`, `rm`, `check --ship`):
  errors without a recipe;
- **project-or-workspace** (`extract`, `merge`): a project provides the
  content, or a `.kpz` workspace takes its place (`extract <sources> -o
  work.kpz`, `merge work.kpz -o out/`);
- **project-preferred** (`check`, `inspect`, `translate`,
  `pseudo-translate`, `run`): uses the project's content when given nothing,
  works ad-hoc on named files;
- **ad-hoc** (`formats`, `tools`, `flows`, `plugin`, `models`, `config`
  subcommands, the toolbox): no project involved. One exception: `ksed` reads
  a file under the root of the discovered project the same way `kapi apply`
  reads it, so the change set it prints applies as printed.

## Command surface {#command-surface}

Content checks and release gates have separate response shapes. Ordinary
`check` emits `kapi.check/v2`; `check --ship` groups findings under project gates.
The release checker resolves source-only content separately from source/target
pairs, including in mixed projects. Explicit files that match a declared target
keep that pairing. Other named files get source checks with their declared
reader configuration.

The terminology and rule-based release gates include `coverage.files` and
`coverage.blocks`, which count the inspected content. Each gate has a `verdict`
(`passed`, `failed` or `did_not_run`), set by `check.Report.Decide`. A gate did
not run when it has zero blocks, or when its analyzers all missed or had no
canary. The run then exits `4`, whether or not `--no-fail` is set. `pass` is
true only for `passed`. Source rule checks keep `execution.analyzers`, including
unsupported semantic guidance, because they use the same source-check
implementation as ordinary `check`. Target coverage and staleness use actual
source/target pairs.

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

Three exceptions are intentional:

- **`kgrep`/`kcat` require `-r`, and `ksed` `-R`, for directories.** They emulate POSIX
  tools, and they are useful because they behave like those tools.
- **`kgrep` exits 1 on no-match.** Same reason.
- **`kapi status` always exits 0.** Target-language drift is pending work, so
  the reporting command never fails on it. `kapi check --ship` is
  the explicit enforcement point; see
  [the update loop](/kapi/convergence).

## One config verb {#one-config-verb}

`kapi config` is the only configuration command. Plugins have no configuration
command of their own. A plugin declares a key namespace in its manifest
(`capabilities.config_namespaces`). kapi routes `kapi config set
<namespace>.<key> …` to that plugin's global config file, with the prefix
stripped. The plugin already reads that file and key. `kapi config list` shows
kapi's own keys and the namespace of every installed plugin.

`KAPI_CONFIG_DIR` contains plugin config files too
(`$KAPI_CONFIG_DIR/<plugin>/<plugin>.yaml`), so the in-repo isolation contract
covers namespaced writes. It does not contain the server sign-in
(`auth.json`): `KAPI_SERVER_CONFIG_DIR` moves that file.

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
