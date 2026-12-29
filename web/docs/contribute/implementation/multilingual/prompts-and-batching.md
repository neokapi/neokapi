---
sidebar_position: 5
title: "Prompts and batching: checks, feedback and the eval record"
description: "The checks a draft must pass before kapi keeps it, how reviewer feedback on rejected drafts is selected, quoted, fingerprinted and bounded, how the tokens of requests are counted before a run, and how the batch-eval history is recorded."
architecture: ../../architecture/multilingual/prompts-and-batching.md
keywords: [prompts, batching, draft validation, rejected drafts, review feedback, batch-eval, implementation note]
---

# Prompts and batching: checks, feedback and the eval record

Implements [Prompts and batching](../../architecture/multilingual/prompts-and-batching.md).

## Draft validation {#draft-validation}

Every reply, batched or single, must pass these checks before kapi writes it:

- each placeholder and inline code of the source appears exactly once, with
  none added or dropped;
- the reply has no more line breaks than the source;
- its length stays within three times the source's, plus a margin for short
  strings;
- in a language other than English, it contains none of the phrases a model
  uses when it reasons aloud ("Wait,", "let me", "I need to", "re-check"),
  unless the source contains them.

Text that a reader marks do-not-translate (`TextRun.NoTranslate`: the inside
of a code span, a task checkbox, a code span kept in a verbatim JSX segment)
is not checked: it is restored. A block that contains such text goes to the
model as tagged text on both routes, with each stretch that no inline code
encloses on its own wrapped in a code of its own (`model.BracketNoTranslate`).
After the checks pass, kapi writes the source's bytes in place of whatever the
reply contains inside each such code (`model.RestoreNonTranslatable`). A link
target is an attribute of its code and never reaches the reply. So no provider
can change a command, a file name or a link, whatever it writes.

## Review feedback {#review-feedback}

A segment that a reviewer rejected has a **`rejected_drafts`** field. It lists
the earlier drafts of that block that a reviewer rejected. Each entry has the
reasons (each reason code rendered as a phrase, `tool.RejectionReasonPhrase`)
and the reviewer's note. The host supplies them under one configuration key,
`review_feedback`, on every route. It derives them from the decision history
in the state ledger. The translate tool works the same way wherever they came
from. A prompt includes the latest `tool.MaxRejectionsSent` (3) rejections of
the block, and drops the oldest.

The ledger stores each rejected draft's hash and not its wording. A draft's
text is therefore sent only while the target file still contains it. An
earlier rejection is sent with its reasons and note alone. The rejections are
ordered by the time of each decision, because a clone records every imported
ledger entry at the same moment. When a new draft has the same hash as a
rejected one, the host requests one more draft and shows that wording as
rejected. A retry that returns rejected wording again is discarded. The unit
stays pending. The host counts the repeat in the state store
(`state.WorkStore.NoteRepeatedDraft`, per unit and source revision, never
exported), and the run reports the count in one line.

The rejections section comes after the steering sections (voice and terms).
Its heading states that the notes describe what was wrong with earlier drafts
and do not change the rules above. Each note is quoted (`strconv.Quote`, so a
quote inside it cannot close it) and cut at `prompt.MaxNoteRunes`. In a batch,
the rule about `rejected_drafts` is a separate section after the terms, and each
note in the payload is cut the same way. The term check after drafting remains
the gate, and no check step receives the feedback. Only the host can pass the
feedback to a step (`tool.TakeReviewFeedback` rejects any other value). A
step in `kapi.yaml` that sets `review_feedback` is rejected when `kapi.yaml` loads.

The feedback is part of the draft's stamp (`tool.FeedbackFingerprint`, over
each rejection's draft hash, reasons and note). The staleness gate includes the
unit's current feedback in the same way. A changed note therefore makes only
that unit stale. The note is free text that a reviewer typed. The request that
contains it is redacted under the block's policy, like every other string in
the request, and the exchange record shows it as sent. A machine translation
engine accepts no instructions, so it gets no feedback. The unit is still
drafted again and stamped the same way, and the run reports this once. After
`tool.MaxRejections` (3) rejections of drafts of one source, counting each
repeated draft, the loop stops drafting the unit and reports it as left for a
person.

## Grouping the blocks of a document {#grouping}

`AITranslateTool.processGroups` (`core/ai/tools/translate_groups.go`) reads the
parts of a document and adds each block to an open request, one for each
governance that applies in the document. When `batchFill` reports that the
request is full, the request starts, and the next one is filled while it runs.

- **Order.** Parts are passed on in the order of the document. A part waits until
  its block and every part before it are finished.
- **Limit.** At most `maxHeldParts` parts wait at a time. When a document has few
  blocks between many other parts, the open request starts before it is full.
- **Storing.** The translations of a reply are applied and stored first. The
  blocks that the reply has no usable translation for are drafted after that, each
  in a request of its own.
- **Failure.** The first error ends the reading and the open requests. Requests
  that run finish and are stored, and the finished parts are passed on.
- **Blocks beside a request.** With `context: neighbours`, a full request also waits
  until `context_window` blocks after its last block are read
  ([Blocks beside a request](#nearby)).

`batching: single`, a local provider, protected terms and a `keep_span` rule set
the batch size to one. `draftsAlone` returns the blocks that get a request of
their own beside the groups. A redacted block is one of them only when the batch
size is not set: with a `batch_size`, the request is redacted under the policies
of all its blocks ([Token sharing](../context/redaction.md#token-sharing)).

A caller can set the most blocks of a request with `AITranslateConfig.MaxBlocks`
instead of `MaxBlocksPerCall`. The output budget still applies, and a redacted
block is then in a request with others, as with a `batch_size`. The server's worker
sets it to 50 (`translationRequestBlocks`). The worker gives the tool 100 blocks at a
time (`translationProgressChunk`), which it stores and charges together, so a job sends
two requests at the same time. Larger requests cost less, because each one repeats
the instructions, the voice and the terms, and take longer, because the model
writes the translations of a request one after another.

## Requests with blocks of several files {#shared-requests}

`SharedRequests` (`core/ai/tools/shared_request.go`) puts blocks of several files in
one request ([Files that share a
call](../../architecture/multilingual/prompts-and-batching.md#files-that-share-a-call)).
Each file has a tool of its own. The caller calls `Join` before it prepares a file,
with its `SharedPlace`, and `Leave` at the end. Only files at the same place share a
request: the workspace, project, stream, language, provider configuration and model
are equal. In the server's worker, the files are those of the jobs that it runs at
the same time (`shareRequests`).

- **Which blocks.** `AITranslateTool.shares` offers a request that is at most half
  full. Requests with a redacted block, a measured limit or a plural are not offered,
  and neither are those of a job that sets `batch_size`.
- **Same instructions.** The key of an open request is the configuration fingerprint of
  the tool with the rendered voice, the instruction and the context setting. The
  terms of a request are those that its blocks use, from the same rules.
- **When it is sent.** The request is sent when it is full, when each file at the place
  has sent or offered its first blocks, or two seconds after the first offer
  (`sharedRequestWait`). A request with the blocks of one file only is not shared:
  the tool then sends its own.
- **Payload.** The segments get new ids and a `file` number. The task has a rule about
  the number only when a segment has one.
- **Tokens.** `splitUsage` divides the tokens of the reply among the files by the size of
  their blocks, their translations and the blocks beside them.
- **Failure.** After an error, a reply that is cut off or one that is not JSON, each file
  sends its own request. The tokens of the unused reply are still divided. A translation
  that is missing in the reply is requested on its own, as in any batch.
- **Stopping.** A file that is stopped leaves a request that has not begun. A request that
  runs ends only when all its files are stopped.

## Prompt caching {#prompt-caching}

`aiprovider.WithoutPromptCache` marks the context of a call whose request is not
sent again. `AITranslateTool` sets it for its requests. The OpenAI provider then
sends `prompt_cache_options` with the mode `explicit` and marks no part of the
request, so OpenAI neither stores the prompt nor reads it from the cache. Without
the option, OpenAI stores each prompt of 1,024 tokens or more and bills those
tokens at 1.25 times the price of plain input (GPT-5.6 and later).

The option goes only to OpenAI's own endpoint. When the endpoint rejects it for a
model, the provider sends the request again without it, and the process never
sends it for that model again. The requests of other tools have no mark.

## Blocks beside a request {#nearby}

`nearTexts` (`core/ai/tools/translate_nearby.go`) gives each block of a document a
number and keeps the blocks around the open requests. `keepFrom` drops the others,
so its size depends on the number of parts that wait and not on the document.

- **Which blocks.** `besideEach` takes up to `context_window` blocks (2 by default) on
  each side of each block of the request. It leaves out the blocks of the request
  and shows every other block once. When a request is split, each half shows blocks
  of the other half.
- **Which translations.** A block that the run leaves alone shows the translation it
  has. `storedTargets.outdated` compares it with the stored target, and leaves it
  out when the stored target belongs to another source. A block that an earlier
  request of the run translated shows that translation. With `batch_concurrency`
  above 1, a request that starts beside another one shows the source alone.
- **A part of a document.** A caller that gives the tool only the blocks to translate
  sets `AITranslateConfig.Document` to all blocks of the document, and marks the
  translations that a request may show. The tool then takes the blocks from there. It
  keeps them for its lifetime, runs one `Process` at a time, and shows the
  translations of each to the next.
- **Size.** The blocks can take a quarter of the model's context window
  (`nearbyShare`), or 2,048 tokens when the window is unknown. The nearest blocks are
  taken first.
- **Prompt.** A single prompt lists them in a context section (`prompt.Context`),
  with a mark at the place of the block. In a batch, they are the `before` and
  `after` fields of a segment, and the task has a rule about them only when a
  segment has one.
- **Reuse key.** `prompt.Context.Digest` leaves them out. `neighbours` and `key`
  have the same reuse key, and `none` has its own. A target that an earlier version
  stored under the key of `neighbours` is reused and gets the present key
  (`madeUnder`).

A withheld value in one of these blocks is drawn as `[…]`
([Neighbouring blocks](../context/redaction.md#neighbouring-blocks)).

## The developer's note {#developer-note}

`model.DeveloperNotes` returns the notes of a block that a request sends: those a
reader marked `From: developer` (`model.NoteFromDeveloper`), and the note on a JSX or
an XML element (`model.PropLocNote`). `model.Block.TranslatorNotes` returns every note,
and the writers of XLIFF and PO use it.

- **Prompt.** A single prompt has the note in a section of its own
  (`prompt.Context.Note`). In a batch it is the `note` field of the segment, and the
  task has a rule about it only when a segment has one. `prompt.MaxNoteRunes` limits
  its length.
- **Setting.** `context: none` leaves it out.
- **Reuse key.** `prompt.Context.Digest` leaves it out, so a stored draft stays valid
  when the note changes.
- **Redaction.** See [Request contents](../context/redaction.md#what-a-request-carries).

## Token count before a request {#token-count}

`AITranslateTool.CountRequests` returns a counter (`tools.RequestTokens`) for the
requests of the tool. You add the blocks of each document in their order: `Add`
for a block to translate, and `Pass` for a block that stays as it is and can be
shown beside a request. `Total` returns the tokens. No request is made.

- **Grouping.** `batchFill` groups the blocks into requests for the tool and for
  the counter. The argument `handout` is the number of blocks the caller gives the
  tool at a time, because a request never translates blocks of two handouts.
- **Instructions.** Their size comes from the rendered prompt, with the voice and
  the reply schema. A request for one block has the shorter instructions of the
  single prompt.
- **Blocks.** A block counts with its inline codes, its key and its note. Four characters
  count as one token (`tool.EstimateTokens`), and a translation counts 1.35 times
  its source (`translationPercent`).
- **Blocks beside a request.** They count as the tool shows them, with the size
  limit of the tool. The translation of such a block counts by the length of its
  source, so the caller loads no translations. `PassTokens` counts a block by its
  tokens alone, for a caller that does not keep the blocks.
- **Redaction.** `Redacted` is set when the flow has a redact step before the
  translation. Each block then counts as a request of its own.
- **Small files.** `Together` is how many files are translated at the same time, at
  the least. Below 2, and when it is not set, each file has requests of its own. The
  blocks that can [share a request](#shared-requests) are found by the tool's own
  rules (`sharesRequestOf`, `staysWithItsFile`), and only for a file with one
  request. A shared request counts with the files of at most half of `Together`, and
  is at most half full.

`kapi up --plan` builds the drafting step of the flow as a run builds it, for each
file and language with a block to draft (`draftTokens` in `host/drafttokens.go`),
and gives the counter the blocks of the file. The step is built without the content
memory, so a plan of a checkout without a project store creates none.
`TestUpPlan_StatesTheTokensOfTheRun` compares the plan with the requests of the run.
The server uses the counter for the estimate of a run and for the price of
translating again what an older prompt produced.

The server sets `Together` to the part of a worker's jobs that a language of a run
has while another workspace has jobs too (`filesTogether`): 8 files for one
language, 4 for two, and 2 for three or more. With three or more languages, small
files therefore count as if each had a request of its own.

The counter leaves out the terms a block uses, an earlier version of a block, a
draft made a second time, and reasoning tokens. The halves in the count of shared
requests are for long runs. There, files that started together end at different
times, so fewer blocks wait for each other. `TestRequestTokens_NotLowerThanARunOfAWorker`
simulates such runs and fails when the count is more than 5% below the bill.

`TestRequestTokens_MatchTheRequests` runs the tool on recorded translations and
requires the count to be within 25% of the tokens the requests bill. The recorded
token counts of the texts are those of the `o200k` tokenizer. Models with another
tokenizer count differently.

## The batch-eval record {#batch-eval-record}

The publishing target runs the real models and appends the results to a
committed history, `bench/results/batch-eval.json`. Three design choices
keep that record reliable:

- **Runs are stamped with the corpus digest**, which is part of the history key.
  When the corpus changes, the digest changes, and runs measured on the old
  corpus cannot be compared with new ones. A 600-block sweep therefore cannot overwrite
  a 30-block sweep from the same morning. The two are separate
  experiments.
- **A same-day re-run replaces its entry** and does not append a second point.
  Running the target twice therefore never looks like change over time.
- **Transient failures are retried before they are recorded.** If an overloaded
  API were recorded as "the model could not answer at this batch size", the
  history would show a false drop. That error is especially misleading, because it
  has the exact shape of the result the eval looks for. Throttling also affects
  *small* batches most. Recording it would draw a curve that seems to show
  batching rescuing a failing model.
