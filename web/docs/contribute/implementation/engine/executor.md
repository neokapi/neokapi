---
sidebar_position: 12
id: executor
title: "The executor and its parallel stages (core/flow, core/tool)"
description: How core/flow and core/tool bound a run, the dispatcher and reassembly windows of ParallelBlockTool, the BatchExecutor configuration, and which tools and callers buffer Parts.
keywords: [executor, ParallelBlockTool, BatchExecutor, BatchConfig, backpressure, working set, implementation note]
architecture: ../../architecture/engine/processing-engine.md
---

# The executor and its parallel stages

Implements [the processing engine](../../architecture/engine/processing-engine.md).

## Entry points {#entry-points}

Choose the entry point by where your input comes from.

| Input | Entry point | How it runs |
| --- | --- | --- |
| A file on disk | `FileRunner.RunFile` | Opens a format reader and writer and supplies the parts to the chain. |
| A stream of parts | `DefaultExecutor.ExecuteWithChannels` | Uses `Flow.Tools`. The caller feeds the input and reads the output. |
| Files already read into parts | `BatchExecutor.Execute` | Builds a chain per file from factories. Returns results in input order. |
| Items for a chain that generates its own output | `DefaultExecutor.Execute` | Runs a chain per item and passes its output to the collectors. The first input channel starts closed. This path does not read `Item.Input`. |

The `flow.Executor` interface exposes only `Execute`. The default implementation
uses tool factories for that method when there are any. Without factories
it reuses the same instances across items, so concurrent runs require
tools that can safely share their state. For `ExecuteWithChannels`, use
`AddTool`. A flow containing only factories passes the input through
unchanged on this path.

For a stream, let the feeder close the input. Give it a way to stop if
a tool fails before reading all the parts. For example, signal the
feeder through a separate channel when the output closes and have it
select on that channel as well as the send. Drain the output before
calling `wait()`. The executor returns a tool error or a session commit
error through `wait()`.

The default executor calls `SessionProcess` on a session tool when the
store is persistent. A batch run uses `Process` for every tool. See
[the tool interfaces](../../interfaces.md#tool-interfaces).

## Parallel block tool {#parallel-block-tool}

The dispatcher numbers every incoming Part. It accepts at most N blocks whose
results have not yet reached the output. A block keeps its place in that window
from the moment it is accepted until it is emitted. As a result, a slow first
block stops the dispatcher from reading more input, even when later blocks have
finished. Downstream backpressure therefore reaches the input.

Non-Block Parts count against a separate window of 4N. This keeps N blocks in
flight when a reader puts Data or Group Parts between them.

Reassembly keeps the accepted Parts in a ring and emits them in input order.
Downstream tools receive the Parts in the same order, whichever worker finished
first. A dropped Part advances the sequence and emits nothing.

## Batch executor configuration {#batch-executor-configuration}

`NewBatchExecutorWithOptions` uses one file at a time, a channel capacity
of 64 and cancellation on the first error. Use `WithBatchFailFast(false)`
to let the remaining files continue. Set `WithFileConcurrency` to
change the number of parallel files. The options constructor interprets
`WithFileConcurrency(0)` as the number of logical CPUs.

If you pass a `BatchConfig` directly to `NewBatchExecutor`, the zero value
of `FailFast` is false. Both constructors accept shared resources. The
executor closes them when `Execute` returns.

## Follow a written document {#follow-a-written-document}

`FileRunnerConfig.Documents` can supply a `Documents` implementation.
`Open` runs before reading a document. A nil follower uses the default
commit. For a non-nil `DocumentRun`, `Enter` and `Leave` can overlap
for different blocks. Protect any shared state the callbacks update.

The follower receives `Commit` once the writer has produced a staged
document. It determines whether to call the produced document's `Commit`.
A run that fails before reaching that point calls `Abort`. The executor
does not call `Abort` after invoking the follower's `Commit`, even if
that method returns an error.

## The working set of a run {#the-working-set-of-a-run}

The channel capacities and the windows of each parallel stage limit the number
of Parts in flight inside one tool chain. A tool that buffers its input is the
exception. Entity extraction in batched mode and media refine read all of a
document's Parts before they emit any. AI translation keeps the Parts of the
requests that run or are being filled, and the blocks around them
([Blocks beside a request](../multilingual/prompts-and-batching.md#nearby)). The
layer processor keeps one child layer in memory at a time.

A run's working set also depends on the code around the chain:

- `Execute` collects each document's output Parts.
- `BatchExecutor` takes pre-read Part slices and returns output slices.
- A file run feeds its reader concurrently only when the reader is a streaming
  reader and no pre-read content is supplied. It uses a streaming skeleton only
  when the writer also streams.

The limits count Parts. A single large Block or a retained skeleton can still
use most of the memory.
