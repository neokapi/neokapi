---
sidebar_position: 8
title: "Context retrieval"
description: The contents of the by-location writing brief and when it includes notes, how the rules files are resolved, rendered, capped and refreshed, how coverage, suggestions and provenance are computed, and which tools each MCP tool set serves.
architecture: ../../architecture/context/retrieval.md
keywords: [context retrieval, writing brief, rules files, AGENTS.md, CLAUDE.md, coverage, suggestions, provenance, MCP tool sets, implementation note, neokapi]
---

# Context retrieval

Implements [Context retrieval](../../architecture/context/retrieval.md).

The AD describes the primitives, their parity and their scope. This note
describes the contents of each response.

## The writing brief {#the-writing-brief}

The Markdown response provides a writing brief:

- the **voice** in a sentence or two: its name, its description, and the tone
  and style fields the profile sets, with no line for a field it leaves unset.
  Then its patterns, comment limits, examples and shared constraints
  (`profile.RenderVoiceBrief`);
- one list, **Say this, not that**. It merges the terms that apply at the
  point, the rules established and widened to the workspace, and the terms of a
  starter pack bound as the voice at render time. The list is keyed by the
  wording to use. A rule stored in two places is one line that lists where it
  is stored (`from`) (`host/contextrules.go`). `not_as` has the [part of
  speech](../engine/grammar-rule.md#part-of-speech) of a wording to avoid. Storage keeps the three sources
  separate;
- **Keep as it is**: every rule in the same terms store that applies at another
  place of the project (a collection item's files) and not at this point. Each
  line gives the wording that stays correct here, and the places where the rule
  applies (`host/contextelsewhere.go`). For example, a rename kept for `help/`
  gives the response for `api/workspaces.md` the line `"Workspace" is correct here; do not rename it to
  "Space". That rename applies only in help/.` An agent reads silence at an
  out-of-scope point as permission, and an agent told to rename everywhere
  renames there too. The listed wording is only the rule's old wording. The new
  name's own spelling variants (`Space-Admin` for `Space Admin`) are wrong
  everywhere and never listed. `kapi check` applies the same line: the new
  wording in a file where the old one is correct is a `terms.vocabulary`
  finding there, which fails unless the concept is advisory
  (`checkTerms.keepAt`);
- **Established notes**: the prose notes that a person kept and that apply at
  the point, with the same scope and window matching as a suggested note. A note
  states no rule, so no store contains it. The response takes it from the
  operation log ([Context operations](/contribute/architecture/context/context-operations#keeping-writes-through-the-existing-appliers)),
  and the rules files list it ([below](#rules-files));
- the suggestions under **Suggested, not yet established**, except those the
  list already states;
- a closing line that points to `context_note` (and `kapi context note`), for
  recording what the reader observes while working.

Notes appear in the prose only when a person or an agent must act before
relying on the response. The cases are: a checkout whose context nobody has
imported into the store; a voice or terms binding that failed to load; a
governance change since the last read; or a location claimed by a profile,
where only the listed rules apply and a rule stored elsewhere does not apply.
The JSON contains them as `attention`. Everything else, the point, the binding field, the
scope, the provenance and every other note, is in the JSON and in `--explain`.

## Rules files {#rules-files}

kapi also writes the response to files that an agent reads without a call to
kapi (`host/rulesfiles.go`). kapi resolves the response at the project's default
point and at every place a collection item reads (one response per distinct
point), and writes these files:

- the **root** file, `.kapi/rules.md`. It contains the voice brief, the rules
  that apply at the default point, the **Notes a person kept** that apply
  there, one line for each folder with its own rules that points to that
  folder's file, the `kapi check` line, and the `kapi context note` line for a
  name or word the file does not list;
- a **folder's** file, `.claude/rules/kapi-<slug>.md`, for each folder whose
  response differs from the root's. It starts with a `paths:` frontmatter list
  that contains one glob, `<folder>/**`. This glob makes Claude Code load the
  file when it reads a file in the folder, and not elsewhere. The slug is the
  folder's path in lower case, with every run of other characters replaced by
  one hyphen. Folders whose slugs collide get a suffix from a hash of the path.
  The file contains:
  - the rules the root file does not state;
  - its voice, when it differs from the root's;
  - the **Keep as it is** lines (a root rule that does not apply there, and
    every rule stored elsewhere);
  - the notes a person kept that apply there and are absent from the root's
    file;
  - the root's notes that do not apply there;
  - the `kapi check` line.

  A folder with files at several points gets a heading per pattern. A rule that
  applies at any of those points is written under its pattern, and never also
  listed under **Keep as it is** under another pattern. The folder's file has
  one entry for each wording. A folder whose file would repeat the file of the
  nearest folder above it with its own rules gets no file, because the folder
  above scopes its file to every folder below it.

The files contain the rules that an agent writing the source can break: rules
in the project's source languages that give a wording to avoid, a capitalised
name, or a name to leave untranslated. A target language's rules are left out,
because kapi's loop writes that language. A term that only identifies a concept
is also left out. A pattern's examples are whole words. A pattern over the
endings of one word (`glossar(y|ies)`) shows no examples. Stored em dashes are
written as a colon or a comma.

The prose notes come from the response's **Established notes**: the notes a
person kept whose scope and window cover the point, resolved for the same point
as the rules beside them. A note whose evidence is in one campaign's pages is
written into that campaign folder's file. A note scoped to the project's default
point is written into the root's file. Each note is one line under **Notes a
person kept**, with its text as recorded. A folder's file also lists any root
note whose scope excludes the folder, under **The project's notes that do not
apply to these files**, in the same way that **Keep as it is** lists a root
rule. Notes with identical text are written as one line.

An instruction file is a privileged surface, because every agent in the tree
loads it and acts on it. Only content that applies is written there: the terms
store, the rules a person established or widened, the notes a person kept, and
the voice. A note that an agent recorded stays a suggestion until a person
keeps it. `kapi context <path>` and review list it. Stored text (a term, a note,
the voice brief) is written as plain lines. Comment delimiters, code fences and
a leading heading marker are removed, and each line has a length cap. A stored
value therefore cannot open a comment or read as a separate instruction.

Each list has a cap, with the rules that exclude a wording listed first. A line
gives the command that lists the rest, so a file stays short enough to load in
every session. Notes are listed newest first, by operation id. Operation ids are
time-ordered and identical on every machine that has the log. Past the cap, the
older notes are omitted and counted on a line that points to
`kapi context <path>`, which lists them all. The output is a pure function of
the context and `kapi.yaml`, ordered by folder, rule and note. A refresh with no
change to either therefore writes identical bytes.

kapi owns these files as a whole (`core/agentrules`), and each file contains the
mark `<!-- kapi:owned ... -->`. When a folder has no rules of its own any more,
its file is deleted. A file in `.claude/rules/` without the mark belongs to a
person and is left unchanged. A person's `AGENTS.md` and `CLAUDE.md` at the root
load the root file with one import line, `@.kapi/rules.md`. Claude Code and
other agents expand it relative to the file that contains it. A `CLAUDE.md` that
imports `@AGENTS.md`, or is the same file, gets no line of its own. The rules
files are never content (`core/ignore` ignores `.kapi`, `AGENTS.md`, `CLAUDE.md`
and `.claude/rules/kapi-*.md`), so a collection that globs `**/*.md` does not
read them.

Two kinds of write change these files. Only one of them edits a file a person
wrote:

- **Setting up** writes kapi's files and adds the import line to the root's
  `AGENTS.md` and `CLAUDE.md`, creating them when they do not exist. It also
  removes the delimited section (`<!-- kapi:rules -->` to
  `<!-- /kapi:rules -->`, or an older `<!-- kapi:voice -->` pointer) that
  earlier versions wrote inside `AGENTS.md` and `CLAUDE.md` files. A file that
  contained only that section is deleted. `kapi init`, `kapi connect`,
  `kapi context sync --files-only` and Kapi Desktop's Connect and **Write
  them now** run setup, each started by a person.
- **Refreshing** writes kapi's files and nothing else. A project with a
  `.kapi/rules.md`, or with a root file that still contains the old section, is
  refreshed whenever the rules in force change. A context call refreshes when it
  ends if it writes a rule into a store, removes one, or keeps or drops a note
  (a keep, a drop, a choice, a widening, a reset, settling). A review round
  refreshes once at its end. `kapi context sync`, `kapi up` and a `kapi pull`
  that read the context refresh after they run. `kapi store import` refreshes
  when it read a source, corrected a name to keep or bound a voice. An import that read nothing leaves the files unchanged. Kapi Desktop's
  decisions go through the same host calls, and saving a voice there also
  refreshes. A refresh that finds the old section reports the files that
  contain it and the command that moves it. A project with neither file was set
  up without rules files, and no refresh creates them.
- A checkout that has not read the project's context is not refreshed. Its
  stores contain no concept, voice profile or recorded decision, and its log
  contains no context operation, as in a fresh clone before
  `kapi context sync`. Content memory does not count, because it states no rule
  and `kapi up` fills it from the committed translations alone. The response
  for such a checkout would contain none of the rules in the committed files, so
  a refresh there would delete every folder's file (`App.holdsProjectContext`).
- A folder's file that no folder requires any more is deleted only when the
  checkout's context is known to be complete (`App.contextComplete`). That is
  the case when the project keeps its context on this machine, or when the last
  sync reached the backend without an error and left nothing to pull. Otherwise
  the file stays, and the result marks it as possibly stale (`maybe_stale`),
  with a warning to run `kapi context sync`.

The split keeps an unattended run, such as a nightly `kapi context sync` in
CI, inside the files kapi owns. The run can be checked by path, and a
hand-written file changes only when a person asks.

## Coverage and suggestions {#coverage-and-suggestions}

Every response includes a `coverage` grade based on the kinds of context
available for that query:

| Primitive | What is counted |
| --- | --- |
| By location | applicable voice profile, terms, and established or workspace-wide rules |
| By content | matching terms and approved wording from earlier work |

Two or more kinds produce `covered`, one produces `thin`, and none produces
`empty`. The grade describes the response and not the whole project.
Unreviewed suggestions raise `empty` to `thin` but cannot produce `covered`.

Suggestions appear in a separate `suggestions` list, apart from established
context. Each entry includes its status, rule or note, actor, session, evidence
and operation id. Contested entries also list the conflicting operations in
`contested_by`. A term suggestion includes its `standing`: the evidence for and
against it as plain counts (sessions that recorded it, corrections toward it,
uses in content, merges that included it). The Markdown line ends with the same
counts: `seen in 3 sessions · merged in #412`. Standing is never reduced to a
score. Markdown renders these entries under **Suggested, not yet established**.

By-location queries resolve suggestions through `App.ContextRulesAt`, the same
function that checks use. By-content queries match the query against term forms,
replacements and note text. Agents can use earlier observations as context.
Only a signal from a person establishes them as rules
([Context operations](/contribute/architecture/context/context-operations)).

Thin and empty by-location responses show the available coverage and prompt for
observations about project names, spelling and writing style. If suggestions
are pending, the note reports their count and review status. By-content
responses include this note only when the result is empty.

## Provenance {#provenance}

Every response includes `provenance`: the project identity, workspace operation
log revision and projection freshness. These fields appear in JSON and in the
CLI's `--explain` output.

The identity distinguishes projects. The revision identifies the workspace
state used for the response. Reopening a project records a new operation only
if its registration changed, so the revision stays the same for unchanged
context.

Projection freshness is checked against extraction stamps using file metadata,
with a hash comparison when the metadata changes. It requires no directory
walk. A stale projection means term usage counts may describe an earlier
version of the content files.

Provenance describes the current read. The separate freshness notice
([Freshness and the composite ref](/contribute/architecture/context/freshness))
reports changes since the previous read by that process. Neither check updates
the underlying content.

Before the first extraction, the projection is reported as stale and term usage
counts are empty. Voice and terminology guidance remain available.

## Tool sets {#tool-sets}

MCP serves **tool sets** ([Agent surfaces: MCP and skills](/contribute/architecture/surfaces/agent-surfaces)).
The writing set is the default. It contains the two retrieval primitives with
`context_read`, the tool form of the by-location resource. It also contains the
context write tools and the session read (`context_note`,
`context_session_summary`,
[Context operations](/contribute/architecture/context/context-operations)),
`check_file`, and the edit contract (`read_blocks`, `apply_edits`,
`describe_format`). The content, translation and review sets contain the rest of
the porcelain, with three registry tools that have no porcelain equivalent
(`translate`, `term-check`, `redact`). `kapi mcp --all-tools` adds the full
generated surface for debugging and power use.

**That flag does not include the tools that execute arbitrary commands and
scripts.** *Show me every tool* and *let a caller run anything* are different
classes of decision. If they were bundled, enabling the first would silently
grant the second ([Execution trust](/contribute/architecture/engine/execution-trust)).
These tools are not exposed over MCP at all. `kapi exec` still runs them.

Cutting MCP exposure removes nothing from the CLI: `kapi exec <tool>` runs every
registry tool regardless.

## Code map {#code-map}

This table lists where the parts of [Context retrieval](/contribute/architecture/context/retrieval)
are in the code:

| Concept | Code |
| --- | --- |
| The by-location resolution | `KapiProject.ResolveGovernanceFor`, which returns the result of `KapiProject.TraceGovernance` |
| Writing the rules files | `host/rulesfiles.go`; the owned block and its `kapi:owned` marker are in `core/agentrules` |
| Keeping a registry tool from shadowing the primitives | `host/mcp_tools_curation_test.go` |
| The scope of a response | `host.ContextScope` |
| Suggestions at a point | `App.ContextRulesAt`, the function checks use |
| The atlas | `host.App.ContextAtlas` |
| The navigation questions | `core/contextnav`; a checkout assembles its sources in `host.App.ContextNavSources` |
| Voice, term rules and fingerprint on a server | `core/governing` |
| Impact over a `kapi.yaml` | `contextnav.RecipeImpact` |
