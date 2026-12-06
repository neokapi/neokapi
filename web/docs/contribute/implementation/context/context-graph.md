---
sidebar_position: 6
title: "Context graph"
description: Implementation note for C-03 and C-06. The generic graph copy's node and edge labels, the scope tuple and id scheme, how a pass materializes a project's subgraph, the term-occurrence index, the query shapes both backing stores answer, and how the decided navigation questions map onto the graph.
keywords: [context graph, graph_nodes, graph_edges, contextgraph, scope tuple, node identity, uses_term, governed_by, blesses, occurrence index, navigation, implementation note, neokapi]
---

# Context graph

The context graph is the logical model of
[C-03](/contribute/architecture/context/c-03-context-store-and-graph#the-context-graph-is-the-logical-model).
This note covers the generic copy of it in `graph_nodes` and `graph_edges`, and
how the navigation questions of
[C-06](/contribute/architecture/context/c-06-retrieval#navigating-the-graph)
map onto it.

## Labels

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
([C-02](/contribute/architecture/context/c-02-coordinates-and-governance)); the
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

## Materializing a subgraph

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

## Node identity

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
([F-03](/contribute/architecture/foundations/f-03-identity)), and a unit state
is its document, block and edition. The document is part of a unit state's
identity because a block id is unique inside its document and nowhere wider
([C-04](/contribute/architecture/context/c-04-block-state-and-decisions)).
Changing a scope value changes the id, so a rename is a deterministic re-key,
safe because a writer clears the scope it writes in the same pass. Where the
project dimension is the recipe's `id:`, a rename of the display name leaves it
alone, and the name rides as the `project_name` property.

## Finding a term inside blocks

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

## Query shapes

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

## Navigation over the graph

:::note[Decided, not yet built]
The four navigation questions below are specified in C-06 and none is
implemented. Tracked in #4056.
:::

Each question starts at a node of the logical model and reads the typed stores
and the operation log. The table names what each one reads; it holds whether
the generic copy stays or the traversals move to the typed stores.

| Question | Starts at | Reads | Answers |
| --- | --- | --- | --- |
| explain | a block | the resolution layers (`ResolveGovernanceFor`), per aspect: voice, terms, constraints, span rules | each layer checked, the binding that won, its validity window |
| decision context | a decision | the operation log up to the decision's instant, folded as the projector folds it | the context that applied then, and what differs now |
| impact | a proposed change | resolution before and after the change, the decision ledger, the freshness comparison ([C-05](/contribute/architecture/context/c-05-freshness)) | the blocks whose point or governance changes, the approvals that go stale, the cost |
| neighbours | any node | the typed relations of that node | its one-hop links, each with its label |

The atlas ([Note: Context atlas](context-atlas.md)) reads every record at once;
neighbours lets a view or an agent walk from one of those records to the next.
