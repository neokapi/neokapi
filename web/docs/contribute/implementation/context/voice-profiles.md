---
sidebar_position: 9
title: "Voice profiles"
description: The voice profile schema, the term-rule fields and case handling, shared-constraint validation and storage, profile sources, the kapi voice command tree, editing, binding and the MCP tools.
architecture: ../../architecture/context/voice-profiles.md
keywords: [voice profile, term rule, constraints, kapi voice, starter packs, implementation note, neokapi]
---

# Voice profiles

Implements [Voice profiles](../../architecture/context/voice-profiles.md).

This note covers the schema and the commands of the voice profile subsystem.

## Schema {#the-schema}

`VoiceProfile` (`core/profile`) is loaded from YAML by `profile.LoadProfileYAML`.

- **`ToneProfile`**: personality adjectives, formality, emotion, humour, and
  free-text guidelines. A tone value outside the conventional set loads, and
  validation reports it as an advisory note.
- **`StyleRules`**: active voice, sentence length, point of view, contractions,
  comment limits (`style.comments`), and prohibited and required patterns. A
  `Pattern` has these optional fields: a `fails` flag, an `advisory` flag, a
  `rate` and a `scope`. `rate` is `max` matches per `per_words` words. It turns
  a prohibition into a ceiling. Below the ceiling the check reports nothing.
  Above it, the check reports every match. `scope` is `prose`, `code` or
  `heading`. An empty scope means everywhere.
- **`VoiceExample`s**: before/after rewrites with explanations.
- **`LocaleOverride`, `ChannelOverride` and persona maps**: a locale override
  adjusts formality, humour, point of view, sentence length, contractions, active
  voice, the two pattern lists, cultural notes and examples. A `PatternList`
  keeps an empty list apart from one that is not set, in YAML and in JSON, and a
  save compares the two as different values. The tone and style of a channel or
  persona replace the resolved ones.
- **`Constraints`**: see [Shared constraints](#shared-constraints).
- Versioning fields: a version snapshot per update, and named tag references.

## Term rule fields {#term-rule-fields}

A `profile.TermRule` has these fields:

- the form to reject: `term` and its `forms`;
- the form to use: `replacement` and its `replacement_forms`;
- a note;
- `advisory`;
- `competitor`, for a rival's name;
- `case_sensitive`, unset by default;
- `scope`, the values that a pattern takes;
- `do_not_translate`, which makes a bare term with no replacement a name to
  keep (`TermRule.KeepsName`);
- `exact`, for a list of `forms` that is complete;
- `part_of_speech`, compared by the [grammar
  rule](../engine/grammar-rule.md#part-of-speech) only;
- `concept_id`.

A rule with a `replacement` and no `term` sets a preferred form and rejects
nothing. The rule stores its `forms` explicitly. `kapi terms expand` fills
them in: from the spelling for an English term, and with one model request in the
term's own language for any other.

**A name to keep.** The matcher (`matchTermRules`) skips a rule that
`TermRule.KeepsName` accepts, and `ProtectedTerms` lists it for the checks of a
translation. `terms.RuleDecision` turns each rule of a voice file into a
decision, for the import into a project and for a starter pack on the server. A
name to keep becomes the preferred term of a concept with `DoNotTranslate`.
Versions of kapi through 1.5.1 stored such a name as a forbidden term. `kapi
store import` corrects that term, also when the voice file has not changed, as
long as an import of the same file made the last write of the concept
(`projector.WroteLast`). After any other write the term stays as it is.

**What a fix writes.** `TermRule.ReplacementFor` returns the words to write for
the words matched. The term itself, and a form that differs from the term or the
replacement only in case, spaces, hyphens, dots or underscores, take
`replacement`. Any other form takes the entry of `replacement_forms` with the
same ending. The ending is what the form drops from the term and what it adds.
The regular English endings compare equal however they are spelled (*-s*, *-es*
and *-ies*; *-ed*, *-d* and *-ied*; *-ing* after a dropped *e*; a doubled
consonant), so *commenced* takes *started*. With no such entry, or with two, the
result is empty. A rule from the context log lists other words to avoid as its
forms (`TermRuleSet.OtherWords`), and each takes `replacement`. An accepted form of
one of these words takes the replacement recorded with it (`WordForms`).

The translation tools skip a rule with an empty replacement, unless the rule
is marked do-not-translate. A rule of the form "say this instead" needs a
replacement. The check reads the same bare term as "avoid this".

**Case.** `TermRule.MatchesCase` determines whether a rule matches only its
own casing. A rule with a capitalised preferred form, such as a product name,
matches case-sensitively. So the rule "write Quickcast, not QuickCast" flags
`QuickCast` and ignores the slug `quickcast`. A rule whose rejected form differs
from the preferred form only in case (`term: Ripgrep, replacement: ripgrep`)
is also case-sensitive. Every other rule ignores case.
`case_sensitive: true|false` overrides the default in either direction.
`term-check` compares
a source term with a replacement in another language, so it uses only the
explicit field.

**Capitals of a fix.** `check.KeepCapitals` writes a lower-case replacement with
the capitals of the words it replaces, in the language of the edition: words in
capitals give capitals, and an initial capital stays. A fix (`check.Fix`) and
`RewriteTermRules` both use it. The matcher marks words in capitals that get the
replacement in its own letters (`VocabHit.AsWritten`, `as_written` in the
metadata of the finding): the rule lists the words in capitals itself, or the
replacement is a protected term (`ProtectedTerms`, or a concept marked
do-not-translate).

**Legacy vocabulary.** kapi reads a file that lists its words under
`vocabulary:` in the same way as `terms:`:

- a forbidden term becomes a rule;
- a competitor term becomes a rule marked `competitor`;
- a preferred term becomes a preferred form, or an advisory rule when it gives
  a different replacement.

A finding raised by the terms of a bound pack includes the pack name
(`pack technical-docs`) in its `from` metadata.

## Shared constraints {#shared-constraints}

Each constraint has an ID, a version, a source reference, a statement and a
`kind`. The kind is one of:

- `prohibited_pattern`: an RE2 expression that cannot match empty text;
- `guidance`: no expression;
- `keep_span`: a `span` selector for one role or one language, where `other`
  means any language except the source language.

The locale scope of a `keep_span` constraint is the language of the
translation. `profile.SpanRuleFindings` reads the profile through `AtLocale`
for each target that the check reads. The AI translate tool resolves the same
rules for its target language. In the block's source runs, it replaces the
words of each selected span with a `[[KEEP_n]]` sentinel, by position
(`maskKeptSpans`). The same words elsewhere in the block are still translated.
The tool restores the sentinels in the reply to the source words. It does not
mask a span inside a plural or select, or a span whose words cross an inline
code. With a profile that has a `keep_span` rule, the tool translates one block
per call, as it does for a run with do-not-translate terms.

An optional scope matches exact locale, channel and persona coordinates. kapi
normalizes the locale spelling, and it does not expand a language to its
regional variants. An exception has a nonempty scope, a reason, `approved_by`
and `approval_ref`. These fields record the provenance that the author states.
They do not authenticate an approval. Context retrieval returns applicable,
out-of-scope and excepted records, including matching exceptions.

Decoding rejects unknown keys. Validation rejects duplicate IDs, invalid
kinds, missing provenance, invalid patterns and incomplete exceptions.
Malformed locale scopes are configuration errors. The deterministic path
reports invalid in-memory constraints as configuration findings. Structural
validation has no way to detect two guidance statements that disagree.

The SQLite and PostgreSQL stores keep constraints in a separate JSON column
and include them in archived versions. An update without constraints keeps the
stored value. An explicit empty array removes it. The desktop profile-file
writer follows the same rule. A visual editor may keep constraint records
without offering controls for them.

## Profile sources {#profile-sources}

`kapi voice` resolves a profile from one of three mutually exclusive sources:

- `--profile <name>`: a profile in the voice store. Inside a project, the voice
  store is the `voice_profiles` table of the project's store. So the same `kapi.yaml`
  resolves the same profile from any directory in the tree. An explicit
  `--name`, `--local` or `--file` selects a standalone store file instead.
  Outside a project, the standalone `voice.db` is the default.
- `--profile-file <path>`: a standalone profile YAML.
- `--pack <name>`: a built-in starter pack.

Without a source flag, kapi uses the voice of the collection that contains the
file. If that collection has no voice, it uses the project manifest's `defaults.voice`.
So `kapi voice check DRAFT.md` works without flags inside a project.
`--locale` and `--channel` apply overrides on top. An explicit `--channel`
takes precedence over the project manifest's channel.

## Commands {#the-command-tree}

| Command | Purpose |
| --- | --- |
| `new` | Scaffold a commented, schema-valid profile YAML, optionally seeded from a pack. |
| `show` | Render a profile, a profile file or a pack as a markdown voice guide. Inside a project, `kapi context <path>` prints the voice that applies at a file. |
| `check` | Score text against the profile: its patterns and the word rules in its file. `--ai` adds the model check. Exits with the quality-gate code when a finding fails. |
| `rewrite` | Replace forbidden and competitor terms with their replacements, deterministically, using the word rules in the profile's file. A rule that matches without a replacement is reported under `skipped`. |
| `validate` | Check a profile document against the schema; blocking problems fail, advisory notes print after the verdict. |
| `profiles` | List profiles: the voice store plus the built-in packs. |
| `import` | Import a profile YAML into the voice store, and import its word rules into the project's terms store. |
| `edit` | Open a stored profile as YAML in an editor, validate what is saved, and record it as one change. |
| `pack` | Install a built-in starter pack into the voice store. |

`check` reads its input from `--input-text`, a positional file or stdin. Each
finding prints as `[fails/<category>]` or `[reports/<category>]`. The JSON
output contains `passed`, `failing` and `score`. `kapi check --voice` is the
project-level style gate. `--voice-min` sets the similarity cutoff.

`rewrite` uses the same matcher as the word-rule check. Two kinds of match stay
in the text: a match for a rule with no replacement, and a match on a declared
inflected form. `rewrite` reports them under `skipped`, with the term, its
list, whether it fails, the matched spellings and the reason. The exit code
stays 0. A profile read from the voice store has no word rules. `kapi check`
applies the project's terms, and `kapi apply` fixes them.

## Editing {#editing}

`kapi voice edit` takes these steps:

1. It writes the stored profile to a temporary file through the snapshot
   serializer.
2. It opens `$VISUAL` or `$EDITOR`.
3. It validates the saved file in the same way as `kapi voice validate`.
4. It imports the file as one recorded change.

The edited document replaces the full profile, including deleted sections. If
the editor fails, or the document is unchanged, the stored profile stays
intact.

The store is the source of truth for the profile. A layout's `voice.yaml` is
an input to the store. An edit leaves the file unchanged, and the result gives
the file path (`authored_in`). `kapi store import` reads a layout file only
when its digest differs from two stamps: the stamp in this checkout, and the
latest stamp for that path in any checkout of the project
(`workspace.LastContextImports`). So an edit survives every later run until a
checkout's file changes. This includes an import from a second clone or
worktree with the same bytes. `--force` reads the file in every case.

A word rule is a `term` operation in a `kapi apply` change set:

```json
{"op":"term","action":"upsert","term":"utilize","locale":"en","status":"forbidden","replacement":"use","advisory":true}
```

When an agent applies this operation, the context policy rejects it before
anything is written. kapi rejects an entry that uses a `voice` operation, with
a message that gives the `term` form.

## Binding {#binding}

`kapi store import` reads the profiles in a layout. `voice.yaml` at the top of
the layout is the project's profile. `profiles/<name>/voice.yaml` belongs to
the profile `<name>`. If `kapi.yaml` binds no voice under `defaults:`, the
import binds the project's profile there, or the only profile in the layout.
It reports the binding and writes it into `kapi.yaml` as a text insertion
(`project.BindVoice`). If there are several profiles and none at the top, the
import binds none. It lists them with the line to add. A profile's own voice
binds in the same way under `profiles.<name>.voice` when three things are true:
`kapi.yaml` declares the profile, `kapi.yaml` binds no voice there, and the
stored id differs from the profile's name. kapi rejects an import by an agent.

The store metadata key `context.voiceBindings` maps a stored profile's id to
the layout path. A second import of the same file then keeps the id from the
first import. This is import bookkeeping on the machine that ran the import.
A pull and a transfer file include the store without it.

kapi suggests `kapi voice pack <name>` for a missing binding only when a
starter pack has that name.

## MCP tools {#mcp-tools}

`host/mcp_voice.go` registers two tools on the `kapi mcp` server.
`voice_check` checks the voice's patterns and the word rules in its file.
`voice_rewrite` substitutes terms and returns a `skipped` report. Both are
written by hand, because each wraps a resource and not a single processing
tool.

## Scoring {#scoring}

Scoring sums findings per dimension with the weights of the verification core.
A failing finding weighs 25, a reported finding weighs 1, and a suggested
finding weighs 0. Each dimension starts at 100. The overall score is 100 minus
the total penalty, with a minimum of 0.

## Code map {#code-map}

This table shows where the parts of
[Voice profiles](/contribute/architecture/context/voice-profiles) are in the
code. The profile package is `core/profile`.

| Concept | Code |
| --- | --- |
| The profile and its id | `profile.VoiceProfile`; the id is `profile.Slug` of the name |
| The one loader | `profile.LoadProfileYAML` |
| A voice file's word rules | `profile.ParseVoiceFile` splits them off; in memory they are stored as `CarriedTerms` |
| The profile's fingerprint | `VoiceProfile.Fingerprint` |
| Word rules | `profile.TermRule`; `profile.TermRuleMap` is the projection a prompt renders and the fingerprint hashes; `profile.ScopeTermRules` keeps the rules whose terms occur in a prompt's text |
| Pattern matching | `profile.Findings` (per block, with the word rules), `profile.PatternFindings` (patterns and `prohibited_pattern` constraints), `profile.DocumentFindings` (required patterns, per file), `profile.PatternRuleCount` (the total every surface reports) |
| Findings | `profile.VoiceFinding`, an alias of `check.Finding` in `core/check`, with `Fails`, `Suggested` and a `model.Anchor` |
| Scoring | `profile.CalculateScore`, weighting each finding by `check.Weight` |
| The tools | `voice-vocab-check` in `core/tools`; `voice-check` and `voice-infer` in `core/ai/tools` |
| Precedence and overrides | `profile.ResolveProfileFromContext`, then `profile.ResolveProfile` for the locale, channel and persona overrides |
| Starter packs | `core/profile/packs` |
| The term rewrite helper | `profile.RewriteTermRules` |
