---
title: Operation logs and workspace views
description: Follow context operations through admission, storage, projection and graph refresh on the server.
---

# Operation logs and workspace views

Architecture: [Shared context and review](/developer/architecture/context-and-review).

## Recording a change {#recording}

Code paths here are relative to `bowrain/`. Start with
`principal/principal.go` to identify the actor. `admission.Admit` passes
the operations through the framework's `contextop.Admit`. A write, a
verdict keeping it as a suggestion and a judgement admitting a governed
write are distinct records. The store commits the applicable records
together. For a governed operation to take effect a judgement must refer
to it and no verdict may keep it as a suggestion.

A checkout exchanges log objects through the [server API](/developer/server).
A push can include operations with the content. Reading those operations
through the same admission policy keeps a checkout from granting itself
review authority.

When two people remove the same concept or relation, both checkouts
can still push later edits. If no project has the item, `logTx.landing`
in `admission/admit.go` checks a pushed removal against the receiving
project's log before the push. Only a member who can read that log can
use it as evidence. In `admission/touched.go`, `priorTerms` folds the
admitted writes once for the batch. Check `RemovedConcepts` or
`RemovedRelations` on the fold. A suggestion or a missing endpoint
cannot establish a removal. A later put clears it.

## Which rows change {#projections}

| View | Write and rebuild path |
| --- | --- |
| Terms | `terms.PostgresStore` checks the write against the rows. Its recorder in `termslog/termslog.go` writes `terms.write` operations in the same transaction, including scope changes where needed. `projector.FoldTerms` reads the admitted operations. `Replace` stores the combined result. |
| Voice | `voicewrite.Apply` records `voice.write` for bound projects. Once all projects are bound, `voicelog` folds the logs. For each profile slug it takes the newest admitted version in server acceptance order. |
| Governance | `governlog.Materialize` projects the admitted head of the project's `governance.write` chain into the governance document and the settings of `kapi.yaml`, including the `converge:` policy and term rules. |

A change in role affects future admission. If a rebuild appears to lose
a term, inspect the project binding, scope, operation and recorded verdict
before inspecting the SQL view. Editing a projection directly cannot
repair the log.

## Changes that need review {#change-sets}

`knowledge/changeset.go` describes the operations in a change set.
`knowledge/submit.go` and `knowledge/merge.go` handle submission and
merge. Keep the revision the author saw. A stale revision can return
`ErrMergeConflict` with per-operation conflicts. The merge result lists
the touched concepts and events for the server to publish.
`knowledge/trial.go` and `knowledge/blastradius.go` evaluate proposals
before a merge.

## Following usage {#graph}

`server/contextgraph.go` subscribes to completed pushes. The writer in
`graph/contextwriter.go` updates the projection for that project and stream.
A failed refresh leaves the previous view available. The subscriber
acknowledges the event and the next push can rebuild the view.
`server/handlers_contextgraph.go` reads the relationships. A discrepancy
between an article and its usage graph can therefore be a delayed index.

See [Review plans, decks and decisions](/developer/review) for the source
and target review paths that lead to these writes.
