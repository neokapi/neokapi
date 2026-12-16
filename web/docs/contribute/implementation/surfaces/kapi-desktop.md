---
sidebar_position: 8
title: "Kapi Desktop: implementation"
description: "How Kapi Desktop meets its design: the module layout, the counts on the workspace home, the workspace watcher, persisted view ids, the Overview's regions, the Context hub's sections and bindings, the Explore map, Decide's counting cache and the sample project's seed."
architecture: ../../architecture/surfaces/kapi-desktop.md
keywords: [kapi-desktop, Wails, workspace home, Overview, Context hub, sample project, implementation note]
---

# Kapi Desktop: implementation

Implements [Kapi Desktop](../../architecture/surfaces/kapi-desktop.md).

## Module layout {#module-layout}

```
apps/kapi-desktop/
├── go.mod                   # module github.com/neokapi/neokapi/kapi-desktop
├── main.go                  # Wails entry point, application menu, embedded assets
├── backend/                 # one flat Go package: the bound service
├── frontend/                # React + Vite; bindings/ is Wails-generated
└── build/                   # per-platform build configuration
```

## Workspace home counts {#workspace-home-counts}

`host.App.ContextStandings` answers the counts, What's new and each project
row's rules column from one fold of the log over every registered project. A
`ContextProjectStanding` carries the project's established rules, the suggestions
waiting, the conflicts, the concepts in its terms store, what is new since the
person's marker (below), and the latest session's activity as a
`ContextActivity`: its actor, what it recorded and corrected, what is new by
digest theme, and `Working`, which holds while an agent session has added an
operation within the last two minutes, the feed's quiet rule. Rules count what
review decided, and terms count every concept in the store, imported ones
included, so a project whose terms came from a file shows them beside zero
rules. The terms figure is one `COUNT(*)` over the project's own
context store in the workspace, which the host opens only when the workspace
already holds it (`workspace.Workspace.HasContext`) and reads without binding
the terms schema. A store that is missing or unreadable counts zero, and no
two registered projects share a store, so the home's sum counts each concept
once. The counts are drawn by `StatRow`: projects, rules, terms, suggestions,
and the conflicts as "needs you", in the warning ink while there are any. No
sentence on the page is generated from a number. What's new lists the projects
with something new, a suggestion waiting, a conflict or a working session,
newest session first. A row is the latest session's actor as an `ActorMark`,
the project and how long ago, one chip per digest theme the session recorded
("3 names", "1 word") and a warning chip for the conflicts, then one button,
Decide while there is a conflict and Review otherwise, which opens the
project's tab on Decide. A working session adds a chip with a live dot.

## Watching the workspace {#watching-the-workspace}

A goroutine started in `ServiceStartup` polls
`workspace.Head` once per second and emits `workspace:changed` when the revision
changes, triggering a frontend refetch. Reopening an unchanged registration
leaves the revision unchanged. This requires one indexed query per second and
avoids interpreting filesystem events from SQLite database and WAL files.

## View ids {#view-ids}

A view id is persisted in the session, so ids are never renamed in place. The
Overview keeps the id `map`, and `canonicalView` in the tab manager maps the
ids of retired pages to the page that holds their content now: `project-home`,
`content` and `languages` to `map`, and `context:agent`, `context:history` and
`context:share` to `project-settings:assistants`, `:sessions` and `:share`.

## Overview regions {#overview-regions}

| Region | What it shows | Read from |
| --- | --- | --- |
| Header | the project's name; when the store sync last found the block cache current with the files on disk ("Read 2 minutes ago"), naming how many files the cache holds only when that differs from the files count; **Run on everything**; **Decide** with the count of conflicts and suggestions awaiting a person | the time `SyncProjectStore` records on the tab, the block cache |
| Counts | **files** (the recipe's resolved content files), **blocks** (the cache's translatable blocks for them, as `GetProjectStatus` counts them), **rules** (the concepts in the bound terms store, the word and pattern rules of the voice profile at the project's own point, and the notes a person kept) and **findings** (the last checks run over every file), the only one in the warning ink and only above zero. Blocks open Ask, rules open Explore, and findings open the checks panel. **kapi suggests** beside them shows only when conflicts make its number differ from Decide's | the block cache, the terms and voice stores, the operation log, the tab's last whole-project `RunChecks` |
| Suggestions | one row for each conflict and each suggestion the digest holds: its kind as a `KindIcon`, the rule, the quotation, and the distinct blocks and files its evidence names. **Decide** opens the Decide section selecting that row (`conflict:<id>` or `suggested:<id>`) | `host.App.ContextDigest`, and the operation log for the evidence |
| Suggestions, empty | "No suggestions yet." and **Connect an assistant**, which opens Project Settings on Assistants | |
| Files | one row per content file: format, name (the folder on the meta line), blocks, findings when above zero, and **Open**, which previews the file. Most findings first, then by path. An empty list offers **Add files**, or **Set up the project** while the project waits to be set up | the resolved content, the block cache, the last checks run |

## Context hub sections {#context-hub-sections}

| Section (id) | What it shows | Answered by |
| --- | --- | --- |
| **Decide** (`rules`) | one question per suggestion waiting for a person, the same questions `kapi rules` prints ([Kapi Desktop](../../architecture/surfaces/kapi-desktop.md#decide)); on a tab with no checkout, the digest of what was recorded, without the decisions | `RulesDecideView` and `DecideRule`, over `host.App.DecideRules` and `host.App.DecideRule`; `ProjectContextDigest` for a tab with no checkout |
| **Explore** (`atlas`) | the project's context on its axes and over time, through `@neokapi/context-atlas` ([Kapi Desktop](../../architecture/surfaces/kapi-desktop.md#exploring-the-context)) | `ProjectContextAtlas`, over `host.App.ContextAtlas` |
| **Search** (`explorer`) | the context graph by file and by word, through `@neokapi/context-explorer`; the governs pane renders the same guide the retrieval surface serves ([Context retrieval](../../architecture/context/retrieval.md)) | `ContextAt`, `ContextGoverns`, `ContextLives`, `ContextRelates`, `ContextSearch` |
| **Assistants** (`agent`) | each assistant and its connection, with Connect, and the newest sessions recorded in the project ([Kapi Desktop](../../architecture/surfaces/kapi-desktop.md#connecting-an-assistant)). **Show what it reads** opens the rules files and the brief for one file. The brief is the resolved context for one file as an agent receives it: `AgentContextAt` calls the desktop's `ContextAt` and renders the answer's own `FormatText`, so the body on screen is the `context://` resource body rather than a second rendering of it | `AssistantsView`, `ConnectAssistant`, `ConnectAgentHost` (Claude Desktop), `RulesFiles`, `WriteRulesFiles`, `AgentContextAt` |
| **Voice** | the whole resolved profile per point: tone, style patterns with severities and rates, term rules, examples, and the locale, channel and persona overrides as authored ([Voice profiles](../../architecture/context/voice-profiles.md)); the profile is edited here | `ProjectVoice`, `SaveVoiceProfile` |
| **Terms** | the terms store: search, facets, provenance, concept relations | `SearchTerms` |
| **Content Memory** (`memory`) | the content memory: search, facets, activity, provenance, the languages gate | `SearchMemoryEntries` |
| **Sessions** (`history`) | the project's feed ([Kapi Desktop](../../architecture/surfaces/kapi-desktop.md#the-feed-of-recorded-context-operations)), with a reset to before each session. It has no tab of its own: a session on the Assistants page, or **All sessions** there, opens it, and Project Settings marks Assistants while it is open | `ContextFeed` with the project key, `ContextResetScope`, `ResetContext` |
| **Share** (`share`) | how widely the project's context is shared, as two rungs ([Kapi Desktop](../../architecture/surfaces/kapi-desktop.md#sharing-and-the-ladder-of-reach)) | `ShareView`, `SyncProjectContext` |

## The Explore map {#explore-map}

The Explore map's default mode is **Shapes**, which
draws real outlines. It starts at the narrowest region, country or place made
of countries that contains every declared place and every place content sits
at, so a note kept for a distant market does not widen the first view. With
the geo axis filtered, or in a project that names no place below the world,
it starts at the narrowest such place that contains the selected records. It
drills from the world to a country, to its subdivisions and
to the project's own places, with a breadcrumb built from the place's path. A
place is filled when records sit within it. It is hatched when a record at a
wider place, or at a place made of places that covers it, holds there. Records
at `world` are shown as one *Held everywhere* count instead of a hatch over
the globe. A declared place is drawn from its own geometry, else as a circle at
its centroid, else listed beside the map. The map flags a declared place whose
centroid falls outside the outline of the place it sits within. Places made of
places are chips beside the map, and hovering over one outlines its members.
The side list shows, for each place, the records *Here* and the records *Held*
through a wider place. Every place in the list is a button with an accessible
name and count. When the view has up to 30 places, the list shows all of them,
so a county can be picked by name. In a larger view, such as the world's
countries, the list shows only the places that have records within them, that
the map cannot draw, or that are flagged. Selecting a place filters to the
records at every place that overlaps it, by the same overlap rule as the
engine. **Grid** draws one equal tile per country instead, for comparing
counts independently of land area. The outlines are Natural Earth data that
ship in `@neokapi/context-atlas`, loaded per country as the map drills in.

## Decide counting {#decide-counting}

Counting reads every block of the project's source once per view. The tab
holds the last view, and the next read counts over its blocks again while no
source file and not the recipe has changed (by path, size and modification
time), so an answer does not cost a read of every file. The page reads again
on `workspace:changed`, `project-files-changed` and `project:extracted`.

## Sample seeding {#sample-seeding}

After the context import, the sample records two assistant sessions through
the host's recording calls (`RecordContextObservation` and
`RecordContextCorrection`), as `claude-code` and then `codex`, each under a
stable session id. Every piece of evidence quotes text in the sample's files,
because the host rejects evidence it cannot find. The first session notes a
name, a word to use, a spelling, a correction a person made and one observation
about how the store copy addresses the reader. The second takes the other side
of the correction and notes one more name, so Decide opens on a disagreement,
and a first-time user practises keeping, marking not a rule, leaving for later
and resetting on the real surfaces with no model call.

Before the agent sessions, the seed records six notes as a teammate and keeps
them. The notes are established from the start, and Decide still opens on
the assistants' suggestions. The notes give Explore data on each declared axis.
The sample's recipe declares places (the Nordics, Oslo, Grünerløkka and
Greater Oslo) and types `market` as a geo axis over them, `age` as a range and
`lifecycle` as an ordered axis
([Coordinates and governance](../../architecture/context/coordinates-and-governance.md)). An Oslo youth campaign
sits at `market: oslo, age: 13-17`, with its pick-up page at Grünerløkka. Five
of the notes have a point: Japan, Germany, the Nordics, ages 13 to 17, and the
campaign's city and age together. Three have windows set relative to the day
the sample is created. Whenever the sample is opened, one of those windows is
open, one has ended and one has not yet started.

Seeding is idempotent: it runs only when the project's log holds no agent
session, read from the ledger, so reopening or resetting the sample records
nothing twice.
