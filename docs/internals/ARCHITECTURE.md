# neokapi architecture

Use the [architecture decisions](../../web/docs/contribute/architecture/README.md)
for the contracts and the [implementation notes](../../web/docs/contribute/implementation/README.md)
for the code that implements them. When a contract changes, update its
decision and the affected notes. The [architecture map](architecture-map.yaml)
lists the paths checked in a pull request.

## Architecture Diagram

[The processing engine](../../web/docs/contribute/architecture/engine/processing-engine.md#channel-based-pipeline)
shows the channels between tools. For a file run, start at
[`FileRunner.RunFile`](../../core/flow/filerunner.go). It selects a reader
and writer. The reader emits `model.PartResult` values. The runner handles
read errors and feeds parts into the tool chain. The writer reconstructs
the output from the resulting parts and any skeleton.

For a change to a project, follow one of these paths.

| Question | Diagram or decision | Implementation |
| --- | --- | --- |
| Which application calls this operation? | [Module boundaries](../../web/docs/contribute/architecture/foundations/framework-and-modules.md#the-modules) | [Module map](../../CONTRIBUTING.md#repository-layout) |
| Which terms apply to a file? | [Coordinates and governance](../../web/docs/contribute/architecture/context/coordinates-and-governance.md) | [Project manifest and bindings](../../web/docs/contribute/implementation/context/kapi-project-file.md#code-map) |
| Where does an approval live? | [Decision ledger](../../web/docs/contribute/architecture/context/block-state-and-decisions.md) | [Workspace storage](../../web/docs/contribute/implementation/context/workspace-storage.md) |
| Which client contacts a server? | [Server protocol](../../web/docs/contribute/architecture/server/server-protocol.md#two-contracts) | [HTTP requests](../../web/docs/contribute/implementation/server/server-wire.md) |

## Package Layout

Find the [framework packages](../../web/docs/contribute/implementation/foundations/module-layout.md#the-package-layout)
and the [Bowrain applications](../../bowrain/README.md#layout) in their
respective guides. The [Go workspace](../../go.work) and
[pnpm workspace](../../pnpm-workspace.yaml) list their members.

## Content Model

[Part and Resource](../../web/docs/contribute/architecture/foundations/content-model.md#part-and-resource)
shows how a part carries a payload. A [block](../../core/model/block.go)
holds editions. Read them through the [edition accessors](../../core/model/edition.go).
A layer identifies its parent by `ParentID`. The stream carries the order of
the layer's contents.

### Inline Content as Runs

For example, the edition of a block read from `Click <b>here</b>` can contain
text, an opening code, more text and a matching closing code. A writer
needs all of them. See [run projections](../../web/docs/contribute/architecture/foundations/content-model.md#run-text-projections)
and [the run implementation](../../core/model/run.go). Segmentation adds an
overlay on the edition.

### Part Stream

[The reader](../../core/format/reader.go) defines the stream a format emits.
[The executor](../../core/flow/executor.go) hands each tool an input and
an output channel. A tool borrows a part until it passes it on. See
[the tool contract](../../core/tool/tool.go) for cancellation and closure.

## Terminology Mapping from Okapi

| Okapi (Java)               | neokapi (Go)               |
| -------------------------- | -------------------------- |
| Filter                     | DataFormat (Reader/Writer) |
| Step                       | Tool                       |
| Pipeline                   | Flow                       |
| PipelineDriver             | Executor                   |
| Event                      | Part                       |
| TextUnit                   | Block                      |
| TextFragment               | Run sequence (`[]Run`)     |
| Code                       | Run                        |
| Segment (structural)       | Span in a segmentation Overlay |
| StartSubDocument/SubFilter | Child Layer                |
| Tikal                      | kapi (CLI)                 |
| Rainbow                    | kapi-desktop (GUI)         |

## Key Interfaces

Use the [source index](INTERFACES.md) to locate a Go declaration. The
[interface reference](../../web/docs/contribute/interfaces.md) explains the
caller and implementer obligations.

## Build and Distribution

[Build from the repository root](../../CONTRIBUTING.md#building-and-testing)
or [install a release](../../web/docs/kapi/get-started/installation.md).
The [release process](../../RELEASE.md) covers versioning and packaging.
