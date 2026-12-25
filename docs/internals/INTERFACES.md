# neokapi Go interface index

Use the source links below for signatures at this revision. The
[interface reference](../../web/docs/contribute/interfaces.md) describes
how to choose an interface and includes a runnable example.

To inspect an embedded interface and its methods from the repository root,
run the following commands.

```bash
go doc ./core/format DataFormatReader
go doc ./core/format PartReader
go doc ./core/tool BlockView
```

## Content Model

| Value | Declaration and accessors |
| --- | --- |
| Stream | [`Part` and `PartResult`](../../core/model/part.go), [`Resource`](../../core/model/resource.go) |
| Structure | [`Layer`](../../core/model/layer.go), [`GroupStart` and `GroupEnd`](../../core/model/group.go), [`Data`](../../core/model/data.go) |
| Content | [`Block`](../../core/model/block.go), [`EditionKey`](../../core/model/target.go), [`Edition`](../../core/model/edition.go), [copying editions](../../core/model/edition_copy.go) |
| Inline content | [`Run` and rendering](../../core/model/run.go), [overlays](../../core/model/overlay.go), [annotations](../../core/model/annotation_access.go) |
| Document and assets | [`RawDocument`](../../core/model/rawdocument.go), [`Media`](../../core/model/media.go) |
| Reconstruction | [`Skeleton`](../../core/model/skeleton.go), [`SkeletonStore`](../../core/format/skeleton.go) |

## Data Format Interfaces

- [Reader](../../core/format/reader.go) and [base reader](../../core/format/base_reader.go)
- [Writer](../../core/format/writer.go) and [base writer](../../core/format/base_writer.go)
- [Implementing a format](../../web/docs/contribute/formats.md)

## Tool Interfaces

- [`Tool`](../../core/tool/tool.go), [`BaseTool`](../../core/tool/base.go)
  and [block views](../../core/tool/view.go)
- [`EditPlan`](../../core/tool/editplan.go) for source edits
- [`SessionTool`](../../core/tool/session.go) and [`blockstore.Session`](../../core/blockstore/blockstore.go)
- [Model providers](../../providers/ai/provider.go) and [translation providers](../../providers/mt/provider.go)

## Flow Interfaces

[`Flow`](../../core/flow/flow.go) describes a tool chain.
The [executor](../../core/flow/executor.go) runs it. The [file runner](../../core/flow/filerunner.go)
handles format I/O. The [batch executor](../../core/flow/batch.go) takes
files already read into parts.

### Flow Builder

[`Builder`](../../core/flow/builder.go) accepts tool instances and factories.
See [the executor note](../../web/docs/contribute/implementation/engine/executor.md)
for how each entry point chooses its tools.

## Configuration

[Format configuration](../../core/format/config.go) and
[tool configuration](../../core/tool/config.go) are separate contracts.
[Host configuration](../../host/config/config.go) reads application
settings. [Project manifests](../../core/project/) describe the work.

## Plugins

### Discovery and dispatch (`host/pluginhost`)

[Manifest types](../../core/plugin/manifest/) describe contributions. The
[plugin host](../../host/pluginhost/) discovers them and dispatches requests.

### Transport modes

The [plugin system](../../web/docs/contribute/architecture/engine/plugin-system.md)
explains which capabilities use a subprocess command, MCP or gRPC.
[Source connectors](../../core/plugin/proto/v1/connector.proto) and
[the format bridge](../../core/plugin/proto/v2/neokapi_bridge.proto) have
separate service definitions.

## Registry

The [format registry](../../core/registry/format.go) and
[tool registry](../../core/registry/tool.go) create instances by name.
See the [format implementation notes](../../web/docs/contribute/implementation/engine/format-registry.md)
and [tool registration notes](../../web/docs/contribute/implementation/engine/tool-registration.md).
