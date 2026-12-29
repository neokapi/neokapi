---
id: tool-system
sidebar_position: 3
title: "The tool system"
description: "A tool is one composable pipeline stage. It reads Parts from an input channel and writes Parts to an output channel. BaseTool passes unhandled Parts through, and the handler a tool sets limits what it can write."
keywords: [neokapi, architecture decision, tool system, BaseTool, pipeline stage, capability, IO contract, tool group, schema, immutability]
---

import { PipelineDiagram } from "@neokapi/docs-shared";

# The tool system

## Summary {#summary}

A tool is a single stage in a processing pipeline. It reads Parts from an input
channel and writes Parts to an output channel. Tools compose into flows. The
pipeline engine runs flows ([the processing engine](processing-engine.md)). The
`BaseTool` struct has optional handler fields: a capability-typed block handler
(`Annotate` / `Produce` / `Transform`) and untyped handlers for other Part
types. Most tools implement only the handler for the Part type they process.
Everything else passes through unchanged. The block handler a tool sets also
determines what the tool can write. Tools declare parameter schemas through
`SchemaProvider`. The schemas drive CLI flag generation, flow-editor config
panels, and validation. An IO contract on `ToolMeta` declares locale
cardinality, the stand-off layers a tool produces, and its side effects. With
it, the runner can infer locale iteration and the flow editor can show data
flow. A tool that can use one of several interchangeable backends is a **tool
group**. It registers self-describing members with a default. The user selects
and configures one member at a time.

## Context {#context}

Most tools process only one or two Part types. A translation tool processes
Blocks. A word counter reads Blocks. A binary extractor handles Media. If every
tool had to implement the full `Process(ctx, in, out)` method with a type switch
over all Part types, the result would be repetitive boilerplate and a risk of
dropping Parts by accident.

Apart from dispatch, the tool system must provide the same information to the
CLI, the flow editor, and plugin consumers:

- What parameters does this tool accept, and what are their types?
- How many locales does it operate on? Which ones?
- What stand-off layers does it produce? Which does it consume?
- What external systems does it touch (content memory, terms, remote APIs)?

## Decision {#decision}

### Tool interface and BaseTool dispatch {#tool-interface-and-basetool-dispatch}

A [`tool.Tool`](https://github.com/neokapi/neokapi/blob/main/core/tool/tool.go)
supplies its name and description, accepts configuration and processes a
stream of Parts. The caller owns both channels. A tool must observe
cancellation on reads and writes and join its workers before returning.
The caller closes the output when the tool returns.

[`BaseTool`](https://github.com/neokapi/neokapi/blob/main/core/tool/base.go)
dispatches by Part type. A tool can register handlers for data, media,
layers and groups. A tool that handles blocks selects one capability.

| Handler | View | Permitted result |
| --- | --- | --- |
| `Annotate` | `BlockView` | Attach annotations, overlays and properties |
| `Produce` | `VariantView` | Write a target edition |
| `Transform` | `BlockView` | Return an edit plan for the framework to apply to the source |

The [view interfaces](https://github.com/neokapi/neokapi/blob/main/core/tool/view.go)
share `BlockReader`. A reader receives live runs and must treat them as
read-only. `VariantView` adds `TargetWriter`. Use the view's `Context()`
for calls made on behalf of a block. An annotation implementing
`ContextBinder` can scope the request, for example with the redaction
policy that applied to the source.

`BaseTool.Process` reads Parts from the input channel. It dispatches Blocks to
the capability-typed handler that is set, and other Part types to their
`Handle*Fn`. It passes unhandled Part types through unchanged. Concrete tools
embed `BaseTool` and set only the handlers they need. A tool that needs the full
stream (batching, 1→N fan-out, cross-block state) overrides `Process` directly.
It writes a buffered block through `tool.WriteAs`. `tool.WriteAs` passes a view of
the block to a typed handler and returns any write the view could not apply.

A block handler that calls `Drop()` on its view, or a `Handle*Fn` that returns
nil, removes that Part from the stream, and nothing is emitted in its place. A
tool that overrides `Process` reports such a Part through `tool.LeftParts`. What
the output file contains for it is a matter of
[the write stage](processing-engine.md#the-write-stage).

`tool.RetryTool` retries a `BaseTool`'s capability-typed block handler, with
backoff, on the errors that its configuration lists as retryable. If the list is
empty, it retries on every error. It wraps the handler on a private copy of the
`BaseTool`, so the caller's tool keeps its own handlers. A retried handler must
be idempotent: a retry keeps the block writes and external effects of the
previous attempt. A tool that overrides `Process`, or sets no typed block
handler, runs once. Its input channel cannot be rewound, and its earlier output
may already be downstream. Cancellation and deadline errors return at once.
`SessionProcess` passes through to a wrapped `SessionTool`, which handles any
retry inside its session.

### SessionTool extension {#sessiontool-extension}

The channel-based `Tool.Process` is a forward-only transform. Some tools need
random access to the project's block state. They look up blocks by content
hash. They read earlier overlays (memory matches, check findings, targets from
an earlier run) to skip work that is already done. They write annotations that
later tools in the same run or a later run will read. Those tools implement
[`SessionTool`](https://github.com/neokapi/neokapi/blob/main/core/tool/session.go)
and retain the streaming `Tool` contract. The executor owns the session
lifecycle.

1. The executor opens a `blockstore.Session` on the store supplied by its
   caller. Without an explicit store it uses an in-memory store.
2. For each tool, the executor calls `SessionProcess` when the tool implements
   `SessionTool` and the store reports that it is persistent. Otherwise it calls
   the plain streaming `Process`. Every tool gets `Process` over an ephemeral
   store. Hybrid implementations are allowed: `SessionProcess` can read from
   `in`, add data through the session, and emit to `out`.
3. The executor commits the session on success or rolls back on error. Tools must
   not call `Commit` or `Rollback` themselves.

Every `SessionTool` also implements `Tool`, so flow composition works whether
or not a step uses the session. See
[the SessionTool authoring guide](/contribute/implementation/engine/session-tool-authoring)
for idiomatic patterns.

### Tool categories {#tool-categories}

Every tool declares one of six canonical categories. A category sets
expectations for idempotency and ordering. The reference and the config UI group
tools by category:

| Category | Constant | Responsibility |
| --- | --- | --- |
| `translation` | `schema.CategoryTranslation` | produces target content |
| `quality` | `schema.CategoryQuality` | validates a target; produces check or term findings |
| `analysis` | `schema.CategoryAnalysis` | read-only metrics and reports |
| `text-processing` | `schema.CategoryTextProcessing` | rewrites, segments, or redacts source |
| `convert` | `schema.CategoryConvert` | format conversion |
| `pipeline` | `schema.CategoryPipeline` | composite or sub-pipeline |

### IO model {#io-model}

Each tool declares an IO contract in its `ToolMeta` (package `core/schema`). The
contract uses **`IOPort`s** (typed stand-off layers of a Block,
[the content model](../foundations/content-model.md)) instead of coarse part-type
names.
`Consumes` lists the ports a tool reads from upstream, and `Produces` lists the
ports it writes. An `IOPort`'s `Type` is an overlay type (`term`, `qa`, …), a
block-annotation type (`voice`, …), or a pseudo-port (`PortTarget` /
`PortSource`). Its `Side` sets which side the port applies to. `Optional` marks
a consumed port that the tool can do without.

`ToolMeta` also contains the tool's identity and category and the resources it
uses. A resource in `Requires` must be present for the tool to run. A resource
in `Accepts` is optional. `ToolMeta` also contains the locale cardinality and
default locale, the side effects, whether the tool is a recoverable transformer,
and the hints the CLI reads
([the field listing](../../implementation/engine/tool-registration.md#toolmeta)).

For example, `recycle` optionally consumes source segmentation. It produces a
memory-match annotation, an alternative translation, and `target`. `qa` requires
a `target` and produces the `qa` overlay. The flow loader uses these contracts
to validate data flow. If a tool in a flow needs a port that no upstream tool
and no source binding supplies, the loader rejects the flow at build time
([Flows and I/O binding](flows-and-io-binding.md)).

`Requires` also affects how the runner builds the flow. When a tool declares
`terms`, the runner opens the project's terms store and places the term stages
around the tool. `term-lookup` (package `terms`) runs `terms.Locate`, a single
pass over the terms store and the project manifest's `term_rules:`. It records where
declared terms are used and does not grade them. Enforcement then grades the
uses by the gate's own policy. When a tool declares `memory`, the runner injects
a content-memory provider from `--memory` or the project's own store.
`Accepts: memory` requests the same provider and does not fail when there is
none. The runner builds these stages itself and does not register them, so they
do not appear in `kapi tools`. They are how the runner applies a declaration.

Every governed step reads its terminology from one `kapi.yaml` key, `term_rules:`.
The key is a list of `profile.TermRule`. Each rule has one term, the term to use
instead, how strictly the rule applies, and an optional concept id that links it
to the terms store and the graph. `profile.TermRuleMap` is the single projection
into the map that a prompt or a check uses. That map is an input to the context
fingerprint that a target's `Origin` records
([the content model](../foundations/content-model.md)).

#### Locale cardinality {#locale-cardinality}

Tools declare how many locales they operate on per execution:

```go
type LocaleCardinality string

const (
    // Monolingual: operates on a single locale.
    Monolingual LocaleCardinality = "monolingual"

    // Bilingual: operates on exactly two locales, provided as a pair.
    Bilingual LocaleCardinality = "bilingual"

    // Multilingual: operates on N locales simultaneously.
    Multilingual LocaleCardinality = "multilingual"
)
```

Cardinality describes **how many** locales a tool needs. The runner or the flow
configuration supplies **which** locales at runtime. The tool never hardcodes
them.

Cardinality, together with the `target-language` entry in `Requires` and
`Accepts`, also determines whether a run can specify a target language for the
tool. `ToolMeta.TakesTargetLanguage` is true for a bilingual or multilingual
tool. It is also true for a monolingual tool that requires or accepts
`target-language` or sets a `DefaultLocale`. It is true for a tool with no
declared cardinality. `search-replace` and `xml-validation` accept a target
language. They work on the source and, when the run specifies a target, on that
target as well. That target must exist in the input, as it does in a bilingual
file. A monolingual input has no target, so
`kapi exec case-transform app.json --target-lang fr` writes the transformed
source to `fr/app.json` and overwrites any file already there. `kapi exec <tool>`
adds the `--target-lang` flag based on this value. A tool that works on the
source only, such as `redact` or `encoding-detect`, has no such flag.
`TestToolsDeclareTheTargetLanguageTheyRead` in `core/tools` checks that the
declarations match what each tool's config factory reads.

Every `kapi exec` command has `--source-lang` beside `--format` and
`--encoding`, because every run passes the source language to the format
reader. The reader labels each block with it. In a multilingual file that does
not mark its source variant, the reader uses it to select the source variant.
A monolingual tool whose result also depends on the source language declares
`source-language` in `Accepts`. Segmentation is an example: it selects its rules
by the source language.

#### Uniform locale access {#uniform-locale-access}

A block stores its content as peer editions
([the content model](../foundations/content-model.md)). The edition the block was read
in, in the language set by `SourceLocale`, anchors the document skeleton and
inline code positions. Tools should not need to check whether a locale refers to
that edition or to a translation. They only need the text for a given locale:

```go
// Text returns the plain text for a locale: the source text if the
// locale matches the Block's source locale, otherwise the target text.
func (b *Block) Text(locale LocaleID) string

// SetText writes text for a locale (source if it matches the source
// locale, otherwise a target).
func (b *Block) SetText(locale LocaleID, text string)

// HasLocale reports whether the Block has content for the locale.
func (b *Block) HasLocale(locale LocaleID) bool
```

A bilingual tool comparing `[fr, de]` calls `block.Text("fr")` and
`block.Text("de")`. The code is the same whether `fr` is source or target.
`SourceText()` and `TargetText(locale)` are available when a tool needs the
edition the block was read in, or one specific translation. The view's
`SetEdition` and `RemoveEdition` write any derived edition by its full key
(`model.EditionKey`: locale, tone and channel).

#### Segment iteration {#segments-one-iterator-over-segmented-and-unsegmented-blocks}

A segment is a span in the segmentation overlay. It is not a structural type
([the content model](../foundations/content-model.md)). Without help, every tool
that works per segment would repeat the same branch. It would iterate the spans
when a segmentation overlay exists, treat the whole block as one segment when
none exists, and map each per-segment write back into the right run range. The
tool views (`core/tool/view.go`) implement that branch once:

`BlockReader.SourceSegments` yields the selected source layer or a
single whole-block segment when there is no segmentation.
`TargetWriter.TargetSegments` adds writable segments for one target
locale. The writer splices each segment back into its range and preserves
ignorable spans.

Reads reuse `Anchor.ExtractRuns`. Writes use the inverse splice, which respects
half-open ranges and `Span.Ignorable()`. A segment reads a translation's text
through that translation's own segmentation (`Block.TargetSegmentation`), never
through the source's. A tool that needs the whole block keeps using
`SourceRuns()`. A tool that needs segments calls `SourceSegments("")`, on any
side and any named layer. It can combine this with the `alignment` overlay to
match source segments with target segments.

#### Stand-off types and the payload registry {#stand-off-types-and-the-payload-registry}

The stand-off types a tool consumes and produces are typed string constants
([the content model](../foundations/content-model.md)). Positional, run-anchored layers
use the `OverlayType` constants. Block-scoped metadata uses the annotation-key
constants. An overlay span's `Value` and an annotation value are both typed
payloads. The framework registers the well-known content payloads. Formats and
plugins register more types and their constructors through one payload registry
(`model.RegisterPayload` / `model.NewPayload`).
The constants are listed in [the note](../../implementation/engine/tool-registration.md#stand-off-type-constants).

A few of these string values (the memory-match annotation key `"tm-match"`, and
the memory and terms side effects below) keep spellings that differ from the
vocabulary the prose uses. Annotation keys and side-effect ids are stored and sent over the
wire. Renaming such a value splits a record into two instead of moving it. The
Go identifiers use the current vocabulary. The strings behind them stay the
same.

Every checker (terminology, do-not-translate, placeholder, quality, voice)
writes the same `qa` overlay. The overlay is a `core/check.FindingsAnnotation`
payload with a `[]check.Finding` and a rolled-up score. One scoring, annotation,
and governance path therefore serves all checkers.

A tool's `Consumes`/`Produces` lists these overlay and annotation types, or a
pseudo-port. The registry that identifies a payload's concrete type on the wire
also supplies the type names the flow validator checks the IO contract against.

Validating against the declared contract has three consequences. First, a wrong
`Consumes`/`Produces` on a built-in tool breaks a real flow. Each tool's
declaration is therefore audited against its actual reads and writes, and an
end-to-end test for each built-in flow guards it. Second, plugins can add overlay
and annotation types ([the plugin system](plugin-system.md)) through
`model.RegisterPayload`. A plugin-defined type crosses the plugin wire as a type
name and JSON. It is rebuilt as its concrete type wherever the payload
constructor is registered. Third, alignment is the only relational overlay. It
links a source span to a target span, so its payload stores the counterpart
range while the `Overlay` shape stays single-sided.

#### Side effects {#side-effects}

Side effects are a closed set of known external interactions:

```go
type SideEffect string

const (
    SideEffectMemoryRead  SideEffect = "tm-read"
    SideEffectMemoryWrite SideEffect = "tm-write"
    SideEffectTermsRead   SideEffect = "termbase-read"
    SideEffectTermsWrite  SideEffect = "termbase-write"
    SideEffectAPICall     SideEffect = "api-call"
    SideEffectAnalytics   SideEffect = "analytics"

    // RemoteSourceEgress marks a tool that sends source content to a remote
    // system, distinct from APICall: a local detector, terms, or
    // content-memory lookup must not carry it, every cloud-provider call must.
    SideEffectRemoteSourceEgress SideEffect = "remote-source-egress"

    // ProcessExec marks a tool that hands block content to a program
    // outside kapi (external-command), whatever that program does with it.
    SideEffectProcessExec SideEffect = "process-exec"
)
```

Most side-effect declarations are information for the flow editor and the
documentation. The runtime does not enforce them. A tool that declares a memory
write still runs normally with no content memory configured. It skips the write.
This keeps the tool interface simple and still gives the UI enough information
to show useful warnings. The exceptions are `RemoteSourceEgress` and
`ProcessExec`. The transformer placement pass and the redaction coverage check
raise a hard build error based on each. Some tools are remote only in some
configurations, such as a model tool pointed at a local runtime or the offline
demo provider. Such a tool removes `RemoteSourceEgress` through its contract
resolver when the configuration is local. A single-tool run under a redaction
policy places `redact` before a tool that declares `ProcessExec` or `APICall`.

#### Flow locale inference {#flow-locale-inference}

The runner reads the cardinality declarations in the tool chain to work out
which locales to process. This is the only place that selects locales by
applicability. The CLI's project flow run and the desktop runner both resolve
their locale passes through it, so the two always select the same locales.
The update loop (`kapi up`) deliberately selects by need instead: a pass runs only
for the locales that have not yet reached their ship gate.

The resolver is `ResolveFlowLocales`
([its signature and inputs](../../implementation/engine/tool-registration.md#flow-locale-resolution)).

Resolution returns a slice of locale sets, one set per execution pass:

| Flow               | Tools                                         | Passes                                 |
| ------------------ | --------------------------------------------- | -------------------------------------- |
| case-transform     | `[case-transform(mono)]`                      | `[[en]]`                               |
| pseudo-translate   | `[pseudo-translate(bi, default:qps)]`         | `[[en, qps]]`                          |
| translate          | `[translate(bi)]`                             | `[[en, de], [en, fr], [en, ja], ...]`  |
| translate+qa       | `[translate(bi), qa(bi)]`                     | `[[en, de], [en, fr], ...]`            |
| compare de vs fr   | `[comparison(bi)]` with config `[de, fr]`     | `[[de, fr]]`                           |
| cross-locale check | `[consistency-check(multi)]`                  | `[[en, de, fr, ja, nb, ar]]`           |
| translate + pseudo | `[translate(bi), pseudo(bi, default:qps)]`    | `[[en, de], [en, fr], ..., [en, qps]]` |

Mixed flows resolve to the union of all needed passes.

### Parameter schemas {#parameter-schemas}

Tools declare parameter schemas through the `tool.SchemaProvider` interface,
which returns a `schema.ComponentSchema`. `schema.FromStruct` generates one from
a Go config struct and its struct tags. `schema.ApplyConfig` converts a
configuration map from flow YAML to the typed struct
([the schema types](../../implementation/engine/tool-registration.md#parameter-schemas)).

The `ToolRegistry` stores schemas alongside factories via
`RegisterWithSchema(name, factory, schema)`. All built-in tools register
auto-generated schemas. Schema-driven features:

- **CLI flags**: `cli.RegisterSchemaFlags()` auto-generates Cobra flags from the
  schema, mapping camelCase properties to kebab-case flags.
- **Flow editor**: schema-driven config panels for tool nodes, reusing the same
  editor component that drives format configuration.
- **Validation**: `ComponentSchema.Validate()` checks parameter values against
  the schema.
- **JSON export**: `kapi tools schema <name>` prints the schema for any tool.
- **MCP exposure**: `host/mcp_tools.go` registers every CLI-visible tool on the
  `kapi mcp` stdio server. It maps the tool's schema plus a `text` input into the
  MCP input schema, and runs the tool over the supplied text. The exposed set
  **depends on the mode**, in the same way as the desktop's project/ad-hoc
  split. Inside a kapi project, the server lists only the tools the project
  declares, with the project's target language as the default. In ad-hoc mode it
  exposes the full set. Helpers that wrap resources (voice profile, terms,
  content memory) are written by hand in `host/mcp_voice.go`.

Model-backed tool schemas include provider fields (provider, API key, model, with
enum support for provider selection). Their CLI flags are therefore generated in
the same way as any other tool's.

### Registration {#registration}

Tools register into a `registry.ToolRegistry` with a name, a zero-argument
factory that builds the tool from a default config, a separate config factory
for flow YAML that overrides the defaults, and an optional parameter schema.
The model-backed tools register the same way. The real provider is resolved from
the config map, which contains the credentials, when the tool is created. It is
not resolved at registration ([Model and translation providers](model-providers.md);
[the registration calls](../../implementation/engine/tool-registration.md#registration)).

A plugin manifest can declare flow tools (`capabilities.tools`), and the
registry can list a tool it cannot build (`ToolRegistry.RegisterMetadata`).
However, the host registers no plugin tool, so a flow runs only built-in tools.
A plugin adds to a flow through its formats and its segmentation engines
([the plugin system](plugin-system.md)).

### Tool groups (pluggable backends) {#tool-groups-pluggable-backends}

Some tools are a family of interchangeable backends instead of one
implementation. `segmentation` runs on SRX rules, UAX-29, the browser
`Intl.Segmenter`, an LLM, or an ML segmenter. `qa` runs deterministic rules or an
LLM judge. `translate` runs any model provider. `entity-extract` runs a local NER
model, an LLM, or both. Each backend has its own configuration, and the family
has a sensible default.

A **tool group** models this. One of several self-describing **members**
provides the tool's behaviour. A discriminator field selects the member. The
group has a default member and common config. The user picks a member and
configures only that one. The group never merges the parameters of different
members.

[The note](../../implementation/engine/tool-registration.md#tool-groups) shows a group's registration.

Members are not registered as separate tools. They belong to the group. The
candidate members already exist in domain sub-registries: segmentation engines
([Segmentation](../multilingual/segmentation.md)) and model providers
([Model and translation providers](model-providers.md)).

A member can have its **own factory** (`ToolGroupMember.Factory`). The group's
registered `ConfigFactory` dispatches on the discriminator. A member with a
factory is built directly. The others fall through to the group's factory. This
is how **runtime-contributed members** are added. `RegisterGroup` defines the
built-in members. `AddGroupMember(group, member)` appends one later and
recomposes the flat schema, `MemberSchema`, the `ToolInfo.Group` metadata, and
the dispatcher. Code outside the group's own package can therefore extend the
group without changes to that package. The discriminator value selects the right
backend, built-in or contributed.

For **plugin-contributed members**, segmentation connects its engines from the
manifest `segmenters[]` capability to the segmentation engine sub-registry over
a dedicated `Segment` RPC ([the plugin system](plugin-system.md)). Segmentation
members are small sub-components (text → boundaries) and are not full tools. The
other groups' members are full block-processing tools.

:::note[Not built yet]
A plugin cannot add a member to a group other than segmentation. Neither the
manifest nor the plugin protocol has a form for it
([#5322](https://github.com/neokapi/neokapi/issues/5322)).
:::

A group is a single registry entry, so consumers that expect a flat list work
unchanged. One group definition supports two renderings:

- **Master-detail** (the config UI, the docs reference) reads `ToolInfo.Group`
  (members, default, discriminator) and `MemberSchema(group, member)`. It renders
  the common fields, a member selector, and only the selected member's own
  schema. Nothing is merged or hidden.
- **Flat projection** (CLI flags, MCP input, and the registry's `Schema(id)`) has
  to be flat, because cobra flags and a single input schema cannot switch on a
  selection at parse time. The group therefore projects to one schema through
  `schema.ComposeVariants`: a discriminator `select` plus each member's fields,
  grouped and gated to their member. `ComposeVariants` produces a projection of
  a group. The group itself is the model.

The discriminator has a default, so the bare tool works with no configuration.
A `qa` config selects its backend with `mode` alone. A `provider` field does not
select a backend.

### Annotation-based communication {#annotation-based-communication}

Tools communicate through overlays and annotations on Blocks. A typical pipeline:

<PipelineDiagram
  stages={[
    { label: "source", role: "io" },
    { label: "entity-extract", role: "annotate" },
    { label: "recycle", role: "translate" },
    { label: "translate", role: "translate" },
    { label: "term-check", role: "qa" },
    { label: "qa", role: "qa" },
    { label: "sink", role: "io" },
  ]}
/>

- `entity-extract` adds `OverlayEntity` with named entities and term candidates.
- `recycle` reads entity annotations for generalized matching and adds an
  alternative translation.
- `translate` reads term and entity annotations for context-aware translation.
- `term-check` verifies terminology consistency in the target.
- `qa` validates translation quality.

Each tool reads the annotations it uses and adds its own. Tools depend on a
shared data model instead of on each other, which keeps them loosely coupled.

### Built-in tool inventory {#built-in-tool-inventory}

All built-in tools register through `RegisterAll()` in `core/tools/register.go`.
The model-backed tools register from `core/ai/tools` and `core/mt/tools`. The
generated [Tool Reference](/tools) is the authoritative list, with every
parameter. The categories below give an overview.

**Translation** (produce target content): `translate` (a model provider),
`recycle` (content memory, exact and fuzzy), `diff-leverage` (reuse from a
previous document version), `pseudo-translate` (deterministic
translation-readiness testing), `translate-after`.

**Quality** (validate without rewriting content): `qa` (rule-based, or an LLM
judge with `mode: ai`), `review` (per-translation score, assessment and
suggestion), `term-check`, `dnt-check` (alias `dnt`), `placeholder-check`,
`voice-check`, `voice-vocab-check`, `xml-validation`.

The `qa` checkset also includes length constraints (ratio and absolute character
and word limits), invalid or forbidden characters and charset conformance, regex
pattern rules (required and forbidden), and cross-block translation consistency.
These rule families are part of `qa` and are not separate tools.

**Analysis** (read-only metrics and reports): `entity-extract`, `term-extract`,
`voice-infer`, `encoding-detect`.

**Text processing** (rewrite, segment, or redact): `case-transform`,
`search-replace`, `whitespace-correct`, `inline-codes-remove`, `span-classify`,
`tag-protect`, `properties-set`, `create-target`, `remove-target`,
`segmentation`, `media-refine`, `redact`, `unredact`, plus the stream-shaping
`batch`, `layer-processor`, `external-command`, and `script`.

Byte-level *output* style (BOM, newlines, charset) is writer configuration. It is
not a pipeline stage. Set `output.bom` / `output.newline` / `output.encoding`
under any format's config, and every writer applies them as a shared post-encode
step ([the format system](format-system.md)).

`external-command` and `script` are the **exec class**. They run code that the
configuration specifies, instead of transforming content with code that kapi
ships. On the command line they are ordinary tools (`kapi exec` runs both).
However, a `kapi.yaml` cannot enable one without the user knowing.
[Execution trust](execution-trust.md) covers which surfaces can run them and how
a `kapi.yaml` requests them.

### Model-backed tools {#model-backed-tools}

Model-backed tools are registered at startup like the other built-ins, so they
appear in `kapi tools` and resolve in flows. What sets them apart is provider
injection. The registry stores a default offline-provider factory. The config
factory supplies the real provider, with credentials, when the tool is
instantiated. They use the same `Tool` interface and work the same way in flows.
Translation is one `translate` tool for every backend, and `--provider` selects
the backend. Quality is one `qa` tool, and `--mode` selects the backend
([Model and translation providers](model-providers.md)).

### Flow steps format {#flow-steps-format}

Flows are authored as a YAML step list. The parser compiles the list to the
definition graph, and the host builds the ordered tool chain that runs
([the processing engine](processing-engine.md#flow-definitions)):

> A flow's source and sink are bindings resolved from context
> ([Flows and I/O binding](flows-and-io-binding.md)). They are not fields of the
> flow document. The steps contain only the composition.

```yaml
apiVersion: v1
kind: FlowDefinition
metadata:
  name: Production Pipeline
spec:
  steps:
    - tool: recycle
      config:
        fill_if_target_is_empty: true
    - tool: translate
      config:
        provider: anthropic
    - tool: qa
    - tool: term-check
    - tool: xml-validation
```

Steps run in the order listed. The definition parser also accepts a `parallel:`
block, but no host path runs it as concurrent branches. The `script` step lets
authors add custom JavaScript when no existing tool fits.

### Mutable streaming model {#mutable-streaming-model}

Tools modify Blocks in place as the Blocks pass through channels. This is a
deliberate trade-off:

- **Performance**: no copying or delta accumulation for high-volume streaming;
  zero allocation per tool for pass-through Part types.
- **Simplicity**: tools read and write fields on the same Block. No immutable
  builders, lenses, or patch application.
- **Proven pattern**: the Okapi Framework, the Java content and translation
  framework neokapi reimagines, uses the same mutable-event model across
  thousands of production workflows.

External storage layers provide document-level immutability by versioning
entire Block states. Within a single pipeline execution, mutable streaming is the
better choice.

Stages pass the same Block from one to the next. Sending a Part on a channel
therefore moves responsibility for its Block to the receiver. A handler finishes
its writes before the Part is emitted and does not touch the Block afterwards.
`ParallelBlockTool` depends on this, because each of its workers has a distinct
Block. A caller that sends one Block to several concurrent receivers, as
`tool.Tee` does, must add its own coordination.

#### Content immutability by capability {#content-immutability-by-capability}

A tool's write surface is fixed at compile time. The block handler a tool sets
on `BaseTool` determines what it can write. The handler's parameter type makes
the wrong writes impossible to express.

| Handler | View | May write |
| --- | --- | --- |
| `Annotate(BlockView)` | source + target read-only | overlays, annotations, properties |
| `Produce(VariantView)` | source read-only | derived editions (translations, and tone or channel editions by key), plus the above |
| `Transform(BlockView)` | source + target read-only | an edit plan the framework applies to source |

- **Analysis and check** tools (`qa`, `term-check`, `entity-extract`, the
  segmenter) set `Annotate`. `BlockView` has no source or target setter, so
  these tools *cannot* change content. They emit overlays, annotations, and
  properties.
- **Target-producing** tools (`translate`, `recycle`, `create-target`) set
  `Produce` and write targets. The source stays read-only.
- **Transformers** (redaction, normalization, case and encoding conversion) are
  the only tools that rewrite the edition a block was read in, and they never do
  so directly. A transformer is a read-only **edit producer**. It inspects the
  block and returns an *edit plan*. The plan can contain structured
  `model.RunEdit`s (a span → replacement map) and in-place text edits that keep
  the inline codes, structure and run flags they do not touch (a substitution, a
  case conversion). It can also contain originals to vault (for recoverable
  transformers such as redaction), or an opaque whole-block replacement for
  rewrites with no derivable mapping. A single **applier**, owned by the
  framework, vaults any secrets first. It then compiles the plan into change
  operations (`EditPlan.Ops`) and applies them through `change.ApplyBlock`.
  `change.ApplyBlock` applies the edits and **rebases** the remaining
  run-anchored overlays of the rewritten edition once (`model.RemapOverlays`), so
  segmentation, terms, and entities follow the rewrite. It then bounds-checks the
  result. All of this happens atomically. Tool code has no source setter, so a
  transformer cannot corrupt run-anchoring or leak a secret. An opaque
  whole-block replacement drops the overlays it cannot rebase. Recoverable
  transformers keep the original in a block annotation or a sidecar vault and
  restore it on the way out. The applier replaces a source through
  `Block.EditSourceRuns`, which keeps the source the reader produced. A writer
  can therefore tell a rewritten block from an untouched one
  (`Block.SourceAsRead`). It writes an untouched block as it was read, and
  encodes the new wording of a rewritten block for its format.

A dev and test **backstop** raises an error when a handler edited a surface that
its capability forbids. It is off unless a caller enables it. The tool, tools
and flow test suites enable it for every test
([how it checks](../../implementation/engine/tool-registration.md#the-immutability-backstop)).
`change.ApplyBlock` always checks that every *remaining* overlay span on an
edition it rewrites still resolves **in bounds** against the new runs, on the
source and on every target. It rejects a rebase that left an overlay pointing
outside the runs.

A handler's view applies its writes in the same way. Each target write,
provenance stamp and overlay write is an operation that `change.ApplyBlock`
applies immediately, as the tool. A handler can therefore read what it wrote: a
new target that it stamps keeps the stamp. When a tool's write changes a
target's wording, the target becomes a draft, because nobody has read what the
tool wrote. The target keeps the origin that records who produced it. A tool
records what it produced itself with its stamp. A target write in the block's
source language updates the block's existing target in that language. If the
block has no such target, the applier rejects the write, so the write never
replaces the source. If the applier rejects a write, the handler returns the
error, or it takes the rejection from the view (`tool.TakeRefusal`) and reports
the block itself. A handler for a batch of blocks does the second, so that one
block doesn't stop the others. The contract for the operations is in
[the change applier note](../../implementation/engine/change-applier.md).

After a run, the content that the tools left in each block is written to a file
through the format writer and the file home that a change set commits through
([the processing engine](processing-engine.md#the-write-stage)). Inside a
project, the kapi host records each document the run wrote as the flow's
`content.edit` ([the change contract](the-change-contract.md#flows)). The record
contains the revisions of the editions the run changed, each translation's
basis, and the stamp left by the producing tool. A file of strings has no place
to store these.

A tool that really needs the maximal surface (`script`, which runs arbitrary
JavaScript) overrides `Process` instead. It gates source changes behind its own
flag (`allow_source_mutation`). The script returns a whole block.
`change.Diff(before, after)` turns the pair into operations, each guarded by the
revision of the edition it changes. It uses `set_content` for an edition that
was added or rewritten, `replace_text` where one text edit that keeps every
inline code describes the change, and `remove_edition`. The operations apply
through `change.ApplyBlock` as the `script` tool, so a whole-block write follows
the same rules as a typed one.

The same function lets a run show what it would do. Under `--print-ops`
(`kapi exec <tool>`, `kapi run`, `kapi up`, and the flow porcelains such as
`kapi translate` and `kapi pseudo-translate`), the run commits through a home
that writes nothing. For each block, the difference between the block as the
reader produced it and as the writer received it becomes the change set that the
run prints. `kapi apply` can apply that change set
([the change contract](the-change-contract.md#flows)). `ksed --print-ops` prints
the operations its substitutions compile to in the same way.

#### Transformer placement {#transformer-placement}

Transformers and analyzers are ordinary steps in one ordered tool list. There is
no separate structural stage. The applier changes blocks inline and in order, so
each transformer finishes changing the source before later steps read it.
Analysis that depends on a transform therefore receives the applied result. Two
examples are segmentation over normalized text, and an annotator that feeds a
redactor, such as `entity-extract` → `redact`.

A **placement pass** checks that steps are in a safe order. It runs beside the
data-flow contract check and uses the capability and `SideEffects` that each tool
already declares:

| Severity | Rule | Rationale |
| --- | --- | --- |
| Error | a transformer must not follow a step that produces a committed target, unless it produces the target port itself (`unredact` rewrites both sides coherently) | rewriting source orphans the targets, which anchor to it |
| Error | a recoverable (redacting) transformer must run before any step that egresses source to a remote sink, except the step or steps producing an input its config-resolved contract *requires* | otherwise unprotected source leaks before redaction applies; a cloud NER feeding entity-driven redaction is the documented detection trade-off ([Redaction and clearance](../context/redaction.md)) |
| Warning | a transformer placed later than its earliest valid slot (after its last required input) | every overlay present at apply time must be rebased; an earlier slot avoids the work |

The remote-egress rule is based on a *remote source egress* side effect, which
is separate from a plain API call. A local detector or term lookup therefore
does not trigger it, and a cloud-provider call does. The configuration refines
the effect: a model tool pointed at a local provider has no remote egress.
Tools, including plugins, add their own placement diagnostics through the same
contract hook that resolves a tool's required inputs from its configuration. For
example, redaction requires an upstream `entity` overlay only when entity
detection is enabled. Only a *required* input exempts its producer from the
egress rule, so the pass still rejects a rules-only `redact` placed after a cloud
NER step.

The resolved contract also records whether a redacting step would withhold
nothing, because its configuration has neither rules nor entity detection. The
redaction coverage check then treats the flow as one without the step
([Redaction and clearance](../context/redaction.md#the-policy-and-its-readers)).

## Consequences {#consequences}

- Implementing a new tool requires only embedding `BaseTool` and setting one
  handler function field.
- Unhandled Part types pass through automatically. Parts cannot be dropped by
  accident.
- Every content write a tool makes, through a view, an edit plan or
  `change.Diff`, is an operation that `change.ApplyBlock` applies. One set of
  rules therefore guards every write ([the change contract](the-change-contract.md)).
- Schema-driven CLI flags, flow-editor config panels, and validation all share one
  schema representation. A change to a tool's config reaches all of them
  automatically.
- IO contracts enable flow-level locale inference. From the declared cardinality,
  the runner works out whether to iterate project targets, run once on source, or
  run for a specific locale set.
- Tools communicate through annotations on shared data instead of depending on
  each other directly, which keeps them loosely coupled.
- Typed constants for overlay types, side effects, and locale cardinality catch
  typos at compile time and enable IDE autocomplete.
- Flows with mixed cardinality resolve through a union of passes. Tool authors do
  not coordinate locale iteration.
- The capability-typed handler makes the wrong write impossible to express, which
  is stronger than a convention. With a single applier, overlay rebasing and
  secret vaulting are written once instead of once per transformer.
- Tool groups let a family of interchangeable backends share one tool, while each
  backend keeps its own config. Members come from domain registries or plugins.
  The same definition drives the master-detail config UI and the flat
  CLI/docs/MCP projection.

## Related {#related}

- [The content model](../foundations/content-model.md): Blocks, overlays, annotations, and Fragment projections
- [The processing engine](processing-engine.md): how tools compose into flows
- [The format system](format-system.md): readers and writers bracket the tool chain
- [Flows and I/O binding](flows-and-io-binding.md): a flow contains only the composition; the tool is the unit, and bindings supply the ends
- [The plugin system](plugin-system.md): plugin formats and segmentation engines
- [The change contract](the-change-contract.md): the operations every tool write becomes, the file home a flow commits through, and `--print-ops`
- [Execution trust](execution-trust.md): the exec class and how a `kapi.yaml` enables it
- [Model and translation providers](model-providers.md): provider injection into model-backed tools

## Implementation notes {#implementation-notes}

- [Tool metadata, schemas and registration (core/schema, core/registry)](../../implementation/engine/tool-registration.md): `ToolMeta`, the stand-off constants, schemas, registration and the immutability backstop
- [SessionTool Authoring Guide](../../implementation/engine/session-tool-authoring.md): writing a `SessionTool`
- [The change applier (core/change)](../../implementation/engine/change-applier.md): the operations every tool write becomes
- [Flow Steps Format](../../implementation/engine/flow-steps-format.md): transformer placement diagnostics and the steps format
- [Scaling the processing primitive](../../implementation/engine/scaling-processing.md): running a tool remotely
