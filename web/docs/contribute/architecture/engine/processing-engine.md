---
id: processing-engine
sidebar_position: 1
title: "The processing engine"
description: "Content is processed by a channel-based streaming pipeline: each tool runs in its own goroutine, connected by buffered channels, with errgroup for error propagation and context for cancellation."
keywords: [neokapi, architecture decision, processing engine, pipeline, goroutines, channels, errgroup, streaming, executor, flow definition]
---

import { PipelineDiagram } from "@neokapi/docs-shared";

# The processing engine

## Summary {#summary}

Content is processed by a channel-based streaming pipeline. Each tool runs in
its own goroutine; tools are connected by buffered channels that provide
automatic backpressure. An `errgroup.Group` coordinates errors and propagates
context cancellation. Block parallelism within a tool, file and document
concurrency, and streaming observation each have their own control. A flow is
declared as a graph of nodes and edges or as a list of steps, and it runs as an
ordered chain of tools: the host that loads a definition derives that order,
and a parallel stage inside the chain admits a bounded number of Parts.

## Context {#context}

Go's goroutines and channels make it natural to structure a pipeline as
concurrent stages connected by typed channels. Such a pipeline mixes CPU-bound
work (format parsing, checks) with IO-bound work (LLM calls, memory lookups).
The same pipeline must also be driven at several scales: a single file on a
laptop; hundreds of files in a batch; a long-lived project with many documents
processed in parallel.

It must also support both declarative authoring (a visual flow editor,
human-readable YAML) and programmatic construction (the Go library) from one
data model.

## Decision {#decision}

### Channel-based pipeline {#channel-based-pipeline}

Content flows through a channel-based concurrent pipeline:

<PipelineDiagram
  animated
  stages={[
    { label: "Source", sub: "binding", role: "io" },
    { label: "Tool 1", note: "goroutine" },
    { label: "Tool 2", note: "goroutine" },
    { label: "⋯" },
    { label: "Sink", sub: "binding", role: "io" },
  ]}
/>

Content enters through a **source** binding and leaves through a **sink**
binding ([Flows and I/O binding](flows-and-io-binding.md)). For the default `file` binding
these are a DataFormat reader and writer ([the format system](format-system.md)); a
project store, a `.kpz`, or an interchange file bind the same stream with no
reader or writer. Between the ends, each tool runs in its own goroutine.
Buffered channels provide backpressure. `errgroup.Group` coordinates error
handling across goroutines, and context cancellation propagates to all stages.

Parts carry typed resources ([the content model](../foundations/content-model.md)):
Blocks contain translatable content, Data carries structural markup, Layers
group nested content, Media holds binary assets. Tools declare which resource
types they handle; the rest pass through unchanged.

### Executor {#executor}

`flow.DefaultExecutor` orchestrates tool chains using the goroutine-per-tool
model:

- Each tool in the chain runs in its own goroutine.
- Buffered channels (configurable size) connect adjacent tools.
- `errgroup` collects the first error and cancels the shared context.
- Parallel document processing is bounded by a semaphore worker pool.
- `ToolFactories` create fresh tool instances per document, so concurrent
  documents never share mutable tool state.

Configuration uses the functional-options pattern:

```go
executor := flow.NewExecutor(
    flow.WithMaxConcurrency(8),
    flow.WithChannelSize(128),
    flow.WithCollectors(wordCounter, checkReport),
)
```

`flow.WithImmutabilityCheck` turns on the per-dispatch content-immutability
backstop for a run ([the tool system](tool-system.md)); it is dev/test tooling and is
off unless a caller enables it.

### Parallel block processing {#parallel-block-processing}

For IO-bound tools (LLM translation, remote checks), sequential per-part
processing underutilizes throughput. `tool.ParallelBlockTool` runs the block
handler of a `*tool.BaseTool` on a fixed pool of N workers while preserving
strict Part order. A wrapped tool of another concrete type, or one with no typed
block handler, runs through its own `Process`, and a wrapped `SessionTool` keeps
its `SessionProcess`:

<PipelineDiagram
  stages={[
    { label: "Input" },
    { label: "Dispatcher", sub: "seq numbers · N blocks admitted", role: "annotate" },
    {
      role: "translate",
      parallelLabel: "fixed pool · N workers",
      lanes: [{ label: "Worker 1" }, { label: "Worker 2" }, { label: "Worker N" }],
    },
    { label: "Reassembly", sub: "bounded ring · in order", role: "annotate" },
    { label: "Output" },
  ]}
/>

The wrapper admits at most N blocks whose results have not yet reached the
output, and emits Parts in input order whichever worker finished first, so a
slow block holds back further input rather than reordering the output
([the dispatcher and its windows](../../implementation/engine/executor.md#parallel-block-tool)).

When the inner tool sets a handler for a non-Block Part (Data, Media, Layer,
Group), that handler runs after every earlier block handler has finished and
before any later block starts, so a handler that updates layer or group state
never runs beside a block handler that reads it. A non-Block Part with no
handler passes through in order without that wait. Block handlers must be safe
to call concurrently for distinct blocks and must observe the context they
receive: on an error or cancellation the wrapper cancels its workers and joins
them before it returns.

Auto-parallelism is a **tool** property. Each tool declares
`ToolMeta.DefaultParallelBlocks` ([the tool system](tool-system.md)); the runner takes
the maximum across the flow's tools and wraps every tool at that width. A
project may pin its own value, and `--parallel-blocks N` overrides both
(`--parallel-blocks 1` disables the wrapper). The tools that declare a default
are the LLM-backed ones, so an ordinary rules-only flow runs sequentially with
no configuration. The wrapper parallelizes the typed block handler of a plain
`*tool.BaseTool` only. The LLM-backed and MT tools embed `BaseTool` in types of
their own, so the wrapper runs each of them through its own `Process`, where AI
translation and entity extraction have their own batching and concurrency
settings. A declared default therefore widens the plain `BaseTool` steps that
share a flow with an LLM-backed tool.

### Batch executor {#batch-executor}

`flow.BatchExecutor` processes multiple pre-read files through a tool chain with
configurable file-level concurrency, a per-pipeline channel size, resources
shared across files, and fail-fast cancellation
([its configuration](../../implementation/engine/executor.md#batch-executor-configuration)).

Each file gets fresh tool instances from ToolFactory functions, preventing state
leakage between concurrent documents. Results are returned in input file order
regardless of completion order. Collectors are called with mutex protection for
thread-safe aggregation across files.

### Concurrency layering {#concurrency-layering}

Each execution surface has its own concurrency control:

| Layer             | Scope                  | Control                                 | Order                        |
| ----------------- | ---------------------- | --------------------------------------- | ---------------------------- |
| ParallelBlockTool | Blocks within one tool | N workers, at most N admitted blocks    | Strict Part order            |
| BatchExecutor     | Multiple files         | FileConcurrency semaphore               | File order preserved         |
| Executor          | Multiple documents     | MaxConcurrency semaphore                | Document order preserved     |
| TappingTool       | Observation            | Input and output interceptor goroutines | Sequential per tool boundary |

The channel capacities and each parallel stage's windows bound the Parts in
flight inside one tool chain, except inside a tool that buffers its input. The
bounds count Parts, so a single large Block or a retained skeleton can still
dominate memory ([what buffers, and what surrounds the chain](../../implementation/engine/executor.md#the-working-set-of-a-run)).

### The write stage {#the-write-stage}

A file run ends in the format writer, and the writer's bytes reach the file
through the **file home** of the change contract
([the change contract](the-change-contract.md)), the place every change set commits too.
The file runner (`flow.FileRunner`) digests the destination before it reads
anything, streams the writer's output into a file staged beside the
destination with the destination's mode (`filehome.Home.Produce`), and commits
it: under the destination's advisory lock, the staged file is renamed onto the
destination only while the destination still holds what it held when the run
began. A destination that changed while the run worked (a person saved it, a
change set or another run committed first) keeps what it holds, and the run
reports it as moved (`filehome.ErrMoved`). A destination that already holds the
bytes the run produced is left as it is. A tool or writer error discards the
staged file, so a failed run leaves no partial destination.

A caller that keeps a record of what a run changed follows each document
through `FileRunnerConfig.Documents`: it receives every block as it leaves the
reader and as it is passed to the writer, and it commits the staged document itself.
The kapi host records each document a flow writes in a project as one
`content.edit`, applies the run's changes again through the change service when
the destination moved, and, under `--print-ops`, commits through a home that
writes nothing and prints the change set the run would apply
([the change contract](the-change-contract.md#flows)). The kapi host passes the home its
change service commits through, so a flow and a change set writing one file
take turns under one lock.

### Collectors and streaming collectors {#collectors-and-streaming-collectors}

Collectors aggregate results across documents (word counts, check reports, term
lists). They implement `Collect(ctx, item, parts)`, called after each document
completes, and `Result()` for the final aggregate. Collectors must be
thread-safe since multiple documents may complete concurrently.

`StreamingCollector` extends `Collector` with `Observe(part)` for inline
observation without adding a pipeline stage. `TappingTool` wraps a tool and its
streaming collector: output Parts are intercepted and passed to `Observe()`
synchronously before forwarding downstream. This enables real-time metrics
without buffering the entire result set. The metrics, tracing and tapping
wrappers share one interceptor: its input side stops waiting for input once the
context is cancelled or the inner tool returns, its output side keeps draining
the inner tool so a send the inner tool does not guard still completes, and
both are joined before the wrapper returns. A cancelled context surfaces as the
context error when the inner tool reports none.

### Flow tracing and visualization {#flow-tracing-and-visualization}

`flow.TraceRecorder` captures timestamped events during flow execution.
`flow.TracingTool` wraps each tool in the chain and records enter/exit events
with Part snapshots. The `--trace path/to/trace.json` flag on `kapi run` enables
tracing. The output is a `FlowTrace` JSON file containing:

- **Nodes**: the tool chain with concurrency metadata
- **Events**: timestamped enter/exit events per Part
- **Part snapshots**: Part state before and after each node
- **Duration**: total flow execution time in microseconds

A browser-based visualization renders the trace as an animated flow diagram with
particles moving through nodes, channel fill indicators, and worker lane
separation for parallel tools. The playback engine supports variable-speed replay
and seeking.

### Observation seam {#observation-seam}

Tracing to a file is one consumer of a more general seam. `core/observe`
defines a `Tracer` / `Span` interface with a no-op default and no dependency on
any telemetry library, so it costs nothing until a host registers a tracer at
startup; `kapi` and the desktop register none. `flow.WrapWithSpans` wraps each
tool in a chain so that one span opens per tool invocation (`flow.tool`), and
the file runner opens one per format read and write (`format.read`,
`format.write`). A `SessionTool` keeps its session path through the wrapper, so
a resumable run still resumes. Model provider calls carry their own span through
the same seam ([Model and translation providers](model-providers.md)). One span per tool rather than
per Part keeps the cost proportional to the handful of tools a flow has, not the
thousands of Parts it moves.

### Flow definitions {#flow-definitions}

`flow.FlowDefinition` is a JSON/YAML-serializable struct that captures a flow
graph (nodes + edges) and the tool configurations needed to reconstruct a
runnable flow. This separates the declarative description of a flow from its
runtime execution. The runtime `flow.Flow` is narrower than the graph: it holds
an ordered `[]tool.Tool` and connects each tool to the next, so a host turns a
definition into that order before anything runs.

Each `FlowNode` names a registered tool and carries its configuration and its
layout in the flow editor
([the node fields](../../implementation/engine/flow-steps-format.md#the-definition-graph)).

> **Bindings ([Flows and I/O binding](flows-and-io-binding.md)).** A flow's source and sink
> are bindings resolved from invocation context (file, the project store, a
> `.kpz`, interchange import/export, or none), so the same flow runs over any
> origin. Every built-in flow graph carries tool nodes only. The graph is
> composition; a single tool is invoked directly, not wrapped in a one-tool flow.

Each `FlowEdge` connects a source node to a target node. A host that orders a
definition reports a cycle as an error, and each host path derives an ordered
chain from the definition in its own way
([how each host orders a definition](../../implementation/engine/flow-steps-format.md#ordering-a-definition)).
No path schedules branches concurrently or joins their results, so a flow meant
to run is a linear chain.

The built-in flow catalog is a product concern and is in the host module
(`host/flowdef.BuiltInFlows`), not in the engine. It covers translation with
guardrails, checks, memory reuse, pseudo-translation, the media-to-subtitle
paths, and the redaction-bracketed flows; the authoritative list with each
flow's steps is `kapi flows` and the generated
[command reference](/reference/commands/flows).

`kapi flows` lists only the *composed* (multi-tool) built-in flows, because
single-tool definitions are surfaced as top-level tool commands rather than as
flows. `host/flowdef.FlowStore` persists user-created flow definitions as JSON
files on disk, distinguished by source:

- `built-in`: ships with neokapi, immutable
- `user`: created by the user, stored in the user's config directory

A project's own named flows are declared in its recipe's `flows:` block rather
than stored as files ([Flows and I/O binding](flows-and-io-binding.md)).

### Steps-based YAML format {#steps-based-yaml-format}

A human-friendly steps format is the primary authoring surface for flows in YAML
([the tool system](tool-system.md)):

```yaml
apiVersion: v1
kind: FlowDefinition
metadata:
  name: Production Pipeline
spec:
  steps:
    - tool: recycle
      config: { fill_if_target_is_empty: true }
    - tool: translate
      config: { provider: anthropic }
    - tool: qa
```

Steps run in the order listed. The parser auto-detects the shape (steps vs
graph), and `StepsToGraph` compiles steps to a chain of nodes and edges. It also
accepts a `parallel:` block and compiles it to several nodes fed from the same
predecessor; that shape exists in the definition model only, and none of the
host paths above executes it as concurrent branches.

The steps carry only the composition. A flow's source and sink are bindings
resolved at invocation (file, the project store, a `.kpz`, interchange, or none;
[Flows and I/O binding](flows-and-io-binding.md)) rather than fields of the flow document.

### Fan-out and batching {#fan-out-and-batching}

`tool.Tee()` is a channel helper for a Go caller: it forwards the same Part
pointer to every output channel, takes backpressure from each receiver, and
closes every output once its input closes or its context is cancelled. The
executor never wires it from graph edges. A caller that uses it owns the
branches' lifecycle, and concurrent receivers share each mutable Block, so they
must coordinate access to it.

The `batch` tool is a stage in a linear chain. It holds blocks until it has the
configured number, then forwards them one by one; a non-block Part passes
through at once, ahead of any blocks it holds. Grouping blocks into one request
for batch-capable remote APIs and LLM prompts happens inside the tools that call
them ([Prompts and batching](../multilingual/prompts-and-batching.md)).

### Script step {#script-step}

The `script` tool runs user-provided JavaScript (ES5) via the goja runtime. Each
tool instance owns its own `goja.Runtime`, which is safe because `ToolFactory`
gives one instance per goroutine. The JS API exposes `part`, `emit()`, `skip()`,
and `log()` for filtering and transforming parts: lightweight custom
transformations without Go code. `script` is in the **exec class**: a recipe
cannot arm it silently ([Execution trust](execution-trust.md)).

### Terminology: Okapi → neokapi {#terminology-okapi--neokapi}

For readers familiar with the Okapi Framework, the engine maps to Okapi concepts
as follows:

| Okapi (Java)                    | neokapi (Go)               |
| ------------------------------- | -------------------------- |
| Filter                          | DataFormat (Reader/Writer) |
| Step                            | Tool                       |
| Pipeline                        | Flow                       |
| PipelineDriver                  | Executor                   |
| Event                           | Part                       |
| TextUnit                        | Block                      |
| TextFragment                    | Run sequence (`[]Run`)     |
| Code                            | Run                        |
| StartSubDocument/StartSubFilter | Child Layer                |

## Consequences {#consequences}

- Each tool runs concurrently; multi-core CPUs are utilized within a single
  document's pipeline.
- Multiple documents process in parallel, bounded by `MaxConcurrency`.
- Backpressure is automatic: a slow tool causes its input channel to fill, which
  blocks the upstream tool without manual coordination.
- Context cancellation cleanly propagates through the entire chain.
- ToolFactories ensure no shared mutable state between parallel documents.
- Collectors provide cross-document aggregation without breaking the streaming
  model.
- Tool authors do not manage goroutines; the executor handles lifecycle, and
  `ParallelBlockTool` supplies intra-tool parallelism without any concurrency
  code in the tool. A slow block holds back at most N admitted blocks and 4N
  other Parts, so a parallel stage stays bounded when its workers finish out of
  order.
- `StreamingCollector` enables real-time observation of pipeline output without
  modifying the Part stream or adding buffering stages.
- Flow tracing enables post-hoc debugging and visualization, helping users
  understand tool behaviour and identify bottlenecks.
- A host that orders a definition with `TopologicalOrder` reports a cycle before
  it builds any tool.
- JSON and YAML serialization supports import/export and version control of flow
  configurations.
- Steps-based YAML makes flow authoring accessible without Go; the visual editor
  and the YAML share one graph representation, and what runs is the ordered
  chain a host derives from it.

## Related {#related}

- [The content model](../foundations/content-model.md): the Part types that stream
- [The format system](format-system.md): readers that emit Parts, writers that consume them
- [The tool system](tool-system.md): the tools that make up a flow
- [Flows and I/O binding](flows-and-io-binding.md): reader/writer become source/sink bindings; a flow is composition only
- [The plugin system](plugin-system.md): what a plugin adds to the engine: formats, segmenters, comment languages and connectors

## Implementation notes {#implementation-notes}

- [The executor and its parallel stages (core/flow, core/tool)](../../implementation/engine/executor.md): the parallel block tool's windows, the batch executor's configuration, and what buffers Parts
- [Flow Steps Format](../../implementation/engine/flow-steps-format.md): the steps format, the definition graph and how each host orders it
- [The file home (core/change/filehome)](../../implementation/engine/file-home.md): the file home a run's write stage commits through
- [Scaling the processing primitive](../../implementation/engine/scaling-processing.md): the processing primitive in-process, as a worker and as a daemon
