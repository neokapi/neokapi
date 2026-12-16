---
sidebar_position: 3
id: module-layout
title: "Note: The framework package layout and locale functions"
description: The primary package groups of the framework module and the functions core/locale provides for validating and normalizing locale tags.
keywords: [package layout, core, memory, terms, providers, core/locale, Canonical, implementation note]
architecture: ../../architecture/foundations/framework-and-modules.md
---

# The framework package layout and locale functions

Implements [the framework and its modules](../../architecture/foundations/framework-and-modules.md).

## The package layout {#the-package-layout}

Within the framework module, packages group by responsibility. These are the
primary groups rather than an exhaustive listing; the source tree is the
authoritative set:

```
core/
    model/            Content model types (Part, Block, Layer, Run, Target, Overlay)
    format/           DataFormatReader/Writer interfaces, detection, skeleton
    tool/             Tool interface, BaseTool dispatch
    flow/             Executor, Builder, flow definitions
    registry/         Format and tool registries
    engine/           Generic registry of named factories
    formats/          Built-in format implementations
    tools/            Built-in tools
    ai/               Model-backed pipeline tools, prompts, NER
    mt/               Translation-provider pipeline tools
    plugin/           Plugin manifest types, protocol, protoconvert, conformance suite
    proto/            Canonical content-model, engine, and sync protobuf schemas
    blockstore/       Block-addressed, append-only overlay store
    projectdb/        The project's local store handle
    project/          Recipe file format and layout resolution
    state/            Workflow-state model
    convergence/      Convergence model over project state
    gate/             Ship gates
    check/            Deterministic and model-backed content verification
    contextgraph/     Identity vocabulary of the context graph
    occurrence/       Where a term is actually used
    reconcile/        Matching a fresh read against the previous one
    ref/              The composite freshness ref
    venue/            Sync-wire conversion and the ref components a venue folds
    segment/          Segmentation engines and masking
    profile/          Voice-profile model
    redaction/        Span redaction and restoration
    structure/        Document-structure inference
    structrec/        The universal structural record
    projection/       Format-neutral render AST
    editor/           Block index, content tree, preview generation
    kbf/              Kapi Bundle Format block serialization
    locale/           BCP-47 locale handling
    id/               Short base62 ID generation
    its/              W3C ITS metadata
    vision/ asr/ av/  Framework seams for recognition and media
    storage/          Shared SQLite infrastructure
    safeio/           Resource-bounding parse primitives
memory/               Content memory (interface, in-memory, SQLite, matching)
terms/                Terms (interface, in-memory, SQLite, import/export)
kpz/                  The .kpz project package: recipe sanitisation, packing
providers/
    ai/               package aiprovider: model providers
    mt/               package mtprovider: translation providers
```

## Locale functions {#locale-functions}

`model.LocaleID` is a `string` typedef holding BCP-47 tags in canonical form
(`en`, `fr`, `pt-BR`). `core/locale` provides validation, normalization, and
display-name resolution:

```go
func Canonical(s string) (model.LocaleID, error)
func CanonicalAll(in []model.LocaleID) ([]model.LocaleID, error)
func Parse(s string) (model.LocaleID, error)
func MustParse(s string) model.LocaleID
func DisplayName(id model.LocaleID) string
func WellKnownLocales() []LocaleInfo
```
