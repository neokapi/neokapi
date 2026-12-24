---
sidebar_position: 14
id: archive-bindings
title: "Note: Archive fan-out and repack (core/container)"
description: How core/container walks, transforms and opens archive entries, how much of an archive it keeps in memory, and how each entry runs through the file runner.
keywords: [core/container, archive, ZIP, TAR, fan-out, repack, Walk, Transform, OpenEntry, implementation note]
architecture: ../../architecture/engine/flows-and-io-binding.md
---

# Archive fan-out and repack

Implements [Flows and I/O binding](../../architecture/engine/flows-and-io-binding.md).

## Reading and writing a container {#reading-and-writing-a-container}

The fan-out and repack code is a small, provider-agnostic package
(`core/container`). It has three entry points: `Walk` for an in-memory
container, `Transform` for a streaming one, and `OpenEntry` for a single entry.
The package has no dependency on the format registry or the flow engine. The
caller supplies the processing for each entry.

A read-only `archive` reader exists for **inspection** only. It reads each
entry's content so that `kapi inspect bundle.zip` can show what is inside. It
has no writer. Processing an archive is a binding shape ([Flows and I/O
binding](../../architecture/engine/flows-and-io-binding.md#6-archives-a-source-that-fans-out-a-sink-that-repacks)),
and a format round-trip is a different thing.

**Memory: the whole archive is never loaded.** `Transform` opens a ZIP with
random access (central directory plus seeks) and streams a TAR or TAR.GZ. It
visits one entry at a time. It reads an entry's bytes into memory only when the
processor reads that entry. Untouched members are raw-copied for ZIP and piped
through for TAR, with no buffering. The output container is written
incrementally. Peak memory is a single entry. The archive, the full set of
entries and the full set of results are never in memory at once.

Each entry runs through `FileRunner.RunStream` (bytes in, bytes out). No
temporary file is written to disk for an entry. For a **streaming-capable**
inner format ([the format system](../../architecture/engine/format-system.md)),
the entry is read and written as a stream and is never buffered whole. A
whole-document inner format is buffered while it is processed, because the
format engine's whole-document contract requires that. So is an entry whose
writer rebuilds the document from the original (OpenXML, ODF, EPUB): an entry
has no path to open, so the writer gets its bytes. Even then, only one entry is
in memory at a time.

`RunStream` wraps a failure to read an entry in `flow.InputError`. The host
copies such an entry through unchanged and prints a warning, or fails the run
under `--fail-on-unknown`. Any other error fails the run.

The inspection read path is the one exception. The engine passes a format
reader the buffered document, so the read-only `archive` reader receives the
archive bytes up front. It still streams entries one at a time through `Walk`.
