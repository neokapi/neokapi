---
sidebar_position: 10
title: "Redaction"
description: "Implementation detail behind C-10: the vault file format and its version window, redacted .kpz packages, the per-reader placement of redact and unredact, and how a model request is redacted beside the block."
keywords: [redaction, vault, kpz, egress, placeholders, unredact, implementation, neokapi]
---

# Redaction

This note holds the tactical detail behind
[C-10: Redaction and clearance](../../architecture/context/c-10-redaction.md).
The AD states the model and its guarantees. This note covers file formats,
function names and per-reader behaviour.

## Vault files {#vault-files}

A batch sidecar, a package sidecar and the project vault share one file format
(`redaction.FileVault`). Each entry is a `redaction.RedactedValue`, keyed by
document, block ID and token. `Doc` is the project-relative path. Block IDs
repeat across files, and the token counter starts again in every block, so a
key without the document would let one file's original overwrite another's.
Content that sits in no file (an edit record, a note) names itself in its block
ID and records no document.

`Flush` writes version 2 (`fileVaultVersion`). The file records the document
and, for a vault a redacted package names, the vault's ID
(`redaction.FileVault.ID`, optional). `redaction.OpenFileVault` reads from
version 2 (`oldestVaultVersion`) up to the version it writes. The floor stays
put when the written version moves.

- A file with no version, or one below the floor, came from an earlier kapi.
  It is refused with an `*OlderVaultError` (`ErrOlderVault`) that names the
  version found.
- A file above the written version came from a newer kapi. It is refused with
  `ErrNewerVault`.

Either refusal fails merge for that file, a write to the workspace home and a
read of a kept edition. The caller names the command that writes a new vault
(`redaction.WithRun`): `kapi extract` for a batch or package sidecar, whose
entries belong to the files that extraction wrote. For the project vault, the
remedy is a run after moving the file aside, because the old file holds the
only copy of every recorded edit's originals. kapi leaves a refused file as it
is.

`core/project.Layout.PrepareVault` creates `vault/` owner-only and adds it to
`.kapi/.gitignore` when that file ignores less than the whole of `.kapi/`,
before anything is withheld into it.

## Redacted packages {#redacted-packages}

A `.kpz` carries each source file as a skeleton whose entries hold the text of
every block, rendered and as written. With `--with-source` it also carries the
raw bytes. A skeleton has no placeholder form, so a package written under a
policy carries a different file. `host.redactSourceForKpz` runs the `redact`
tool over the source in external mode, with a step that draws each placeholder
as its visible token (`redaction.ShowTokens`), and the format writer writes the
token as text. The skeleton, the raw source and the content-memory lookups all
read that file. The policy's rules, compiled into a detector, read each memory
match and each terms concept as JSON. A match or concept that holds a value is
left out of the package.

Merge restores by visible token within the block, in every plural form and
select case (`redaction.RestoreTree`), keyed by the file's name in the package
and the block ID. Extract reads the original and the redacted file and rejects
the file when their block IDs differ, since merge matches by block. The same
detector then reads the redacted bytes and the text of every redacted block,
and extract rejects the file when it finds a value. A value can survive in the
markup, in a field the reader does not extract, or across an inline code, where
`redaction.Redact` skips a match. A policy that detects entities is rejected
before anything is read, because extract runs no `entity-extract` step.

The manifest records `redaction.vaultId` (`kpz.Redaction`), and the vault file
records the same ID. `kapi extract --format kpz` in a project keeps the vault
among the project's batch vaults. An extract from loose source files writes
`<package>.vault` beside the package. Extract never replaces a vault already at
that path. A workspace cache carries the record in its metadata, with the
package's kind, interchange task and each file's project path, and a pack
writes them back, so a package that a receiver ran a tool over and packed still
merges as what it is.

`kapi merge` rejects a redacted package before it writes anything when the
vault is absent or its ID differs (`host.packageVault`). A vault that records
no ID is refused the same way. Merge restores through the batch-vault path for
an interchange package (`restoreRedactedBlocks`) and through an `unredact` step
in external mode for a workspace. A translation that still holds a placeholder
prefix after the restore stops the merge, naming the file and the block. The
workspace route merges once into the cache to find such a translation before
it writes any file.

The interchange task's revisions in the manifest are unsalted hashes of the
original runs, as in XLIFF 2 and PO, because merge compares them with the
source the project holds.

`kapi exec` never reads the vault. A tool over a redacted package reads and
writes tokens, and the originals reach a file only at merge. Under a
collection's or an item's policy, a tool that sends blocks out over a package
is refused, unless the package's vault is among the project's batch vaults
(`host.packageVaultHere`). A vault beside a package does not prove which rules
withheld its values.

## Policy resolution {#policy-resolution}

`KapiProject.RedactionForPath` resolves a file's policy: the item that claims
the file (`ItemForPath`), else that item's collection, else the defaults.
`host.RedactionFor` wraps it. `RedactionSpec.validateAt` holds every level to
one shape: a declaration that sets `rules`, `detectors` or `placeholder`
without `enabled: true` fails the recipe load.

## Readers {#readers}

### Extract and merge {#extract-and-merge}

`kapi extract` resolves the policy per source before it reads any. The
`--redact` and `--redact-rules` flags layer over each source's policy.
Redaction runs before memory pre-fill, so the content memory is queried with
redacted text. On `kapi merge` the incoming source is always restored, so
per-block staleness compares original against original. The target is
restored unless `--no-restore` is set.

### Ingest {#ingest}

Ingest to a venue (`host/venue/source`) resolves each file's policy with
`host.RedactionFor` and applies it with `host.RedactAtIngest`, vaulting into
the project vault.

### Flows {#flows}

`FlowDefinition.CheckRedactionCoverage`, enforced in flow placement, rejects a
flow that sends source to a remote destination without a `redact` step. A
project flow's tools are built once per pass, so the gate holds it when any
declaration enables redaction (`KapiProject.DeclaresRedaction`). A built-in
flow built for one input file is held when a policy covers that file.

A project flow's input set splits by the policy of each file
(`groupInputsByBinding`). A `redact` step that names no `rules_path` or `rules`
of its own redacts each part under that part's policy
(`App.applyFlowRedaction`). A step that names its own rules keeps them. `kapi
run`, `kapi up` and its plan reach the step through the same assembly. The MCP
`run_flow` tool and the desktop flow preview build their chains under the
policy of the one file they run over. The step detects with its own detectors
and the policy's together. A step that detects entities with no
`entity-extract` ahead of it is refused. A step that sends source out after
`unredact` with no `redact` between them fails placement
(`egress-after-restore`).

### Single-tool runs {#single-tool-runs}

`kapi exec <tool>`, and the MCP tools that run one registry tool over a
caller's text, place the steps themselves (`host/toolrun_redact.go`). When the
tool's contract, refined for its config, carries an API call, `redact` runs
ahead of it under the policy covering the file, settled per file before any
file is read, and `unredact` runs after it.

- The step is configured for the whole block (`WholeBlock`). It redacts blocks
  marked not translatable, and each target locale's runs under tokens of their
  own. Every plural form and select case is redacted the same way, under a
  prefix of its own.
- Unredact puts back an edition whose restored content equals what redact read
  exactly as it was read, and re-stamps a translation's status and origin. The
  two steps around a tool that left a translation alone change nothing about
  it.
- A policy that detects entities is refused, because a run of one tool has no
  entity annotations.
- A tool with no declared contract (no registry entry, or a schema with no
  `toolMeta`) is rejected before it reads a block: over a file a policy covers,
  and over a `.kpz` package in a project that declares any policy.
- A `.kpz` package is one chain over every file it holds, so under a
  collection's or an item's policy such a run is refused.
- The chain each run builds is held to `CheckRedactionCoverage` and
  `CheckPlacement`.

`external-command` hands each block to a program, so its contract declares the
`process-exec` side effect and the policy treats it as a provider call. The
program reads each placeholder as its visible token (`redaction.VisibleText`).
The tool compares the tokens of its input with those of the program's output
(`redaction.CompareTokens`). A token the output drops, alters, repeats or adds
leaves the block as it was and records a failing
`external-command.redaction-placeholder` finding. `kapi exec` exits 3 on it, a
flow run reports it beside its other findings, and `kapi up` prints it under
the run's summary and exits 3.

### The deeper look {#the-deeper-look}

`host/contextdeeper.go` sends chunks of block text to a model. A chunk holds
blocks under one policy only and is redacted under that policy first. Each
chunk carries the policy and the values read back from the vault, so the rest
of its request is redacted as described below. The deeper look reads the
project vault and writes nothing back to it.

### The operation log {#the-operation-log}

The recorder redacts the runs and the note it keeps of each document under
that document's policy, vaulting each run sequence under its edition and
revision, and leaves the change set out of every record of a project that
declares a policy. A document the recorder has only by key is looked up in the
document index. When the file still cannot be named, the document falls under
every policy the recipe declares. Under one policy it is redacted with it.
Under several, its record keeps revisions and hashes only and the workspace
home does not store it, because successive redact passes number their tokens
alike and would overwrite each other's originals.

A translation with no file is kept in the log itself (the workspace home). Its
record is redacted the same way, and the workspace home restores the originals
from the project vault when it reads the edition. On the machine that withheld
them the edition reads whole. Elsewhere it reads with its placeholders. Under a
policy that detects entities, a record keeps revisions and hashes only and the
workspace home keeps no edition.

### Commands outside a tool run {#commands-outside-a-tool-run}

- `kapi voice check --ai` runs its tool between redact and unredact
  (`host.VoiceCheckTools`) under the policy of the file it reads, or
  `defaults.redaction` for inline text.
- `kapi terms expand` holds no block, so it redacts each request under the
  rules of `defaults.redaction` (`host.TermsExpandRedaction`). A withheld term
  goes out as its token, and forms returned for a token are not written.
- The desktop review's AI actions (Fix with AI, Retranslate, Explain, the AI
  pre-review) run their tool through `host.RedactionChain` under the policy of
  the unit's file.

## Redacting a model request {#redacting-a-model-request}

### What a request carries {#what-a-request-carries}

| String | Source | Prompts |
| --- | --- | --- |
| The block, its translations, its plural forms | the block | every prompt |
| The neighbouring blocks | the document | translate |
| The block's key | the block's name | translate |
| The previous source and approved translation | the content memory (`prompt.Context.Prior`) | translate |
| Rejected drafts and reviewers' notes | the decision record (`BlockContext.Rejections`) | translate |
| Each term and its replacement, the do-not-translate terms | the term rules (`profile.TermRuleMap`) | translate, review |
| Guidance, style, patterns, examples | the voice profile (`profile.RenderVoiceGuide`) | translate, review, voice-check |
| The instruction | `--instruction`, the recipe, a fix pass's findings | translate, segment |
| The domain | a tool preset | term-extract, voice-infer |
| The known terms | the terms store | entity-extract |
| The neighbouring lines | the document | media-refine |

The rejection reasons are phrases kapi writes and are sent as they are.

### The egress wrapper {#the-egress-wrapper}

The redact step leaves its policy (`redaction.Policy`: the rule detector and
the placeholder options) on every block it reads in-process, in the block's
secret annotation. A tool's view of a block puts a `redaction.Egress` over that
entry on the view's context (`tool.ContextBinder`). A tool that sends several
blocks in one request binds them together: the translate batch
(`redaction.BindBlocks`), and the voice-infer corpus and the media-refine
neighbours (`redaction.BindCorpus`).

Each exported AI tool constructor and prompt function in `core/ai/tools` wraps
its provider in `aiprovider.Redacting` (`providers/ai/egress.go`). The wrapper
reports the provider's limits and does nothing for a context with no Egress.
It redacts each text part and section of a chat, and every field of a
translate request, before the provider sends it. The prompt recorder sits
inside the wrapper, so `--explain-prompts` shows the request as sent.

The Egress matches the policy's rules and, by literal text, every original the
request's blocks already withhold, so a value an entity step found is redacted
beside the block too. A JSON payload (the translate batch) holds each string
escaped, so the Egress reads the unescaped text and replaces each match at its
escaped span with an escaped token.

### Token sharing {#token-sharing}

- A value a block withholds is drawn as the token the request already shows
  for it: its placeholder tag when the prompt carries runs as tags
  (translate), its visible token (`[REDACTED:Person]`) otherwise. In a batch
  the value is also kept in every other block's entry, so it restores in
  whichever answer the model copies it into.
- A value met only beside the block takes the next token in the block's
  sequence, under a visible token unused elsewhere in the request, and is kept
  in the block's entry. `unredact` restores it from there by visible token.
- A span inside a token the request already shows is left alone.

Only the request that produced a translation fills the entry its tokens
restore from, so the translate tool neither serves a block with an entry from
the session's target cache nor stores its translation there. A later redact
step keeps the values an earlier one left and takes the entry's policy over.

The entry grows in memory only, by at most one value per distinct original the
request carries beside the block. On `samples/northsea`, a policy over the
product and company names adds 250 values to the 23 the redact step recorded,
across 136 blocks, at most 2 in one block, because the voice profile names both
and every request carries it.

### Text-only prompts and machine translation {#text-only-prompts-and-machine-translation}

A prompt that carries text alone (review, quality check, term-extract,
voice-check, voice-infer, entity-extract, axis inference, the media-refine
neighbours, the deeper look) draws each placeholder as its visible token
(`redaction.VisibleText`). entity-extract reports spans in the text it sent,
and `redaction.VisibleSource` maps each back to the runs. A span on a token
names a withheld value and is dropped. The LLM segmenter masks each inline
code, as every segmentation engine does, because its chunks must align with
the runs.

A machine-translation engine reads a redacted block as semantic HTML. Each
withheld value is a placeholder element
(`<span data-type="redaction:person" data-kid="prdx1"></span>`) that maps back
by the mark it carries, and unredact restores it by id. The engine never reads the visible token as text,
because it could translate the token.

### Not covered {#not-covered}

| Path | What is sent to the provider |
| --- | --- |
| Media payloads (media-refine's image crop, speech clip, video frame) | The media as recognised; the rules match text, and a crop or clip holds none |
| Machine-translation plugin engines (`translate` with an MT provider) | The redacted block, each withheld value a placeholder element. The request goes through the plugin's provider, outside `aiprovider.Redacting`, so anything the plugin adds is outside the policy |

## CLI surface {#cli-surface}

- `kapi run secure-translate -i <file> --target-lang <l>`: the in-process flow
  `reader → redact → translate → unredact → writer`.
- `kapi run redact-pii -i <file>`: `entity-extract` then `redact` for the
  common categories.
- `kapi extract --redact` (or `--redact-rules <path>`): a redacted bilingual
  file and its batch sidecar.
- `kapi merge`: restores originals from the batch sidecar after applying the
  returned target; `--no-restore` skips the target restore.

## Code map {#code-map}

Where the parts of [C-10](/contribute/architecture/context/c-10-redaction) are
in the code. The package is `core/redaction/`.

| Concept | Code |
| --- | --- |
| A redacted span | a `model.PlaceholderRun` whose `Type` is `redaction:<category>` |
| Applying detected spans | `redaction.Redact` |
| A file's policy | `KapiProject.RedactionForPath` |
| The flow placement gate | `FlowDefinition.CheckRedactionCoverage` in `core/flow` |
| Redacting a model request | `redaction.Egress`, bound to the call's context, and the provider wrapper `aiprovider.Redacting` (`providers/ai/egress.go`) |
