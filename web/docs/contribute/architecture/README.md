---
sidebar_position: 0
title: Architecture Decisions Overview
slug: index
description: "Index of Architecture Decisions for the neokapi framework, by area: foundations, the engine, context, surfaces, multilingual content, assurance and the server protocol."
keywords: [architecture decisions, neokapi, framework design, content model, context, plugin system, framework architecture]
---

# Architecture Decisions: neokapi

These are the Architecture Decisions for the **neokapi framework**, the open
content engine. All code described here is Apache-2.0. The decisions cover the
framework modules: the repository root, the cobra-free host runtime, the shared
CLI base, the `kapi` binary, Kapi Desktop, and the in-repo plugins.

Each decision describes the **current** state of its subsystem. When a
subsystem changes, its decision is updated in place. Version control keeps the
history.

The `check-architecture-docs` guard flags changes to contract files for
review. The map in
`docs/internals/architecture-map.yaml` lists the contract code each decision
describes: interfaces, wire and stored shapes, protocols and the command
surface. A pull request that changes that code must also update the decision,
or explain in its description why the decision is still accurate. Reviewers
compare the claims and diagrams with the implementation.

## Decisions and implementation notes {#decisions-and-notes}

An architecture decision describes the purpose of a part and its boundaries.
It also describes the contracts between parts and the reasons for them. A
contract covers the guarantees on each side, the states, the invariants and
the failure behaviour. A decision refers to contract types and commands and
leaves out internals, so it stays accurate after a rewrite.

An [implementation note](/contribute/implementation/index) describes how one
implementation meets a contract. It covers schemas, routes and payloads, file
layouts, algorithms, limits and tuning, and the trade-offs made in code. A note
changes with the code.

A detail that a second implementation could handle differently and still be
correct belongs in a note. Every decision ends with an **Implementation notes**
section that lists its notes. Every note links its decision in the front matter
(`architecture:`) and in its first line.

## Maintain the architecture map {#maintain-the-map}

Link each new decision from this overview. Link each new note from the
[implementation overview](/contribute/implementation/index). A decision
with no implementation notes must say `None.` in its closing section.

Run `make check-architecture-docs` after adding a page or moving a contract.
It checks both indexes, the links between decisions and notes, and the
paths in `docs/internals/architecture-map.yaml`.

- Under `entries`, set `ad` to the file relative to
  `web/docs/contribute/architecture/`. Its `paths` are repository-relative
  patterns for the contract. Give each contract file one owner. Use `*`
  and `?` within a path segment and `**` to match zero or more segments.
  Each pattern must match a tracked file.
- Put implementation paths under the entry's optional `notes`. Each
  `note` is relative to `web/docs/contribute/implementation/`. These
  paths prompt a reminder to review the note. A reminder alone does
  not fail the check.
- Use `unmapped` with an `ad` and a `reason` for a decision without a
  corresponding code contract. For example, a decision can describe
  a testing process.
- `note_links` specifies the front matter field and the heading for the
  reverse links. A note can implement several decisions. List their paths
  relative to the note and link back from each decision. A note that
  implements none can declare `architecture: none` and give an
  `architecture_reason`. The map also accepts `unlinked` note patterns
  with a reason.

## Organization {#how-the-decisions-are-organized}

Decisions are grouped by area, with one directory for each area. A citation
gives the area and the title:

| Area | Concern |
| --- | --- |
| [Foundations](#foundations) | the framework itself, the unit of content, and how content is identified and serialized |
| [Engine](#engine) | how content is read, processed, written, and extended |
| [Context](#context) | the context graph: a project's rules and decisions, where they are stored, and the points where they apply |
| [Surfaces](#surfaces) | the CLI, the desktop app, agent surfaces, and the runtime libraries |
| [Multilingual](#multilingual) | the requirements for content in more than one language |
| [Assurance](#assurance) | how the framework is tested and verified |
| [Server](#server) | the server contract that kapi uses to push, pull, run the update loop and deliver |

Within an area, decisions are sorted by `sidebar_position`. The sidebar is
generated from the directories. To add a decision, add a file. To retire one,
redirect its slug in `web/docusaurus.config.ts`.

## Foundations {#foundations}

| Decision | Scope |
| --- | --- |
| [The framework and its modules](foundations/framework-and-modules.md) | the Go modules, `go.work`, the enforced dependency direction |
| [The content model](foundations/content-model.md) | Part and Resource, Block, Run, Overlay and span facts, the semantic vocabulary, Layers |
| [Identity](foundations/identity.md) | short ids, the durable content key, occurrences |
| [The content-model wire schema](foundations/wire-schema.md) | the canonical proto, `protoconvert`, frozen field numbers, the drift guard |

## Engine {#engine}

| Decision | Scope |
| --- | --- |
| [The processing engine](engine/processing-engine.md) | channel-based streaming, the Executor, parallel block tools, collectors |
| [The format system](engine/format-system.md) | readers and writers, detection, registries, skeletons, non-translatable context |
| [The tool system](engine/tool-system.md) | the Tool interface, locale cardinality, annotations, side effects, schemas |
| [Flows and I/O binding](engine/flows-and-io-binding.md) | source and sink bindings, process-only runs, ingest versus run transforms |
| [The plugin system](engine/plugin-system.md) | manifest-driven out-of-process plugins, the transport modes, presets |
| [Execution trust](engine/execution-trust.md) | the exec class, per-project consent keyed to the approved argv |
| [Model and translation providers](engine/model-providers.md) | the model provider interface, machine-translation backends, credentials |
| [Document structure tiers](engine/document-structure-tiers.md) | tagged structure versus geometric reconstruction, the native and browser readers |
| [The change contract](engine/the-change-contract.md) | the change set, revisions and preconditions, the change service, homes and the file home, the commit hooks |
| [Check functions](engine/check-functions.md) | WebAssembly modules, block batches, finding validation and partial results |

## Context {#context}

| Decision | Scope |
| --- | --- |
| [The project model](context/project-model.md) | the `kapi.yaml` recipe and its single save, project identity, checkout state under the data root, the store interface, `ProjectContext` |
| [Coordinates and governance](context/coordinates-and-governance.md) | the product × channel space and the declared axes, resolution layers down to the block, governance (voice, terms, surface, constraints), span facts versus points, validity windows |
| [The context store and graph](context/context-store-and-graph.md) | the checkout's projection at the checkout's `work/store.db`, the workspace that stores each project's context store, the property graph and its query shapes |
| [Block state and the decision record](context/block-state-and-decisions.md) | the decision ledger, document identity, the shards a checkout writes, basis and target-hash staleness |
| [Freshness and the composite ref](context/freshness.md) | one ref per stream, compare-and-swap per component, the staleness gate |
| [Context retrieval](context/retrieval.md) | by location and by content, on the CLI and over MCP |
| [Voice profiles](context/voice-profiles.md) | the profile model, starter packs, the word-rule and voice checks, scoring |
| [Terms](context/terms.md) | the concept model, the terms store, tiered lookup, validity |
| [Content memory](context/content-memory.md) | tiered matching, entity generalization, version chains and governed reuse, the two-stage rebuild |
| [Redaction and clearance](context/redaction.md) | the placeholder model, the local vault, the three policy readers |
| [Context operations](context/context-operations.md) | the append-only operation log, candidates that checks report, the policy for who decides |
| [Places](context/places.md) | the gazetteer a geo axis reads, declared places, containment and overlap, the map's outlines |
| [Surface profiles](context/surface-profiles.md) | rendering environments and their guidance per slot kind, the strength of guidance against hard slot limits, the allowance |

## Surfaces {#surfaces}

| Decision | Scope |
| --- | --- |
| [The kapi CLI](surfaces/kapi-cli.md) | the command tree, output formats, the credential store, exit codes |
| [Kapi Desktop](surfaces/kapi-desktop.md) | the desktop app, the project home and point map, the Context hub, governance editing, runs on this machine or on a server |
| [Agent surfaces: MCP and skills](surfaces/agent-surfaces.md) | the embedded skill and its four habits, the curated MCP surface, the context write tools, the edit tools over the change contract and the review tools |
| [Toolbox utilities](surfaces/toolbox.md) | the multi-call binary, block-text projection, exit codes |
| [The i18n runtime for React](surfaces/i18n-runtime.md) | the runtime, build-time extraction, re-attach, in-context review |
| [The visual editor data model](surfaces/visual-editor.md) | the render projection, the shared preview kit, the edit round-trip |
| [The review model](surfaces/context-centric-review.md) | suggestions, decisions and shared review rendering |
| [In-app help](surfaces/in-app-help.md) | help topics, embedded sections and tours |
| [Shared project screens](surfaces/shared-project-screens.md) | shared answers, optional actions and navigation for desktop and web clients |
| [Passages: a place in its document](surfaces/passages.md) | the address of a place, the read of its surroundings and marks, the link that opens it |

## Multilingual {#multilingual}

| Decision | Scope |
| --- | --- |
| [Bilingual format interop](multilingual/bilingual-interop.md) | the extract and merge round trip, target alignment, exchange carriers |
| [Segmentation](multilingual/segmentation.md) | the stand-off overlay, the engine registry, per-project selection |
| [Multimodal content](multilingual/multimodal-content.md) | image, audio and video extraction, confidence-gated escalation, provenance |
| [Math and equations](multilingual/math-and-equations.md) | the equation converter, formula blocks, translatable prose inside math |
| [Prompts and batching](multilingual/prompts-and-batching.md) | the prompt library, batching, the placeholder protocol |
| [Content packages](multilingual/content-packages.md) | snapshots, translation tasks, context transfers and checkpoints |
| [Metadata in other languages](multilingual/metadata-i18n.md) | tool, format and plugin metadata, compiled catalogs |

## Assurance {#assurance}

| Decision | Scope |
| --- | --- |
| [Testing and documentation](assurance/testing-and-documentation.md) | the test pyramid, the eval bands, the docs site and its pseudo-locale, recordings |
| [Parity with the Okapi Framework](assurance/parity.md) | the parity suite in the bridge repository, its scheduled report, faithful output |

## Server {#server}

| Decision | Scope |
| --- | --- |
| [Server protocol](server/server-protocol.md) | the boundary between kapi and a server, the plugin and the wire, workspaces and projects, sign-in, capability discovery, errors |
| [Push, pull and the sync tree](server/push-and-pull.md) | the tree, the push and its contents, scope and deletion, guards, verdicts, the pull, the pull gate and pull levels |
| [Streams and previews](server/streams-and-previews.md) | choosing a stream, parents and branch points, release tags, overlays from preview pushes, drafting, forge integration |
| [The update loop on the server](server/server-convergence.md) | `kapi up` on the server, runs and their events, stream state, the gates that hold work, rechecks, prompt contract changes |
| [Content delivery](server/content-delivery.md) | the bundle layout, delivery bars, publication and revocation, the reader's rules and fallback |
