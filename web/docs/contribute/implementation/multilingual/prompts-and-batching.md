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

Every reply, batched or single, is held to these checks before kapi writes it:

- each placeholder and inline code of the source is carried exactly once, with
  none added or dropped;
- the reply has no more line breaks than the source;
- its length stays within three times the source's, plus a margin for short
  strings;
- into a language other than English, it holds none of the phrases a model uses
  when it reasons aloud ("Wait,", "let me", "I need to", "re-check") unless the
  source holds them.

## Review feedback {#review-feedback}

A segment a reviewer rejected carries **`rejected_drafts`**: the earlier drafts
of that block a reviewer rejected, each with the reasons (each reason code
rendered as a phrase, `tool.RejectionReasonPhrase`) and the reviewer's note. The
host supplies them under one configuration key, `review_feedback`, on every
route, derived from the decision history the state ledger already keeps; the
translate tool does not depend on where they came from. A prompt carries the
latest `tool.MaxRejectionsSent` (3) rejections of the block, oldest dropped.
The ledger holds each rejected draft's hash, not its wording, so a draft's text
is sent while the target file still holds it, and an earlier rejection is sent
with its reasons and note alone. The rejections are ordered by the decisions'
own time, since a clone records every imported ledger entry at once. A new draft
whose hash equals a rejected one is asked for once more, with that wording now
shown as rejected. A retry that returns rejected wording again is not kept: the
unit stays owed, the host counts the repeat in the state store
(`state.WorkStore.NoteRepeatedDraft`, per unit and source revision, never
exported) and the run reports the count in one line.

The rejections section comes after the steering sections (voice and terms), and
its heading states that the notes describe what was wrong with earlier drafts and
do not change the rules above. Each note is quoted (`strconv.Quote`, so a quote
inside it cannot close it) and cut at `prompt.MaxNoteRunes`. In a batch the
rule about `rejected_drafts` is its own section after the terms, and each
note in the payload is cut the same way. The term check after drafting stays
the gate: no check step is handed the feedback. Only the host can pass the grant
to a step (`tool.TakeReviewFeedback` rejects any other value), and a
recipe step that sets `review_feedback` is rejected when the recipe loads.

The feedback is folded into the stamp the draft carries
(`tool.FeedbackFingerprint`, over each rejection's draft hash, reasons and
note), and the staleness gate folds in the unit's current feedback the same
way, so a changed note makes that unit stale and no other. The note is free
text a reviewer typed: the request carrying it is redacted under the block's
policy like every other string of the request, and the exchange record shows it
as sent. A machine translation engine takes no instructions, so it is sent no
feedback; the unit is still drafted again, stamped the same way, and the run
reports this once. After `tool.MaxRejections` (3) rejections of drafts of one source,
counting each repeated draft, the loop drafts the unit no more and reports it as
left for a person.

## The batch-eval record {#batch-eval-record}

The publishing target sweeps the real models and appends to a committed history
behind the **/batch-eval** dashboard. Three choices in that record are what make
it worth keeping:

- **Runs are stamped with the corpus digest**, which is part of the history key.
  Change the corpus and the digest moves, and runs measured on the old one stop
  being comparable, so a 600-block sweep cannot overwrite a 30-block sweep from
  the same morning. The dashboard shows this and does not draw one line through
  two experiments.
- **A same-day re-run corrects its entry** instead of appending a second point,
  so pressing enter twice cannot masquerade as change over time.
- **Transient failures are retried before being recorded.** An overloaded API
  published as "the model could not answer at this batch size" would be a
  fabricated cliff, and the most damaging kind, because it is the exact shape of
  the finding being looked for and would therefore be believed. A throttle in
  particular punishes *small* batches hardest, so scoring one would draw a curve
  that appeared to prove batching rescues a failing model.
