---
sidebar_position: 6
title: SessionTool Authoring Guide
description: "How to implement a SessionTool that needs random access to the project's block state (lookups by hash, overlay reads and writes) on top of the standard streaming Tool contract."
keywords: [SessionTool, block state, overlay, hash lookup, authoring, implementation note, neokapi]
architecture: ../../architecture/engine/tool-system.md
---

# SessionTool authoring guide

Implements [the tool system](../../architecture/engine/tool-system.md).

A `tool.SessionTool` is a tool that needs random access to the
project's block state. Examples are block lookups by hash, overlay
reads to skip work that is already done, and overlay writes for
annotations that later runs read. `SessionTool` extends the
`tool.Tool` streaming contract without changing it.

This note covers when to implement it and the wire conventions. See
[the project model](/contribute/architecture/context/project-model)
for the design rationale.

## When to implement {#when-to-implement}

Implement `SessionTool` when your tool:

- **Can skip expensive work** when an earlier run already produced
  the output for a block. The typical case is AI translation. Calling
  the LLM again for a block whose target is cached costs money and
  time for no result.
- **Writes annotations** that a later tool reads, in the same flow or
  in the next run. Examples are memory fuzzy matches, term hits and
  check findings.
- **Needs block-by-hash lookup** for cross-reference. This is rare.
  One example is inline-code alignment against the last known target.

Do **not** implement it when your tool:

- Is a pure stream transform (filter, identity, encoding conversion,
  format read or write). The stream contract covers what you need.
- Produces output that is cheap to recompute, so caching saves nothing.
- Writes output only to the in-flight `model.Block` and keeps no
  persistent state.

## Reuse a target inside a session {#minimal-implementation}

Implement `Process` for the stream and `SessionProcess` for the same
stream with a `blockstore.Session`. The default executor dispatches to
`SessionProcess` only for a persistent store. In either path, observe cancellation
while reading and sending. Leave channel closure and session commit or
rollback to the executor.

Consider a producer that reuses target runs before it calls a provider. The
helper below reads one block's overlay. It returns `false` on a miss, so the
producer can do the work. A storage or decoding failure returns an error. Pass
the producer configured for the requested locale.

```go
package reuse

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/neokapi/neokapi/core/blockstore"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/tool"
)

func restore(ctx context.Context, sess blockstore.Session, b *model.Block,
	locale model.LocaleID, producer tool.StoredTargetReuser) (bool, error) {
	if !sess.Capabilities().RandomAccess || !b.Translatable || b.ID == "" {
		return false, nil
	}
	key := blockstore.OverlayKey(ctx, b.ID, blockstore.AsReadSourceText(b))
	entry, err := sess.GetOverlay(blockstore.TargetOverlayKind(locale), key)
	if errors.Is(err, blockstore.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}

	var stored blockstore.TargetOverlay
	if err := json.Unmarshal(entry.Payload, &stored); err != nil {
		return false, err
	}
	if len(stored.Runs) == 0 || !producer.ReusesStoredTarget(ctx, b, stored) {
		return false, nil
	}
	err = tool.WriteAs(ctx, b, "restore", func(v tool.VariantView) error {
		v.SetTargetRuns(locale, stored.Runs)
		return nil
	})
	return err == nil, err
}
```

With `tool.StoredTargetReuser`, the producer determines whether to reuse,
because it has the model, settings and context for this block. A plan can make
the same check without calling the provider. This example restores only runs.
A producer that owns target provenance should restore that as well.

On a miss, write a successful result with `Session.PutOverlay`, using
the same kind and key. Include the source stamp, producer configuration
and origin. Return errors from encoding or writing the record. For
optional caching on a read-only store, see [read-only stores](#read-only-stores).

## Overlay conventions {#overlay-conventions}

| Kind prefix          | Used by                                                                  | Payload shape                        |
| -------------------- | ------------------------------------------------------------------------ | ------------------------------------ |
| `targets/<locale>`   | translators (`translate`, `pseudo-translate`) and the flow's `commit-targets` step | `blockstore.TargetOverlay`: `{"runs": [...], "text": "...", "status": "...", "provider": "...", "config": "...", "source": "...", "origin": {...}}` |
| `annotations/<name>` | term-lookup, recycle, qa checks                                      | tool-specific JSON                   |
| `skeletons/<format>` | format writers (round-trip skeletons)                                    | opaque payload                       |

The `targets/<locale>` shape is shared across tools. Every translator writes
and reads the same key, so one translator can continue a session that another
started. Build the kind with `blockstore.TargetOverlayKind`, which writes the
locale in canonical form. Build the payload as a `blockstore.TargetOverlay`.
The stores canonicalize a `targets/` kind on every read and write
(`blockstore.CanonicalOverlayKind`).

`source` is the content hash of the source that the translation was made from
(`blockstore.BlockSourceStamp`). The stamp covers the source as read, even
if a step rewrote it before translation. The overlay key identifies a block by file and id
and contains nothing about its wording. An overlay without a source stamp is
therefore never reused. A merge treats it as stale and writes none of it.

`origin` contains the provenance that the producer recorded, including the
`ContextFingerprint` of the governing context. Most target formats have no
place to store it. A run of the update loop records it beside each target it writes, as
the producer of the flow's `content.edit` in the block history. The staleness
gate reads it there. The overlay also keeps it for a session that resumes the
work.

`annotations/<name>` is shared across tools in the same way, one level down.
`<name>` is the block-annotation key. A store that stores blocks, and not
loose overlays, saves the payload as that block's annotation. When the payload
registry lists `<name>` (`note`, `quality.findings`, …), the body must match
that annotation's schema. Any other body is stored verbatim and returned to
your tool exactly as written. `skeletons/<format>` and any other prefix are
opaque. They refer to no annotation, and only the tool that wrote them reads
them.

## Read-only stores {#read-only-stores}

The `FormatReaderStore` wraps a raw XLIFF, JSON or other file as a
read-only `blockstore.Store`. Its `PutOverlay` returns
`blockstore.ErrReadOnly`. Tools should ignore this error on the
overlay-write path. The in-flight `*model.Block` already contains the
result, and caching is best-effort for the _next_ run. See the pattern
in `core/tools/pseudo.go` and `core/ai/tools/translate.go`.

## Batching + concurrency {#batching--concurrency}

If your tool has a concurrent or batched path, use the cache in that path
too. Filter cached blocks out **before** they join a batch, and write each
overlay as soon as its block is finished. A run that stops then keeps
everything that was finished. Example:
`core/ai/tools/translate_groups.go::processGroups`.

## Store providers {#store-providers}

The providers are plain constructors in `core/blockstore`. A `kapi.yaml` cannot
select them by a string key. The caller (CLI, project runner, executor)
constructs the store it needs and passes it to the executor:

- `NewMemoryStore()`: the default when no store is passed. It keeps a snapshot
  per session, and the last writer wins on commit. Capabilities: RandomAccess +
  Concurrent + Writable. It is not Persistent.
- `sqlitestore.New(path)` / `sqlitestore.NewFromDB(db, …)`
  (`core/blockstore/sqlitestore`): the SQLite-backed store. In a kapi project it
  uses the block-cache tables of the checkout's `work/store.db`. It is the
  default for kapi projects. It provides full ACID and persists across runs.
  The browser build runs the same store on SQLite's WebAssembly build.
- `NewFormatReaderStore(factory)`: wraps a `format.DataFormatReader` factory as
  a read-only store over one file. It is for a Go caller that runs a flow over
  a document that must not be written back: RandomAccess=true, Writable=false.
  Its `PutOverlay` returns `blockstore.ErrReadOnly`. No CLI command constructs
  it.

The executor receives the store through the `flow.WithBlockStore(s)` option
(default `NewMemoryStore()`). Tools never open the store directly.
