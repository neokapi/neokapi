---
id: voice-profiles
sidebar_position: 7
title: "Voice profiles"
description: "Architecture decision: a voice profile is a portable YAML document of tone, style measures, pattern rules, shared constraints and guidance. Word rules are terms. One deterministic check and one model-backed check use the generic finding core. One resolution chain selects the profile. The kapi voice commands work offline."
keywords: [voice profile, voice check, tone, pattern rules, term rules, constraints, starter packs, compliance score, MCP, architecture decision, neokapi]
---

# Voice profiles

## Summary {#summary}

A voice profile describes how content should sound. Its type,
`VoiceProfile`, is a portable YAML document. It contains tone, style measures,
pattern rules, shared constraints, guidance, examples, and locale, channel and
persona overrides. Word rules ("write this, not that") are terms
([Terms](terms.md)). A profile contains no word rules.

Three registered tools work with a profile:

- `voice-vocab-check`, which is deterministic and runs offline;
- `voice-check`, which uses a model;
- `voice-infer`, which drafts a profile from existing writing.

Every finding records whether it fails a check. It is anchored to the runs it
concerns. Findings add up to a 0–100 compliance score. The score is reported
and does not gate anything.

`kapi voice` provides the subsystem as a command surface with text and JSON
output. It works offline with a starter pack, a standalone file, the project's
voice store, or the profile a `kapi.yaml` binds. An MCP surface provides the same
deterministic path for agents.

## Context {#context}

A voice profile is the unit of a guardrail on generated and translated text.
It is a reusable description that a draft is scored against and rewritten to
match. It must be:

- **Portable and reviewable**: a YAML document that a team commits and
  reviews. Like a `kapi.yaml`, it requires no backing store
  ([the project model](project-model.md)).
- **Offline by default**: the pattern and word-rule check needs no network.
  The model-backed check for the subjective dimensions is opt-in and needs
  credentials.
- **Composable**: evaluation runs as registered tools
  ([the tool system](../engine/tool-system.md)). It can be part of a flow, and
  it writes findings as block annotations that other tools and the interfaces
  read.
- **Available on every surface**: the CLI, an MCP client and the bundled agent
  skill ([Agent surfaces: MCP and skills](../surfaces/agent-surfaces.md)).

## Decision {#decision}

### The data model {#the-data-model}

One loader reads standalone files, the embedded starter packs and the voice
store. A profile contains:

- **Tone**: personality adjectives, formality, emotion, humour and free-text
  guidelines. Tone values are free text and not a fixed list. A register
  outside the usual set still loads, and validation reports it as advisory.
- **Style rules**: active voice, sentence length, point of view, contractions,
  comment limits, and prohibited and required regular-expression **patterns**.
  A pattern may have a rate ceiling (a maximum number of matches per so many
  words) and a scope (`prose`, `code` or `heading`). The style enums are a
  closed set, because code reads them.
- **Shared constraints**: `prohibited_pattern`, `guidance` and `keep_span`
  records with an id, version, source and optional scope and exceptions (see
  below).
- **Examples**: before-and-after rewrites with explanations.
- **Overrides**: locale, channel and persona adjustments, applied on top of
  the base profile in that order. A locale override replaces single values,
  and each of its pattern lists replaces the whole list of the profile
  ([Patterns of a language](#patterns-of-a-language)). A channel's or persona's
  tone and style replace the resolved ones. No override contains word rules or
  constraints.

A stored profile has versions and named tags. Its id is its name slug, both in
a checkout and on a server. A rename therefore gives the profile a new id. A
server keys profiles by workspace and slug, and the projects' logs fold into
those rows. A person's save on a server lists the fields it changes, so several
people can edit one profile
([Terms](terms.md#saved-by-field)). A delete states the revision it read, and
the server rejects it if the profile has changed since. Every write records one
context operation
([Context operations](context-operations.md)). The profile's fingerprint is a
digest of every field that affects what the profile governs. A producer stamps
a context fingerprint on its output. That fingerprint reads the profile
through `VoiceKey`, a frozen rendering of the fields in the translate prompt.
It does not use the prompt's wording of them (`RenderVoiceGuideCompact`). A
rewording of the prompt's voice section therefore makes no translation stale,
and a change to the profile's content does
([Freshness and the composite ref](freshness.md),
[Prompts and batching](../multilingual/prompts-and-batching.md#the-reuse-key-is-the-contract-not-the-wording)).

The field-level schema, the override rules and the validation rules are in the
[voice profile note](../../implementation/context/voice-profiles.md).

### Word rules {#word-rules-are-terms}

Every word rule is a `TermRule`. It contains the form to reject and its
declared inflected forms, the form to use, the markings `advisory`,
`competitor`, `do_not_translate` and `exact` (the list of forms is complete), a scope, case handling, an optional `part_of_speech`, and an optional
`concept_id` that links the rule to a concept in the terms store. The rules
are stored in the terms store ([Terms](terms.md)), so there is one word list.

A finding contains the words to write in place of the ones it found. For the
term itself, and for another spelling of it, they are the form to use. For a
declared form they are the declared form of the replacement with the same
ending, *guests* for *clients*. If the rule declares no such form, the finding
contains no replacement and no fix, and a person or an agent writes the
sentence. The form to use never takes the place of a form it does not match.

A voice file may contain word rules beside the voice, in a top-level `terms:`
list. The starter packs do this. The parser splits the two parts of a voice
file. The profile keeps the voice. The rules are kept beside it in memory and
are never stored with it. `kapi voice import` and `kapi store import` move a
file's rules into the project's terms store. A bound starter pack's terms
apply beside the project's own terms. Each finding from them includes the
pack's name.

Every governed step reads its terminology as `TermRule` values:
`term-check`, `translate`, `recycle` and `dnt-check` all read `term_rules:`.
`TermRuleMap` is the single projection of the list into a map. The prompt
renders that map, and the context fingerprint hashes it. The staleness gate
and the producers therefore use the same record of which rules governed a
target. A prompt receives only the rules whose terms occur in its text. Case
handling and matching rules to text are described in [Terms](terms.md).

### Voice constraints and length limits {#voice-constraints-and-point-constraints}

A profile's `constraints` are **content rules that belong to the voice**.

- A `prohibited_pattern` constraint fails a check wherever it matches. It uses
  the same path as the style patterns, and each finding records its id,
  version and source.
- A `guidance` record adds a factual requirement to the rendered guides. No
  deterministic check verifies its meaning, and the check's coverage report
  states this.
- A `keep_span` constraint selects spans by role or language
  ([the content model](../foundations/content-model.md#span-facts)). It fails
  a check of a translation that changes one of them. The AI translate tool
  replaces the words of each selected span with a sentinel, at the span's
  position, before the text goes to the model. It restores them afterwards.

A constraint may be scoped to exact locale, channel and persona coordinates.
It may have an exception with a reason and an asserted approver. Overrides
cannot add or remove constraints. Selecting a profile never merges the
constraints of two profiles.

The **shape** of text is governed separately. A surface profile
([Surface profiles](surface-profiles.md)) gives the typical length of each
slot kind in one rendering environment. The slot sets any hard limit
([Coordinates and governance](coordinates-and-governance.md#what-governance-binds)).
A surface profile is a context asset in the project's store beside the voice
profiles. It is written through the same operation log, and a channel refers
to it. It resolves through `ResolveGovernanceFor` together with the voice and
terms. A voice constraint applies to wording. A surface's guidance and a
slot's limit apply to the element. A voice profile never contains a length,
because one voice applies to buttons, headings and spoken prompts, and each
of these has a different amount of space.

Surface guidance uses the same strength rule as a tone rule. It only reports
until a person marks a slot `fails: true`, and `advisory: true` beside it
takes precedence.

### Patterns of a language {#patterns-of-a-language}

A pattern is written for the words of one language. A locale override can
therefore set the prohibited and the required patterns, the sentence length, the
contractions and the active voice for its language:

- A field that is not set keeps the profile's own value. A list that is set
  replaces the profile's list in that language and is never joined with it. An
  empty list turns the profile's list off there.
- An override applies to its exact locale. `de` does not cover `de-CH`.
- The source is held to the profile's own values, whatever the override of its
  language contains.
- A style that a channel or a persona sets replaces all of the resolved style,
  the part of a language included. Validation reports such a combination.
- Comment limits have no language.

The patterns of a language apply in two places. A check of a translation applies
the prohibited patterns set for the translation's locale, in `kapi check`, in the
voice gate, in Review and in the checks of a run. A check of any block
applies the prohibited patterns set for a language to the words marked as that
language ([Span facts](../foundations/content-model.md#span-facts)). The other
fields are guidance for the model. In both places, each finding includes the
language in its metadata, and each pattern is part of the check's canaries.

### Findings and scoring {#findings-and-scoring}

A voice finding uses the finding type of the framework's verification core.
It contains:

- a category (for voice, one of tone, style, vocabulary, clarity and
  compliance);
- whether it fails, and whether its rule is only suggested;
- a message, an optional suggestion and metadata;
- an anchor position into the block's runs. This is the same run-range model
  that overlays and redaction use
  ([the content model](../foundations/content-model.md)).

Tools attach findings to a block as a `voice` annotation that contains the
profile id and the score.

The rule that produced a finding determines whether it fails:

| Rule | Default | Marking that changes it |
| --- | --- | --- |
| Term rule | fails | `advisory: true` makes it report. So does a `part_of_speech` in English content, when [the grammar rule](../engine/grammar-rule.md) is on |
| Pattern, and its rate ceiling | reports | `fails: true` makes it fail; `advisory: true` still wins |
| Shared `prohibited_pattern` constraint | fails | none |
| Shared `keep_span` constraint | fails | none |
| Style measures, model-backed check | report | `style.comments.fails: true` for the comment limits |
| Suggested rule (recorded, not yet kept) | reports | never fails |

Scoring adds up findings per dimension with the verification core's
weights. A failing finding weighs more than a reported one, and a suggested
one has zero weight
([the weights](../../implementation/context/voice-profiles.md#scoring)).
Every checker uses the same finding and scoring core: terms,
do-not-translate, placeholders, register and voice. Voice is one checkset on
a generic core.

The same rules apply to an edit before it is written. The commit check of the
change service checks each changed source edition against the voice at its
point
([Agent surfaces: MCP and skills](../surfaces/agent-surfaces.md#governance-at-commit)).

### The tools {#the-tools}

- **`voice-vocab-check`**, deterministic: scans source text for the
  forbidden, competitor and retired terms of the terms store, the word rules
  a caller supplies, and the voice's prohibited patterns. It is
  annotate-class: it writes the annotation and never changes the content.
- **`voice-check`**, model-backed: sends a request to a provider
  ([Model and translation providers](../engine/model-providers.md)) to score
  the subjective dimensions against the rendered guide, with bounded
  per-block parallelism. It declares its credential requirement and its API
  side effect.
- **`voice-infer`**, model-backed: drafts a profile from a
  body of existing writing.

`kapi check` reports the two halves as separate analyzers. Every word rule,
wherever it is stored, is reported by the `terms` analyzer (rule
`terms.vocabulary`). The voice's patterns are reported as `voice.rules`. A
profile has two renderers: the full guide, and the compact form for the
translate prompt. Both include each pattern's rate and scope and the
profile's examples. The prompt therefore contains the same rule that the
check enforces.

### Pattern scope {#pattern-scope}

A prohibited pattern means "this text must not contain X". That applies to
each block, so the pattern is matched per block, beside the word rules. It is
matched in the text that a page shows: a line break, a tab and a character
reference such as `&mdash;` are characters of that text. A
required pattern means "this text must contain X", for example a call to
action or a trademark line. That applies to the whole document. Required
patterns are evaluated once over a file's content. kapi reports one finding
per unsatisfied rule against the file, with no block. A streaming tool reads
one block at a time and evaluates only the block-scope patterns. Every
surface reports one pattern-rule total, counted by one function.

### Resolution chain {#one-resolution-chain}

`ResolveProfileFromContext` is the only function that sets a profile's
precedence. It checks the tiers from most specific to least specific:

1. an explicit id from tool config or a call;
2. the collection: a profile the caller already loaded, or else the
   collection's own property;
3. the stream;
4. the project;
5. the root.

The lower tiers are property maps on stored rows. A project created by a
connector or an editor, with no `kapi.yaml`, is governed through them. A
project manifest-governed project fills the collection tier. The host resolves the voice
at the collection's point
([Coordinates and governance](coordinates-and-governance.md)) and passes it in
as the already-loaded profile. The two kinds of project fill different tiers.
The tiers rank the same way for both.

The locale, channel and persona overrides are applied once, at the end of the
chain. A producer of a translation passes the target locale, so the voice of a
translation always includes the override of its language. A `--channel` flag overrides the project manifest's channel for one call.

The most specific tier that binds an id is used. When the store has no
profile under that id, resolution stops with an `UnresolvedBindingError` that
contains the tier and the id. It never falls through to a broader tier, because
that tier's profile is not the one bound at the point. Each caller reports the
error where the voice is used. A check reports it as a failing finding with the
point and the id. The output of a draft written without the voice states this.
When a server has a collection binding that no longer resolves, the
next push sends the collection's context again, so the binding is restored.

A store that could not be read is a different case, and the error shows which of
the two it is. The voice may be there, so nothing is drafted or checked as if
there were none: the caller tries again, or reports that the person must.

### Project manifest or server {#the-recipe-authors-one-venue-applies}

Governance is written in `kapi.yaml`. At any moment exactly one source applies
it, `kapi.yaml` or the server. When the project runs on its own, `kapi.yaml` applies. When it runs
connected, a server's stored rows apply. A push sends every declared
collection, its point and the voice that governs it. The checkout and the server therefore
resolve the same voice for the same content. A profile's `termstore:` refers
to a store on the local machine, and a push does not send it. If a run binds
one and also binds a server, kapi prints a warning and continues.

### Binding and sources {#binding-and-sources}

A `kapi.yaml` binds a voice by name and never by file. `voice: <id>` or
`voice: {profile: <id>}` selects a profile in the project's store.
`voice: {pack: <name>}` selects a starter pack. A `kapi.yaml` that contains a file
path fails to load, and the error message gives the import command. A binding
to a missing profile is an error. The message suggests `kapi context sync`
and `kapi store import`, the two commands that load the context. If a layout
contains a profile and `kapi.yaml` binds none, `kapi store import` binds that
profile. It inserts text into `kapi.yaml` and leaves every other byte
unchanged.

Inside a project the voice store is a table of the project's store
([the context store and graph](context-store-and-graph.md)). Outside a
project it is a standalone `voice.db`. It contains profiles, corrections and rule
decisions, and no scores: a score is worked out from the present words, and a
server that shows an average keeps its own. Starter packs are embedded profile
YAML. They load through the same path as any other profile and are a way to
get started. They are not a special case.

### Surfaces {#surfaces}

`kapi voice` resolves a profile from `--profile` (the voice store),
`--profile-file` (a standalone YAML) or `--pack` (a starter pack). With none
of these, it uses the voice that governs the file's collection, or else
`defaults.voice`. Its subcommands scaffold, show, check, rewrite, validate,
list, import, edit and install profiles. `check` returns the quality-gate exit
code when a finding fails ([the kapi CLI](../surfaces/kapi-cli.md)).
`kapi check --voice` is the project-level style gate. The MCP server
registers `voice_check` and `voice_rewrite` for agents. The rendered guide is
part of the context that applies at a point. It is served through
`context_read` and the `context://` resources
([Context retrieval](retrieval.md)). The project's rules files contain the
voice brief, so an assistant writing in the project can read the voice
without opening `kapi.yaml`
([Context retrieval](retrieval.md#rules-files)).

The command table, the source rules and the editing flow are in the
[voice profile note](../../implementation/context/voice-profiles.md#the-command-tree).

### Fixing off-voice content {#fixing-off-voice-content}

kapi does not send content to a model for rewriting. The caller, an
assistant or a person, reads the context that applies at the point and
rewrites the text. The caller applies the result through `kapi apply`, which
writes through the byte-faithful round trip without a provider. Each edit
states the revision of the block it read. kapi rejects the edit if the block
has changed since.

`kapi voice rewrite` is a separate deterministic helper. It runs offline. In
the content, it replaces the forbidden and competitor terms that a voice file
lists with their replacements. It lists each match it did not change under `skipped`. It does not
change tone, style or phrasing.

To fix a recurring term at the source, add a `term` operation to the same
change set as the content fix. A change set has no `voice` operation. To
record a rule noticed during work, use `kapi context note --term`. The rule
reports and fails nothing until a person keeps it
([Context operations](context-operations.md)).

## Consequences {#consequences}

- A voice profile is a reviewable YAML document. It works with or without a
  store, in the CLI, MCP, flows and skills.
- The deterministic check gives an offline, reproducible result. The model
  check is a bounded opt-in for the subjective dimensions.
- There is one word list. A word rule declared in the store, a voice file or a
  `kapi.yaml` is enforced and fingerprinted the same way.
- Voice and shape constraints are separate. A voice describes how text
  sounds. A point has the limits of the element that the text fills.
- Findings are run-anchored annotations scored by one function, so every surface
  reports the same score.

## See also {#see-also}

- [Coordinates and governance](coordinates-and-governance.md): which
  voice and which constraints apply where.
- [Terms](terms.md): the store that contains every word rule.
- [Freshness](freshness.md): the fingerprint a profile contributes to.
- [Tool system](../engine/tool-system.md) and
  [Model providers](../engine/model-providers.md).

## Implementation notes {#implementation-notes}

- [Voice profiles](../../implementation/context/voice-profiles.md): the schema, the term-rule fields, constraint validation, scoring weights and the command tree.
