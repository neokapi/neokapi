---
id: prompts-and-batching
sidebar_position: 5
title: "Prompts and batching"
description: "A typed builder renders every prompt kapi sends from attributed sections. Batch size comes from how much a model can emit, with no fixed number to configure. The reply is JSON keyed by id, and a truncated reply is reported as a signal and never saved as a translation."
keywords: [neokapi, architecture decision, prompts, batching, output tokens, truncation, prompt injection, structured output]
---

import { PipelineDiagram } from "@neokapi/docs-shared";

# Prompts and batching

## Design questions {#the-three-questions}

kapi sends a user's content to a language model for them. This raises three
design questions. If each place in the code handles them separately, the same
defect appears in three places:

1. **What is in a prompt, and who owns each part of it?** If a prompt is written
   inline where it is called, the user, the docs and the tests have no access to it.
2. **How much content goes into one call?** With a form field for the batch
   size, the user must enter a number that nobody has the information to choose.
3. **What happens when the content is hostile, or only looks hostile?** If kapi
   sends a numbered block of text and maps the reply back by position, the
   content can imitate the numbering.

## The prompt builder {#prompts-are-rendered-by-a-typed-builder}

A typed builder in `core/ai/prompt` renders every prompt kapi sends from
**attributed sections**. Each section has a kind (task, constraint,
instruction, voice, terminology from the terms store, context, and the content
itself) and an origin that records what produced it. Every call also has a
**prompt id**, so kapi cannot use someone's content without a label.

The slot a block fills reaches the prompt as constraint sections: the
surface, the slot kind, the hard limits and the guidance. A note that a
context file states for the block is a section of its own, attributed to the
context file, and the prompt instructs the model to follow it ([Coordinates and
governance](../context/coordinates-and-governance.md#context-files)).

A note that the developer wrote in the document is reference material. The prompt
has it in a context section with the document as its origin. The model uses it to
choose the meaning and the wording, and the note is no rule that a draft must meet.
A comment of a translator or a reviewer in the document is not sent. The same notes
go into the file that `kapi extract` writes.

<PipelineDiagram
  stages={[
    { label: "typed builder", sub: "core/ai/prompt", role: "tool", note: "attributed sections + origin" },
    {
      label: "one rendering",
      parallelLabel: "three consumers, one source",
      lanes: [
        { label: "the call", sub: "provider-neutral turns" },
        { label: "--explain-prompts", sub: "attributed, per run" },
        { label: "/reference/prompts", sub: "generated + drift-gated" },
      ],
      role: "annotate",
    },
    { label: "config fingerprint", sub: "invalidates cached targets", role: "qa" },
  ]}
  channelLabel=""
  caption="The prompt the binary sends, the prompt the user sees, and the prompt the docs describe are the same object."
/>

This gives three benefits:

- **`--explain-prompts`** shows the exact prompt of a real run. Each section is
  attributed to what produced it. The bare flag prints to stderr. With a path,
  it writes the exchanges as JSON.
- **The [prompt reference](/reference/prompts) is generated** from the same
  builders the binary uses. A CI drift check fails the build when the committed
  reference does not match. The docs therefore cannot describe a prompt kapi
  does not send. A hand-written page could, and a reader would not see the
  errors. For example, it could claim that a prompt includes surrounding blocks
  or memory matches when it does not.
- **The prompt's contract is fingerprinted** into the translate config. kapi
  reuses a stored translation only while the prompt still requires the same
  thing of the model ([The reuse
  key](#the-reuse-key-is-the-contract-not-the-wording)).

It follows that **prompts never differ by provider**. Providers differ in
*mechanism* (one constrains output with a grammar, another with a
response-format parameter) and in *capability* (schema subsets, output
ceilings). The structured-chat interface and a declared limits record handle
these differences ([Model and translation providers](../engine/model-providers.md)).
kapi never rewords a prompt to handle them. A prompt for one provider would
bypass the drift check, the reference and the fingerprint together. One
provider could then send a different translate prompt from all the others, and
nothing would report it.

## The reuse key {#the-reuse-key-is-the-contract-not-the-wording}

kapi reuses a stored AI translation when its reuse key matches the key the run
computes. The key hashes the inputs that affect the translation. It leaves out
the wording of the prompt:

| Changes the key, so the translation is drafted again | Leaves the key unchanged, so the translation is reused |
| --- | --- |
| the source text (the block's own content key) | a rewording of the prompt's instructions |
| the locales and the project manifest's instruction | a rewording of the voice section |
| the voice profile's content (`profile.VoiceKey`) | a provider-neutral change to how turns are laid out |
| the term rules and the terms kept verbatim | |
| the provider and the model | |
| whether the prompt includes the block's key, and the reuse switches | the neighbouring blocks and their translations |
| the prompt contract (`prompt.TranslateContract`) | the developer's note in the document |
| the note of a context file | |

The **prompt contract** is the version of what the translate prompt requires of
the model: the task, the constraints, and the shape of the reply. A golden test
stores the rendered prompt. It fails on any change to it until the author
records the change either as wording (the contract stays the same) or as a
contract change (after raising the version). The contract therefore never
changes, or stays the same, by accident.

The voice section has its own pair of functions.
`profile.RenderVoiceGuideCompact` produces the prompt's wording of a voice
profile. `profile.VoiceKey` renders the same fields in a frozen form, fixed by
a golden test. The reuse key and the context fingerprint read
`profile.VoiceKey` ([Freshness](../context/freshness.md)). If you reword the voice
section, kapi still reuses every stored translation and marks none as stale. A
new profile field that reaches the prompt must also reach the key. A test
checks this one field at a time.

A term that a region takes from its language
([Regions of a language](../context/terms.md#regions)) is part of the key. A
stored translation whose key differs only by such terms is reused as it is, with
the context stamp it was made under, and gets the current key. The check reports
the term if the translation lacks it. A later change of the term changes the key,
and the text is then drafted again.

The part of a voice for the target language is part of the key as well. A stored
translation that was made without it is reused in the same way
([Freshness](../context/freshness.md#the-voice-of-a-language)).

When a translation was made under an older contract, a person decides what to
do. kapi never drafts it again automatically:

- **On this machine**, `kapi up` prompts at a terminal and otherwise keeps the
  translation. `--redraft=keep` reuses it and stamps it with the current
  contract. `--redraft=redraft` drafts it again. `kapi up --plan` reports the
  count and the cost of drafting them again.
- **On a server**, the project setting `redraft_on_contract_change` controls
  the outcome. `ask` (the default) waits for a person to choose Keep or
  Translate again. `never` keeps the translation. `always` drafts it again at
  the item's next job or recheck. On a server, `kapi up --redraft` makes
  the same choice for the project before its run and requires the
  manage-project permission. A connected `kapi up --local` reads the setting.

A release that only rewords the prompt therefore drafts nothing again. A
release that raises the contract drafts again only in projects that opted in.

## Batch size {#batch-size-is-derived-from-the-output-ceiling}

**Output tokens limit a batch more than the context window does.** For
translation, output follows input: translating N tokens produces about N
tokens. Current frontier models can read an order of magnitude more than they can
emit. The limit on how much kapi can translate in one call is therefore how
much the model can *write*. If you fill a large context with source text that
the model cannot translate in one reply, the reply is truncated.

**A fixed block count is the wrong unit.** The same hundred blocks can be a few
hundred tokens of interface strings or hundreds of thousands of tokens of
prose. kapi fills each call up to a token budget derived from the model's
declared output limit. A limit on the number of blocks acts as a backstop. The
backstop is a safety limit. For anything longer than an interface string, the
token budget takes effect first.

**A user cannot choose the right number.** The right count depends on the
model's ceiling, on the length of *their* segments, and on how quality changes
with N. Nobody has published that curve for segment translation. A form field
with a default number gives users no real control. It only gives them a way to
break their run. The user-facing choice is therefore `batching: auto | single`,
which a user can set. A hidden numeric override exists for a `kapi.yaml` that
must reproduce a past run, and for the eval sweep.

One case overrides the setting in the other direction. On-device models
translate much better one block at a time than in one long structured
generation. A small local model often ignores the "return JSON" instruction
and emits plain numbered text. kapi therefore sends one block per call to a
local provider, unless the user explicitly asked for something smaller.

Some blocks also get a call of their own under `auto`:

- a block with a plural or a select, because each form is translated on its own;
- a block that a redaction step has read, so its reply contains no token of
  another block;
- every block, while terms or spans are protected, because kapi masks and
  restores them in one reply.

**A call is sent as soon as it is full, and its translations are stored before
the next one starts.** This gives three guarantees:

- **A run that stops keeps the finished calls.** After an error, no new call
  starts. The calls that already run finish, and their translations are stored.
  The next run sends only the rest.
- **The progress of a long document is visible**, one call at a time.
- **The memory a run needs does not grow with the document.** A full call waits
  until the blocks that it shows after its last block are read. kapi keeps only
  the blocks around the calls that are open.

A stored translation is reused whether it was made in a call of its own or with
other blocks. A change of the batch size therefore drafts nothing again.

A surface that shows the size of a run before it starts counts the tokens of the
requests the tool would make. That count groups the blocks by the same rule,
includes the blocks beside each request, and takes the size of the instructions
from the prompt the tool renders. A change to the prompt or to the batch size
therefore changes the count with it.

### Files that share a call {#files-that-share-a-call}

A call contains the instructions and the voice once, so a call with the few
blocks of a small file is mostly instructions. A host that translates several
files at the same time can put the blocks of small files in one call. A server
does this for the files of a run. kapi translates the files of a project one
after another, so each of its calls has the blocks of one file.

- **Files share a call only under the same rules.** They are from the same
  project and stream, and have the same languages, model, voice, terms and
  instruction.
- **Each file keeps its own context.** The blocks beside a block are from its own
  file, and the prompt marks which segments belong to one file.
- **Each file gets its own result.** Its translations are checked, stored and
  reported as from a call of its own, and it is charged for its part of the
  tokens. The parts have the sum of the call.
- **A file never loses its translations because of another one.** When a shared call
  fails, or its reply is cut off, each file sends a call of its own.
- **Some blocks stay with their own file.** A model keeps a length limit most often
  in a call with few blocks, so a block with a limit is not in a shared call.
  Neither is a redacted block, because a call is checked under the policy of one
  file.
- **A file waits only a short time for the others.** A new draft that a person
  requests does not wait.

The count of a run's tokens is made before it is known which files are translated
at the same time. That depends on how busy the server is. The count is not to be
lower than the bill, so it puts fewer files in a call than a run usually does, and
a run of small files often bills less than the count.

## Truncated replies {#a-truncated-reply-is-carried-as-a-signal}

When a model stops at its output limit, it has produced only the *start* of a
reply. Under a JSON schema, the result is invalid JSON and fails visibly. In
free text, which the single-block path of a local provider uses, the result is
a shorter translation. It looks like any other translation. Saving it would
corrupt the document, and no check would catch it.

kapi therefore **reports truncation explicitly and never guesses it**. Every
provider reads its API's finish signal in every method it implements (blocking
and streaming, free text and structured). It reports the signal as a field on
the response. Where the reply has nothing to return, it reports a separate
error instead. The translate response has the same field, because the
translate path never reads the chat response.

There are two cases, and kapi handles them differently:

- **A batch** was kapi's choice, so kapi handles the result. It halves the
  batch and sends the request again, down to a single block.
- **A single block** already has a call of its own and a budget sized for it.
  No smaller request is possible, so the run stops and reports the reason. A
  failed run can be recovered. A half-translation that looks plausible and is
  saved as a draft cannot.

The budget follows the packer. A block goes into a batch of its own exactly
when its estimated output alone exceeds the call budget. The blocks that reach
the single-block path are therefore the ones already known to be large. That
path computes its own output limit the same way a batch does and does not fall
back to a provider's constructor default. The computation only ever *raises*
the limit. A reasoning model uses the same allowance for its thinking and its
reply, so reducing a short block's limit to what its words need would cause a
new kind of truncation.

The output budget also accounts for the **shape** of the reply as well as its
words. The JSON structure that the schema adds around each item costs tokens
per *item*, not per word. In a batch of many short interface strings, it is
most of the reply. A budget that counts only the translated words would set a
limit smaller than the reply it requested. It would truncate itself on the
catalogs kapi processes most often.

## Payload format {#the-payload-is-id-keyed-json}

kapi maps the reply back by **segment id**, not by position, and accepts only
the ids it sent. A missing segment is therefore a detectable gap that kapi
retries on its own. It cannot become an off-by-one error that shifts every
later translation without warning. In a reply that is not JSON, every segment is
missing, so kapi sends each of them on its own.

The payload is **JSON**. It does not use numbered lines or XML tags, for two
reasons. First, in a payload framed by delimiters, content that contains a
bracketed number or a closing tag could imitate a boundary. This needs no
attacker. A numbered list in the content is enough. Second, the text contains
inline markup as literal placeholder tags that the model must reproduce
exactly. XML-escaping the payload would change exactly the tags the
tag-fidelity constraint requires to stay intact. JSON escaping is lossless, and
content inside a JSON string cannot break out of it.

For the same reason, kapi writes the payload **without HTML escaping**. By
default, the standard encoder escapes angle brackets and ampersands. That
protects JSON embedded in a script tag and has no use in a prompt. With
escaping on, every placeholder tag would reach the model in escaped form. Some
models decode it, and some copy the escapes back. The second group would
corrupt the markup of every tagged segment they translate. The model must
reproduce a tag, so kapi shows it a tag.

Ids are local to the batch (`s1`, `s2`, …) instead of the block's content key.
Content keys are derived from content, so two blocks with the same source text
share one. In a batch, that is a collision and cannot serve as an identifier
([Identity](../foundations/identity.md)).

A single block also uses a schema. On a hosted provider (OpenAI, Azure OpenAI,
Anthropic, Gemini), its reply is one object with one `translation` field, and
the whole reply must be that object. A free-text reply leaves room for the
model's remarks, a second attempt or a line of reasoning next to the
translation, and every caller saves what comes back. Local and command-line
providers keep the free-text reply, for the reason given under batch size.

## Draft validation {#a-draft-is-validated-before-it-is-kept}

A schema fixes where the translation goes, but what goes in the field still
comes from the model. Before kapi writes any reply, batched or single, it runs the
checks that a stored translation would fail anyway: placeholders and inline
codes present exactly once, no added line breaks, a limited length, and no
trace of the model reasoning aloud. A translation that the block can't take
fails too. The exact checks and their limits are in
[the prompts and batching note](/contribute/implementation/multilingual/prompts-and-batching#draft-validation).

If a segment in a batch fails, kapi drafts it on its own. If a single reply
fails, kapi requests it once more and includes the rejected reply and the
reason as a rejected draft. If the second attempt also fails, the unit gets no
new draft and kapi reports the reason. The run continues, and the unit stays
pending. A redraft follows the same path.

## Context sent with a block {#what-the-model-is-told-besides-the-block}

A translation prompt can contain two very different kinds of material. Mixing
them up produces a worse translation at a higher cost:

- **Segments the model must emit.** Each one is a task that competes for
  attention and distracts from every other. Adding more lowers quality. At
  large sizes, the failure is dropped or renumbered segments, which is worse
  than clumsy wording.
- **Reference material the model must not translate.** This costs little and
  helps a lot. It resolves ambiguity without adding work.

Context is therefore a separate configuration setting, `none | key |
neighbours`, with `neighbours` as the default:

- **`key`** sends the block's key or path. It is the cheapest way to resolve
  ambiguity, and it is already in the document. A bare "Save" could be a verb or
  a noun, with equal odds.
- **`neighbours`** adds the blocks before and after it, each with the
  translation it has already. The model then translates a block in its place and
  keeps the wording that is there. This matters most when one block of a finished
  document changes, because its call contains nothing else to translate.

These rules apply to the neighbouring blocks:

- **They are around the call.** A call shows the blocks before its first block and
  after its last one, and those in a gap between two of its blocks. It shows no
  block twice.
- **They never cause a new translation.** They are not part of the reuse key. An edit to one
  block drafts that block alone, and a translation made without its neighbours stays
  in use.
- **A translation is shown only with its present source.** A translation of an
  earlier source, or one that a reviewer or a check rejected, is left out. The
  block itself is shown.
- **kapi shows no block that it would not send to be translated.** That covers a
  block with `translate: false`, one that waits for its source, and one that
  redaction holds back. Each block is redacted under its own policy
  first ([Redaction](../context/redaction.md#everything-a-request-carries)).
- **They have a limited size.** The nearest blocks come first, and a block that does
  not fit is left out whole.
- **They never prevent a translation.** If redaction holds a call back because of
  a neighbour, kapi sends the call without the neighbours.

A segment can also include a **`prior`**: the block's earlier text and the
translation it had at that time, as stored in the project's record or the
server's version chain ([Content
memory](../context/content-memory.md#version-chains-and-governed-reuse)).
It is reference material of the second kind. The prompt states that the prior
is history and not a segment to emit, and that its wording must not be reused
where the source has changed. kapi includes it only when the memory's
governance gate confirms that the earlier translation was approved under rules
that still apply. It is added to the fingerprint like every other section.

A segment that a reviewer rejected includes **`rejected_drafts`**: the latest
earlier drafts of that block that a reviewer rejected, each with its reasons
and the reviewer's note. The host supplies them from the decision history under
one configuration key, `review_feedback`, which only the host can enable. The
section states that the notes describe what was wrong with earlier drafts and
do not change the voice and terms above it. kapi discards a new draft that
repeats rejected wording. The feedback is added to the draft's fingerprint, so
a changed note makes that unit stale and no other. After a limited number of
rejections of one source, the loop leaves the unit for a person. The limits,
the ordering, the quoting and the fingerprint are described in
[the prompts and batching note](/contribute/implementation/multilingual/prompts-and-batching#review-feedback).

## Prompt injection {#prompt-injection-is-contained-structurally}

The person running kapi often did not write the text kapi translates. The
prompt states the boundary between data and instructions as an attributed
constraint. You can see it in `--explain-prompts` and in the reference. It is
only an **extra layer of defence**. No rule in a prompt reliably stops a model
from following an instruction embedded in its input, and this design does not
depend on one.

These measures limit the damage:

- **No capability.** The call has no tools, no filesystem and no network. An
  injected instruction cannot act. At worst it produces a wrong translation. The
  damage is limited to content and cannot extend to actions
  ([Execution trust](../engine/execution-trust.md)).
- **Constrained decoding.** The provider's own mechanism constrains the reply to a
  JSON schema. The reply can fill the shape but cannot break out of it.
- **Id validation.** kapi detects an injected omission and does not accept it
  silently.
- **A frame the content cannot imitate.** See the payload section above.

The remaining risk is an injected instruction that corrupts the *text* of a
translation. The checks and review passes are there to catch it.

## Consequences {#consequences}

- To add a prompt, you add it to the catalog. A guard test fails otherwise, so
  a prompt cannot ship without documentation.
- To add a provider, you declare its limits. kapi treats a provider without
  declared limits as unknown and packs its batches conservatively. The result
  is smaller batches and no truncated replies.
- Rewording a prompt keeps every reuse key and fails the reference drift check
  until the docs are regenerated. Changing what a prompt requires raises its
  contract. A person or a project setting then determines what happens to the
  translations made under the older contract.
- The block limit comes from a measurement of translation itself. It is
  measured again as models change, because a limit checked only once goes out
  of date.

## Measuring the ceiling {#measuring-the-ceiling}

`make batch-eval` runs a sweep of blocks per call over a fixed corpus and
scores each N. It scores **structural integrity**: does every segment come
back, under the id it was sent with, with its placeholders and inline tags
intact? It does not score wording, for two reasons. The research literature
attributes this kind of failure to batching. In this pipeline it is also a
correctness failure and not a matter of style. A translation missing its
placeholder cannot be written back into the source file at all.

Scoring structure needs no reference translations. You can therefore measure
the curve on any corpus, in any language pair, for the cost of the calls.

**The corpus is part of the experiment.** A corpus smaller than the batch size
gives no information about batching. With thirty blocks, N=32 is the whole
document in one call and not a batch of thirty-two, and the sweep would report
the *corpus's* limit as the models' limit. The corpus therefore scales up. It
keeps the mix of difficult cases about the same, and every generated block is
distinct. Duplicate source text would let a model translate one segment and
copy it into the next, which would cause the exact failure the eval is meant to
detect. The corpus includes, on purpose, the cases batching is known to break:
long prose, placeholders and inline markup, and the same source text under two
different keys. Positional batch mapping corrupts the last case without any
warning. The hand-written core of the corpus keeps a stable digest, so
published runs stay comparable.

A run against the demo stub tests the wiring and measures nothing about any
model. Such runs are marked as simulated, so that nobody quotes a stub's
perfect curve.

### The measurement record {#the-measurement-is-kept}

The publishing target runs the sweep on the real models and appends the results
to a committed history, `bench/results/batch-eval.json`. The history is
keyed by the corpus digest, so runs on different corpora stay separate
experiments. The way the history is stored is described in
[the prompts and batching note](/contribute/implementation/multilingual/prompts-and-batching#batch-eval-record).

### Sweep results {#what-the-sweep-found}

**There is no sudden drop in quality at large batch sizes.** Structural
integrity stays above 99% at every batch size tested. This includes six hundred
segments translated in a single call, with nothing dropped, merged,
renumbered or stripped of a placeholder. The decline with N that the
batch-prompting literature reports does not apply to translation. The reason
is simple: translating segment 300 does not depend on correct reasoning about
segment 299. The items are independent. The literature measured its
small-batch figures on classification and reasoning tasks, where items are not
independent.

**Errors do not increase with N.** These are stochastic models, and a sweep of
this size drops a segment somewhere. Measured as errors per 1,000 blocks, the
trend goes the other way: the small batches are worse. The errors there are
also the serious kind: broken placeholders at the smallest sizes, and none at
any larger size. More calls give more chances to break a placeholder and less
context to recognise one. A low block limit is meant to prevent the opposite
effect.

**Whether batching saves money depends on the provider and its pricing.**
Every call has a fixed overhead: the system prompt plus the JSON schema for the
reply. This is paid once per call, however many blocks the call includes.
Where the overhead is large, batching spreads it out, and the cost per thousand
words drops steeply with N. Where the overhead is small, there is little to
spread. The batched reply must also include an id and a JSON envelope for each
segment, so output tokens grow, and output costs several times as much as
input. The two effects cancel out, and the cost stays flat. On *every*
provider, batching increases throughput.

**A stored prompt pays off only when a later request begins the same way.** Some
providers store the beginning of each long request by themselves, charge more for
the tokens they store, and charge less when they read them again. The requests
for the blocks of a document have the instructions and the voice in common. Their
terms and blocks are different, so nearly nothing is read again. kapi therefore
turns the storing off for translation requests where a provider has a switch for
it. A provider that rejects the switch gets the same request without it.

:::note[Not built yet]
kapi never requests that a provider cache only the fixed part of a prompt.
Caching charges the overhead of each call at a fraction of the input rate. It
would also reduce the cost advantage of batching. Providers store a beginning
only above a minimum length, which the instructions with a short voice do not
reach ([#5325](https://github.com/neokapi/neokapi/issues/5325)).
:::

**The output limit constrains a batch in practice, and it raises cost instead
of breaking output.** A blocking call can emit at most our own non-streaming
limit. This is not a model limit. It exists because a synchronous HTTP
connection cannot stay open for minutes. A batch whose reply would exceed it
comes back truncated. Under a JSON schema, a fragment is invalid JSON, so kapi
halves the batch and does the work again. Nothing is corrupted, which is why
the problem is hard to see: the integrity line stays at 100% while the cost
doubles. An oversized batch is wasteful but not dangerous, and the waste is
easy to miss.

Read the record as **cost per thousand source words against N**. Integrity is
near 100% at every point, so a chart of integrity against N is a flat line and
hides the small real variation. Cost is the value that changes. It falls on the
left as the per-call overhead is spread out, has a broad shallow minimum, and
rises sharply on the right where the output limit forces a split and the same
words are paid for twice. Read integrity as **errors per thousand blocks**. A
model can get worse behind a stable alias without any notice, and a regression
shows on that scale.

The record exists because model aliases are not stable: the same alias points
to different weights over time. Run the sweep again when the models change.

### Limits of the measurement {#limits-of-the-measurement}

- **Routes billed by subscription have no cost figure.** They are not billed
  per token, and their reported token counts do not describe an API call. Their
  cost takes a sweep against the metered API.
- **A higher output limit shows no benefit.** Streaming would allow one, but the
  measured gains from batching level off before the present limit.
- **There is one target language.** German was chosen to test the output budget
  with relatively long translations. Other languages may have different length
  and tokenization costs. The harness accepts a target flag for more
  measurements.

## Related {#related}

- [Identity](../foundations/identity.md): why a content key cannot serve as a batch-local id
- [Execution trust](../engine/execution-trust.md): the capability boundary that limits the damage an injection can do
- [Model and translation providers](../engine/model-providers.md): the structured-chat interface, declared limits, and finish signals
- [Multimodal content](multimodal-content.md): the refinement prompts for each modality, built the same way
- [Voice profiles](../context/voice-profiles.md): the voice section of a prompt
- [Terms](../context/terms.md): the terminology section of a prompt
- [Content memory](../context/content-memory.md): the version chain that supplies a `prior` reference
- [Prompt reference](/reference/prompts): the generated catalog of every prompt kapi sends, checked for drift

## Implementation notes {#implementation-notes}

- [Prompts and batching: checks, feedback and the eval record](../../implementation/multilingual/prompts-and-batching.md): draft checks, reviewer feedback limits and the batch-eval history
