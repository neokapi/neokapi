---
sidebar_position: 10
id: scaling-processing
title: "Note: Scaling the processing primitive"
description: How the same processing primitive runs in-process, as a queue-backed worker, and as a gRPC daemon, the interfaces that let it become an independently scalable service, and the plan for the first such services.
keywords: [scale-out, processing primitive, RunOnParts, tool service, gRPC daemon, queue worker, context graph, autoscaling, implementation note]
architecture:
  - ../../architecture/engine/processing-engine.md
  - ../../architecture/engine/tool-system.md
---

# Scaling the processing primitive

Implements [the processing engine](../../architecture/engine/processing-engine.md) and [the tool system](../../architecture/engine/tool-system.md).

This implementation note describes how the one processing primitive runs at
several scales. It covers the interfaces that let the primitive become an
independently scalable service, and the plan for the first such services. It
builds on the engine architecture:

- the tool contract ([the tool system](../../architecture/engine/tool-system));
- the streaming executor ([the processing engine](../../architecture/engine/processing-engine));
- flows and I/O binding ([Flows and I/O binding](../../architecture/engine/flows-and-io-binding));
- the plugin transports ([the plugin system](../../architecture/engine/plugin-system));
- the context store and graph ([the context store and graph](../../architecture/context/context-store-and-graph)).

The scale-out epic ([#2392](https://github.com/neokapi/neokapi/issues/2392))
and its per-phase issues track the phased delivery. This note describes the
architecture that those issues implement.

## The primitive {#the-primitive}

A tool is a single streaming stage over the content model. It reads `*Part`
and writes `*Part`. Tools communicate only through overlays and annotations on
blocks, never directly with each other. The smallest reusable contract is
`tool.RunOnParts(ctx, t, parts) ([]*Part, error)` (`core/tool`). It needs only
a tool and a `[]Part`. That pair (the tool identity and its config, plus a
slice of parts) is a natural payload for a remote call.
`core/plugin/protoconvert` converts a `Part` to and from its protobuf form.

A flow only composes tools. It is a graph of tool nodes, or a step list
compiled to that graph. A flow has no I/O of its own. Where content enters and
leaves is a binding, resolved when the flow is invoked: a file, the project
store, an interchange file, or none. The same flow, and the same primitive
under it, runs over any binding.

## Execution modes {#how-it-runs-today}

The primitive is dispatched in two ways:

- **In-process.** Built-in and model-backed tools run inside the calling
  process. The streaming executor drives them through four composable
  concurrency layers: intra-tool block parallelism, batch file concurrency,
  document-level concurrency, and streaming observation. The same mechanism
  handles a single file on a laptop, a batch, and a long-lived project.
- **Over a gRPC daemon.** A plugin can run as a long-lived daemon over a
  Unix-domain socket and gRPC (the plugin system's Mode C). This tool-over-gRPC
  model runs in production. The Okapi bridge is a JVM daemon that exposes
  dozens of filters this way, and `plugins/pdfium` and `plugins/sourcecode` are
  first-party daemons. The gRPC service definitions are in
  `core/plugin/proto`. The pool and dispatch are in `host/pluginhost`.

The second mode has one gap. The manifest transport for a plugin that
contributes a full **block-processing tool** over the daemon is declared but
has no implementation. Only segmenters cross the daemon boundary, through a
dedicated `Segment` RPC. The protocol surface exists, and the general tool RPC
is the missing part.

A third scale is a **queue-backed worker**. This is a headless process that
reads a message queue, runs the same framework tools over content loaded from
the shared stores, and writes the results back. A worker keeps no state of its
own. It uses shared state: the content store, the content memory, terms, voice
profiles, the blob store and an event bus. More than one worker can therefore
run against the same queue. Claims are guarded by a lease and an epoch, and
apply is idempotent and atomic, so concurrent consumers are safe.

## The shared substrate {#the-shared-substrate}

Processing connects content through the context graph. `core/contextgraph`
defines the node and edge vocabulary, the `(workspace, project, stream)` scope
tuple, and the id scheme. The local store and the server-side store use the
same vocabulary, so one query runs against either. The graph is a projection.
It is derived from the committed sources and rebuilt when they change, and it
is never the source of truth. `core/graph.GraphStore` is the CRUD and traversal
interface. It uses SKOS-aligned edge labels over plain adjacency tables, so it
runs on a standard relational store.

A service that reads blocks and their overlays, and writes stand-off
annotations plus graph nodes and edges, fits this substrate directly. It is
scoped by the same tuple and triggered by the same content-changed event that
starts the projection rebuild.

## Seams for scale-out {#the-seams-that-already-support-scale-out}

- **The primitive payload.** `RunOnParts`, together with `Part` to and from
  protobuf, is a ready remote contract for a tool service.
- **The daemon boundary.** The Mode-C gRPC daemon is a working example of a
  tool that runs as its own process.
- **The queue boundary.** A stateless worker that reads a queue against shared
  state runs the framework tools, with lease- and epoch-guarded claims and
  idempotent apply.
- **The shared stores.** The content store, content memory, terms, voice
  profiles, blob store and event bus are shared state. Workers use them and do
  not own them.

## Direction {#direction}

The scale-out builds independently scalable services over these interfaces, on
the framework side of the licence line.

- **One primitive-run contract.** A single "run this primitive over this scope"
  entry point. Both the synchronous and the asynchronous execution paths go
  through it. Its input is the tool identity, its config and the parts. It
  replaces the paths that hard-code a fixed tool order. Its payload is
  `RunOnParts` plus the existing part-to-proto conversion.
- **First services on framework tools.** The first two services exist as
  framework tools and need assembly only, with no new mechanism. A term tagger
  runs `term-lookup` (`terms/tool.go`) and `term-extract` (`core/ai/tools`) to
  write term overlays and candidate concepts. A graph analyzer reads blocks and
  their term and entity overlays, and writes the connecting edges into the
  graph store. Each is its own queue-backed service, triggered by the
  content-changed event.
- **Incremental graph analysis.** The graph writer reprojects a whole scope's
  subgraph for each change. A finer-grained analyzer, keyed on the tree that
  the change declares, replaces the whole-scope rebuild.
- **The general tool daemon.** Implementing the Mode-C path for a full
  block-processing tool lets a term tagger or graph analyzer run as a
  separately deployed, separately scaled gRPC daemon. The CLI and a server
  would dispatch to it in the same way. The Okapi bridge uses this shape.
- **Horizontal worker scaling.** The code allows more than one worker per
  queue. Running several is a deployment setting and needs no architectural
  change.

## Licence line and service placement {#the-licence-line-decides-where-a-service-is-built}

The licence boundary is directory containment under a `LICENSE` file. The
framework (the root module), `host/`, `cli/` and `kapi/` are Apache-2.0. A
service built only on the framework tools (`core/tool`, `core/flow`,
`core/ai/tools`, `core/mt/tools`, `terms/`, `core/plugin/*`) plus a thin gRPC
shell stays Apache-licensed. Both the CLI and any server can reuse it, as the
first-party plugins show. `make audit-modules` checks that no Apache module
imports from the platform tree.

The first services are therefore built on the framework side of the line. This
keeps them reusable and independently deployable. A service taken from the
platform's own job code would be neither.
