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

## Minimal implementation {#minimal-implementation}

```go
import (
    "github.com/neokapi/neokapi/core/blockstore"
    "github.com/neokapi/neokapi/core/tool"
)

// Compile-time assertion catches accidental drift.
var _ tool.SessionTool = (*MyTool)(nil)

func (t *MyTool) SessionProcess(
    ctx context.Context,
    sess blockstore.Session,
    in <-chan *model.Part,
    out chan<- *model.Part,
) error {
    overlayKind := blockstore.TargetOverlayKind(t.targetLocale) // "targets/<locale>", canonical
    caps := sess.Capabilities()

    for {
        select {
        case <-ctx.Done():
            return ctx.Err()
        case part, ok := <-in:
            if !ok {
                return nil
            }
            // Skip logic, expensive work, overlay write...
            if err := t.handle(ctx, sess, caps.RandomAccess, overlayKind, part); err != nil {
                return err
            }
            select {
            case out <- part:
            case <-ctx.Done():
                return ctx.Err()
            }
        }
    }
}
```

The per-block helper checks capabilities, reads the overlay, runs
the core work and writes the overlay back. A stored target is written back to
the block through `tool.WriteAs`. `change.ApplyBlock` then applies it as an
operation by the tool, like any other write
([the tool system](/contribute/architecture/engine/tool-system)). Calling a
model setter on the block directly would skip that step:

```go
func (t *MyTool) handle(ctx context.Context, sess blockstore.Session, ra bool, kind string, part *model.Part) error {
    block, ok := part.Resource.(*model.Block)
    if !ok || !block.Translatable || block.ID == "" {
        _, err := t.doTheWork(part)
        return err
    }

    // The overlay key: unique per source file inside a project, the block id
    // in a single-document run.
    key := blockstore.OverlayKey(ctx, block.ID, block.SourceText())

    // Hydrate from cache when the stored target answers this source.
    if ra {
        if sc, err := sess.GetOverlay(kind, key); err == nil && len(sc.Payload) > 0 {
            var cached blockstore.TargetOverlay
            if json.Unmarshal(sc.Payload, &cached) == nil &&
                cached.Source == blockstore.SourceStamp(block.SourceText()) && len(cached.Runs) > 0 {
                return tool.WriteAs(ctx, block, t.ToolName, func(v tool.VariantView) error {
                    v.SetTargetRuns(t.targetLocale, cached.Runs)
                    return nil
                })
            }
        }
    }

    // Do the expensive work.
    if _, err := t.doTheWork(part); err != nil {
        return err
    }

    // Cache the result for next time.
    if runs := block.TargetRuns(t.targetLocale); len(runs) > 0 {
        payload, _ := json.Marshal(blockstore.TargetOverlay{
            Runs:   runs,
            Source: blockstore.SourceStamp(block.SourceText()),
        })
        if err := sess.PutOverlay(blockstore.Overlay{
            Kind:      kind,
            BlockHash: key,
            Payload:   payload,
        }); err != nil && !errors.Is(err, blockstore.ErrReadOnly) {
            return fmt.Errorf("my-tool: write overlay: %w", err)
        }
    }
    return nil
}
```

Before a real producer reuses a stored target, it also compares the stored
configuration with the configuration it would send now
(`TargetOverlay.Config`, `TargetOverlay.ReusableFor`).
`core/ai/tools/translate.go` does this.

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
(`blockstore.SourceStamp`). The overlay key identifies a block by file and id
and contains nothing about its wording. An overlay without a source stamp is
therefore never reused. A merge treats it as stale and writes none of it.

`origin` contains the provenance that the producer recorded, including the
`ContextFingerprint` of the governing context. Most target formats have no
place to store it. A convergence records it beside each target it writes, as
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

If your tool has a concurrent or batched path (like `translate`
with `batchSize > 1` or `concurrency > 1`), wrap that path. Filter
cached blocks out at the **input**, and write overlays at the
**output**. Example:
`core/ai/tools/translate.go::processBatchedWithSession`.

## Store providers {#store-providers}

The providers are plain constructors in `core/blockstore`. A recipe cannot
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
