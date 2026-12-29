---
id: redaction
sidebar_position: 10
title: "Redaction and clearance"
description: "Architecture decision: redaction replaces sensitive spans with protected placeholders before content leaves the machine, and keeps the original in a local vault. The policy resolves per file, and every point where content can leave the machine reads it."
keywords: [redaction, sensitive content, placeholders, unredact, vault, privacy, architecture decision, neokapi]
---

import { RedactionDiagram } from "@neokapi/docs-shared";

# Redaction and clearance

## Summary {#summary}

Redaction replaces sensitive spans (people, unreleased product names, internal
roles, secrets) with protected placeholders before content goes to a model or
an external tool. It restores the originals afterwards. The main property is
**locality**: the original value stays on the machine. Detection runs offline
by default. The replacement contains only a coarse category. The mapping from
original to placeholder is stored in a local vault. The vault is never
serialized into content passed to a tool, a prompt or an exchange file.

Redaction is part of the framework, like pseudo-translation and
search-and-replace. It consists of two pipeline tools (`redact` and
`unredact`), a built-in `secure-translate` flow, and integration with
extract, merge, ingest and every model request.

<RedactionDiagram
  original="Email Sarah Chen the Project Halcyon launch date."
  redact={[{ text: "Sarah Chen", label: "Person" }, "Project Halcyon"]}
  translated="Envoyez à Sarah Chen la date de lancement de Project Halcyon."
  notes={["source stays on the machine", "sent out: placeholders only", "originals restored from the local vault"]}
  caption="A redacted span is sent as a placeholder. The original is restored from the vault."
/>

## Context {#context}

Content is translated with cloud models and external tools. Some source text
must not be sent to either, such as pre-announcement product names, named
individuals and confidential roles. There are two requirements. The
sensitive text must be absent from anything that leaves the machine. The
finished translation must read naturally with the originals back in place.

A find-and-replace meets at most one of these. Storing the mapping with the
document leaks it. Keeping no mapping makes restoration impossible. The
content model already has a suitable primitive, the placeholder run. Its
semantics list redaction as a use case, and the streaming pipeline preserves
inline codes across translation.

## Decision {#decision}

### The placeholder model {#the-placeholder-model}

A redacted span becomes a placeholder run with a type of the form
`redaction:<category>`, which follows the `entity:` prefix of the semantic
vocabulary ([the content model](../foundations/content-model.md)). The run has
a stable id (the token), a visible stand-in (default template
`[REDACTED:{category}]`), and constraints that mark it non-deletable and
non-cloneable. Categories are free-form strings. The defaults contain a
recommended set.

**No field of the run contains the original text.** Any serialized artifact
can therefore be scanned for the secret. A scan that finds nothing is the
audit.

### Locality {#the-locality-guarantee}

The original is stored only in a **vault**. Each backing is used for one
lifetime:

| Backing | Where | For |
| --- | --- | --- |
| A secret annotation on the block | process memory | single-run flows and single-tool runs |
| A batch sidecar | `vault/batches/<batch-id>.json` in the checkout's state directory | the extract, external tool, merge round trip, including a project's redacted `.kpz` |
| A package sidecar | `<package>.kpz.vault`, beside the package | a redacted `.kpz` extracted from files outside a project |
| The project vault | `vault/redaction.json` in the checkout's state directory | continuous ingest and the operation log, which have no batch id |

The secret annotation is stored under a key that no format writer
serializes. `unredact` deletes it after restoring, so it cannot reach an
output file. File vaults are written owner-only. They key each original by
document, block ID and token, because block IDs and tokens repeat across
files. If a vault was written by a kapi version outside the range the reader
accepts, the reader rejects it and does not rewrite it, because it contains
the only copy of the originals. File format and version window:
[Vault files](../../implementation/context/redaction.md#vault-files).

`vault/` is beside `work/` in the checkout's state directory
([the project model](project-model.md)). The two are different. If `work/` is
lost, kapi recomputes it with CPU time, so deleting it is always safe. The
vault is the only place where originals are kept. If it is lost, redacted
content cannot be restored. kapi never deletes it. kapi creates the directory
owner-only and excludes it from version control before it writes anything to
it.

For model calls the guarantee comes from the structure. A block with inline
codes is rendered through the placeholder protocol, which shows each
placeholder as an opaque token. The model therefore receives neither the
original nor the visible label. The response is matched back to the source
run by id, and the placeholder is kept through the round trip
([Prompts and batching](../multilingual/prompts-and-batching.md)).

### Redacted packages {#redacted-packages}

A `.kpz` stores each source file as a skeleton that contains the text of
every block. A skeleton has no placeholder form. A package written under a
policy therefore contains a redacted copy of each source file, in which every
placeholder is written as its visible token. The skeleton, the optional raw
source and the content-memory lookups all read that copy. Memory matches and
terms concepts that contain a withheld value are left out of the package.
Extract scans the redacted bytes and the texts of every language again with the
same detector. It rejects a file in which a value remains: in markup, in a
translation beside its text, or in a field the reader does not extract. It also
rejects a file whose path contains a value.

The manifest records the vault's ID. The vault is kept outside the package:
with the project's batch vaults, or beside the package for an extract from
loose files. `kapi merge` rejects a redacted package whose vault is missing or
has a different ID. It restores by visible token within each block. It stops
on a translation that still contains a placeholder after the restore. A tool
run over a package reads and writes tokens and never reads the vault. Detail:
[Redacted packages](../../implementation/context/redaction.md#redacted-packages).

### Detection {#detection}

Detection produces spans (byte offsets plus a category). The redaction pass
uses them. There are two backends:

- **Rules** (default, offline): literal terms and regular expressions from a
  dedicated rules file. This backend is deterministic. It is the only backend
  that keeps the locality guarantee without exceptions.
- **Entities** (opt-in): `redact` reads the entity annotations that an
  upstream `entity-extract` step added to the block, and redacts the
  configured categories. A local model keeps everything on the machine. A
  cloud model gives better coverage, but sends the source during detection.
  When a policy has rules, a redact step applies them before that model reads
  the source. Listing a category in `redact`'s entity-type list enables entity
  detection. Dates, times, currencies and measurements are not in the
  defaults, because they usually need locale formatting and do not need to be
  hidden.

Entity detection needs no condition language in the tool schema. The
credential requirement is declared statically on `entity-extract`. Adding
that tool to a flow is ordinary composition. The input requirement is an IO
contract derived from config. When `redact`'s config enables entities, a
contract resolver makes its `entity` port required. A flow with no upstream
producer then fails data-flow validation. It does not pass content through
unredacted
([the tool system](../engine/tool-system.md)). A route that runs no entity step
at all, such as an extract, rejects a policy that detects entities.

An entity annotation has a name and a place, and a model often gets the place
wrong. `redact` therefore withholds the name wherever it occurs in the text, in
every form a rule finds a term in. **An entity is never skipped.** When the name is
nowhere in the text, no part of the text can be singled out, so `redact` withholds
all of it and no request contains it. The part of a name that is next to a
placeholder is withheld as a name too, unless it is an ending of the name behind
the placeholder. What counts as an ending is a matter of its form: a few small
letters, in a script that has capitals. Its length alone is no criterion.

**A text that nobody looked at is not a text without names.** A recognizer can fail,
and a model can leave a text out of its reply. An entity step marks each text it
was given and did not look at, and `redact` withholds all of a marked text. In a
flow that redacts no entities the mark has no effect. The run reports how many
blocks were not looked at in both cases.

Two finds that overlap become one placeholder over both, so no part of either value
stays in the text.

### Redaction as a structured edit {#redaction-is-a-structured-edit}

`redact` is a **transformer** ([the tool system](../engine/tool-system.md)). It
produces an edit plan: span-to-replacement edits plus the originals to store
in the vault. The framework applier rewrites the source. The plan is a known
span map, so the applier moves the remaining run-anchored overlays onto the
redacted runs in one pass. A term annotation moves with the rewrite. A span
that overlaps a redacted span is dropped, including the entity spans that
`redact` used. The applier stores originals in the vault as it replaces them,
so the rewrite and the vault write are atomic. When an inline code splits a
value, each piece becomes a placeholder of its own, and the vault records the
whole value beside the piece.

### Restoration {#restoration}

`unredact` and `kapi merge` restore in two ways, because some formats keep
inline structure on write and some do not:

- **By placeholder id**, for formats and channels that keep the structure:
  in-process pipelines, XLIFF, and machine-translation engines that receive
  the placeholder as a markup element.
- **By visible token text**, for formats and channels that flatten the
  placeholder to its string. The visible token is unique within a block, so
  the match is unambiguous.

### Policy and readers {#the-policy-and-its-readers}

`kapi.yaml` declares redaction under `defaults.redaction`, on a collection and
on a content item. Each declaration refers to a separate rules file, so the
sensitive term list is kept out of the committed project manifest:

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

A file's policy is the most specific declaration that covers it: the
content item that matches the file, or else its collection, or else the
defaults. The selected declaration replaces the others completely. Rules,
detectors and placeholders are not merged. `enabled: false` turns redaction
off for a scope. Content that is not in a file (the text of an MCP call) uses
the defaults. The policy is a per-file setting. It does not resolve through
the context point
([Coordinates and governance](coordinates-and-governance.md)).

If only one component read the policy, content would leave unredacted through
every other path. Every point where content can leave the machine therefore
reads the policy. Each reader applies the policy of the file it is
processing:

1. **Extract.** `kapi extract` redacts each source before memory pre-fill, with
   the translations in the source, and writes the batch sidecar. It then
   searches each unit as the writer renders it. A unit that still contains a value
   is left out and reported by file and position. An earlier extract is reused
   only under the same rules. Merge always restores the incoming source. It
   restores the target unless configured otherwise.
2. **A server.** Everything that sends a project's content or context to a
   server fails while any declaration enables redaction
   (`KapiProject.RefuseRedactedPush`): a push, a dry run of one, an `up` that
   ends in a push, and the sending half of a context sync. It fails before the
   first request. It does not depend on which files are sent, because a push
   also sends the project's decisions and context, and it does
   not read the rules file. The reason: a pushed block includes more than its
   text (its translations, properties, notes, name and the editor's rendering),
   and the redact step rewrites the text.

   A server that reads a project's files from its repository applies the same
   rule, from the same function, to the `kapi.yaml` it finds there
   (`CheckManifestRedaction`). It stores nothing from a project that declares
   redaction. A redaction setting that cannot be read stops it too, because the
   server cannot tell such a project from one without rules. A fault elsewhere in
   the file does not.
3. **Flows.** Every `redact` step applies the policy of the file it reads,
   whichever surface started the flow (the CLI, an MCP call or Kapi Desktop) and
   whether the flow is built in or the project's own. Rules on the step, and the
   kinds of names it lists, apply together with the policy's and never replace
   them. A package contains
   files of several collections in one chain, so a flow over it applies every
   policy of the project to all of it.

   In a project that declares redaction, a gate rejects three kinds of flow
   before anything is sent: a flow that sends source to a remote destination
   without a `redact` step before it; a flow that sends source out after
   `unredact` without redacting again; and a flow whose entity step sends source
   to a remote model before a `redact` step has applied the policy's rules. A
   model on the machine is not a remote destination.

   The gate does not insert a step into a flow somebody wrote, because a silent
   rewrite would change the meaning of that flow. A built-in flow is kapi's own.
   When its entity step comes first, as in `redact-pii`, kapi adds a step ahead
   of it that applies the policy's rules.

   **A `redact` step that would withhold nothing is an error.** A step with
   neither rules nor entity detection stops the flow, in a project, outside one
   and on a server, and so does a rules file without rules. One case is
   exempt: a flow that also reads files under no policy, in a project that has
   a policy for others. The step passes those files on.
4. **Single-tool runs.** `kapi exec <tool>` and the MCP tools that run one
   registry tool do not use a user flow. The run therefore places `redact`
   before any tool whose contract includes an API call or a process
   execution (`external-command`), and `unredact` after it. Under a policy,
   kapi rejects a tool with no declared contract. `external-command` fails a
   block whose program changed a placeholder token. A run of `redact` itself
   applies the policy together with the rules of the call, and stops when there
   are neither.
5. **The deeper look.** Each chunk sent to a model contains blocks under one
   policy, and is redacted under that policy first.
6. **The operation log.** The record of an applied edit is sent to every
   context backend that the project shares its context through
   ([the context store and graph](context-store-and-graph.md#edits-are-recorded-as-content-edit)).
   The recorder therefore redacts it under the document's policy and stores
   the originals in the project vault. If the policy for a record cannot be
   determined, the record keeps only revisions and hashes.

The desktop review's AI actions, `kapi voice check --ai` and
`kapi terms expand` also apply the policy of the content they send.
Per-reader detail:
[Readers](../../implementation/context/redaction.md#readers).

### Request contents {#everything-a-request-carries}

A model request contains more than the block. It also contains neighbouring
blocks, the block's key, its prior version from the content memory
([Content memory](content-memory.md)), rejected drafts and reviewers' notes,
term rules ([Terms](terms.md)), the voice guide
([Voice profiles](voice-profiles.md)), instructions and presets. The policy
applies to all of it.

The redact step stores its policy on each block's secret annotation. A tool's
view of the block binds the redaction egress to the call's context. Every AI
tool wraps its provider in a redacting wrapper. The wrapper redacts every text
part and request field before the provider sends it. It matches the policy's
rules. It also matches every original that the request's blocks have already
withheld, inside a longer word too, since a language adds endings to a name. A
value that an entity step found is therefore also redacted where it appears
outside the block. A withheld value
is shown as the token that the request already uses for it. A value found only
outside the block gets a new token, stored in the block's entry, so `unredact`
can restore it. A text beside the block is redacted under the policy of its own
block first, and shows a blank (`[…]`) in place of a withheld value, because that
value does not belong in the reply. A text-only prompt shows each placeholder as its
visible token.
The prompt recorder runs inside the wrapper, so `--explain-prompts` shows the
request as sent.

An entity step reads the current text of a block. Under a policy that detects
entities, a string beside the block is sent when it is a rule of the project: a
term, the voice, an instruction in `kapi.yaml`. **What somebody else wrote is
left out**, because it can contain names that no step searched for: the block's
prior version, its key, the translations of the blocks beside it, the wording and the
note of a rejection. An instruction
typed for one run is rejected. So is a flow with a step that sends translations,
because an entity step reads the originals only. What each request contains:
[Request contents](../../implementation/context/redaction.md#what-a-request-carries).

A provider can draw its prompt from the fields of a request, so the policy is
applied once more to the finished messages. **A request that still contains a
value after this is not sent.** The error message gives the document and the
position of the text, and never the value. A tool that translates leaves the
text out and goes on. A tool that checks stops, because a check that skips a
text would report it as passed.

The redact step, the egress and the search of an extracted file read a text in
the same ways, so the redact step replaces what a search would find. Each reads
the text as it is, with JSON escapes, character references and percent signs
decoded, without formatting, and with the marks in a key or an address as spaces.
In each of these, a term and a withheld value are compared as a reader sees them:
any white space is one space, a character that shows nothing counts for nothing,
and a letter is the same as one character or as two. A `pattern` rule means what
its author wrote, white space included. A match covers the whole stretch of the
text, and the vault keeps that stretch, so a restore gives back the same bytes.

Two paths are outside the wrapper. Media payloads are outside it because rules
cannot match them. Machine-translation plugin engines are outside it because
they receive the redacted block with placeholder elements through their own
provider. The translate tool searches that text in the same way before it hands
it to the engine. The full table of request strings, token sharing and exclusions:
[Redacting a model request](../../implementation/context/redaction.md#redacting-a-model-request).

### CLI surface {#cli-surface}

`kapi run secure-translate` runs `reader → redact → translate → unredact →
writer` in process. `kapi run redact-pii` runs `entity-extract` then `redact`.
`kapi extract --redact` (or `--redact-rules <path>`) writes a redacted
bilingual file, and `kapi merge` restores from its sidecar. Flags:
[CLI surface](../../implementation/context/redaction.md#cli-surface). The
user guide is [Redaction](/framework/redaction).

### Open direction: clearance levels {#open-direction-clearance-as-a-destination-ladder}

Redaction is binary at each reader: a span is either withheld or sent. A
possible extension is **clearance**: governance at a point over an ordered
list of destinations. The working tree would contain originals, and each
further destination would need explicit clearance. No clearance level exists
in the code. The vault's exclusion from sharing is defined by where the vault
is stored and by this decision. No policy setting can express it.

## Rationale {#rationale}

**Placeholder runs instead of text substitution.** Inline codes are already
protected from translation. They pass through the streaming pipeline and
round-trip through bilingual formats. A model and an external tool handle a
redaction like any other protected token.

**The original stored outside the run.** This makes the guarantee auditable:
any serialized artifact can be scanned for the secret.

**Two restore paths.** Restore by id is exact, but it needs the inline
structure to be kept. Plain-text formats drop that structure. For them, a
text match on a token that is unique per block works.

**Rules by default, models opt-in.** Rule-based detection is deterministic
and offline, and it cannot leak anything itself. Model detection with a cloud
model sends source during detection, so it is opt-in.

**A separate rules file.** The term list is itself sensitive. A separate file
can stay untracked, and `kapi.yaml` still records that redaction is enabled.

## Consequences {#consequences}

- No serialized artifact, prompt or exchange file contains a withheld
  original. The only copy is in the vault on the machine that withheld it.
- A text kapi cannot redact completely is not translated and not extracted. The
  run reports it, and a person changes the text or the rule.
- Every egress point reads the same per-file policy. A new path that sends
  content out needs a new reader. The placement gate and the provider wrapper
  reject paths that skip it.
- A vault cannot be regenerated. Deleting `work/` costs nothing. Deleting
  `vault/` makes withheld content unrecoverable.
- Entity detection improves coverage. It requires an upstream step with
  credentials, and with a cloud model it sends source during detection.

## See also {#see-also}

- [The project model](project-model.md): where the vault is stored and
  what deleting `work/` costs.
- [Processing Engine](../engine/processing-engine.md): the
  in-process vault that moves with the block through the stream.
- [Tool System](../engine/tool-system.md): transformers, IO
  contracts and the placement pass.
- [Content Model](../foundations/content-model.md): placeholder
  runs and the semantic vocabulary.
- [Bilingual Format Interop](../multilingual/bilingual-interop.md):
  the extract and merge round trip that redaction is part of.

## Implementation notes {#implementation-notes}

- [Redaction](../../implementation/context/redaction.md): vault format, packages, per-reader detail, request redaction.
