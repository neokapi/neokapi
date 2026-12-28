---
sidebar_position: 0
title: Architecture
slug: /contribute/architecture
description: "How neokapi is built and why, by area: foundations, the engine, context, surfaces, multilingual content, assurance and the server protocol."
keywords: [architecture decisions, neokapi, framework design, content model, context, plugin system, framework architecture]
---

# Architecture

These pages describe how neokapi is built: what each part is for, what the parts
around it can rely on, and why. They cover the content engine, kapi,
Kapi Desktop and the plugins in this repository. All of that code is Apache-2.0.

Each page describes the part as it is **now**. When a part changes, its page
changes with it. Version control keeps the history.

## Foundations {#foundations}

What neokapi is made of, and how content is represented and recognized.

| Decision | In short |
| --- | --- |
| [The framework and its modules](foundations/framework-and-modules.md) | Which parts exist, and which may depend on which |
| [The content model](foundations/content-model.md) | How a document becomes blocks of text with inline markup |
| [Identity](foundations/identity.md) | How a block is recognized after it moves or changes |
| [The content-model wire schema](foundations/wire-schema.md) | The shared messages for content sent to plugins and servers |

## Engine {#engine}

How content is read, processed, written and extended.

| Decision | In short |
| --- | --- |
| [The processing engine](engine/processing-engine.md) | How content streams through parallel stages |
| [The format system](engine/format-system.md) | How formats read files and write them back |
| [The tool system](engine/tool-system.md) | What a processing step is and what it may change |
| [Flows and I/O binding](engine/flows-and-io-binding.md) | Where a run takes its content from and where the result goes |
| [The plugin system](engine/plugin-system.md) | How kapi finds plugins and runs them as separate processes |
| [Execution trust](engine/execution-trust.md) | How a person approves the code that a project runs |
| [Model and translation providers](engine/model-providers.md) | How language models and translation services are connected |
| [Document structure tiers](engine/document-structure-tiers.md) | How structure is recovered from a document that states little of it, such as a PDF |
| [The change contract](engine/the-change-contract.md) | The one way to make an edit, and when an edit is rejected |
| [Check functions](engine/check-functions.md) | Checks that run as sandboxed WebAssembly modules |
| [The grammar rule](engine/grammar-rule.md) | How an English text is checked with a sentence parser in an optional plugin |

## Context {#context}

A project's rules and decisions, where they are stored and where they apply.

| Decision | In short |
| --- | --- |
| [The project model](context/project-model.md) | What a project is: its `kapi.yaml`, its identity and its local state |
| [Coordinates and governance](context/coordinates-and-governance.md) | Which rules apply at which place in the content |
| [The context store and graph](context/context-store-and-graph.md) | Where a project's context is stored and how it is connected |
| [Block state and the decision record](context/block-state-and-decisions.md) | How approvals and rejections are recorded, and when they go stale |
| [Freshness and the composite ref](context/freshness.md) | How a change of content or rules makes earlier results outdated |
| [Context retrieval](context/retrieval.md) | How the context for a place or a text is looked up |
| [Voice profiles](context/voice-profiles.md) | What a voice contains and how text is checked against it |
| [Terms](context/terms.md) | How terms and their rules are stored and looked up |
| [Content memory](context/content-memory.md) | How earlier translations are matched and reused |
| [Redaction and clearance](context/redaction.md) | How sensitive text is kept on the machine |
| [Context operations](context/context-operations.md) | How each change to the context is logged, and who decides |
| [Places](context/places.md) | How countries, regions and places of your own are described |
| [Surface profiles](context/surface-profiles.md) | How much text fits in each place, and the guidance for it |

## Surfaces {#surfaces}

Where people and agents use the engine.

| Decision | In short |
| --- | --- |
| [The kapi CLI](surfaces/kapi-cli.md) | The commands, their output and their exit codes |
| [Kapi Desktop](surfaces/kapi-desktop.md) | The desktop app, its pages, and its work with and without a server |
| [Agent surfaces: MCP and skills](surfaces/agent-surfaces.md) | How an AI assistant uses kapi |
| [Toolbox utilities](surfaces/toolbox.md) | Format-aware versions of `cat`, `grep`, `sed` and `diff`, and a converter |
| [The i18n runtime for React](surfaces/i18n-runtime.md) | How a React app extracts, loads and reviews its texts |
| [The visual editor data model](surfaces/visual-editor.md) | How a document is drawn for preview and editing |
| [The review model](surfaces/context-centric-review.md) | What a reviewer sees and how a decision is made |
| [In-app help](surfaces/in-app-help.md) | How the desktop app shows the docs as its help |
| [Shared project screens](surfaces/shared-project-screens.md) | How the desktop and the web show the same project |
| [Passages: a place in its document](surfaces/passages.md) | How a place in a document is addressed, shown and linked to |

## Multilingual {#multilingual}

What content in more than one language needs.

| Decision | In short |
| --- | --- |
| [Bilingual format interop](multilingual/bilingual-interop.md) | How files go out to a translator and come back |
| [Segmentation](multilingual/segmentation.md) | How a block is split into sentences when you ask for it |
| [Multimodal content](multilingual/multimodal-content.md) | How images, audio and video are adapted |
| [Math and equations](multilingual/math-and-equations.md) | How equations stay intact while the words in them are translated |
| [Prompts and batching](multilingual/prompts-and-batching.md) | How the prompts for a model are built and batched |
| [Content packages](multilingual/content-packages.md) | What a `.kpz` file contains and how it is checked |
| [Metadata in other languages](multilingual/metadata-i18n.md) | How the names and descriptions of formats and tools are translated |

## Assurance {#assurance}

How we know that it works.

| Decision | In short |
| --- | --- |
| [Testing and documentation](assurance/testing-and-documentation.md) | The tests, evaluations and docs, and what each one shows |
| [Parity with the Okapi Framework](assurance/parity.md) | How the formats are compared with the Okapi Framework |

## Server {#server}

What a server does so that kapi can work against it.

| Decision | In short |
| --- | --- |
| [Server protocol](server/server-protocol.md) | How kapi connects to a server and signs in |
| [Push, pull and the sync tree](server/push-and-pull.md) | How a checkout and a server exchange content and decisions |
| [Streams and previews](server/streams-and-previews.md) | How branches and previews are kept apart on a server |
| [The update loop on the server](server/server-convergence.md) | How `kapi up` runs on a server, and what puts work on hold |
| [Content delivery](server/content-delivery.md) | How translations are published for a build to read |

## Not built yet {#not-built-yet}

These parts are missing. The page about each part has a note with the same
words, and the issue tracks the work.

| What is missing | Page | Issue |
| --- | --- | --- |
| Quotations and words in another language, recorded in every format | [The content model](foundations/content-model.md#span-facts) | [#5323](https://github.com/neokapi/neokapi/issues/5323) |
| Patterns and style limits of a voice per language | [The content model](foundations/content-model.md#span-facts) | [#5324](https://github.com/neokapi/neokapi/issues/5324) |
| Members from plugins in every tool group | [The tool system](engine/tool-system.md#tool-groups-pluggable-backends) | [#5322](https://github.com/neokapi/neokapi/issues/5322) |
| Caching of the fixed part of a prompt | [Prompts and batching](multilingual/prompts-and-batching.md#what-the-sweep-found) | [#5325](https://github.com/neokapi/neokapi/issues/5325) |
| A plugin's own texts in the language of the interface | [Metadata in other languages](multilingual/metadata-i18n.md#plugin-catalogs) | [#5321](https://github.com/neokapi/neokapi/issues/5321) |
| One kind of stream for branches and previews | [Streams and previews](server/streams-and-previews.md#one-kind-of-stream) | [#4487](https://github.com/neokapi/neokapi/issues/4487) |

## Decisions and implementation notes {#decisions-and-notes}

There are two kinds of page. The menu lists the first, and the second are
beside the page they belong to:

- An **architecture decision** describes the purpose of a part, its boundaries
  and its contracts: what each side guarantees, the states, the invariants and
  what happens on failure. It leaves out internals, so it stays accurate after a
  rewrite.
- An **implementation note** describes how the code meets one of those contracts:
  schemas, routes and payloads, file layouts, algorithms, limits and tuning. It
  changes with the code. A detail that a second implementation could handle
  differently and still be correct belongs in a note.

A decision lists its notes to the right of its text, under the table of
contents, and again in its last section. A note shows its decision and the
other notes there. The
[list of all notes](/contribute/implementation) shows which decisions each
one implements.

## Keep the pages current {#maintain-the-map}

The `check-architecture-docs` guard compares a pull request with the map in
`docs/internals/architecture-map.yaml`, which lists the contract code each
decision describes: interfaces, wire and stored shapes, protocols and the
command surface. A pull request that changes that code must also update the
decision, or explain in its description why the decision is still accurate.
Reviewers compare the claims and diagrams with the implementation.

To add a decision, add a file to its area's directory and link it from this page.
`sidebar_position` sets its place in the menu. To retire one, redirect its slug
in `web/docusaurus.config.ts`. In a new note, set its decision in the front
matter (`architecture:`) and link it in the first line. This also places the
note beside that decision. The decision lists it in the closing **Implementation
notes** section, or states `None.` there when it has none. Link the note from
the [list of all notes](/contribute/implementation) too.

A page describes what exists. When a part of a decision is not built, say so at
that point in a `:::note[Not built yet]` with a link to its issue, and add the
issue to [the list](#not-built-yet). A test of the site compares the two. A
question without an answer is an issue too, and not a section of the page.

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
