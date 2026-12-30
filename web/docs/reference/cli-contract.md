---
sidebar_position: 6
title: Scripting & JSON contract
description: "The machine-readable CLI contract: structured --json results for run, extract, and merge, the JSON error envelope, exit codes, NDJSON progress events, and the stable MCP tool surface."
keywords: [kapi json, scripting, jq, exit codes, NDJSON, progress events, automation, CI]
---

# Scripting & JSON contract

kapi's core verbs follow a documented, golden-tested machine contract, so scripts, CI pipelines and callers in other languages never parse prose. The sections below give the output flags, the structured results of `run`, `extract`, and `merge`, the JSON error envelope, exit codes, and streaming progress events. An application that drives kapi instead of a person at a terminal uses one of the channels in [Driving kapi from an application](#driving-kapi-from-an-application); for the AI-agent surface, see the [MCP server](/reference/mcp).

Compatibility: the JSON documents below are a stable contract. Fields may be added in a release; existing field names and types do not change. The shapes are locked by golden tests (`cli/contract_golden_test.go`).

Three exceptions have been made. In 1.3 the content-memory counts in the `kapi merge` result became `memory_new` and `memory_updated`, and the exact-match count in the `kapi up --plan` result became `memory_exact`; earlier releases wrote `tm_new`, `tm_updated` and `tmExact`. Releases up to 1.3 also wrote the `kapi up` result, the `kapi up --plan` result and the `kapi up --json` events with camelCase field names (`shipState`, `missingTarget`, `maxPasses`, `viaTM`). They are now snake_case (`ship_state`, `missing_target`, `max_passes`, `via_memory`), and a script reading the old names needs updating. The flow trace file that `--trace` writes used camelCase too (`durationUs`, `nodeId`, `afterNode`) and is now snake_case (`duration_us`, `node_id`, `after_node`). The flow lab rejects a trace with the old names; re-record it with `kapi run --trace <file>`.

## Field names {#field-names}

Every machine-readable document kapi writes uses snake_case field names: `--json` results, NDJSON event streams, the result of every MCP tool, and the inputs those tools take. `kapi.yaml` uses snake_case keys too, the tool and format config keys under `config:` included ([Tool registration invariants](#tool-registration-invariants)). A word that is two words in English is two words in the key: `failing_checks`, `pending_push`, `via_ai`.

One family is exempt. The content model on the wire (the blocks, runs and properties inside a `.kbf` bundle) follows the canonical protobuf JSON mapping, which writes lowerCamelCase (`sourceLocale`, `pcOpen`). [The content-model wire schema](../contribute/architecture/foundations/wire-schema.md) fixes those names. A document from an external standard keeps that standard's names.

`scripts/check-json-tags.sh` enforces the rule over the Go types behind these documents and over the tool and format config keys, in `make lint`, `make pre-push` and the *Repo guards* CI job.

Human-readable text output is **not** a contract. It is presentation: column widths adapt to your terminal, values are truncated to fit, and it includes ANSI styling when stdout is a TTY. It is restyled whenever the CLI's presentation improves. Scripts must use `--json` (or `--jq`), which is stable, unstyled, and never truncated.

## Output flags {#output-flags}

Every command accepts the persistent output flags:

| Flag | Effect |
| --- | --- |
| `--json` | Machine-readable JSON on stdout |
| `--text` | Human text (the default) |
| `--output-format <json\|text>` | Explicit format selection |
| `--jq <expr>` | Filter JSON output through a jq expression (implies `--json`) |
| `--color <auto\|always\|never>` | Colorize output. `auto` colorizes only when stdout is a terminal |

Precedence: `--jq` > `--json` > `--text` > `--output-format`.

### Color {#color}

Color is off whenever stdout is not a terminal, so piping or redirecting always yields plain text, with no ANSI stripping required. `NO_COLOR` disables color and `CLICOLOR_FORCE` forces it, both overridden by an explicit `--color`.

kapi has one palette and no light or dark setting. Every color in it clears the WCAG contrast bar for UI text on any terminal background: white, black, Solarized, One Dark, Dracula alike.

That also means kapi never queries the terminal for its background color. A terminal sends its response to such a query on **stdin**, which kapi's own commands read (`kcat -`), and a terminal that sends none leaves the raw escape sequence in the output, corrupting piped output, CI logs, and recorded sessions.

## Result documents {#result-documents}

With `--json`, the core verbs print one JSON document on stdout when they finish. Without it, they print a human report, which is presentation and has no contract (see above).

### `kapi run` {#kapi-run}

A single-file run reports the flow and the paths involved; a batch run reports the file count. An in-project run with no `-o` is process-only ([projects](/kapi/projects)): it commits target overlays to the project store instead of writing a file, and reports `process_only`. When the parse cache could not be opened, the run parsed every file and the document includes `parse_cache_off` with the reason.

```json
{
  "flow_name": "pseudo-translate",
  "input_path": "src/messages.json",
  "output_path": "src/messages_qps.json"
}
```

```json
{
  "flow_name": "translate",
  "input_path": "src/messages.json",
  "process_only": true
}
```

### `kapi up` and `kapi status` {#kapi-up-and-kapi-status}

`kapi up --json` reports the run, and `kapi status --json` the state of the project. Both include `unread_media` when a file in a media format (audio, image, video) was last read without the engine plugin its content needs. Each entry has the file, its collection and the engines it needs. Such a file gets no target; once the engine is installed, the next run reads it again. A run with any `unread_media` reports `converged: false` and exits 0, as for a file whose reader plugin is not installed: a missing engine on a build machine does not fail the build.

```json
{
  "converged": false,
  "unread_media": [
    { "file": "media/en/logo.png", "collection": "images", "engines": ["vision"] }
  ]
}
```

### `kapi extract` {#kapi-extract}

One document per batch: identity (`batch_id`, `manifest`), the folder with the files (`out_dir`), the extraction inputs (`format`, `targets`, `sources`), one entry per target-locale pass under `pairs` (file/block counts and content-memory leverage), the aggregate `leverage`, incremental `reused` count, and `failures` when source/target pairs failed (details stream to stderr as they happen).

```json
{
  "batch_id": "0b6be731-3a5c-4a02-9e04-2f79e4c2d1aa",
  "format": "xliff2",
  "targets": ["fr", "de"],
  "sources": 2,
  "manifest": "<state>/work/cache/extractions/0b6be731/manifest.yaml",
  "out_dir": "/home/me/site/out",
  "pairs": [
    {
      "target_locale": "fr",
      "files": 2,
      "blocks": 10,
      "leverage": { "exact": 4, "fuzzy": 1, "new": 5 }
    }
  ],
  "leverage": { "exact": 4, "fuzzy": 1, "new": 15 }
}
```

### `kapi merge` {#kapi-merge}

Applying returned bilingual files (`merge -i`) reports one entry per input plus totals and the resolved conflict policy; a failed input has an `error` instead of counts. Each block counts once: `applied` (it was written, or the file already contained that text), `stale` (its source changed since the extraction, the source it contains is not its block's, or its block is gone), `skipped` (empty, or a translation the project changed meanwhile that the conflict policy kept), and `refused` (the change service rejected it, such as a target that drops an inline code its source protects or one that breaks a rule that applies to it; the field is present when non-zero, and the reason goes to stderr). An input fails when every block was refused and nothing was written.

```json
{
  "files": [
    {
      "input": "out/app.json.en-to-fr.xliff",
      "applied": 8,
      "stale": 1,
      "skipped": 0,
      "memory_new": 6,
      "memory_updated": 2
    }
  ],
  "applied": 8,
  "stale": 1,
  "skipped": 0,
  "memory_new": 6,
  "memory_updated": 2,
  "conflict_policy": "translator-wins"
}
```

Materializing from the project store (`kapi merge` with no `-i` in a project) writes each translation from the drafts the workspace stores for it, or else from the targets in the block store, and reports the count of translation files it wrote: a file a kept draft or a stored target changed, or a document whose source gained or lost a block since it was written. A translation that already matches the store, one with nothing in the store, and a source-only collection count none:

```json
{ "written": 4, "from_project_store": true }
```

A stored target made from a source that is no longer in the block is not written. `stale` counts those blocks, and it appears when the count is above zero:

```json
{ "written": 4, "stale": 1, "from_project_store": true }
```

A stored target is not written over a translation that a person or an agent wrote, or that was approved for the present source. `left_as_written` counts those blocks, and it appears when the count is above zero:

```json
{ "written": 4, "left_as_written": 1, "from_project_store": true }
```

`replaced_edits` counts the stored targets that were written over a translation that no run made: an edit by a person or an agent, or a translation with nothing on record. The translation was rejected or failed a check, no record shows which source it belongs to, or an approved translation of the same source took its place. `replaced` lists them. Both fields appear when the count is above zero. `kapi up --json` has the same fields for the files that the run wrote:

```json
{
  "replaced_edits": 1,
  "replaced": [
    { "file": "src/app.json", "block": "save", "locale": "nb", "before": "Lagre", "after": "Arkiver" }
  ]
}
```

A stored target written by an earlier kapi records no source, so it is not written either. `stale` counts it, and `unstamped` lists each file and locale that has one, with the number of blocks. A translating pass drafts those blocks again:

```json
{
  "written": 4,
  "stale": 1,
  "unstamped": [{ "file": "src/en.json", "locale": "fr", "blocks": 1 }],
  "from_project_store": true
}
```

`kapi up --json` includes the same list per locale, as `unstamped_drafts` beside `stale_drafts`.

## Error envelope {#error-envelope}

Under `--json` (or `--jq` / `--output-format=json`), a failing command prints a structured envelope on **stderr** instead of the plain `Error:` line:

```json
{ "error": "quality gate failed", "code": "gate" }
```

`code` is the symbolic form of the process exit code (below). Exit codes are unchanged by `--json`; in text mode the error is still reported as an `Error: <message>` line.

## Exit codes {#exit-codes}

| Code | Symbol | Meaning |
| --- | --- | --- |
| 0 | (none) | Success |
| 1 | `error` | Operational error. `kapi up` and `kapi merge` exit 1 too when they left a translated file as it is because it is in [another language](/reference/project-manifest#the-language-of-a-target-file) than the project sets for it. Every other file is written, and the result lists the file in `warnings` under `target.other_language` |
| 2 | `usage` | Usage / invocation error (also grep-style "trouble" for the toolbox utilities) |
| 3 | `gate` | A check failed: at least one finding fails (`kapi check`, `kapi check --ship`, `kapi voice check`), distinct from an operational error so CI can distinguish "the content isn't good enough" from "the tool broke". `kapi exec external-command`, and `kapi up` over a flow that runs it, exit 3 too under a redaction policy when the program's output drops, alters, repeats or adds a redaction placeholder; each such block keeps its content and the report lists it under `external-command.redaction-placeholder` |
| 4 | `did_not_run` | `kapi check` reached no verdict: it checked no content (an empty file, or one with no text kapi can read), or one of its checks reported nothing on the known-bad sample it runs beside the content. `kapi exec <check>` exits 4 too when the tool compares a source with its translation and no block it read contained one; the message in the report gives the `--target` flag to pass. Never a pass |
| 130 | `signal` | Interrupted (SIGINT/SIGTERM); no error line is printed |

The toolbox utilities (`kgrep`) additionally use grep-parity semantics: exit 1 with no message when nothing matched.

## State kapi keeps for a checkout {#state-kapi-keeps-for-a-checkout}

kapi stores each checkout's own state outside the checkout, in a directory of its own under the data root: the project store and caches under `work/`, the sync state under `sync/`, the redaction vault under `vault/` and the saved filters in `filters.local.json`. `kapi state path` prints the directory, and `kapi state path --json` also gives `parse_cache`, the directory the parse cache resolved to. kapi reads no state from inside a checkout.

`KAPI_PARSE_CACHE_DIR` moves the parse cache out of the state directory, to a directory a CI cache can store. It must be an absolute path outside the checkout (outside the git work tree that contains the project, or the project when none does) and not a link, and on Linux and macOS a directory you own that no other user can reach; kapi creates it that way when it is missing, rejects a directory that breaks one of these rules with a message that gives the rule and the path, and never changes the mode of a directory it did not create. On Windows only the directory and the link are checked, because access there is an access control list, which kapi does not read. Several checkouts and projects can share one directory.

The directory is found by the checkout's location and the identity of its folder, never by anything the checkout contains. What you see:

- **A checkout you moved or renamed** on the same volume: nothing; its state follows it. On a file system that records no creation time, the state stays at the old location and `kapi state relink --from <old location>` brings it across.
- **The same folder typed in another spelling** on a volume that ignores case (`~/src/App` and `~/src/app`): the same state.
- **A copied checkout, a restored backup or a checkout moved to another volume:** no state. kapi rebuilds `work/`. Bring the vault, the sync state and the filters across with `kapi state relink --from <old location>`.
- **A volume mounted again with new device numbers:** fresh state. When the earlier state at that location had a vault, sync state or saved filters, kapi prints once that it was kept; they stay unused until `kapi state relink --from <location>`.
- **Another folder at a location where a checkout was** (one deleted and another cloned in its place): no state. When the earlier checkout had a vault, sync state or saved filters, kapi keeps them and prints that once. When that state belongs to this project, kapi prints the `kapi state relink` command for it; when it belongs to another project, kapi reports that and leaves it where it is.
- **State an earlier kapi left in the checkout's `.kapi/`:** kapi prints once that `.kapi/work` is not used, and that the vault, sync state or filters there need `kapi state import -p <project>`.

`kapi state import` and `kapi state relink` list every file with its size and the server any sync state was issued by, require your confirmation (or `--yes`), take exactly what they listed, and reject a link or an irregular file. `import` leaves the copies in `.kapi/` unless you pass `--remove`. An agent cannot run either.

`kapi state relink` takes only this project's state. kapi records the project (the `id:` in `kapi.yaml`, and its name) beside each checkout's state, and rejects state recorded for another project, printing both names, so one project's vault and server sign-in stay out of another project's checkout. When the record does not show which project the state belongs to (an earlier kapi wrote it, or a `kapi.yaml` has no `id:`), relink brings the saved filters and leaves the vault and the sync state where they are; pass `--same-project` to take those too. The sync state is bound to one server project, and relink brings it only to a `kapi.yaml` that connects to that server project; when `kapi.yaml` connects to none, only with `--same-project`. Relink removes the directory it took from only once every file is in place and read back, and prints that before you confirm. `kapi init --mint-id` gives a `kapi.yaml` an id.

A claim token in the sync state is sent only to the server and project the sync state records it for. When the sync state records none, kapi sends no token and prints the reason.

kapi does not query git about a checkout's state. A `.kapi/work/`, `.kapi/sync/`, `.kapi/vault/` or `.kapi/filters.local.json` that a repository commits is never read as kapi's state, so you can remove it from the repository at your own pace.

## Streaming progress: `--progress jsonl` {#streaming-progress---progress-jsonl}

`run`, `extract`, and `merge` accept `--progress jsonl`, which streams progress events to **stderr** as NDJSON (one JSON object per line) while stdout stays reserved for the final result. The events use the flow-run event vocabulary (the same shapes the Kapi Desktop run sink receives), with the verb or flow in `flow`:

| `type` | Meaning | Key fields |
| --- | --- | --- |
| `state` | Run-state transition | `message` |
| `progress` | About to process one file (or source→locale pair) | `file_index`, `file_count`, `file_path`, `locale` |
| `file_done` | One file (or source→locale pair) completed | `file_path`, `output_path`, `locale` |
| `pipeline_metrics` | Per-step throughput snapshot (multi-locale project runs) | `steps` |
| `complete` | Run finished | `duration_ms`, `files_processed`, `message` |

```bash
kapi extract -p kapi.yaml --progress jsonl 2> >(jq -c 'select(.type=="file_done")')
```

```json
{"type":"progress","flow":"extract","locale":"fr","file_count":4,"file_path":"src/messages.json"}
{"type":"file_done","flow":"extract","locale":"fr","file_path":"src/messages.json","output_path":"out/src-messages.json.en-to-fr.xliff"}
{"type":"complete","flow":"extract","duration_ms":420,"files_processed":4}
```

## Stream integrity: a truncated NDJSON stream is never silent {#stream-integrity-a-truncated-ndjson-stream-is-never-silent}

Every NDJSON stream kapi writes (`kapi up --json`, `--progress jsonl`) is a
contract with a machine reader, so a stream that stops early must not look like one
that finished. The two ways a write can fail are treated differently, because they
mean opposite things:

| What happened | kapi's behaviour |
| --- | --- |
| **You stopped reading**: `kapi up --json \| head`, a `jq` filter that exits, a watching UI that disconnects | The stream stops, quietly, and the run is not failed. A reader that stops early is no error of the run. On a shell pipe the process is normally terminated by `SIGPIPE` before the write even returns, giving the conventional `141` exit; either way nothing is printed. |
| **The write failed**: a full disk, a closed file, an unwritable destination | One message on stderr (or the JSON error envelope) with the stream and the number of records written and lost, and a non-zero exit. A consumer must never treat a truncated stream as complete. |

```console
$ kapi up --json > /mnt/full/out.ndjson
Error: kapi up --json: the event stream truncated: 6 record(s) written, 12 lost: write /dev/stdout: no space left on device
$ echo $?
1
```

The distinction is drawn structurally (`errors.Is` against `syscall.EPIPE` and
`io.ErrClosedPipe`, plus the Windows broken-pipe errnos), never by matching the
message text. Under `--progress jsonl` the exit code is the signal to read:
when the failing writer *is* stderr, the message cannot be printed.

## Streaming inspection: `kapi inspect --jsonl` {#streaming-inspection-kapi-inspect---jsonl}

For streaming block content, `kapi inspect --jsonl` emits one JSON object per block, without HTML escaping, so `<x id="…"/>` placeholders read as written. Each record is the read record of the change contract: `ref` (`doc`, `block`, and `edition` for a translation), `rev`, `text`, `codes`, `structures`, `editions` and `ops`, with the block's `role` and `level`; run `kapi inspect --help` for each field. Inside a project (`-p`, or the one discovery finds) `doc` is a file's project-relative path, or the absolute path of a file outside the project, and `kapi apply` in the same project resolves both.

## Change sets: `kapi apply` {#change-sets-kapi-apply}

`kapi apply` reads a `kapi.change/v1` change set: one JSON object with its operations under `ops`, JSONL with the envelope fields on the first line and one operation per line, or a JSON array of operations. `kapi apply --schema` prints its JSON Schema, generated from the Go types and pinned by a golden file (`core/change/testdata/schema.golden.json`). Decoding is strict: an unknown field or operation is rejected with its JSON pointer. An entry of the earlier shape (`kind`, `file`, `id`, `content_hash`) is rejected with a message that gives the operation to use instead. A change set with no operation (`"ops": []`) applies and changes nothing.

Every position in a change set refers to the edition at the revision in its operation's `if_match`: an edit's `start` and `end`, a run `range`, and the run index of a `path`. When an earlier operation of the set changed the same edition, `kapi apply` moves each position past that change, so the fixes `kapi check --json` prints for different words of one block apply together (`kapi check --json | jq '{ops: [.findings[].fix | select(.)]}' | kapi apply -`). A position inside text an earlier operation changed is rejected as `guard` with subcode `overlap`, and the error gives both operations. A `find` matches the text as the earlier operations left it.

`--json` prints the result as `kapi.change-result/v1`: the set's `status` (`applied`, `refused`, `previewed` or `partial`), each document's digests before and after, and one result per operation with its `status` (`applied`, `unchanged`, `refused`, `not_applied` or `previewed`), its revisions, and on a refusal an `error` whose `code` is one of a closed set. A `stale` refusal includes the edition's `current` revision and text. A change set that does not decode, or contradicts itself (code comments beside documents, a file outside the project beside one in it), returns the same shape: `status` `refused`, no operations and the `error`, with its JSON `pointer` where a field is at fault. The command then exits `2`. `--dry-run` writes nothing and gives each document its `diff`; `--print-ops` prints the change set as decoded and applies nothing.

The exit status follows the result: `0` when the change set applied or previewed; `2` when it does not decode, contradicts itself, or an operation is refused as `invalid`; `5` when a backend did not respond (`unreachable`); `3` for every other refusal, for a change set that landed in part, and, under the enforcing gate, for a written code comment whose check fails. A refusal writes nothing. `ksed --print-ops` prints a change set in the same contract, which `kapi apply` applies as printed, from any directory of the project.

The flow commands take `--print-ops` too: `kapi translate`, `kapi pseudo-translate`, `kapi run`, `kapi up` (one pass, on this machine) and `kapi exec <tool>` for a tool that writes files. The run reads and runs its tools as it would, writes no file of the project, records no change and absorbs nothing into the content memory, and prints one change set: for each document, the difference between each block as it was read and as the run would write it, each operation guarded by the revision `kapi inspect` reads, each translation's `set_content` with its `basis`, and each operation on a translation with the tool that produced it in `origin` (`tool`, with the `kind` and `engine` it drew on). `kapi apply` of that change set writes the bytes the run would have written, and records the edit as the applier's: the origin is not kept, and once the change lands `kapi apply` prints a one-line `note:` about this on stderr, with the tools. A run that would change nothing prints a change set with no operation, which applies and writes nothing. Every file the change set leaves out is listed on stderr: a target file `kapi apply` would write other bytes into than the run (the run writes it whole from its source, so an entry only the target has, or a block the source gained that `kapi apply` cannot add to the file, or adds in another place), a file the project does not keep the edition in (an `-o` path), a conversion, an export, an archive, and the files of a locale `kapi up` would not write because of its ship gate. In a project, `kapi translate`, `kapi pseudo-translate` and `kapi run` without `-o` write no file and print an empty change set. For a file of the project it resolves, `kapi exec` writes the same path in the change set as `kapi apply` in that project.

Every flow command writes a file only while its content is unchanged since the run began. A file that changed meanwhile is not overwritten; inside a project the run applies its own changes to it again, and when an edition the run changed has moved too the file is left as it is and the command fails and prints its name.

## Driving kapi from an application {#driving-kapi-from-an-application}

An application reads and changes content through one of four channels. Each implements the change contract ([the change contract](/contribute/architecture/engine/the-change-contract)): a read gives every block its `ref` and `rev`, and a write is a `kapi.change/v1` change set, checked against the same rules whichever channel sends it.

| Channel | For | How |
| --- | --- | --- |
| The Go library | a Go program | `host.App.ChangeService` builds the change service for a project, with the formats `kapi.yaml` binds, its governance and its history; `core/change` with `core/change/filehome` builds one over a directory. The service has `Read`, `Apply`, `Describe` and `History`. |
| `kapi apply -` | a program in any language that can start a process | write a change set to standard input; with `--json` the `kapi.change-result/v1` result is written to standard output, and the exit status follows [Change sets](#change-sets-kapi-apply). `kapi inspect --jsonl` is the matching read. |
| MCP over standard input and output | an agent host, or any MCP client | `kapi mcp` serves `read_blocks`, `apply_edits`, `describe_format` and the rest of the [MCP tools](/reference/mcp). |
| The browser build | a web page | `@neokapi/engine` loads the WebAssembly build of kapi and calls the functions of its [engine ABI](/contribute/implementation/surfaces/wasm-engine-abi). |

## MCP surface stability {#mcp-surface-stability}

The [MCP server](/reference/mcp) (`kapi mcp`) is part of the same contract: its tool names and input schemas are a stable surface for agent integrations, locked by a snapshot test (`kapi/cmd/kapi/mcp_snapshot_test.go`). New tools and new optional fields may be added; existing tools are not renamed or removed, and existing fields do not change type, without an explicit, documented decision.

The `kapi.change/v1` freeze is one such decision. `apply_edits` reads `find` as placeholder text, takes an optional `path` on a `replace_text` operation, and takes the block of a piece of evidence as `evidence[].block`; `context_note` takes it as `block` too. `kapi/cmd/kapi/testdata/mcp_tools.frozen.json` contains the frozen surface: a test fails when a tool is gone or an input schema no longer extends its frozen one, and the golden, which the snapshot test regenerates, shows every change in review. `apply_edits` declares its result with the generated `kapi.change-result/v1` schema.

The snake_case rule for config keys is another. The input fields of a registry tool on the MCP surface are its config keys, so `translate` takes `api_key`, `batch_concurrency`, `context_window` and `skip_matched`, `redact` takes `entity_types` and `rules_path`, and `term-check` takes `case_sensitive`. The frozen file records the rename.

A tool takes only the fields its input schema lists, and rejects a call that passes any other. A field that contains a file path has `x-path` in its schema, and the server checks it against the directories a call may reach before the tool runs. `term-check` takes the rules it checks as `term_rules`, a list of `term` and `replacement` pairs.

`check_text` accepts an optional `context_path`, a project-relative destination
whose voice and terms apply to the supplied draft. It requires a bound project
and cannot be combined with `profile_file` or `profile_pack`. The result keeps
`target.kind: "text"` and records the destination in `target.context_path`;
the destination need not exist. Unscoped snippet checks retain their explicit
profile options. See [Checks](/framework/checks) for report coverage.

The check report schema is `kapi.check/v2`. Its `summary` contains `findings`,
`failing`, `reporting` and `score`. Each finding has `fails` (a boolean the
rule that raised it sets) and, when a suggested rule raised it,
`suggested: true`. Findings sort failing first, then by rule. The verdict fails
when at least one finding fails; the score is informational and does not determine the verdict.
`kapi check --ship` findings have the same `fails`, and its summary counts
`failing` and `reporting`.

The optional `execution.contexts` array adds per-input guidance selection to
`kapi.check/v2` without changing the other report fields. Entries contain `file`
or `context_path`, `voice` (`selection`, `applied`, optional `name`, `source`,
`profile` and `channel`), `terms_applied`, and, when a project resolved the
guidance, `point` (`profile`, `channel`, and `comments` for the point of a
file's comments). Findings, including those of `kapi check --ship`, have the
same optional `point`. `voice.selection` is `project`,
`override` or `none`. Missing context metadata means unreported selection.
CLI file checks, MCP file/draft checks and source-content release checks supply
it. Explicit voice overrides retain their behavior and are identified as
`override`; the MCP field descriptions document that omitting overrides preserves
file-scoped project guidance. See [Checks](/framework/checks) for interpretation.

The optional `evaluation` object is additive to `kapi.check/v2` and records what
the run was evaluated against. It contains `at` (RFC 3339 in UTC), `tool`
(`name`, `version`, `commit`) and `analyzers`, an entry per analyzer with `id`,
`ran` and, for the inputs it produced no usable result for, `not_run` entries
with `status`, `reason` and `inputs`. A run inside a project also has
`context` (`project`, `name`, `revision`, `stale`, `stale_reason`), the same
shape as `provenance` in the MCP context replies, and a run a plugin served
has `plugins` (`name`, `version`, `serves`). `Decide` never reads the
record, so it leaves `pass`, `verdict`, `summary` and the exit code as
they are, and the human output includes none of it. Every producer of a
`kapi.check/v2` Report supplies it: `kapi check` whole or scoped to a diff, and
the MCP `check_file` and `check_text` tools. `kapi check --ship` reports gates,
not a Report, and has the same `evaluation` object at its top level,
assembled once for the whole run: `analyzers` covers the analyzers of every
gate, and `plugins` lists every plugin any gate reached, whether it read a
format, located a language's comments or ran an analysis. The findings roll-up
of `kapi exec <check>` has none. The `ship_gates` golden under
`host/testdata/evaluation/` pins the gate output with the record. See
[Checks](/framework/checks) for the fields.

The optional `warnings` array is also additive to `kapi.check/v2`, and the
`kapi check --ship` result has the same array at its top level. Each entry
contains `code`, `message`, `source` and, when the warning concerns one key,
`key`. The array is omitted when a run has none. Warnings describe the
configuration a check ran under, and they never change `pass`, `verdict`,
`summary` or the exit code. The MCP `check_text` and `check_file` tools
return them in the same report, and the `check_report_warnings` golden in
`cli/contract_golden_test.go` pins the shape. See [Checks](/framework/checks)
for the codes.

The edit tools use the change contract
([the change contract](/contribute/architecture/engine/the-change-contract)). `read_blocks` reads
a document's blocks with the `ref` and `rev` each operation takes, and
`review_block` reads one block's review picture with the `ref` and `rev` of the
edition under review, and the block itself under `block`. `apply_edits` takes a `kapi.change/v1` change set: its input
schema is the change-set schema, which the snapshot records in full, with the
per-call `project` added. Its result is a `kapi.change-result/v1` document, an
error result when the change set is refused or lands only in part.
`describe_format` reports what each operation supports in a format. A
pre-review is a `decide` operation with outcome `prereview` sent through
`apply_edits`. `review_queue` rows have
the `ref` that `review_block` takes.

A person sends the same change sets with `kapi apply` (see
[Change sets](#change-sets-kapi-apply)). A change set takes an optional
`evidence` field. A term or a content-memory pair is a decision about the
project: applying one records one `edit` operation in that project's history,
established from the start, and `evidence` records where the wording behind it was
seen: a file (`path`, `block`, `quote`) or a web page (`url`). A change set
takes no actor: `apply_edits` sends every change set as the calling agent in
the server's session, so the change policy rejects its term, content-memory
and `kapi.yaml` operations, a `decide` other than `prereview`, an `if_match` of `*` and
the `report` gate, and `kapi apply` records the person or agent set in
its environment. See
[Who may do what](/kapi/suggestions#who-may-do-what).

Two tools record and read a project's context history: `context_note` and
`context_session_summary`, in parity with `kapi context note` and `kapi context
log --session this`. `context_note` records an agent's observation (`text`, or
`term` with `instead_of`), a change a person made (`from` and `to`), or, with
`withdraw`, takes back a note of the same session. Each wraps the
context-operations API in the host and takes the same optional `project` as
every other project-scoped tool. `context_read` returns exactly the text the
`context://<path>` resource returns, for a client that lists no resources from
a template, and its `comments` field, like the resource's `comments` query
parameter and `kapi context <path> --comments`, returns the guidance for the comments in a
file. Without `session`, `context_session_summary` summarizes the session
with the project's latest check run, or the session that recorded last when no
session has a check run, and returns its name, the rule that applied and when it last
recorded in `chosen`; a log with no session's operations returns one
line in `report`.

`context_note` took the place of `context_observe`, `context_correct` and
`context_withdraw` before 1.3.0 shipped: an explicit decision to give the agent
one recording tool, with the frozen surface edited by hand to match.

None of them takes an actor. The kind is `agent`, the name is the client's own
`initialize` name, and the session is minted once per server process, so an
argument for an actor or a session is rejected by the schema. Evidence is
required where a rule is stated: `context_note` rejects a term rule, or a
change from one wording to another, with no `path`. A recorded operation is a suggestion, so a check reports it with
`"fails": false` and `"suggested": true`, and it applies only at the part of the
project its `path` belongs to until a person widens it. The record has
`contested_by` when it conflicts with another rule.

The MCP tool set excludes keeping, dropping, widening, resetting and syncing.
The context policy reserves those operations for people, who make them with
`kapi context review`, `kapi context reset` and `kapi context sync`. A
`withdraw` takes back only what the same session recorded. A by-location context result and a
`context_search` result have a `suggestions` array, each entry with `status`
`suggested` or `contested`, `contested_by` and `suggested_by`. See
[Who may do what](/kapi/suggestions#who-may-do-what).

Three tools walk the context graph, in parity with `kapi context neighbours`,
`kapi context similar` and `kapi context map`, and are served in the `explore`
tool set (`kapi mcp --tools explore`). `context_neighbours` takes a `node`
written `kind:id` and returns one shelf per relation, each with `relation`,
`kind`, `total` and a page of `items`; each item's `ref` is a node to ask about
next, and `relation` with `offset` pages one shelf. `context_similar` takes a
`block` and a `mode` (`point`, `terms` or `wording`), and marks a wording match
`approximate`. `context_map` returns `tiles` with block counts and `health`, and
lists in `unavailable` each health measure the project cannot provide. Its
`measures` describe how each number is counted, in one sentence each. All three
read and record nothing. They were added in one additive change.

`context_lens`, in parity with `kapi context map --lens` and served in the
same `explore` set, summarises one kind of node within the `where` filters
`context_map` takes. It takes a `lens` (`terms`, `voices`, `people` or `time`),
an optional `group_by` (`status` for terms, `kind` for people), and for the
time strip `period` and `periods`. It returns `tiles`, each with a `ref` to
open, a `size`, the `group` it falls in and a `shade` (`breaks`,
`suggestions`, `findings`, `failing_tone`, `waiting`), and a time tile's
`kinds`, `from` and `until`. A measure the project cannot provide is listed in
`unavailable`, and `measures` describes how the others are counted. It reads and records nothing. It was added in one additive
change.

`context_impact`, in parity with `kapi context impact` and served in the same
`explore` set, shows what a proposed governance change would do without making
it. It takes a `kind` (`move` with `collection` and `to`, `voice` with
`product` and `voice`, or `term_rule` with `term`, `replacement` and optional
`scope` and `locale`) and returns `evaluated`, one entry in `scopes` per
collection with its `before` and `after` point and voice and, per language,
`would_stale`, `already_stale`, `unstamped` and `token_estimate`, then
`totals`. A kind the project cannot evaluate returns `evaluated: false` with
the reason in `unsupported`. It reads and records nothing. It was added in one
additive change.

Two more tools in the `explore` set show how governance applies, in parity
with `kapi context explain` and `kapi context decision`. `context_explain`
takes a `block` or a project-relative `path` and returns one entry per aspect
in `aspects`, each with `aspect`, `status` (`resolved`, `unavailable` or
`not_built`), its `layers` and the winning `binding`; the `constraints` aspect
also has the `constraint` in force, and an aspect that is `not_built`
has the `issue` that builds it. `context_decision` takes a
`decision` written `document|unit|variant` and returns `then` and `now`, each
with its `fingerprint`, a `check` (`matches`, `differs`, `unrecorded` or
`unavailable`), a page of `changes` with `changes_total`, and a page of the
context operations recorded `since` the decision with `since_total`. Both read
and record nothing, and both were added in one additive change.

The registry tools on that surface are exactly the CLI-visible ones: a built-in tool appears under `kapi exec`, in `kapi tools list`, and as an MCP tool when it registers a config factory and does not declare itself internal (`registry.ToolRegistry.CLITools`). Wiring a factory for a tool that lacked one is therefore an additive surface change: it adds the tool to all three at once, and the snapshot moves. `whitespace-correct` gained one this way, and `dnt-check`, `placeholder-check`, `xml-validation`, `create-target`, `remove-target`, `inline-codes-remove` and `external-command` followed.

The `up` tool takes an optional `local` field, mirroring `kapi up --local`: in a project connected to a server the run happens on that server by default (the same decision the command makes) and `local` runs the loop on this machine, pushing the results afterwards.

`review_queue` takes an optional `language` field, mirroring `kapi status --review --lang`: the queue contains every language the project has work in, so `language` narrows it to one, the project's source language included. The rows have `ref`, `language`, `is_source`, `status` and `held`, and the result has `languages` with the pending count per language.

`context_redraft`, in parity with `kapi context redraft` and served in the `review` set, drafts one block again into one language. It takes a `decision` written `document|unit|variant`, or a `block` with a `locale`, plus an optional `file` when two files contain the block's content key and `local` for a project whose `kapi.yaml` declares a server. It returns `document`, `unit`, `locale`, the new `target`, its `status` (`draft`), the `producer` (`ai` or `mt`) and `engine`, and `flow` (`redraft`), the origin the edit is recorded under. It was added in one additive change.

## Running commands from `kapi.yaml` {#running-commands-a-recipe-names}

`external-command` and `script` run code that the configuration sets. They stay
available on every surface where the argv is the user's own: `kapi exec
external-command --command …` runs the command it is given, unchanged.

What a **project** does with them is gated. For a project whose `kapi.yaml` uses either
tool, kapi prompts once and shows the command it would run. The answer is
stored under the kapi config directory with a fingerprint of what was
approved, so an unrelated edit of `kapi.yaml` keeps the approval and a changed command
prompts again. The fingerprint also covers the flow files in `flows_dir:` and
the content of the regular files in the project that the commands refer to, and it
is checked at every run. With no terminal attached, kapi fails with exit
code 1 (`error`) and assumes no consent;
`KAPI_TRUST_EXEC=1` is the opt-in for automation, and the general `--yes` flag
does not grant it. The MCP tool surface rejects
these tools outright. See
[Execution trust](/contribute/architecture/engine/execution-trust).

`kapi formats explain --json <file>...` returns `{files[]}`, one entry per
path: `{path, format?, engine?, rule?, content?, order?[], candidates?[],
error?}`, each candidate `{format, engine}`. `rule` is the registry's rule
(`native first`, `engine override`, `engine preference`, `engine default`,
`format engine`, `engine order`) or `content item format` / `format flag`
when you gave the format and kapi did not detect it; a path no format reads
has `error` and no `format`. `kapi formats --json` entries have `engine`
beside `source` and `shared_extensions`, the extensions another engine also
reads. Locked by `cli/testdata/contract/formats_explain.golden.json`.

`kapi trust` reads and changes the record. `kapi trust list --json` returns
`{record, entries[]}`, each entry `{path, kind, decision, recorded_at, digest,
status, detail?}` with `kind` one of `recipe` or `formatter` and `status` one
of `current`, `changed`, `missing`, `unreadable` or `unverified`. `kapi trust
show --json` returns `{path, sites[], digest?, status, recorded?, env_granted?,
record}`, each site `{where, kind, name, detail?}`, `status` one of `allowed`,
`declined`, `undecided`, `changed` or `nothing_to_decide`, and `recorded`
`{decision, recorded_at, digest}` when the record has an entry for the path.
`kapi trust revoke` and `kapi trust allow` return `{path, removed, decision?,
record}` and `{path, sites[], digest?, recorded, reason?, record}`. Both
documents are locked by `cli/testdata/contract/trust_*.golden.json`.

## Tool registration invariants {#tool-registration-invariants}

Four properties of a built-in tool's registration are asserted over the populated registry, in `core/tools/registration_invariants_test.go`, because each one fails silently when it is left to review:

- **A tool that declares settable schema fields registers a config factory.** Without one, `NewToolWithConfig` calls the zero-arg factory and discards the step's `config:` map without a word, and the tool's documented parameters do nothing.
- **A bilingual tool's target locale comes from the run.** `--target-lang` outranks any locale written into a step's config, so one flow serves every locale it is run for. If a factory pins a locale, the tool processes content for a locale that is not part of the run, and reports success.
- **A CLI-visible tool that rewrites content declares `writesOutput`.** `kapi exec` grows `-o` / `--output-dir` only for tools that do; without it an exec run rewrites the content in memory, exits 0, and writes nothing. A tool whose produced ports are all findings (`host.WritesFindingsOnly`) writes a file only when `-o` or `--output-dir` is set.
- **A monolingual tool declares the target language it reads, and only that.** `kapi exec` offers `--target-lang` to a bilingual tool and to a monolingual one whose `ToolMeta` accepts or requires `target-language`. A monolingual tool whose config factory reads the run's target language without declaring it has a target scope nobody can reach from the command line; one that declares it without reading it offers a flag that does nothing.

Withholding a tool from the CLI is a separate decision, declared with `internal: true` on its `ToolMeta` and never expressed by omitting a config factory, which would make a forgotten tool indistinguishable from one deliberately withheld. An internal tool is still configurable: a flow can use it as a step.

Step config keys are **snake_case** (`normalize_spaces`, `flag_extra`, `text_unit_ids`), the same as every other key in `kapi.yaml`. A key is the config field's `json` tag, or the field name in snake_case when it has none. A camelCase spelling of a key is rejected when `kapi.yaml` or the flow loads, with the key to write instead:

```text
flows.translate.steps[1].config: fillIfTargetIsEmpty is now fill_if_target_is_empty
```

Format config keys follow the same rule, and a format rejects a camelCase spelling of one of its keys the same way (`json: extractAllPairs is now extract_all_pairs`). Any other key a tool does not have is ignored. The parameters of a format the okapi-bridge plugin provides keep the Okapi Framework's names.
