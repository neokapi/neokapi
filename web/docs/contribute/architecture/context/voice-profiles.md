---
id: voice-profiles
sidebar_position: 7
title: "Voice profiles"
description: "Architecture decision: a voice profile is a portable YAML document of tone, style measures, pattern rules, shared constraints and guidance; word rules are terms; one deterministic check and one model-backed check share the generic finding core; one resolution chain selects the profile; and the kapi voice commands work offline."
keywords: [voice profile, voice check, tone, pattern rules, term rules, constraints, starter packs, compliance score, MCP, architecture decision, neokapi]
---

# Voice profiles

## Summary {#summary}

A voice profile describes how content should sound. Its type, `VoiceProfile`,
is a portable YAML document holding
tone, style measures, pattern rules, shared constraints, guidance, examples, and
locale, channel and persona overrides. Word rules ("write this, not that") are
terms ([Terms](terms.md)); a profile holds none.

Three registered tools work with a profile: the deterministic, offline
`voice-vocab-check`, the model-backed `voice-check`, and `voice-infer`, which
drafts a profile from existing writing. Every finding states whether it fails a
check, is anchored to the runs it concerns, and rolls up into a 0–100 compliance
score that is reported and gates nothing.

`kapi voice` exposes the subsystem as a text-first and JSON-first surface that
works offline against a starter pack, a standalone file, the project's voice
store, or the profile a recipe binds. An MCP surface mirrors the deterministic
path for agents.

## Context {#context}

A voice profile is the unit of a guardrail on generated and translated text: a
reusable description against which a draft is scored and rewritten. It has to
be:

- **Portable and reviewable**: a YAML document a team commits and reviews, with
  no backing store required, like a recipe ([the project model](project-model.md)).
- **Offline by default**: the pattern and word-rule check needs no network. The
  model-backed check for the subjective dimensions is opt-in and needs
  credentials.
- **Composable**: evaluation runs as registered tools
  ([the tool system](../engine/tool-system.md)), so it composes into flows and writes
  findings as block annotations other tools and the interfaces read.
- **Reachable from every surface**: the CLI, an MCP client and the bundled agent
  skill ([Agent surfaces: MCP and skills](../surfaces/agent-surfaces.md)).

## Decision {#decision}

### The data model {#the-data-model}

One loader reads standalone files, the embedded starter packs and the voice
store. A profile holds:

- **Tone**: personality adjectives, formality, emotion, humour and free-text
  guidelines. Tone values are described rather than enumerated: a register
  outside the conventional set loads, and validation reports it as advisory.
- **Style rules**: active voice, sentence length, point of view, contractions,
  comment limits, and prohibited and required regular-expression **patterns**.
  A pattern may carry a rate ceiling (a maximum number of matches per so many
  words) and a scope (`prose`, `code` or `heading`). The style enums stay
  closed, because code reads them.
- **Shared constraints**: `prohibited_pattern`, `guidance` and `keep_span`
  records with an id, version, source and optional scope and exceptions (see
  below).
- **Examples**: before-and-after rewrites with explanations.
- **Overrides**: locale, channel and persona adjustments, resolved on top of the
  base profile in that order. A channel's or persona's tone and style replace
  the resolved ones; none of them carries word rules or constraints.

A stored profile carries versions and named tags. Its id is its name slug, in a
checkout and on a server alike, so a rename moves the
profile to a new id. A server keys profiles by workspace and slug, and its rows
are what the projects' logs fold to. On a server a profile also carries a
revision: a write or a delete names the revision it read and is refused when
the profile has moved since. Every write records one context operation
([Context operations](context-operations.md)). The profile's fingerprint digests
everything that decides what the profile governs. The context fingerprint a
producer stamps on its output reads the profile through `VoiceKey`, a frozen
rendering of the fields the translate prompt carries, rather than through the
prompt's wording of them (`RenderVoiceGuideCompact`). A rewording of the
prompt's voice section therefore makes no translation stale, and a change to
what the profile says does ([Freshness and the composite ref](freshness.md),
[Prompts and batching](../multilingual/prompts-and-batching.md#the-reuse-key-is-the-contract-not-the-wording)).

The field-level schema, the override rules and the validation rules are in the
[voice profile note](../../implementation/context/voice-profiles.md).

### Word rules are terms {#word-rules-are-terms}

Every word rule is a `TermRule`: the form to reject and its declared
inflected forms, the form to use, the markings `advisory`, `competitor` and
`do_not_translate`, a scope, case handling, and an optional `concept_id` tying
the rule to a concept in the terms store. The rules are in the terms store
([Terms](terms.md)), so there is one word list.

A voice file may carry word rules beside the voice under a top-level `terms:`
list, as the starter packs do. Parsing a voice file splits the two: the
profile keeps the voice, and the rules ride beside it in memory and are never
stored with it. `kapi voice import` and
`kapi store import` move a file's rules into the project's terms store. A bound
starter pack's terms apply beside the project's own, and each finding they raise
names the pack.

`TermRule` is the one shape every governed step takes its terminology in:
`term-check`, `translate`, `recycle` and `dnt-check` all read `term_rules:`.
`TermRuleMap` is the single projection of the list into the map a prompt
renders and the context fingerprint hashes, so the staleness gate and the
producers agree about what governed a target. A prompt receives only the rules
whose terms occur in the text it carries. Case
handling and the rule-to-text matching are [Terms](terms.md)'s subject.

### Voice constraints and point constraints {#voice-constraints-and-point-constraints}

A profile's `constraints` are **content rules carried by the voice**. A
`prohibited_pattern` constraint fails a check wherever it matches, through the
same path as the style patterns, and keeps its id,
version and source on each finding. A `guidance` record carries a factual
requirement into the rendered guides; no deterministic check verifies its
meaning, and the check's coverage report says so. A `keep_span` constraint
names spans by role or language ([the content model](../foundations/content-model.md#span-facts))
and fails a check of a translation that changes one of them. The AI translate
tool replaces the words of each picked span with a sentinel, at the span's
position, before the model sees them and restores them after. A constraint may be scoped to
exact locale, channel and persona coordinates, and may carry an exception with a
reason and an asserted approver. Overrides cannot add or remove constraints, and
selecting a profile never merges two profiles' constraints.

The **shape** of text is a separate kind of governance. A surface profile
([Surface profiles](surface-profiles.md)) gives the typical length of each slot kind
on one rendering environment, and the slot sets any hard limit
([Coordinates and governance](coordinates-and-governance.md#what-governance-binds)). A surface
profile is a context asset in the project's store beside the voice profiles,
written through the same operation log, and a channel names it. It resolves
through `ResolveGovernanceFor` with the voice and terms. A voice constraint is a statement about wording; a
surface's guidance and a slot's limit are about the element. A voice profile
never holds a length, because one voice applies across buttons, headings and
spoken prompts that each have their own room.

Surface guidance follows the strength rule of a tone rule: it reports until a
person marks a slot `fails: true`, and `advisory: true` beside it still wins.

### Findings and scoring {#findings-and-scoring}

A voice finding is the finding type of the framework's verification core. It
carries a category (for voice, one of tone, style, vocabulary, clarity and
compliance), whether it fails, whether its rule is only suggested, a message,
an optional suggestion, metadata, and an anchor position into the block's runs, the run-range model overlays and redaction use
([the content model](../foundations/content-model.md)). Tools attach findings to a block
as a `voice` annotation carrying the profile id and the score.

The rule that raised a finding decides whether it fails:

| Rule | Default | Marking that changes it |
| --- | --- | --- |
| Term rule | fails | `advisory: true` makes it report |
| Pattern, and its rate ceiling | reports | `fails: true` makes it fail; `advisory: true` still wins |
| Shared `prohibited_pattern` constraint | fails | none |
| Shared `keep_span` constraint | fails | none |
| Style measures, model-backed check | report | `style.comments.fails: true` for the comment limits |
| Suggested rule (recorded, not yet kept) | reports | never fails |

Scoring rolls findings up per dimension with the verification core's weights,
in which a failing finding outweighs a reported one and a suggested one weighs
nothing ([the weights](../../implementation/context/voice-profiles.md#scoring)).
The same finding and scoring core serves every checker
(terms, do-not-translate, placeholders, register, voice), so voice is one
checkset over a generic core.

An edit meets the same rules before it is written: the commit check of the
change service holds each changed source edition to the voice at its point
([Agent surfaces: MCP and skills](../surfaces/agent-surfaces.md#governance-at-commit)).

### The tools {#the-tools}

- **`voice-vocab-check`**, deterministic: scans source text for
  the forbidden, competitor and retired terms of the terms store, the word rules
  a caller holds, and the voice's prohibited patterns. It is annotate-class: it
  writes the annotation, never the content.
- **`voice-check`**, model-backed: asks a provider
  ([Model and translation providers](../engine/model-providers.md)) to score the subjective dimensions
  against the rendered guide, with bounded per-block parallelism. It declares
  its credential requirement and API side effect.
- **`voice-infer`**, model-backed: drafts a profile from a
  body of existing writing.

`kapi check` reports the two halves as separate analyzers. Every word rule,
wherever it is held, is the `terms` analyzer (rule `terms.vocabulary`); the
voice's patterns are `voice.rules`. Both renderers of a profile (the full guide
and the compact form the translate prompt receives) carry each pattern's rate
and scope and the profile's examples, so the prompt states the same rule the
check enforces.

### Pattern scope {#pattern-scope}

A prohibited pattern says "this text must not contain X", which holds per block,
so it is matched per block beside the word rules. A required
pattern says "this text must contain X" (a call to action, a trademark line),
which is a claim about the document. Required patterns are evaluated once over
a file's content and reports one finding per
unsatisfied rule against the file, with no block. A streaming tool reads one
block at a time and evaluates the block-scope half only. Every surface reports
one pattern-rule total, counted by one function.

### One resolution chain {#one-resolution-chain}

`ResolveProfileFromContext` is the only place a profile's precedence is
decided, most specific first: an explicit id from tool config or a call, then
the collection (a profile the caller already loaded, else the collection's own
property), then the stream, the project and the root. The lower tiers are
property maps on stored rows, which is how a project created by a connector or
an editor, with no recipe, is governed. A recipe-governed project fills the same
collection tier: the host resolves the voice at the collection's point
([Coordinates and governance](coordinates-and-governance.md)) and hands it over as the
already-loaded profile. The two kinds of project differ in which tiers they
populate, never in how the tiers rank.

The locale, channel and persona overrides are applied once, at the end of the
chain. A `--channel` flag overrides the channel the recipe
declares for one call. An id that resolves nowhere is a configuration error
rather than a silent miss.

### The recipe authors; one venue applies {#the-recipe-authors-one-venue-applies}

A recipe is the authoring surface for governance, and at any moment exactly one
venue applies it: the recipe when the project runs on its own, a server's stored
rows when it runs connected. What crosses a push is every declared collection,
its point and the voice governing it, so both venues resolve the same voice for
the same content. A profile's `termstore:` names a store on this machine and
does not cross; a run that binds one and also binds a venue prints a warning and
proceeds.

### Binding and sources {#binding-and-sources}

A recipe binds a voice by name and never by file: `voice: <id>` or
`voice: {profile: <id>}` names a profile the project's store holds, and
`voice: {pack: <name>}` a starter pack. A recipe that names a file fails to load
and names the import command. A binding to a missing profile is an error that
names `kapi context sync` and `kapi store import`, the two commands that bring
the context in. `kapi store import` binds the profile a layout carries when the
recipe binds none, as a text insertion that leaves every other byte of the
recipe as authored.

Inside a project the voice store is a table of the project's store
([the context store and graph](context-store-and-graph.md)); outside one, a standalone `voice.db`.
Starter packs are embedded profile YAML loaded through the
same path as any other profile, an on-ramp rather than a special case.

### Surfaces {#surfaces}

`kapi voice` resolves a profile from `--profile` (the voice store),
`--profile-file` (a standalone YAML) or `--pack` (a starter pack); with none, it
uses the voice governing the file's collection, else `defaults.voice`. Its
subcommands scaffold, show, check, rewrite, validate, list, import, edit and
install profiles. `check` returns the quality-gate exit code when a finding
fails ([the kapi CLI](../surfaces/kapi-cli.md)), and `kapi check --voice` is the
project-level style gate. The MCP server registers `voice_check` and
`voice_rewrite` for agents. The rendered guide is part of what applies at a
point, served through `context_read` and the `context://` resources
([Context retrieval](retrieval.md)), and the project's rules files carry the voice brief
so an assistant writing in the project reads the voice without opening the
recipe ([Context retrieval](retrieval.md#rules-files)).

The command table, the source rules and the editing flow are in the
[voice profile note](../../implementation/context/voice-profiles.md#the-command-tree).

### Fixing off-voice content {#fixing-off-voice-content}

kapi does not send content to a model to rewrite it. The caller (an assistant or
a person) reads what applies at the point, rewrites the text, and applies the
result through `kapi apply`, which writes through the byte-faithful round trip
with no provider involved. Each edit names the revision of the block it read and
is refused when the block has moved.

`kapi voice rewrite` is a deterministic helper beside that: it substitutes the
forbidden and competitor terms a voice file carries for their replacements,
offline, and reports under `skipped` each match it
left in place. It changes no tone, style or phrasing.

Fixing a recurring term at the source is a `term` operation in the same change
set as the content fix; a change set has no `voice` operation. A rule observed
while working is recorded with `kapi context note --term`, reports and fails
nothing until a person keeps it ([Context operations](context-operations.md)).

## Consequences {#consequences}

- A voice profile is a reviewable YAML document, usable with or without a store,
  across the CLI, MCP, flows and skills.
- The deterministic check gives an offline, reproducible signal; the model check
  is a bounded opt-in for the subjective dimensions.
- There is one word list. A word rule declared in the store, a voice file or a
  recipe is enforced and fingerprinted the same way.
- Voice and shape constraints stay apart: a voice describes how text sounds, and
  a point carries the limits of the element the text fills.
- Findings are run-anchored annotations scored by one function, so every surface
  reports the same score.

## See also {#see-also}

- [Coordinates and governance](coordinates-and-governance.md): which
  voice and which constraints apply where.
- [Terms](terms.md): the store that holds every word rule.
- [Freshness](freshness.md): the fingerprint a profile contributes to.
- [Tool system](../engine/tool-system.md) and
  [Model providers](../engine/model-providers.md).

## Implementation notes {#implementation-notes}

- [Voice profiles](../../implementation/context/voice-profiles.md): the schema, the term-rule fields, constraint validation, scoring weights and the command tree.
