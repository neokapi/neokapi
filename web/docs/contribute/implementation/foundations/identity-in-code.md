---
sidebar_position: 4
id: identity-in-code
title: "Identity in code (core/id, core/reconcile, core/blockstore)"
description: How core/id generates an entity ID by rejection sampling, the passes reconcile.Blocks runs over a read, and how blockstore.StoreKey seeds the store key.
keywords: [core/id, base62, rejection sampling, reconcile, passes, StoreKey, implementation note]
architecture: ../../architecture/foundations/identity.md
---

# Identity in code

Implements [Identity](../../architecture/foundations/identity.md).

## Generating an ID {#generating-an-id}

`id.New` in `core/id/id.go` fills eight positions from the base62 alphabet
(`0-9`, `A-Z`, `a-z`). It reads bytes from `crypto/rand` and rejects values
at or above 248. Among the 248 remaining values each remainder modulo 62 occurs
four times. The generator makes no lookup for a previous ID.

## The reconciliation passes {#the-reconciliation-passes}

`host.ResolveIdentity` in `host/identity.go` sorts paths, resolves the
documents together, then calls `reconcile.Document.Resolve` once per document.
`reconcile.Blocks` is the same for a caller that knows neither the place of its
priors nor whether the format has keys of its own. `ResolveIdentity` writes
each result's key to `Block.Key`. Keep the supplied priors in a stable order.

### Match documents {#match-documents}

`DocumentUnits` in `core/reconcile/document.go` first claims a path and
matching counts of each content hash, regardless of order. It then tries the
same path with changed content. For each remaining document it compares
its hashes to each unclaimed prior.
Similarity counts matching hashes with multiplicity and divides by the larger
block count. An empty input scores zero. With three matching blocks in files
of four and six blocks, the score is 0.5, exactly the qualifying threshold.
The last candidate tied for the highest qualifying score wins.

`DocumentKeyFor` forms a new document key from `d-` and the first 16 hex
digits of `model.ComputeContentHash(path)`. The allocator adds an ordinal
when the key is taken.

### Match blocks {#match-blocks}

`Document.Resolve(scope, prior)` in `core/reconcile/reconcile.go` first settles the
texts that the document has more than once and whose names changed
(`core/reconcile/repeats.go`). It needs `Prior.Place`, the place of each prior in
its document counted from 1, and does nothing when one prior of the document has
none. The rules are those of a decision record
([equal texts](../context/decision-ledger.md#equal-texts)): `Prior.Decided` is a
string that is equal for two priors with the same verdicts. A block that gets a
new key because the verdicts differ has `Result.Unsettled` set. With
`Document.Keyed`, a block that has its own key and its own words keeps them.

It then tries the following matches in order. Each pass processes unresolved
blocks in input order.

1. Match both hashes in the resolved document scope.
2. Match the content hash in that scope.
3. Match the content hash anywhere in the supplied priors.
4. Match the context hash in that scope.

All four lookups share a pool of prior keys within the call. A key claimed in
the first pass is unavailable to every later pass. A second call starts a new
pool. For example, if two files each contain “Save” and the project has just
one prior with those words, each file can claim that key independently.

For an unmatched block, `mintScope` uses `DocumentKeyFor(path)` or, if the
path is empty, the supplied scope. `mint` joins this value, the content hash
and the context hash with `|`. It takes the first 16 hex digits of
`model.ComputeContentHash` of the result and prefixes `u-`. If the key is
already assigned in this call, it tries `-2`, `-3` and so on. See
`host/identity_mint_test.go` for the shared examples across streams.

## Seeding the store key {#seeding-the-store-key}

`blockstore.StoreKey(sourceRel, blockID, sourceText)` in
`core/blockstore/key.go` builds a seed with `partjoin.NUL(sourceRel, blockID)`.
When `blockID` is empty, the second part is `sourceText`. `partjoin` escapes
embedded separators. `model.ComputeContentHash` trims the combined seed and
hashes it with SHA-256. No ordinal or reconciled key enters the seed.

| Inputs compared | Result |
| --- | --- |
| `a.md` and `b.md`, both with ID `tu1` | Different keys |
| `a.md`, ID `tu1`, “Save” edited to “Save draft” | Same key |
| `a.md`, empty ID, “Save” edited to “Save draft” | Different keys |
| `a.md`, empty ID, “Save” repeated at two positions | Same key |

A process-only run and merge must agree on `ProjectRel`. It resolves the
project-relative spelling and rejects paths outside the project. A run writing
a file directly may instead use `SourceNamespace`, which falls back to an
absolute path when possible. Merge only looks up project-relative paths.

`WithSourceRel` carries the namespace on the context. `OverlayKey` calls
`StoreKey` when the namespace is present. Without one it returns the raw
block ID, so callers sharing a store across files need to set the namespace.
