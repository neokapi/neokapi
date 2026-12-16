---
id: terms
sidebar_position: 8
title: "Terms"
description: "Architecture decision: terminology is concept-oriented (a Concept groups terms across locales with status, forms and validity), the project's terms store is authoritative and bundles carry it, one pass locates every declared term in a text, and one gate merges the store's rules with the recipe's."
keywords: [terms, terminology, Concept, TBX, terms store, concept-oriented, validity, term rules, do-not-translate, span facts, architecture decision, neokapi]
---

import { PipelineDiagram } from "@neokapi/docs-shared";

# Terms

## Summary {#summary}

Terminology is **concept-oriented**: a `Concept` groups terms across locales,
each term with a status, declared surface forms, grammatical metadata and an
optional validity window. The `Terminology` interface has in-memory
and SQLite backends, a tiered lookup, typed relations between concepts, and TBX
import and export.

The project's terms store is authoritative. A `.terms.json` bundle carries it
for exchange and review. Every "write this, not that" rule is a term; a voice
profile holds none ([Voice profiles](voice-profiles.md)). One pass, `terms.Locate`,
finds every declared term in a text, whether the term was declared in the store,
in a tool's `term_rules:` or in a voice file's `terms:`, and returns
run-anchored occurrences. One gate merges the store's rules with the recipe's,
so every surface that checks terminology holds a text to the same rules.

## Context {#context}

A flat word list cannot express that *bug*, *defect* and *issue* are terms for
one concept, or that *bug* is preferred in engineering documentation and
deprecated in customer-facing text. The framework needs progressive complexity
(start from a word list, grow into concepts without rewriting data), terms as
pipeline annotations rather than a separate service, run-anchored positions so
an interface highlights inside a fragment, and a distinction between curated
entries, do-not-translate markers and model-proposed candidates.

TBX (ISO 30042:2019) is the interchange format for concept-oriented data. Native
storage is SQLite; TBX handles import and export.

## Decision {#decision}

### The concept model {#the-concept-model}

A term holds its text, locale, status (proposed, approved, preferred,
admitted, deprecated, forbidden), part of speech, gender, note, a competitor
flag, an optional validity, and its forms. A `Concept` holds an id, domain,
definition, its terms across locales, and two markings: do-not-translate and
advisory.

- **Forms** are the other surface shapes a term takes in its own language: the
  Norwegian plural *varsler* for *varsel*. A form is a spelling and carries no
  status; an alternative word is a term of its own. Forms are declared, because
  the shapes a word takes are per-language knowledge; `kapi terms expand` asks a
  model for them once, at authoring time, and writes them where a reviewer reads
  them, so matching stays deterministic.
- **Do-not-translate** marks a concept whose source term is the same string in
  every language: a product name, a trademark, a format acronym. It is
  independent of whether a target term exists.
- **Advisory** makes a use of the concept's forbidden, competitor or retired
  terms report without failing; unset fails.

A CSV import creates a concept with one preferred term per locale, so a user who
needs a word list supplies only a word list. Locales are held in canonical
BCP-47 form, so a term recorded under `en_US` is found by a check in `en-US`.
The structs, the interface and the TBX extensions are in the
[terminology data model](../../implementation/context/terminology-data-model.md).

### Authoritative storage and bundle exchange {#the-terms-store-is-the-truth-a-bundle-is-how-it-travels}

Terminology is authored content. A person decides what is do-not-translate and
what the preferred wording is, and those decisions are kept in the project's
terms store in the user's workspace ([the context store and graph](context-store-and-graph.md)),
where every checkout, branch and worktree of the project reads them. Every read
asks that store (the terminology gate, `kapi terms lookup`, retrieval, the
governing fingerprint), and every write goes there: a `term` operation through
`kapi apply` writes the store and records a context operation
([Context operations](context-operations.md)).

A terms bundle (`kind: "kapi-terms"`) serializes the store as JSON.
`kapi terms export` writes one and `kapi store import` reads one, by default
`.kapi/terms.json`. A project has exactly one set of terms, so one conventional
path suffices, where the content memory has a bundle per surface
([Content memory](content-memory.md)). The recipe names no terms file; a profile may
bind a standalone store by name with `termstore:`. A project whose terms tables
are empty enforces nothing, and a checkout carrying a bundle beside an empty
store prints a notice naming `kapi store import`. A bundle governs only after a
person imports it.

### Terms decided on a server {#terms-decided-on-a-server}

Terminology is often decided where the reviewers work. A connected project syncs
its concepts with the server in both directions, against a baseline recorded at
the last pull:

- **Pull** writes the server's concepts and relations into the project's terms
  store and drops the ones the server withdrew since the baseline. When anything
  arrived, it records a context observation whose actor is the server's
  workspace, so `kapi context log` tells the arrival apart from local work.
- **Push** reconciles local edits against the baseline. Ordinary edits
  (definitions, notes, proposed terms, ungoverned relations) apply directly.
  Governed edits travel as one change set on the reviewed path: a term made
  forbidden or preferred, a forbidden status removed, a `replaced-by` relation, a
  concept deleted.

What counts as governed is the classification below: a transition to
*forbidden* or *preferred*, or away from *forbidden*. A term resting at either
status therefore carries the evidence that a reviewer approved it.

### Tiered lookup and the one matcher {#tiered-lookup-and-the-one-matcher}

A single-term lookup returns matches from the first tier with an eligible
result: **exact** (the term or a declared form, optionally case sensitive),
**normalized** (NFC, case-folded, whitespace-normalized) and **fuzzy**
(Levenshtein over code points). Concept, domain, status and validity filters
apply before a tier is chosen, and a project view supplies the eligible concept
ids. Search, which backs the terms browser, uses a ranked full-text index.

Scanning a passage (*which declared terms does this text use*) goes through
`check.TermMatcher`, the single definition of what it means for a text to use a
term. The word-rule check, the do-not-translate check and the occurrence index
all use it, so a word is a hit for the whole gate or for none of it. Its rules:

- a term matches under its text and every declared form;
- word boundaries are Unicode-aware, an underscore continues a word, scripts
  written without word separators take no boundary rule, and a multi-word term
  matches across any whitespace;
- placeholders are syntax, so `{vessel}` holds no term;
- where two declared terms cover the same characters, the longer one is
  reported and the shorter suppressed: a project that declared `mooring_id` a
  concept has said those characters are not a use of `mooring`.

`term-check` reads the two sides of a translation differently. The source side
looks for the rule's term by whole word (and, for English, its regular
inflections), and reads program syntax such as inline code and command lines as
syntax, because code keeps its words in a translation. The target side is
satisfied by containment of the preferred rendering, an accepted term, or a
declared form, which keeps compounds such as *kaiplassene* working. The rules
for each side, and how a character reference in HTML is read, are in the
[data model note](../../implementation/context/terminology-data-model.md#matching-a-text).

### Locating declared terms: one pass, two sources {#locating-declared-terms-one-pass-two-sources}

A term is declared in one of two places. The store holds the concepts people
decided for the project. A caller holds rules of its own: a tool's
`term_rules:`, a bound starter pack's terms, and the rules established across
the workspace. Two separate queries could give two answers about one word.

`terms.Locate` queries both at once. It matches the caller's rule sets and the
store's concepts, and returns **occurrences**: the matched text, the
declaration that applies, the concept it denotes, and an anchor into the
block's runs. Store matches are deduped
across candidate languages, because a term recorded in both `en-GB` and `en` is
one decision.

An occurrence is a **use**, not a verdict. The pass reports every declared term
it finds, preferred ones included; the consuming gate decides which uses are
violations. The word-rule gate objects to a competitor's name, a forbidden term
and a retired one, and presents them through the mapping every check surface
shares, under the `terms` analyzer (rule `terms.vocabulary`). A
finding whose rule the store did not declare names its source in
`metadata.from`. A rule set marked as suggested (candidates nobody has kept;
[Context operations](context-operations.md)) reports every hit and fails none.

### The terms gate {#the-terms-gate}

A translation is held to two sources of term rules. The first is the terms bound
where its source sits: the project's store, or the `termstore:` of the profile
governing the point, read as rules for the language. The second is the
`term_rules:` the recipe declares, on flow steps and in tool presets. The gate
merges the two, a recipe rule replacing the stored rule for the same term, and
the step that drafts receives the
recipe's list, so the gate holds the draft to the rules the model was told.

Every surface that checks terminology uses the merged set: the ship gate, the
loop checks behind `kapi status` and `kapi up`, `kapi check` with a target, and
the commit check of the change service
([Agent surfaces: MCP and skills](../surfaces/agent-surfaces.md#governance-at-commit)), which refuses
an edit only for a failing violation the edit introduces. A push carries the
recipe's rules as a recipe-owned setting ([the project model](project-model.md)), and the
server merges them with its own concepts in the same way.

### Terms in generation {#terms-in-generation}

Terminology governs generation by two routes of different strength:

- A string a recipe or `--dnt` names is **masked**: the translate step replaces
  it with a sentinel before the model sees the text and restores it afterwards.
  A masked run translates one block per call, because a per-span sentinel
  cannot be tracked across a batched generation.
- A concept the store marks do-not-translate is **instructed and checked**: the
  prompt names it as a term to keep, and `term-check` fails a target that does
  not keep it verbatim. Concepts are instructed rather than masked so that a
  store holding a few product names does not pin every run to one block per call.

Rules that name a replacement are rendered as the renderings to use, scoped to
the text of the call. Both projections enter the context fingerprint
([Freshness and the composite ref](freshness.md)), so marking a concept do-not-translate makes the
content it governs stale.

### Span facts: terms, entities and roles {#span-facts-terms-entities-and-roles}

A located term is a **span fact**: an overlay on the block's runs
([the content model](../foundations/content-model.md)), stand-off from the text and
carried to the target by alignment. So is a named entity, and so is a
no-translate mark on a run. Terms never take a point. Governance resolves at
the block's point
([Coordinates and governance](coordinates-and-governance.md#three-levels-point-span-facts-governance)),
and its rules may
target span facts: a product name kept verbatim, a do-not-translate term kept as
written.

The model carries **role** and **language** overlays beside these: a span
marked as a product name, a quotation, legal text, a citation or code, and a
span in another language. A governance rule may then target a role ("product
names are never translated", "legal text stays verbatim"), and a check applies a
span's own language rules. A do-not-translate concept is the terms-store way of
declaring one such fact for every text that uses the term; a role overlay
declares it for one span, wherever its words come from.

The rule that targets them is a `keep_span` constraint on the voice profile
([Voice profiles](voice-profiles.md#voice-constraints-and-point-constraints)).

### Annotations {#annotations}

Three annotation types carry terms on a block, each as an overlay span whose
range is a run anchor, so an interface highlights without re-detecting
boundaries. `terms.Locate` converts a lookup's character range to an anchor once,
so two callers cannot convert it differently.

- **`term`**: a matched term with its concept id, target options, status, score
  and match type.
- **`term-candidate`**: a proposed term not yet in the store, for a reviewer to
  accept, reject or defer.
- **`entity`**: a named entity, with an optional do-not-translate flag.
  Entities feed content-memory generalization ([Content memory](content-memory.md)),
  redaction ([Redaction and clearance](redaction.md)), formatting hints and term-candidate
  discovery.

### Relations, validity and status {#relations-validity-and-status}

The store persists typed, directed relations between concepts from a
SKOS-aligned vocabulary (broader and narrower, part-of, related, replaced-by,
use-instead, exact and close match, competitor). A write is rejected unless the
type is known and both concepts exist. Relations give the interfaces a graph to
browse without a separate graph database, and drive deprecation: a forbidden or
deprecated term redirects through *use-instead* or *replaced-by* to its
replacement.

A term and a relation each carry an optional half-open `[valid-from, valid-to)`
window plus free-form tags, and lookups take a scope (an instant plus tags). It
is the same temporal model a governing profile's window and the context graph's
edges use ([Coordinates and governance](coordinates-and-governance.md),
[The context store and graph](context-store-and-graph.md)), so *what applied then* reads the same
everywhere.

Status validation accepts any transition between known statuses and flags the
consequential ones. The framework classifies
transitions and leaves the review workflow to a layer above.

### Pipeline tools {#pipeline-tools}

The terminology tools are ordinary pipeline stages
([the tool system](../engine/tool-system.md)). `term-check`, `dnt-check`,
`term-extract` and `entity-extract` are registered; `term-lookup` and
`term-enforce` are library stages the runner appends behind any registered tool
whose schema requires a terms store. Each tool's behaviour is in the
[data model note](../../implementation/context/terminology-data-model.md#pipeline-tools).

<PipelineDiagram
  caption="Terms annotate the source before reuse and drafting, and validate the target afterwards."
  stages={[
    { label: "Source", sub: "binding", role: "io" },
    { label: "entity-extract", sub: "model/NER", role: "annotate" },
    { label: "term-lookup", role: "annotate" },
    { label: "recycle", sub: "memory", role: "translate" },
    { label: "translate", role: "translate" },
    { label: "term-check", role: "qa" },
    { label: "Sink", sub: "binding · optional", role: "io" },
  ]}
/>

### The command surface {#the-command-surface}

`kapi terms` carries `import`, `export`, `lookup`, `search`, `occurrences`,
`stats`, `expand`, `validate` and `list`. The store selector is **`--termstore`**,
because `--terms` is the boolean gate on `kapi exec dnt-check`; a test guards the
asymmetry with `--memory`. A profile binds a store by name with
`profiles.<name>.termstore`, never by path, and `terms` names contents, never a
store. `kapi terms occurrences` reads the occurrence index in the block cache
([the context store and graph](context-store-and-graph.md)).

## Consequences {#consequences}

- Terminology is a pipeline citizen, and its positions are run-anchored.
- One pass locates every declared term, so the gates that consume it cannot
  disagree about whether a word is in use.
- One gate merges the store and the recipe, so every surface holds a text to
  the same rules.
- One word list: a forbidden, competitor or retired term is decided once, in
  the store, and every check reads it there.
- Terms are span facts, so governance at a point can target them without a term
  ever acquiring a point of its own.

## See also {#see-also}

- [Coordinates and governance](coordinates-and-governance.md): where
  a terms store is bound.
- [The context store and graph](context-store-and-graph.md): where
  the store lives and how occurrence is indexed.
- [Voice profiles](voice-profiles.md): the `TermRule` shape and the
  voice files that carry terms.
- [Content memory](content-memory.md): term rules a fill is held to.
- [Content model](../foundations/content-model.md): overlays and
  annotations.

## Implementation notes {#implementation-notes}

- [Terminology data model](../../implementation/context/terminology-data-model.md): the structs, matching, the gate, the tools and the commands.
