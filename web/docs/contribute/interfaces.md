---
sidebar_position: 2
title: Interface Reference
description: Choose a Go interface for reading files, checking blocks or running a flow. Includes a complete example that marks a block with a missing translation.
keywords: [interface reference, DataFormatReader, DataFormatWriter, Tool, Executor, Go interfaces, neokapi]
---

# Interface Reference

Choose the smallest interface that gives your code the access it needs.

| Task | Start with |
| --- | --- |
| Read or reconstruct a file | [`DataFormatReader` or `DataFormatWriter`](#data-format-interfaces) |
| Check a block for a missing translation | [`BaseTool.Annotate`](#mark-a-missing-translation) |
| Write a translation or propose a source edit | [`BaseTool.Produce` or `BaseTool.Transform`](#tool-interfaces) |
| Consult earlier results in a project | [`SessionTool`](#sessiontool-random-access-to-project-block-state) |
| Run tools on a stream or file | [Flow entry points](#flow-interfaces) |
| Connect a separate process | [Plugin protocols](#plugin-protocols) |

Source links point to `main`. For the exact declarations in your checkout,
use `go doc` at the repository root. For example, `go doc ./core/format DataFormatReader`
lists the embedded interfaces. Follow one with `go doc ./core/format PartReader`.

## Content model {#content-model}

### Part (the streaming unit) {#part-the-streaming-unit}

A [`model.Part`](https://github.com/neokapi/neokapi/blob/main/core/model/part.go)
pairs a `PartType` with a [`Resource`](https://github.com/neokapi/neokapi/blob/main/core/model/resource.go).
A format reader sends a `PartResult`. The caller checks `Error` before
passing `Part` to a tool. Pass through the structure around the blocks you
change so a writer can reconstruct the document.

### Layer (structural grouping) {#layer-structural-grouping}

A [`Layer`](https://github.com/neokapi/neokapi/blob/main/core/model/layer.go)
describes a document or a nested unit such as HTML in a JSON string.
`ParentID` is empty at the root. Start and end parts delimit each layer.
[`GroupStart` and `GroupEnd`](https://github.com/neokapi/neokapi/blob/main/core/model/group.go)
delimit structural groups within a layer.

### Block (a unit of text) {#block-a-unit-of-text}

A format reader extracts [blocks](https://github.com/neokapi/neokapi/blob/main/core/model/block.go).
Each block holds [editions](https://github.com/neokapi/neokapi/blob/main/core/model/edition.go).
At a format boundary, use `b.Edition(model.EditionKey{})` for the original
and `b.Edition(model.Variant("nb"))` for a Norwegian Bokmål variant. A
variant can have the same locale as the original. A tool can read through
a [block view](#tool-interfaces) instead.

- Read typed metadata through `b.Anno` or `b.Annos`. These
  [accessors](https://github.com/neokapi/neokapi/blob/main/core/model/annotation_access.go)
  also cover annotations stored in dedicated fields.
- A shallow copy shares edition data. Use `b.CopyEditionSet()` to add or
  remove editions independently. Use `b.CopyEditions(model.CloneRuns)`
  to edit the copies of their runs. Other fields follow the usual Go rules for a shallow copy.
  See [copying editions](https://github.com/neokapi/neokapi/blob/main/core/model/edition_copy.go).

### Run (inline content) {#run-inline-content}

An edition contains [runs](https://github.com/neokapi/neokapi/blob/main/core/model/run.go).
For example, bold text can have an opening code before it and a closing
code after it. Concatenating the text loses those codes. A writer can use
`model.RenderRunsWithData` to include inline data. Segmentation adds an
[overlay](https://github.com/neokapi/neokapi/blob/main/core/model/overlay.go)
within a block. See the [content model](/framework/content-model).

### Data, Media, RawDocument {#data-media-rawdocument}

[`Data`](https://github.com/neokapi/neokapi/blob/main/core/model/data.go)
holds document structure outside editable blocks.
[`RawDocument`](https://github.com/neokapi/neokapi/blob/main/core/model/rawdocument.go)
provides the reader's input. `RandomAccess()` reports whether the input
also supplies an `io.ReaderAt` and size.

A [`Media`](https://github.com/neokapi/neokapi/blob/main/core/model/media.go)
resource can refer to bytes in that input. Close the reader returned by
`Content()`. If you need the asset after the document closes, call
`Materialize()` while the input is still open and check its error.

### Skeleton {#skeleton}

A [`model.Skeleton`](https://github.com/neokapi/neokapi/blob/main/core/model/skeleton.go)
can hold literal text and references for one resource.
[`format.SkeletonStore`](https://github.com/neokapi/neokapi/blob/main/core/format/skeleton.go)
holds reconstruction data for a document. Check the format's reader and
writer together before changing how they preserve the original layout.

## Data format interfaces {#data-format-interfaces}

[`DataFormatReader`](https://github.com/neokapi/neokapi/blob/main/core/format/reader.go)
embeds `FormatDescriptor`, `Configurable` and `PartReader`. Detection uses
the descriptor's `FormatSignature`. A caller that already has the configured
reader can depend on the smaller stream interface.

```go
type PartReader interface {
    Open(ctx context.Context, doc *model.RawDocument) error
    Read(ctx context.Context) <-chan model.PartResult
    Close() error
}
```

[`DataFormatWriter`](https://github.com/neokapi/neokapi/blob/main/core/format/writer.go)
takes the output path or an `io.Writer` through `OutputSink`. It also
provides `Name`, `SetLocale` and `SetEncoding`. Once configured, it
consumes parts and returns any write error directly.

```go
type PartWriter interface {
    Write(ctx context.Context, parts <-chan *model.Part) error
    Close() error
}
```

See [implementing a format](formats.md) for a reader and writer pair.

## Tool interfaces {#tool-interfaces}

A [`Tool`](https://github.com/neokapi/neokapi/blob/main/core/tool/tool.go)
has a name, a description, configuration and a stream processor.

```go
type Tool interface {
    Name() string
    Description() string
    Process(ctx context.Context, in <-chan *model.Part, out chan<- *model.Part) error
    Config() ToolConfig
    SetConfig(cfg ToolConfig) error
}
```

If you implement `Process` directly, observe cancellation on both receives
and sends. Once you send a part, the next tool owns it. Wait for your
workers before returning. The executor closes the output channel.

### BaseTool (block handlers) {#basetool-embedding-target-with-part-type-dispatch}

[`BaseTool`](https://github.com/neokapi/neokapi/blob/main/core/tool/base.go)
handles the channel loop. Choose at most one block handler. Treat values
read from [views](https://github.com/neokapi/neokapi/blob/main/core/tool/view.go)
as borrowed. Make changes through view methods or the edit plan.

| Handler | What it can do |
| --- | --- |
| `Annotate func(BlockView) error` | Read text and write metadata such as findings or properties |
| `Produce func(VariantView) error` | Also write targets and record their origin and status |
| `Transform func(BlockView) (EditPlan, error)` | Return proposed source edits for the framework to apply |

### Mark a missing translation {#mark-a-missing-translation}

A reviewer wants to find blocks that lack a Norwegian Bokmål target.
Here, `HasTarget("nb")` checks for at least one run in that target.
The tool records a property on each matching block. It leaves the source
and any existing translations intact.

Save this program as `main.go` in a temporary directory. From the repository
root, run `go run -tags fts5 /path/to/main.go` with the [build prerequisites](https://github.com/neokapi/neokapi/blob/main/CONTRIBUTING.md)
installed.

```go
package main

import (
    "context"
    "fmt"
    "log"

    "github.com/neokapi/neokapi/core/flow"
    "github.com/neokapi/neokapi/core/model"
    "github.com/neokapi/neokapi/core/tool"
)

func main() {
    check := &tool.BaseTool{
        ToolName: "mark-missing",
        Annotate: func(b tool.BlockView) error {
            if b.Translatable() && !b.HasTarget("nb") {
                b.SetProperty("@review", "missing nb")
            }
            return nil
        },
    }
    f, err := flow.NewFlow("review").AddTool(check).Build()
    if err != nil {
        log.Fatal(err)
    }

    b := &model.Block{Name: "save", SourceLocale: "en", Translatable: true}
    b.SetSourceText("Save")
    in, out, wait := flow.NewExecutor().ExecuteWithChannels(context.Background(), f)
    in <- &model.Part{Type: model.PartBlock, Resource: b}
    close(in)
    for part := range out {
        if block, ok := part.Resource.(*model.Block); ok {
            if note := block.Properties["@review"]; note != "" {
                fmt.Println(block.Name, note)
            }
        }
    }
    if err := wait(); err != nil {
        log.Fatal(err)
    }
}
```

The output is `save missing nb`. Set `Translatable: false` and run it
again. The block still passes through and the program prints nothing.

### SessionTool (random access to project block state) {#sessiontool-random-access-to-project-block-state}

Implement [`SessionTool`](https://github.com/neokapi/neokapi/blob/main/core/tool/session.go)
when a tool needs earlier results from the project. Its `SessionProcess`
method receives a `blockstore.Session` alongside the stream. The default
executor selects this method when the store reports persistent storage.
Keep `Process` for one-shot runs. The executor owns commit and rollback.
See [writing a session tool](implementation/engine/session-tool-authoring.md).

## Flow interfaces {#flow-interfaces}

The [`flow.Executor`](https://github.com/neokapi/neokapi/blob/main/core/flow/executor.go)
interface exposes `Execute(ctx context.Context, f *Flow, items []*Item) error`.
For file input, use `FileRunner.RunFile`. For a stream of parts, call
`ExecuteWithChannels` on the concrete `DefaultExecutor`.

The example above sends one part into a buffered channel. For a long
stream, feed input and consume output concurrently. Close the input when
finished, drain the output and call `wait()` to get the run's result.
See [the executor note](implementation/engine/executor.md#entry-points)
for cancellation, factories and file handling.

## Registry {#registry}

[`FormatRegistry`](https://github.com/neokapi/neokapi/blob/main/core/registry/format.go)
registers reader and writer factories separately.
[`ToolRegistry`](https://github.com/neokapi/neokapi/blob/main/core/registry/tool.go)
associates a tool name with a factory. `RegisterWithSchema` attaches the
parameter schema. `NewToolWithConfig` constructs and configures an instance.

To connect a language service, see
[`LLMProvider`](https://github.com/neokapi/neokapi/blob/main/providers/ai/provider.go)
for language models and [`MTProvider`](https://github.com/neokapi/neokapi/blob/main/providers/mt/provider.go)
for machine translation.

## Plugin protocols {#plugin-protocols}

A plugin runs in its own process. Its manifest tells the host which
capabilities it offers. A command can run once, an MCP server can stay
open over standard input and output, and a gRPC daemon can serve formats
or connectors. The [source connector service](https://github.com/neokapi/neokapi/blob/main/core/plugin/proto/v1/connector.proto)
handles status, file listing and transfers. The
[bridge service](https://github.com/neokapi/neokapi/blob/main/core/plugin/proto/v2/neokapi_bridge.proto)
defines processing, segmentation and comment lookup.

## Related {#related}

- [Plugin System](/contribute/plugins): manifests, discovery and transport modes.
- [Plugin protocol v1](/contribute/implementation/engine/plugin-protocol-v1): the full plugin contract.
- [Implementing a Format](/contribute/formats): a reader and writer built on these interfaces.
- [Tool Authoring with Parameter Schemas](/contribute/tool-authoring): a tool built on `BaseTool`.
