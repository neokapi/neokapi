---
id: kapi-desktop
sidebar_position: 2
title: "Kapi Desktop"
description: "Kapi Desktop uses the shared host runtime for project management, context review and content processing, with a Wails v3 backend and React frontend."
keywords: [neokapi, architecture decision, Kapi Desktop, Wails, desktop app, module isolation, workspace, context hub, context operations, sharing, context backend, agent wiring, rules files, point map, governance, review, credential vault]
---

import { SwimlaneDiagram } from "@neokapi/docs-shared";

# Kapi Desktop

## Summary {#summary}

Kapi Desktop is a Wails v3 application at `apps/kapi-desktop/` (module
`github.com/neokapi/neokapi/kapi-desktop`). It opens on the **workspace**,
titled "Your context": what each project holds that the person has not seen,
every project this machine account has run kapi in, whichever surface ran it
([the context store and graph](../context/context-store-and-graph.md)), and the rules that hold
in all of them. The record of what people and agents have recorded about their
context ([Context operations](../context/context-operations.md)) is a History view of
its own. Projects open from there as tabs, several at a time, on an
**Overview**: the project's content files, the counts of its files, blocks,
rules and findings, the suggestions awaiting a person, and, once the recipe
declares a target language, the language standing with Bring up to date.
Beside it, a Context hub opens on **Decide**, one question for each suggestion
about how the project writes that waits for a person, beside the graph
explorer, the voice profile, the terms and the content memory. Each tab also
carries Project Settings, whose tabs hold governance editing on the recipe,
the collections with what the project stands at and a map of its coordinate
points, what an assistant working in the project reads, the project's history
and where its context is shared. Beside these sit a checks panel the
Overview's findings count opens, a review queue, a runner that brings the
project up to date through the same venue the CLI uses, a tool reference, and
an OS-keychain credential vault. It depends on the framework and `host` only. It
links neither Cobra nor the `cli` module, and no package from the platform
layer, which `make audit-modules` asserts by inspecting the transitive package
list of the entire desktop module.

## Context {#context}

Everything the desktop does is available from the CLI. What it adds is the
affordance: the whole resolved voice profile on one page instead of a YAML file
to read, a map of where each collection is governed instead of a recipe to
trace, a form driven by a tool's JSON Schema instead of a remembered flag, a
progress view instead of a log tail, and a place to paste an API key that is
not shell history.

Nothing about that needs a second implementation. `host` is cobra-free.
Command threading is the `host.Command` interface, which `*cobra.Command`
satisfies natively and which `host.EnvCommand` satisfies for embedded runs, so
the desktop calls the same functions the CLI does, with a different thing on
the other end of them.

The constraint that shapes the module boundary is the reverse direction: Wails
brings a large native toolchain, and the CLI must never acquire it. So the
desktop is its own Go module, and the boundary is asserted rather than trusted.

## Decision {#decision}

### Stack and module boundary {#stack-and-module-boundary}

- **Backend**: Go, with Wails v3 generating TypeScript bindings from the
  exported service methods.
- **Frontend**: React 19, Vite, Tailwind CSS 4, shadcn-based primitives.
- **License**: Apache-2.0, matching the framework.

The module depends on the framework, `host` and Wails, and on no package from
the platform layer. The licence boundary has no exception: a type both the
desktop and the platform need sits below the line, in the framework or in
`host`.

The module's directory layout is in [the Kapi Desktop note](/contribute/implementation/surfaces/kapi-desktop#module-layout).

`make audit-modules` builds the desktop with `GOWORK=off` and checks its
manifest and checksums. It inspects the dependencies of every package,
including the Wails entry point. The desktop uses the host runtime and the
framework. A dependency on Cobra, the CLI module or a platform module fails
the import check.

### One bound service, many open projects {#one-bound-service-many-open-projects}

`backend.App` is the single Wails service. The frontend calls its exported
methods; there is no second RPC layer and no hand-written binding code. Within
that one service the concerns are split across files: project lifecycle and
status, the project's coordinate points, the context graph and the voice
profile per point, governance edits on the recipe, flow CRUD, the runner, the
catch-up loop and its venue, checks, the review queue, inspection, content
memory, terms, media, outputs, the sample project, plugins, credentials and
model detection, locales, settings, the workspace home and its watcher, the file
watcher, and the in-app updater.

Projects open as **tabs**. Every project-scoped method takes a `tabID`, so the
open set is real state in the backend. Each tab carries its own loaded recipe,
project context, and resolved stores, and closing one releases them. A file
watcher refreshes the tab when the recipe changes, including edits made through
the CLI or git.

The desktop host owns the project database handles and closes them at service
shutdown. Each convergence run, plan, and review queue request borrows those
handles and the desktop registries. Each operation has its own source locale,
encoding, and parse cache. Two open tabs can therefore derive reports at the
same time using different recipe settings.

### Every edit is a change set {#every-edit-is-a-change-set}

The desktop changes content through the change service and nothing else
([the change contract](../engine/the-change-contract.md)). Four bindings carry the
contract: `Read`, `Apply`, `Describe` and `History`, each taking and returning
its JSON as a string that the frontend types with `@neokapi/contract-types`. A
string, because an operation is a union that marshals itself, and a model Wails
generated from the Go struct would describe its fields instead. The backend
builds the service for the tab's project with `desktop` as the origin, so the
commit check runs on every edit and the block history records it, and it sends
every change set as the person at the keyboard.

A surface that changes content reads the block it shows through `Read` and sends
what the person does with the revision it read:

- The Review page edits a translation, or a source row's wording, in the
  inline-code editor: each code is a chip the person types beside, and the text
  goes back in the placeholder form the read showed, so a code the edit kept is
  the code the edition holds. A plural or select is edited a branch at a time, each branch in
  the same inline-code editor (inside `PluralTargetEditor` for a plural), so
  every code keeps its id whatever it displays, and each changed branch is a
  `set_content` addressed by the path the read lists. An AI proposal is accepted as the same
  `set_content`.
- Approve and Reject send `decide` with the outcome `establish` or `reject`, Reject with the reviewer's note on the
  change set. A held-back draft, which reads as `absent`, is decided as `absent`.
  Approving the clean blocks of a view reads each one as it approves it and runs
  its checks again; a block whose text differs from what its row lists, or that
  trips a check, stops the batch with its row brought up to date.
- A check finding whose rule names a replacement carries its fix, the
  `replace_text` `kapi check` reports, and the Checks panel sends it as it is.
  A finding whose words have an inline code among them carries none.
- The document view puts a clicked block in focus and edits its source or a
  translation under the document ([the visual editor data model](visual-editor.md)). A translation
  is edited with its own plurals and codes, which the read lists beside the
  block.

When the content changed after the surface read it, the change service refuses
the change and returns the current edition. The surface shows that text under
"Changed since you opened it" and prompts before sending the change again over it,
with what the editor holds at that moment. When an applicable rule fails on the
wording a person saves, the change service refuses the change as `gate_failed`
with the findings. The editor shows them under "This wording fails a project
rule" and offers "Save anyway", which sends the change set it refused again
under `gate: report`: the edit lands with its findings, and the record of it
lists them as overridden ([the change contract](../engine/the-change-contract.md)).
Changing the wording puts the prompt away, and the next save is checked again,
so an override only ever carries findings the person was shown. The desktop
sends every change set as the person at the keyboard, and the change service
refuses `gate: report` from an agent. A change set naming one translation is
read and written with that translation's language, as kapi apply edits it: a
PO catalog that holds its translation is edited in place, and the French of a
catalog whose collection names a target lands in the file the target names
(`po/fr.po`), never in the source catalog. A check's fix sent again finds its
words by the text the finding quotes, and is offered only while those words are
plain text in the text as it stands. The
Review page lists the edition's recorded changes under its provenance, read from
the block history through `History`, and its provenance names the person or the
agent whose recorded change produced the current text.

### The app opens on the workspace {#the-app-opens-on-the-workspace}

The first screen is the workspace home, titled "Your context", in the overview
shape of the page patterns guide (`packages/ui/docs/page-patterns.md`): a page
header, a row of labelled counts, and two lists of rows that each lead to a
project. Top to bottom it holds the counts, **What's new**, **Projects**,
**Holds in every project** (drawn only while the workspace holds a rule) and
**Get started**, which comes first instead on an empty workspace. The header
names the workspace directory by its last segment, with the full path in the
tooltip.

`host.App.ContextStandings` answers the counts, What's new and each project
row's rules column from one fold of the log over every registered project.
Rules count what review decided, and terms count every concept in the store.
What's new lists the projects with something new, a suggestion waiting, a
conflict or a working session, newest session first, and its button opens the
project's tab on Decide. How the counts are computed and drawn is in
[the Kapi Desktop note](/contribute/implementation/surfaces/kapi-desktop#workspace-home-counts).

Each project row is one line of aligned columns: the voice profile governing
the project's default point, the established rules, an icon and one word for where
its context is shared (`ProjectSharing`, under [Sharing and the ladder of
reach](#sharing-and-the-ladder-of-reach)) and the last activity. Open opens the
first checkout still present; the row's menu holds the other checkouts, Copy
path and Remove, and the first checkout's path is the tooltip on the name.
**Holds in every project** lists the rules applied to the workspace
(`WorkspaceRules`), each with the project it was decided in and how it came
into force. Those rules are in the workspace's own rule table, which every
project on this machine reads.

**Get started** is three guided tours for a first run: try the sample and find
your way around it, decide what becomes a rule, connect an assistant. Each
step carries a check once its tour is finished, and the card counts them.
Hiding it is a setting in the desktop's own settings (`StartHereDismissed`,
through `DismissStartHere` and `RestoreStartHere`), the way the sample cards
are dismissed, so it stays hidden across launches until Settings restores it.

**Help**, at the foot of the sidebar, opens the Help panel: the tours, each
with **Start**, and help topics read in the app. The info button beside a
page's title opens the panel on that page's topic. Each topic is a section of
the Kapi Desktop overview in these docs, read from its source when the app is
built, and ends with a link to the same section on the website. A tour starts
only from a click: the Help panel, Get started, or the **Guide** action on a
project's first steps. Finished tours are kept in the webview's local storage.
[In-app help](in-app-help.md) describes the design.

The feed of every project's operations is **History**, a view reached from a
link beside the title ([the feed](#the-feed-of-recorded-context-operations)).

The Projects section reads the workspace's project registry
([the context store and graph](../context/context-store-and-graph.md)): every project this machine account
has run kapi in, whichever surface ran it. A project registers the first time
kapi opens it, so the desktop lists a repository set up from a terminal without
being told about it. The app registers too, from `OpenProject` and `NewProject`,
through `workspace.Register` rather than through the project store, because
opening a project to look at it is no reason to create the checkout's `work/store.db`
inside somebody's checkout.

A registration carries the project's identity, its display name, the checkout
paths it has been seen at on this machine and its last-active time. Checkouts
are a list rather than a field, so two worktrees or two clones of one repository
are one row with two places to open it from. A checkout whose recipe has gone is
marked missing and kept: the project and its context are untouched by a folder
disappearing, and dropping the row would erase the only record of where it was.
A project with no checkout here opens as a **context-only tab**: it carries no
recipe and no files, its terms and content memory are bound straight to the
workspace's context store as borrowed handles, and the Context hub drops the
sections that read a checkout.

`Workspace.Forget` deletes the project registration, checkout records and
context store after confirmation. The confirmation identifies the database to
delete and the checkout folders to preserve. Closing a tab, deleting a checkout
or resetting a sample leaves the registration and context intact.

The desktop detects changes made by the CLI and MCP server through the shared
workspace operation log. The desktop refetches when the log's revision changes; how it watches the
revision is in [the Kapi Desktop note](/contribute/implementation/surfaces/kapi-desktop#watching-the-workspace).

### The rail and the Overview {#the-rail-and-the-overview}

Every project tab opens on its **Overview**, and a persisted view opens where
it was. The project rail lists, in order, Overview, Context, Review and
Project Settings, and each page has exactly one entry: the checks panel and
the Reader open from the Overview and keep it marked, and Project Settings
holds Settings, Content, Flows, Assistants and Share as tabs. The formats, with
the presets saved for each, are a tab of App Settings, because presets belong
to the user rather than a project. Review is always on the rail; on a
project that declares no target language it shows the languages section of
Project Settings under one line, and nothing else on the rail changes with
the project's languages.

A view id is persisted in the session, so ids are never renamed in place; a
retired page's id maps to the page that holds its content now
([the Kapi Desktop note](/contribute/implementation/surfaces/kapi-desktop#view-ids)).

A project waiting to be set up, an empty folder or one matching a preset,
opens on the Overview too, and its empty files list leads to the `setup`
route, where the setup and the preset are offered. The Overview is an overview
in the page patterns guide's sense. Its header, counts, suggestions and files
are `@neokapi/project-screens`' `OverviewView`, which leaves a slot under the
counts: the desktop draws the plugin and sample notices there and, on a
project with a target language, the convergence hero. The page renders from one bound call,
`OverviewSummary`, which answers from what the app already holds and reads no file
the store sync has not read:

Its regions are a header with the last read of the files and **Decide**, a
row of counts (files, blocks, rules, findings), the suggestions waiting for a
person, and one row per content file. What each region shows and where it
reads from is in [the Kapi Desktop note](/contribute/implementation/surfaces/kapi-desktop#overview-regions).

The checks run behind the findings count is `RunChecks` over every file in
the recipe's target languages, the same run the checks panel makes. A run that
narrows the files leaves the Overview's counts as they were. The tab keeps the last
run over every file and every target language in memory; a narrower run, from
the checks panel under the menu-bar filter, does not replace it. The Overview runs
one itself the first time it opens a tab that has none in this session, and
**Run on everything** runs it again. The findings count opens the checks panel
on that run (`LastProjectChecks`), so the count and the panel agree until the
person runs the panel's own checks.

### Content and the point map {#content-and-the-point-map}

The **Content** tab of Project Settings shows the project's **standing**, in the two-axis shape
`kapi status` prints: content on one row, governance on the other, and the
venue and stream on the identity line. Below it, the point map lists every
coordinate point the recipe declares ([Coordinates and governance](../context/coordinates-and-governance.md)),
the collections at each and the voice profile governing there. A row opens the
Context hub standing at that point. A single-point project gets one row rather
than no map.

Between the standing and the point map, the project lists the **conflicts**
`kapi status` reports, when there are any, block by block with both wordings
(`GetKeptConflicts`). One kind is an edit another machine made to a draft the
workspace keeps, which a pull merged and which could not land: the workspace
holds one wording and that edit another. The other is wording a person kept in
the workspace whose translation's file has appeared since without it: the file
holds one wording and the workspace another
([the context store and graph](../context/context-store-and-graph.md#the-workspace-home)). The
person keeps either side or writes a new wording, and each choice that writes
is a `set_content` sent through `Apply` with the revision the conflict shows as
held, so a block that moved meanwhile is refused stale and shown again. Keeping
the wording the workspace holds is recorded as the person's decision, and a
translation whose file exists has the workspace's copy released once the file
holds the chosen wording (`ReleaseKeptWording`).

A third kind is a version of a document a KPZ in the project carries that was
written from an older version than the document holds now, such as a `.kpz`
replaced on disk while its cache held unpacked edits
([the change contract](../engine/the-change-contract.md#homes)). It lists no blocks at
first. The person rebases it (`RebaseKeptDocument`), which carries its changes
over onto the document through the change service and lists each block both
versions changed, decided as above, or discards it (`DiscardKeptDocument`),
which keeps the document as it stands. A rebase the change service refuses,
for a stale block or a failing gate, shows the reason and settles nothing.

The workspace home lists the same kind for every `.kpz` on this machine whose
working cache holds edits, inside a project or outside every project
(`GetWorkspaceDocumentConflicts`). The caches are the user's own, one per
`.kpz` and keyed by its absolute path, which their metadata records, so the
list needs no project open, and each document is named by that path. Rebasing,
discarding and deciding a block (`RebaseWorkspaceDocument`,
`DiscardWorkspaceDocument`, `ApplyWorkspaceDocument`) go through the change
service of the project the `.kpz` sits in, or of its directory when it sits in
none.

The backend resolves the declared cross product, the project's own point and
then each profile's channels, and lists a collection where it is actually
governed: a collection whose profile's window has closed appears at the point
that applies to it, not where it was written.

### The Context hub {#the-context-hub}

The stores are sections of one hub, beside the graph. The hub is one component
drawn in two places: the rail's Context page offers Decide, Explore, Ask,
Voice, Terms and Content Memory on its section bar, and Project Settings draws
Assistants, Sessions and Share under its own tabs with no section bar. A tab
with no checkout has no Project Settings, so its hub offers every section. The
sections, in order:

The sections are **Decide**, **Explore**, **Search**, **Assistants**,
**Voice**, **Terms**, **Content Memory**, **Sessions** and **Share**. What
each shows, its view id and the bound calls that answer it are in
[the Kapi Desktop note](/contribute/implementation/surfaces/kapi-desktop#context-hub-sections).

Each id is routable, so a persisted view and a link from the home or the
Overview land on its section. Each section names the command that does the same on the
command line, as a chip at the right of the section bar: `kapi context review`, `kapi context atlas`, `kapi context
log`, `kapi context sync`, `kapi connect`.

The voice section resolves every point the recipe declares twice: as declared,
and at the governance instant. A binding whose window excluded the instant is
drawn as a skipped rung with its boundary date and the binding that applies in its place.

The terms and memory pages browse and audit. Moving store contents in and out
as files is the CLI's job (`kapi memory`, `kapi terms`), so the desktop offers
no import or export control, and `scripts/check-desktop-interchange.sh` keeps
one from returning. The view ids the store tabs had before the hub stay
routable so a
persisted view still lands, and the ad-hoc rail keeps both stores, having no
project to file them under.

### Exploring the context {#exploring-the-context}

Explore loads the project once per visit through `ProjectContextAtlas`, which
returns the `kapi context atlas --json` document
([the atlas contract](../../implementation/context/context-atlas.md)): the
axes, every record with its full status history, and the dated events. For a
tab with a checkout, the document includes the content cells. For a
context-only tab, it is built from the log and the stores only. The frontend
draws every view from that one document, so moving the window, the columns or
the snapshot makes no backend call.

`@neokapi/context-atlas` contains the views and a React-free model beside them.
The model implements:

- the query: OR within an axis, AND across axes, a window, a snapshot that
  follows the window's end, and the recorded or the effective clock;
- the state of each record at an instant;
- the derived axes: state at the window's start and at the snapshot, lifetime,
  and age;
- the adjacent-pair layout of the flow and the A/B comparison.

A test, a host or an agent can therefore evaluate an exported investigation
against the same data without rendering it. The page is an overview with a
supporting pane for the selected record (`packages/ui/docs/page-patterns.md`).
Selecting an evidence path opens Ask at that file.

The map draws a geo axis over the places in the atlas
([Places](../context/places.md)). It draws real outlines or one equal tile per
country, drills from the world to the project's own places, and filters to the
records at every place that overlaps the one selected, by the same overlap rule
as the engine. The map's framing, fill and list rules are in
[the Kapi Desktop note](/contribute/implementation/surfaces/kapi-desktop#explore-map).

### The feed of recorded context operations {#the-feed-of-recorded-context-operations}

The app is meant to sit open beside an agent that is working. The agent runs in
another process, through the CLI or its MCP server, and records what it learns
as context operations in this machine account's workspace log
([Context operations](../context/context-operations.md)). The desktop reads that log and
shows it in four places: as each project's questions in its Decide section, as
the sessions on its Assistants page and in its Sessions section, and as the
workspace-wide History view the home links to, which is the same feed read
with no project key.

The feed groups by session. An agent session is the id its operations carry, so
one run is one card however long it lasts. A person at a terminal and a tool
record no session, so their operations group by actor and local day, which is
the span a person recognises as their own work. Each card carries the counts a
finished session reads out in one line (suggestions, corrections, kept and dropped),
and shows "still working" until nothing has been added for two minutes.

Each operation shows its kind, its actor with the machine an agent ran on, the
rule or wording it is about, its status (`suggested`, `established`,
`contested`, `withdrawn`, `dropped` or `reset`, with a contested entry
reading "Contested by #n"), and its evidence: the file, the block and the
quotation. Evidence is on the card rather than behind a disclosure for
anything awaiting a decision, so reviewers can assess the supporting text.

**Deciding goes through the host API and nothing else.** Keep, keep with an
edit, drop a suggestion or an established rule, widen, and reset the context to
before a session are the backend's `KeepContextSuggestion`,
`DropContextSuggestion`, `WidenContextRule` and `ResetContext`, which call
`host.App.KeepContextOperation` and the host's other context operations. A
reset is confirmed first: `ContextResetScope` lists what it would set aside,
and the rules among them, without recording anything.
The host owns the policy about who may do what; the desktop re-implements none of it. The acting actor is
`contextop.Actor{Kind: ActorPerson}` with no name, because the app holds no
account and the person at the keyboard is the one acting. Reading is
`contextop.Ledger` over the workspace, because the host's reads resolve a
project from a recipe path and the home screen spans projects, some of which
have no checkout on this machine. A project with no readable checkout is read
here and not decided on, and the card states this.

Widening requires confirmation. The preview lists affected projects for
workspace scope, or newly covered recipe points when removing an axis
restriction. It explicitly states that affected content has not been counted;
the backend does not provide that count.

The keys are the review session's, so the two decision surfaces feel the same:
`j`/`k` and the arrows move over the suggestions, `a` keeps, `r` drops, `e`
opens the edit, and a field with focus keeps its own keys. A contested
suggestion can be dropped at once and kept only after a person drops the other
side. The workspace watcher is what keeps the feed current, so a suggestion
recorded elsewhere appears within a second. The previous answer stays mounted through the refetch, which is what
keeps the scroll position and a half-typed edit through an agent recording in
the middle of it.

The home's What's new rows carry what each project's digest holds that the
person has not seen (`host.App.ContextStandings`, one fold of the log for every
registered project). A project with nothing new has no row: the home carries no
count of work waiting.

### Decide {#decide}

A project's Context hub opens on **Decide**, titled with the project's name,
with the number of suggestions to decide and the number of rules kept. The Overview
opens it too, selecting the row a person chose there (`conflict:<id>` or
`suggested:<id>`, matched against a question's own id or one of its sides').
Deciding there is discovery, never a gate: agents and checks see a suggestion
from the moment it is recorded, and checks keep reporting one nobody answers.

The page is a list beside a detail pane. The list holds one row per suggestion
waiting for a person: its kind as a `KindIcon`, the wording it is about, and
how much it covers (`3 forms`, `1 word`, `1 of 1 blocks` for a disagreement).
The pane shows one question about the selected row. `RulesDecideView` returns
the questions `kapi rules` prints (`host.App.DecideRules`), so the terminal
and the desktop show the same questions in the same order:

| Suggestion | The question and its options |
| --- | --- |
| A name | "Which spelling should the project use?": each form with the blocks and files of the project's source that write it, the most used first, and **Other…** for a form the person types |
| A word, a note or a content-memory pair | "Keep this as a rule?", with no options |
| A disagreement | "Which one holds?" (or "Which spelling should the project use?" for two names): one option per side, each with who suggested it, its blocks and files, and what keeping it does |

Before the actions, a line states what keeping the picked option does: the
blocks a check then reports, and where the rule applies ("If you keep
"KapiMart": no block uses the other 2 forms. Applies to Website."). A form
typed under **Other…** is counted through `RulesDecideConsequence`, over the
blocks the last read counted. Below the actions, **Seen in** quotes the
sentence the suggestion was seen in, names the file (which opens Ask there),
and shows who filed it.

**Keep** (`k`), **Not a rule** (`n`) and **Later** (`l`) answer; the option
numbers pick an option. `DecideRule(tabID, id, answer, form)` records the
answer through `host.App.DecideRule`, which makes the calls `kapi rules` makes
for the same keys: a keep is `DecideContextReview` with the suggestion kept in
the picked form, or with the picked side chosen; Not a rule drops the
suggestion, or every side of a disagreement; Later records nothing and leaves
the suggestion waiting, and the page leaves it out until it is opened again.
The first keep writes the recipe of a folder opened without one. After each
answer the next question is selected, and with none left the page shows
"Nothing to decide." with the number of rules kept and a link to the Overview.

How the counts are cached between answers is in
[the Kapi Desktop note](/contribute/implementation/surfaces/kapi-desktop#decide-counting).

"Since you last looked" is a marker per project in this machine account's kapi
config (`context-digest.json` under the config root), never in the log. The
home's What's new opens a project on Decide while a suggestion or a
disagreement waits there, and on Sessions otherwise. Decide moves the marker
once it shows a question, and Sessions moves it as it opens, since it lists
every operation.

A tab with no checkout on this machine has no source to count uses in. Its
Decide section shows the digest instead (`host.App.ContextDigest`, the call
`kapi context review` lists): the conflicts, the suggestions by theme, the
established rules and the drift, without the decisions. Rules already established are
dropped and widened from Sessions.

### Sharing and the ladder of reach {#sharing-and-the-ladder-of-reach}

**Share** shows how widely a project's context is shared, as two rungs: on
this machine, and a managed venue. The current rung is marked, and the project
rows on the home carry the same answer as one word.

`ShareView` reads the page through the host's `kapi share --status`: the rung,
the context backend the recipe resolves to, the rule count, whether the
venue's plugin is installed, and whether a sign-in on this machine names the
venue's server. The backend comes from `host.ResolveContextBackend`, which
returns the kind (`local`, or the venue's own kind), where it keeps the
context, and whether the recipe declared it, the venue implied it, or neither
did. `ContextSyncStatus` returns how far apart this machine and the venue were
at the last sync, without contacting it. A tab with no readable checkout here
stands on the first rung, and so does a recipe whose `context:` block the
recipe check refuses, with that message beside the rung.

The first rung is the workspace itself
([the context store and graph](../context/context-store-and-graph.md)): every clone and worktree
of the project on this machine reads the same context store. The second is the
convergence venue the recipe declares, read the way
[the runner](#runs-go-through-the-up-venue) reads it. Until the recipe
declares one, the rung shows the command that connects the project, which
needs the venue's plugin; the desktop writes no `context:` block itself.
Once the recipe declares a venue, the rung shows where it points. A venue
keeps the context unless the recipe sets `context: {backend: local}` beside
it. While the venue keeps the context, the rung also carries the sync: the rule count, the last
sync, the counts to push and to pull, and **Sync now**.

**Sync now** is one `host.App.SyncProjectContext`, the call
`kapi context sync` makes: pull and merge, push, and rewrite the rules files.
Credentials stay out of the recipe: the venue reads the sign-in stored on the
machine. When the venue cannot be reached, the host's error is shown
unchanged and nothing changes on this machine. A sync that merged anything
emits `workspace:changed`, so the home refetches.

### Connecting an assistant {#connecting-an-assistant}

The Assistants section has one row for each assistant `kapi connect` supports
(Claude Code, Cursor, VS Code, Codex, Agent skills) and one for Claude
Desktop. `AssistantsView` reads the rows through `host.App.ConnectHosts` with
`HostsOnly`: a dry run over each assistant's own files that plans no rules
files, resolves no context and opens no store, so the page can be read on
every workspace change. An assistant is connected when that run would leave
each of its files as it is and the project has its rules files
(`host.HasRulesFiles`); with the files in place and the rules files gone, the
row reads "rules files missing" and offers Connect. The Claude Code row reports
the plugin's check as on or pending, and while pending names the two commands
`host.ClaudePluginCommands` returns. `ConnectAssistant` runs `ConnectHosts` for
one assistant, as `kapi connect <assistant>` does, after the desktop writes the
recipe of a folder opened without one, so it writes the files the CLI writes:
the rules files, the assistant's MCP entry and its skill.

Claude Desktop reads one user-level file, `claude_desktop_config.json` in its
application-support directory. The host layer writes only inside a project, so
that entry is the desktop backend's to write, through `ConnectAgentHost`. After
the person confirms, it adds a `kapi` server entry that names the absolute path
of the `kapi` binary and the recipe, and keeps every other key in the file.

Below the assistants, the page lists the newest sessions of the project's feed
([below](#the-feed-of-recorded-context-operations)) with their counts. The
assistants and the sessions are read apart, so a failure in one leaves the
other on the page. A session opens the **Sessions** section on it.

**Show what it reads**, in the page header, opens two tabs. The first shows the
rules files ([Context retrieval](../context/retrieval.md#rules-files)) as kapi would
write them. `RulesFiles` reads through a read-only planner in `host`, which
resolves the sections `WriteRulesFiles` writes and writes nothing, so opening
the tab changes no file. **Write them now** is `host.App.WriteRulesFiles`. The
second is the brief for one file, described with [the hub's sections](/contribute/implementation/surfaces/kapi-desktop#context-hub-sections). A context-only
tab has no checkout to write into, so it shows no assistants and keeps the
sessions.

### Governance editing {#governance-editing}

Project Settings carries a Governance section: the voice profile bound as
`defaults.voice`, the declared axes of the project's default point, the default
flow, and the paths a content scan skips. The collection editor sets the
channel a collection names and the axes it declares there, and a collection row
shows the point it resolves to.

The refusal for the structural axes has one home. `product` and `channel` are
derived from a collection's channel, so the setter calls
`project.DeclarableAxis` and the desktop serves the same error the CLI does;
the editor cannot offer an axis `kapi apply` would reject, or word the refusal
differently ([Coordinates and governance](../context/coordinates-and-governance.md)).

### The block cache follows the files {#the-block-cache-follows-the-files}

The block cache in the checkout's `work/` is how the app reads a project, and building
it is local work that calls no provider. The app therefore keeps it current
without a person's step. `SyncProjectStore` compares the resolved source files
with their extract-time stamps (`DetectStoreDrift`) and runs the shared
`ExtractToProjectStore` path only when the cache is missing, was written by
another kapi version, or differs from the files. The frontend calls it
when a project tab becomes active and after the file watcher reports a change.
It returns without extracting while a run holds the project, because
`kapi up` extracts before each pass.

The hero, its verb and **Plan…** appear only while the saved recipe declares
a target language, the answer of `declaresTargetLanguages` in
`frontend/src/lib/languages.ts` that Review also reads to choose between its
queue and the languages section. On a
project without one the runner route opens no Bring up to date view either.

The Overview reports the cache only by its effect: while it catches up,
the hero reads "Reading the project's files…", and a failed read is shown as
an error with its cause. Below the hero's verb, three counts separate the
run's work from a person's: blocks to translate, translations waiting for
review (which open Review), and collection languages held back, each listed
with what withholds it (`convergence.LocaleCoverage`: a ship-gate shortfall,
stale or rejected wording, a failing check, an unchecked term). A manual read
of every file stays under the collections' Advanced actions.

### Runs go through the up venue {#runs-go-through-the-up-venue}

"Bring up to date" calls `host.App.RunUpDispatch`, which resolves where the run
executes through `host.App.ResolveUpVenue`: locally, or at the convergence
venue the recipe binds. The CLI and the MCP `up` tool take the same route, so a
project bound to a venue converges there from every face and the server keeps
the state a team reviews from.

Live progress survives the dispatch. The venue route reads the plumbing's
NDJSON line by line as it is received, folding framing records into the result and
handing the run's own events to the run view; a buffered document and a
streamed one are read by the same fold. The shared engine discovers plugins
once. A run resolves its venue through the same plugin host as the tab.
The host resolves target languages from the recipe defaults, collections, and
content items. A project with no target languages reconciles its source.
The desktop and CLI use the same host check to decide whether a flow needs
a provider choice. It applies each locale’s tool presets and inspects the
requirements of the configured steps.

<SwimlaneDiagram
  actors={[
    { label: "Frontend", sub: "React", role: "io" },
    { label: "backend.App", sub: "Wails service" },
    { label: "Executor", sub: "host + framework", role: "translate" },
  ]}
  messages={[
    { from: 0, to: 1, label: "RunFlow(tabID, flow, inputs, locales)" },
    { from: 1, to: 2, label: "execute", detail: "flow spec + project context" },
    { from: 2, to: 1, label: "trace records", detail: "step, block, log, error" },
    { from: 1, to: 0, label: "flow:event", detail: "emitted + buffered for reconnect" },
    { from: 0, to: 1, label: "CancelProjectRun(tabID)" },
    { from: 1, to: 2, label: "context cancel" },
  ]}
  caption="A run is one call in and a stream of events out. The backend buffers the stream so a reloaded window replays the run rather than losing it."
/>

The runner admits one active run across the open tabs. Each event and retained
trace list carries the owning tab ID. A reloaded window can replay the buffered
events. Consecutive metric snapshots share one buffer entry. Each tab retains
its own last run error until a run in that tab succeeds.

Cancellation checks the tab ID and signals the active run. The call returns
after the worker publishes its terminal event and releases the runner. A
replacement run can then start. The runner prompts for a target language only
when the flow produces one.

### Tools are described in the flow editor; flows run through the runner {#tools-are-described-in-the-flow-editor-flows-run-through-the-runner}

The flow editor's tool palette and step panel describe each registry tool:
what it does, its schema, what it consumes and produces, and the command that
runs it (`kapi exec <tool>`, copied from the step's terminal icon). Tools
execute through the CLI and through flows; the desktop runs no tool on its
own, because a third path would have to re-solve project isolation and AI
consent for little.

A project's flows page lists what `kapi flows` lists for the project: the
recipe's inline flows, then the files in its `flows_dir:` that no inline flow
shadows, a file that will not load shown with its problem. `RunFlow`,
`GetFlow` and the preview resolve a name the way `kapi run` does
(`host.ResolveProjectFlow`, [Flows and I/O binding](../engine/flows-and-io-binding.md)).
The editor saves inline flows into the recipe and opens a flow file read-only,
since the file is where that flow is edited.

The flow editor's Run action goes through the same `RunFlow` path the
collections table and the Overview use. It appears in project mode, where
there is a project for a run to act on, and stays absent in ad-hoc mode.

The flow editor's graph edits **composition** only. Its two ends are endpoint
pickers (file, store, interchange, or none), not draggable reader and writer
nodes, because the binding is a property of the run rather than of the flow
([Flows and I/O binding](../engine/flows-and-io-binding.md)).

### The sample project {#the-sample-project}

A first-run sample project is scaffolded from `backend/sample/`: a governed
recipe, and context read into the project's stores from a `.terms.json` bundle,
a voice profile and a `.memory.json` bundle, the native serializations
([Content packages](../multilingual/content-packages.md)), loaded with the same reader
the rest of the tree uses. Seeding bulk-loads the entries and then rebuilds the
search and fuzzy side-tables, so the sample's memory answers search as well as
exact lookup.

After the context import, the sample records assistant sessions and a
teammate's kept notes through the host's recording calls, so Decide opens on a
disagreement and Explore has data on each declared axis, with no model call.
Seeding is idempotent. What the seed records is in
[the Kapi Desktop note](/contribute/implementation/surfaces/kapi-desktop#sample-seeding).

A scaffolded sample records the revision it was written at in
`.kapi/sample.json`, and `sample.Revision` is the revision this build ships.
The home of an older copy that still loads offers the upgrade. An older copy
whose recipe this build rejects is refreshed when it is opened, from Try the
sample or from the workspace home. The old directory is kept beside it as
`<name> (backup rN)`, and the current sample is scaffolded in its place. For a
sample at the current revision, and for any project that is not a sample, the
app reports the load error and leaves the directory unchanged.

### Three faces, one record {#three-faces-one-record}

kapi answers the same questions from the CLI, over MCP, and from the desktop.
A face parity suite holds the three to one recorded answer: `host/facetest`
writes one fixture from one description and embeds one set of answers, and
each face's own suite builds the fixture and compares its reply, the desktop's
through its backend methods. The shapes are projections rather than the faces'
own structs. A known gap between two faces is pinned by a test that asserts
it, so closing the gap fails the test that describes it.

### The frontend consumes the workspace packages {#the-frontend-consumes-the-workspace-packages}

The desktop is one consumer of the monorepo's shared frontend packages rather
than the owner of any of them: the shadcn primitives and the preview kit from
`@neokapi/ui-primitives` ([the visual editor data model](visual-editor.md)), the xyflow-based
`@neokapi/flow-editor`, the graph views in `@neokapi/context-explorer`, the
atlas views in `@neokapi/context-atlas`, the lab
explorers in `@neokapi/kapi-lab`, plus the contract types, reference data,
status views, concept views, and grid editor packages. All resolve through the
single root pnpm workspace.

Its palette comes from the same place. The logo-derived palette is one file,
`packages/ui/src/styles/kapi-colors.css`, which the desktop imports rather than
declaring the values itself, and which in turn imports the semantic tokens that
say what a colour means: the judgement colours and one hue per coordinate axis.
The Storybook renders through the desktop's stylesheet, so a story and the app
read the same values, and the documentation site's Infima variables and the
diagram kit's defaults are computed from that one file. Ivory surfaces, cocoa
accents and turquoise highlights follow the existing logo; dark mode uses warm
charcoal and ochre with dark primary-button text. See
[Brand tokens and the documentation palette](../../implementation/repo/docs-palette.md).

It also consumes `@neokapi/i18n-react` ([the i18n runtime for React](i18n-runtime.md)) for its
own interface languages. The desktop's UI strings go through the same
extraction and runtime the framework offers to any React application, and the
target-language catalogs are build artefacts, regenerated rather than authored.

### Configuration is stored in two roots {#configuration-lives-in-two-roots}

Provider configuration and installed plugins are under the kapi config home,
shared with the CLI: `providers.json` there, API keys in the OS keychain under
the `kapi` service name, and plugins under `plugins/` ([the kapi CLI](kapi-cli.md)).
The CLI and the desktop both take an alternative plugin discovery root from
`KAPI_PLUGINS_DIR`, and both honour `KAPI_PLUGINS_DIR_ONLY` to skip the
user/system roots entirely, the same isolation contract dev, CI, and the
harness recorder already rely on.

The desktop's own preferences (theme, interface language, hidden and custom
locales, telemetry consent, the session's open tabs) are in a *separate* root,
`<UserConfigDir>/kapi-desktop`, overridable with `KAPI_DESKTOP_CONFIG_DIR`. The
split is deliberate: a preference about a window is not a setting the CLI
should read, and resetting one should not disturb the other.

### It reuses framework primitives rather than re-deriving them {#it-reuses-framework-primitives-rather-than-re-deriving-them}

Tool listings come from the same registry the CLI reads, and each tool's
schema form is generated from its JSON Schema
([the tool system](../engine/tool-system.md)), so a new tool appears in the desktop
with no desktop change beyond registration. Formats, plugins, providers, block
stores, the context graph, and the executor are likewise the framework's,
consumed rather than mirrored. A project declaring a different block store opens
without the desktop knowing which one: resolution goes through the `BlockStore`
interface in the project machinery.

Differences from the CLI are presentational: dynamic forms, event streaming,
live progress, tabbed state. There is no desktop fork of framework behaviour.

### Distribution {#distribution}

The release workflow builds the desktop across a platform matrix covering
macOS, Windows, and Linux on both common architectures where the toolchain
allows it. macOS ships as a Homebrew cask from the tap, Windows and Linux as
archives attached to the GitHub release. A signed appcast feeds the in-app
updater, so an installed desktop can update itself without going back through
the package manager.

## Consequences {#consequences}

- The desktop uses every framework capability through `host`, so it can
  drift from the CLI only on presentation, and the face parity record catches
  drift on the answers themselves.
- Wails and the native toolchain stay out of the CLI module, which keeps the CLI
  cross-compilable and small.
- The cobra-free and platform-free assertions are mechanical: a reintroduced
  `cli` or platform import fails `make audit-modules`, not a review.
- A project bound to a convergence venue converges there from the desktop as
  from the CLI, so the team's state has one home.
- The desktop writes the recipe's `context:` block, the agent wiring and the
  rules files through the host calls the CLI makes, so a project shared or
  connected from the desktop is the project `kapi context sync` and `kapi init`
  see.
- Tabs support several open projects. Each project-scoped method requires a
  `tabID` to route operations to the correct project.
- `kapi.yaml` recipes stay shareable workflow documents: open, edit, save,
  commit. No hidden state is stored with the recipe, and a governance edit made
  in the desktop is a recipe edit `git diff` shows.
- Any new tool, format, or provider registered in the framework appears in the
  desktop with no backend change.
- The app lists projects registered by any local kapi surface and checks for
  updates with one indexed query per second.
- Every desktop edit passes the commit check and lands in the project's block
  history with the desktop as its origin, and a change made elsewhere since the
  desktop read the content is shown to the person before anything overwrites
  it.

## Related {#related}

- [The framework and its modules](../foundations/framework-and-modules.md): the module isolation contract and the license boundary
- [The processing engine](../engine/processing-engine.md): the executor and its trace events
- [The tool system](../engine/tool-system.md): the registry and schemas the forms are generated from
- [Flows and I/O binding](../engine/flows-and-io-binding.md): why the graph's ends are endpoint pickers
- [The plugin system](../engine/plugin-system.md): the plugin manager's model
- [The change contract](../engine/the-change-contract.md): the change sets every desktop edit and decision is
- [The project model](../context/project-model.md): the recipe and the `.kapi/` sources a tab loads
- [The context store and graph](../context/context-store-and-graph.md): the workspace the home screen reads and the operation log it follows
- [Context operations](../context/context-operations.md): the operations the feed shows and the policy behind its decisions
- [Coordinates and governance](../context/coordinates-and-governance.md): the coordinate points the home maps and the axes the settings edit
- [Block state and the decision record](../context/block-state-and-decisions.md): what the review queue records
- [Context retrieval](../context/retrieval.md): the guide the explorer renders
- [Voice profiles](../context/voice-profiles.md): the profile the Voice page resolves and edits
- [The kapi CLI](kapi-cli.md): the shared credential store and config home
- [Agent surfaces](agent-surfaces.md): the MCP face the parity record also holds
- [The i18n runtime for React](i18n-runtime.md): the runtime the desktop's own interface uses
- [The visual editor data model](visual-editor.md): the preview kit the desktop hosts
- [The review model](context-centric-review.md): the model the queue's detail pane and the document view render
- [Kapi Desktop overview](/kapi/desktop/overview): the user-facing guide

## Implementation notes {#implementation-notes}

- [Kapi Desktop: implementation](../../implementation/surfaces/kapi-desktop.md): module layout, home counts, view ids, the Overview and hub tables, the map, the sample seed
- [Brand tokens and the documentation palette](../../implementation/repo/docs-palette.md): the palette the desktop imports
- [Markdown in the UI](../../implementation/repo/markdown-in-ui.md): the typeset primitive for markdown-bearing metadata
