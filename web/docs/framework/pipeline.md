---
sidebar_position: 9
title: Pipeline
description: "How neokapi passes document parts through a flow, when it buffers a document and which Go entry point to use for a file, stream or batch."
keywords: [pipeline, goroutines, channels, concurrent, streaming, errgroup, execution engine]
---

import { FlowLab } from "@site/src/components/Lab/FlowBuilderRunner";
import { PipelineDiagram } from "@neokapi/docs-shared";

# Pipeline

Suppose you need to preview a message catalog and check the generated text.
The [flow](/framework/flows) specifies the order of the tools. The pipeline
passes each [part](/framework/content-model) through them in that order.
While one tool checks a message, another can prepare the next one.

<PipelineDiagram
  animated
  channelLabel="parts"
  stages={[
    { label: "messages.json", channel: "bytes" },
    { label: "Reader", sub: "JSON", role: "io" },
    { label: "pseudo-translate", sub: "add test text", role: "translate" },
    { label: "qa", sub: "check the result", role: "qa" },
    { label: "Writer", sub: "JSON", role: "io", channel: "bytes" },
    { label: "Preview" },
  ]}
/>

The reader and writer are the file [bindings](/framework/flows#source-and-sink-the-flows-ends).
The same tools can also process parts supplied by a project store or an
interchange file.

:::tip Follow the greeting through the flow
Run the sample in your browser. Inspect the `pseudo-translate` step and look
for the `{name}` placeholder. Compare the input and output at the sink.
Use **Step forward** to replay one event at a time. You can also load a
recorded trace to examine a run captured outside the browser.
:::

<FlowLab withRecordedTraces defaultScenarioId="pseudo" defaultSampleId="messages-json" />

## When the reader can stream {#streaming-not-batching}

For a JSON round trip, a streaming reader can pass parts to the tools while it
continues reading. The writer can then reconstruct the file as edited parts
arrive. The [Go preview example](/framework/go-quickstart) runs this way.

Some readers need the whole document. The file runner collects their parts
before running the tools. A writer can also need the original bytes or retain
parts until it has enough information to write the output. A limit on the
channel buffer bounds the queue between stages. The total memory for a run
also depends on the format and tools.

## Channels and backpressure {#channels-and-backpressure}

The executor runs each tool in a goroutine. It connects adjacent tools with
a buffered channel that holds 64 parts by default. When a slow stage fills
its input queue, the upstream stage waits until there is room. This is
backpressure.

A tool reads its input until the channel closes and it has processed the
remaining parts. The executor closes the output channel when the tool returns.
If you [write a tool](/contribute/tool-authoring), leave that channel open for
the executor to close.

## Error handling and cancellation {#error-handling-and-cancellation}

If a tool returns an error, the executor cancels the context shared by the
tool stages. A caller can also cancel the run, for example when a request
times out. A custom tool must observe cancellation while waiting on a
channel or an external service.

With `RunStream`, the destination may already contain part of the output when
an error occurs. If your application needs a complete document before it can
publish a result, stage the output and check the error first. For a file on
disk, `FileRunner.RunFile` stages the output and checks for changes to the
destination before committing it.

## Layers of concurrency {#layers-of-concurrency}

| Layer | What can run concurrently |
| --- | --- |
| Stages | Tools handle different parts of the same document. |
| Blocks | A [tool](/framework/tools) can process several blocks in parallel and restore their order before passing them on. |
| Documents | The batch executor processes multiple sets of parts. It creates tools for each document through factories. |

## Configuring the executor {#configuring-the-executor}

For a file or a stream of bytes, use the [file runner](/framework/go-quickstart#running-flows-instead-of-wiring-channels).
For parts that you already have in memory, create a `flow.BatchFile` per
document. Give the batch executor a slice of `flow.ToolFactory` functions.
Each function should return a fresh tool for one document.

```go
batch := flow.NewBatchExecutorWithOptions(
    flow.WithFileConcurrency(4),
    flow.WithBatchChannelSize(64),
    flow.WithBatchFailFast(true),
)
results, err := batch.Execute(ctx, factories, files)
```

On success, the results contain the processed parts in input document order.
The options constructor defaults to one document at a time. Set
`WithFileConcurrency(0)` to use the CPU count. With fail-fast enabled, the
first error cancels the batch. Disable it to collect errors in input order.

For a live stream of parts, `DefaultExecutor.ExecuteWithChannels` connects the
tools in `Flow.Tools`. Feed the input and drain the output concurrently.
Close the input when you finish sending, then call the returned wait function
to check for errors. Arrange for the sender to stop if the output closes
early.

The separate `DefaultExecutor.Execute` method starts a tool chain per item
with an empty input channel. Supplying `Item.Input` and `Item.OutputPath`
alone performs no file I/O.

## Observation {#observation}

A collector can aggregate information across documents.
Pass collectors after the files in `batch.Execute`. They receive each
document's output parts when processing finishes. With parallel documents,
collectors can see results in a different order from the returned slice.

## Related reading {#related-reading}

- [Content model](/framework/content-model) describes the parts each stage receives.
- [Processing engine](/contribute/architecture/engine/processing-engine) explains the design.
