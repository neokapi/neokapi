---
sidebar_position: 6
title: "Context graph"
description: The node and edge labels of the generic graph copy, the scope tuple and id scheme, how a pass builds a project's subgraph, the term-occurrence index, the query shapes that both backing stores support, and how the navigation questions map onto the graph.
architecture:
  - ../../architecture/context/context-store-and-graph.md
  - ../../architecture/context/retrieval.md
keywords: [context graph, graph_nodes, graph_edges, contextgraph, scope tuple, node identity, uses_term, governed_by, blesses, occurrence index, navigation, implementation note, neokapi]
---

# Context graph

Implements [the context store and graph](../../architecture/context/context-store-and-graph.md) and [Context retrieval](../../architecture/context/retrieval.md).

The context graph is the logical model of
[the context store and graph](/contribute/architecture/context/context-store-and-graph#the-context-graph-is-the-logical-model).
This note covers the generic copy of it in `graph_nodes` and `graph_edges`, and
how the navigation questions of
[Context retrieval](/contribute/architecture/context/retrieval#navigating-the-graph)
map onto it.

## Labels {#labels}

`core/contextgraph` defines the vocabulary: the labels, the scope tuple, the id
scheme, and the node and edge constructors that every writer calls.

| Node label | What it is | Kind |
| --- | --- | --- |
| `block` | a unit of source content, keyed by its content key | instance |
| `collection` | a content collection, keyed by its label | instance |
| `unit_state` | the decision state of one block in one document, for one edition | instance |
| `concept` | a terminology concept | vocabulary |
| `coordinate` | a point on the structural axes, a `(profile, channel)` pair | vocabulary |

The coordinate node contains only the structural pair. A collection's declared
axes (brand, mode, and any others a `kapi.yaml` lists under `coordinates:`) are sent
on its context entry and included in that entry's hash
([Coordinates and governance](/contribute/architecture/context/coordinates-and-governance)).
The graph's coordinate queries take the profile and the channel.

| Edge label | Relates | Properties |
| --- | --- | --- |
| `uses_term` | block → concept | the term used, its status, the locale, the document, a use count, and the term's own validity window |
| `in_collection` | block → collection | membership |
| `governed_by` | collection → coordinate | the governing profile's validity window |
| `blesses` | unit state → block | the pairing the decision was written against: the translation and the source basis, by revision where the decision records them, and by hash |

The term is an edge discriminator because a concept has several spellings and
a project uses one of them. A block that still contains the deprecated word is
a different finding from a block that contains the preferred word. The edge
therefore records the status of its term and that term's own window. The status
is a property of the concept at a coordinate. The same block gives a different
result before and after a deprecation date. It also gives a different result
inside and outside the market that a deprecation applies to.

`governed_by` stores the half-open validity window that `kapi.yaml` declares.
A query can therefore find *what governed here on that date* with the same
temporal model as the resolution ladder.

## Building a subgraph {#materializing-a-subgraph}

`host.MaterializeContextGraphInDB` writes all four edge kinds after extraction
commits its block-write transaction. `App.ExtractToProjectStore` is the only
path that extracts into the cache. `kapi up` uses it on source drift, and the
desktop's Re-extract uses it. It rebuilds the graph after the blocks, so no
surface refreshes one without the other. A failed graph rebuild appears as a
warning in the extraction's stats. For a project bound to a workspace, the rows
are written to the workspace database. In the embedded layout they are written
to the projection.

Each pass clears the part of the graph its scope tuple covers and rebuilds it,
so the subgraphs of several projects can exist in one `workspace.db`:

- Occurrence edges come from a term search over the block cache
  (`core/occurrence`). Repeated uses of one term in one block are combined into
  a `count` property.
- `governed_by` edges come from resolving the governance of each listed
  collection.
- `blesses` edges come from joining the decision ledger with the block cache. If
  a record's block is no longer in the cache, the record keeps its node and
  loses its edge.

A unit state identifies its document by the durable key that the ledger's view
records. Before the join, the writer converts that key back into the path under
which the block cache files blocks.

## Keeping the copy current {#keeping-the-copy-current}

The server rebuilds a project's subgraph after each push that changes its
content. It rebuilds every project of a workspace after the workspace's terms
change. Locally, each pass writes the terms store's fingerprint to
`store_meta`. A navigation read or a context search first compares the store
with that fingerprint, and rebuilds the subgraph when they differ
(`host.App.RefreshContextGraph`).

## Node identity {#node-identity}

An id is `<label>:<workspace>/<project>/<stream>:<local>`. The separators are
percent-escaped inside each component, so two different tuples never produce
the same id. The scope segment always has three fields.

- **Vocabulary nodes** omit the instance dimensions. One concept is one node,
  however many projects use it. *Which projects use this concept* is therefore a
  two-hop traversal.
- **Instance nodes** include `(project, stream)`. If two projects contain
  identical wording, they have two block nodes with the same content key, and
  *same wording* is a content-key equality query.

Every node stores the non-empty components of its scope tuple as properties,
as well as in its id. Slicing a view by project or stream is therefore a
filter. An empty dimension is stored as an absent key, because a property
filter compares against a value. Locally the workspace dimension is absent,
because the implicit workspace has no name. Projects are related only through
the vocabulary they share. There are no project-to-project edges.

Within a scope, identity is durable. A block is identified by its content key
([Identity](/contribute/architecture/foundations/identity)). A unit state is
identified by its document, block and edition. The document is part of a unit
state's identity because a block id is unique only inside its document
([Block state and the decision record](/contribute/architecture/context/block-state-and-decisions)).
Changing a scope value changes the id, so a rename is a deterministic re-key.
This is safe because a writer clears the scope it writes in the same pass.
Where the project dimension is the project manifest's `id:`, renaming the display name
leaves the id unchanged, and the name is stored as the `project_name` property.

## Finding a term inside blocks {#finding-a-term-inside-blocks}

A term occurrence search looks at text inside a JSON payload that SQL cannot
read. The block cache therefore keeps `block_texts`, in the projection beside
the blocks. It has one row per block per locale: the source under the empty
locale, and each target under its own locale. A contentless FTS5 trigram index
covers the table.

The index is built before a search, not during a write. Maintaining it inside
every block write costs roughly seven times the write, and extraction writes
every block in the project. A write marks the block stale, and the first search
updates exactly what changed. The index selects candidates, and Go code
verifies them. The browser build uses the same matcher with a scan.

`kapi terms occurrences` lists uses directly from this index, with positions.
The usage count comes from a different source. `kapi context search`, the
`context_search` tool, the desktop's concept views and the hosted concept page
all read it from the `uses_term` edges through `contextgraph.UsesByProject`
(`host.FindContextUses` locally). One producer gives the same number on every
surface, as of the last extraction, and each surface shows that date beside the
count. The passage that contains a use is read from the block cache by the
content key on the edge. If the block is missing from the cache, the snippet is
lost but the count is still correct.

## Query shapes {#query-shapes}

The queries are in `core/contextgraph/query.go`. They use two narrow read
interfaces, `EdgeReader` and `NodeFinder`, which both the local store and the
hosted store implement:

| Query | Question |
| --- | --- |
| `Uses` | term → blocks → collection, by traversal |
| `ProjectsUsingConcept` | which projects use this concept |
| `UsesByProject` | how much of it each project contains, in which words, and its status there at this point |
| `CollectionsAtCoordinate` | what is governed at this point, at this instant |
| `BlessingsOfBlock` | which decision covers this block, at which basis |
| `BlocksWithContentKey` | which other blocks contain this same wording |

`core/contextgraph/graphtest` is the shared suite. It has one fixture of two
projects that share a concept and one table of expected results, and it runs
against every store that implements this vocabulary. Scope filtering is one
predicate, `Scope.Contains`, which treats an empty dimension as *any*. The same
call therefore serves a project-scoped surface and a rollup across projects.

## Navigation over the graph {#navigation-over-the-graph}

`core/contextnav` handles the navigation questions
([Context retrieval](/contribute/architecture/context/retrieval#navigating-the-graph))
over a `contextnav.Sources`, which each side (a checkout or a server) assembles from its own stores:

| Source | Local project | Server |
| --- | --- | --- |
| block catalog (`blockstore.Catalog`) | the block cache: `COUNT` grouped by the `collection` column, file and kind read with `json_extract` from the payload, narrowed by the collection index | the `blocks` table joined to `items` and `collections`, ordered by `position` |
| text index (`blockstore.TextSearcher`) | the FTS5 trigram over `block_texts` | the run-text match over `source_json` |
| context graph | `graph_nodes` and `graph_edges` in `workspace.db` | the workspace graph in PostgreSQL |
| placements | `kapi.yaml`, resolved per collection (`host.RecipePlacements`) | each collection's recorded `product` and `channel` |
| decision ledger | `unit_decision`, by unit and by actor | `unit_decisions` joined to `items` by id: by item and unit on the ledger's key, by a small set of units, and by decider on `idx_unit_decisions_decider` (`DecisionIndexReader`) |
| previous versions | the project's content memory, by chain key (`memory.VersionReader`) | the workspace's content memory on `idx_tm_ws_unit`, keeping the entries recorded for the project |
| health per file | not graded yet | `TallyDecisionBasis`, one aggregate |
| governing context before and after a change | `kapi.yaml` and an in-memory copy with the change applied, combined per collection and language through the function the staleness gate uses (`host.App.governingContextAt`) | `jobs.TranslateBinding.GoverningFingerprintAt` per collection and language; term rules only |
| approvals by governing basis | `unit_decision` in force for each `unit_view` row, grouped by file, variant, review state and basis (`state.WorkStore.GoverningTallies`) | `unit_decisions` grouped by item, variant and `governing_fingerprint` (`TallyGoverningBases`) |
| resolution trace | `kapi.yaml` (`project.KapiProject.TraceGovernance`) | the governance document of the newest accepted governance write |
| limits at a block's place | `kapi.yaml` with the context store's surface profiles and allowance attached (`contextnav.RecipeConstraints`) | the governance document with the surface profiles and allowance built from the operation log (`projector.SurfacesAsOf`, `platstore.ProjectContextAssets`) |
| blocks over a limit per file | the check cache's `over_limit` column, from the latest project check of each file (`host.checkOverLimits`) | the project-wide check's tallies (`item_check_tallies.over_limit`) |
| context history | the workspace log, replayed up to an instant (`projector.ConceptsAsOf`, `projector.VoicesAsOf`) and the voice store's archived revisions | the server's project log when it also has a governance document (`ProjectContext.History`). `kapi.yaml` reflects the last push, even when the query is about an earlier decision. |

What each question reads:

| Question | Reads | Bound |
| --- | --- | --- |
| neighbours of a block | the catalog row for its key, its `uses_term` edges, its file's page, the ledger rows for its unit, the version chain of its structural key | one page per shelf; each text in `content` up to 2,000 characters |
| neighbours of a concept | its incoming `uses_term` edges; the outgoing edges of up to 50 of its blocks for the terms used beside it, and the ledger rows on those blocks; the project's context operations for `decided_by` | the concept's degree; a sampled shelf is marked `floor`; one page of operations |
| neighbours of a point, collection, file or voice | the placements and one grouped catalog count | one aggregate |
| neighbours of a decision or person | the ledger rows of one unit, or a page of one actor's entries | one page |
| similar, point and kind | one catalog page filtered by collection and kind | one page |
| similar, wording | the text index for the block's longest word, then the next only while fewer than 50 candidates are found; each candidate is scored on its four longest words in its own text | one text search in the ordinary case, at most four |
| similar, terms | the block's concepts, then up to 500 blocks per concept | marked `floor` past the cap |
| map summary | one grouped catalog count, and the server's per-file grading | one aggregate each |
| impact | one grouped catalog count; the ledger tally by basis; the governing context per distinct governance, language and `kapi.yaml`; up to 100 translatable blocks per re-governed collection to price a re-draft | one aggregate each, and one resolution per distinct governance |
| explain | the catalog row for a block's key, then the project manifest's ladder for its file | one row and `kapi.yaml` |
| decision context | one ledger row; the project's `terms.write` and `voice.write` operations, replayed up to the decision's instant; one archived voice revision; the context operations since the decision | the project's terms and voice writes, a page of operations |

[Neighbours](https://github.com/neokapi/neokapi/blob/main/core/contextnav/neighbours.go)
returns the collection's point on the `sits_at` shelf.
[Explain](https://github.com/neokapi/neokapi/blob/main/core/contextnav/explain.go)
looks up the block's document and traces governance for that path. Its
`resolves_through` field reads `file`. A caller checking a particular label
needs the [block placements](block-placement.md) in addition to this trace.

A block's page contains `content`: the source and each translation of the
block, as plain text. Each text is cut at `contextnav.ContentRunes` (2,000
characters) and marked `truncated` when cut. List items keep the 120-character
source in `text`. The `previous_versions` shelf lists the content memory entries
for the block's structural key, one item per translation (`kind: version`, with
the prior source in `text` and the approved translation in `target`). It omits
the block's current entry.

Every response identifies a block by its content key (`Ref.ID`; the label is
its structural key). `neighbours` of `block:<content key>` reads the block
directly, with its text in each language. The review deck's cards contain the
same key as `content_key`, so a card opens its block's page and its Why.

The title of a term (`Ref.Label`) is its preferred spelling in the project's source
language, or its first spelling when it has none in that language. It comes from the
project's terms store, for the page of the term, for the `used_with` shelf and for the
terms lens. A term that the store does not have, or that is limited to other projects,
has the spelling that a block uses.

A term's `decided_by` shelf lists the context operations on its rules, newest
first. It includes a rule that refers to the concept, and a rule that refers to
no concept but whose term or replacement is one of the concept's terms. A
checkout reads the same ledger as `kapi context log`. A server reads the
project's operation log, so this shelf works even for a term with no context
graph.

Term uses come from the `uses_term` edges, as of the last extraction. Every
other surface reads its usage count from the same source. When a server cannot
grade a health measure, the response lists it in `unavailable`.

A checkout grades the stale and awaiting-review counts live, with one
`projectdb.DB.Join` over its view of the ledger, the block history and the
block cache. The cache indexes each block by these values:

- its document;
- its unit key, the key a decision uses for it (`Key`, else `Name`, else the
  reader's id);
- its source revisions, under each key a reader may record one under.

A decision therefore matches its block by equality and is graded without
decoding a payload. The grading is the same as in `kapi status`. A decision is
stale when its basis matches none of the block's source revisions. It awaits
review when the latest change to the translation in the block history left a
revision other than the one it blessed. A translation without a decision is
graded by the loop's latest write. A cache extracted before these columns
existed grades nothing, and the map reports this until the next run
re-extracts it.

`over_limit` counts the blocks whose source exceeded a hard limit or the
surface's guidance (`check.LengthCategory`) at the last project-wide check of
each file. A file checked before the count existed reports no count. On the
server, the count is the project check's tally. A checkout reads it from the
check cache: a project check records it per file, and one grouped query reads
the latest count for each file. The project check is a `kapi check` of the whole
project with no flag that changes the findings a block gets. That means no
length or pattern flags, no voice gate, no reader validation, no format override
and only the default encoding. The map reads no count from a run with any of
these flags.

A block's page contains `limits`. For each edition it lists:

- the limit for that edition's language (`constraint.Limit`, with the hard
  limit and the surface's guidance);
- its character, line and word counts;
- whether it exceeds a hard limit (`over`) or only the guidance
  (`over_guidance`).

The limit is the same one `kapi check` applies to the block: the point's
constraint, the slot kind read from the block's key, and the language's
allowance for a translation.

[`Impact`](https://github.com/neokapi/neokapi/blob/main/core/contextnav/impact.go)
returns `Evaluated=false` and a reason in `Unsupported` for a proposed
constraint change. Callers must check this flag before reading the counts.
The [project manifest resolver](https://github.com/neokapi/neokapi/blob/main/core/contextnav/recipeimpact.go)
includes the current constraint fingerprint in the key for each resolution.
The other inputs are the governing profile, channel, voice binding and terms
store, the point's coordinates, the language and whether the proposed term
rule applies there. A project's files therefore resolve once per distinct governance, and not once
per file. A file whose item declares its own channel is graded at its own
point.

`source_tokens` is the mean `tool.EstimateTokens` over the source of the blocks
read, times the translatable blocks. When a collection contains 100 or fewer
translatable blocks, every one of them is read. `token_estimate` counts the
[AI requests](../multilingual/prompts-and-batching.md#token-count) for as many of
those blocks as the change makes stale. `Sources.Drafting` returns the counter for
a collection and a language. `navDrafting` in `host/drafttokens.go` builds it with
the drafting step of the project's flow, and `graph.Drafting` on the server with
the configuration of a translation job. Where there is no counter, as with machine
translation, the estimate counts the source alone.

Explain lists each layer of the governance ladder with the `kapi.yaml` key that
declared it, its state (`governs`, `out_of_window` or `not_reached`) and its
profile's window. The decision context rebuilds the voice revision in force at
an instant. It starts from the current revision and removes the revisions the
log recorded for the profile after that instant. It then reads that revision
from the voice store's archived versions. The terms in force are the concepts
left by the terms writes up to the instant, selected for the point and locale
in the same way a run selects them. A reset accepted by the instant excludes
what it excluded at that time. Both steps replay all of one project's terms and
voice writes, which are few compared with its blocks. Neither step reads a
block.
