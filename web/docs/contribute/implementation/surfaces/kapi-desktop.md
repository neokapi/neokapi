---
sidebar_position: 8
title: "Kapi Desktop: implementation"
description: "How Kapi Desktop meets its design: the module layout, what Home reads for all projects and for one, the workspace watcher, page addresses, the pages that read the context and their bindings, the atlas map, the counting cache of Suggestions and the sample project's seed."
architecture: ../../architecture/surfaces/kapi-desktop.md
keywords: [kapi-desktop, Wails, Home, needs you, places, page addresses, sample project, implementation note]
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

## Home for all projects {#home-for-all-projects}

`host.App.ContextStandings` reads the log once and returns a
`ContextProjectStanding` for each registered project:

- `suggested` and `conflicts`, which the row under **Needs you** adds up
- `unreadable`, the reason this build cannot open the project's stores, and
  `newer` when a newer kapi wrote them

The numbers come from the log, so they are there for a project whose stores do
not open. `projector.CheckContextStores` finds the reason. It compares the
migration ledger of each store in the project's context database (`terms`,
`memory`, `voice`, `history`, `workhome`) with the migrations in this build, and
writes nothing. A project the workspace has no context for is not opened.

**What changed** reads `ContextFeed` with an empty project key, which is every
project's log. `changesOf` in `frontend/src/components/WhatChanged.tsx` reduces a
session to a row for each rule it touched. A session that only counted evidence
(`signal`) changed no rule and is left out. A person's day can span projects,
and then each row shows its own.

A row under **Needs you** opens the project's tab on `review:suggestions`.

## Watching the workspace {#watching-the-workspace}

A goroutine started in `ServiceStartup` polls
`workspace.Head` once per second and emits `workspace:changed` when the revision
changes. The frontend then fetches its data again. Reopening an unchanged
registration leaves the revision unchanged. The cost is one indexed query per
second. The watcher does not need to interpret filesystem events from SQLite
database and WAL files.

## Page addresses {#page-addresses}

`frontend/src/lib/places.ts` defines the places, the pages of each and the
address of a page: `<place>:<page>`, or `<place>:<page>:<detail>` for a page
that opens on one thing. `content:document:<path>:<block>:<edition>:<back>` is a
[document](#document-page) at one text, with each part URI-encoded and the empty
ones at the end left out. `home:activity:<session>` is one session of the feed. The prefix `all:` marks a page of All projects, such as
`all:settings:plugins`. `ViewSwitch` draws the page of an address inside
`PlaceFrame`, which draws the tabs.

`SessionState` keeps the open projects and which one was in front, and no
address. An address can therefore change with its page. Every reader of
an address takes it from the table: the tabs, the guided tours
(`guide/guides.ts`), the targets of the shared screens (`lib/screenTargets.ts`)
and the action of a failed run (`backend/runerror.go`), whose constants a
frontend test compares with the table.

Page views are counted under a route name (`analyticsRoute`). A page that moved
keeps the name it was counted under, so its counts go on. A page that is new, or
that takes the place of two, gets a name of its own.

## Home for one project {#home-for-one-project}

| Region | What it shows | Read from |
| --- | --- | --- |
| Header | the project's name; when the store sync last found the block cache current with the files on disk ("Last read 2 minutes ago"), and the number of files in the cache, shown only when it differs from the files count; **Run on everything** | `OverviewSummary` |
| Notices | plugins the project requires and does not have, a sample from an earlier kapi, and the conflicts `kapi status` lists | `GetKeptConflicts` for the conflicts |
| First steps | the steps of a new project, with what each has left | `OverviewSummary`, which reads what was done before from the context log and the stamps of the checkout (`host.App.ProjectStepsTaken`) |
| **Needs you** | a row for each kind that waits in Review, and what stops the translations | `RulesDecideView` for the questions, `ReviewCounts` for the texts, the status report and the run plan for what is stopped |
| **What changed** | the newest sessions of the project | `ContextFeed` with the project's key |
| Languages, with a target language | how much of each is translated and approved, over all of its collections | the status report |
| Files and findings | the project manifest's resolved content files, and the last checks run over every file. Findings has the warning ink only when it is above zero | the block cache, the tab's last whole-project `RunChecks` |

`OverviewSummary` returns data the app already has, and reads no file that the
store sync has not read.

`backend/firstlook.go` runs the pass over the files of a project that opens, on an
engine of its own. `OverviewSummary` and `RulesDecideView` have `looking` while it
runs, and the pages read again on `workspace:changed` when it ends. `RunChecks`
and `RunFirstChecks` over the whole project wait for it, because the findings of a
suggested rule exist only after it.

`ReviewQueue` checks the texts of each row to mark the ones with findings, which
takes seconds on a large project. `ReviewCounts` walks the same rows without
checking them and returns only the number for each language. Both use
`reviewQueue` in `backend/review.go`, so a rule about what waits is written once.
`useWaiting` puts the texts and the questions together, under the window's
filter.

Documents lists the files from the same summary: the name with its folder,
blocks, and findings when above zero, the most findings first, then by path. A
file with blocks opens as a [document](#document-page), and any other in a preview. An empty list
shows **Add files**, or **Set up the project** if the project is not set up yet.
A project with no file yet shows that list on its Home as well.

## The Checks page {#checks-panel}

`RunChecks` gives each finding a `place`, a passage address as JSON, and a `rev`,
the revision of the text there (`findingPlace`). The frontend sends `place` to the
`Passage` binding as it is. The binding returns `passage` or `error`, the change
service's error, and opens an engine of its own for each read, because the App a
check runs on is busy until the check ends.

A checkout finds its marks by checking the file, which takes several times as long
as reading it. So `PassageAt` with `textFirst` sends two requests: for the text
at once, and for the text with its marks when the reader has stayed on the place
for 250 ms. It gathers the marks of one place at a time, and requests none after
the reader has left the place. A held `j` starts one check, for the finding it
stops on. If the second read fails, the text stays and the marks are shown as
not checked. `useTabPassages` keeps a response for 30 seconds, and reads again
when the project's files, its context or its written content change.

A project with nothing translated yet has several findings on every block. The list
shows the first twelve of each file and adds fifty for each **Show more**.

## The page of a document {#document-page}

`DocumentPage` draws the shared `DocumentView`. `useDocumentAccess` in
`frontend/src/lib/document.ts` gives it what it reads and writes:

| What | From |
| --- | --- |
| The text and its marks | the `Passage` binding, through `usePassages` |
| Whether the format takes edits | `DescribeFormat`: a format with `set_content` does |
| An edit, a fix and a decision | `ApplyChanges`, one change set each |
| **Fix all** | `FixFile`, which sets a fix aside that would break another rule and writes the rest |
| The findings of the file, and the rules for its original | `ReaderFile` |
| The rules for a translation | `ReaderRules`, for text in the language on the page |
| What is known about one translation | `GetReviewUnit`, with the document's own path |
| What changed in a text | `BlockHistory` |

`ReaderFile` checks the file in every target language and puts the result in the
last run over the project (`recordChecked`). The shared `DocumentChecks` lists the
findings of the original. Those with a `locale` are taken out of what it reads, and
`TranslationFindings` lists them: by language on the original, and by finding on a
translation.

One read of `ReaderFile` serves every language of the document, and checking the file
takes many times as long as reading its rules. So going to another language reads the
text and the rules, and checks nothing. The findings are read again when the
backend reports a change, and when a language is opened more than 30 seconds
after the last read. In the second case the known findings stay on screen
meanwhile. The rules of the language before are taken away at once, as its text
and its marks are.

The backend's events report a file, a rule or a run. A decision writes none of
them, so after each change set the page reads the text and the findings again
itself. The port it gives `DocumentChecks` stays the same from one read to the next,
since that panel starts anew with another port and would lose what became of a
fix.

`TypedTextProvider` records the tab whose page has words that are not saved. The tab
manager and the close of a tab ask through its `leave`, and the window's close dialog
lists the tab. `ViewSwitch` keys the page by the document alone, so a step from one
text to another keeps the page. Review keeps its filters and its place in the list
per tab while the app runs (`lastPosition`), for the way back.

## Pages that read the context {#pages-that-read-the-context}

| Page (address) | What it shows | Served by |
| --- | --- | --- |
| **Review** (`review`, or `review:suggestions` for these alone) | among what waits, one question per suggestion, the same questions `kapi rules` prints ([Kapi Desktop](../../architecture/surfaces/kapi-desktop.md#decide)); on a tab with no checkout, the digest of what was recorded, without the decisions | `RulesDecideView` and `DecideRule`, over `host.App.DecideRules` and `host.App.DecideRule`; `ProjectContextDigest` for a tab with no checkout |
| **Explore** (`context:explore`) | the project's files on a map and the context graph by file and by word, through `@neokapi/context-explorer`; the governs pane renders the same guide the retrieval surface serves ([Context retrieval](../../architecture/context/retrieval.md)) | `ContextAt`, `ContextGoverns`, `ContextLives`, `ContextRelates`, `ContextSearch` |
| The atlas (`context:atlas`), opened from Explore | the project's context on its axes and over time, through `@neokapi/context-atlas` ([Kapi Desktop](../../architecture/surfaces/kapi-desktop.md#exploring-the-context)) | `ProjectContextAtlas`, over `host.App.ContextAtlas` |
| **Terms** (`context:terms`) | the terms store: search, facets, provenance, concept relations | `SearchTerms` |
| **Rules** (`context:rules`) | the rules in force that have a keeper in the operation log, newest first, with the way to Terms and Voice, which list the others | `KeptRules`, over `host.App.ListRules` |
| **Voice** (`context:voice`) | the whole resolved profile per point: tone, style patterns with severities and rates, term rules, examples, and the locale, channel and persona overrides as authored ([Voice profiles](../../architecture/context/voice-profiles.md)); the profile is edited here | `ProjectVoice`, `SaveVoiceProfile` |
| **Content memory** (`context:memory`) | the content memory: search, facets, activity, provenance; hidden without a target language | `SearchMemoryEntries` |
| **Activity** (`home:activity`) | the project's feed ([Kapi Desktop](../../architecture/surfaces/kapi-desktop.md#the-feed-of-recorded-context-operations)), with a reset to before each session; `all:home:activity` is the feed of every project | `ContextFeed`, with the project key or without one, `ContextResetScope`, `ResetContext` |
| **Assistants** (`settings:assistants`) | each assistant and its connection, with Connect, and the newest sessions recorded in the project ([Kapi Desktop](../../architecture/surfaces/kapi-desktop.md#connecting-an-assistant)). **Show what it reads** (`settings:reads`) opens the rules files and the brief for one file. The brief is the resolved context for one file as an agent receives it: `AgentContextAt` calls the desktop's `ContextAt` and renders the `FormatText` of its result. The body on screen is therefore the `context://` resource body itself, with no second rendering | `AssistantsView`, `ConnectAssistant`, `ConnectAgentHost` (Claude Desktop), `RulesFiles`, `WriteRulesFiles`, `AgentContextAt` |
| **Sharing** (`settings:sharing`) | how widely the project's context is shared, as two rungs ([Kapi Desktop](../../architecture/surfaces/kapi-desktop.md#sharing-and-the-ladder-of-reach)) | `ShareView`, `SyncProjectContext` |

## The atlas map {#explore-map}

The default mode of the map in the atlas is **Shapes**, which draws real outlines.
The first view is the narrowest region, country or place made of countries that
contains every declared place and every place where content is located. A note
kept for a distant market therefore does not widen the first view. When the geo
axis is filtered, or the project declares no place below the world, the first
view is the narrowest such place that contains the selected records.

The map drills down from the world to a country, then to its subdivisions, then
to the project's own places. A breadcrumb built from the place's path shows the
current level. A place is filled when it contains records. It is hatched when a
record applies there from a wider place, or from a place made of places that
covers it. Records at `world` appear as one *Applies everywhere* count, with no
hatch over the globe. A declared place is drawn from its own geometry. Without
geometry, it is drawn as a circle at its centroid. Without a centroid, it is
listed beside the map. The map flags a declared place whose centroid falls
outside the outline of its parent place. Places made of places are chips beside
the map. Hovering over one outlines its members.

For each place, the side list shows the records *Here* and the records that apply
through a wider place (*Wider*). Every place in the list is a button with an accessible
name and count. When the view has up to 30 places, the list shows all of them,
so you can pick a county by name. In a larger view, such as the world's
countries, the list shows only the places that contain records, that the map
cannot draw, or that are flagged. Selecting a place filters to the records at
every place that overlaps it. The overlap rule is the same as the engine's.

**Grid** draws one equal tile per country instead, so you can compare counts
independently of land area. The outlines are Natural Earth data that ship in
`@neokapi/context-atlas`. The map loads them per country as it drills in.

## Counting for Suggestions {#decide-counting}

Counting reads every block of the project's source once per view. The tab
keeps the last view. The next count reuses its blocks as long as neither
`kapi.yaml` nor any source file has changed (by path, size and modification time). A count
therefore does not read every file. The page reads again on
`workspace:changed`, `project-files-changed` and `project:extracted`.

## Sample seeding {#sample-seeding}

After the context import, the sample records two assistant sessions through
the host's recording calls (`RecordContextObservation` and
`RecordContextCorrection`), as `claude-code` and then `codex`, each under a
stable session id. Every piece of evidence quotes text in the sample's files,
because the host rejects evidence it cannot find. The first session notes a
name, a word to use, a spelling, a correction a person made and one observation
about how the store copy addresses the reader. The second takes the other side
of the correction and notes one more name. Review therefore opens on a
disagreement. A first-time user can practise keeping, marking not a rule,
leaving for later and resetting on the real surfaces, with no model call.

Before the agent sessions, the seed records six notes as a teammate and keeps
them. The notes are established from the start, and Review still opens on
the assistants' suggestions. The notes give the atlas data on each declared axis.
The sample's `kapi.yaml` declares places (the Nordics, Oslo, Grünerløkka and
Greater Oslo). It declares `market` as a geo axis over them, `age` as a range and
`lifecycle` as an ordered axis
([Coordinates and governance](../../architecture/context/coordinates-and-governance.md)). An Oslo youth campaign
is at `market: oslo, age: 13-17`, with its pick-up page at Grünerløkka. Five
of the notes have a point: Japan, Germany, the Nordics, ages 13 to 17, and the
campaign's city and age together. Three have windows set relative to the day
the sample is created. Whenever the sample is opened, one of those windows is
open, one has ended and one has not yet started.

Seeding is idempotent. It runs only when the project's log contains no agent
session, as read from the ledger. Reopening or resetting the sample therefore
records nothing twice.
