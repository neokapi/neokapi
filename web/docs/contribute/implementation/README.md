---
sidebar_position: 0
title: Implementation Notes Overview
slug: /contribute/implementation
description: Index of Implementation Notes for the neokapi framework, grouped by area, with the architecture decision each note implements.
keywords: [implementation notes, neokapi, reference, SQL schema, wire protocol, algorithms, Go interfaces]
---

# Implementation Notes: neokapi Framework

An implementation note describes how one implementation meets a contract. It
covers schemas, routes and payloads, file layouts, algorithms, limits and
tuning, and the trade-offs made in code. It changes with the code.

An [architecture decision](/contribute/architecture) describes the
purpose of a part, its boundaries, the contracts between parts and the reasons
for them. It stays true across a rewrite. If a second implementation could do
something differently and still be correct, the detail belongs in a note.

Every note links the decision it implements in its front matter
(`architecture:`) and in its first line. Every decision lists its notes in a
closing **Implementation notes** section.

The notes are grouped by the same areas as the decisions, one directory each.

## Foundations {#foundations}

| Note | Implements |
| --- | --- |
| [Content-Model Parity Across Wire Projections](foundations/content-parity.md) | [The content-model wire schema](../architecture/foundations/wire-schema.md), [The content model](../architecture/foundations/content-model.md) |
| [The content model in core/model](foundations/content-model-in-go.md) | [The content model](../architecture/foundations/content-model.md) |
| [The framework package layout and locale functions](foundations/module-layout.md) | [The framework and its modules](../architecture/foundations/framework-and-modules.md) |
| [Identity in code (core/id, core/reconcile, core/blockstore)](foundations/identity-in-code.md) | [Identity](../architecture/foundations/identity.md) |

## Engine {#engine}

| Note | Implements |
| --- | --- |
| [Implementing Formats](engine/implementing-formats.md) | [The format system](../architecture/engine/format-system.md) |
| [Skeleton store and streaming](engine/skeleton-store.md) | [The format system](../architecture/engine/format-system.md) |
| [Docx paragraph replay](engine/docx-paragraph-replay.md) | [The format system](../architecture/engine/format-system.md) |
| [Content-Fidelity Surfacing](engine/content-fidelity.md) | [The format system](../architecture/engine/format-system.md) |
| [Flow Steps Format](engine/flow-steps-format.md) | [The processing engine](../architecture/engine/processing-engine.md), [The tool system](../architecture/engine/tool-system.md) |
| [SessionTool Authoring Guide](engine/session-tool-authoring.md) | [The tool system](../architecture/engine/tool-system.md) |
| [The change applier (core/change)](engine/change-applier.md) | [The change contract](../architecture/engine/the-change-contract.md), [The tool system](../architecture/engine/tool-system.md) |
| [Plugin model (the in-process registry contract)](engine/plugin-model.md) | [The plugin system](../architecture/engine/plugin-system.md) |
| [Plugin protocol v1](engine/plugin-protocol-v1.md) | [The plugin system](../architecture/engine/plugin-system.md) |
| [Scaling the processing primitive](engine/scaling-processing.md) | [The processing engine](../architecture/engine/processing-engine.md), [The tool system](../architecture/engine/tool-system.md) |
| [The file home (core/change/filehome)](engine/file-home.md) | [The change contract](../architecture/engine/the-change-contract.md), [The processing engine](../architecture/engine/processing-engine.md) |
| [The executor and its parallel stages (core/flow, core/tool)](engine/executor.md) | [The processing engine](../architecture/engine/processing-engine.md) |
| [Tool metadata, schemas and registration (core/schema, core/registry)](engine/tool-registration.md) | [The tool system](../architecture/engine/tool-system.md) |
| [Archive fan-out and repack (core/container)](engine/archive-bindings.md) | [Flows and I/O binding](../architecture/engine/flows-and-io-binding.md) |
| [The format registry, output chain and KBF editions](engine/format-registry.md) | [The format system](../architecture/engine/format-system.md) |
| [Edit capabilities of the built-in writers](engine/writer-edit-capabilities.md) | [The format system](../architecture/engine/format-system.md), [The change contract](../architecture/engine/the-change-contract.md) |
| [The comment layer (core/comment)](engine/comment-layer.md) | [The format system](../architecture/engine/format-system.md), [Execution trust](../architecture/engine/execution-trust.md) |
| [Model provider internals (providers/ai, providers/mt)](engine/model-provider-internals.md) | [Model and translation providers](../architecture/engine/model-providers.md) |
| [The plugin host and plugin distribution (host/pluginhost)](engine/plugin-host.md) | [The plugin system](../architecture/engine/plugin-system.md) |
| [How the execution-trust digest finds and hashes files](engine/exec-trust-record.md) | [Execution trust](../architecture/engine/execution-trust.md) |
| [The PDF reader (kapi-pdfium and the browser bridge)](engine/pdf-reader.md) | [Document structure tiers](../architecture/engine/document-structure-tiers.md) |
| [Running a check function](engine/check-functions.md) | [Check functions](../architecture/engine/check-functions.md) |
| [Running the grammar rule](engine/grammar-rule.md) | [The grammar rule](../architecture/engine/grammar-rule.md) |
| [Comparing the values of a block](engine/changed-values.md) | [The change contract](../architecture/engine/the-change-contract.md) |

## Context {#context}

| Note | Implements |
| --- | --- |
| [The kapi.yaml Project Manifest](context/kapi-project-file.md) | [The project model](../architecture/context/project-model.md), [Coordinates and governance](../architecture/context/coordinates-and-governance.md) |
| [Terminology Data Model](context/terminology-data-model.md) | [Terms](../architecture/context/terms.md) |
| [Content Memory Matching Algorithm](context/memory-matching-algorithm.md) | [Content memory](../architecture/context/content-memory.md) |
| [Workspace storage](context/workspace-storage.md) | [The context store and graph](../architecture/context/context-store-and-graph.md) |
| [Context atlas](context/context-atlas.md) | [Context retrieval](../architecture/context/retrieval.md), [Context operations](../architecture/context/context-operations.md), [Places](../architecture/context/places.md) |
| [Checkout state](context/checkout-state.md) | [The project model](../architecture/context/project-model.md), [Freshness and the composite ref](../architecture/context/freshness.md) |
| [Context graph](context/context-graph.md) | [The context store and graph](../architecture/context/context-store-and-graph.md), [Context retrieval](../architecture/context/retrieval.md) |
| [Decision ledger](context/decision-ledger.md) | [Block state and the decision record](../architecture/context/block-state-and-decisions.md) |
| [Places and the gazetteer](context/places-gazetteer.md) | [Places](../architecture/context/places.md) |
| [Context retrieval](context/context-retrieval.md) | [Context retrieval](../architecture/context/retrieval.md) |
| [Voice profiles](context/voice-profiles.md) | [Voice profiles](../architecture/context/voice-profiles.md) |
| [Redaction](context/redaction.md) | [Redaction and clearance](../architecture/context/redaction.md) |
| [Context operations](context/context-operations.md) | [Context operations](../architecture/context/context-operations.md) |
| [Surface profiles](context/surface-profiles.md) | [Surface profiles](../architecture/context/surface-profiles.md) |
| [Block placement](context/block-placement.md) | [Coordinates and governance](../architecture/context/coordinates-and-governance.md) |
| [Context files](context/context-files.md) | [Coordinates and governance](../architecture/context/coordinates-and-governance.md) |

## Surfaces {#surfaces}

| Note | Implements |
| --- | --- |
| [CLI conventions](surfaces/cli-conventions.md) | [The kapi CLI](../architecture/surfaces/kapi-cli.md) |
| [MCP Tools Reference](surfaces/mcp-tools-reference.md) | [Agent surfaces: MCP and skills](../architecture/surfaces/agent-surfaces.md) |
| [WASM Engine ABI](surfaces/wasm-engine-abi.md) | [The kapi CLI](../architecture/surfaces/kapi-cli.md), [The change contract](../architecture/engine/the-change-contract.md) |
| [Agent skill: layout and distribution](surfaces/agent-skill.md) | [Agent surfaces: MCP and skills](../architecture/surfaces/agent-surfaces.md) |
| [Review model: shared rendering](surfaces/review-model.md) | [The review model](../architecture/surfaces/context-centric-review.md) |
| [i18n runtime: review middleware](surfaces/i18n-runtime.md) | [The i18n runtime for React](../architecture/surfaces/i18n-runtime.md) |
| [In-app help: topics and guards](surfaces/in-app-help.md) | [In-app help](../architecture/surfaces/in-app-help.md) |
| [Kapi Desktop: implementation](surfaces/kapi-desktop.md) | [Kapi Desktop](../architecture/surfaces/kapi-desktop.md) |
| [Toolbox utilities: dispatch and batch output](surfaces/toolbox.md) | [Toolbox utilities](../architecture/surfaces/toolbox.md) |
| [Visual editor: render path and overlay marks](surfaces/visual-editor.md) | [The visual editor data model](../architecture/surfaces/visual-editor.md) |
| [Project screen bindings](surfaces/project-screen-bindings.md) | [Shared project screens](../architecture/surfaces/shared-project-screens.md) |
| [Passages: the package and the link](surfaces/passages.md) | [Passages: a place in its document](../architecture/surfaces/passages.md) |
| [Browser labs and the learning player](surfaces/browser-labs.md) | [The kapi CLI](../architecture/surfaces/kapi-cli.md), [Testing and documentation](../architecture/assurance/testing-and-documentation.md) |

## Multilingual {#multilingual}

| Note | Implements |
| --- | --- |
| [Multimodal content: implementation map](multilingual/multimodal-content.md) | [Multimodal content](../architecture/multilingual/multimodal-content.md) |
| [OMML Math Conversion](multilingual/omml-math.md) | [Math and equations](../architecture/multilingual/math-and-equations.md) |
| [Bilingual interop: the extraction manifest](multilingual/bilingual-interop.md) | [Bilingual format interop](../architecture/multilingual/bilingual-interop.md) |
| [Metadata catalogs: compiler and scope](multilingual/metadata-catalogs.md) | [Metadata in other languages](../architecture/multilingual/metadata-i18n.md) |
| [Prompts and batching: checks, feedback and the eval record](multilingual/prompts-and-batching.md) | [Prompts and batching](../architecture/multilingual/prompts-and-batching.md) |
| [Segmentation: registry and the SaT plugin](multilingual/segmentation.md) | [Segmentation](../architecture/multilingual/segmentation.md) |
| [Package encoding and verification](multilingual/content-packages.md) | [Content packages](../architecture/multilingual/content-packages.md) |

## Assurance {#assurance}

| Note | Implements |
| --- | --- |
| [Parity suite: hygiene, report rows and new cases](assurance/parity-suite.md) | [Parity with the Okapi Framework](../architecture/assurance/parity.md) |
| [Testing and documentation: suites, evals and the docs pipeline](assurance/testing-and-docs-pipeline.md) | [Testing and documentation](../architecture/assurance/testing-and-documentation.md) |
| [Paired agent evaluation](assurance/paired-agent-evaluation.md) | [Testing and documentation](../architecture/assurance/testing-and-documentation.md), [Agent surfaces: MCP and skills](../architecture/surfaces/agent-surfaces.md) |
| [Agent evaluation](assurance/agent-evaluation.md) | [Testing and documentation](../architecture/assurance/testing-and-documentation.md) |

## Server {#server}

| Note | Implements |
| --- | --- |
| [The server protocol wire](server/server-wire.md) | [Server protocol](../architecture/server/server-protocol.md), [Push, pull and the sync tree](../architecture/server/push-and-pull.md), [Streams and previews](../architecture/server/streams-and-previews.md), [The update loop on the server](../architecture/server/server-convergence.md) |
| [The delivery bundle format](server/delivery-bundle.md) | [Content delivery](../architecture/server/content-delivery.md) |

## Repository infrastructure {#repo}

These notes describe how this repository is built and presented. Each links
the decision it serves. They are grouped separately because their subject is this
repository itself.

| Note | Implements |
| --- | --- |
| [CDN asset offloading (S3 + CloudFront)](repo/cdn-assets.md) | [Testing and documentation](../architecture/assurance/testing-and-documentation.md) |
| [Markdown in the UI](repo/markdown-in-ui.md) | [Kapi Desktop](../architecture/surfaces/kapi-desktop.md) |
| [Brand tokens and the documentation palette](repo/docs-palette.md) | [Kapi Desktop](../architecture/surfaces/kapi-desktop.md), [Testing and documentation](../architecture/assurance/testing-and-documentation.md) |
