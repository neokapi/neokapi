---
id: e-04-flows-and-io-binding
sidebar_position: 4
title: "E-04: Flows and I/O binding"
description: "A flow is a pure transformation over a stream of Blocks backed by a block-store session; where content enters (the source binding) and where results go (the sink binding) are resolved from invocation context rather than baked into the flow graph."
keywords: [neokapi, architecture decision, flow, source, sink, binding, block store, kpz, process-only, container, locator]
---

# E-04: Flows and I/O binding

## Summary {#summary}

Three nouns divide the work: a **tool** is the unit of work, a **flow**
is a named reusable *composition* of tools, and a **binding** is an end: where
content enters and leaves. A flow is a **pure transformation over a stream of
Blocks** backed by a block-store session: it owns no I/O, and a single tool is
not a flow. *Where content enters* (the **source binding**) and *where results
go* (the **sink binding**) are resolved from invocation context, not encoded in
the flow graph. The same flow definition runs whether its content comes from a
file, a `.kpz` workspace, the project block store, or an imported interchange
file, and whether its results are written to a file, committed as overlays to
the store, or both.

A sink is **optional**. A *process-only* run lands its work as overlays in the
project or `.kpz` and emits no file; materialization is a separate, later sink
operation (`merge` / `export` / `pack`). This gives the `.kpz` lifecycle a
first-class shape: `extract` (source → store), `run` / transform (store → store),
`merge` (store → file).

A source can also **fan out**: an archive path expands to one `file` run per
inner entry (so a packaged format nested inside an archive round-trips
faithfully), and the matching sink repacks, copying untouched members
byte-for-byte. The same enumerate → process → write-back shape generalizes from
files to **remote providers**, which is the contract a source-connector plugin
implements.

**Transformers** ([E-03](e-03-tool-system.md)) come in two kinds: *idempotent
model-settling transforms* that run **once at ingest** and persist to the store,
and *round-trip-paired brackets* (redact … unredact) that are part of a **run's**
source/sink wiring.

Bindings are named by one scheme vocabulary across the CLI, the flow document,
and the existing resource URIs. A concrete binding resolves by precedence
(explicit flag, then project or `.kpz` context, then the flow's intent, then
auto-detection), and `kapi run --explain` always shows the resolved
`source → sink`. A flow declares only *intrinsic intent*
(`sink: none` for an analysis flow), never a path.

## Context {#context}

A pipeline runs at many origins and destinations. The same translation flow
processes a loose file on a laptop, the blocks already held in a project's store,
a `.kpz` workspace, or content imported from an interchange file; and its results
land in a translated file, as overlays committed to the store, or in an
interchange file bound for a translator. The work the flow does (leverage,
translate, check) is the same in every case; only where the content enters and
leaves differs.

The processing engine is built around that fact. `flow.DefaultExecutor`
orchestrates tools over a `blockstore.Session` and has no notion of files,
readers, or writers; I/O is at the edges, outside the flow. This AD names
those edges and settles two questions:

1. The flow's shape is `source → {flow} → sink`: the ends are context-wired
   bindings, not a fixed read → process → write baked into the graph.
2. A run need not produce a file: it can be **process-only**, landing its work in
   the store.

## Decision {#decision}

### Three nouns: tool, flow, binding {#three-nouns-tool-flow-binding}

I/O sits outside the flow, leaving three concepts, each with exactly one job:

- **Tool**: the unit of work. A single capability-typed transformation over the
  Part stream: `Annotate`, `Produce`, or `Transform`
  ([E-03](e-03-tool-system.md)). A tool runs on its own; it needs no flow.
- **Flow**: a named, reusable **composition** of tools. A flow carries the
  ordering and the per-tool configuration, and nothing else. It is *the
  recipe*.
- **Binding**: the ends. Where content enters (source) and where results leave
  (sink). A binding belongs to neither the tool nor the flow; it is supplied by
  the invocation and the project.

Invoke a single tool directly as a tool command. Use a flow to compose tools;
`kapi flows` lists these compositions. A flow provides:

- **Configuration**: a flow pins each tool's settings, so it is a *configured*
  recipe (`recycle{fuzzy:75}` → `translate{provider:anthropic}` → `qa`), not
  merely an ordered set of tool names.
- **Order**: a flow runs as a linear chain of tools, each feeding the next.
  Its definition is stored as nodes and edges, and the steps parser accepts
  `parallel:` branches, but every host path runs an ordered tool list: the
  CLI and project runners build one tool after another
  ([E-01](e-01-processing-engine.md#flow-definitions)).
- **Identity and reuse**: a flow has a name and a source (built-in, user,
  project). A project's `flows:` block is its vocabulary of named operations,
  versioned with the recipe and shared like any other artifact. A project with
  many flows keeps each in its own YAML file, named for the flow, in a committed
  directory the recipe names with `flows_dir:`; there is no default directory.
  A name resolves to the most specific definition, by one rule on every
  surface (`kapi run`, `kapi up`'s `defaults.flow`, `kapi flows`, the MCP
  `list_flows` and `run_flow` tools, Kapi Desktop's flows page and runner;
  `host.ResolveProjectFlow`, with `host.FlowList` as the one listing): the recipe's inline flow, then
  the file of that name, then the built-in flow of that name. A plugin
  contributes the tools and formats a flow's steps name, and no flows of its
  own. A project that declares `translate` runs its own, and `kapi flows`
  lists it in place of the built-in. The porcelain verbs (`kapi translate`,
  `kapi pseudo-translate`) belong to kapi, so they always run the built-in
  flow they are named for. The directory
  never sits under `.kapi/`, which is a disposable cache for one checkout
  ([C-01](../context/c-01-project-model.md)): the loader rejects such a
  `flows_dir:`, reads nothing in `.kapi/flows/`, and warns once when flow files
  sit there. Both forms are one steps spec to the project runner
  (`core/project.LoadDirFlow`). A flow file's steps name no paths; the run
  takes its files from the recipe's collections or from `--input`. A flow is
  portable, declarative intent and owns no I/O, so it is packed in a project's
  portable twin, the `.kpz` package
  ([M-06](../multilingual/m-06-content-packages.md)), like any other recipe field.
- **Transformer roles**: ingest-time settlers and the round-trip brackets (§4)
  are distinct transformer roles, validated by the placement pass
  ([E-03](e-03-tool-system.md)), not a flat run of tools.

A flow is an ordered tool chain over a session
([E-01](e-01-processing-engine.md)). Reading and writing files belongs to the
binding, and running one tool needs no flow.

### 1. The flow is the middle; source and sink are bindings {#1-the-flow-is-the-middle-source-and-sink-are-bindings}

A flow operates only on a stream of Parts backed by a session. The endpoints are
a small, separate **binding** vocabulary (`core/flow.BindingKind`), resolved from
invocation context:

| Binding | Source role (in) | Sink role (out) |
| --- | --- | --- |
| `file` | `DataFormatReader` over file bytes | `DataFormatWriter` + skeleton round-trip ([E-02](e-02-format-system.md)) |
| `store` (also spelled `kpz`) | existing blocks + overlays from a persistent store | commit overlays; no materialization |
| `interchange` (`xliff`, `po`, `tmx`, `tbx`) | overlays landed from an interchange file ([M-01](../multilingual/m-01-bilingual-interop.md)) | emit interchange |
| `none` | none | discard (observation and metrics only) |

An archive path is not a fifth kind: it **fans out** to one `file` binding per
inner entry (§6).

The defining property: **a flow definition is identical across bindings.** The
same `translate-qa` flow runs in the file CLI, against a `.kpz` workspace, and
against a project; only the binding differs.

Each binding also advertises the **ports** it provides
([F-02](../foundations/f-02-content-model.md),
[E-03](e-03-tool-system.md)): a plain `file` source carries source content only;
a bilingual interchange source adds a committed `target`, segmentation, and
alignment; the content store adds every persisted stand-off layer. The flow
loader uses this to validate the contract end to end: a flow whose first tool
needs a port the source cannot supply, with no upstream tool to produce it, is
rejected at build (`FlowDefinition.ValidateDataFlow`). So `qa`, which requires a
`target`, is valid against a bilingual source or after a translate step, but
rejected against a plain monolingual `file` source on its own.

### 2. Reader and writer are bindings, not graph nodes {#2-reader-and-writer-are-bindings-not-graph-nodes}

The flow document carries only its steps. Where content enters and leaves is a
top-level `source:` / `sink:` spec, not a node in the tool graph. The `file`
binding is the default, so an unqualified `kapi run <flow> -i file.json -o
out.json` is `source: file`, `sink: file`. A `.kpz` workspace is `source: store`;
`merge` is `source: store` with `sink: file`. One binder interface backs them
all, so the engine never special-cases an origin.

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

### 3. Sink is optional → process-only runs {#3-sink-is-optional--process-only-runs}

A run whose `sink` is `store`, or absent, commits its overlays to the project or
`.kpz` block store and **emits no file**. Materialization is a distinct sink
operation: `merge` (store → file via skeleton), `export` (store → interchange),
or `pack` (store → `.kpz`). This separates *doing the work* from *handing it
out*, and gives the workspace lifecycle its natural grain:

| Command | Source | Sink | |
| --- | --- | --- | --- |
| `extract` | file | store | ingest sources into the store |
| `run` / transform | store | store | **process-only**: commit overlays, emit nothing |
| `merge` | store | file | materialize via the skeleton |

Because the block store is append-only and content-addressed, a process-only run
is **idempotent and resumable**: re-running skips work whose overlay already
exists, anchored to the current block hashes
([M-06](../multilingual/m-06-content-packages.md)). The store *is* the workspace.

### 4. Transformers: settlers and brackets {#4-transformers-settlers-and-brackets}

Transformers ([E-03](e-03-tool-system.md)) are ordinary ordered steps; the
framework applier rewrites the source inline, so each transformer settles the
model before the steps that follow it, and the placement pass validates the
ordering. At the binding level their two uses are distinct:

- **Ingest-time settlers**: *idempotent, model-settling* transforms
  (segmentation, normalization) belong to **bringing content into the store**,
  not to each flow. They run **once at ingest** and persist as overlays; later
  flows see the settled model and never recompute it. This avoids redundant
  per-run work and the drift hazard of re-settling the canonical model on every
  run.
- **Run brackets**: *paired, policy-bearing* transforms (redact … unredact,
  [C-10](../context/c-10-redaction.md)) bracket a single run and may vary per run
  or provider. They are part of the **run's** source/sink wiring: the opening
  step redacts what the source binding produced, and the closing step restores
  before the sink binding writes. The built-in `secure-translate` flow (redact ·
  translate · unredact) is exactly this shape.

A transform that is genuinely both, idempotent *and* recoverable, may be declared
at ingest; the run-bracket form is for transforms whose restore must happen
inside the run.

### 5. Resolving a binding across the CLI and flow surfaces {#5-resolving-a-binding-across-the-cli-and-flow-surfaces}

A binding is named by the same small scheme vocabulary (§1) on every surface
(the CLI, the flow document, and the resource URIs the tool resolver understands):
the content memory (`memory:`), the terms store (`terms:`), and segmentation
rules (`srx:`), all resolved in `core/flow/resolve.go`. This follows two
conventions a user already knows: *detect-by-extension with an explicit override*
(as in format-converting tools) and *scheme-prefixed endpoints* (as in file-sync
tools).

**Precedence.** A concrete binding resolves from the first source that names one,
in order: an explicit CLI flag, the project or `.kpz` context, the flow's
declared intent, then auto-detection. `kapi run --explain` prints the resolved
`source → sink` and executes nothing, so the chosen binding is always visible.

**The CLI carries the locator; bare paths are detected, schemes are explicit.**
`-i` / `-o` accept either a plain path or a `scheme:` locator. A plain path is
bound by detection: its extension or kind selects the binding (`.kpz` → the workspace
store, `.xliff` / `.po` → interchange, a plain document → `file`). A `scheme:`
locator forces the binding and removes any ambiguity: `-o store:` is the block
store, while `-o locales/` is a directory of files. `file:` forces a path that
would otherwise read as a scheme, and any unrecognised `prefix:` is treated as
part of a path, so a Windows drive letter never parses as a scheme. Each example
below shows the resolved `source → sink`:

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

`extract`, `merge`, and `pack` are named presets for the bindings their names
imply; `run` is the general form. All resolve through the same precedence and
report the same `--explain` line.

**The flow declares intent, never a location.** A flow document carries a binding
only when it is *intrinsic to what the flow is*, and then only the *kind*, never
a path or a concrete store. A translation flow materializes, so it leaves its
sink unset and lets the invocation place the result; an analysis or check flow
produces no document, so it declares `sink: none`; a flow that only makes sense
over an existing workspace may declare `source: store`.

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

A flow's only binding is intrinsic intent, so there is no per-flow output path to
surprise a reader; the same flow document runs over a loose file, a `.kpz`
workspace, or a project, and `--explain` shows where a given run's content lands.

**In a project, a run lands in the store.** When a `kapi.yaml` recipe is in
scope, a run with no explicit sink commits its work as overlays to the project
block store and emits no document. Materializing the per-locale files is a
separate, explicit step (`kapi merge`). The store is the working copy: a re-run
reuses the overlays already present and recomputes only what changed
([M-06](../multilingual/m-06-content-packages.md)). A translation overlay's
source stamp is taken from the block's source as its reader produced it, not
as a step such as `redact` or `script` rewrote it. A merge applies the overlay
only while that stamp names the source the merge reads, and counts one that
names another source as stale. The translate tools, `commit-targets`,
`pseudo-translate` and the content-memory prefill of a `.kpz` extract stamp
what they write, so an overlay with no stamp was written by an earlier kapi or
imported by block hash without its source text. The merge counts it as stale
too and names its file and locale, a merge from a skeleton leaves it out as
well, and `kapi up` treats the block as work: the next translating pass drafts
it again.

### 6. Archives: a source that fans out, a sink that repacks {#6-archives-a-source-that-fans-out-a-sink-that-repacks}

Some inputs are not one document but a **namespace of documents**: a ZIP, a TAR,
a `.tar.gz`. These are **not formats**: a format is the implementation of the
`file` binding for a *single* document ([E-02](e-02-format-system.md)). An
archive is a *binding shape*: it determines where content enters and leaves, and it
expands to many `file` bindings.

This is the same shape as `kapi extract src/*.json -o work.kpz`
(`file(glob) → store`), a source that fans out to N documents. An archive source is
that pattern with the namespace *inside* a container instead of on the
filesystem. The decisive property follows for free: **each inner entry is a real,
standalone `file` run**, so it inherits the whole file machinery: per-entry
format detection, per-entry configuration, and the `file` sink's **skeleton
round-trip**. A packaged, skeleton-bound format (OpenXML, EPUB, ODF) *inside* the
archive therefore round-trips faithfully, because it is processed by its own
reader and writer, not flattened into a parent document.

- **Source (fan-out).** Enumerate the archive's regular-file entries; each is
  resolved and run as its own `file` source. An entry whose format is binary
  (image, audio, video), a bilingual interchange file, a nested archive, or
  unrecognised is carried to the sink untouched.
  Enumeration is bounded by the shared zip-bomb, size, and entry-count guards.
- **Sink (barrier repack).** Unlike a folder sink, which writes N independent
  files, an archive sink must emit **one valid container atomically**. It is a
  *barrier*: it buffers the processed entries, then rebuilds the container from
  the **original bytes**, splicing in only the entries that were processed and
  copying every other member (structure, entry order, metadata, compression,
  binaries) byte-for-byte.

The fan-out and repack are a small, provider-agnostic substrate (`core/container`:
`Walk` for an in-memory container, `Transform` for a streaming one, `OpenEntry`
for a single entry) with no dependency on the format registry or the flow engine;
the per-entry *processing* is injected by the caller. A read-only `archive`
reader is kept as the **inspection** face only: it surfaces each entry's content
so `kapi inspect bundle.zip` shows what is inside; it has no writer, because
processing an archive is the binding shape above, not a format round-trip.

**Memory: the whole archive is never loaded.** `Transform` opens a ZIP with
random access (central directory plus seeks) and streams a TAR or TAR.GZ; it
visits one entry at a time, materialises an entry's bytes only when the processor
actually reads it (so untouched members are raw-copied for ZIP and piped through
for TAR, never buffered), and writes the output container incrementally. Peak
memory is a single entry, never the archive and never the full set of entries or
results. Each entry runs through `FileRunner.RunStream` (bytes in, bytes out),
with **no per-entry temp file** staged on disk. For a **streaming-capable** inner
format ([E-02](e-02-format-system.md)) the entry is not even buffered whole: it
is read and written as a stream. A whole-document inner format is still buffered
for the duration of its own processing (that is the format engine's
whole-document contract), but only one entry is held at once. The inspection read
path is the one exception: the engine hands a format reader the buffered
document, so the read-only `archive` reader receives the archive bytes up front,
though it still streams entries one at a time via `Walk`.

**Addressing.** An archive fits the locator vocabulary (§5): a bare `.zip` /
`.tar` / `.tgz` / `.tar.gz` path detects as a container, and a single inner entry
is addressed with the JAR-style bang separator: `release.zip!docs/x.md`. The
split is single-level and requires the left side to be an existing container
file, so a real filename containing `!` is never mistaken for a locator, and
nested-archive addressing is out of scope. No new URL scheme is introduced: kapi
inputs stay paths, so a scheme prefix is reserved for genuine remote endpoints
(§7).

Reads honour the locator by opening just that entry (`container.OpenEntry`:
random access for ZIP, scan for TAR; the archive is not loaded whole), so
`kapi inspect release.zip!docs/x.md` and the toolbox utilities on one inner file
work. Inner content is attributed back as `<archive>!<entry>` everywhere a source
is shown (`kapi inspect` records, `kapi inspect --stats` rows, toolbox match prefixes),
via a `container.entry` property the archive reader stamps on every block. Writes
follow the binding: editing a single entry splices just that entry back through
the barrier sink, leaving every other member byte-for-byte; editing a whole
container edits each eligible entry and repacks. Without an in-place flag, a
single-entry edit prints the edited entry and a whole-container edit streams the
repacked archive to stdout ([S-04](../surfaces/s-04-toolbox.md)).

**Per-entry configuration.** Because each entry is an ordinary `file` run, the
recipe's existing per-format config and presets apply to inner content the same
way they apply to loose files; there is no parallel "entries" configuration
language.

### 7. Beyond files: provider sources and sinks {#7-beyond-files-provider-sources-and-sinks}

The archive shape (*enumerate a collection into independent items, process each,
write the results back as a batch*) is not specific to archives. It is the same
shape a **remote provider** has: a CMS, a headless API, or a SaaS service exposes
a *collection* (a space, a project, a content type) whose *items* are individual
documents. A plugin declares one with the `source_connectors` capability
([E-05](e-05-plugin-system.md)); the local file and git connectors are the
filesystem instance of the same idea.

The binding vocabulary generalizes cleanly:

| | archive (file) | provider (remote/CMS) |
| --- | --- | --- |
| source fan-out | enumerate archive entries | list collection items (paginated) via the API |
| per-item run | inner `file` run + skeleton round-trip | item run; the connector supplies the format (often a rich-text JSON or HTML body) |
| sink | barrier repack into one archive | batch write-back: update each changed item, or one bulk call |
| addressing | `release.zip!path` | the connector's own URI scheme |
| identity for resume | entry path | the provider's stable item id + revision |

Two differences matter, and they are properties of the provider, not of the
binding contract:

1. **The sink is rarely byte-exact and rarely atomic.** A filesystem archive is
   rebuilt wholesale from original bytes; a remote sink writes each item back
   through the provider's API, item by item, and "everything else preserved" is
   the provider's responsibility, not a byte copy. So a provider sink is an
   *incremental* barrier (write each processed item, leave the rest) rather
   than a *whole-artifact* one.
2. **Identity is provider-defined and must support resume.** An archive entry is
   addressed by path; a remote item by a stable id plus a revision or etag. This
   is exactly what the `store` binding already provides (content-addressed,
   resumable, process-only overlays), so the natural pattern is **provider source
   → store** (extract once, resumable) and a later **store → provider** publish,
   mirroring `extract` / `merge` for files.

So a remote connector is the *provider* family of the same source/sink
abstraction: it reuses the enumerate → process → write-back contract and the
`store` binding for incremental state, and supplies enumeration, per-item format,
item identity, and write-back. The `core/container` substrate is the file
instance; a connector is the remote instance. What is **not** shared is the
byte-exact whole-artifact repack: that is a property of a self-contained file,
and a remote provider substitutes its own API write-back.

## Consequences {#consequences}

- A flow definition is portable across origins: the same flow runs in the file
  CLI, a `.kpz` workspace, and a project, because it only ever receives a session of
  Blocks.
- A `.kpz` workspace, `extract`, and `merge` are ordinary `source` / `sink`
  bindings, not special cases.
- Process-only runs make incremental, resumable workflows the default; a file is
  materialized only when a sink requests it.
- `kapi run <flow> -i file.json -o out.json` is the `file` binding on both ends:
  the zero-ceremony common case.
- Ingest-time settling avoids per-run segmentation and normalization
  recomputation and keeps the canonical model stable across a project's lifetime.
- The flow editor surfaces source and sink as **endpoint pickers** (file · store
  · interchange · none) rather than reader/writer nodes; transformer placement
  ([E-03](e-03-tool-system.md)) and overlay capability
  ([F-02](../foundations/f-02-content-model.md)) are independent of bindings.
- The executor binds nothing: it orchestrates tools over a session, and the
  bindings sit outside it.
- An archive is a fan-out over the `file` binding, not a format: per-entry
  detection, config, and skeleton round-trip come for free (a packaged format
  *inside* an archive round-trips faithfully), and a barrier sink repacks,
  preserving untouched members byte-for-byte. The fan-out and repack are a
  provider-agnostic substrate; a read-only `archive` reader remains only as the
  inspection face.
- The same enumerate → process → write-back shape extends to remote connectors
  (§7), which reuse the `store` binding for resumable state. The byte-exact
  whole-artifact repack is the file-only specialization.
- The flow noun means *composition*: with I/O at the edges, a flow carries
  configuration, order, identity, and phase structure. A single tool stays a
  tool.
- One scheme vocabulary spans the CLI locator, the flow document, and the tool
  resolver, so a binding reads the same wherever it appears. Bare paths keep the
  zero-ceremony common case; `scheme:` is the unambiguous escape hatch.
- A documented precedence plus `--explain` keeps the resolved binding visible, so
  layered defaults (flow intent under project context under an explicit flag)
  are never hidden configuration.

## Related {#related}

- [E-01: The processing engine](e-01-processing-engine.md): the executor is the pure middle; this AD names its endpoints
- [E-02: The format system](e-02-format-system.md): readers and writers are the `file` binding's implementation; skeleton round-trip is a sink concern
- [E-03: The tool system](e-03-tool-system.md): tools, the IO contract, and the transformer placement pass
- [E-05: The plugin system](e-05-plugin-system.md): the `source_connectors` capability behind a provider binding
- [C-01: The project model](../context/c-01-project-model.md): the project block store as a source and a sink
- [M-06: Content packages](../multilingual/m-06-content-packages.md): the `.kpz` workspace; process-only = the `store` sink; content-derived cached resume
- [C-10: Redaction and clearance](../context/c-10-redaction.md): redact/unredact as run brackets rather than ingest settlers
- [F-02: The content model](../foundations/f-02-content-model.md): overlays are the unit a sink commits and a source rehydrates
