---
sidebar_position: 5
title: "Prompts and batching: checks, feedback and the eval record"
description: "The checks a draft must pass before kapi keeps it, how reviewer feedback on rejected drafts is selected, quoted, fingerprinted and bounded, and how the batch-eval history is recorded."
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
is not checked: it is restored. A block that holds such text goes to the model
as tagged text on both routes, with each stretch that no inline code encloses
on its own wrapped in a code of its own (`model.BracketNoTranslate`). After
the checks pass, kapi writes the source's bytes in place of whatever the reply
holds inside each such code (`model.RestoreNonTranslatable`). A link target
is an attribute of its code and never reaches the reply. So no provider can
change a command, a file name or a link, whatever it writes.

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
Its heading says that the notes describe what was wrong with earlier drafts and
do not change the rules above. Each note is quoted (`strconv.Quote`, so a quote
inside it cannot close it) and cut at `prompt.MaxNoteRunes`. In a batch, the
rule about `rejected_drafts` is a separate section after the terms, and each
note in the payload is cut the same way. The term check after drafting remains
the gate, and no check step receives the feedback. Only the host can pass the
feedback to a step (`tool.TakeReviewFeedback` rejects any other value). A
recipe step that sets `review_feedback` is rejected when the recipe loads.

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

## The batch-eval record {#batch-eval-record}

The publishing target runs the real models and appends the results to a
committed history behind the **/batch-eval** dashboard. Three design choices
keep that record reliable:

- **Runs are stamped with the corpus digest**, which is part of the history key.
  When the corpus changes, the digest changes, and runs measured on the old
  corpus cannot be compared with new ones. A 600-block sweep therefore cannot overwrite
  a 30-block sweep from the same morning. The dashboard shows the two as
  separate experiments, with separate lines.
- **A same-day re-run replaces its entry** and does not append a second point.
  Running the target twice therefore never looks like change over time.
- **Transient failures are retried before they are recorded.** If an overloaded
  API were recorded as "the model could not answer at this batch size", the
  chart would show a false drop. That error is especially misleading, because it
  has the exact shape of the result the eval looks for. Throttling also affects
  *small* batches most. Recording it would draw a curve that seems to show
  batching rescuing a failing model.
