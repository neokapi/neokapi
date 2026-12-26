---
sidebar_position: 3
id: module-layout
title: "The framework package layout and locale functions"
description: The primary package groups of the framework module and the functions core/locale provides for validating and normalizing locale tags.
keywords: [package layout, core, memory, terms, providers, core/locale, Canonical, implementation note]
architecture: ../../architecture/foundations/framework-and-modules.md
---

# The framework package layout and locale functions

Implements [the framework and its modules](../../architecture/foundations/framework-and-modules.md).

## The package layout {#the-package-layout}

Within the framework module, packages are grouped by responsibility. The list
below shows the primary groups. For the complete set, see the source tree:

```
core/
    model/            Content model types (Part, Block, Layer, Run, Edition, Overlay)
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
    projectdb/        Checkout store for extracted content and derived indexes
    project/          Project manifest file format and layout resolution
    state/            Workflow-state model
    convergence/      Update-loop model over project state
    gate/             Ship gates
    check/            Deterministic and model-backed content verification
    contextgraph/     Identity vocabulary of the context graph
    contextop/        Scope and payload types for context operations
    workspace/        Operation log, local backend and remote sync
    projector/        Context projections from the log
    occurrence/       Where a term is actually used
    reconcile/        Matching a fresh read against the previous one
    ref/              The composite freshness ref
    venue/            Sync-wire conversion and the ref components a server folds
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
terms/                Terms store (interface, in-memory, SQLite, import/export)
voice/                Voice profile storage
kpz/                  The .kpz project package: project manifest sanitisation, packing
providers/
    ai/               package aiprovider: model providers
    mt/               package mtprovider: translation providers
```

## Isolated builds {#isolated-builds}

`AUDIT_MODULES` in the root Makefile lists the framework and application
modules. It includes the server and its CLI plugin. The plugin builds in
its own module and links the framework, host and CLI. It communicates with
the server through [the server client](../server/server-wire.md).

- `make check-module-boundaries` runs `scripts/check-go-module-boundaries.sh`.
  It uses `go list -mod=readonly -deps` in each module. It also checks that
  `host/venue/client` and the server's desktop shell exclude
  `github.com/mattn/go-sqlite3` with default tags and with `production`.
  `scripts/check-workspace-versions.sh` reports indirect version differences
  and fails on direct differences.
- `make audit-modules` adds a read-only build and `go mod tidy -diff` for
  each audited module.
- `make ci-tidy` checks manifests and checksums for those modules and the
  separate Go modules under `plugins/`.

To see which client packages the CLI entry point imports, run this from
the repository root after `make i18n-catalogs`.

```bash
GOWORK=off go -C kapi list -mod=readonly -deps ./cmd/kapi
```

The output includes `host/venue/contextbackend` and `host/venue/client`.
[Server protocol](../../architecture/server/server-protocol.md#two-contracts)
describes which operations run in that process.

## Locale functions {#locale-functions}

`model.LocaleID` is a Go string type holding BCP-47 tags in canonical form
(`en`, `fr`, `pt-BR`). `core/locale` provides validation, normalization, and
display-name resolution:

```go
func Canonical(s string) (model.LocaleID, error)
func CanonicalAll(in []model.LocaleID) ([]model.LocaleID, error)
func Parse(s string) (model.LocaleID, error)
func MustParse(s string) model.LocaleID
func Normalize(id model.LocaleID) model.LocaleID
func DisplayName(id model.LocaleID) string
func WellKnownLocales() []LocaleInfo
```
