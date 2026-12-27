---
id: segmentation
sidebar_position: 2
title: "Segmentation"
description: "Segments are stored as a run-anchored stand-off overlay over a block's runs. An engine selected from a registry finds the boundaries: rule-based SRX, the Unicode baseline, an LLM chunker, or a plugin ML segmenter run over the daemon transport."
keywords: [neokapi, architecture decision, segmentation, SRX, UAX-29, SaT, overlay, sentence boundary, segment engine]
---

import { StreamDiagram, PipelineDiagram } from "@neokapi/docs-shared";

# Segmentation

## Summary {#summary}

Segmentation makes prior translations reusable. It also lets translation and
checks work on a unit small enough to get right. In neokapi a segmentation is a
**run-anchored stand-off overlay**. The boundaries are stored as spans over a
block's existing runs, and the runs are never rewritten.

A **segment engine** finds the boundaries. You select it by name from a
registry that follows the same pattern as the model-provider registries
([Model and translation providers](../engine/model-providers.md)). The framework
ships a rule engine and a Unicode-baseline engine. The AI tools add a chunker. A
plugin can add an ML segmenter: the plugin declares it in its manifest, and the
host drives it over the plugin daemon transport. An engine that is not linked
into a given binary is missing from the registry. Selecting it reports an
actionable error. The build does not fail.

## Segments as an overlay {#a-segment-is-an-overlay}

A block's content is a flat `[]Run` per locale
([the content model](../foundations/content-model.md)). Every interpretation *of* that
content is a typed overlay on top of the runs. Segmentation is one such
overlay. It is an ordered list of spans that do not overlap. Each span is
anchored by an `Anchor`: a start and end run position, each with a rune offset
into the text run at that end. The range is half-open.

<StreamDiagram
  title="segmentation overlay (source runs unchanged)"
  items={[
    { kind: "Block source", detail: '"Dr. Smith arrived. He was late."', role: "block" },
    { kind: "Overlay", detail: 'type = "segmentation", layer = primary', role: "meta", note: "anchored to run ranges" },
    { kind: "Span", detail: 's1 · "Dr. Smith arrived."', depth: 1, role: "layer" },
    { kind: "Span", detail: 's2 · "He was late."', depth: 1, role: "layer" },
  ]}
  ariaLabel="A block's runs with a segmentation overlay of two spans layered over them"
  caption="Removing the overlay restores the unsegmented block exactly."
/>

Using an overlay instead of a structural split gives three properties:

- **Reversible.** Removing the overlay restores the block. A structural split
  forces the choice at parse time and makes joining the parts again awkward.
- **Multi-layer.** `Overlay.Layer` identifies a granularity, so several layers
  can exist over the same runs. The empty string is the **primary sentence**
  layer. Bilingual formats project to and from this layer. Named layers
  (`llm-chunk`, `clause`) are extra interpretations you add on demand.
- **Identity-preserving.** The block content hash is computed over the runs
  ([Identity](../foundations/identity.md)), and segmentation leaves the runs
  unchanged. A project can turn segmentation on or off between extractions.
  The memory, the check overlays and a merge's join key all stay valid
  ([Bilingual format interop](bilingual-interop.md)).

Runs that no span covers are implicit material between segments. You can mark a
span **ignorable**. This is for structural material that is not content, such as
whitespace between sentences or a plural selector. A bilingual round trip then
keeps the span's target verbatim and does not translate it. The span still
occupies its range, so the positions next to it stay aligned.

Segmentation runs *after* all source transforms have finished changing the
source. Every boundary therefore anchors to the canonical runs that translation
and the content memory also use. If a later transform rewrites the source, the
applier rebases the boundaries onto the new runs.

## The engine registry {#the-engine-registry}

An engine registers an `EngineDescriptor` under a short name. The descriptor
describes the engine completely. It contains an identity and an ordering for the
engine selector, the engine's own parameter schema (or nil when it takes no
parameters), and a builder. The builder receives the shared `BaseConfig` and
the part of the config map that belongs to that engine.

The descriptor also states what the engine does outside kapi, for the settings
it is given, and whether it needs a provider key. The tool's contract then
includes both. A project's redaction rules therefore apply to an engine that
sends text to a model ([Redaction](../context/redaction.md)), and kapi finds the
key for it as for any other AI tool. An engine that states nothing counts as
one that sends the text to a service. A plugin states it in its manifest, under
`capabilities.segmenters[].side_effects`.

If a call to the model fails, the run fails. If the chunks in the model's
response do not match the text of the block, the block stays whole.

This split keeps engine-specific code out of the umbrella `segmentation` tool.
Shared settings live in `BaseConfig`: how inline codes are masked before
boundary detection, how a break next to a code resolves, and a locale override.
Everything else belongs to the engine and passes through the engine's own
schema, for example an SRX ruleset path, an LLM provider, or a model name and
threshold. An engine can change its parameters without any change to the tool.

A plugin-provided engine registers idempotently, so a repeat scan never
replaces a built-in engine. Building an engine that was never registered is an
error, and the error lists the available names. The registration calls are in
[the segmentation note](/contribute/implementation/multilingual/segmentation#engine-registration).

## The engines {#the-engines}

| Engine | Boundaries from | Requires | Layer |
| --- | --- | --- | --- |
| `srx` (default) | SRX 2.0 rules, over a Unicode base where ICU is linked | nothing (pure Go) | sentence |
| `uax29` | Unicode UAX-29 sentence rules | cgo + ICU natively; an ICU4X bridge in the browser | sentence |
| `intl` | the browser's `Intl.Segmenter` | a browser host (WASM builds only) | sentence |
| `llm` | a model prompted to chunk semantically | a configured model provider | `llm-chunk` |
| plugin-declared | whatever the plugin implements | the plugin installed | sentence |

### SRX, the default {#srx-the-default}

SRX (Segmentation Rules eXchange) is the standard rule format. It is an ordered
list of break and no-break rules, scoped by language. neokapi ships a pure-Go
SRX 2.0 engine. The default engine therefore runs everywhere with no native
dependency, including in the browser.

In practice SRX is a **hybrid**. Almost all rules in the default ruleset are
no-break rules, with only a few break rules. The ruleset is written as
*exceptions* applied on top of a Unicode base. It is not a complete boundary
algorithm by itself. The framework supports this through a `BaseBreaker`
interface. The ICU-backed engine registers a base breaker at init. At runtime the
SRX engine looks one up in the registry.

- **With a base breaker** (every shipped native binary, and a browser page that
  has loaded the ICU4X bridge), `srx` loads the full ruleset and runs the base +
  exception hybrid. A break rule adds a boundary and a no-break rule removes
  one. At each position, the first rule that matches wins.
- **Without one** (a pure-Go build with no ICU, or a browser page without the
  bridge), the same engine falls back to a smaller self-contained ruleset with
  explicit break rules. It is lighter than the full set and still handles
  common abbreviations, decimals and initials.

You do not choose between these modes: `srx` uses the path that the build
supports. The base breaker is found at runtime through the registry instead of
through an import. This keeps the pure-Go SRX package free of any cgo or ICU
dependency.

An explicit ruleset path overrides the adaptive default in either mode. One file
covers both sides, because SRX rules are keyed by language. The same ruleset
supplies the source rules and, when target segmentation is on, the target rules.

### The Unicode baseline {#the-unicode-baseline}

`uax29` applies the plain Unicode default sentence boundaries, with no exception
rules. Natively it uses ICU over cgo. In the browser, a bridge to ICU4X registers
the same name. ICU4X runs there as a companion WebAssembly module, so
`engine: uax29` selects the same algorithm in both places. `intl` is a
browser-only alternative. It calls the platform's own `Intl.Segmenter` and
downloads nothing.

### The chunker {#the-chunker}

`llm` calls a configured model to chunk text semantically. It writes the
`llm-chunk` layer instead of the sentence layer. This coarser layer for
long-form prose is stored beside the sentence segmentation and leaves it in place.

## Selecting an engine {#selecting-an-engine}

<PipelineDiagram
  stages={[
    { label: "segmentation tool", sub: "engine: <name>", role: "tool", note: "shared config: mask, trim, scope" },
    { label: "segment registry", sub: "Lookup / Build", role: "annotate", note: "descriptor + parameter schema" },
    {
      label: "engine",
      parallelLabel: "one of the registered engines",
      lanes: [
        { label: "srx", sub: "in-process" },
        { label: "uax29 / intl", sub: "in-process" },
        { label: "llm", sub: "provider call" },
        { label: "plugin", sub: "daemon RPC" },
      ],
      role: "annotate",
    },
    { label: "overlay", sub: "run-anchored spans", role: "io" },
  ]}
  channelLabel=""
  caption="Every engine writes the same overlay. Only the way each finds boundaries differs."
/>

The `segmentation` tool (alias `segment`) has the shared configuration. It sets
which engine to run and which overlay layer to write. It sets whether to segment
the source side, the target side, or both, and whether to overwrite an existing
overlay. It also sets how boundaries treat isolated inline codes and surrounding
whitespace. By default, segments are trimmed of leading and trailing whitespace.
A segment is then the clean sentence, and the whitespace between sentences
stays uncovered. This keeps memory keys stable whichever engine ran.

You can select the engine at three levels, each narrower than the last:

- **A flow step** sets the engine in its config. This is the normal case:
  segmentation is an ordinary annotation stage placed before recycling and
  translation.
- **A project** sets per-tool defaults under `defaults.tools`. A `kapi.yaml` can then
  fix the engine and its parameters once for every flow in the project.
- **A single invocation** overrides both: `kapi exec segmentation <file>
  --engine srx --rules-path .kapi/rules.srx`.

`defaults.segmentation` in `kapi.yaml` is a different setting. It is the
**extract-side toggle** and does not select an engine. `source` turns the opt-in
segmentation overlay on for `kapi extract`, and `srx` can point at a ruleset
file ([Bilingual format interop](bilingual-interop.md)).

For a quick change without a file, the tool also accepts an inline list of break
and no-break regex pairs. An inline list overrides the engine selection. For
more than a rule or two, use a real SRX file, which is portable.

## Plugin-declared engines {#a-plugin-declared-engine}

A plugin declares its segmenters in `capabilities.segmenters` in its manifest.
Each entry has a name, a display name and description for the engine selector,
an ordering, and a path to a JSON parameter schema relative to the plugin
directory. The host goes through every daemon-transport plugin it discovered.
It registers each declared engine in the segment registry, with the schema
loaded from that file, and routes it to a generic bridge segmenter.

**The host contains no per-plugin code.** The bridge flattens the runs under
the shared mask options. It sends the masked text and the config parameters to
the plugin's `Segment` RPC. It then maps the returned interior boundaries back
to run-anchored spans, using the same flattening it used on the way out. An
in-process engine does exactly the same. The engine name, the plugin route and
the parameters are all data captured at registration. To add a segmenter plugin
you need a manifest entry and, optionally, a schema file.

Boundaries cross the wire as **interior rune offsets** into the exact text that
was sent. An offset `i` means a new sentence begins at `text[i]`. The ends are
never sent. The offsets count runes instead of bytes, for two reasons: the
overlay projection works in runes, and a non-Go implementation is less likely to
get runes wrong.

### The SaT segmenter {#the-sat-segmenter}

`kapi-sat` is the reference implementation. It runs the
[SaT / wtpsplit](https://github.com/segment-any-text/wtpsplit) *Segment any
Text* models. These are XLM-RoBERTa-based ONNX models that segment any language
the tokenizer covers, without per-language rules. Use it for text that rule
engines handle poorly: languages without reliable sentence punctuation,
transcribed or user-generated text, and mixed-script content.

Three requirements keep it out of the portable binary. The same requirements
keep the Okapi bridge out of it
([the plugin system](../engine/plugin-system.md)):

- **A native ML stack.** Inference needs the ONNX Runtime shared library and a
  tokenizer linked through cgo. Linking either into `kapi` would force every
  install to include the ONNX ABI. It would also break pure-Go cross-compilation
  and make the binary larger for a feature most invocations never use.
- **Large model assets.** The models are hundreds of megabytes in size. They
  are a runtime concern of the segmenter, and the CLI does not manage them.
- **A warm process.** Loading an ONNX session per block is far too slow. The
  model must load once and stay in memory for the whole run. The daemon transport
  already provides this: a pooled, long-lived subprocess with an idle timeout.
  For that reason the segmenter uses it instead of a custom protocol.

Models are not bundled. The manifest pins each model's files, which are
downloaded and verified on first use. `kapi plugin doctor` runs the plugin's
self-check, so you can diagnose a missing ONNX backend. The segmentation note
covers how the plugin is built, where its models and runtime library are stored,
and what the self-check reports:
[the segmentation note](/contribute/implementation/multilingual/segmentation#sat-plugin-build).

## Consequences {#consequences}

- The portable `kapi` binary stays pure-Go, small and cross-compilable. Every
  heavy engine is a plugin that is built and installed separately. Selecting one
  that is not installed is an actionable error. The build does not fail.
- You choose segmentation quality in configuration where you use it. The build
  does not fix it. The same `engine:` selector covers a rule engine, the Unicode
  baseline, a model chunker and an ML segmenter.
- The first segment call through a plugin pays for a one-time model download.
  Integrators can warm the model with an explicit segment run, or show the
  plugin's progress output.

## Related {#related}

- [The content model](../foundations/content-model.md): overlays, spans, and run ranges
- [Identity](../foundations/identity.md): why a segmentation toggle does not move a block's hash
- [The tool system](../engine/tool-system.md): the `segmentation` tool and its composed schema
- [The plugin system](../engine/plugin-system.md): manifest capabilities, the daemon transport, signed distribution
- [Model and translation providers](../engine/model-providers.md): the registry pattern the engine registry mirrors
- [Bilingual format interop](bilingual-interop.md): how spans project into a bilingual file and back
- [Content memory](../context/content-memory.md): per-segment lookup, the reason segmentation exists
- [Segmentation](/framework/segmentation): the configuration guide, with flags and worked examples

## Implementation notes {#implementation-notes}

- [Segmentation: registry and the SaT plugin](../../implementation/multilingual/segmentation.md): engine registration and the kapi-sat build
