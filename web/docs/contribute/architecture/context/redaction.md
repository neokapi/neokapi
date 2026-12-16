---
id: redaction
sidebar_position: 10
title: "Redaction and clearance"
description: "Architecture decision: redaction replaces sensitive spans with protected placeholders before content leaves the machine, keeping the original in a local vault; the policy resolves per file and is read at every point content can leave."
keywords: [redaction, sensitive content, placeholders, unredact, vault, privacy, architecture decision, neokapi]
---

import { RedactionDiagram } from "@neokapi/docs-shared";

# Redaction and clearance

## Summary {#summary}

Redaction replaces sensitive spans (people, unreleased product names, internal
roles, secrets) with protected placeholders before content goes to a model or
an external tool, and restores the originals afterwards. The defining property
is **locality**: the original value stays on the machine. Detection runs
offline by default. The replacement carries only a coarse category. The
original-to-placeholder mapping lives in a local vault, which is never
serialized into content handed to a tool, a prompt or an exchange file.

The capability is framework-native, a peer of pseudo-translation and
search-and-replace. It ships as two pipeline
tools (`redact` and `unredact`), a built-in `secure-translate` flow, and
integration with extract, merge, ingest and every model request.

<RedactionDiagram
  original="Email Sarah Chen the Project Halcyon launch date."
  redact={[{ text: "Sarah Chen", label: "Person" }, "Project Halcyon"]}
  translated="Envoyez à Sarah Chen la date de lancement de Project Halcyon."
  notes={["source on the machine", "what leaves: placeholders, no originals", "originals restored from the local vault"]}
  caption="A redacted span leaves as a placeholder and returns to its original from the vault."
/>

## Context {#context}

Content is translated with cloud models and external tools, and some source
must not be disclosed to either: pre-announcement product names, named
individuals, confidential roles. The requirement has two sides. The sensitive
text must be absent from anything that leaves the machine, and the finished
translation must read naturally with the originals back in place.

A find-and-replace meets one side at most. Storing the mapping with the
document leaks it, and keeping no mapping loses the ability to restore. The
content model already has the right primitive, the placeholder run, whose
semantics name redaction as a use case, and the streaming pipeline preserves
inline codes across translation.

## Decision {#decision}

### The placeholder model {#the-placeholder-model}

A redacted span becomes a placeholder run with a type of the form
`redaction:<category>`, mirroring the `entity:` prefix of the semantic
vocabulary ([the content model](../foundations/content-model.md)). The run carries a
stable id (the token), a visible stand-in (default template
`[REDACTED:{category}]`), and constraints marking it non-deletable and
non-cloneable. Categories are free-form strings, with a recommended set in the
defaults.

**The run holds the original text in no field.** Any serialized artifact can
therefore be scanned for the secret, and a clean scan is the audit.

### The locality guarantee {#the-locality-guarantee}

The original is stored only in a **vault**. Each backing serves one lifetime:

| Backing | Where | For |
| --- | --- | --- |
| A secret annotation on the block | process memory | single-run flows and single-tool runs |
| A batch sidecar | `vault/batches/<batch-id>.json` in the checkout's state directory | the extract, external tool, merge round trip, including a project's redacted `.kpz` |
| A package sidecar | `<package>.kpz.vault`, beside the package | a redacted `.kpz` extracted from files outside a project |
| The project vault | `vault/redaction.json` in the checkout's state directory | continuous ingest and the operation log, which have no batch id |

The secret annotation sits under a key no format writer serializes, and
`unredact` deletes it after restoring, so it cannot reach an output file. File
vaults are written owner-only and key each original by document, block ID and
token, because block IDs and tokens repeat across files. A vault written by an
older or newer kapi than the reader accepts is refused rather than rewritten,
since it holds the only copy of the originals. File format and version window:
[Vault files](../../implementation/context/redaction.md#vault-files).

`vault/` sits beside `work/` in the checkout's state directory
([the project model](project-model.md)). The two differ in kind. Losing `work/` costs
CPU, so deleting it is always safe. The vault is the only place originals are
kept, so losing it means redacted content cannot be restored, and kapi never
deletes it. The directory is created owner-only and kept out of version
control before anything is withheld into it.

For model calls the guarantee is structural. A block with inline codes is
rendered through the placeholder protocol, which presents each placeholder as
an opaque token, so the model receives neither the original nor the visible
label. The response is matched back to the source run by id, and the
placeholder survives the round trip
([Prompts and batching](../multilingual/prompts-and-batching.md)).

### Redacted packages {#redacted-packages}

A `.kpz` carries each source file as a skeleton holding the text of every
block, and a skeleton has no placeholder form. A package written under a
policy therefore carries a redacted copy of each source file, in which every
placeholder is written as its visible token. The skeleton, the optional raw
source and the content-memory lookups all read that copy, and memory matches
or terms concepts that contain a withheld value are left out of the package.
Extract re-scans the redacted bytes with the same detector and rejects a file
in which a value survives (in markup, in a field the reader does not extract,
or across an inline code).

The manifest records the vault's ID, and the vault stays outside the package:
among the project's batch vaults, or beside the package for an extract from
loose files. `kapi merge` refuses a redacted package whose vault is absent or
carries another ID, restores by visible token within each block, and stops on a
translation that still holds a placeholder after the restore. A tool run over
a package reads and writes tokens and never reads the vault. Detail:
[Redacted packages](../../implementation/context/redaction.md#redacted-packages).

### Detection {#detection}

Detection produces spans (byte offsets plus a category) that the redaction
pass consumes. Two backends:

- **Rules** (default, offline): literal terms and regular expressions from a
  dedicated rules file. Deterministic, and the only backend that keeps the
  locality guarantee without qualification.
- **Entities** (opt-in): `redact` reads the entity annotations an upstream
  `entity-extract` step left on the block and redacts the configured
  categories. A local model keeps everything on the machine. A cloud model
  trades that for coverage during detection only. Naming a category in
  `redact`'s entity-type list enables entity detection. Dates, times,
  currencies and measurements are outside the defaults, because they usually
  need locale formatting rather than hiding.

Entity detection needs no condition language in the tool schema. The
credential requirement is declared statically on `entity-extract`, and adding
that tool to a flow is composition. The input requirement is a config-derived
IO contract: when `redact`'s config enables entities, a contract resolver makes
its `entity` port required, so a flow with no upstream producer fails
data-flow validation instead of passing content through unredacted
([the tool system](../engine/tool-system.md)).

### Redaction is a structured edit {#redaction-is-a-structured-edit}

`redact` is a **transformer** ([the tool system](../engine/tool-system.md)). It
produces an edit plan (span-to-replacement edits plus the originals to vault),
and the framework applier rewrites the source. Because the plan is a known
span map, the applier rebases surviving run-anchored overlays onto the
redacted runs in one pass: a term annotation follows the rewrite, and a span
overlapping a redacted span, including the consumed entity spans, is dropped.
The applier vaults originals as it replaces, so the rewrite and the secret
capture are atomic.

### Restoration {#restoration}

`unredact` and `kapi merge` restore by two paths, because formats differ in
whether they keep inline structure on write:

- **By placeholder id**, for structure-preserving carriers: in-process
  pipelines, XLIFF, and machine-translation engines that receive the
  placeholder as a markup element.
- **By visible token text**, for carriers that flatten the placeholder to its
  string. The visible token is unique within a block, so the match is
  unambiguous.

### The policy and its readers {#the-policy-and-its-readers}

The recipe declares redaction under `defaults.redaction`, on a collection and
on a content item. Each declaration points at a separate rules file, so the
sensitive term list stays out of the committed recipe:

```yaml
defaults:
  redaction:
    enabled: true
    rules: redaction.yaml         # keep it out of version control
    detectors: [rules]            # opt in: entities
    placeholder: "[REDACTED:{category}]"
collections:
  - name: legal
    redaction:                    # replaces defaults.redaction for these files
      enabled: true
      rules: legal-redaction.yaml
    content:
      - path: "legal/*.md"
```

A file's policy is the most specific declaration covering it: the claiming
item, else its collection, else the defaults.
The winning declaration replaces the others whole, with no merge of rules,
detectors or placeholders, and `enabled: false` takes a scope out of redaction.
Content in no file (an MCP call's text) falls under the defaults. The policy is
a per-file setting today and does not yet resolve through the context point
([Coordinates and governance](coordinates-and-governance.md)).

A policy with one reader fails open everywhere else, so the policy is read at
every point content can leave, and each reader applies the policy of the file
it holds:

1. **Extract.** `kapi extract` redacts each source before memory pre-fill and
   writes the batch sidecar. Merge restores the incoming source always and the
   target unless told otherwise.
2. **Ingest.** The push to a venue redacts each file as it is read in and
   vaults into the project vault.
3. **The flow placement gate.** A project that declares redaction rejects any
   flow that sends source to a remote destination without a `redact` step
   ahead of it, and any flow that sends source out after `unredact` without
   redacting again. The gate refuses
   rather than inserting a step, because a silent rewrite would change what the
   user's flow means. A `redact` step with no rules of its own redacts each
   file under that file's policy.
4. **Single-tool runs.** `kapi exec <tool>` and the MCP tools that run one
   registry tool compose no user flow, so the run places `redact` ahead of a
   tool whose contract carries an API call or a process execution
   (`external-command`), and `unredact` after it. A tool with no declared
   contract is refused under a policy. `external-command` fails a block whose
   program altered a placeholder token.
5. **The deeper look.** Each chunk sent to a model holds blocks under one
   policy and is redacted under it first.
6. **The operation log.** The record of an applied edit travels to every
   context backend the project shares its context through
   ([the context store and graph](context-store-and-graph.md#edits-are-recorded-as-content-edit)),
   so the recorder redacts it under the document's policy and vaults into the
   project vault. A record whose policy cannot be settled keeps revisions and
   hashes only.

The desktop review's AI actions, `kapi voice check --ai` and `kapi terms
expand` also run under the policy of the content they send. Per-reader detail:
[Readers](../../implementation/context/redaction.md#readers).

### Everything a request carries {#everything-a-request-carries}

A model request carries more than the block: neighbouring blocks, the block's
key, its prior version from the content memory
([Content memory](content-memory.md)), rejected drafts and reviewers' notes, term
rules ([Terms](terms.md)), the voice guide
([Voice profiles](voice-profiles.md)), instructions and presets. The policy covers
all of it.

The redact step leaves its policy on each block's secret annotation. A tool's
view of the block binds the redaction egress to the call's context, and every
AI tool wraps its provider in a redacting wrapper, which redacts every text
part and request field before the provider sends it. The wrapper matches the
policy's rules and, by literal text, every original the request's blocks
already withhold, so a value an entity step found is also redacted where it
appears beside the block. A withheld value is drawn as the token the request
already shows for it, and a value met only beside the block takes a fresh
token kept in the block's entry, so `unredact` can restore it. A prompt that
carries text alone draws each placeholder as its visible token. The prompt
recorder sits inside the wrapper, so `--explain-prompts` shows the request as
sent.

Two paths stay outside the wrapper: media payloads, which rules cannot match,
and machine-translation plugin engines, which receive the redacted block with
placeholder elements through their own provider. The full table of request
strings, token sharing and exclusions:
[Redacting a model request](../../implementation/context/redaction.md#redacting-a-model-request).

### CLI surface {#cli-surface}

`kapi run secure-translate` runs `reader → redact → translate → unredact →
writer` in process. `kapi run redact-pii` runs `entity-extract` then `redact`.
`kapi extract --redact` (or `--redact-rules <path>`) emits a redacted
bilingual file, and `kapi merge` restores from its sidecar. Flags:
[CLI surface](../../implementation/context/redaction.md#cli-surface). The
user guide is [Redaction](/framework/redaction).

### Open direction: clearance as a destination ladder {#open-direction-clearance-as-a-destination-ladder}

Redaction is binary at each reader: a span is withheld or it is not. The
direction it points at is **clearance**, governance at a point over a ladder of
destinations, where the working tree holds originals and each further
destination needs explicit clearance. No clearance level exists in the tree
yet. The exclusion the vault encodes is expressed by its placement and by this
decision, and no policy can state it.

## Rationale {#rationale}

**Placeholder runs over text substitution.** Inline codes are already
protected from translation, survive the streaming pipeline and round-trip
through bilingual formats. A model and an external tool treat a redaction as
they treat any other protected token.

**The original kept off the run.** The guarantee becomes auditable: any
serialized artifact can be scanned for the secret.

**Two restore paths.** Id-based restore is exact but needs inline structure to
survive. Plain-text carriers drop it, so a text match on a per-block-unique
token covers them.

**Rules by default, models opt-in.** Rule-based detection is deterministic and
offline and cannot itself leak. Model detection with a cloud model discloses
source during detection, so it stays opt-in.

**A separate rules file.** The term list is itself sensitive. A separate file
can stay untracked while the recipe records that redaction is enabled.

## Consequences {#consequences}

- No serialized artifact, prompt or exchange file holds a withheld original;
  the vault on the machine that withheld it is the only copy.
- Every egress point reads the same per-file policy, so adding a new path that
  sends content out means adding a reader, and the placement gate and the
  provider wrapper refuse paths that skip it.
- A vault cannot be regenerated. Deleting `work/` is free; deleting `vault/`
  makes withheld content unrecoverable.
- Entity detection improves coverage at the cost of a credentialed upstream
  step and, with a cloud model, disclosure during detection.

## See also {#see-also}

- [The project model](project-model.md): where the vault sits and
  what deleting `work/` costs.
- [Processing Engine](../engine/processing-engine.md): the
  in-process vault riding the block through the stream.
- [Tool System](../engine/tool-system.md): transformers, IO
  contracts and the placement pass.
- [Content Model](../foundations/content-model.md): placeholder
  runs and the semantic vocabulary.
- [Bilingual Format Interop](../multilingual/bilingual-interop.md):
  the extract and merge round trip redaction slots into.

## Implementation notes {#implementation-notes}

- [Redaction](../../implementation/context/redaction.md): vault format, packages, per-reader detail, request redaction.
