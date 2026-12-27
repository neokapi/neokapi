---
id: processing-engine
sidebar_position: 1
title: "The processing engine"
description: "A channel-based streaming pipeline processes content. Each tool runs in its own goroutine, buffered channels connect the tools, errgroup propagates errors and context handles cancellation."
keywords: [neokapi, architecture decision, processing engine, pipeline, goroutines, channels, errgroup, streaming, executor, flow definition]
---

import { PipelineDiagram } from "@neokapi/docs-shared";

# The processing engine

## Summary {#summary}

A channel-based streaming pipeline processes content. Each tool runs in its own
goroutine. Buffered channels connect the tools and apply backpressure
automatically. An `errgroup.Group` collects errors and propagates context
cancellation. Block parallelism within a tool, file and document concurrency,
and streaming observation each have a separate control. You declare a flow as a
graph of nodes and edges or as a list of steps. It runs as an ordered chain of
tools. The host that loads a definition works out that order. A parallel stage
inside the chain accepts a bounded number of Parts.

## Context {#context}

Go's goroutines and channels make it natural to build a pipeline as concurrent
stages connected by typed channels. Such a pipeline mixes CPU-bound work
(format parsing, checks) with IO-bound work (LLM calls, memory lookups). The
same pipeline also runs at several scales: a single file on a laptop, hundreds
of files in a batch, or a long-lived project with many documents processed in
parallel.

One data model must support two ways to build a flow. One is declarative (a
visual flow editor, human-readable YAML). The other is programmatic (the Go
library).

## Decision {#decision}

### Channel-based pipeline {#channel-based-pipeline}

Content moves through a channel-based concurrent pipeline:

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
these are a DataFormat reader and writer ([the format system](format-system.md)). A
project store, a `.kpz`, or an interchange file binds the same stream with no
reader or writer. Between the ends, each tool runs in its own goroutine.
Buffered channels provide backpressure. `errgroup.Group` coordinates error
handling across goroutines, and context cancellation reaches all stages.

Parts contain typed resources ([the content model](../foundations/content-model.md)).
Blocks contain translatable content. Data contains structural markup. Layers
group nested content. Media contains binary assets. Each tool declares which
resource types it handles. Other types pass through unchanged.

### Executor {#executor}

`flow.DefaultExecutor` runs each tool in its own goroutine. Buffered
channels connect adjacent tools. On a tool error, `errgroup` cancels the
shared context and returns the first error.

- `ExecuteWithChannels` runs one stream with the supplied tool instances.
  The caller feeds parts into the first channel. A file runner can do this
  from a format reader.
- `Execute` limits the number of items in progress with `MaxConcurrency`.
  It uses factories to create fresh tools per item when the flow supplies
  them. Otherwise it reuses the given instances. Tools that hold per-item
  state need a factory for parallel runs.

See [the executor entry points](../../implementation/engine/executor.md#entry-points)
for the input and lifecycle of each run.

Configuration uses the functional-options pattern:

```go
executor := flow.NewExecutor(
    flow.WithMaxConcurrency(8),
    flow.WithChannelSize(128),
    flow.WithCollectors(wordCounter, checkReport),
)
```

`flow.WithImmutabilityCheck` turns on the content-immutability check that runs
on each dispatch ([the tool system](tool-system.md)). It is a development and test aid.
It stays off unless a caller enables it.

### Parallel block processing {#parallel-block-processing}

IO-bound tools (LLM translation, remote checks) waste throughput when they
process one part at a time. `tool.ParallelBlockTool` runs the block handler of
a `*tool.BaseTool` on a fixed pool of N workers and keeps strict Part order. If
the wrapped tool has another concrete type, or has no typed block handler, it
runs through its own `Process`. A wrapped `SessionTool` keeps its
`SessionProcess`:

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

The wrapper accepts at most N blocks whose results have not yet reached the
output. It emits Parts in input order, whichever worker finishes first. A slow
block therefore holds back further input and the output keeps its order
([the dispatcher and its windows](../../implementation/engine/executor.md#parallel-block-tool)).

The inner tool can set a handler for a non-Block Part (Data, Media, Layer,
Group). That handler runs after every earlier block handler has finished and
before any later block starts. A handler that updates layer or group state
therefore never runs beside a block handler that reads it. A non-Block Part
with no handler passes through in order without that wait. Block handlers must
be safe to call concurrently for different blocks. They must also observe the
context they receive. On an error or cancellation, the wrapper cancels its
workers and waits for them before it returns.

Auto-parallelism is a **tool** property. Each tool declares
`ToolMeta.DefaultParallelBlocks` ([the tool system](tool-system.md)). The runner takes
the largest value across the flow's tools and wraps every tool at that width. A
project can set its own value, and `--parallel-blocks N` overrides both
(`--parallel-blocks 1` disables the wrapper). Only the LLM-backed tools declare
a default, so an ordinary rules-only flow runs sequentially with no
configuration. The wrapper parallelizes only the typed block handler of a plain
`*tool.BaseTool`. The LLM-backed and MT tools embed `BaseTool` in their own
types, so the wrapper runs each of them through its own `Process`. There, AI
translation and entity extraction use their own batching and concurrency
settings. In practice, a declared default widens the plain `BaseTool` steps
that share a flow with an LLM-backed tool.

### Batch executor {#batch-executor}

`flow.BatchExecutor` runs several pre-read files through a tool chain. It has
configurable file-level concurrency, a channel size per pipeline, resources
shared across files, and fail-fast cancellation
([its configuration](../../implementation/engine/executor.md#batch-executor-configuration)).

Each file gets new tool instances from ToolFactory functions, so state does not
leak between concurrent documents. Results come back in input file order,
whatever the completion order. Collectors run under a mutex, so aggregation
across files is thread-safe.

### Concurrency layering {#concurrency-layering}

Each execution layer has its own concurrency control:

| Layer             | Scope                  | Control                                 | Order                        |
| ----------------- | ---------------------- | --------------------------------------- | ---------------------------- |
| ParallelBlockTool | Blocks within one tool | N workers, at most N accepted blocks    | Strict Part order            |
| BatchExecutor     | Multiple files         | `FileConcurrency`                       | Results in input order       |
| Executor          | Multiple items         | `MaxConcurrency`                        | Collectors can run concurrently |
| TappingTool       | Observation            | Input and output interceptor goroutines | Sequential per tool boundary |

The channel capacities and the windows of each parallel stage limit the Parts
in flight inside one tool chain. The exception is a tool that buffers its
input. The limits count Parts, so a single large Block or a retained skeleton
can still use most of the memory ([what buffers, and what surrounds the chain](../../implementation/engine/executor.md#the-working-set-of-a-run)).

### The write stage {#the-write-stage}

A file run ends in the format writer. The writer's bytes reach the file through
the **file home** of the change contract
([the change contract](the-change-contract.md)). Every change set commits through the same
file home. The file runner (`flow.FileRunner`) takes a digest of the
destination before it reads anything. It then streams the writer's output into
a staged file next to the destination, with the destination's mode
(`filehome.Home.Produce`), and commits it. The commit takes the destination's
advisory lock. It renames the staged file onto the destination only if the
destination still has the content it had when the run began. If the
destination changed during the run (a person saved it, or a change set or
another run committed first), the runner keeps the destination as it is and
reports it as moved (`filehome.ErrMoved`). If the destination already has the
bytes the run produced, the runner leaves it alone. A tool or writer error
discards the staged file, so a failed run leaves no partial destination.

A step can leave a Part out of the run, and no later step receives it
([the tool system](tool-system.md)). If the writer writes over the layout of
the input, the runner puts the Part back in its place before the writer, as the
step received it. The file then keeps the text, and the run reports it by its
number in the document (`FileRunnerConfig.LeftOut`). If the output has another
format, the writer never receives the Part.

The runner never puts back a text that a later `redact` step has yet to read, or
one with withheld values that a later `unredact` step has yet to restore. The
run fails with an error that lists the texts by number, and writes no file. The
same holds for each text left out inside a pipeline that `LayerProcessor` runs
over an embedded layer, or by a step before such a pipeline. The steps in it have
no position in the run, so the runner treats it as one that can redact.

A run with no target language can write the file it reads (`Document.Edits`).
Before its first tool starts, the runner checks whether the writer can edit that
file in place (`format.CheckEdit`, [the format
system](format-system.md#edits-a-writer-can-write)). If the writer returns a
reason not to, the run fails for that file with that reason, and the file keeps
its bytes.

A run into a language reads the language of the destination before it reads the
document. A destination in another language keeps its bytes, and the
run fails for that file ([the format system](format-system.md)). A run that
writes a draft first is checked against the file the draft is delivered to
(`Documents.Destination`).

A caller that records what a run changed follows each document through
`FileRunnerConfig.Documents`. It receives every block as the block leaves the
reader and as it goes to the writer, and it commits the staged document itself.
The kapi host records each document a flow writes in a project as one
`content.edit`. When the destination moved, the host applies the run's changes
again through the change service. Under `--print-ops`, it commits through a
home that writes nothing and prints the change set the run would apply
([the change contract](the-change-contract.md#flows)). The kapi host passes in the home its
change service commits through. A flow and a change set that write one file
therefore take turns under one lock.

### Collectors and streaming collectors {#collectors-and-streaming-collectors}

Collectors aggregate results across documents (word counts, check reports, term
lists). They implement `Collect(ctx, item, parts)`, called after each document
completes, and `Result()` for the final aggregate. Collectors must be
thread-safe, because several documents can complete at the same time.

`StreamingCollector` extends `Collector` with `Observe(part)`. It observes
Parts inline without adding a pipeline stage. `TappingTool` wraps a tool and
its streaming collector. It intercepts output Parts and passes them to
`Observe()` synchronously before sending them downstream. This gives real-time
metrics without buffering the whole result set. The metrics, tracing and
tapping wrappers share one interceptor. Its input side stops waiting for input
once the context is cancelled or the inner tool returns. Its output side keeps
draining the inner tool, so an unguarded send in the inner tool still
completes. The wrapper waits for both sides before it returns. If the context
is cancelled and the inner tool reports no error, the wrapper returns the
context error.

### Flow tracing and visualization {#flow-tracing-and-visualization}

`flow.TraceRecorder` records timestamped events while a flow runs.
`flow.TracingTool` wraps each tool in the chain and records enter and exit
events with Part snapshots. The `--trace path/to/trace.json` flag on `kapi run`
enables tracing. The output is a `FlowTrace` JSON file that contains:

- **Nodes**: the tool chain with concurrency metadata
- **Events**: timestamped enter/exit events per Part
- **Part snapshots**: Part state before and after each node
- **Duration**: total flow execution time in microseconds

A browser-based view renders the trace as an animated flow diagram. It shows
particles moving through nodes, channel fill levels, and a separate lane for
each worker of a parallel tool. Playback supports variable-speed replay and
seeking.

### Observation seam {#observation-seam}

Tracing to a file is one use of a more general extension point. `core/observe`
defines a `Tracer` / `Span` interface with a no-op default and no dependency on
any telemetry library. It costs nothing until a host registers a tracer at
startup. `kapi` and the desktop register none. `flow.WrapWithSpans` wraps each
tool in a chain so that each tool invocation opens one span (`flow.tool`). The
file runner opens one span for each format read and write (`format.read`,
`format.write`). A `SessionTool` keeps its session path through the wrapper,
so a resumable run still resumes. Model provider calls open their own span
through the same interface ([Model and translation providers](model-providers.md)). The
engine opens one span per tool instead of one per Part. The cost therefore
grows with the few tools in a flow, and stays independent of the thousands of
Parts it moves.

### Flow definitions {#flow-definitions}

`flow.FlowDefinition` is a JSON/YAML-serializable struct. It stores a flow
graph (nodes and edges) and the tool configurations needed to rebuild a
runnable flow. This keeps the declarative description of a flow separate from
its runtime execution. The runtime `flow.Flow` is narrower than the graph. It
contains an ordered `[]tool.Tool` and connects each tool to the next, so a host
converts a definition into that order before anything runs.

Each `FlowNode` refers to a registered tool and contains its configuration and
its layout in the flow editor
([the node fields](../../implementation/engine/flow-steps-format.md#the-definition-graph)).

> **Bindings ([Flows and I/O binding](flows-and-io-binding.md)).** A flow's source and sink
> are bindings resolved from the invocation context (file, the project store, a
> `.kpz`, interchange import/export, or none), so the same flow runs over any
> origin. Every built-in flow graph contains tool nodes only. The graph
> describes composition. You run a single tool directly, without a one-tool
> flow around it.

Each `FlowEdge` connects a source node to a target node. A host that orders a
definition reports a cycle as an error. Each host path builds an ordered chain
from the definition in its own way
([how each host orders a definition](../../implementation/engine/flow-steps-format.md#ordering-a-definition)).
No path schedules branches concurrently or joins their results, so a flow that
you intend to run must be a linear chain.

The built-in flow catalog is a product concern. It lives in the host module
(`host/flowdef.BuiltInFlows`) and stays out of the engine. It covers
translation with guardrails, checks, memory reuse, pseudo-translation, the
media-to-subtitle paths, and the flows wrapped in redaction. For the full list
with each flow's steps, run `kapi flows` or see the generated
[command reference](/reference/commands/flows).

`kapi flows` lists only the *composed* (multi-tool) built-in flows. Each
single-tool definition appears as a top-level tool command instead.
`host/flowdef.FlowStore` saves user-created flow definitions as JSON files on
disk, grouped by source:

- `built-in`: ships with neokapi, immutable
- `user`: created by the user, stored in the user's config directory

A project declares its own named flows in the `flows:` block of its `kapi.yaml`.
They are not stored as files ([Flows and I/O binding](flows-and-io-binding.md)).

### Steps-based YAML format {#steps-based-yaml-format}

The steps format is the main way to write flows in YAML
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

Steps run in the order listed. The parser detects the shape (steps or graph),
and `StepsToGraph` compiles steps to a chain of nodes and edges. The parser
also accepts a `parallel:` block and compiles it to several nodes fed from the
same predecessor. That shape exists only in the definition model. None of the
host paths above runs it as concurrent branches.

The steps describe only the composition. A flow's source and sink are bindings
resolved at invocation (file, the project store, a `.kpz`, interchange, or
none; [Flows and I/O binding](flows-and-io-binding.md)). They are not fields of the flow
document.

### Fan-out and batching {#fan-out-and-batching}

`tool.Tee()` is a channel helper for Go callers. It sends the same Part pointer
to every output channel and waits on each receiver for backpressure. It closes
every output once its input closes or its context is cancelled. The executor
never builds a tee from graph edges. A caller that uses it manages the
branches' lifecycle. Concurrent receivers share each mutable Block, so they
must coordinate access to it.

The `batch` tool is a stage in a linear chain. It keeps blocks until it has the
configured number, then sends them on one by one. A non-block Part passes
through at once, ahead of any blocks the tool is keeping. The tools that call
batch-capable remote APIs and LLM prompts group blocks into one request
themselves ([Prompts and batching](../multilingual/prompts-and-batching.md)).

### Script step {#script-step}

The `script` tool runs user-provided JavaScript (ES5) with the goja runtime.
Each tool instance has its own `goja.Runtime`. This is safe because
`ToolFactory` gives one instance per goroutine. The JS API exposes `part`,
`emit()`, `skip()`, and `log()` for filtering and transforming parts. You can
write small custom transformations without Go code. `script` is in the **exec
class**, so a `kapi.yaml` cannot enable it without a person's approval
([Execution trust](execution-trust.md)).

### Terminology: Okapi → neokapi {#terminology-okapi--neokapi}

If you know the Okapi Framework, this table maps its concepts to the engine:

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

- Each tool runs concurrently, so one document's pipeline uses several CPU
  cores.
- Several documents run in parallel, up to `MaxConcurrency`.
- Backpressure is automatic. A slow tool fills its input channel, and that
  blocks the upstream tool without manual coordination.
- Context cancellation propagates cleanly through the whole chain.
- ToolFactories make sure parallel documents share no mutable state.
- Collectors aggregate across documents and keep the streaming model intact.
- Tool authors do not manage goroutines. The executor handles the lifecycle,
  and `ParallelBlockTool` adds parallelism inside a tool without any
  concurrency code in the tool. A slow block holds back at most N accepted
  blocks and 4N other Parts. A parallel stage therefore stays bounded when its
  workers finish out of order.
- `StreamingCollector` observes pipeline output in real time. It does not
  change the Part stream or add buffering stages.
- Flow tracing supports debugging and visualization after a run. It helps you
  understand tool behaviour and find bottlenecks.
- A host that orders a definition with `TopologicalOrder` reports a cycle
  before it builds any tool.
- JSON and YAML serialization supports import, export and version control of
  flow configurations.
- With steps-based YAML you can write flows without Go. The visual editor and
  the YAML share one graph representation. What runs is the ordered chain a
  host builds from that graph.

## Related {#related}

- [The content model](../foundations/content-model.md): the Part types that stream
- [The format system](format-system.md): readers that emit Parts, writers that consume them
- [The tool system](tool-system.md): the tools that make up a flow
- [Flows and I/O binding](flows-and-io-binding.md): reader and writer become source and sink bindings; a flow describes composition only
- [The plugin system](plugin-system.md): what a plugin adds to the engine: formats, segmenters, comment languages and connectors

## Implementation notes {#implementation-notes}

- [The executor and its parallel stages (core/flow, core/tool)](../../implementation/engine/executor.md): the parallel block tool's windows, the batch executor's configuration, and what buffers Parts
- [Flow Steps Format](../../implementation/engine/flow-steps-format.md): the steps format, the definition graph and how each host orders it
- [The file home (core/change/filehome)](../../implementation/engine/file-home.md): the file home a run's write stage commits through
- [Scaling the processing primitive](../../implementation/engine/scaling-processing.md): the processing primitive in-process, as a worker and as a daemon
