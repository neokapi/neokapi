---
sidebar_position: 8
title: "Context retrieval"
description: What the by-location writing brief holds and when it carries notes, how the rules files are resolved, rendered, capped and refreshed, how coverage, suggestions and provenance are computed, and which tools each MCP tool set serves.
architecture: ../../architecture/context/retrieval.md
keywords: [context retrieval, writing brief, rules files, AGENTS.md, CLAUDE.md, coverage, suggestions, provenance, MCP tool sets, implementation note, neokapi]
---

# Context retrieval

Implements [Context retrieval](../../architecture/context/retrieval.md).

The AD states the primitives, their parity and their scope; this note states
what each answer holds.

## The writing brief {#the-writing-brief}

The Markdown response provides a writing brief:

- the **voice** in a sentence or two: its name, its description, and the tone
  and style fields the profile sets, with no line for a field it leaves unset,
  then its patterns, comment limits, examples and shared constraints
  (`profile.RenderVoiceBrief`);
- one list, **Say this, not that**, merging the terms that apply at the point, the
  rules established and widened to the workspace, and the terms of a starter
  pack bound as the voice at render time, keyed by the wording to use, so a rule
  held in two places is one line naming where it is held (`from`)
  (`host/contextrules.go`); storage keeps the three apart;
- **Keep as it is**: every rule the same terms store holds at another place of
  the project (a collection item's files) and not at this point, as the wording
  that stays correct here, with the places the rule holds at
  (`host/contextelsewhere.go`). A rename kept for `help/` gives the answer for
  `api/workspaces.md` the line `"Workspace" is correct here; do not rename it to
  "Space". That rename holds only in help/.` Silence at an out-of-scope point
  reads to an agent as permission, and an agent told to rename everywhere
  renames there. The wording kept is the rule's old wording only: the new
  name's own spelling variants (`Space-Admin` for `Space Admin`) are wrong
  everywhere and never listed. `kapi check` holds the same line: the new
  wording in a file where the old one is correct is a `terms.vocabulary`
  finding there, which fails unless the concept is advisory
  (`checkTerms.keepAt`);
- **Established notes**: the notes in prose a person kept that hold at the
  point, with the same scope and window matching as a suggested note. A note
  states no rule, so no store holds it. The answer takes it from the operation
  log ([Context operations](/contribute/architecture/context/context-operations#keeping-writes-through-the-existing-appliers)),
  and the rules files list it ([below](#rules-files));
- the suggestions under **Suggested, not yet established**, less any the list
  already states;
- a closing line naming `context_note` (and `kapi context note`), for recording what the reader observes
  while working.

Notes appear in the prose only when a person or an agent must act before relying
on the answer: a checkout whose context nobody has imported into the store, a voice or terms binding that
failed to load, a governance change since the last read, or a location a profile
claims, where the rules listed are the ones that hold and a rule held elsewhere
does not apply. The JSON
carries them as `attention`. Everything else, the point, the binding field, the

## Rules files {#rules-files}

The answer is also written where an agent reads it without asking
(`host/rulesfiles.go`). kapi resolves the answer at the project's default point
and at every place a collection item reads (one answer per distinct point), and
writes:

- the **root** file, `.kapi/rules.md`: the voice brief, the rules that hold
  at the default point, the **Notes a person kept** that hold there, one line
  per folder with rules of its own naming that folder's file, the `kapi check`
  line, and the `kapi context note` line for a name or word the file does not
  list;
- a **folder's** file, `.claude/rules/kapi-<slug>.md`, for each folder whose
  answer differs from the root's. It opens with a `paths:` frontmatter list
  holding one glob, `<folder>/**`, which is what makes Claude Code load the
  file when it reads a file in the folder and not elsewhere. The slug is the
  folder's path in lower case with every run of other characters made one
  hyphen; folders whose slugs collide take a suffix from a hash of the path.
  The file holds the rules the root does not state, its voice when it
  is not the root's, the **Keep as it is** lines (a root rule that does not hold
  there, and every rule held elsewhere), the notes a person kept that hold
  there and are absent from the root's file, the root's notes that do not hold
  there, and the `kapi check` line. A folder
  holding files at several points gets a heading per pattern, and a rule that
  holds at any of those points is written under its pattern and never also
  kept as it is under another: the folder's file has one entry for a
  wording. A folder whose
  file would repeat the nearest folder above it with rules of its own gets
  no file, because the folder above it scopes its file to every folder below
  it.

The files hold the rules an agent writing the source can break: rules in the
project's source languages that name a wording to avoid, a capitalised name, or
a name to leave untranslated. A target language's rules stay out, because kapi's
loop writes that language, and so does a term that only names a concept. A
pattern's examples are whole words; a pattern over the endings of one word
(`glossar(y|ies)`) shows none. Stored em dashes are written as a colon or a
comma.

The notes in prose come from the answer's **Established notes**: the notes a
person kept whose scope and window cover the point, resolved for the same point
as the rules beside them. A note whose evidence is in one campaign's pages is
written into that campaign folder's file. A note scoped to the project's
default point is written into the root's file. Each note is one line under **Notes a
person kept**, with its text as recorded. A folder's file also lists any root
note whose scope excludes the folder, under **The project's notes that do not
hold for these files**, in the same way that **Keep as it is** lists a root
rule. Notes with identical text are written as one line.

An instruction file is a privileged surface: every agent in the tree loads it
and acts on it. Only what applies is written there: the terms store, the
rules a person established or widened, the notes a person kept, and the voice.
A note an agent recorded stays a suggestion, listed by `kapi context <path>`
and in review, until a person keeps it. Stored text (a term, a note, the voice brief)
is written as plain lines: comment delimiters, code fences and a leading
heading marker are removed and each line is capped, so a stored value cannot
open a comment or read as an instruction of its own.

Each list is capped (the rules that rule a wording out first) with the command
that lists the rest, so a file stays short enough to load on every session.
Notes are listed newest first, by operation id. Operation ids are time-ordered
and identical on every machine that holds the log. Past the cap, the older
notes are omitted and counted on a line naming `kapi context <path>`, which
lists them all. The output is a pure function of the context and the recipe,
ordered by folder, rule and note, so a refresh with no change to either writes
identical bytes.

kapi owns these files as a whole (`core/agentrules`), and each carries the mark
`<!-- kapi:owned ... -->`. A folder left with no rules of its own has its file
deleted; a file in `.claude/rules/` without the mark is a person's and is left
alone. A person's `AGENTS.md` and `CLAUDE.md` at the root load the root file
with one import line, `@.kapi/rules.md`, which Claude Code and other agents
expand relative to the file that holds it. A `CLAUDE.md` that imports
`@AGENTS.md`, or is the same file, gets no line of its own. The rules files are
never content (`core/ignore` ignores `.kapi`, `AGENTS.md`, `CLAUDE.md` and
`.claude/rules/kapi-*.md`), so a collection globbing `**/*.md` does not read
them.

Two kinds of write touch them, and only one edits a file a person wrote:

- **Setting up** writes kapi's files, adds the import line to the root's
  `AGENTS.md` and `CLAUDE.md` (creating them when they do not exist), and
  takes out the delimited section (`<!-- kapi:rules -->` to
  `<!-- /kapi:rules -->`, or an older `<!-- kapi:voice -->` pointer) that
  earlier versions wrote inside `AGENTS.md` and `CLAUDE.md` files. A file that
  held nothing but that section is deleted. `kapi init`, `kapi connect`,
  `kapi context sync --files-only` and Kapi Desktop's Connect and **Write
  them now** set up, each run by a person.
- **Refreshing** writes kapi's files and nothing else. A project with a
  `.kapi/rules.md`, or a root file that still holds the old section, is
  refreshed whenever the rules in force change. A context call that writes a
  rule into a store, removes one, or keeps or drops a note (a keep, a drop, a
  choice, a widening, a reset, settling) refreshes when it ends. A review round
  refreshes once at its end, and `kapi context sync` and `kapi up` refresh
  after they run. `kapi store import` refreshes when it read a source or bound
  a voice, and an import that read nothing leaves the files as they are. Kapi
  Desktop's decisions go through the same host calls, and a voice saved there
  refreshes too. A refresh that finds the old section names the files that
  hold it and the command that moves it. A project with neither was set up
  without rules files, and no refresh creates them.
- A checkout that has not read the project's context is not refreshed. Its
  stores hold no concept, voice profile or recorded decision, and its log no
  context operation, as in a fresh clone before `kapi context sync`. Content
  memory does not count: it states no rule, and `kapi up` fills it from the
  committed translations alone. Such a checkout's answer would state none of
  the rules the committed files carry, so a refresh there would delete every
  folder's file (`App.holdsProjectContext`).
- A folder's file that no folder calls for any more is deleted only when the
  checkout's context is known to be complete (`App.contextComplete`): the
  project keeps its context on this machine, or the last sync reached the
  backend without an error and left nothing to pull. Otherwise the file stays,
  and the result names it as possibly stale (`maybe_stale`), with a warning
  to run `kapi context sync`.

The split keeps an unattended run, such as a nightly `kapi context sync` in
CI, inside the files kapi owns: the run can be checked by path, and a

## Coverage and suggestions {#coverage-and-suggestions}

Every response includes a `coverage` grade based on the kinds of context
available for that query:

| Primitive | What is counted |
| --- | --- |
| By location | applicable voice profile, terms, and established or workspace-wide rules |
| By content | matching terms and approved wording from earlier work |

Two or more kinds produce `covered`, one produces `thin`, and none produces
`empty`. The grade describes the response, not the whole project. Unreviewed
suggestions raise `empty` to `thin` but cannot produce `covered`.

Suggestions appear separately from established context in a `suggestions`
list. Each entry includes its status, rule or note, actor, session, evidence and
operation id. Contested entries also identify the conflicting operations in
`contested_by`. A term suggestion carries its `standing`, the evidence for and
against it as plain counts (sessions that recorded it, corrections toward it,
uses in content, merges that carried it), and the Markdown line ends with the
same counts: `seen in 3 sessions · merged in #412`. Standing is never reduced
to a score. Markdown renders these under **Suggested, not yet established**.

By-location queries resolve suggestions through `App.ContextRulesAt`, the same
function used by checks. By-content queries match the query against term forms,
replacements and note text. Agents can use earlier observations as context,
and only a person's signal establishes them as rules
([Context operations](/contribute/architecture/context/context-operations)).

Thin and empty by-location responses explain the available coverage and invite
observations about project names, spelling and writing style. If suggestions
are pending, the note reports their count and review status. By-content

## Provenance {#provenance}

Every response includes `provenance`: the project identity, workspace operation
log revision and projection freshness. These fields appear in JSON and in the
CLI's `--explain` output.

The identity distinguishes projects. The revision identifies the workspace
state used for the response. Reopening a project records a new operation only
if its registration changed, preserving the revision for unchanged context.

Projection freshness is checked against extraction stamps using file metadata,
with a hash comparison when the metadata changes. It requires no directory
walk. A stale projection means term usage counts may describe an earlier
version of the content files.

Provenance describes the current read. The separate freshness notice
([Freshness and the composite ref](/contribute/architecture/context/freshness)) reports changes since the previous read by that
process. Neither check updates the underlying content.

Before the first extraction, the projection is reported as stale and term usage

## Tool sets {#tool-sets}

MCP serves **tool sets** ([Agent surfaces: MCP and skills](/contribute/architecture/surfaces/agent-surfaces)), and the
writing set is the default: the two retrieval primitives with `context_read`,
the tool form of the by-location resource, then the context write tools and the
session read (`context_note`, `context_session_summary`,
[Context operations](/contribute/architecture/context/context-operations)), `check_file`, and the edit contract
(`read_blocks`, `apply_edits`, `describe_format`). The content, translation
and review sets carry the rest of the porcelain, with three registry tools that
have no porcelain equivalent (`translate`, `term-check`, `redact`). `kapi mcp
--all-tools` adds the full generated surface for debugging and power use.

**The tools that execute arbitrary commands and scripts are not part of that
flag.** *Show me every tool* and *let a caller run anything* are different classes
of decision, and bundling them means enabling the first silently grants the
second ([Execution trust](/contribute/architecture/engine/execution-trust)). They are not exposed over
MCP at all; `kapi exec` still runs them.

Cutting MCP exposure removes nothing from the CLI: `kapi exec <tool>` runs every

## Code map {#code-map}

Where the parts of [Context retrieval](/contribute/architecture/context/retrieval) are
in the code:

| Concept | Code |
| --- | --- |
| The by-location resolution | `KapiProject.ResolveGovernanceFor`, which returns the result of `KapiProject.TraceGovernance` |
| Writing the rules files | `host/rulesfiles.go`; the owned block and its `kapi:owned` marker are in `core/agentrules` |
| Keeping a registry tool from shadowing the primitives | `host/mcp_tools_curation_test.go` |
| An answer's scope | `host.ContextScope` |
| Suggestions at a point | `App.ContextRulesAt`, the function checks use |
| The atlas | `host.App.ContextAtlas` |
| The navigation questions | `core/contextnav`; a checkout assembles its sources in `host.App.ContextNavSources` |
| Voice, term rules and fingerprint on a hosted venue | `core/governing` |
| Impact over a recipe | `contextnav.RecipeImpact` |
