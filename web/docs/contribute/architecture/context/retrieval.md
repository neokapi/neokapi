---
id: retrieval
sidebar_position: 6
title: "Context retrieval"
description: "Architecture decision: a project's context is retrieved through two primitives, by location and by content, offered identically on the CLI and over MCP, with the rendering a property of the address and the scope stated on every answer. The atlas reads the whole context at once, rules files carry the by-location answer to agents that call nothing, and six navigation questions (neighbours, similar, map summary, explain, decision context, impact) walk the context graph."
keywords: [context retrieval, kapi context, context search, MCP, resources, rules files, atlas, navigation, neighbours, project map, explain, impact, staleness, scope, neokapi, architecture decision]
---

# Context retrieval

## Summary {#summary}

A project's context is retrieved through **two primitives, offered
identically on the CLI and over MCP**:

| Shape | Question | CLI | MCP |
| --- | --- | --- | --- |
| **By location** | *what applies here?* | `kapi context <path>` | `context_read` tool, or the `context://<path>` resource |
| **By content** | *what do we know about this?* | `kapi context search <query>` | `context_search` tool |

Every asset-shaped lookup folds into one of the two. There is no retrieval
command per store, because *which store holds the answer* is an implementation
detail a caller never has to know. The MCP tools and resources wrap the same
host functions the CLI verbs call, and tests assert the two agree.

Three further surfaces sit beside the primitives. The **rules files** carry the
by-location answer into the `AGENTS.md` and `CLAUDE.md` an agent loads before it
reads anything. The **atlas** (`kapi context atlas`, the desktop's Explore view)
reads the whole context at once. **Navigation** walks the context graph
([the context store and graph](context-store-and-graph.md#the-context-graph-is-the-logical-model))
from one thing to the things related to it.

## Context {#context}

A caller has a question, not a store. The assistant asking *what applies here*,
the check asking *does this rule fire* and the engine asking *may this approved
wording be reused* ask one question from three places.

Store-shaped retrieval makes the caller know where the answer lives before
asking, and it returns **partial answers that read as whole ones**: a command
that renders a voice profile's own word rules visibly contains terminology,
while the project's terms store goes unread. A caller writing against that
output has terminology it did not get.

The same pressure applies across surfaces. The agent skill drives the CLI, so
the surface the skill teaches and the surface an agent uses over MCP must be
the same surface.

## Decision {#decision}

### One question, two shapes {#one-question-two-shapes}

**By location** answers *what applies here*: the point the location resolves
to, the voice profile that applies, its rendered guidance, the terms bound at
that point, the suggestions nobody has decided on, and the governance windows
around them. It resolves through `ResolveGovernanceFor`
([Coordinates and governance](coordinates-and-governance.md)), the seam a run, a check and a
push resolve through, so the voice a writer reads for a file is the voice a run
applies to it.

**By content** answers *what do we know about this*: one query over every store
the scope holds (terms and concepts, content memory, profile examples), with
results grouped by kind and ranked within each group, because a term match and
a memory match are not comparable scores. Each term carries how often the
extracted content uses it, read from the graph's `uses_term` edges
([the context store and graph](context-store-and-graph.md)), labelled as of the last extraction.

The content memory is recycled by the loop and never offered as *search for
prior translations*. What by-content serves from it is **precedent**: how this
project has said this before, for a caller writing source content.

### Two address forms, one rendering property {#two-address-forms-one-rendering-property}

The by-location primitive has two addresses, because an ad-hoc caller has no
path to resolve:

```
context://{+path}{?format}          what applies at this location
context://profile/{name}{?format}   what a named profile holds
```

The CLI mirrors them as `kapi context <path>` and `kapi context --profile
<name>`; `--comments` answers for the point a file's comments sit at. The MCP
server publishes the resource templates `context-at-location` and
`context-for-profile`. A name no recipe declares falls back to a voice profile
of that name, so the by-name address works outside a project.

By location names something that exists, so it is a **resource**; by content
takes a query, so it is a tool. A resource is addressed, which makes the
rendering a property of the address rather than a second tool: **prose for a
model** (`text/markdown`) or **structured for a program**
(`application/json`), chosen by `?format=json` on the wire and `--json` on the
CLI. `--explain` adds how the answer was reached (the point, the binding, the
project, the revision and the notes). A format nobody recognises is an error.

### The writing brief {#the-prose-is-the-task}

The Markdown answer is a writing brief: the voice in a sentence or two, one
**Say this, not that** list merging every word rule that holds at the point
wherever it is stored, **Keep as it is** lines for rules that hold elsewhere in
the project and not here, the notes a person kept, the suggestions not yet
established, and a closing line naming `context_note`. A rule scoped to one
folder is stated as *correct here* at every other point, because silence at an
out-of-scope point reads to an agent as permission. Notes that need action
before the answer can be relied on (an unimported checkout, a binding that
failed to load, a governance change since the last read) appear in the prose;
everything else is in the JSON and `--explain`. The full contents are in
[Note: Context retrieval](../../implementation/context/context-retrieval.md#the-writing-brief).

### Rules files {#rules-files}

The by-location answer is also written where an agent reads it without asking.
kapi resolves the answer at the project's default point
and at every point a collection item reads, and writes `.kapi/rules.md` for the
root and `.claude/rules/kapi-<slug>.md`, scoped by a `paths:` glob, for each
folder whose answer differs. A person's root `AGENTS.md` and `CLAUDE.md` load
the root file with one import line, `@.kapi/rules.md`. kapi owns these files
whole (marked `kapi:owned`), and they are never content.

The files hold only what applies: the terms store, the rules a person
established or widened, the notes a person kept, and the voice, in the
project's source languages. An agent's unconfirmed suggestion stays out. Stored
text is written as plain capped lines, so a stored value cannot read as an
instruction of its own. The output is a pure function of the context and the
recipe, so a refresh with no change writes identical bytes.

**Setting up** (`kapi init`, `kapi connect`, `kapi context sync --files-only`,
the desktop's Connect) writes kapi's files and adds the import line, each run
by a person. **Refreshing** writes kapi's files and nothing else, whenever the
rules in force change. An unattended run therefore touches only files kapi
owns. The rendering, caps and refresh triggers are in
[Note: Context retrieval](../../implementation/context/context-retrieval.md#rules-files).

### What folds in, and what does not {#what-folds-in-and-what-does-not}

The fold is on the **MCP surface**: an agent gets the two primitives and no
voice-guide, term-lookup or memory-search tool, and a curation test keeps a
registry tool from shadowing them.
MCP serves tool sets ([Agent surfaces: MCP and skills](../surfaces/agent-surfaces.md)), and the
writing set is the default. `kapi mcp --all-tools` adds the generated surface
for debugging; the tools that run arbitrary commands are never exposed over MCP
([Execution trust](../engine/execution-trust.md)).

**The CLI keeps its per-store verbs** (`kapi voice show`, `kapi terms lookup`,
`kapi memory lookup`), which answer *what does this store hold* for a person who
opened a store on purpose. The skill teaches `kapi context`. Management verbs
(import, export, audit) operate on a store and are not retrieval.

### Scope, coverage and provenance {#scope-coverage-and-provenance}

The same call returns less at a narrower scope and says so. Every answer
carries a `scope`:

| Scope | What stands behind the answer |
| --- | --- |
| `project` | the local project's stores |
| `workspace` | a connected concept graph, with relations, revisions and market scoping |
| `profile` | one voice profile and nothing else: the by-name answer |

A caller must be able to tell *this project holds no answer* from *this scope
cannot hold one*. Every answer also carries a `coverage` grade (`covered`,
`thin` or `empty`, by how many kinds of context it found), its `suggestions`
apart from established context, and `provenance`: the project identity, the
operation log's revision and whether the projection is fresh. Suggestions are
resolved by the same function checks use, and only a person's
signal establishes one ([Context operations](context-operations.md)). The grading and
fields are in
[Note: Context retrieval](../../implementation/context/context-retrieval.md#coverage-and-suggestions).

### Every answer reports its own freshness {#every-answer-reports-its-own-freshness}

The first of an answer's notes reports whether the governing context, the
terms or the decisions changed since this process last read them, compared
against the ref held on disk ([Freshness and the composite ref](freshness.md)), so a retrieval costs
no round trip. It reports and never resolves; `kapi check --ship` is the
enforcing half. A closed governance window is reported as a note, and each
rule's own window is evaluated at the answer's instant, so an answer contains
the rules a check would apply at that instant
([Context operations](context-operations.md#a-rule-holds-for-a-window-of-time)).

### The atlas reads the whole context {#the-atlas-reads-the-whole-context}

`kapi context atlas` returns one document holding
every context record of a project, or of the workspace with
`--all-projects`: each record at its point on the project's axes, with the
statuses it has held over time, the events that moved it, the places a geo axis
holds, and, unless `--no-content`, the coverage cells. The desktop's Explore
view draws it on the axes, over time and on a map. Where the primitives answer
for one point or one query, the atlas answers *what is there, where and when*.
The document is specified in
[Note: Context atlas](../../implementation/context/context-atlas.md).

### Navigating the graph {#navigating-the-graph}

The primitives answer at a point and the atlas answers for everything. Six
questions walk the graph between them, each starting at a node of the logical
model:

| Question | Starts at | Answers | Owning AD |
| --- | --- | --- | --- |
| **neighbours** | any node | its typed one-hop links, one shelf per relation with a count and a page: a block's text in each language, terms, collection, point, decisions, previous versions and neighbours in its file; a term's blocks, points, the terms used beside it, the decisions on its blocks and who decided on its rules; a point's collections and voice; a voice's points, rules, findings, revisions and suggestions; a decision's block and person; a person's decisions | [The context store and graph](context-store-and-graph.md) |
| **similar** | a block | the blocks like it: the same kind at the same point, the same terms, or similar wording | [The context store and graph](context-store-and-graph.md) |
| **map summary** | the project, or one point | block counts and health per point, then per file or per kind within a point | [Block state and the decision record](block-state-and-decisions.md#stale-and-rejected-blocks-are-work) |
| **explain** | a block | per aspect (voice, terms, constraints, span rules), the resolution layers checked, the binding that won, and its validity window | [Coordinates and governance](coordinates-and-governance.md#three-levels-point-span-facts-governance) |
| **decision context** | a decision | the context at the decision's instant, reconstructed from the operation log, and what differs now | [Block state and the decision record](block-state-and-decisions.md#decision-context) |
| **impact** | a proposed change | the points and governance that change, the approvals that go stale, and the cost | [Freshness and the composite ref](freshness.md#impact-freshness-before-a-change) |

Each question is written once, in the framework's `contextnav` package, against
narrow read
interfaces: the block store's catalog (counts and pages by collection, file and
kind), its text index, the context graph, the decision ledger, and where each
collection sits. A local project assembles those sources over its own stores, a
hosted venue over its stores, and both ask
the same functions, so the venues answer alike. The parity rule of the
primitives holds: the CLI verb (`kapi context neighbours`, `similar`, `map`,
`impact`, `explain`, `decision`), the MCP tool (`context_neighbours`,
`context_similar`, `context_map`, `context_impact`, `context_explain`,
`context_decision`, served in the `explore` tool set) and a venue's route
wrap one function, and the face parity record pins them to one answer.
Explain also reads the resolution trace, and the decision context reads a
history source that reconstructs the governing context at an instant.

A hosted venue traces over the governance document its project's newest
admitted governance write holds
([the context store and graph](context-store-and-graph.md#hosted-venue-governance)) and
reconstructs from the project's operation log it holds. It resolves the voice,
the term rules and the fingerprint, and evaluates impact, through the same
framework functions a checkout uses, so both venues compute one
fingerprint for one project. Without the document a venue traces nothing.
Without the log it neither reconstructs a decision's context nor evaluates a
move or a voice change. Each answer says what it could not do.

Every question reads and writes nothing, and each reads a bounded amount: a
count and a page of a relation, never the whole of it. A shelf the venue can
only bound says so (`floor`), and a measure the venue cannot answer is named in
the answer rather than reported as zero. Similar wording is an approximate
match. A person starts it to look around, and no run decides on it.

Explain extends `--explain`, which reports the point and the binding, into a
trace per aspect. The trace is the one resolution every run takes:
`ResolveGovernanceFor` returns the trace's result, so the layers an answer
lists are the layers a run walked. A block resolves through its file until
block-level points exist (#4053). The constraints aspect lists every recipe
key that sets a length or modality constraint at the point, coarsest first,
and the constraint they layer to: no single layer wins, because each finer key
overrides only the fields it sets. Span rules are the `keep_span`
constraints of the voice profile that governs, so their aspect walks the
voice's layers. Its note names that profile; the answer does not read the
profile, so it names no binding of its own.

The decision context folds each input of the governance fingerprint as of the
decision's instant: the point, with every profile's window applied at that
instant, which also gives the constraint in force there; the voice profile at
the revision the log had recorded by then; and the terms the log had written
by then. It folds them into a fingerprint with the
function every producer stamps with, and reports whether the result matches the
fingerprint the decision recorded. A reconstruction that differs names what it
read as it is now, such as the recipe, whose history is in version control.

#### Lenses {#lenses}

The map summary lays the project out by place. A lens lays it out by one other
kind of node, within the same axis filters a slice of the map takes, and each
tile opens that node's page:

| Lens | Tiles | Sized by | Shaded by |
| --- | --- | --- | --- |
| **terms** | concepts, grouped by status (approved, suggested, forbidden, never translate) | the blocks that use the concept | the blocks that break the term, and the open suggestions on its rules |
| **voices** | voice profiles | the blocks of the files each governs, resolved per file | the check findings and failing tone rules in those files, and the open suggestions seen there |
| **people** | people, and agents and tools, grouped by kind | the decisions each recorded | the reviews waiting on them, and the suggestions they recorded |
| **time** | the days or weeks of a strip | the operations on each: decisions, rule changes, suggestions, checks and pushes | the kind of each operation |

A lens is one function beside the map summary (`contextnav.LensSummaryOf`),
read through the CLI (`kapi context map --lens`), the MCP tool `context_lens`
and a venue's route. It reads grouped tallies a venue answers from its indexes:
the uses_term edges per concept, the decision ledger per person or day, the
check tally per file, the pushes per day, and the project's context operations.
A filter narrows each tally to the files the slice holds; an operation sits
within the filters when its evidence names one of those files. A measure the
venue cannot answer, such as the check findings of a checkout that keeps no
check per file, is named in `unavailable`.

A voice's page lists the points it governs, its rules (tone and style
measures, pattern rules and constraints), the files with findings, the
revisions the operation log recorded for it, and the open suggestions seen in
its content.

Each question is specified against the logical model rather than a
table, so it holds whatever the graph's storage becomes. The mapping onto the
stores is in
[Note: Context graph](../../implementation/context/context-graph.md#navigation-over-the-graph).

## Consequences {#consequences}

- **The skill and the MCP client learn the same model**, and parity is a test:
  the CLI verb, the MCP resource body and its JSON are pinned to one rendering,
  and a snapshot test locks the tool names and addresses.
- **Callers need no map of the stores.** Where an answer is stored is free to
  change.
- **A stale answer is visible to the caller holding it.**
- **Empty and partial answers say so**, with the scope and what was
  unreachable.
- **The rules reach an agent that never calls a tool.** A comparison of the
  same rules delivered through retrieval and through a rules file found the file
  broke fewer rules at a quarter of the input; `kapi check` stays the gate.
- **The rules files are committed output.** A review that keeps a rule produces
  a diff a reviewer reads.
- **The by-location primitive resolves to the file.** A content item's own
  `channel:` is the finest declared point, so one file can answer differently
  from its neighbours.
- **An address is a contract.** A caller writes `context://` into its own
  prompts and configuration, so the URIs may be added to and never renamed or
  dropped without an explicit decision.

:::note[Decided, not yet built]
Points resolve down to the block, so the by-location answer and explain can
answer for a block within a file. Tracked in #4053.
:::

## See also {#see-also}

- [Coordinates and governance](coordinates-and-governance.md): the
  resolution the by-location answer renders.
- [The context store and graph](context-store-and-graph.md): the
  graph these primitives and navigation read.
- [Freshness and the composite ref](freshness.md): the staleness
  note and the enforcing gate.
- [Agent Skills](../surfaces/agent-surfaces.md): the skill that
  drives these verbs.
- [MCP reference](/reference/mcp): the served tool and resource list.

## Implementation notes {#implementation-notes}

- [Context retrieval](../../implementation/context/context-retrieval.md): the brief, the rules files, coverage and tool sets.
- [Context atlas](../../implementation/context/context-atlas.md): the atlas document, field by field.
- [Context graph](../../implementation/context/context-graph.md#navigation-over-the-graph): how the navigation questions map onto the stores.
