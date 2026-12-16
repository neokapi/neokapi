---
sidebar_position: 6
title: "Context graph"
description: The generic graph copy's node and edge labels, the scope tuple and id scheme, how a pass materializes a project's subgraph, the term-occurrence index, the query shapes both backing stores answer, and how the decided navigation questions map onto the graph.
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

`core/contextgraph` owns the vocabulary: the labels, the scope tuple, the id
scheme, and the node and edge constructors every writer calls.

| Node label | What it is | Kind |
| --- | --- | --- |
| `block` | a unit of source content, keyed by its content key | instance |
| `collection` | a content collection, keyed by its label | instance |
| `unit_state` | the decision state of one block in one document, for one edition | instance |
| `concept` | a terminology concept | vocabulary |
| `coordinate` | a point on the structural axes, a `(profile, channel)` pair | vocabulary |

The coordinate node is the structural pair only. A collection's declared axes
(brand, mode, and whatever else a recipe names under `coordinates:`) are sent on
its context entry and folded into that entry's hash
([Coordinates and governance](/contribute/architecture/context/coordinates-and-governance)); the
graph's coordinate queries take the profile and the channel.

| Edge label | Relates | Carries |
| --- | --- | --- |
| `uses_term` | block → concept | the term used, its status, the locale, the document, a use count, and the term's own validity window |
| `in_collection` | block → collection | membership |
| `governed_by` | collection → coordinate | the governing profile's validity window |
| `blesses` | unit state → block | the pairing the decision was written against: the translation and the source basis, by revision where the decision carries them and by hash |

The term is an edge discriminator because a concept holds several spellings
and a project uses one of them. A block that still contains the deprecated word
is a different finding from one that contains the preferred word, so the edge
records the status of the term it names and that term's own window. The
standing is a property of the concept at a coordinate: the same block gives a
different result before and after a deprecation date, and inside the market a
deprecation applies to versus outside it.

`governed_by` carries the half-open validity window the recipe declares, so
*what governed here on that date* is answered by the graph under the same
temporal model as the resolution ladder.

## Materializing a subgraph {#materializing-a-subgraph}

`host.MaterializeContextGraphInDB` writes all four edge kinds after extraction
commits its block-write transaction. `App.ExtractToProjectStore` is the one
extract-into-the-cache path, taken by `kapi up` on source drift and by the
desktop's Re-extract, and it rebuilds the graph after the blocks, so no surface
refreshes one without the other. A failed graph rebuild is a warning on the
extraction's stats. The rows land in the workspace database for a project
bound to a workspace, and in the projection in the embedded layout.

Each pass clears what its scope tuple covers and rebuilds it, so several
projects' subgraphs coexist in one `workspace.db`. Occurrence edges come from a
term search over the block cache (`core/occurrence`), where repeated uses of one
term in one block fold into a `count` property; `governed_by` comes from
resolving each named collection's governance; `blesses` joins the decision
ledger against the block cache, so a record whose block has left the cache
keeps its node and loses its edge. A unit state names its document by the
durable key the ledger's view records; the writer turns that key back into the
path the block cache files blocks under before joining.

## Keeping the copy current {#keeping-the-copy-current}

The server rebuilds a project's subgraph after each push that changes its
content, and rebuilds every project of a workspace after the workspace's terms
change. Locally, each pass stamps the terms store's fingerprint in
`store_meta`. A navigation read or a context search compares the store against
the stamp first, and rebuilds the subgraph when they differ
(`host.App.RefreshContextGraph`).

## Node identity {#node-identity}

An id is `<label>:<workspace>/<project>/<stream>:<local>`, with the separators
percent-escaped inside each component so two different tuples never render to
one id. The scope segment always has three fields.

- **Vocabulary nodes** drop the instance dimensions. One concept is one node
  however many projects use it, so *which projects use this concept* is a
  two-hop traversal.
- **Instance nodes** carry `(project, stream)`. Two projects holding identical
  wording hold two block nodes with the same content key, and *same wording* is
  a content-key equality query.

Every node carries the non-empty components of its scope tuple as properties as
well as in its id, so slicing a view by project or stream is a filter. An empty
dimension is an absent key, because a property filter compares against a value.
Locally the workspace dimension is absent: the implicit workspace has no name to
carry. Projects relate through the vocabulary they share and through no
project-to-project edge.

Within a scope, identity is durable: a block is its content key
([Identity](/contribute/architecture/foundations/identity)), and a unit state
is its document, block and edition. The document is part of a unit state's
identity because a block id is unique inside its document and nowhere wider
([Block state and the decision record](/contribute/architecture/context/block-state-and-decisions)).
Changing a scope value changes the id, so a rename is a deterministic re-key,
safe because a writer clears the scope it writes in the same pass. Where the
project dimension is the recipe's `id:`, a rename of the display name leaves it
alone, and the name rides as the `project_name` property.

## Finding a term inside blocks {#finding-a-term-inside-blocks}

Term occurrence searches text inside a JSON payload no SQL can read, so the
block cache keeps `block_texts`: a row per block per locale (the source under
the empty locale, each target under its own) with a contentless FTS5 trigram
index over it, in the projection beside the blocks.

The index is built before a search rather than during a write. Maintaining it
inside every block write costs roughly seven times the write, and extraction
writes every block in the project. A write marks the block stale, and the first
search reconciles exactly what changed. The index selects candidates and Go
code verifies them. The browser build uses the same matcher with a scan.

`kapi terms occurrences` lists uses live from this index, with positions. The
usage count is a different reading: `kapi context search`, the
`context_search` tool, the desktop's concept views and the hosted concept page
all read it from the `uses_term` edges through `contextgraph.UsesByProject`
(`host.FindContextUses` locally). One producer gives one number wherever the
question is asked, as of the last extraction, and each surface states that
beside the count. The passage a use sits in is read from the block cache by the
content key the edge names, so a block missing from the cache costs the snippet
and never the count.

## Query shapes {#query-shapes}

The queries are in `core/contextgraph/query.go`, against two narrow read
interfaces, `EdgeReader` and `NodeFinder`, that the local store and the hosted
store both satisfy:

| Query | Question |
| --- | --- |
| `Uses` | term → blocks → collection, by traversal |
| `ProjectsUsingConcept` | which projects use this concept |
| `UsesByProject` | how much of it sits in each, in which words, and how it stands there at this point |
| `CollectionsAtCoordinate` | what is governed at this point, at this instant |
| `BlessingsOfBlock` | which decision covers this block, at which basis |
| `BlocksWithContentKey` | who else holds this same wording |

`core/contextgraph/graphtest` is the shared suite: one fixture of two projects
sharing a concept, one table of expected answers, run against every store that
holds this vocabulary. Scope filtering is one predicate, `Scope.Contains`,
treating an empty dimension as *any*, so the same call serves a project-scoped
surface and a rollup across projects.

## Navigation over the graph {#navigation-over-the-graph}

The navigation questions ([Context retrieval](/contribute/architecture/context/retrieval#navigating-the-graph))
are answered by `core/contextnav` over a `contextnav.Sources`, which each venue
assembles from its own stores:

| Source | Local project | Server |
| --- | --- | --- |
| block catalog (`blockstore.Catalog`) | the block cache: `COUNT` grouped by the `collection` column, file and kind read with `json_extract` from the payload, narrowed by the collection index | the `blocks` table joined to `items` and `collections`, ordered by `position` |
| text index (`blockstore.TextSearcher`) | the FTS5 trigram over `block_texts` | the run-text match over `source_json` |
| context graph | `graph_nodes` and `graph_edges` in `workspace.db` | the workspace graph in PostgreSQL |
| placements | the recipe, resolved per collection (`host.RecipePlacements`) | each collection's recorded `product` and `channel` |
| decision ledger | `unit_decision`, by unit and by actor | `unit_decisions` joined to `items` by id: by item and unit on the ledger's key, by a handful of units, and by decider on `idx_unit_decisions_decider` (`DecisionIndexReader`) |
| previous versions | the project's content memory, by chain key (`memory.VersionReader`) | the workspace's content memory on `idx_tm_ws_unit`, keeping the answers recorded for the project |
| health per file | not graded yet | `TallyDecisionBasis`, one aggregate |
| governing context before and after a change | the recipe and an in-memory copy with the change applied, folded per collection and language through the function the staleness gate uses (`host.App.governingContextAt`) | `jobs.TranslateBinding.GoverningFingerprintAt` per collection and language; term rules only |
| approvals by governing basis | `unit_decision` in force for each `unit_view` row, grouped by file, variant, review state and basis (`state.WorkStore.GoverningTallies`) | `unit_decisions` grouped by item, variant and `governing_fingerprint` (`TallyGoverningBases`) |
| resolution trace | the recipe (`project.KapiProject.TraceGovernance`) | the governance document of the newest admitted governance write |
| limits at a block's place | the recipe with the context store's surface profiles and allowance attached (`contextnav.RecipeConstraints`) | the governance document with the surface profiles and allowance folded from the operation log (`projector.SurfacesAsOf`, `platstore.ProjectContextAssets`) |
| blocks over a limit per file | the check cache's `over_limit` column, from the latest project check of each file (`host.checkOverLimits`) | the project-wide check's tallies (`item_check_tallies.over_limit`) |
| context history | the workspace log, folded as of an instant (`projector.ConceptsAsOf`, `projector.VoicesAsOf`) and the voice store's archived revisions | none: the server keeps no operation log of its voice profiles and terms |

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
| map summary | one grouped catalog count, and the venue's per-file grading | one aggregate each |
| impact | one grouped catalog count; the ledger tally by basis; the governing context per distinct governance, language and recipe; up to 100 translatable blocks per re-governed collection to price a re-draft | one aggregate each, and one resolution per distinct governance |
| explain | the catalog row for a block's key, then the recipe's ladder for its file | one row and the recipe |
| decision context | one ledger row; the project's `terms.write` and `voice.write` operations, folded up to the decision's instant; one archived voice revision; the context operations since the decision | the project's terms and voice writes, a page of operations |

A block's page carries `content`: the source and each translation the block
holds, as plain text, each cut at `contextnav.ContentRunes` (2,000 characters)
and marked `truncated` when cut. List items keep the 120-character source in
`text`. The `previous_versions` shelf lists the answers the content memory holds
for the block's structural key, one item per translation (`kind: version`,
with the prior source in `text` and the approved translation in `target`),
and leaves out the answer the block holds now.

A block is named by its content key in every answer (`Ref.ID`; the label is
its structural key), and `neighbours` of `block:<content key>` reads it
directly, with its text in each language. The review deck's cards carry the
same key as `content_key`, so a card opens its block's page and its Why.

A term's `decided_by` shelf lists the context operations on its rules, the
newest first: a rule that names the concept, or one that names none and
whose term or replacement is one of the concept's terms. A checkout reads
the ledger `kapi context log` reads; a hosted venue reads the project's
operation log, and a term with no context graph still answers it.

Term uses come from the `uses_term` edges, as of the last extraction, the same
reading every other surface reports a usage count from. A health measure a
venue cannot grade is listed in the answer's `unavailable`.

A checkout grades the stale and awaiting-review counts live, with one
`projectdb.DB.Join` over its view of the ledger, the block history and the
block cache. The cache indexes each block by its document, its unit key (the
key a decision names it by: `Key`, else `Name`, else the reader's id) and its
source revisions under each key a reader may take one under, so a decision
meets its block by equality and is graded without decoding a payload. The
grading is `kapi status`'s: a decision is stale when its basis is none of the
block's source revisions, and awaits review when the block history's latest
change to the translation left another revision than the one it blessed; a
translation nobody decided is graded by the loop's latest write. A cache
extracted before it carried these columns grades nothing, and the map says so
until the next run re-extracts it.

`over_limit` counts the blocks whose source ran past a hard limit or the
surface's guidance (`check.LengthCategory`) at the last project-wide check of
each file. A file checked before the count was kept reports no count. On the
server the count is the project check's tally. A checkout reads it from the
check cache: a project check records it per file, and one grouped query reads
each file's latest. The project check is a `kapi check` of the whole project
with no flag that changes which findings a block gets: no length or pattern
flags, no voice gate, no reader validation, no format override and no encoding
other than the default. The map reads no count from a run with any of them.

A block's page carries `limits`: each edition measured against the limit it is
held to in its language (`constraint.Limit`, with the hard limit and the
surface's guidance), its character, line and word counts, and whether it runs
past a hard limit (`over`) or the guidance only (`over_guidance`). The limit is
the one `kapi check` holds the block to: the point's constraint, the slot kind
read from the block's key, and the language's allowance for a translation.

Impact keys each resolution on what the governing context is resolved from:
the governing profile, channel, voice binding and terms store, the coordinates
of the point, the language, and whether the change's term rule holds there. A
project's files therefore resolve once per distinct governance, not once per
file. A file whose item declares a channel of its own is graded at its own
point. The re-draft rate is the mean `tool.EstimateTokens` over the source of
the blocks read, which is every translatable block when a collection holds 100
or fewer.

Explain lists each layer of the governance ladder with the recipe key that
declared it, its state (`governs`, `out_of_window` or `not_reached`) and its
profile's window. The decision context reconstructs the voice revision in force
at an instant as the current revision less the revisions the log recorded for
the profile after it, and reads that revision from the voice store's archived
versions. The terms in force are the concepts the terms writes had left by the
instant, selected for the point and locale exactly as a run selects them. A
reset accepted by the instant sets aside what it set aside then. Both fold the
whole of one project's terms and voice writes, which are few beside its blocks;
neither reads a block.
