---
id: flows-and-io-binding
sidebar_position: 4
title: "Flows and I/O binding"
description: "A flow is a pure transformation over a stream of Blocks backed by a block-store session. The source binding (where content enters) and the sink binding (where results go) are resolved from the invocation context and are not part of the flow graph."
keywords: [neokapi, architecture decision, flow, source, sink, binding, block store, kpz, process-only, container, locator]
---

# Flows and I/O binding

## Summary {#summary}

Three concepts divide the work. A **tool** is the unit of work. A **flow** is a
named, reusable *composition* of tools. A **binding** is an endpoint: where
content enters and where it leaves. A flow is a **pure transformation over a
stream of Blocks**, backed by a block-store session. It does no I/O, and a
single tool is not a flow. The **source binding** (where content enters) and
the **sink binding** (where results go) are resolved from the invocation
context. They are not encoded in the flow graph. The same flow definition runs
whether its content comes from a file, a `.kpz` workspace, the project block
store, or an imported interchange file. It also runs the same whether its
results go to a file, to the store as overlays, or to both.

A sink is **optional**. A *process-only* run stores its work as overlays in the
project or `.kpz` and writes no file. Materialization is a separate sink
operation that runs later (`merge` / `export` / `pack`). This gives the `.kpz`
lifecycle three clear stages: `extract` (source → store), `run` / transform
(store → store), and `merge` (store → file).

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

The CLI, the flow document and the existing resource URIs use one scheme
vocabulary for bindings. kapi resolves a concrete binding in this order: an
explicit flag, then the project or `.kpz` context, then the flow's intent, then
auto-detection. `kapi run --explain` always shows the resolved
`source → sink`. A flow declares only its *intrinsic intent*, such as
`sink: none` for an analysis flow, and never a path.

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
  order and the per-tool configuration, and nothing else. It is *the recipe*.
- **Binding**: the endpoints. Where content enters (source) and where results
  leave (sink). A binding is part of neither the tool nor the flow. The
  invocation and the project supply it.

To run a single tool, call it directly as a tool command. To combine tools, use
a flow. `kapi flows` lists these compositions. A flow provides:

- **Configuration**: a flow fixes each tool's settings, so it is a *configured*
  recipe (`recycle{fuzzy:75}` → `translate{provider:anthropic}` → `qa`). It is
  more than an ordered list of tool names.
- **Order**: a flow runs as a linear chain of tools, and each tool feeds the
  next. Its definition is stored as nodes and edges, and the steps parser
  accepts `parallel:` branches. But every host path runs an ordered tool list:
  the CLI and the project runners build one tool after another
  ([the processing engine](processing-engine.md#flow-definitions)).
- **Identity and reuse**: a flow has a name and a source (built-in, user,
  project). A project's `flows:` block lists its named operations. It is
  versioned with the recipe and shared like any other artifact. A project with
  many flows keeps each one in its own YAML file, named after the flow, in a
  committed directory that the recipe sets with `flows_dir:`. There is no
  default directory. kapi resolves a name to the most specific definition, with
  one rule on every surface (`kapi run`, `kapi up`'s `defaults.flow`,
  `kapi flows`, the MCP `list_flows` and `run_flow` tools, Kapi Desktop's flows
  page and runner; `host.ResolveProjectFlow`, with `host.FlowList` as the one
  listing). The order is: the recipe's inline flow, then the file with that
  name, then the built-in flow with that name. A plugin contributes the tools
  and formats that a flow's steps use, and no flows of its own. If a project
  declares `translate`, kapi runs the project's version, and `kapi flows` lists
  it in place of the built-in. The porcelain verbs (`kapi translate`,
  `kapi pseudo-translate`) belong to kapi, so they always run the built-in flow
  with the same name. The directory is never under `.kapi/`, which is a
  disposable cache for one checkout
  ([the project model](../context/project-model.md)). The loader rejects such a
  `flows_dir:`, reads nothing in `.kapi/flows/`, and warns once when it finds
  flow files there. The project runner treats both forms as one steps spec
  (`core/project.LoadDirFlow`). A flow file's steps contain no paths. The run
  takes its files from the recipe's collections or from `--input`. A flow is
  portable, declarative intent and does no I/O. So it is packed into the
  project's portable copy, the `.kpz` package
  ([Content packages](../multilingual/content-packages.md)), like any other
  recipe field.
- **Transformer roles**: ingest-time settlers and the round-trip brackets (§4)
  are separate transformer roles. The placement pass validates them
  ([the tool system](tool-system.md)). A flow is more than a flat run of tools.

A flow is an ordered tool chain over a session
([the processing engine](processing-engine.md)). Reading and writing files is
the binding's job, and running one tool needs no flow.

### 1. Source and sink bindings {#1-the-flow-is-the-middle-source-and-sink-are-bindings}

A flow works only on a stream of Parts backed by a session. The endpoints use a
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
`sink: file`. One binder interface backs all of them, so the engine has no
special case for any origin.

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

A run whose `sink` is `store`, or not set, commits its overlays to the project
or `.kpz` block store and **writes no file**. Materialization is a separate
sink operation: `merge` (store → file via skeleton), `export` (store →
interchange), or `pack` (store → `.kpz`). This separates *doing the work* from
*delivering it*, and gives the workspace lifecycle these stages:

| Command | Source | Sink | |
| --- | --- | --- | --- |
| `extract` | file | store | ingest sources into the store |
| `run` / transform | store | store | **process-only**: commit overlays, emit nothing |
| `merge` | store | file | materialize via the skeleton |

The block store is append-only and content-addressed, so a process-only run is
**idempotent and resumable**. A second run skips work whose overlay already
exists, anchored to the current block hashes
([Content packages](../multilingual/content-packages.md)). The store *is* the
workspace.

### 4. Transformers: settlers and brackets {#4-transformers-settlers-and-brackets}

Transformers ([the tool system](tool-system.md)) are ordinary ordered steps.
The framework applier rewrites the source inline, so each transformer settles
the model before the next steps run. The placement pass validates the order. At
the binding level, the two uses are separate:

- **Ingest-time settlers**: *idempotent* transforms that settle the model
  (segmentation, normalization). They are part of **bringing content into the
  store**, and are not part of each flow. They run **once at ingest** and
  persist as overlays. Later flows see the settled model and never compute it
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

Every surface uses the same small scheme vocabulary (§1) for bindings: the CLI,
the flow document, and the resource URIs that the tool resolver accepts. These
include the content memory (`memory:`), the terms store (`terms:`), and
segmentation rules (`srx:`). `core/flow/resolve.go` resolves all of them. This
follows two conventions that users already know: *detect by extension, with an
explicit override* (as in format-converting tools), and *scheme-prefixed
endpoints* (as in file-sync tools).

**Precedence.** kapi takes the binding from the first of these that specifies
one: an explicit CLI flag, the project or `.kpz` context, the flow's declared
intent, then auto-detection. `kapi run --explain` prints the resolved
`source → sink` and runs nothing, so you can always see the chosen binding.

**Locators on the CLI.** kapi detects the binding for a bare path. A scheme
sets it explicitly. `-i` / `-o` accept either a plain path or a `scheme:`
locator. For a plain path, the extension or kind selects the binding (`.kpz` →
the workspace store, `.xliff` / `.po` → interchange, a plain document →
`file`). A `scheme:` locator forces the binding and removes any ambiguity:
`-o store:` is the block store, while `-o locales/` is a directory of files.
`file:` forces a path that would otherwise look like a scheme. kapi treats any
unrecognised `prefix:` as part of a path, so a Windows drive letter is never
parsed as a scheme. Each example below shows the resolved `source → sink`:

```bash
kapi run translate -i a.json -o b.json          # file(a.json)    → file(b.json)
kapi run translate -i a.json                    # file(a.json)    → store  (in a project: process-only)
kapi run translate -i work.kpz                  # store(work.kpz) → store  (.kpz transformed in place)
kapi run translate -i work.kpz --pack           # store(work.kpz) → store, then ejected to the .kpz
kapi run translate -i store: -o xliff:hand.xlf  # store           → interchange(hand.xlf)
kapi run qa -i a.json -o none                   # file(a.json)    → none   (analysis; report only)
kapi extract src/*.json -o work.kpz             # file(glob)      → store(work.kpz)
kapi merge -o locales/{lang}/{name}.{ext}       # store           → file(template)
```

`extract`, `merge` and `pack` are named presets for the bindings their names
suggest. `run` is the general form. All of them use the same precedence and
print the same `--explain` line.

**Flows declare intent and no location.** A flow document includes a binding
only when it is *intrinsic to what the flow is*. Even then it sets only the
*kind*, and never a path or a concrete store. A translation flow produces
files, so it leaves its sink unset and the invocation places the result. An
analysis or check flow produces no document, so it declares `sink: none`. A
flow that only works over an existing workspace can declare `source: store`.

```yaml
# A translate flow: binding-agnostic. The ends come from where it is run.
spec:
  steps:
    - tool: recycle
    - tool: translate
    - tool: qa
```

```yaml
# A check flow: intrinsically process-only. It never emits a document, anywhere.
spec:
  sink: none
  steps:
    - tool: qa
```

A flow's only binding is its intrinsic intent, so no flow has its own output
path that could surprise a reader. The same flow document runs over a loose
file, a `.kpz` workspace or a project, and `--explain` shows where a given
run's content goes.

**In a project, a run writes to the store.** When a `kapi.yaml` recipe is in
scope, a run with no explicit sink commits its work as overlays to the project
block store and writes no document. Writing the per-locale files is a
separate, explicit step (`kapi merge`). The store is the working copy. A second
run reuses the overlays that are already there and recomputes only what changed
([Content packages](../multilingual/content-packages.md)). A translation
overlay's source stamp comes from the block's source as its reader produced it,
before any step such as `redact` or `script` rewrote it. A merge applies the
overlay only while that stamp matches the source the merge reads. If the stamp
refers to another source, the merge counts the overlay as stale. The translate
tools, `commit-targets`, `pseudo-translate` and the content-memory prefill of a
`.kpz` extract stamp what they write. So an overlay without a stamp was written
by an earlier kapi, or imported by block hash without its source text. The
merge counts it as stale too and reports its file and locale. A merge from a
skeleton also leaves it out, and `kapi up` treats the block as work: the next
translating pass drafts it again.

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
recipe's existing per-format config and presets apply to inner content in the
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

- A flow definition is portable across origins. The same flow runs in the file
  CLI, in a `.kpz` workspace and in a project, because it only ever receives a
  session of Blocks.
- A `.kpz` workspace, `extract` and `merge` are ordinary `source` / `sink`
  bindings with no special handling.
- Process-only runs make incremental, resumable workflows the default. kapi
  writes a file only when a sink requests it.
- `kapi run <flow> -i file.json -o out.json` uses the `file` binding on both
  ends. It is the common case and needs no extra setup.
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
- One scheme vocabulary covers the CLI locator, the flow document and the tool
  resolver, so a binding reads the same wherever it appears. Bare paths keep
  the common case short. `scheme:` removes any ambiguity when needed.
- The documented precedence and `--explain` keep the resolved binding visible.
  Layered defaults (flow intent under project context under an explicit flag)
  are never hidden configuration.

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
