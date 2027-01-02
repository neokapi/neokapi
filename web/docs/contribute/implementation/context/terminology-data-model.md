---
sidebar_position: 2
title: "Terminology Data Model"
description: The Go struct layout for Concept, Term, and their context dimensions, the Terminology interface, the SQLite terms store, the pipeline tools, and the import pipeline from TBX and CSV sources.
architecture: ../../architecture/context/terms.md
keywords: [terminology data model, Concept, Term, SQLite, TBX import, CSV, term rules, implementation note, neokapi]
---

# Terminology Data Model

Implements [Terms](../../architecture/context/terms.md).

This note describes the Go structs and the `Terminology` interface behind the terms store.

## Data Model: Concept-Oriented {#data-model-concept-oriented}

The storage-independent package `terms/termtypes` defines `Concept`, `Term` and
`ConceptRelation`. A concept groups the terms for one meaning across languages.
The fields below omit the JSON tags.

```go
type Term struct {
    Text           string           // the term text
    Locale         model.LocaleID   // language/locale
    Status         model.TermStatus // lifecycle status (proposed, approved, preferred,
                                    // admitted, deprecated, forbidden)
    PartOfSpeech   string           // noun, verb, adjective, etc.
    Gender         string           // grammatical gender (if applicable)
    Note           string           // usage note or context
    CompetitorTerm bool             // true if this is a competitor's term
    Validity       *graph.Validity  // time/tag scoping; nil = always valid
    Forms          []string         // other surface shapes in the term's language
}

type Concept struct {
    ID             string            // unique concept identifier
    ProjectID      string            // project scope (empty = workspace-scoped)
    Domain         string            // subject field (software, medical, legal, etc.)
    Definition     string            // language-neutral definition
    Source         TermSource        // "terminology" or "brand_vocabulary"
    Terms          []Term            // terms across locales
    DoNotTranslate bool              // the source term is copied into every target unchanged
    Advisory       bool              // a use of its discouraged terms reports without failing
    Properties     map[string]string // extensible metadata
    CreatedAt      time.Time
    UpdatedAt      time.Time
}
```

`TermSource` distinguishes traditional terminology
(`TermSourceTerminology`) from voice vocabulary (`TermSourceBrandVocabulary`,
whose persisted value is `"brand_vocabulary"`), so the two populations can share
one terms store while staying filterable.

`DoNotTranslate` marks a concept whose source term is the same string in every
locale (a product name, a trademark, a format acronym). It is independent of
whether a target term exists. It is passed to the tools as a `TermRule` with
`DoNotTranslate` set. It is stored in these places:

- the SQL backends: the `do_not_translate` column of `tb_concepts` (SQLite
  migration 5, Postgres migration 7);
- the bundle and the JSON export: `do_not_translate`;
- the concept API and concept sync: `do_not_translate`;
- TBX: `<descrip type="x-doNotTranslate">true</descrip>`.

`Forms` are the term's other surface shapes in its own language (a plural, a
definite form, a case ending). `NormalizedConcept` trims them and drops blanks,
repeats and the term's own text before any backend writes them. Every backend
therefore reads back the same list. `Term.Surfaces()` is the text followed by the
forms, and a scan matches against it. A single-term `Lookup` finds a term in its
exact tier when a declared form is the whole query. Each SQL backend returns the
terms with forms (`TermCandidateSource.Forms`), and `LookupTiered` keeps those
that the shared matcher finds spanning the query. The SQL backends store forms as
a JSON array in the `forms` column of `tb_terms` (SQLite migration 4). The
`.terms.json` bundle stores them as a `forms` array, and TBX as one
`<termNote type="x-surfaceForm">` per form.

`terms.ImportCSV` defaults to approved. In a bilingual row the status
column is the translation's, and a new source term takes it too. To preserve
distinct statuses per language, use a terms bundle.

### Importing into a store with terms {#importing-into-a-store}

Every import of `kapi terms import` goes through `terms.writeRows`, which reads
the store once and adds the file to it. `ImportResult` counts the terms added,
changed and left. Nothing is removed.

- A row with no concept id belongs to the concept with the derived id
  (`terms.ImportID`) if that has the source term, or else to the only concept
  that has it. Where several have it, the row gets a concept of its own.
- A row with an id belongs to the concept with that id if the two share a term.
  If they don't, it is stored under the derived id of its first term, and
  `ImportResult.StoredAs` has the pair, so the relations of a bundle follow.
- The two also have to apply to the same profile and coordinates. A concept has
  one advisory marking and one text scope for all its rules, so a row that adds a
  rule with other ones gets a concept of its own as well.
- A status that the file doesn't give changes no stored term.

`kapi store import` joins the project's own terms files in the same way
(`host.addProjectTerms`, `terms.ImportProjectConcepts`), with two additions:

- The concepts of a profile's file get that profile before they are joined, so they
  stay apart from the project's.
- A preferred term in the file makes another preferred term of the concept in that
  language admitted.

`host.ImportKTBFile`, which the labs use for an empty store, writes each concept of
a bundle as the bundle has it.

### Selecting a translation {#choosing-a-translation}

`Concept.TargetTerms` returns every term in the locale for inspection.
`Term.UsableForTranslation` accepts preferred, approved, admitted and
unmarked terms. `Concept.UsableTerms` lists these with preferred terms first.
`Concept.PreferredTerm` returns the first preferred term, then falls back to
the first usable term in the concept's order. It returns nil if none qualify.

`terms.RuleForConcept` uses `HeadTerm` on the source side. A concept whose
source terms are all retired can still be identified by its first source
term. On the target side, the rule needs a usable rendering unless the
concept is marked do-not-translate. For example, a proposed translation of
*alert* stays visible for review. Once approved, it can supply the replacement
for *alert* even if the reviewer has selected no preferred term.

`terms/languages.go` has the languages whose terms apply to a locale, the nearest
first ([Regions of a language](../../architecture/context/terms.md#regions)).
`LookupLocales` lists the languages for a word that is looked up in a text, such
as a word to avoid. `renderingLocales` leaves out the ones in another script and
is used for source terms and required words. `locale.WithScript` returns the
language with the script that a region implies (CLDR likely subtags).

- `terms.SourceTerm` and `terms.Renderings` are the term of a concept in a source
  text and the terms that a translation may use. The editor, the review cards and
  the prompt read them.
- `RulesFromConcepts` derives the rule of each concept with its `distance`: how
  far beneath the target and the source its words are. Of the rules for one source
  term, those with the smallest distance apply.
- `LookupApplying` is `Terminology.LookupAll` with the same choice, for a surface
  that lists the terms in a text.
- `profile.TermRule.FromLanguage` marks a rule with a word from a language beneath
  the source or the target. `profile.OwnTermRules` returns the list without them,
  and `profile.Stamp.OwnFP` is the context fingerprint over that list.

### Declaring and checking forms {#declaring-and-checking-forms}

`terms.UnlistedEnglishForms` lists the English terms that have no forms and have
regular ones, by the rules of an
[offer](context-operations.md#forms-of-a-word) with no text to read. `Forms` are the forms to list: every form of a word
to avoid and of the word that replaces it, and for any other term those that a
check does not find by itself, such as "companies" for `company`. `Missed` are the
ones that a check does not find. `kapi terms expand` without a provider writes
`Forms` for English terms (`expand.BySpelling`). `kapi terms validate` and the last
line of an import count the terms with `Missed` forms. A term marked `Exact` is in
neither, since its list of forms is complete. The source side of `term-check` then
finds the term by that list alone ([below](#matching-a-text)).

`host.ProposeTermForms` selects the terms to expand with a model. It selects every language
except the source language, unless `TermsExpandOptions.Locales` lists some. It
skips do-not-translate concepts and terms that already declare forms. It calls
the provider through `aitools.ExpandTermForms` in batches of 40 per language, and
drops a form spelled the same as another term in that language.
`host.ApplyFormsProposals` writes the remaining forms onto the concepts.
`TermsFormsTarget` saves them to the first available of: the bundle given on the
command line, the project's committed terms source, or the selected store.

`terms.ValidateConcepts(concepts, sourceLocale)` returns `Problem`s. Errors are a
missing or repeated concept id, a term with no text or locale, and an unknown
status. Warnings are a form spelled the same as another term in its language, an
English term with forms that a check misses, and
a target term with no forms whose language `terms.LanguageInflects`, which is
false for languages whose nouns keep their written shape (Chinese, Japanese,
Korean, Vietnamese, Thai, Lao, Khmer, Burmese, Indonesian, Malay) and for
private-use and undetermined locales.

## Terminology Interface {#terminology-interface}

```go
type Terminology interface {
    AddConcept(ctx context.Context, concept termtypes.Concept) error
    GetConcept(ctx context.Context, id string) (termtypes.Concept, bool, error)
    DeleteConcept(ctx context.Context, id string) error
    Lookup(ctx context.Context, sourceText string, opts LookupOptions) ([]TermMatch, error)
    LookupAll(ctx context.Context, sourceText string, opts LookupOptions) ([]TermMatch, error)
    Search(ctx context.Context, query string, sourceLocale, targetLocale model.LocaleID, offset, limit int) ([]termtypes.Concept, int, error)
    Count(ctx context.Context) (int, error)
    Concepts(ctx context.Context) ([]termtypes.Concept, error)

    AddRelation(ctx context.Context, rel termtypes.ConceptRelation) error
    DeleteRelation(ctx context.Context, id string) error
    RelationsOf(ctx context.Context, conceptID string, scope *graph.Scope) ([]termtypes.ConceptRelation, error)
    ListRelations(ctx context.Context, scope *graph.Scope) ([]termtypes.ConceptRelation, error)

    Close() error
}
```

Import and export are standalone functions rather than interface methods:
`ImportJSON`/`ExportJSON`, `ImportCSV`/`ExportCSV`, and `ImportTBX`/`ExportTBX`
(the ISO TBX interchange format, with `TBXImportOptions`/`TBXExportOptions`).
`ParseCSV` finds the columns by the names in the first row (`csvHeader`), and
reads them by position when the row does not have the names of the term columns.
The framework provides two backends: in-memory (CLI batch) and SQLite (persistent). A backend
with wider isolation can be supplied behind the same interface.

`TermMatch` is what a lookup returns: the concept, the matched term, a score, a
match strategy, and a `Position model.TextRange` (a character range into the
searched text).

## Fuzzy Matching and Search {#fuzzy-matching-and-search}

For one term, `terms.LookupTiered` tries exact, normalized and fuzzy
matches in order. `NormalizeTerm` applies Unicode NFC, lowercases the text
and joins whitespace-separated words with a single space.

The fuzzy tier limits candidates by length with `FuzzyLengthWindow`. The
minimum score determines how far the lengths can differ. Stores select up
to `FuzzyCandidateLimit` rows, nearest length first, with ties ordered by
concept id and term text. The shared scorer uses `memory.LevenshteinRatio`.

`SQLiteStore.Search` serves the browser. For a nonempty query it uses the
FTS5 trigram index on term text, with the most recently updated concepts
first. It uses the SQL fallback for an empty query or if the index query
returns an error.

## Locating declared terms {#locating-declared-terms}

`terms.Locate(ctx, LocateRequest)` is the single pass that finds every declared
term in a text. A `LocateRequest` contains:

- the text and its runs;
- the caller's `profile.TermRuleSet`s: the terms in a voice file, through
  `profile.CarriedRuleSets`; the rules established across the workspace; and a
  tool's `term_rules:` as its own set. Each set records its location in `From`;
- the bound `Terminology` store;
- the locale;
- the domains, minimum score and validity scope, which are passed to the store
  lookup.

It returns `Occurrence`s. Each contains the matched text (for a store term, the
form as spelled in the text), the rule or concept that declared it, its status or
whether a rule hit fails, whether it is do-not-translate, byte offsets into the
text, and a `model.Anchor` into the runs (`model.RangeAnchorForBytes`). Rule hits
come first, then store matches, deduplicated across the candidate languages. An
occurrence records a use only. The consuming gate determines which uses are
violations.

## Matching a text {#matching-a-text}

`check.TermMatcher` is the single definition of a use. A store term is found by
its text and by each form it declares, and the match reports the term. "Two
alerts" is therefore a use of `alert` when the term lists `alerts`. dnt-check and the model
sweep's term traps look terms up with `check.FindTerm` directly.

**Two entry points.** `profile.MatchTermRulesInRuns` takes a block's text and the
runs it is flattened from, and searches the search text (`profile.SearchText`).
The HTML, Markdown and WebVTT readers keep a character reference such as `&amp;`
or `&eacute;` as an inline code. In the search text, the reference is replaced by the character it
encodes. A line break, a tab and a hyphen that ends no line are inline codes too,
and `model.SeparatorText` gives the character for each. A word beside `<br>` in
HTML or Markdown, or beside a tab in a Word file, is therefore a word of its own.
Every other code has no width: `<b>util</b>ize` is one word. Each hit is mapped back to offsets in the block's text. If a reference
encodes the first or last character of a hit (`caf&eacute;` for `café`), the hit
has `Spelled`, the words as the page displays them. No span of the block's text
contains those words, so the hit has no position and no surface builds an edit
from it (`check.Fix`, the rewrite and the blast radius skip it).
`profile.MatchTermRulesInText` takes text without runs, such as text submitted
for checking, and reads a reference written in it as literal characters.

The pattern rules of a voice read the same characters (`profile.RunsPatternText`),
and so do `term-check` and `dnt-check`, on both sides of a translation. A caller
that looks terms up in a store passes `profile.SearchTextOf(runs)`.

**Many terms, many blocks.** The in-memory store lists the terms that a set of
lookup options makes eligible once, and indexes them with `check.FormIndex`. The
index contains one word of each form, the one the fewest forms share.
`LookupAll` runs the matcher only for the terms whose word occurs in the text,
so its cost follows the text and not the number of terms. The index contains
every term the matcher can find: each word of a match starts and ends where a
word of the text does. A write to the store discards the list. The SQL stores
read the terms for each call and scan for all of them (`LookupAllTiered`).

`term-check` uses the same index for the source side. `tools.TermRuleIndexes`
holds one for each set of rules a run checks texts against, and the configs of the
run share it (`TermCheckConfig.Indexes`). It is built when the first text is
checked, from the terms, their forms and whether the source is English. These are
compared again for each text, so a rule that changed is indexed again. A config
without `Indexes` scans for every rule, with the same findings.

**Source side of `term-check`.** An English source also finds a term's regular
inflections beside its declared forms, unless the term is marked `Exact`. They
are the endings -s, -es, -ed and -ing and -d after a final e, so "Two
new alerts" uses `alert`. A derivation is a separate word ("translation" uses
`translation`), and a hyphenated compound such as "pseudo-translate" is one
word. In a source in another language, a term is found as written or as a
declared form. The source side treats program syntax as syntax
(`check.TermText`): inline code and fenced blocks, a quoted kapi command such as
'kapi check --staged', an indented example command line up to its shell comment,
and a flag name such as `--diff-range`. A source word rule reports wherever a
term is written, so it reads code, and skips code only when its `scope` is
`prose`. A do-not-translate rule treats only placeholders in the source as
syntax, so a product name inside a command must still be kept. Where the terms
of two rules cover the same words, only the longer one is required.

**Target side.** A required rule is satisfied when the target contains the
preferred rendering, any admitted or approved term of the concept, or a declared
form of one, with any white space between two words (`check.FindContained`).
Containment keeps Norwegian and German compounds working
("kaiplassene", "Liegeplatzplan"). It also accepts a different word that happens
to contain a rendering, such as "tilleggskrav" for `tillegg`. This is the
accepted cost of supporting compounds. A form that changes the word, such as
"varsler" for `varsel`, is recognised once the term declares it. A finding for a
rule without forms in a language that inflects states this. The gate records,
per target language, which matching it used. `scripts/contexteval` tests the
Norwegian case that would regress first, and `scripts/termeval` measures the
matching (below).

A plural or select is checked form by form (`TermCheckRunViolations`). Each form
of the target is checked against the source's form of the same key, or against
the source's `other` form when the source has no such form. The finding reports
the form. `TermCheckOverlays` shows the same result as term overlays anchored to
each form.

## The terms gate {#the-terms-gate}

`host.App.gateTermRules` merges two sets of rules. The first is the terms bound
at the point (`ResolveTermRulesFor`: the project's store, or the governing
profile's `termstore:`). The second is the project manifest's declared rules
(`core/project.KapiProject.DeclaredTermRules`): rules on any flow step, inline
under `flows:` or in a file in `flows_dir:`, and in the presets under
`defaults.tools`. These specify no language and apply to every target language.
A preset under `defaults.locales.<lang>.tools` applies to that language only. A
`kapi.yaml` rule for a term replaces the stored rule (`profile.WithDeclaredTermRules`).
The gate is used by:

- the terminology gate of `kapi check --ship` and `--gate terms`;
- the loop checks behind `kapi status`, `ship.json` and `kapi up`;
- `kapi check` with a target;
- the change service's commit check, which compares the edition before and
  after the change.

## Store details {#store-details}

**Locale.** Every backend normalizes `Term.Locale` on write (`locale.Normalize`)
and queries in the same form. The concept id that `kapi apply` creates for a term
decided outside any concept, `term:<locale>:<slug>`, contains the locale in that
form.

**TBX extensions.** Export writes do-not-translate as a private
`x-doNotTranslate` concept descrip, each form as an `x-surfaceForm` term note,
and the advisory marking as an `x-advisory` descrip. `ImportTBX` reads them back,
and other TBX readers skip them. CSV stores `advisory` as a column, and
`kapi terms import --advisory` marks every imported concept.

**Stream copies.** The SQLite store reserves `terms.ShadowIDPrefix` for
stream-specific copies of concepts and relations. Ordinary searches, counts and
relation lists exclude them. `SearchForStream` and `RelationsForStream` include
copies on the requested stream and on the ancestors the caller supplies.

**Lookup across projects.** A project view supplies the eligible concept IDs.
The same IDs filter occurrence scans before duplicate and covered matches are
removed. A longer term owned by another project therefore does not hide the
shorter term in the active project. The SQL stores limit fuzzy candidates by
length, based on the minimum score. During lookup, they normalize rows written
before normalized keys existed.

## Commands {#commands}

`kapi terms occurrences` reports where a concept is used, reading the occurrence
index in the block cache. It searches each term under its text and every
declared form, because the block cache's text search matches one string and
*varsler* does not contain *varsel*.

`kapi terms expand` gives an English term its regular forms from the spelling when
no `--provider` is given. It requests the forms of every other term in the term's
own language from a model, one language at a time and in batches. It keeps a
proposal only when the proposal starts with the term's first three characters and
is spelled differently from every other term in that language. For an English noun
with an irregular plural, the first character is enough ("mouse", "mice"). By default it requests forms
for target terms and skips terms that already declare forms. `kapi terms validate` reports the structural
errors a store rejects, and warns about a target term with no forms in a
language that inflects and about a form spelled the same as another term.

## Pipeline Tools {#pipeline-tools}

The terminology tools run as ordinary pipeline stages ([the tool system](/contribute/architecture/engine/tool-system)). Every governed step takes its rules under one key, `term_rules:`, as `[]profile.TermRule`. `term-check` and `dnt-check` are registered in `core/tools/register.go`, so a `kapi.yaml` or `kapi exec` can use them. `term-lookup` and `term-enforce` are library stages in `terms/tool.go`. The runner appends them after any registered tool whose schema requires a terms store (`host/flow.go`), and `kapi tools` does not list them:

**`term-lookup`** (Enrich). Runs `terms.Locate` over the source with the store and the step's `term_rules:`, and attaches a `TermAnnotation` per occurrence as an overlay span whose `Range` is the occurrence's `model.Anchor`. Downstream tools (AI translate, checks) use these annotations for context.

**`translate`** (Produce, AI). Renders `term_rules:` into its prompt through two projections, because one line shape cannot express both instructions. `profile.TermRuleMap` is for the rules that have a replacement. `profile.DoNotTranslateTerms` is for the rules marked `DoNotTranslate`, which the map drops because they have no replacement. Each is scoped to the text of the call: the renderings by `profile.ScopeTermRules`, and the do-not-translate terms by `profile.ScopedDoNotTranslateTerms`. The latter matches containment on the raw text, so a term written inside a command is still included in the prompt, because term-check requires it there. `profile.GovernanceContext` includes the unscoped projections in the context fingerprint stamped on the target, so setting or clearing the flag marks the content stale. An empty do-not-translate list adds nothing to the hash, so a project that marks no concept keeps its existing fingerprints. The strings given by `--dnt` or `kapi.yaml` are instead masked before the model (`dntMask`). This is a stronger guarantee, but it disables the batched path: a run configured with them translates one block per call.

**`term-check`** (Validate). Checks the target against the renderings that its `term_rules:` require, and evaluates each block through `TermCheckViolations`. `terms.RulesFromConcepts` derives the rules that every surface uses: a concept's head term with its forms as `Term` and `Forms`, its preferred target term with its forms as `Replacement` and `ReplacementForms`, and every other admitted, approved or unmarked target term as an entry in `Accepted`. The source side reads `check.TermText` of the block's text. That function overwrites placeholders, inline code and fenced blocks, quoted kapi commands, indented example command lines up to a shell comment, and flag names byte for byte. Code keeps its words in a translation, so a term written in code requires no rendering, whatever the rule's scope. A do-not-translate rule reads `check.PlaceholderText` instead, so a term inside a command is still required. It finds each rule's term with `check.FindEnglishInflectionsIn` when `SourceLocale` is English and the rule declares no forms, and with `check.FindTermFormsIn` over the term and its forms otherwise; `check.KeepLongestDeclared` then drops a term covered by a longer declared one. A required rule is satisfied when the target contains any of `TermRule.Renderings()` or a declared form of one. A rule marked `DoNotTranslate` has no rendering and is satisfied when `check.PlaceholderText` of the target contains, in its own casing, the term, a declared form, or the text of one of the source's occurrences (`keptVerbatim`). A violation of a rule goes into `term-check-errors`, and a violation of a rule marked `advisory` goes into `term-check-warnings`. Any other rule without a replacement requires nothing. The bilingual comparison matches in the rule's own casing only when the tool config or the rule sets `case_sensitive`, since the replacement is in another language. `TermCheckMatching` summarizes the mode for `check.Execution.TermMatching`, counting do-not-translate rules among the rules applied, and `TermCheckCanaries` builds a deleted-rendering canary and a clipped-word canary (`check.ClipWord`) for the first rule with a replacement, and a not-kept canary for the first do-not-translate rule.

**`term-enforce`** (Validate). For each source term in the store, checks that an acceptable target-locale rendering is present, and reports the block where it is missing. A forbidden or deprecated source concept is redirected through its `use-instead` or `replaced-by` relation (`resolveReplacement`), so the expected rendering is the replacement concept's preferred term.

**`dnt-check`** (Validate). Checks that do-not-translate terms survive verbatim into the target. `DNTCheckConfig.EffectiveTerms` combines the strings listed directly with every rule in `term_rules:` marked `DoNotTranslate`. A store is not required. The gates, the loop checks (`host.computeLoopCheckExclusions`) and `kapi check --target` check the store's do-not-translate concepts through `term-check`, so one result applies to every rule the terms bind. `dnt-check` handles the strings that a `kapi.yaml` or `--dnt` lists.

Related AI and redaction tools (registered in `core/ai/tools/` and
`core/tools/`):

**`term-extract`** (Enrich, AI). LLM extraction of candidate terms. Uses an AI provider from [Model and translation providers](/contribute/architecture/engine/model-providers).

**`entity-extract`** (Enrich, AI). Named entity annotation (people, organizations, products, dates, locations). It is used for several purposes: content-memory generalization ([Content memory](/contribute/architecture/context/content-memory)), do-not-translate markers, translation hints, and terminology candidate discovery. Should run early in the pipeline, before `recycle`.

**`redact`** (Transform). Privacy tool replacing entity values with typed placeholders (e.g., "John" -> `\{PERSON\}`) before external services. See [Redaction and clearance](/contribute/architecture/context/redaction).

**`unredact`** (Transform). Restores original entity values after external processing. Paired with `redact`:
`reader -> entity-extract -> redact -> [external MT] -> unredact -> writer`

## Measuring term matching {#measuring-term-matching}

`scripts/termeval` runs term-check over reviewed translations and compares three
modes: substring matching of the term and its preferred rendering, term-check
with no declared forms, and term-check with the forms the terms store declares
plus the reviewed forms in `scripts/termeval/testdata/forms.json`. The corpora
are the project's Norwegian content memory, the compass catalogs and the
tidewatch memory, and the rules come
from `terms.RulesFromConcepts`. For each corpus, language and mode it reports:

- the demands;
- the fails;
- the false fails among true uses;
- the demands whose source match is not a use of the term;
- the constructed negatives (a rendering deleted or clipped) that the mode
  passes.

Agents made the labels in `testdata/labels.json`, and a person has not reviewed
them yet. `go run ./scripts/termeval` prints the table, and `-forms` and
`-labels` run it against another file. `go test ./scripts/termeval` checks that
no stage mode passes a negative and that every demand and fail is labelled.

## Concept relations {#concept-relations}

Concepts are linked by persisted, typed, directed edges. A `ConceptRelation`
records the edge with an identity, an optional note, and an optional validity:

```go
type ConceptRelation struct {
    ID           string          // edge identity (caller-assigned; required)
    SourceID     string          // origin concept ID
    TargetID     string          // target concept ID
    RelationType string          // a graph.Label* constant
    Note         string          // optional human note
    Validity     *graph.Validity // optional time + tag scope (nil = unbounded)
    CreatedAt    time.Time
}
```

`RelationType` draws its values from the `graph.Label*` constants, so relation
edges share the vocabulary used by the rest of the graph layer.
`KnownRelationType` and `ValidateRelation` reject an unknown type or a missing
ID before a write. The relation methods on `Terminology` (above) persist and
query the edges: `AddRelation` upserts by ID, `RelationsOf` returns both
directions, and both read methods filter by scope when one is given.

## Temporal and tag validity {#temporal-and-tag-validity}

A `Term` and a `ConceptRelation` each have an optional `*graph.Validity`: a
half-open `[ValidFrom, ValidTo)` interval plus a `map[string]string` of tags.
`LookupOptions.Scope` and the relation read methods take a `*graph.Scope` (a
time plus tags); a term or edge is returned only when its validity matches the
scope (a nil validity always matches; a nil scope filters nothing). Tags are
open-ended: a caller picks a vocabulary, such as a `market` key.

## Concept scope {#concept-scope}

[`Concept.ScopeToPoint`](https://github.com/neokapi/neokapi/blob/main/terms/termtypes/concept.go)
replaces the concept's profile and coordinates. It stores them as
properties, sorting the coordinates by axis. `Unscope` removes those two
properties. The text scope is independent. Read it through `TextScope` and
clear it with `SetTextScope("")`. A concept can therefore apply across a
project while still restricting where in a text its rules apply.

## Status transitions {#status-transitions}

The [transition helpers](https://github.com/neokapi/neokapi/blob/main/terms/transitions.go)
separate validation from the review decision. `ValidateTransition` requires
two known statuses, even if they are equal. An empty status fails this
check. A [direct concept write](https://github.com/neokapi/neokapi/blob/main/terms/terms.go)
can leave a status unset when it imports existing state.

| Question | Helper | Governed when |
| --- | --- | --- |
| What status does a new term have? | `IsGovernedStatus` | The term starts as `preferred` or `forbidden`. |
| Is a new or a removed term a governed choice? | `IsGovernedTerm` | The term is `preferred` or `forbidden`, or a rival's name. |
| Does a new concept include a governed choice? | `GovernedCreate` | At least one term is a governed choice. |
| Does an existing term change status? | `IsGovernedTransition` | The statuses differ and the term moves to `preferred` or `forbidden`, or leaves `forbidden`. |
| What of an edit needs review? | `GovernedEdit` | At least one addition, transition or removal needs review, or a concept that has a governed term or is marked do-not-translate changes where it applies or whether it fails a check, under the [term policy](../../architecture/context/terms.md#terms-decided-on-a-server), a term's validity or competitor mark changes, the other forms of a forbidden term, of a rival's name or of a term of a do-not-translate concept change, the case of such a term or of a preferred one does, or do-not-translate changes. |

A save on the server and the direct edits of a push both ask `GovernedEdit`, of the
concept before and after the whole edit. It matches terms by
`termtypes.TermIdentity`, the locale and lowercased text. Renaming a forbidden
term to a different spelling removes the old identity and therefore requires
review. Forms belong to the same term and have no separate status. `GovernedEdit`
compares them as `NormalizeForms` returns them, in any order. Case counts, since
`profile.TermRule.MatchesCase` goes by it.

A caller classifying a replacement needs the previous terms as well as
the proposed terms. If a reviewer bans a term while a proposal is pending,
the caller must check for the ban before applying the proposal. The
helpers classify the supplied values and do not read the store or record
an approval.

## Content model extensions {#content-model-extensions}

- `TermAnnotation`: matched term with concept, target terms, status, score and
  match type; its position is the `Range` of the overlay span that contains it.
- `EntityAnnotation`: named entity with type and do-not-translate flag.

These join `AltTranslation` as first-class annotations on Blocks ([the content model](/contribute/architecture/foundations/content-model)).

## Code map {#code-map}

This table lists where the parts of [Terms](/contribute/architecture/context/terms) are in
the code:

| Concept | Code |
| --- | --- |
| The store interface and its backends | `terms.Terminology`, with `InMemoryStore` and `SQLiteStore`; `LookupAll` scans a text, `Search` backs the terms browser |
| The concept model | `Concept` (with `DoNotTranslate` and `Advisory`) and `Term` (with `Forms`) |
| The one matcher | `check.TermMatcher` |
| Locating declared terms | `terms.Locate`, matching rule sets through `profile.MatchTermRulesInRuns` and the store through `LookupAll` |
| Word-rule findings | `profile.HitsToFindings`; a suggested rule set is marked `Suggested` |
| The terms gate | `App.gateTermRules` in `host/termrules_gate.go`, merging `App.ResolveTermRulesFor` (the store, or a profile's `termstore:`) with `KapiProject.DeclaredTermRules` through `profile.WithDeclaredTermRules` |
| Span marks | a run's `NoTranslate` mark; positions are `model.Anchor` |
| Annotations | `TermAnnotation` (`term`), `TermCandidateAnnotation` (`term-candidate`), `EntityAnnotation` (`entity`) |
| Status transitions | `terms.ValidateTransition`, `terms.IsGovernedTransition` |
