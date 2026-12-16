---
sidebar_position: 12
id: executor
title: "Note: The executor and its parallel stages (core/flow, core/tool)"
description: How core/flow and core/tool bound a run, the dispatcher and reassembly windows of ParallelBlockTool, the BatchExecutor configuration, and which tools and callers buffer Parts.
keywords: [executor, ParallelBlockTool, BatchExecutor, BatchConfig, backpressure, working set, implementation note]
architecture: ../../architecture/engine/processing-engine.md
---

# The executor and its parallel stages

Implements [the processing engine](../../architecture/engine/processing-engine.md).

## Parallel block tool {#parallel-block-tool}

The dispatcher numbers every incoming Part. It accepts at most N blocks whose
results have not yet reached the output. A block keeps its place in that window
from the moment it is accepted until it is emitted. As a result, a slow first
block stops the dispatcher from reading more input, even when later blocks have
finished. Downstream backpressure therefore reaches the input.

Non-Block Parts count against a separate window of 4N. This keeps N blocks in
flight when a reader puts Data or Group Parts between them.

Reassembly keeps the accepted Parts in a ring and emits them in input order.
Downstream tools see the same Part order, whichever worker finished first. A
dropped Part advances the sequence and emits nothing.

## Batch executor configuration {#batch-executor-configuration}

`flow.BatchExecutor` processes multiple pre-read files through a tool chain with
configurable file-level concurrency:

```go
type BatchConfig struct {
    FileConcurrency int         // max files processed in parallel (default: 1)
    ChannelSize     int         // per-pipeline channel buffer size (default: 64)
    SharedResources []io.Closer // resources shared across files (closed at end)
    FailFast        bool        // cancel remaining on first error (default: true)
}
```

## The working set of a run {#the-working-set-of-a-run}

The channel capacities and the windows of each parallel stage limit the number
of Parts in flight inside one tool chain. A tool that buffers its input is the
exception. AI translation and entity extraction in batched mode, and media
refine, read all of a document's Parts before they emit any. The layer
processor keeps one child layer in memory at a time.

A run's working set also depends on the code around the chain:

- `Execute` collects each document's output Parts.
- `BatchExecutor` takes pre-read Part slices and returns output slices.
- A file run feeds its reader concurrently only when the reader is a streaming
  reader and no pre-read content is supplied. It uses a streaming skeleton only
  when the writer also streams.

The limits count Parts. A single large Block or a retained skeleton can still
use most of the memory.
