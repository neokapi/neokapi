---
id: context-centric-review
sidebar_position: 7
title: "The review model"
description: "A reviewer makes each decision at a point. Host builds one review model per block, from the retrieval primitives that every other surface uses, and every review client renders it: the desktop queue, the CLI, the MCP tools, and any host that records a decision with an identity."
keywords: [neokapi, architecture decision, review, context, coordinates, voice profile, terms, neighbourhood, prior version, provenance, review queue, MCP]
---

# The review model

## Summary {#summary}

A reviewer makes each decision **at a point**. The block under review is in a
document, at a coordinate, governed by a voice profile and a vocabulary. It
has blocks before and after it, and a version that was approved before it.

Review uses the two retrieval primitives that
[Context retrieval](../context/retrieval.md) defines: *what applies here* for
the block's path, and *what do we know about this* for its content. Host builds
one **review model** from their results, once per block, and every client
renders it. The desktop's detail pane and the MCP `review_block` tool receive
the same object. A client that draws only part of it selects that part in its
own projection, and every client receives the whole model.

Content is decided block by block, and read **in its container**: the
component, the document section or the page where a reader sees the block. The
container is laid out by role, with the block marked, and the reviewer can
decide its neighbours in place. A string on its own is the fallback, and never
the default. Suggestions about how a project writes are reviewed in a different
way: as discovery in a **digest** that reads like news and never blocks the
work (see below).

Every client shows an inline code by its name or its kind, and never in its
native form. A reviewer sees `serverURL`, *link* or *image*, and not
`{serverURL}`, `<a href=…>` or an identifier that an extractor generated.

The design must satisfy this invariant:

> **A reviewer sees at least what the model received.**

The reference is the tool configuration that the translate call received for
that block. `prompt.Context` (`core/ai/prompt/context_sections.go`) lists what
a translate prompt includes about a block besides the block itself: its key,
the developer's note, the blocks before it, the blocks after it, and the prior
approved version. Each
of these is a field of the review model. A reflection test in `host`
(`TestReviewContextAnswersPromptContext`) checks the model against the struct.
A field added to `prompt.Context` fails the test until the review model
includes it, in the same way that `check-run-projection.sh` checks every run
projection against `RUN_KINDS`.

## Context {#context}

The engine has a context graph, coordinate axes, per-point governance,
run-anchored findings and a version chain. A review client addresses a
`(file, key, locale)` triple. On its own, it can reach only the source, the
translation and the block's status. The point is resolved on every request to select the
checkers to run. The neighbourhood is read from disk to build the prompt. The
content-memory match is fetched to seed the draft. All of this exists when the
block is translated, and is gone by the time it is reviewed, unless something
stores it.

Different people use the review clients. The desktop queue serves the
repository owner who triages their own project. The CLI serves the same person
in a terminal or a CI log. The MCP tools serve an assistant acting for a
person, and record decisions as `agent/<client>`. An assistant that has only
the source and the translation approves without any basis. The same is true of a person, who
just fails more slowly.

## Decision {#decision}

### One model, built in host {#one-model-assembled-in-host}

The review model ties a decision to its context. Host builds it from results
that already exist, and serves it unchanged to every client.

| Layer | What it contains | Source |
| --- | --- | --- |
| Point | profile, channel, collection, coordinates, the voice that applies with its rendered guidance, the terms that apply, profile validity | `host.ContextAnswer`, resolved per file |
| Neighbourhood | the block's key, the developer's note, and the blocks before and after it in document order, each with its source and the text in the locale under review | the file's blocks as the reader returns them |
| History | the prior approved version (source and target, and whether the context it was approved under still applies); what is approved for the same words elsewhere, by the rule that [automatic reuse](../context/content-memory.md#automatic-reuse-exact-or-cosmetic-then-the-prior-version) follows, and the runs of its result when that result has a code or a plural, which a surface that uses the match saves | the project's record of the file, or on a server the version chain; `memory.ReuseOptions` |
| Judgement | check findings anchored to their run positions; the AI pre-review score, model and remarks when one has run | the checkers bound at the point, `core/state` |
| Provenance | origin of the current target; the current decision, with identity, time and note; whether that decision was recorded against source wording that has changed since | `core/state` |

The findings on a translation include each required term that is missing from it,
a do-not-translate term included, and each word to avoid in its language. Both
have the severity and message that `kapi check` reports. The checks use every
term rule of the point, also when the Point layer contains only a part of a long
list. A word to avoid in the original is a finding on the original only. A text
that has no translation yet gets no finding for a missing term. If the terms
cannot be read, each translation gets a failing finding with the reason.

The findings include a text that nobody translated: a translation that is the
same as its source, by the rule that `kapi check` applies. An approval of the
pair resolves the finding, and so does a term that the project keeps
unchanged. The review queue marks each translation by the same findings, so a
client that approves every translation without findings approves none that is
only the source text.

The Provenance layer is labelled Provenance. A card labelled Context that shows
only this row has the wrong label.

Provenance contains the **current** decision. `core/state` records each
decision as an entry in an append-only, content-addressed ledger. The key is
the block, the edition, and the pairing that the decision approved (the source
and translation revisions). A checkout's view points at the entry for the
pairing in its files. `Put` appends an entry. The model exposes the entry that
applies, and does not build a chain over the other entries
([Block state and the decision record](../context/block-state-and-decisions.md)).
Every write to the edition is in the block history, which the Review page lists
beside it ([Kapi Desktop](kapi-desktop.md)).

### One queue with a language per block {#one-queue-and-every-block-in-it-belongs-to-a-language}

The queue is a single list of the blocks that are waiting for a person. Each row
states its language (`language`), and a row in the project's source language
has `is_source` set. A list of every language includes the source language's
blocks among the translations. A language filter narrows the list. The result
includes the pending count per language, so a surface can list the languages
that have work instead of a lane switch.

A row's `status` is its rung on its own ladder. It is `translated` for a queued
translation, and the settled authoring rung for a source block. `held` marks a
source block whose fan-out the project's `translate_after` level is
blocking.

`host.App.ReviewQueue` derives the queue. It merges the target derivation and
the source derivation over one project read. The list is unified, but storage
is not. A source decision is recorded under the source locale variant, and a
target decision under the target's, as
[Block state and the decision record](../context/block-state-and-decisions.md)
defines them.

### Same decisions on every client {#the-decision-set-is-the-same-on-every-client}

A reviewer has two verdicts on a target. **Approve** establishes it. **Reject**
sets it back to `draft`, so the block goes back into the work queue. The rungs
are the target ladder that
[Block state and the decision record](../context/block-state-and-decisions.md)
defines, and the ship gates read them. There is one human rung and no second
rung above it. An agent reviews before the person and gives a score with its
reasons. The queue shows them, and they never count as a decision.

Every verdict applies to a language. A verdict ends the wait for a reviewer, so
an approval and a rejection both take the review permission for that language,
on every route in: the clients, the bulk decisions and a push. A translation
that waits for a new draft after a rejection is no review work. It goes back to
the queue with its new wording. A withdrawal puts a translation back in the
queue. It takes the translate permission, and the review permission when it
takes back a reviewer's decision on the wording the translation has now,
whether that is an approval or a rejection and whoever gave it. Promotion must also pass the workspace
separation-of-duties policy, which checks the writer of the wording under
review. The person who last wrote a translation by hand is its author and
cannot approve it, unless the policy is off or set to warn. The member who
directed an agent or a tool that wrote it is its director. With the policy
off, or when that member is the workspace's only reviewer, the director's
approval counts. In a team under warn or block, the director's approval is a
self-review. It records who checked which wording, moves no rung, and takes the
translation out of that member's queue. Another member with review permission
sees who self-reviewed it, and that member's approval counts. A self-review
never counts as the peer step, as for context items under
[system writes](../context/context-operations.md#system-writes). A translation
whose latest write has no recorded writer, such as one a connector fetch brought
in, has neither author nor director, and anyone with review permission decides
it.

The author comes from the block history, which records every writer: a person
through `kapi apply`, ksed, Kapi Desktop or the browser engine, an agent
through the MCP tools, a flow, a pull, a merge, and an edit made outside kapi.
kapi records an outside edit as observed on the next read, with no author. The
author of a translation is the writer of the change that left it in its current
state (`history.Store.Wrote`). So after a branch switch, the author is again the
author of the branch's content. On the server, the policy reads the server's own
block history. There, the server's editor and change route record the person who
sends each change, and an agent's change belongs to its person. Content written
on a checkout reaches the server through a push, which records the writer of
each translation. A translation that a person wrote by hand on the checkout
belongs to the pusher as its author. One that an agent wrote or a run produced
there belongs to the pusher as its director. This excludes translations that a
pull or a merge brought in, and observed ones. The server keeps that writer,
and whether they directed it, for the translation's revision, whether or not
it stores the translation (`edition_writers`). It records the writer in the
block history row that a push writes for a translation the server stores. It
treats an approval of that translation, in the same push or a later one, as an
approval by that writer. The first pusher of a revision stays its writer when
another checkout that pulled the record sends the same write. A write of
another revision by anyone else ends the claim. Any other revision a push
brings in, with no record of its writer, is the pusher's own work. A record
made before the server kept whether its writer directed it reads as work by
hand. A translation that a server flow produced is directed by the member who
started the run. One that a pull, a merge or an edit outside kapi brought in has
no recorded writer, and anyone with review permission decides it.

A push can copy a translation's wording from one file of the project to
another. The pusher who brings it there is its author at the new path. The
person who wrote the same wording by hand in the other file counts as its
author too (`translation_credits`). This applies when the other file records
the same unit, language and revision under another author, and no longer contains
that revision once a push is stored, whether that is the push that copies the
wording or a later one. The policy rejects an approval of that revision by any
of them, with the reason `RefusedMovedOwnWork`: "you wrote this wording
in another file of the project: someone else approves it here". A credit is
only ever added, and it applies to one revision: new wording has its own
author. Wording that reaches a file under another unit key, or that changes
outside a push, gives no credit.

### Same object on every client {#every-client-renders-the-same-object}

The model is one Go type, `core/review.Context`, which `host` exposes as
`ReviewContext`. `App.AssembleReviewContext` builds it and attaches it to the
block (`ReviewUnitInfo.Context`) when a client requests a block with its
context. The point includes the language it was resolved for, because a term
rule resolves per language. The queue itself stays a list of blocks. A file's
point is resolved once per queue, and its blocks share it.

The type is in the framework, below the licence line, because two hosts build
it. The platform's REST review context embeds the same struct whole. Beside it
are the rows that only the platform stores: the block's own address there, the
positioned term hits that its document surface marks, the block's notes, and
the block's voice score against its profile's bar. Where the checkout and the server store the
same fact, they use one spelling and one scale for it. The memory match is an
integer percent on both, a neighbour includes its rung on both, and the current
decision includes its rung on both. The conversions that both sides use are
functions in `core/review`: what is approved for the same words, the prior
version judged against the fingerprint of the context under which the current target was produced, and
the term rules with the ones relevant to the wording first. A test in the server
compares its assembler with the host's over one block.

The TypeScript that both frontends read is generated from the same structs
(`packages/contract-types/src/review.gen.ts`, by
`make generate-contract-types`, with a drift check in CI). So a field added to
the model is available to every client, or fails to compile in a client that
ignores it. The clients are:

| Client | How it renders the model |
| --- | --- |
| Kapi Desktop ([Kapi Desktop](kapi-desktop.md)) | the queue's detail pane: the five shared cards over the model, and the document view opening at the block with review state drawn as marks |
| `kapi status --review` ([the kapi CLI](kapi-cli.md)) | the queue as a table, `--lang` narrowing it to one or more languages, and as JSON with `--json`; `--earlier-original` lists the approved translations made for an earlier original instead, each beside both originals |
| MCP `review_block` ([Agent surfaces: MCP and skills](agent-surfaces.md)) | the whole model, with the reference and revision of the edition under review, as the read step before a pre-review sent through `apply_edits`; `review_queue` lists the queue with its per-language counts and each row's reference |
| A review surface over the REST editor | the queue as a list with the focused block beside it, drawn in its document with the findings anchored on the target and the verdicts above it, then the cards whose layers have content; a card deck opens a block's container (`GET …/blocks/:ref/:bid/container`) laid out by role, where the reviewer decides its waiting units in place |

Any host that records a review decision with an identity is a client of this
model by its shape. The layers are the contract, whatever renders them.

The rendering is shared too. There is one card per layer, which every review
shell passes its layers to, and one queue package whose rules run without a
DOM. The packages, and the split between the cards and each shell, are
described in
[the review model note](/contribute/implementation/surfaces/review-model#shared-rendering).

### Review order by reach {#review-follows-reach}

A project of any size has more blocks than a person can read. Review is
ordered by the reach of each decision, widest first. For blocks that a person
does not read, the checks determine the outcome under a policy that the person set:

1. **Coordinates**: the products, channels, brand and languages, and the voice
   that each point binds. Each decision applies to every block at the point.
2. **Context**: terms and voice rules. The source term comes first, followed by
   its translation in each target language, all given to the same reviewer and
   ranked by the number of blocks each one applies to.
3. **Exceptions**: content that fails a check against the context, grouped by
   the rule it breaks. One decision about the rule or the source clears the
   group.
4. **Interfaces**: complete components, sections and pages read in context
   (the container, see below), source first.
5. **Policy**: everything else. A block that passes every bar is established
   as a decision of the person who set the policy. It is recorded in the ledger
   and reopened by any later rejection.

The project's involvement setting controls how much a person reads at levels 4
and 5. `context` covers the coordinates, the context, the exceptions and a
sample of interfaces. `interfaces` adds every interface page. `every` covers
everything. It is set per project. Reviewing by kind of content ("the interface
first", "the docs last") uses the wrong axis. Both kinds share the same terms
and voice rules, and deciding those once, at the coordinates they cover, makes
both right.

### Review inside the container {#a-block-is-reviewed-inside-its-container}

A translation is a decision about a block, and a reader never sees a block on
its own. "Open" is a verb on a button and an adjective in a status line. A
sentence fragment has meaning only in its paragraph. The review model's
neighbourhood satisfies the invariant: it includes the blocks before and after
that the model received. A review surface goes further. It draws the block
inside its **container** and lets the reviewer decide the container's other
blocks there.

The container is selected from the data the reader recorded, by the first rule
that applies:

| Container | When | What it contains |
| --- | --- | --- |
| Component | the block has a `component` property (the React extractor records the component, file, line, element and JSX path of every string) | the component's strings, in render order |
| Section | the block's document has headings (a structure annotation, or a block type such as a markdown `heading` with its `level`) | the heading at or above the block, down to the next heading of the same or a higher level |
| Window | otherwise | the blocks on either side, in document order |

Each unit of a container has a **role** (heading with its level, paragraph,
list item, button, label, link, caption, cell, code). The role is read from the
structure annotation, the block type, or a React string's element and JSX path.
So a surface lays out the container as a reader sees it: a heading as a
heading, a button as a button. Each unit also includes the revisions that a
change set binds to. So the reviewer can decide a waiting unit in place,
through the same operations as the block they opened.

A surface shows the richest rendering of the container that it can reach. When
it cannot, it falls back one level:

1. **Live.** The component rendered in its own runtime with the translation in
   place: a Storybook story given the pending catalog, or the running
   application through the in-context runtime
   ([the i18n runtime for React](i18n-runtime.md)).
2. **Rendered document.** The format's preview (`format.PreviewBuilder`, with
   each block marked `<kat-block>`), opened at the block, as in the document
   view in [Kapi Desktop](kapi-desktop.md).
3. **Laid-out container.** The container's units drawn by role from the block
   data alone. This needs only the store, so every client can draw it,
   including a phone.
4. **Neighbourhood.** The model's before and after, which every client already
   has.

Not every review decision is about a block. A term rule, a concept, a voice
rule, a coordinate or a channel binding is a complete statement about how the
project writes. Each is reviewed as a card in the digest (see below). Block
translations are reviewed in their container. A card that shows one string is
the quick path for a block whose container adds nothing, such as a short label
already approved elsewhere. The card opens the container on request.

### Codes shown by name {#codes-are-shown-by-name-never-by-their-native-form}

An inline code has three strings, and two of them are for tools. `data` is the
native source slice kept for the round trip (`<span className="muted">`,
`{count}`). `equiv` is the code's identifier, which an extractor generates when
the source has none (the React extractor calls an element `=m0`). If printed,
they show markup to a reviewer. A review card once read
`Needs to reach <=m0><serverURL/></=m0>`.

So one rule controls how a code is shown, in both languages
(`packages/kapi-format/src/code-display.ts`, `core/model/codedisplay.go`):

- A code with a **human name** shows the name. A human name starts with a
  letter and contains only letters, digits, spaces, `_`, `.` and `-`. It can
  come from the code's display label, its identifier, or the name inside a
  native form such as `{{name}}`, `${name}` or `%(name)s`.
- A code without a human name shows the word for its **kind**, such as link,
  bold, image, value, footnote, equation or styled text.
- A paired code shows its content as marked text, with no tags.
- A **character reference** (`&mdash;`, `&amp;`) shows the character it
  represents, as text. A character a reader would not see is written as its code
  (`\u202e`). A reference that is in no table is shown as written, as a browser
  shows it. In an editor the character is in a chip, so that a save keeps the
  reference as the file wrote it.
- A **field** of a word processor, such as a figure number or a page number, is
  several codes in the file. A reading surface shows the result that the file
  contains, once and as text, and nothing for the codes around it. A field with no
  result yet shows the word *field*.
- A **bookmark** and the two ends of a commented range show nothing on a reading
  surface, because they are on no page. A line break ends the line, and one that
  ends the text shows nothing. An editor keeps a chip for each of these, with the
  word for its kind.

The text that a page shows for a code is computed from `data` each time it is
drawn (`pageTexts` in `packages/kapi-format/src/page-text.ts`, `PageTexts` in
`core/model/pagetext.go`) and is stored nowhere. A mark is measured in the text
without it, and a hash, a content memory key, a check and a prompt read the text
without it. The two implementations read the same test cases
(`core/model/testdata/page-text.json`).

`codeDisplays` returns a branded `CodeDisplay`, the only value that a chip
widget accepts, so a raw string cannot reach a chip. `RunsDisplayText` applies
the same rule to text that the server flattens for a list row. Vocabulary label
templates never insert native data, and a label that still looks like markup
falls back to the kind. Writers keep the native form (`RenderRunsWithData`),
because writing it is their job. `scripts/check-code-display.sh` fails when
interface code reads a code's `data`, `equiv` or `disp` outside an allowlist.
It runs in `make lint`, the pre-push check and CI.

### Positions from the engine {#a-surface-draws-the-positions-the-engine-recorded}

When a review surface marks something inside a string (a term, a finding), the
position comes from the engine as a run-anchored overlay (`model.Overlay`, the
stand-off layer of [the content model](../foundations/content-model.md)). The
surface draws what the anchor covers. It never searches the text for the thing
again. A second matcher in a client eventually disagrees with the check. It
marks a word that the gate never counted, or shows a translation as compliant
when the gate fails it.

For terms, the term check itself produces the overlays.
`coretools.TermCheckUses` returns its result rule by rule, with byte ranges in
the source and the target. `TermCheckViolations` reports from it, and
`TermCheckOverlays` draws it as `term` overlays on both editions, with the
verdict on each span. Each form of a plural or select is read separately
(`model.FormReadings`), and a span inside a form is anchored to that form. So a
surface that draws every form marks the term in each form, and can show which
forms miss it. A surface that shows "this translation uses the term" therefore
shows the gate's result. The anchor arithmetic that a client needs
(`runsPlainText`, `charSpanForAnchor`, `textRunPartsForAnchor`) is defined
once, in `@neokapi/kapi-format`, and mirrors `model.RunsText` and
`model.RangeAnchor`.

### Context for AI actions {#the-ai-actions-inherit-the-point}

An AI action started from a review client builds its tool through the same
configuration assembly that the flow runner uses, `App.ToolConfigForUnit` in
`host`, and never from a hand-written map. Eight fields pass context to the
translate tool (term rules, profile, memory, point, reuse, DNT, context,
context window). An equality test checks that the review path and the flow path
match on all eight. The AI pre-review judge scores with the same assembly. So it
scores the block against the voice and vocabulary that apply, and not against a
bare pair of strings.

### Source review {#source-review-is-review-in-the-source-language}

Judging the author's wording and judging a translation of it are the same act
on different content, at rungs of the two ladders that
[Block state and the decision record](../context/block-state-and-decisions.md)
defines. Both render the same review model. So a reviewer who approves source
wording sees the voice it is approved against, and a source decision is
recorded with the same identity as a target decision.

So the source language is a language in the queue, and not a separate mode. A
decision on either kind is a `decide` operation sent to the change service
([the change contract](../engine/the-change-contract.md)) with the revision
that the reviewer read. `kapi apply`, an agent's pre-review and Kapi Desktop's
Review page all send it. An approval of source wording is recorded as an
`establish`, bound to the wording the reviewer read.

### Source changes under undecided targets {#what-a-source-change-does-to-an-undecided-target}

A decision records the source it was made against. Coverage marks a decided
block stale once the source moves away from that basis. An undecided
translation gets the same anchor from the write that left it. Every document
that a run writes is recorded as the flow's `content.edit`, and a person's or an
agent's change set as theirs. For each translation written, the block history
stores the revision and the hash of the source it translates, and the revision
of the target it left
([the change contract](../engine/the-change-contract.md#flows)). The record is
in the project's context log, so any checkout that reads the project's context
reads it. It is not a decision, so loop output never counts as a person's
pending decision. A fresh clone has the translations in the repository, but
none of that record until it runs `kapi context sync`. While the translations
exist on disk and the history records nothing, `kapi up` and `kapi status`
report this in one line.

Coverage grades the basis of both classes the same way, by the revision of the
source. So a changed link counts as a source change, just as a changed word
does. When the source changes under an undecided target, the block is graded
stale. The plan counts a draft of a run, and the next pass drafts it again while
the old wording is still on disk. A translation that a person or an agent wrote
stays as it is and waits for a person. The review queue marks it
(`left_for_person`), and the plan counts it apart. Only a decision moves an
edition on its ladder. If a target has a different revision from the one the last
recorded write left, somebody edited the file outside kapi. The next read records
that change as observed, with no author and no basis, and with the hash of the
source beside it. The block is graded stale once it has another source than that
one. No host clears targets to force the loop to act. A server's own worker records the basis
of the drafts it writes. A push includes the basis that a run on a checkout
recorded (see below), so the server grades both the same way. The server
also grades by the revision of the source, taken under the project's source
language. So a changed link shows as stale there, as it does in coverage on a
checkout
([Block state and the decision record](../context/block-state-and-decisions.md#unit-state-is-unit-keyed-and-bound-to-the-pairing-it-blessed)).

The server's translation worker reads the same ledger beside each edition's
derivation. A target whose recorded basis is stale needs a draft. A target with
neither a decision nor a derivation is left alone. A decided block is drafted
once per source change. The worker marks the row with the source it drafted
against, beside the decision that the draft may not replace. The next pass
counts the block as awaiting review, and not as work
([Block state and the decision record](../context/block-state-and-decisions.md)).

### Decisions in a push {#a-push-carries-decisions-the-venue-settles-them}

A working copy stores its own decision record, and `kapi push` sends it with
the content it applies to. A decision refers by revision to the translation and
the source that it approved, as the project's record does. A block whose source
changed only in an inline code is sent as a changed block, so the server grades
the decision against the source on the checkout. The checkout records a basis
under the key that its reader filed the source under. For a file that declares
its own language, that key is that language. The server stores every revision
under the project's source language. So the push sends each basis as the
server's revision of the same source (`venue.Basis`).

Beside the decisions, the push sends how each translation in the documents it
reads was created (`venue.EditionWrite`). This is the write that the block
history records as having left the translation on the checkout. It includes the
revision, the source it was made from (sent the same way), the writer (person,
agent, tool, or external) and the surface. A pulled translation's write has no
source, because the server's own record has it. kapi sends each write until the
server has applied a push that included it, and again when it changes. The server
records the writes after the decisions, and reads each item's blocks,
translations and ledger rows once:

- The basis is stored on the translation's edition (`Edition.Derived`) and on
  the block history row that the push wrote for it, in the same way as the
  basis of one of the server's own drafts. So a translation produced by a run on
  the checkout is graded stale once its source moves.
- A write by hand, or one made outside kapi, clears the basis that the edition
  had.
- A tool's write from a recorded source marks a block that has a ledger row as
  drafted against that source.
- A write about a different translation from the one the server stores leaves
  the basis and the draft mark unchanged.
- A write by hand records its author.

The server is authoritative for what has been decided in it. So every rung
above translated, and every approval in a push, must pass the same gate as the
server's own review surfaces: the pusher's review permission for that language
in that project, and the workspace separation-of-duties policy with the pusher
as the decider. A rejection in a push must pass the first of the two. One function serves every caller, so the review endpoint, the
bulk routes and the ingest worker cannot drift apart.

A verdict made on the server records what governed it, as a verdict made in a
project does. It records the voice profile that the server's own ladder resolves
for the block's collection and locale, and the term rules in its workspace,
combined by the same function that every producer uses
([Block state and the decision record](../context/block-state-and-decisions.md)).
It writes to the ledger, to the content memory that the approval promotes to,
and to the project's record on the next pull. So a decision made in either
place is checked for staleness against one definition of the context that
applies.

When a verdict fails the gate, the server withholds the verdict and keeps the
content. The translation is stored at translated, and the verdict is kept as
its basis. The rejection is counted per language and reason, and reported back
on the push status. For a verdict that passes, the pusher is recorded as the
decider, whatever decider the payload stated. The project's own record then
moves the rejected verdicts to the same basis. This stops the next push from
sending them again.

A rejection that fails the gate leaves the text at draft, where the push put it.
The translation then waits for a reviewer, because nobody who may review it has
rejected it. If the server has a decision on that translation, the decision
stays in force and is sent back for the project to take.

Before the gate runs, a rejection is checked against the translation it refers
to. If the server has replaced that translation since, the rejection is dropped:
the block keeps its rung, its ledger record and its draft mark. The rejection
is counted as a demotion that the server did not apply, and the server's record
is sent back for the project to take. A rejection of the translation that the
server stores is applied. It clears the platform's mark that it has drafted the
block, so the next run drafts it again.

In the other direction, one rule applies. A push that lowers a target the server
stores at `established`, while keeping the translation and the source that the
decision approved, withdraws the decision. So does a record without a decision
that would replace the server's rejection of the same wording. The review
surfaces allow a withdrawal of an approval or a rejection only for a caller with
review permission for the language. The ingest worker applies the same check. If
the pusher lacks that permission, the server keeps its rung and ledger record, counts a demotion
that it did not apply, and sends back the record it kept. The project's own
record is restored to that record. The separation-of-duties policy is not
checked, because a withdrawal approves nothing. A pushed target that changes the
translation, or is sent with a moved source, is an edit and is stored at
`translated`, as an edit in the editor is.

### Context review in a digest {#context-is-reviewed-as-discovery-in-a-digest}

Agents and checks read a context suggestion (a term rule, a note about how the
project writes, a wording pair) from the moment it is recorded. An established
rule is what makes a check fail
([Context operations](../context/context-operations.md)). A suggestion that
nobody responds to keeps being reported. Reviewing context means reading the
suggestions and responding to the few that need a person. No work waits on it,
and there is no queue to clear.

`host.App.ContextDigest` (`host/contextdigest.go`) builds one project's digest
from the operation log, and every surface reads it. The surfaces are the
desktop's Rules section ([Kapi Desktop](kapi-desktop.md)) and
`kapi context review`. In a terminal, `kapi context review` walks the digest
one item at a time. Elsewhere it lists the digest, with `--json` for a program.
Its sections are in reading order:

- conflicts (`contested` records, each with the rules on its other side);
- rules established, and on what evidence;
- suggestions grouped by theme and then by collection;
- drift away from an established rule;
- the project in numbers.

Every item includes the id that the context verbs take, its rule as a sentence,
the quotation it was seen in, its standing as plain counts, and who noticed it.

The actions are the context operations a person already has. Each is an
operation in the log, recorded through `host.App.DecideContextReview`: keep,
keep with a changed form (`--use`), drop a suggestion or an established rule,
apply a rule more widely (`--widen-to`), and choose a side of a conflict
(`host.App.ChooseContextSide`, `kapi context review --choose`). Choosing a side
drops each rival, takes a rival established rule back out of the stores, and
keeps the chosen one, with one operation per step. A single decision has no
undo. To change your mind, make a new decision. To go back to an earlier state,
use `kapi context reset`
([Context operations](../context/context-operations.md#a-reset-goes-back-to-an-earlier-point)).

"Since you last looked" is per reader. It is a marker per project in the
machine account's config (`host.ContextDigestMarkerPath`), and is never in the
log. Only a person moves it. `kapi context review` moves it after printing,
unless `--peek` is given or the actor is an agent. The digest flags each item as
new or not, and keeps the items already seen, so a surface shows them under
"Earlier".

The digest is designed for the surfaces that read it later. The request
specifies a project by the path of its `kapi.yaml` or workspace key, and an optional instant to
read from. The response contains no rendering beyond the sentences and the text
form.

## Consequences {#consequences}

The context graph gets its first reader on a decision surface. The model is
retrieval over existing stores, plus one new fact per written target (its
basis), which is a state record. The context that applies at a point is still
read from the graph.

Each host keeps its own rendering. The model is in the framework
(`core/review`), which every client already depends on. So no module above the
licence line imports from below it, and `make audit-modules` checks this for Go
and for TypeScript.

A reviewer reads a translation where a reader sees it. The server determines the
container from data that readers already record, so a client needs no format
knowledge to draw it. Where a surface can reach them, the richer levels (a
rendered document, a live component) replace it.

The invariant is enforced. The reflection test checks the model against
`prompt.Context`. The equality test checks that the review AI path matches the
flow path. The MCP tool returns the whole model, so the client with the
smallest screen has the same facts as the client with the largest.

## Related {#related}

- [Coordinates and governance](../context/coordinates-and-governance.md): the point where a decision is made
- [Block state and the decision record](../context/block-state-and-decisions.md): what a decision records
- [Context retrieval](../context/retrieval.md): the two primitives that Review uses
- [The kapi CLI](kapi-cli.md): `kapi status --review` and `kapi apply`
- [Kapi Desktop](kapi-desktop.md): the queue, the document view and the digest
- [Passages](passages.md): the request that returns a block in its container, with the marks on it
- [Context operations](../context/context-operations.md): the operations the
  digest reads and the actions in it
- [Agent surfaces](agent-surfaces.md): the MCP review tools
- [The visual editor data model](visual-editor.md): the kit the document view is built on

## Implementation notes {#implementation-notes}

- [Review model: shared rendering](../../implementation/surfaces/review-model.md): the review cards and the queue package
