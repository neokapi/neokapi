---
sidebar_position: 9
title: Pipeline
description: "What happens when a Go program runs a flow: how blocks move through the tools, what stops a run, and which entry point to use for a file, a stream or many documents."
keywords: [pipeline, Go, goroutines, channels, streaming, batch, execution engine]
---

import { FlowLab } from "@site/src/components/Lab/FlowBuilderRunner";
import { PipelineDiagram } from "@neokapi/docs-shared";

# Pipeline

The pipeline runs a [flow](/framework/flows) in a Go program. A reader splits the document
into [parts](/framework/content-model), each tool works on one part after another, and a
writer puts the document together again. The tools work at the same time: while one checks a
message, another can translate the next.

<PipelineDiagram
  animated
  channelLabel="parts"
  stages={[
    { label: "messages.json", channel: "bytes" },
    { label: "Reader", sub: "JSON", role: "io" },
    { label: "pseudo-translate", sub: "add test text", role: "translate" },
    { label: "qa", sub: "check the result", role: "qa" },
    { label: "Writer", sub: "JSON", role: "io", channel: "bytes" },
  ]}
/>

Run it here, and use **Step forward** to follow the `{name}` placeholder through the tools:

<FlowLab withRecordedTraces defaultScenarioId="pseudo" defaultSampleId="messages-json" />

## Choose an entry point {#configuring-the-executor}

| You have | Use |
| --- | --- |
| A file, or a stream of bytes | [`FileRunner`](/framework/go-quickstart#running-flows-instead-of-wiring-channels). It selects the reader and the writer. |
| Several documents that are already parts in memory | `BatchExecutor` |
| Parts that arrive one by one | `DefaultExecutor.ExecuteWithChannels` |

This program runs one tool on two documents:

```go
package main

import (
	"context"
	"fmt"
	"log"

	"github.com/neokapi/neokapi/core/flow"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/tool"
	"github.com/neokapi/neokapi/core/tools"
)

func main() {
	const locale = "qps"
	files := []flow.BatchFile{
		{URI: "menu", TargetLocale: locale, Parts: parts("Settings")},
		{URI: "help", TargetLocale: locale, Parts: parts("Open the menu")},
	}
	// Each function returns a new tool, because every document has its own.
	steps := []flow.ToolFactory{
		func() (tool.Tool, error) { return tools.NewPseudoTranslateFromConfig(nil, locale) },
	}

	batch := flow.NewBatchExecutorWithOptions(flow.WithFileConcurrency(4))
	results, err := batch.Execute(context.Background(), steps, files)
	if err != nil {
		log.Fatal(err)
	}
	for _, r := range results {
		for _, p := range r.Parts {
			if b, ok := p.Resource.(*model.Block); ok {
				fmt.Printf("%s: %s\n", r.URI, b.TargetText(locale))
			}
		}
	}
}

func parts(text string) []*model.Part {
	return []*model.Part{{Type: model.PartBlock, Resource: model.NewBlock("b1", text)}}
}
```

It prints one line per document, in the order of `files`, even if the second one finished
first. By default, a batch runs one document at a time and stops at the first error.
`WithFileConcurrency(0)` uses every CPU, and `WithBatchFailFast(false)` continues and returns
all errors.

With `ExecuteWithChannels`, you send parts to a channel and receive them from another.
Send and receive in separate goroutines. Close the input after the last part, and call the
`wait` function that you received, because it returns the error of the run.

## What runs at the same time {#layers-of-concurrency}

| | What it means | How to set it |
| --- | --- | --- |
| Tools | Each tool has its own goroutine and works on a different part. | Always |
| Blocks | One tool works on several blocks, and their order stays the same. | `parallel_blocks` in `kapi.yaml`, `--parallel-blocks` |
| Documents | Each document has its own set of tools. | `WithFileConcurrency`, `--concurrency` |

## Memory {#streaming-not-batching}

<span id="channels-and-backpressure" />

Between two tools there is room for 64 parts. If a tool is slow, the tools before it wait.
A large document therefore does not fill the memory, as long as its format can be read bit by
bit. Some formats need the whole document first, and some writers keep the original. The
memory of a run then grows with the document.

## Errors and cancellation {#error-handling-and-cancellation}

If a tool returns an error, the run stops and cancels the context of the other tools. You can
also cancel the context yourself, for example after a timeout. A tool of your own has to watch
the context [while it waits](/contribute/tool-authoring#overriding-process).

- `RunFile` writes to a temporary file first. After an error, the file on disk is the same as
  before.
- `RunStream` writes directly to your stream. After an error, a part of the document may be
  there already. If that matters, write to a buffer and check the error first.

## Collect results over all documents {#observation}

To count or summarize something, pass one or more `flow.Collector` values after the files in
`batch.Execute`. Each receives the parts of a document when it is finished. Documents that run
at the same time can arrive in any order.

## Related {#related-reading}

- [Use neokapi from Go](/framework/go-quickstart): a first program.
- [Write a tool](/contribute/tool-authoring): make your own.
- [Processing engine](/contribute/architecture/engine/processing-engine): the design.
