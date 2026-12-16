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

The dispatcher numbers every incoming Part and admits at most N blocks whose
results have not yet reached the output. A block keeps its place in that window
from admission until it is emitted, so a slow first block stops the dispatcher
reading further input even when later blocks have finished, and downstream
backpressure propagates to the input. Non-Block Parts count against a separate window
of 4N, so N blocks stay in flight when a reader puts Data or Group Parts between
them. Reassembly holds the admitted Parts in a ring and emits them in input
order, so downstream tools see the same Part ordering whichever worker finished
first. A dropped Part advances the sequence and emits nothing.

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

The channel capacities and each parallel stage's windows bound the Parts in
flight inside one tool chain, except inside a tool that buffers its input. AI
translation and entity extraction in their batched mode, and media refine, read
a whole document's Parts before they emit any; the layer processor holds one
child layer at a time. A run's working set also depends on what surrounds the
chain: `Execute` collects each document's output Parts, `BatchExecutor`
takes pre-read Part slices and returns output slices, and a file run feeds its
reader concurrently only when the reader is a streaming reader and no pre-read
content is supplied, with a streaming skeleton only when the writer streams too.
The bounds count Parts, so a single large Block or a retained skeleton can still
dominate memory.
