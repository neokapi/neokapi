---
sidebar_position: 14
id: archive-bindings
title: "Note: Archive fan-out and repack (core/container)"
description: How core/container walks, transforms and opens archive entries, what it holds in memory, and how each entry runs through the file runner.
keywords: [core/container, archive, ZIP, TAR, fan-out, repack, Walk, Transform, OpenEntry, implementation note]
architecture: ../../architecture/engine/flows-and-io-binding.md
---

# Archive fan-out and repack

Implements [Flows and I/O binding](../../architecture/engine/flows-and-io-binding.md).

## Reading and writing a container {#reading-and-writing-a-container}

The fan-out and repack are a small, provider-agnostic substrate (`core/container`:
`Walk` for an in-memory container, `Transform` for a streaming one, `OpenEntry`
for a single entry) with no dependency on the format registry or the flow engine;
the per-entry *processing* is injected by the caller. A read-only `archive`
reader is kept as the **inspection** face only: it surfaces each entry's content
so `kapi inspect bundle.zip` shows what is inside; it has no writer, because
processing an archive is a binding shape ([Flows and I/O binding](../../architecture/engine/flows-and-io-binding.md#6-archives-a-source-that-fans-out-a-sink-that-repacks)), not a format round-trip.

**Memory: the whole archive is never loaded.** `Transform` opens a ZIP with
random access (central directory plus seeks) and streams a TAR or TAR.GZ; it
visits one entry at a time, materialises an entry's bytes only when the processor
actually reads it (so untouched members are raw-copied for ZIP and piped through
for TAR, never buffered), and writes the output container incrementally. Peak
memory is a single entry, never the archive and never the full set of entries or
results. Each entry runs through `FileRunner.RunStream` (bytes in, bytes out),
with **no per-entry temp file** staged on disk. For a **streaming-capable** inner
format ([the format system](../../architecture/engine/format-system.md)) the entry is not even buffered whole: it
is read and written as a stream. A whole-document inner format is still buffered
for the duration of its own processing (that is the format engine's
whole-document contract), but only one entry is held at once. The inspection read
path is the one exception: the engine hands a format reader the buffered
document, so the read-only `archive` reader receives the archive bytes up front,
though it still streams entries one at a time via `Walk`.
