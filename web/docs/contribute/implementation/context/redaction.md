---
sidebar_position: 10
title: "Redaction"
description: "The vault file format and its version window, redacted .kpz packages, where each reader places redact and unredact, and how a model request is redacted beside the block."
architecture: ../../architecture/context/redaction.md
keywords: [redaction, vault, kpz, egress, placeholders, unredact, implementation, neokapi]
---

# Redaction

Implements [Redaction and clearance](../../architecture/context/redaction.md).

The AD describes the model and its guarantees. This note covers file formats,
function names and the behaviour of each reader.

## Vault files {#vault-files}

A batch sidecar, a package sidecar and the project vault use one file format
(`redaction.FileVault`). Each entry is a `redaction.RedactedValue`, keyed by
document, block ID and token. `Doc` is the project-relative path. Block IDs
repeat across files, and the token counter restarts in every block. Without the
document in the key, the original from one file could overwrite the original
from another. Content that is in no file (an edit record, a note) identifies
itself in its block ID and records no document.

`Flush` writes version 2 (`fileVaultVersion`). The file records the document.
For a vault that a redacted package refers to, it also records the vault's ID
(`redaction.FileVault.ID`, optional). `redaction.OpenFileVault` reads from
version 2 (`oldestVaultVersion`) up to the version it writes. The lowest
readable version stays the same when the written version increases.

- A file with no version, or a version below the lowest readable one, came from
  an earlier kapi. It is rejected with an `*OlderVaultError` (`ErrOlderVault`)
  that reports the version found.
- A file above the written version came from a newer kapi. It is rejected with
  `ErrNewerVault`.

Either rejection makes these operations fail: a merge of that file, a write to
the workspace home, and a read of a kept edition. The caller passes the command
that writes a new vault (`redaction.WithRun`). For a batch or package sidecar,
that command is `kapi extract`, because the sidecar's entries belong to the
files that extraction wrote. For the project vault, the fix is to move the file
aside and run again, because the old file contains the only copy of the
originals of every recorded edit. kapi does not change a rejected file.

`core/project.Layout.PrepareVault` creates `vault/` with owner-only access
before anything is written into it. It adds `vault/` to `.kapi/.gitignore` when
that file does not already ignore all of `.kapi/`.

## Redacted packages {#redacted-packages}

A `.kpz` contains each source file as a skeleton. The skeleton's entries contain
the text of every block, both rendered and as written. With `--with-source`,
the package also contains the raw bytes. A skeleton has no placeholder form, so
a package written under a policy contains a different file.
`host.redactSourceForKpz` runs the `redact` tool over the source in external
mode. One step renders each placeholder as its visible token
(`redaction.ShowTokens`), and the format writer writes the token as text. The
skeleton, the raw source and the content-memory lookups all read that file. The
policy's rules are compiled into a detector. `redactedSource.holds` reads each
memory match and each terms concept as JSON, and each text of a match with its
inline codes left out. A match or concept that contains a value is left out of
the package.

Merge restores values by visible token within the block, in every plural form
and select case (`redaction.RestoreTree`). The key is the file's name in the
package and the block ID. Extract reads the original and the redacted file, and
rejects the file when their block IDs differ, because merge matches by block.
The same detector then reads the redacted bytes. `redaction.Egress.Holds` reads
each tag and each line of them again (`markupAndText`), and the texts of every
block in every language, with its earlier translations and its notes
(`blockTexts`), also without their formatting and codes. Extract rejects the file
when any of these finds a value. A value can remain in the markup, in a
translation beside its text, or in a field the reader does not extract. The path
of the file is read too, because the package and its name contain it.

Extract runs no `entity-extract` step, so `resolveRedaction` rejects a policy that
detects entities before anything is read, whatever the format.
`RedactFileAtIngest` rejects one too, for the deeper look.

The manifest records `redaction.vaultId` (`kpz.Redaction`), and the vault file
records the same ID. In a project, `kapi extract --format kpz` stores the vault
with the project's batch vaults. An extract from loose source files writes
`<package>.vault` beside the package. Extract never replaces an existing vault
at that path. A workspace cache stores the record in its metadata, with the
package's kind, interchange task and each file's project path. A pack writes
them back. A package that a receiver ran a tool over and packed again therefore
still merges as the same kind of package.

`kapi merge` rejects a redacted package before it writes anything when the
vault is absent or its ID differs (`host.packageVault`). It rejects a vault that
records no ID in the same way. For an interchange package, merge restores
through the batch-vault path (`restoreRedactedBlocks`). For a workspace, it
restores through an `unredact` step in external mode. If a translation still
contains a placeholder prefix after the restore, the merge stops and reports
the file and the block. The workspace route first merges into the cache to find
such a translation, before it writes any file.

The interchange task's revisions in the manifest are unsalted hashes of the
original runs, as in XLIFF 2 and PO. Merge compares them with the project's
source.

`kapi exec` never reads the vault. A tool that runs over a redacted package
reads and writes tokens, and the originals are written to a file only at merge.
Under a collection's or an item's policy, a tool that sends blocks out over a
package is rejected, unless the package's vault is one of the project's batch
vaults (`host.packageVaultHere`). A vault beside a package does not prove which
rules withheld its values.

## Policy resolution {#policy-resolution}

`KapiProject.RedactionForPath` resolves a file's policy. It uses the policy of
the item that claims the file (`ItemForPath`), else that item's collection,
else the defaults. `host.RedactionFor` wraps it. `RedactionSpec.validateAt`
checks every level against one shape. A declaration that sets `rules`,
`detectors` or `placeholder` without `enabled: true` fails the load of `kapi.yaml`.

## Readers {#readers}

### Extract and merge {#extract-and-merge}

`kapi extract` resolves the policy for each source before it reads any source.
The `--redact` and `--redact-rules` flags add to each source's policy.
Redaction runs before memory pre-fill, so the content memory is queried with
redacted text. The step is configured for the whole block (`WholeBlock`), so the
translations in a source file are redacted under tokens of their own. One
visible token represents one value in every edition of a block
(`RedactOptions.Known`), because a PO entry shows the visible token alone.

`host/extractwithheld.go` then renders the file through the writer of the extract
and reads the result back: every text, attribute and note of an XLIFF file, every
string and comment of a PO file. Each goes through `redaction.Egress.Holds` under
the policy and the values the batch vault has for the document. The path of the
source and every name are read whole. The one exception is an id a reader or a
writer of kapi counts up to, such as `tu12` (`madeID`), when the source file does
not contain it. On a hit, each unit is rendered and searched alone. A unit that
contains a value first loses its content-memory translation, then its notes. If it
still contains the value, it is left out.
The file without any unit is searched too, because it contains the path of the
source: a hit there stops the extract of that file. The numbers of the texts left
out are kept in the batch manifest (`ExtractionFile.LeftOut`), so a reused
extract reports them again. An extract is reused only under the policy and the
rules it was written under ([Incremental
extraction](../multilingual/bilingual-interop.md#incremental-extraction)).

On `kapi merge`, the incoming source is always restored, so per-block staleness
compares original with original. The target is restored unless `--no-restore` is
set.

### Sending to a server {#ingest}

`KapiProject.RefuseRedactedPush` returns a `RedactedPushError` with the first
declaration that enables redaction. Each sender calls it before it opens a
connection:

- `source.Connector.Push` and the `transfer` package's pushes (`host/venue`);
- `pluginhost.SourceConnectorDispatch.Prepare` for the `push` operation, and
  `App.ResolveUpVenue`, so kapi stops before it starts a plugin;
- the plugin's own `push`, `server-up` and daemon routes;
- `App.PushProjectContext`, `App.StageVenueContextPush`,
  `App.SyncProjectContext` without `NoPush`, and `App.SyncProjectContextWith`
  when it pushes.

`project.CheckManifestRedaction` takes the content of a `kapi.yaml` and is for a
server that reads a repository. It parses the file, validates the redaction
declarations and calls `RefuseRedactedPush`. It returns the same
`RedactedPushError`, or a `RedactionUnreadError` when the file does not parse or a
declaration is not valid. It does not read the rules file.

The connector's scan still resolves each file's policy with
`host.RedactionFor` and applies it with `host.RedactAtIngest`. The originals go
into the project vault. `kapi status` and `kapi pull` use that scan.

### Flows {#flows}

A flow's tools are built in two places: `App.buildFlowTools`, for a built-in flow
over a named file, and `App.buildProjectFlowTools`, for a steps spec. Both use the
functions in `host/flow_redact.go`:

- `filePolicies` and `chainPolicies` return the policies of the chain. A chain
  for one file, or for one group of files, has at most one. A chain over a
  `.kpz` package has every policy the project declares.
- `redactStepConfig` gives a `redact` step those policies. The step detects with
  its own detectors and the policies' together. Its own rules stay under
  `rules_path` and `rules`, and the policies' rules files are added under
  `policy_rules`, a key only a host sets. Under a policy that detects entities,
  the default categories are added to the step's `entity_types`.
- `holdFlow` runs `FlowDefinition.CheckRedactionCoverage`, which rejects a flow
  that sends source to a remote destination without a `redact` step, or with one
  that has no rules (`ToolInfo.WithholdsNothing`). It then rejects a flow that
  sends source to a remote destination or a program before its first `redact`
  step (`checkRulesFirst`).
- `rulesFirst` puts a `redact` step ahead of a built-in flow whose own step comes
  after one that sends source out. A `redact` step ahead of the step that finds
  the entities applies rules alone (`findsEntitiesLater`).

A project flow is checked when any declaration enables redaction
(`KapiProject.DeclaresRedaction`), because it runs over every file. A built-in
flow over one input file is checked when a policy covers that file. A `redact`
step with neither rules nor entity detection fails when it is built
(`tools.ErrNoRedactRules`), and a rules file without rules fails when it is read
(`tools.EmptyRulesError`). For files under no policy, in a project that has one
for others, `newIdleRedactStep` builds a step that passes each block on.

A project flow's input set is split by the policy of each file
(`groupInputsByBinding`), and a chain is built for each part. `kapi run`,
`kapi up` and its plan reach the step through the same assembly. The MCP
`run_flow` tool and the desktop flow preview build their chains under the policy
of the single file they run over, in the project of the call
(`App.BuildFlowToolsIn`, `App.BuildProjectFlowTools`). A server processes several
calls at once, and a chain reads its project from the `App`, so each of these
calls, and each run of the MCP `up` tool, has an `App` of its own
(`App.passApp`, `App.callApp`). A
step that detects entities without an `entity-extract` step before it is
rejected. A step that sends source out after `unredact` with no `redact`
between them fails placement (`egress-after-restore`).

A server that runs stored flows checks the same thing before it reads a block:
`ToolInfo.WithholdsNothing`, resolved for the config of each `redact` step. A
project's rules file never reaches a server, so the built-in `secure-translate`
has no rules there and always stops with an error.

### Single-tool runs {#single-tool-runs}

`kapi exec <tool>`, and the MCP tools that run one registry tool over a
caller's text, place the steps themselves (`host/toolrun_redact.go`). When the
tool's contract, refined for its config, includes an API call, `redact` runs
before the tool and `unredact` runs after it. The policy is the one that covers
the file, resolved per file before any file is read.

- The step is configured for the whole block (`WholeBlock`). It redacts blocks
  marked not translatable, and each target locale's runs under separate tokens.
  Every plural form and select case is redacted the same way, each under its own
  prefix.
- If an edition's restored content equals what redact read, unredact restores
  it exactly as it was read, and sets a translation's status and origin again.
  If the tool did not change a translation, the two steps around the tool
  change nothing about it.
- A policy that detects entities is rejected, because a single-tool run has no
  entity annotations.
- A tool without a declared contract (no registry entry, or a schema without
  `toolMeta`) is rejected before it reads a block. This applies over a file that
  a policy covers, and over a `.kpz` package in a project that declares any
  policy.
- A `.kpz` package is one chain over every file in it, so such a run is rejected
  under a collection's or an item's policy.
- The chain that each run builds must pass `CheckRedactionCoverage` and
  `CheckPlacement`.

The contract of `segmentation` takes the side effects of the selected engine
from the engine's descriptor (`segment.EngineDescriptor.SideEffectsWith`). Of
the built-in engines, only `llm` calls a model. An engine whose descriptor has
no `SideEffects` counts as `remote-source-egress`, and an engine that keeps the
text in the process sets `segment.NoSideEffects`. For an engine of a plugin, the
host derives them from the `side_effects` of its manifest.

`external-command` passes each block to a program, so its contract declares the
`process-exec` side effect, and the policy treats it as a provider call. The
program receives each placeholder as its visible token (`redaction.VisibleText`).
The tool compares the tokens of its input with the tokens of the program's
output (`redaction.CompareTokens`). If the output drops, alters, repeats or adds
a token, the block stays unchanged and the tool records a failing
`external-command.redaction-placeholder` finding. `kapi exec` exits 3 on this
finding. A flow run reports it with its other findings. `kapi up` prints it
under the run's summary and exits 3.

### The deeper look {#the-deeper-look}

`host/contextdeeper.go` sends chunks of block text to a model. A chunk contains
blocks under one policy only and is redacted under that policy first. Each
chunk includes the policy and the values read back from the vault, so the rest
of its request is redacted as described below. The deeper look reads the
project vault and writes nothing to it.

### The operation log {#the-operation-log}

The recorder redacts the runs and the note it keeps for each document under
that document's policy. It stores each run sequence in the vault under its
edition and revision. For a project that declares a policy, the recorder leaves
the change set out of every record. If the recorder has a document only by key,
it looks the document up in the document index. If the file still cannot be
found, the document falls under every policy `kapi.yaml` declares. With one
policy, the document is redacted with it. With several policies, the record
keeps only revisions and hashes, and the workspace home does not store the
document. The reason is that successive redact passes number their tokens the
same way and would overwrite each other's originals.

A translation without a file is kept in the log itself (the workspace home). Its
record is redacted in the same way. The workspace home restores the originals
from the project vault when it reads the edition. On the machine that withheld
them, the edition reads in full. On other machines it reads with its
placeholders. Under a policy that detects entities, a record keeps only
revisions and hashes, and the workspace home keeps no edition.

### Commands outside a tool run {#commands-outside-a-tool-run}

- `kapi voice check --ai` runs its tool between redact and unredact
  (`host.VoiceCheckTools`), under the policy of the file it reads, or under
  `defaults.redaction` for inline text.
- `kapi terms expand` has no block, so it redacts each request under the rules
  of `defaults.redaction` (`host.TermsExpandRedaction`). A withheld term is sent
  as its token, and forms returned for a token are not written.
- The desktop review's AI actions (Fix with AI, Retranslate, Explain, the AI
  pre-review) run their tool through `host.RedactionChain` under the policy of
  the unit's file.

## Redacting a model request {#redacting-a-model-request}

### Request contents {#what-a-request-carries}

A string goes into a request when the policy's detector has read it, or when it is
a rule the project wrote. Rules read the whole request. Entity detection reads the
blocks, so the last column shows what happens under a policy that includes it.

| String | Source | Prompts | With entity detection |
| --- | --- | --- | --- |
| The block and its plural forms | the block | every prompt | Read |
| Its translation | the block | review, quality check, external-command | The flow is rejected (`refuseUnreadTranslations`) |
| The neighbouring blocks | the document | translate | Read. A text that no extractor read is left out |
| The translations of those blocks | the document, the run | translate | Left out |
| The neighbouring lines | the document | media-refine | Read |
| The block's key | the block's name | translate | Left out |
| The developer's note | the document (`model.DeveloperNotes`) | translate | Left out. Under rules, a note longer than the prompt shows is left out too |
| The previous source and approved translation | the content memory (`prompt.Context.Prior`) | translate | Left out |
| Rejected drafts, reviewers' notes, the findings of a check on a draft | the decision record (`BlockContext.Rejections`) | translate | Left out, except a wording the model returned in the same run |
| The reasons of a rejection | phrases kapi writes | translate | Sent |
| Each term and its replacement, the do-not-translate terms | the term rules (`profile.TermRuleMap`) | translate, review | A rule of the project, sent |
| Guidance, style, patterns, examples, the terms of a starter pack with their notes | the voice profile (`profile.RenderVoiceGuide`) | translate, review, voice-check | A rule of the project, sent |
| The instruction in `kapi.yaml` | the step or a tool preset | translate, segment | A rule of the project, sent |
| The instruction of one run | `--instruction` | translate | The flow is rejected (`refuseTypedInstruction`) |
| The instruction of a review action, with its findings | Kapi Desktop | translate | The action is rejected |
| The domain | a tool preset | term-extract, voice-infer | A rule of the project, sent |
| The known terms | the terms store | entity-extract | A rule of the project, sent |

No prompt contains the path or the title of the document.

A Markdown block's name is made of the headings above it, in their own words and
in lower case. Under a policy the block's structural address
(`model.Block.StructuralAddress`, `h#2/p`) is sent as its key. No draft is stored
under a policy (see [Token sharing](#token-sharing)), so the other key makes no
stored draft unusable.

### Neighbouring blocks {#neighbouring-blocks}

A translate request shows the blocks before and after the ones it translates.
`redaction.ReferenceText` redacts each of them, and its translation, under its
own entry, and the egress wrapper then redacts the whole request.
A withheld value is drawn as `[…]`. Its token could be the token of another value in
the request, and `unredact` would then restore the wrong one in the reply. A neighbour
that is held back itself is left out. When the whole request is held back, the block
is sent without its neighbours and its note (`AITranslateTool.translateBlock`).

### The egress wrapper {#the-egress-wrapper}

The redact step stores its policy (`redaction.Policy`: the rule detector and
the placeholder options) on every block it reads in-process, in the block's
secret annotation. A tool's view of a block puts a `redaction.Egress` over that
entry on the view's context (`tool.ContextBinder`). A tool that sends several
blocks in one request binds them together. The translate batch uses
`redaction.BindBlocks`. The voice-infer corpus and the media-refine neighbours
use `redaction.BindCorpus`.

Each exported AI tool constructor and prompt function in `core/ai/tools` wraps
its provider in `aiprovider.Redacting` (`providers/ai/egress.go`). The wrapper
reports the provider's limits, and does nothing for a context without an
Egress. Before the provider sends a request, the wrapper redacts each text part
and section of a chat and every field of a translate request. The prompt
recorder is inside the wrapper, so `--explain-prompts` shows the request as
sent.

The Egress matches the policy's rules. It also matches every original that the
request's blocks already withhold. A value that an entity step found is
therefore also redacted outside the block. `Policy.Entities` is set when an
entity step finds values for the policy. The translate tool then leaves out the
prior version (`priorFor`), the key (`keyUnder`) and all of a rejection but its
reasons (`rejectionsFor`), and their digest in the cache key follows. The model
is not shown a rejected wording, so it can return it. `repeatsRejected` puts the
withheld values back into the draft and compares its hash with the one the
rejection recorded. The translation is then requested once more, with that
wording shown.

### How a value is found {#how-a-value-is-found}

`core/redaction/readings.go` defines the ways a text can write a value. The
Egress uses them for each string of a request, and `redaction.DetectRuns` for
the runs of a block. A reading maps each stretch of its text back to the stretch
it was made from.

`readingsOf` makes the readings of a text:

- the text itself, and for the runs of a block the same text with a space at each
  inline code, since a code can be a line break or a no-break space;
- each of these with its JSON escapes decoded, then its character references, then
  the percent signs of an address. Each is decoded up to twice, for JSON in a
  string of a JSON payload and for `&amp;nbsp;`;
- each of the results without its tags, its Markdown emphasis marks and the
  hyphen of a word divided at the end of a line; with a space for each mark that
  joins the words of a key or an address; and with a space for each tag as well. A
  mark beside white space joins no words, so a sentence that ends inside a term is
  no match.

In each reading, `folded` gives what a detector compares. `forPatterns` leaves out
the characters that show nothing (Unicode's default-ignorable code points and
control characters) and composes letters (NFC). `forWords` applies NFKC as well,
reads each form of an apostrophe and of a hyphen as the plain one, and puts one
space for each run of white space. A run takes in the `>` that begins the next
line of a block quote, and the backslash or plus sign of a line break in Markdown
or AsciiDoc. A term and a withheld value are folded the same way (`wordingOf`) and
found by a string search, with letter case folded for `ignorecase`. A pattern is
matched against the text as it is, and against `forPatterns` where that differs.

A match maps back to the span of the string it was read from, and a span in a
JSON string gets an escaped token. The vault entry keeps the value as the string
writes it, and in `Whole` as the rule has it. `NormalizeMatches` joins matches
that overlap into one over both, with the category of the first. The tag of a
token is no formatting: the text on its two sides belongs to no one value.

`wholeword`, and a short value an entity step found, need a word end on each side
(`folded.standsApart`). In a script without capitals two letters can be a whole name
and a particle can follow directly, so a found value in one needs no word end. An end counts when the folded text has one or when the
text itself has. Folding can join what a reader sees apart: ™ becomes `TM`, and a
space without width is left out.

`Egress.Redact` looks up to three times. A value it meets for the first time is
known from then on, and a known value is looked for in longer words as well.

`redaction.LocateNear` finds the name an extractor reports: at the span the
extractor gives when that writes the name, else through every reading, where a
word of its own comes first and another case last. `entity-extract` anchors its
spans with it. It keeps one mark for each place and type, so a date and a person on
the same words are two marks. Marks of names the text does not write can share a
place, and are distinguished by the name as well. The redact step looks for each
name in the whole block (`RedactTool.lookFor`), and once more with a space at
each inline code (`ValuesAt`), since an extractor reads the text without its
codes. A name in no reading sets `SecretAnnotation.Hold`. The redact step then
withholds all of the block's text, and `Egress` returns a `HeldError` for each
request that contains it.

`entity-extract` reads `redaction.VisibleForms`, which adds the plural forms and
select cases the visible text does not show. It pairs the model's answers with
the blocks by id, under a number of its own where two blocks share one, and sends
a block without an answer once more. A block still without one, and a block the
recognizer failed on or read in part (`ner.Response.Unread`), gets the block
annotation `redaction.EntitiesUnread`. The redact step turns it into a hold and
removes it. `NotRead` gives the run its warning.

`core/redaction/redactiontest` lists the written forms, and the longer words that
are no such form. The redact step, a request, an XLIFF extract, a PO extract and a
package are each tested against all of them, with the way back.

### The last check {#the-last-check}

`Egress.Redact` searches its own result and returns a `*redaction.HeldError` when
a value remains. The wrapper also puts a finish step on the call's context
(`redaction.WithFinish`). The two functions every provider draws a translate
prompt through, `StandardTranslate` and `StructuredTranslate`, apply it to the
drawn messages before the provider's client receives them. A machine-translation
tool calls `Egress.Check` for the text it is about to hand to an engine.

`HeldError` contains places (`redaction.Place`: a document and the number of the
text in it), which the redact step records on each block. The translate tools
collect the errors (`LeftOut`). A batch is split until the text is alone in its
request, so the others of the batch are translated. `host/leftouttexts.go` prints
them for `kapi up`, `kapi run`, `kapi exec` and the desktop app. The other AI
tools return the error. A draft that fails the draft check is reported by its
place under a policy as well, since a unit key can repeat a heading.

### Token sharing {#token-sharing}

- A value that a block withholds is shown as the token the request already uses
  for it. When the prompt sends runs as tags (translate), that is the
  placeholder tag. Otherwise it is the visible token (`[REDACTED:Person]`). In a
  batch, the value is also stored in every other block's entry, so it is
  restored in whichever response the model copies it into.
- A value found only outside the block gets the next token in the block's
  sequence, under a visible token not used elsewhere in the request, and is
  stored in the block's entry. `unredact` restores it from there by visible
  token.
- A span inside a token that the request already shows is left unchanged.

Only the request that produced a translation fills the entry that its tokens
are restored from. The translate tool therefore does not serve a block from the
session's target cache with an entry, and does not store its translation there.
A later redact step keeps the values an earlier one left, and takes over the
entry's policy.

The entry grows in memory only. It grows by at most one value per distinct
original that the request contains outside the block. On `samples/northsea`, a
policy over the product and company names adds 250 values to the 23 that the
redact step recorded, across 136 blocks, with at most 2 in one block. The reason
is that the voice profile contains both names and every request includes it.

### Text-only prompts and machine translation {#text-only-prompts-and-machine-translation}

Some prompts contain only text: review, quality check, term-extract,
voice-check, voice-infer, entity-extract, axis inference, the media-refine
neighbours, and the deeper look. These prompts render each placeholder as its
visible token (`redaction.VisibleText`). entity-extract reports spans in the
text it sent, and `redaction.VisibleSource` maps each span back to the runs. Of a
span that touches a token it keeps the parts beside the token
(`redaction.BesideTokens`), except an ending: one to three small letters, or an
apostrophe and one or two. The LLM segmenter
masks each inline code, as every segmentation engine does, because its chunks
must align with the runs.

A machine-translation engine reads a redacted block as semantic HTML. Each
withheld value is a placeholder element
(`<span data-type="redaction:person" data-kid="prdx1"></span>`). The element
maps back through its mark, and unredact restores it by id. The engine never
receives the visible token as text, because it could translate the token.

### Not covered {#not-covered}

| Path | What is sent to the provider |
| --- | --- |
| Media payloads (media-refine's image crop, speech clip, video frame) | The media as recognised; the rules match text, and a crop or clip contains none |
| Machine-translation plugin engines (`translate` with an MT provider) | The redacted block, with each withheld value as a placeholder element, after the last check. The request goes through the plugin's provider, outside `aiprovider.Redacting`, so anything the plugin adds is outside the policy |

## CLI surface {#cli-surface}

- `kapi run secure-translate -i <file> --target-lang <l>`: the in-process flow
  `reader → redact → translate → unredact → writer`, with the rules of the
  file's policy.
- `kapi run redact-pii -i <file> --target-lang <l>`: `entity-extract` then `redact` for the
  common categories, with a `redact` step ahead of them when the policy has rules.
- `kapi exec redact`: the one step, with the rules of the file's policy and of
  `--rules-path`. With entity detection it rejects a document
  that brings no entity marks along (`entityMarks`), as the MCP tool `redact`
  does a text.
- `kapi extract --redact` (or `--redact-rules <path>`): a redacted bilingual
  file and its batch sidecar.
- `kapi merge`: restores originals from the batch sidecar after applying the
  returned target; `--no-restore` skips the target restore.

## Code map {#code-map}

This table lists where the parts of [Redaction and clearance](/contribute/architecture/context/redaction)
are in the code. The package is `core/redaction/`.

| Concept | Code |
| --- | --- |
| A redacted span | a `model.PlaceholderRun` whose `Type` is `redaction:<category>` |
| Finding a value in a text | `core/redaction/readings.go`, `redaction.DetectRuns` |
| Applying detected spans | `redaction.Redact` |
| A file's policy | `KapiProject.RedactionForPath` |
| The flow placement gate | `FlowDefinition.CheckRedactionCoverage` in `core/flow`, called by `App.holdFlow` in `host/flow_redact.go` |
| Redacting a model request | `redaction.Egress`, bound to the call's context, and the provider wrapper `aiprovider.Redacting` (`providers/ai/egress.go`) |
