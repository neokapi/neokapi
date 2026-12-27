---
id: flows-and-io-binding
sidebar_position: 4
title: "Flows and I/O binding"
description: "Where a flow reads its input and writes its result: a document, an archive or a project store."
keywords: [neokapi, architecture decision, flow, source, sink, binding, block store, kpz, process-only, container, locator]
---

# Flows and I/O binding

## Summary {#summary}

A **tool** processes Parts. A **flow** composes tools in a named order.
A **binding** supplies the input or delivers the result. The same tool chain can
therefore process a document from a file or from a store. The binding sets where
that document is read and written.

A process-only run stores results as overlays. Merge can write the
translated files later. The host also supports a file sink for direct
output.

A source can also **fan out**. An archive path expands to one `file` run per
inner entry, so a packaged format nested inside an archive round-trips
faithfully. The matching sink repacks the archive and copies untouched members
byte for byte. The same enumerate → process → write-back shape extends from
files to **remote providers**. A source-connector plugin implements this
contract.

There are two kinds of **transformers** ([the tool system](tool-system.md)).
*Idempotent transforms that settle the model* run **once at ingest** and
persist to the store. *Paired brackets* (redact … unredact) are part of a
**run's** source and sink wiring.

A binding identifies how the host reads input or delivers a result.
A tool resource identifies a store or rules file the tool needs during that
work. `kapi run --explain` shows the source and sink chosen for an invocation.

## Context {#context}

A pipeline runs with many origins and destinations. The same translation flow
can process a loose file on a laptop, the blocks already in a project's store,
a `.kpz` workspace, or content imported from an interchange file. Its results
can go to a translated file, to the store as overlays, or to an interchange
file for a translator. The flow does the same work in every case (leverage,
translate, check). Only the entry and exit points differ.

The processing engine is designed around this. `flow.DefaultExecutor` runs
tools over a `blockstore.Session` and has no concept of files, readers or
writers. I/O happens at the edges, outside the flow. This record defines those
edges and settles two questions:

1. The flow's shape is `source → {flow} → sink`. The ends are bindings set by
   the context, and the graph has no fixed read → process → write sequence.
2. A run does not have to produce a file. It can be **process-only** and store
   its work in the store.

## Decision {#decision}

### Tool, flow and binding {#three-nouns-tool-flow-binding}

I/O sits outside the flow. That leaves three concepts, each with one job:

- **Tool**: the unit of work. A single capability-typed transformation over the
  Part stream: `Annotate`, `Produce`, or `Transform`
  ([the tool system](tool-system.md)). A tool can run on its own, without a flow.
- **Flow**: a named, reusable **composition** of tools. A flow contains the
  order and the per-tool configuration, and nothing else. It is *`kapi.yaml`*.
- **Binding**: the endpoints. Where content enters (source) and where results
  leave (sink). A binding is part of neither the tool nor the flow. The
  invocation and the project supply it.

To run a single tool, call it directly as a tool command. To combine tools, use
a flow. `kapi flows` lists these compositions. A flow provides:

- **Configuration**: a flow fixes each tool's settings, so it is a *configured*
  project manifest (`recycle{fuzzy:75}` → `translate{provider:anthropic}` → `qa`). It is
  more than an ordered list of tool names.
- **Order**: a flow runs as a linear chain of tools, and each tool feeds the
  next. Its definition is stored as nodes and edges, and the steps parser
  accepts `parallel:` branches. But every host path runs an ordered tool list:
  the CLI and the project runners build one tool after another
  ([the processing engine](processing-engine.md#flow-definitions)).
- **Identity and reuse**: a flow has a name and a source (built-in, user,
  project). A project's `flows:` block lists its named operations. It is
  versioned with `kapi.yaml` and shared like any other artifact. A project with
  many flows keeps each one in its own YAML file, named after the flow, in a
  committed directory that `kapi.yaml` sets with `flows_dir:`. There is no
  default directory. kapi resolves a name to the most specific definition, with
  one rule on every surface (`kapi run`, `kapi up`'s `defaults.flow`,
  `kapi flows`, the MCP `list_flows` and `run_flow` tools, Kapi Desktop's flows
  page and runner; `host.ResolveProjectFlow`, with `host.FlowList` as the one
  listing). The order is: the project manifest's inline flow, then the file with that
  name, then the built-in flow with that name. A plugin contributes the tools
  and formats that a flow's steps use, and no flows of its own. If a project
  declares `translate`, kapi runs the project's version, and `kapi flows` lists
  it in place of the built-in. The porcelain verbs (`kapi translate`,
  `kapi pseudo-translate`) belong to kapi, so they always run the built-in flow
  with the same name. Keep `flows_dir` relative to `kapi.yaml` and outside
  `.kapi/`, which is reserved for project context. kapi rejects a directory
  under `.kapi/` and warns about unused files under `.kapi/flows/`.
  The loader returns a steps specification for either an inline flow or
  a file. A snapshot can embed `kapi.yaml`, subject to the
  [package policy](../multilingual/content-packages.md). Keep separate
  flow files with the project in version control.

- **Transformer roles**: ingest-time settlers and the round-trip brackets (§4)
  are separate transformer roles. The placement pass validates them
  ([the tool system](tool-system.md)). A flow is more than a flat run of tools.

A flow is an ordered tool chain over a session
([the processing engine](processing-engine.md)). Reading and writing files is
the binding's job, and running one tool needs no flow.

### 1. Source and sink bindings {#1-the-flow-is-the-middle-source-and-sink-are-bindings}

A flow processes Parts. Its tools can also use a block-store session. The endpoints use a
small, separate **binding** vocabulary (`core/flow.BindingKind`), resolved from
the invocation context:

| Binding | Source role (in) | Sink role (out) |
| --- | --- | --- |
| `file` | `DataFormatReader` over file bytes | `DataFormatWriter` + skeleton round-trip ([the format system](format-system.md)) |
| `store` (also spelled `kpz`) | existing blocks + overlays from a persistent store | commit overlays; no materialization |
| `interchange` (`xliff`, `po`, `tmx`, `tbx`) | overlays imported from an interchange file ([Bilingual format interop](../multilingual/bilingual-interop.md)) | write interchange |
| `none` | none | discard (observation and metrics only) |

An archive path is not a fifth kind. It **fans out** to one `file` binding per
inner entry (§6).

The key property: **a flow definition is the same for every binding.** The same
`translate-qa` flow runs in the file CLI, against a `.kpz` workspace, and
against a project. Only the binding differs.

Each binding also declares the **ports** it provides
([the content model](../foundations/content-model.md),
[the tool system](tool-system.md)). A plain `file` source provides source
content only. A bilingual interchange source adds a committed `target`,
segmentation and alignment. The content store adds every persisted stand-off
layer. The flow loader uses this to validate the contract end to end. If a
flow's first tool needs a port that the source cannot supply, and no earlier
tool produces it, the loader rejects the flow at build
(`FlowDefinition.ValidateDataFlow`). So `qa`, which requires a `target`, is
valid against a bilingual source or after a translate step. On its own against
a plain monolingual `file` source, it is rejected.

### 2. Reader and writer as bindings {#2-reader-and-writer-are-bindings-not-graph-nodes}

The flow document contains only its steps. Where content enters and leaves is
set by a top-level `source:` / `sink:` spec, and is not a node in the tool
graph. The `file` binding is the default, so an unqualified
`kapi run <flow> -i file.json -o out.json` means `source: file`, `sink: file`.
A `.kpz` workspace is `source: store`. `merge` is `source: store` with
`sink: file`. The host resolves the endpoints before starting the tool chain.

```yaml
apiVersion: v1
kind: FlowDefinition
metadata:
  name: Production Pipeline
spec:
  source: file        # default; or `store`, `kpz`, `xliff`
  sink: store         # process-only: commit overlays, emit nothing
  steps:
    - tool: recycle
    - tool: translate
    - tool: qa
```

### 3. Optional sink and process-only runs {#3-sink-is-optional--process-only-runs}

A `store` sink commits overlays. A later merge writes translated
documents from those results. A `file` sink delivers files during the run
itself. A `none` sink discards the document output.

A stored target can be reused only when it is still valid for the current
request. Its producer checks the source as read, the settings that affected the
result and the governing context. The overlay key locates a candidate.
It cannot establish freshness on its own. See the
[session example](../../implementation/engine/session-tool-authoring.md#minimal-implementation).

### 4. Transformers: settlers and brackets {#4-transformers-settlers-and-brackets}

Transformers ([the tool system](tool-system.md)) are ordinary ordered steps.
The framework applier rewrites the source inline, so each transformer settles
the model before the next steps run. The placement pass validates the order. At
the binding level, the two uses are separate:

- **Ingest-time settlers**: *idempotent* transforms that settle the model
  (segmentation, normalization). They are part of **bringing content into the
  store**, and are not part of each flow. They run **once at ingest** and
  persist as overlays. Later flows read the settled model and never compute it
  again. This avoids repeated work in each run, and avoids drift from settling
  the canonical model again on every run.
- **Run brackets**: *paired* transforms that apply a policy (redact …
  unredact, [Redaction and clearance](../context/redaction.md)). They wrap a
  single run and can differ per run or per provider. They are part of the
  **run's** source and sink wiring. The opening step redacts what the source
  binding produced. The closing step restores it before the sink binding
  writes. The built-in `secure-translate` flow (redact · translate · unredact)
  has exactly this shape.

A transform that is both idempotent *and* recoverable can be declared at
ingest. The run-bracket form is for transforms whose restore must happen inside
the run.

### 5. Binding resolution across the CLI and flows {#5-resolving-a-binding-across-the-cli-and-flow-surfaces}

`flow.ParseLocator` recognizes the endpoint vocabulary of the flow
definition. It preserves unrecognized prefixes as paths. Separately,
`flow.ResolveToolConfig` resolves resources such as `memory:`, `terms:`
and `srx:` for fields declared in a tool schema.

The host resolves the source and the sink of an invocation before it builds the
tool chain. The built-in runner accepts named files and ad hoc package
inputs. The project runner reads the project's collections or selected
files. A project flow that requires files rejects a package as input.

The sink comes from `-o`, then from the `sink:` of the flow. With neither, a
run in a project uses `store`, and a run outside one uses `file`. A `sink:`
holds a kind and no path, so a project cannot choose where a run writes
outside it. The run and `--explain` use the same answer. A sink that the run
cannot use, such as `store` outside a project or a format without a writer,
stops both before a file is read.

For example, given an English help page and an ad hoc workspace, the
following invocations inspect a built-in flow without running a provider.

| Invocation | Source | Sink |
| --- | --- | --- |
| `kapi run translate -i help/account.md -o i18n/fr/account.md --explain` | English file | French file |
| `kapi run translate -i help/account.md -o none --explain` | English file | No document |
| `kapi run translate -i work.kpz --explain` | Workspace store | Workspace store |

An explicit file input to the built-in runner can select a file sink even
inside a project. In the ad hoc workspace, `--pack` saves the changed
cache back to the package. See [content packages](../multilingual/content-packages.md).

On merge, compare a stored target's source stamp with the text the reader
produced, before any step rewrote it. A changed source makes the target
stale. A skeleton without source text cannot support that comparison.
Even there, a missing stamp rules out reuse.

### 6. Archives: fan-out source and repack sink {#6-archives-a-source-that-fans-out-a-sink-that-repacks}

Some inputs contain many documents instead of one: a ZIP, a TAR, a `.tar.gz`.
These are **not formats**. A format implements the `file` binding for a
*single* document ([the format system](format-system.md)). An archive is a
*binding shape*: it sets where content enters and leaves, and it expands to
many `file` bindings.

`kapi extract src/*.json -o work.kpz` (`file(glob) → store`) has the same
shape: a source that fans out to N documents. An archive source follows that
pattern, with the documents *inside* a container instead of on the filesystem.
The important result comes at no extra cost: **each inner entry is a real,
standalone `file` run**. So it gets all of the file machinery: per-entry format
detection, per-entry configuration, and the `file` sink's **skeleton
round-trip**. A packaged, skeleton-bound format (OpenXML, EPUB, ODF) *inside*
the archive therefore round-trips faithfully. Its own reader and writer process
it, and it is never flattened into a parent document.

- **Source (fan-out).** kapi lists the archive's regular-file entries and
  resolves and runs each one as its own `file` source. kapi passes some entries
  to the sink untouched: binary formats (image, audio, video), bilingual
  interchange files, nested archives and unrecognised entries. The shared
  zip-bomb, size and entry-count guards limit the listing.
- **Sink (barrier repack).** A folder sink writes N independent files. An
  archive sink must write **one valid container atomically**. It is a
  *barrier*: it buffers the processed entries, then rebuilds the container
  from the **original bytes**. It inserts only the processed entries and copies
  every other member byte for byte, including structure, entry order,
  metadata, compression and binaries.
- **Failure.** An entry kapi cannot read is copied through unchanged with a
  warning, as a file on disk is skipped; `--fail-on-unknown` fails the run
  instead. A tool that fails on an entry, or an entry that cannot be written,
  fails the run, and no archive is written.

The fan-out and repack form a small substrate (`core/container`) that works
with any provider. It does not depend on the format registry or the flow
engine. The caller injects the per-entry *processing*. A read-only `archive`
reader exists for **inspection** only. It shows each entry's content, so
`kapi inspect bundle.zip` lists what is inside. It has no writer, because
processing an archive uses the binding shape above and is not a format
round-trip.

**Memory: kapi never loads the whole archive.** Peak memory is a single entry.
kapi never keeps the whole archive, all entries or all results at once. A
streaming-capable inner format ([the format system](format-system.md)) is not
even buffered whole
([how the substrate reads and writes a container](../../implementation/engine/archive-bindings.md#reading-and-writing-a-container)).

**Addressing.** An archive uses the locator vocabulary (§5). kapi detects a
bare `.zip` / `.tar` / `.tgz` / `.tar.gz` path as a container. You address a
single inner entry with the JAR-style bang separator: `release.zip!docs/x.md`.
The split is single-level, and the left side must be an existing container
file. So kapi never mistakes a real filename that contains `!` for a locator.
Addressing inside nested archives is out of scope. There is no new URL scheme.
kapi inputs stay paths, and scheme prefixes are kept for real remote endpoints
(§7).

Reads open only the entry in the locator (`container.OpenEntry`: random access
for ZIP, a scan for TAR; the archive is not loaded whole). So
`kapi inspect release.zip!docs/x.md` and the toolbox utilities work on one
inner file. Everywhere a source is shown, inner content is labelled
`<archive>!<entry>` (`kapi inspect` records, `kapi inspect --stats` rows,
toolbox match prefixes). The archive reader stamps a `container.entry` property
on every block for this. Writes follow the binding. Editing a single entry
inserts just that entry back through the barrier sink, and every other member
stays byte for byte. Editing a whole container edits each eligible entry and
repacks. Without an in-place flag, a single-entry edit prints the edited entry,
and a whole-container edit streams the repacked archive to stdout
([Toolbox utilities](../surfaces/toolbox.md)).

**Per-entry configuration.** Each entry is an ordinary `file` run, so the
project manifest's existing per-format config and presets apply to inner content in the
same way as to loose files. There is no separate configuration language for
entries.

### 7. Provider sources and sinks {#7-beyond-files-provider-sources-and-sinks}

The archive shape is: *list a collection as independent items, process each
one, and write the results back as a batch*. This shape is not specific to
archives. A **remote provider** has the same shape. A CMS, a headless API or a
SaaS service exposes a *collection* (a space, a project, a content type) whose
*items* are individual documents. A plugin declares a provider with the
`source_connectors` capability ([the plugin system](plugin-system.md)). The
local file and git connectors are the filesystem version of the same idea.

The binding vocabulary extends to providers:

| | archive (file) | provider (remote/CMS) |
| --- | --- | --- |
| source fan-out | enumerate archive entries | list collection items (paginated) via the API |
| per-item run | inner `file` run + skeleton round-trip | item run; the connector supplies the format (often a rich-text JSON or HTML body) |
| sink | barrier repack into one archive | batch write-back: update each changed item, or one bulk call |
| addressing | `release.zip!path` | the connector's own URI scheme |
| identity for resume | entry path | the provider's stable item id + revision |

Two differences matter. Both come from the provider, and the binding contract
stays the same:

1. **The sink is rarely byte-exact and rarely atomic.** kapi rebuilds a
   filesystem archive in full from its original bytes. A remote sink writes
   each item back through the provider's API, one item at a time. The provider
   is responsible for keeping everything else, and kapi does no byte copy. So a
   provider sink is an *incremental* barrier (write each processed item, leave
   the rest), and is not a *whole-artifact* barrier.
2. **The provider defines identity, and it must support resume.** An archive
   entry is addressed by path. A remote item is addressed by a stable id plus a
   revision or etag. The `store` binding already provides this
   (content-addressed, resumable, process-only overlays). So the usual pattern
   is **provider source → store** (extract once, resumable), and later a
   **store → provider** publish. This mirrors `extract` / `merge` for files.

So a remote connector is the *provider* family of the same source/sink
abstraction. It reuses the enumerate → process → write-back contract and the
`store` binding for incremental state. It supplies enumeration, the per-item
format, item identity and write-back. The `core/container` substrate is the
file version. A connector is the remote version. The two do **not** share the
byte-exact whole-artifact repack. That repack depends on a self-contained file,
and a remote provider uses its own API write-back in its place.

## Consequences {#consequences}

- A tool chain can run over several kinds of input. Each host remains
  responsible for selecting the inputs it supports and delivering the
  requested output.
- A process-only run can leave the result in the store for a later merge.

- Settling at ingest avoids computing segmentation and normalization again in
  each run, and keeps the canonical model stable for the life of a project.
- The flow editor shows source and sink as **endpoint pickers** (file · store
  · interchange · none) instead of reader and writer nodes. Transformer
  placement ([the tool system](tool-system.md)) and overlay capability
  ([the content model](../foundations/content-model.md)) do not depend on
  bindings.
- The executor binds nothing. It runs tools over a session, and the bindings
  sit outside it.
- An archive is a fan-out over the `file` binding, and is not a format.
  Per-entry detection, config and skeleton round-trip come at no extra cost, so
  a packaged format *inside* an archive round-trips faithfully. A barrier sink
  repacks the archive and keeps untouched members byte for byte. The fan-out
  and repack are a substrate that works with any provider. A read-only
  `archive` reader remains for inspection only.
- The same enumerate → process → write-back shape extends to remote connectors
  (§7), which reuse the `store` binding for resumable state. Only files use the
  byte-exact whole-artifact repack.
- A flow means a *composition*. With I/O at the edges, a flow contains
  configuration, order, identity and phase structure. A single tool stays a
  tool.
- `kapi run --explain` lets an operator check where a run would read and
  write before processing the documents.

## Related {#related}

- [The processing engine](processing-engine.md): the executor is the pure middle; this record defines its endpoints
- [The format system](format-system.md): readers and writers implement the `file` binding; skeleton round-trip is a sink concern
- [The tool system](tool-system.md): tools, the IO contract, and the transformer placement pass
- [The plugin system](plugin-system.md): the `source_connectors` capability behind a provider binding
- [The project model](../context/project-model.md): the project block store as a source and a sink
- [Content packages](../multilingual/content-packages.md): the `.kpz` workspace; process-only = the `store` sink; content-derived cached resume
- [Redaction and clearance](../context/redaction.md): redact/unredact as run brackets, and not as ingest settlers
- [The content model](../foundations/content-model.md): overlays are the unit a sink commits and a source rehydrates

## Implementation notes {#implementation-notes}

- [Archive fan-out and repack (core/container)](../../implementation/engine/archive-bindings.md): how `core/container` walks, transforms and repacks an archive
