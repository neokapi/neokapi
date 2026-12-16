---
sidebar_position: 4
id: identity-in-code
title: "Note: Identity in code (core/id, core/reconcile, core/blockstore)"
description: How core/id generates an entity ID by rejection sampling, the passes reconcile.Blocks runs over a read, and how blockstore.StoreKey seeds the store key.
keywords: [core/id, base62, rejection sampling, reconcile, passes, StoreKey, implementation note]
architecture: ../../architecture/foundations/identity.md
---

# Identity in code

Implements [Identity](../../architecture/foundations/identity.md).

## Generating an ID {#generating-an-id}

All entity IDs come from `core/id.New()`:

```go
const base62 = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"

// rejectThreshold is the largest byte value that divides evenly into the
// alphabet, so each symbol is equally likely: 256 - (256 % 62) = 248.
const rejectThreshold = 256 - (256 % len(base62))

func New() string {
    out := make([]byte, 8)
    var buf [1]byte
    for i := range out {
        for {
            if _, err := rand.Read(buf[:]); err != nil {
                panic("crypto/rand failed: " + err.Error())
            }
            if int(buf[0]) < rejectThreshold {
                out[i] = base62[int(buf[0])%len(base62)]
                break
            }
        }
    }
    return string(out)
}
```

## The reconciliation passes {#the-reconciliation-passes}

`reconcile.Blocks(scope, path, current, prior)` runs four passes:

1. both hashes
2. content within the block's own document
3. content anywhere in the project
4. context alone

Each pass consumes the priors it matches, so each prior (`reconcile.Prior`) is
matched at most once. Two blocks can never resolve to one key. Approving one
block therefore never approves another. Callers may pass the whole project's
priors while they reconcile one document at a time. Content moved between files
then keeps its identity, and a removed block can later return to its own
history.

## Seeding the store key {#seeding-the-store-key}

The store key is different from both the bare content hash and the reader's
block ID. Readers assign file-local IDs that restart in every source file. A key
based on the raw ID would let blocks and target overlays from different files
collide, and the last writer would win. `blockstore.StoreKey` namespaces the key
by the source file's project-relative path:

```go
func StoreKey(sourceRel, blockID, sourceText string) string
```

The seed is `sourceRel` plus the block ID, or `sourceRel` plus the source text when
the reader assigned no ID, hashed with the same content-hash function. Every
`(file, block)` pair stays distinct and stable across re-reads. Overlays that a
run writes are therefore found again at merge time.
