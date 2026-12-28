---
id: retrieval
sidebar_position: 6
title: "Context retrieval"
description: "Architecture decision: a project's context is retrieved through two primitives, by location and by content. The CLI and MCP offer them identically. The rendering is a property of the address, and every result states its scope. The atlas reads the whole context at once. Rules files deliver the by-location result to agents that call no tools. Six navigation queries (neighbours, similar, map summary, explain, decision context, impact) traverse the context graph."
keywords: [context retrieval, kapi context, context search, MCP, resources, rules files, atlas, navigation, neighbours, project map, explain, impact, staleness, scope, neokapi, architecture decision]
---

# Context retrieval

## Summary {#summary}

A project's context is retrieved through **two primitives. The CLI and MCP
offer them identically**:

| Shape | Question | CLI | MCP |
| --- | --- | --- | --- |
| **By location** | *what applies here?* | `kapi context <path>` | `context_read` tool, or the `context://<path>` resource |
| **By content** | *what do we know about this?* | `kapi context search <query>` | `context_search` tool |

Every lookup of a context asset uses one of the two. There is no retrieval
command per store, because the store that contains the result is an
implementation detail that no caller needs. The MCP tools and resources wrap the
same host functions that the CLI commands call, and tests assert that both
return the same result.

Three more surfaces exist beside the primitives. The **rules files** put the
by-location result into the `AGENTS.md` and `CLAUDE.md` that an agent loads
before it reads anything. The **atlas** (`kapi context atlas`, the desktop's
Explore view) reads the whole context at once. **Navigation** traverses the
context graph
([the context store and graph](context-store-and-graph.md#the-context-graph-is-the-logical-model))
from one node to the nodes related to it.

## Context {#context}

A caller starts with a question, and any of the stores can have the result. An
assistant looks for what applies here. A check tests whether a rule matches. The
engine checks whether approved wording may be reused. All three need the same
information.

With store-based retrieval, the caller must select the right store before it can
look anything up. It also returns **partial results that look complete**. For
example, a command that renders a voice profile's own word rules shows
terminology, but it does not read the project's terms store. A caller that
writes from that output is missing terminology, and the output does not show
this.

The same problem applies across surfaces. The agent skill uses the CLI, so the
surface that the skill teaches and the surface an agent uses over MCP must be
the same.

## Decision {#decision}

### The two primitives {#one-question-two-shapes}

**By location** returns what applies at a location:

- the point that the location resolves to;
- the voice profile that applies, and its rendered guidance;
- the terms bound at that point;
- the suggestions that nobody has decided on;
- the governance windows around them.

It resolves through `ResolveGovernanceFor`
([Coordinates and governance](coordinates-and-governance.md)). A run, a check
and a push resolve through the same function. The voice that a writer reads
for a file is therefore the voice that a run applies to it.

**By content** returns what the project has on a query. It runs one query over
every store in the scope: terms and concepts, content memory, and profile
examples. Results are grouped by kind and ranked within each group, because a
term match score and a memory match score cannot be compared. Each term
includes how often the extracted content uses it, read from the graph's
`uses_term` edges
([the context store and graph](context-store-and-graph.md)). The count is
labelled with the time of the last extraction.

The loop recycles the content memory. By-content search does not look there for
prior translations. From the content memory, by-content returns
**precedent**: how this project has phrased something before, for a caller
that writes source content.

### Addresses and rendering {#two-address-forms-one-rendering-property}

The by-location primitive has two address forms, because an ad-hoc caller has
no path to resolve:

```
context://{+path}{?format}          what applies at this location
context://profile/{name}{?format}   what a named profile holds
```

The CLI equivalents are `kapi context <path>` and
`kapi context --profile <name>`. `--comments` returns the result for the
point where a file's comments are. The MCP server publishes the resource
templates `context-at-location` and `context-for-profile`. If no `kapi.yaml`
declares the name, kapi falls back to a voice profile with that name, so the
by-name address works outside a project.

By location refers to something that exists, so it is a **resource**. By
content takes a query, so it is a tool. A resource has an address. The
rendering is therefore a property of the address, and no second tool is
needed. The rendering is either **prose for a model** (`text/markdown`) or
**structured data for a program** (`application/json`). `?format=json`
selects it on the wire, and `--json` on the CLI. `--explain` adds how the
result was computed: the point, the binding, the project, the revision and the
notes. An unrecognised format is an error.

### The writing brief {#the-prose-is-the-task}

The Markdown result is a writing brief. It contains:

- the voice in a sentence or two;
- one **Say this, not that** list that merges every word rule that applies at
  the point, wherever the rule is stored;
- **Keep as it is** lines for rules that apply elsewhere in the project but
  not here;
- the notes a person kept;
- the suggestions that are not yet established;
- a closing line that mentions `context_note`.

A rule scoped to one folder is shown as *correct here* at every other point.
Without that line, an agent would read the missing rule as permission. Notes
that need action before the result is reliable appear in the prose: an
unimported checkout, a binding that failed to load, or a governance change
since the last read. All other notes are in the JSON and in `--explain`. The
full contents are in
[Note: Context retrieval](../../implementation/context/context-retrieval.md#the-writing-brief).

### Rules files {#rules-files}

kapi also writes the by-location result to files that an agent reads without
calling a tool. kapi resolves the result at the project's default point and at
every point that a collection item reads. It writes `.kapi/rules.md` for the
root. For each folder with a different result, it writes
`.claude/rules/kapi-<slug>.md`, scoped by a `paths:` glob. A person's root
`AGENTS.md` and `CLAUDE.md` load the root file with one import line,
`@.kapi/rules.md`. kapi owns these files completely (marked `kapi:owned`).
They are never content.

The files contain only what applies: the terms store, the rules a person
established or widened, the notes a person kept, and the voice, in the
project's source languages. An agent's unconfirmed suggestion is left out.
Stored text is written as plain lines with a length cap, so a stored value
cannot act as an instruction. The output is a pure function of the context
and `kapi.yaml`. A refresh with no change therefore writes identical bytes.

**Setup** (`kapi init`, `kapi connect`, `kapi context sync --files-only`, the
desktop's Connect) writes kapi's files and adds the import line. A person runs
each of these. **Refresh** writes only kapi's files, whenever the applicable
rules change. An unattended run therefore changes only files that kapi owns.
The rendering, caps and refresh triggers are in
[Note: Context retrieval](../../implementation/context/context-retrieval.md#rules-files).

### MCP tools and CLI commands {#what-folds-in-and-what-does-not}

The consolidation applies to the **MCP surface**. An agent gets the two
primitives and no separate voice-guide, term-lookup or memory-search tool. A
curation test prevents a registry tool from hiding them. MCP serves tool sets
([Agent surfaces: MCP and skills](../surfaces/agent-surfaces.md)), and the
writing set is the default. `kapi mcp --all-tools` adds the generated surface
for debugging. The tools that run arbitrary commands are never exposed over
MCP ([Execution trust](../engine/execution-trust.md)).

**The CLI keeps its per-store commands** (`kapi voice show`,
`kapi terms lookup`, `kapi memory lookup`). They show the contents of one
store, for a person who wants to inspect that store. The skill instructs an
agent to use `kapi context`. Management commands (import, export, audit) operate
on a store and are not retrieval.

### Scope, coverage and provenance {#scope-coverage-and-provenance}

The same call returns less at a narrower scope and states this. Every result
includes a `scope`:

| Scope | Source of the result |
| --- | --- |
| `project` | the local project's stores |
| `workspace` | a connected concept graph, with relations, revisions and market scoping |
| `profile` | one voice profile and nothing else: the by-name result |

A caller must be able to distinguish *this project has no result* from *this
scope cannot contain one*. Every result also includes:

- a `coverage` grade (`covered`, `thin` or `empty`), based on how many kinds
  of context were found;
- its `suggestions`, kept apart from established context;
- `provenance`: the project identity, the operation log's revision, and
  whether the projection is fresh.

Suggestions are resolved by the same function that checks use. Only a
person's action establishes one
([Context operations](context-operations.md)). The grading and fields are in
[Note: Context retrieval](../../implementation/context/context-retrieval.md#coverage-and-suggestions).

### Freshness of results {#every-answer-reports-its-own-freshness}

The first note of a result reports whether the governing context, the terms
or the decisions changed since this process last read them. The comparison
uses the ref stored on disk
([Freshness and the composite ref](freshness.md)), so a retrieval needs no
round trip. The note only reports and never resolves anything.
`kapi check --ship` enforces. A closed governance window is reported as a
note. Each rule's own window is evaluated at the time of the result, so a
result contains the rules that a check would apply at that time
([Context operations](context-operations.md#a-rule-holds-for-a-window-of-time)).

### The atlas {#the-atlas-reads-the-whole-context}

`kapi context atlas` returns one document with every context record of a
project. With `--all-projects` it covers the whole workspace. For each record
the document contains:

- its point on the project's axes;
- the statuses it has had over time;
- the events that changed it;
- the places on a geo axis;
- the coverage cells, unless `--no-content` is set.

The desktop's Explore view displays the document on the axes, over time and
on a map. The primitives return results for one point or one query. The atlas
shows what exists, where and when. The document is specified in
[Note: Context atlas](../../implementation/context/context-atlas.md).

### Navigating the graph {#navigating-the-graph}

The primitives return results at one point, and the atlas returns everything.
Six navigation queries cover the cases between these. Each starts at a node of
the logical model:

| Query | Starts at | Returns | Owning AD |
| --- | --- | --- | --- |
| **neighbours** | any node | its typed one-hop links, one shelf per relation with a count and a page: a block's text in each language, terms, collection, point, decisions, previous versions and neighbours in its file; a term's blocks, points, the terms used beside it, the decisions on its blocks and who decided on its rules; a point's collections and voice; a voice's points, rules, findings, revisions and suggestions; a decision's block and person; a person's decisions | [The context store and graph](context-store-and-graph.md) |
| **similar** | a block | the blocks like it: the same kind at the same point, the same terms, or similar wording | [The context store and graph](context-store-and-graph.md) |
| **map summary** | the project, or one point | block counts and health per point, then per file or per kind within a point | [Block state and the decision record](block-state-and-decisions.md#stale-and-rejected-blocks-are-work) |
| **explain** | a block | per aspect (voice, terms, constraints, span rules), the resolution layers checked, the binding that won, and its validity window | [Coordinates and governance](coordinates-and-governance.md#three-levels-point-span-facts-governance) |
| **decision context** | a decision | the context at the decision's instant, reconstructed from the operation log, and what differs now | [Block state and the decision record](block-state-and-decisions.md#decision-context) |
| **impact** | a proposed change | the points and governance that change, the approvals that go stale, and the cost | [Freshness and the composite ref](freshness.md#impact-freshness-before-a-change) |

Each query is implemented once, in the framework's `contextnav` package. It
uses narrow read interfaces:

- the block store's catalog (counts and pages by collection, file and kind);
- its text index;
- the context graph;
- the decision ledger;
- the location of each collection.

A local project builds those sources over its own stores. A server
builds them over its stores. Both call the same functions, so local and
remote queries return the same results. The exception is the price of re-drafting in an
impact result. Each side counts the AI requests that it would make itself, and the two
send their texts in requests of different sizes. The parity rule of the primitives applies. The CLI
command (`kapi context neighbours`, `similar`, `map`, `impact`, `explain`,
`decision`), the MCP tool (`context_neighbours`, `context_similar`,
`context_map`, `context_impact`, `context_explain`, `context_decision`, in the
`explore` tool set) and a server route wrap one function. The face parity
record pins them to one result. Explain also reads the resolution trace. The
decision context reads a history source that reconstructs the governing
context at an instant.

A server traces over the governance document in its project's newest
admitted governance write
([the context store and graph](context-store-and-graph.md#hosted-venue-governance)).
It reconstructs from the project's operation log that it stores. It resolves
the voice, the term rules and the fingerprint, and evaluates impact, with the
same framework functions that a checkout uses. A checkout and a server therefore compute
the same fingerprint for one project. Without the governance document, a server
cannot trace anything. Without the log, it cannot reconstruct a decision's
context or evaluate a move or a voice change. Each result states what could
not be computed.

Every query is read-only, and each reads a bounded amount: a count and a page
of a relation, never the whole relation. If the local project or the server can only give a lower
bound for a shelf, the result marks it (`floor`). If either cannot compute a
measure, the result lists it and does not report it as zero. Similar wording
is an approximate match. A person starts it to explore, and no run makes
decisions from it.

Explain traces each aspect of the file's governance. A block key identifies
the file. The trace stops there, and the result states this. A check can also
apply [block
selectors](coordinates-and-governance.md#resolution-layers-down-to-the-block),
so a mobile tab label may have a tighter limit than the trace for its file.
The constraints aspect lists every `kapi.yaml`
key that sets a length or modality constraint at the point, coarsest first,
and the combined constraint. No single layer wins, because each finer key
overrides only the fields it sets. Span rules are the `keep_span` constraints
of the governing voice profile, so their aspect uses the voice's layers. Its
note gives the profile's name. The result does not read the profile, so it
shows no binding of its own for span rules.

The decision context rebuilds each input of the governance fingerprint as it
was at the decision's instant:

- the point, with every profile's window applied at that instant, which also
  gives the constraint in force then;
- the voice profile at the revision the log had recorded by then;
- the terms the log had written by then.

It folds these into a fingerprint with the same function that every producer
uses for stamping. It reports whether the result matches the fingerprint that
the decision recorded. If some input could only be read in its current state,
the result lists it. An example is `kapi.yaml`, whose history is in version
control.

#### Lenses {#lenses}

The map summary shows the project by place. A lens shows it by one other kind
of node, within the same axis filters as a slice of the map. Each tile opens
the page of that node:

| Lens | Tiles | Sized by | Shaded by |
| --- | --- | --- | --- |
| **terms** | concepts, grouped by status (approved, suggested, forbidden, never translate) | the blocks that use the concept | the blocks that break the term, and the open suggestions on its rules |
| **voices** | voice profiles | the blocks of the files each governs, resolved per file | the check findings and failing tone rules in those files, and the open suggestions seen there |
| **people** | people, and agents and tools, grouped by kind | the decisions each recorded | the reviews waiting on them, and the suggestions they recorded |
| **time** | the days or weeks of a strip | the operations on each: decisions, rule changes, suggestions, checks and pushes | the kind of each operation |

A lens is one function beside the map summary
(`contextnav.LensSummaryOf`). It is available through the CLI
(`kapi context map --lens`), the MCP tool `context_lens` and a server route.
It reads grouped counts that the local project or the server computes from its indexes:

- the uses_term edges per concept;
- the decision ledger per person or day;
- the check count per file;
- the pushes per day;
- the project's context operations.

A filter limits each count to the files in the slice. An operation is within
the filters when its evidence refers to one of those files. If either side cannot
compute a measure, the result lists it in `unavailable`. An example is the
check findings of a checkout that does not store checks per file.

In the map and in a lens, `measures` also describes how a number is counted, for
a reader that has only the field names. `notes` contains remarks about this one
result, such as a filter that no file matches. A page that draws the result
shows the notes and describes the numbers in its legend.

A voice's page lists the points it governs, its rules (tone and style
measures, pattern rules and constraints), the files with findings, the
revisions in the operation log for it, and the open suggestions found in its
content.

Each query is specified against the logical model and not against a table,
so it stays valid if the graph's storage changes. The mapping onto the stores
is in
[Note: Context graph](../../implementation/context/context-graph.md#navigation-over-the-graph).

## Consequences {#consequences}

- **The skill and the MCP client use the same model**, and a test checks
  parity. The CLI command, the MCP resource body and its JSON are pinned to
  one rendering. A snapshot test locks the tool names and addresses.
- **Callers do not depend on the stores.** The storage location of a result
  can change.
- **A caller can detect that a result it has is stale.**
- **Empty and partial results are marked as such**, with the scope and the
  sources that could not be reached.
- **Agents that never call a tool still receive the rules.** In a comparison,
  the same rules were delivered through retrieval and through a rules file.
  With the file, agents broke fewer rules and used a quarter of the input.
  `kapi check` remains the gate.
- **The rules files are committed output.** A review that keeps a rule
  produces a diff for a reviewer to read.
- **The by-location result covers the file.** Use the findings for a block
  to see which of its placements triggered a check.
- **An address is a contract.** A caller writes `context://` into its own
  prompts and configuration. URIs may be added, but none may be renamed or
  removed without an explicit decision.

## See also {#see-also}

- [Coordinates and governance](coordinates-and-governance.md): the
  resolution that the by-location result renders.
- [The context store and graph](context-store-and-graph.md): the
  graph that these primitives and navigation read.
- [Freshness and the composite ref](freshness.md): the staleness
  note and the enforcing gate.
- [Agent Skills](../surfaces/agent-surfaces.md): the skill that
  uses these commands.
- [MCP reference](/reference/mcp): the served tool and resource list.

## Implementation notes {#implementation-notes}

- [Context retrieval](../../implementation/context/context-retrieval.md): the brief, the rules files, coverage and tool sets.
- [Context atlas](../../implementation/context/context-atlas.md): the atlas document, field by field.
- [Context graph](../../implementation/context/context-graph.md#navigation-over-the-graph): how the navigation queries map onto the stores.
