---
sidebar_position: 9
title: "Voice profiles"
description: The voice profile schema, the term-rule fields and case handling, shared-constraint validation and storage, profile sources, the kapi voice command tree, editing, binding and the MCP tools.
architecture: ../../architecture/context/voice-profiles.md
keywords: [voice profile, term rule, constraints, kapi voice, starter packs, implementation note, neokapi]
---

# Voice profiles

Implements [Voice profiles](../../architecture/context/voice-profiles.md).

The schema and the command surface of the voice profile subsystem.

## The schema {#the-schema}

`VoiceProfile` (`core/profile`) is loaded from YAML by `profile.LoadProfileYAML`.

- **`ToneProfile`**: personality adjectives, formality, emotion, humour, and
  free-text guidelines. A tone value outside the conventional set loads, and
  validation reports it as an advisory note.
- **`StyleRules`**: active voice, sentence length, point of view, contractions,
  comment limits (`style.comments`), and prohibited and required patterns. A
  `Pattern` carries an optional `fails` flag and `advisory` flag, an optional
  `rate` (`max` matches per `per_words` words, which turns a prohibition into a
  ceiling: under the ceiling nothing is reported, over it every match is), and
  an optional `scope` (`prose`, `code` or `heading`; empty means everywhere).
- **`VoiceExample`s**: before/after rewrites with explanations.
- **`LocaleOverride`, `ChannelOverride` and persona maps**: a locale adjusts
  formality, humour, point of view, cultural notes and examples; a channel's or
  persona's tone and style replace the resolved ones.
- **`Constraints`**: see [Shared constraints](#shared-constraints).
- Versioning fields: a version snapshot per update, and named tag references.

## Term rule fields {#term-rule-fields}

A `profile.TermRule` holds the form to reject (`term` and its `forms`), the form
to use (`replacement`), a note, `advisory`, `competitor` for a rival's name,
`case_sensitive` (unset by default), `scope` (the values a pattern takes),
`do_not_translate` (which gives a bare term with no replacement its meaning),
and `concept_id`. A rule with a `replacement` and no `term` names a preferred
form and rejects nothing. `forms` are declared rather than derived:
`kapi terms expand` fills them in by asking a model once in the term's own
language.

A rule with an empty replacement is skipped by the translation tools unless it
is marked do-not-translate, because "say this instead" needs a this; the check
reads the same bare term as "avoid this".

**Case.** `TermRule.MatchesCase` decides whether a rule matches in its own
casing. A rule whose preferred form is capitalised, as a product name is,
matches case sensitively, so "write Quickcast, not QuickCast" flags `QuickCast`
and leaves the slug `quickcast` alone. A rule whose rejected form differs from
the preferred one only in case (`term: Ripgrep, replacement: ripgrep`) is case
sensitive too. Every other rule matches regardless of case, and
`case_sensitive: true|false` overrides the default either way. `term-check`
compares a source term with a replacement in another language, so it reads only
the explicit field.

**Legacy vocabulary.** A file that lists its words under `vocabulary:` is read
the same way as `terms:`: a forbidden term becomes a rule, a competitor term a
rule marked `competitor`, and a preferred term a preferred form, or an advisory
rule when it names a different replacement. A finding a bound pack's terms
raise names the pack (`pack technical-docs`) in its `from` metadata.

## Shared constraints {#shared-constraints}

Each constraint carries an ID, version, source reference and statement, and a
`kind` of `prohibited_pattern` (an RE2 expression that cannot match empty text),
`guidance` (no expression) or `keep_span` (a `span` selector naming one role or
one language, where `other` is any language but the source's). A `keep_span`
constraint's locale scope is the translation's language:
`profile.SpanRuleFindings` reads the profile through `AtLocale` for each target
the check reads. The AI translate tool resolves the same rules for its target
language and replaces the words of each picked span in the block's source
runs with a `[[KEEP_n]]` sentinel, by position (`maskKeptSpans`), so the same
words elsewhere in the block are still translated. The reply's sentinels are
restored to the source's words. A span inside a plural or select, or one
whose words cross an inline code, is not masked. A profile with a
`keep_span` rule translates one block per call, as a run with
do-not-translate terms does.
Optional scope matches exact locale, channel and
persona coordinates; locale spelling is normalized without expanding a language
to regional variants. An exception carries a nonempty scope, a reason,
`approved_by` and `approval_ref`. These fields record the author's asserted
provenance; they do not authenticate an approval. Context retrieval exposes
applicable, out-of-scope and excepted records, including matching exceptions.

Decoding rejects unknown keys. Validation rejects duplicate IDs, invalid kinds,
missing provenance, invalid patterns and incomplete exceptions; malformed locale
scopes are configuration errors. The deterministic path reports invalid
in-memory constraints as configuration findings. Structural validation implies
no detector for two guidance statements that disagree.

The SQLite and PostgreSQL stores keep constraints in their own JSON column and
include them in archived versions. An update that omits constraints keeps the
stored value, and an explicit empty array removes it. The desktop profile-file
writer follows the same rule. A visual editor may preserve constraint records
without offering controls for them.

## Profile sources {#profile-sources}

`kapi voice` resolves a profile from one of three mutually exclusive sources:

- `--profile <name>`: a profile in the voice store. Inside a project that store
  is the `voice_profiles` table of the project's store, so the same recipe
  resolves the same profile from any directory in the tree; an explicit
  `--name`, `--local` or `--file` selects a standalone store file instead, and
  outside a project the standalone `voice.db` is the default.
- `--profile-file <path>`: a standalone profile YAML.
- `--pack <name>`: a built-in starter pack.

With no source flag, resolution uses the voice governing the collection that
claims the file, else the recipe's `defaults.voice`, so `kapi voice check
DRAFT.md` works flag-free inside a project. `--locale` and `--channel` apply
overrides on top; an explicit `--channel` wins over the recipe's.

## The command tree {#the-command-tree}

| Command | Purpose |
| --- | --- |
| `new` | Scaffold a commented, schema-valid profile YAML, optionally seeded from a pack. |
| `show` | Render a profile, a profile file or a pack as a markdown voice guide. Inside a project, `kapi context <path>` prints the voice that applies at a file. |
| `check` | Score text against the profile: its patterns and the word rules its file carries; `--ai` adds the model check. Exits with the quality-gate code when a finding fails. |
| `rewrite` | Substitute the forbidden and competitor terms the profile's file carries for their replacements, deterministically. A rule that matches without a replacement is reported under `skipped`. |
| `validate` | Check a profile document against the schema; blocking problems fail, advisory notes print after the verdict. |
| `profiles` | List profiles: the voice store plus the built-in packs. |
| `import` | Import a profile YAML into the voice store, and the word rules it carries into the project's terms store. |
| `edit` | Open a stored profile as YAML in an editor, validate what is saved, and record it as one change. |
| `pack` | Install a built-in starter pack into the voice store. |

`check` reads its subject from `--input-text`, a positional file or stdin. Each
finding prints as `[fails/<category>]` or `[reports/<category>]`, and the JSON
output carries `passed`, `failing` and `score`. `kapi check --voice` is the
project-level style gate, with `--voice-min` setting the similarity cutoff.

`rewrite` uses the same matcher as the word-rule check. A rule that names no
replacement, and a match on a declared inflected form, stay in the text and are
reported under `skipped` with the term, its list, whether it fails, the
spellings matched and the reason. The exit code stays 0. A profile read from the
voice store carries no word rules, so the project's terms are applied by
`kapi check` and fixed through `kapi apply`.

## Editing {#editing}

`kapi voice edit` writes the stored profile to a temporary file through the
snapshot serializer, opens `$VISUAL` or `$EDITOR`, validates what comes back as
`kapi voice validate` does, and imports it as one recorded change. The edited
document replaces the full profile, including deleted sections. An editor error
or an unchanged document leaves the stored profile intact.

The store is the profile's source of truth. A layout's `voice.yaml` is an input
to it, and an edit leaves the file as it was; the result names the file
(`authored_in`). `kapi store import` reads a layout file only when its digest
differs from the stamp this checkout holds and from the latest stamp any
checkout of the project holds for that path
(`workspace.LastContextImports`). An edit therefore survives every later run,
including an import from a second clone or worktree carrying the same bytes,
until a checkout's file changes. `--force` reads the file regardless.

A word rule is a `term` operation in a `kapi apply` change set:

```json
{"op":"term","action":"upsert","term":"utilize","locale":"en","status":"forbidden","replacement":"use","advisory":true}
```

The context policy rejects the operation before anything is written when an
agent applies it. An entry that uses a `voice` operation is refused with a
message that gives the `term` form.

## Binding {#binding}

`kapi store import` reads the profiles a layout carries: `voice.yaml` at the top
of the layout is the project's, and `profiles/<name>/voice.yaml` belongs to that
profile. When the recipe binds no voice under `defaults:`, the import binds the
project's profile there (or the only profile the layout contains) and reports
it, writing the binding into `kapi.yaml` as a text insertion
(`project.BindVoice`). With several profiles and none at the top, it binds none
and lists them with the line to add. A profile's own voice binds the same way
under `profiles.<name>.voice` when the recipe declares the profile, binds no
voice there, and the stored id differs from the profile's name. An agent's
import is refused.

The store metadata key `context.voiceBindings` ties a stored profile's id to the
layout path, so a second import of the same file keeps the id the first chose.
It is import bookkeeping on the machine that ran the import; a pull and a
transfer file carry the store without it.

`kapi voice pack <name>` is suggested for a missing binding only when a starter
pack carries that name.

## MCP tools {#mcp-tools}

`host/mcp_voice.go` registers `voice_check` (the voice's patterns and the word
rules its file carries) and `voice_rewrite` (substitution with a `skipped`
report) on the `kapi mcp` server. They are hand-authored because each wraps a
resource rather than a single processing tool.

## Scoring {#scoring}

Scoring rolls findings up per dimension with the verification core's weights: a
failing finding weighs 25, a reported one 1, a suggested
one 0. Each dimension starts at 100; the overall score is 100 minus the total
penalty, clamped at 0.

## Code map {#code-map}

Where the parts of [Voice profiles](/contribute/architecture/context/voice-profiles)
are in the code. The profile package is `core/profile`.

| Concept | Code |
| --- | --- |
| The profile and its id | `profile.VoiceProfile`; the id is `profile.Slug` of the name |
| The one loader | `profile.LoadProfileYAML` |
| A voice file's word rules | `profile.ParseVoiceFile` splits them off; they ride in memory as `CarriedTerms` |
| The profile's fingerprint | `VoiceProfile.Fingerprint` |
| Word rules | `profile.TermRule`; `profile.TermRuleMap` is the projection a prompt renders and the fingerprint hashes; `profile.ScopeTermRules` keeps the rules whose terms occur in a prompt's text |
| Pattern matching | `profile.Findings` (per block, with the word rules), `profile.PatternFindings` (patterns and `prohibited_pattern` constraints), `profile.DocumentFindings` (required patterns, per file), `profile.PatternRuleCount` (the total every surface reports) |
| Findings | `profile.VoiceFinding`, an alias of `check.Finding` in `core/check`, with `Fails`, `Suggested` and a `model.Anchor` |
| Scoring | `profile.CalculateScore`, weighting each finding by `check.Weight` |
| The tools | `voice-vocab-check` in `core/tools`; `voice-check` and `voice-infer` in `core/ai/tools` |
| Precedence and overrides | `profile.ResolveProfileFromContext`, then `profile.ResolveProfile` for the locale, channel and persona overrides |
| Starter packs | `core/profile/packs` |
| The term rewrite helper | `profile.RewriteTermRules` |
