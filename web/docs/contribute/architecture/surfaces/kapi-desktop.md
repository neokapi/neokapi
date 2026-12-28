---
id: kapi-desktop
sidebar_position: 2
title: "Kapi Desktop"
description: "Kapi Desktop uses the shared host runtime for project management, context review and content processing, with a Wails v3 backend and a React frontend."
keywords: [neokapi, architecture decision, Kapi Desktop, Wails, desktop app, module isolation, workspace, places, review, context operations, sharing, context backend, agent wiring, rules files, point map, governance, review, credential vault]
---

import { SwimlaneDiagram } from "@neokapi/docs-shared";

# Kapi Desktop

## Summary {#summary}

Kapi Desktop is a Wails v3 application at `apps/kapi-desktop/` (module
`github.com/neokapi/neokapi/kapi-desktop`). Its rail has five places:

- **Home** shows the current state, and lists what was recorded.
- **Review** is one list of what waits for a person: suggestions about how the
  project writes, source texts and translations.
- **Content** contains the documents, the languages and what the checks found.
- **Context** contains what governs the writing: the graph explorer, the terms,
  the rules, the voice profile and the content memory.
- **Settings** contains `kapi.yaml`, the assistants, the flows and where the
  context is shared.

A row of tabs at the top of the window shows which project the places are about.
Several projects can be open at a time. The first tab, **All projects**, is
always there. With it picked, Home covers the workspace:

- what is new in each project that the person has not yet seen
- every project this machine account has run kapi in, from any surface
  ([the context store and graph](../context/context-store-and-graph.md))
- the rules that apply in all of those projects

With a project picked, Home shows the counts of its files, blocks, rules and
findings and the suggestions waiting for a person. Once `kapi.yaml` declares a
target language, one line there leads to the status of the languages.

The app also has a runner and an OS-keychain credential vault. The runner
brings the project up to date in the same place the CLI does, locally or on the
server.

The app depends only on the framework and `host`. It links neither Cobra nor
the `cli` module, and no package from the platform layer. `make audit-modules`
verifies this by inspecting the transitive package list of the entire desktop
module.

## Context {#context}

Everything the desktop does is also available from the CLI. The desktop adds
easier ways to do it:

- the whole resolved voice profile on one page, instead of a YAML file to read
- a map of where each collection is governed, instead of a `kapi.yaml` to trace
- a form generated from a tool's JSON Schema, instead of a flag on a command
- a progress view, instead of a log tail
- a place to paste an API key that is not shell history

None of this needs a second implementation. `host` is cobra-free. Command
threading uses the `host.Command` interface. `*cobra.Command` satisfies it
natively, and `host.EnvCommand` satisfies it for embedded runs. So the desktop
calls the same functions as the CLI, with a different caller.

The module boundary comes from the opposite direction. Wails brings a large
native toolchain, and the CLI must never depend on it. So the desktop is its
own Go module, and a check verifies the boundary.

## Decision {#decision}

### Stack and module boundary {#stack-and-module-boundary}

- **Backend**: Go. Wails v3 generates TypeScript bindings from the exported
  service methods.
- **Frontend**: React 19, Vite, Tailwind CSS 4, shadcn-based primitives.
- **License**: Apache-2.0, the same as the framework.

The module depends on the framework, `host` and Wails, and on no package from
the platform layer. The licence boundary has no exception. A type that both
the desktop and the platform need goes below the line, in the framework or in
`host`.

[The Kapi Desktop note](/contribute/implementation/surfaces/kapi-desktop#module-layout)
describes the module's directory layout.

`make audit-modules` builds the desktop with `GOWORK=off` and checks its
manifest and checksums. It inspects the dependencies of every package,
including the Wails entry point. The desktop uses the host runtime and the
framework. A dependency on Cobra, the CLI module or a platform module fails
the import check.

### One bound service for many open projects {#one-bound-service-many-open-projects}

`backend.App` is the single Wails service. The frontend calls its exported
methods. There is no second RPC layer and no hand-written binding code. The
service splits its concerns across files:

- project lifecycle and status
- the project's coordinate points
- the context graph and the voice profile per point
- governance edits on `kapi.yaml`
- flow CRUD, the runner, and the catch-up loop, local or remote
- checks, the review queue and inspection
- content memory, terms, media and outputs
- the sample project
- plugins, credentials and model detection
- locales and settings
- the workspace home and its watcher, and the file watcher
- the in-app updater

Projects open as **tabs**. Every project-scoped method takes a `tabID`, so
the backend tracks the set of open projects. Each tab has its own loaded
project manifest, project context and resolved stores. Closing a tab releases them. A
file watcher refreshes the tab when `kapi.yaml` changes, also through
the CLI or git.

The desktop host owns the project database handles and closes them when the
service shuts down. Each run, plan and review queue request
borrows those handles and the desktop registries. Each operation has its own
source locale, encoding and parse cache. So two open tabs can derive reports
at the same time with different `kapi.yaml` settings.

### Edits as change sets {#every-edit-is-a-change-set}

The desktop changes content only through the change service
([the change contract](../engine/the-change-contract.md)). Four bindings
expose the contract: `Read`, `Apply`, `Describe` and `History`. Each takes and
returns the contract's JSON as a string, and the frontend types it with
`@neokapi/contract-types`. The bindings use a string because an operation is
a union that marshals itself. A model that Wails generated from the Go struct
would describe the struct's fields instead. The backend builds the service
for the tab's project with `desktop` as the origin. So the commit check runs
on every edit, and the block history records it. The backend sends every
change set as the person at the keyboard.

A surface that changes content reads the block it shows through `Read`. It
then sends what the person does, with the revision it read:

- The Review page edits a translation, or the wording of a source row, in the
  inline-code editor. Each code appears as a chip, and the person types beside
  it. The text goes back in the placeholder form the read showed, so a code
  the edit kept is the same code the edition has. A plural or select is edited
  one branch at a time, each branch in the same inline-code editor (inside
  `PluralTargetEditor` for a plural). Every code therefore keeps its id,
  whatever it displays. Each changed branch is a `set_content` addressed by
  the path the read lists. Accepting an AI proposal sends the same
  `set_content`.
- Approve and Reject send `decide` with the outcome `establish` or `reject`.
  Reject includes the reviewer's note on the change set. A withheld draft,
  which reads as `absent`, is decided as `absent`. To approve the clean blocks
  of a view, the app reads each block as it approves it and runs its checks
  again. If a block's text differs from what its row lists, or a check fails
  on it, the batch stops and the app updates that row.
- When a finding's rule specifies a replacement, the finding includes its fix:
  the `replace_text` that `kapi check` reports. The Checks panel sends it
  unchanged. A finding whose words contain an inline code has no fix.
- The document view puts a clicked block in focus. It edits the block's
  source or a translation under the document
  ([the visual editor data model](visual-editor.md)). A translation is edited
  with its own plurals and codes, which the read lists beside the block.

If the content changed after the surface read it, the change service rejects
the change and returns the current edition. The surface shows that text under
"Changed since you opened it". It prompts the person before it sends the change
again, with the editor's current content, over that text.

If an applicable rule fails on the wording a person saves, the change service
rejects the change as `gate_failed` and returns the findings. The editor shows
them under "This wording fails a project rule", with the button "Save anyway".
Save anyway sends the rejected change set again under `gate: report`. The edit
lands with its findings, and its record lists them as overridden
([the change contract](../engine/the-change-contract.md)). If the person
changes the wording, the prompt closes, and the next save is checked again.
An override therefore only ever includes findings the person saw. The desktop
sends every change set as the person at the keyboard, and the change service
rejects `gate: report` from an agent.

A change set for one translation is read and written in that translation's
language, as `kapi apply` does. A PO catalog that contains its translation is
edited in place. The French of a catalog whose collection specifies a target
lands in the target's file (`po/fr.po`), never in the source catalog. When a
check's fix is sent again, it finds its words by the text the finding quotes.
The app shows the fix only while those words are plain text in the current text.
The Review page lists the edition's recorded changes under its provenance,
read from the block history through `History`. The provenance shows the
person or the agent whose recorded change produced the current text.

### Home for all projects {#the-app-opens-on-the-workspace}

With **All projects** picked, Home covers the workspace. It uses the overview
shape of the page patterns guide (`packages/ui/docs/page-patterns.md`): lists
of rows that each lead to one place. It contains:

- **Needs you**, a row for each project where suggestions wait
- **What changed**, the newest sessions of the log across the projects
- **Projects**, at the side
- **Applies in every project**, under the projects, shown only while the
  workspace has a rule
- **Get started**, which comes first on an empty workspace

The header shows the last segment of the workspace directory, with the full
path in the tooltip.

**Needs you** shows where something waits for the person. The number of a
project is the number Review shows for its suggestions. Home does
not count the translations that wait, because that means reading the files of
every project; a project's own Home counts them. A click opens the project's tab
in Review, on the suggestions.

`host.App.ContextStandings` returns the numbers from one read of the log for
all registered projects. A project whose store this build cannot open, because a
newer kapi wrote it or it cannot be read, keeps its row and gives the reason.
The other projects are listed as usual.

**What changed** and [Activity](#the-feed-of-recorded-context-operations) draw the same answer
(`ContextFeed`), so a session has the same actor, time and state in both. Home
shows each rule of a session once, in the state it is in now.
[The Kapi Desktop note](/contribute/implementation/surfaces/kapi-desktop#home-for-all-projects)
describes how both are read.

Each project row has an icon and one word for where its context is shared
(`ProjectSharing`, under
[Sharing and the ladder of reach](#sharing-and-the-ladder-of-reach)) and the
last activity. A wide list also shows the voice profile that governs the
project's default point. No row shows a number of rules: the number of kept
suggestions and the number of rules that apply to the files are two different
counts, and only Assistants and Sharing show the second.

Open opens the first checkout that still exists. The row's menu contains the
other checkouts, Copy path and Remove. The tooltip on the name shows the
first checkout's path. A project whose checkouts are all gone is marked, and
opens on its context alone. **Applies in every project** lists the rules applied to
the workspace (`WorkspaceRules`). Each rule shows the project it was decided
in and how it came into force. These rules are stored in the workspace's own
rule table, which every project on this machine reads.

**Get started** contains three guided tours for a first run: try the sample
and learn your way around it, decide what becomes a rule, and connect an
assistant. Each step shows a check once its tour is finished, and the card
counts the checks. Hiding the card is a setting in the desktop's own settings
(`StartHereDismissed`, through `DismissStartHere` and `RestoreStartHere`).
The sample cards are dismissed in the same way. The card therefore stays
hidden across launches until App settings restores it.

**Help**, at the bottom of the rail, opens the Help panel. The panel lists
the tours, each with **Start**, and help topics read in the app. The info
button beside a page's title opens the panel on that page's topic. Each topic
is a section of the Kapi Desktop overview in these docs. The build reads it
from its source, and it ends with a link to the same section on the website. A
tour starts only from a click: in the Help panel, in Get started, or on the
**Guide** action in a project's first steps. The webview's local storage
stores the finished tours. [In-app help](in-app-help.md) describes the
design.

The feed of every project's operations is **Activity**
([the feed](#the-feed-of-recorded-context-operations)). It opens from **All
activity**, beside **What changed**.

The Projects section reads the workspace's project registry
([the context store and graph](../context/context-store-and-graph.md)). The
registry lists every project this machine account has run kapi in, from any
surface. A project registers the first time kapi opens it. So the desktop
lists a repository set up from a terminal without any extra step. The app
also registers projects, from `OpenProject` and `NewProject`, through
`workspace.Register` and not through the project store. Opening a project to
look at it should not create the checkout's `work/store.db` inside somebody's
checkout.

A folder with no `kapi.yaml` opens too, and the app writes nothing into it. The
backend stores a proposed `kapi.yaml` in memory (`host.BindDraftProject`), and
every read answers from it as it does for a project. The app writes the file
when a person first keeps a rule, connects an assistant or changes a setting,
and the project registers then. What the workspace recorded for the folder
before stays with the project.

A registration contains the project's identity, its display name, the
checkout paths where it was found on this machine, and its last-active
time. Checkouts are a list and not a single field. So two worktrees or two
clones of one repository appear as one row with two places to open it from.
A checkout whose `kapi.yaml` is gone is marked missing and kept. A folder that
disappears does not affect the project or its context, and removing the row
would delete the only record of where the checkout was. A project with no
checkout on this machine opens as a **context-only tab**. It has no `kapi.yaml`
and no files. Its terms and content memory are bound directly to the
workspace's context store as borrowed handles. Its places show the pages that
read the context alone, and Content shows a text with the reason why it is
empty.

`Workspace.Forget` deletes the project registration, the checkout records and
the context store after confirmation. The confirmation shows the database to
delete and the checkout folders to keep. Closing a tab, deleting a checkout or
resetting a sample leaves the registration and context intact.

The desktop detects changes made by the CLI and the MCP server through the
shared workspace operation log. The desktop fetches again when the log's
revision changes.
[The Kapi Desktop note](/contribute/implementation/surfaces/kapi-desktop#watching-the-workspace)
describes how it watches the revision.

### Places and pages {#the-places}

The rail lists Home, Review, Content and Context, with Help and Settings at its
foot. A place with more than one page shows them as tabs:

| Place | Its pages |
| --- | --- |
| Home | Overview |
| Review | One list, which its address can narrow to a kind |
| Content | Documents, Languages, Checks |
| Context | Explore, Terms, Rules, Voice, Content memory |
| Settings | General, Files, Assistants, Flows, Sharing |

Each page has one address, `<place>:<page>`, with a detail after it when it
opens on one thing, such as a document. A prefix marks the pages of **All
projects**. `frontend/src/lib/places.ts` declares every place and page, and the
rail, the tabs, the page view counts and the guided tours read that table. The
session file records which projects were open and not which page, so no address
is persisted.

The tabs of a project depend on what the project has. Without a target language,
Review lists suggestions alone, and Content memory is hidden. **Languages** then
shows the languages section of Settings in place. A context-only tab shows the
pages that read no checkout.

Review, Content and Context are about one project. With All projects picked,
their entries stay usable, and the page lists the projects with the request to
open one. When one project is open, the entry opens that project's place.
Settings contains the app's own settings while All projects is picked. The
formats, with the presets saved for each, are a page there, because presets
belong to the user and not to a project.

A few pages open one step in, and the tab they were opened from stays marked:
a document, the atlas under Explore, the runner, and what an assistant reads.
Activity opens from **What changed** on Home, and leads back there. A project
with no checkout on this machine opens it as its Home.

### The page of a document {#the-page-of-a-document}

One page shows a document of the project, in its original and in each language.
Documents, a finding on Checks, a suggestion and a translation in Review open it,
at the text they are about. The page draws the document as a
[passage](passages.md) and lets the person fix, edit and decide a text at its
place, each as a [change set](#every-edit-is-a-change-set).

- **An address contains the place and the way back.** It contains the document, the
  text and its edition, and the page the way back leads to. It contains no words of
  a text.
- **The counts of the other pages follow.** After a change the backend checks the
  file again and puts what it finds in the project's last run, which Home and
  Checks count from.
- **Words that are not saved are kept.** Another page, another project, closing
  the tab and closing the window each ask first. Going to another text of the
  document waits until the words are saved or dropped.

A finding on a comment, and a file with no text, open in the preview.

### Home for one project {#the-rail-and-the-overview}

A project opens on Home. A project that still needs setup, such as an empty
folder or one that matches a preset, opens there too. Its empty files list leads
to the setup page, with the setup and the preset.

Home shows what the project needs from the person and what changed in it:

- **Needs you** counts what Review lists, a row for each kind, with the
  languages of the translations. It is the `NeedsYou` block of
  `@neokapi/project-screens`, which the web client of a server draws too. The
  numbers come from the same reads as Review's list and under the same filter,
  so the two always agree. Work that is stopped until a person acts, such as a
  failed run or a missing target folder, has a row without a number.
- **What changed** lists the project's newest sessions, each opening in
  [Activity](#the-feed-of-recorded-context-operations).
- At the side are the languages with how far each is translated and approved,
  the number of files, and the findings of the last check. Each leads to the
  page that shows it. A project with no target language has no languages block.

The first steps of a new project, the plugin and sample notices and the conflicts
a person decides ([below](#conflicts)) are above these.

Opening a project runs the pass over its files that the first `kapi explain` runs
(`host.App.FirstLook`), unless it ran before. It uses no AI model and writes its
suggestions to the workspace. The files show at once, and **Needs you** shows
that the app is looking through them until the pass ends. Closing the project
cancels the pass, and it runs when the project opens again.

The first steps are done under these conditions:

| Step | Done when |
| --- | --- |
| Decide what becomes a rule | a rule is in force, or a person kept or dropped a suggestion, and nothing waits |
| Check the files | a person ran the checks on every file, `kapi check` ran with no file named, or an assistant's check of the project is recorded |
| Fix what fails | the two steps above are done, and a run since the last decision finds nothing that fails |
| Connect an assistant | an assistant is connected to the project |
| Share the rules | `kapi.yaml` connects the project to a server |

**Documents**, under Content, lists the content files, one row per file, the
files with the most findings first.

[The Kapi Desktop note](/contribute/implementation/surfaces/kapi-desktop#home-for-one-project)
describes where each region reads its data.

The checks run behind the findings count is `RunChecks` over every file in
the project manifest's target languages. **Checks**, under Content, makes the same run. A
run over fewer files leaves the count on Home unchanged. The tab keeps in
memory the last run over every file and every target language. A narrower
run, from the Checks page under the window's filter, does not replace it.
Home starts a run itself the first time it opens a tab that has none
in this session (`RunFirstChecks`), after the pass over the files has ended. That
run does not mark the step **Check the files** as done. **Run on everything**
runs the checks again. The findings count
opens the Checks page on that run (`LastProjectChecks`). So the count and the
page match until a run under a filter that leaves out files or languages.

The page lists the findings by file and shows the selected one as a
[passage](/contribute/architecture/surfaces/passages): the text around it in its
document, with the marks a check records. A finding has its address and the
revision of the text the check read. When the text has changed since, or is gone,
the page shows this. A finding on a comment in code has no place in a document's
text, so the page quotes the comment and gives its line numbers.

### Files and the point map {#content-and-the-point-map}

**Files**, under Settings, shows the project's **standing**, in
the two-axis shape that `kapi status` prints. Content is on one row and
governance on the other. The server and stream are on the identity line. Below
it, the point map lists every coordinate point `kapi.yaml` declares
([Coordinates and governance](../context/coordinates-and-governance.md)), the
collections at each point, and the voice profile that governs there. A row
opens Explore at that point. A single-point project gets one row, so
the map is never empty.

The backend resolves the declared cross product: the project's own point, and
then each profile's channels. It lists a collection at the point where it is
actually governed. A collection whose profile window has closed appears at
the point that applies to it, and not where it was written.

### Conflicts {#conflicts}

A project's Home lists any **conflicts** that `kapi status` reports, block by
block, with both wordings (`GetKeptConflicts`). There are two kinds:

- An edit that another machine made to a draft the workspace keeps. A pull
  merged it, and it could not land. The workspace has one wording and that
  edit has another.
- Wording a person kept in the workspace, where the translation's file has
  since appeared without it. The file has one wording and the workspace has
  another
  ([the context store and graph](../context/context-store-and-graph.md#the-workspace-home)).

The person keeps either side or writes a new wording. Each choice that writes
is a `set_content` sent through `Apply` with the revision the conflict shows.
If the block moved in the meantime, the service rejects it as stale and the
app shows it again. Keeping the workspace's wording is recorded as the
person's decision. For a translation whose file exists, the app releases the
workspace's copy once the file contains the chosen wording
(`ReleaseKeptWording`).

A third kind is a version of a document in a KPZ in the project that was
written from an older version than the current document. An example is a
`.kpz` replaced on disk while its cache contained unpacked edits
([the change contract](../engine/the-change-contract.md#homes)). At first it
lists no blocks. The person can do one of two things:

- Rebase it (`RebaseKeptDocument`). This applies its changes to the document
  through the change service and lists each block that both versions
  changed. Those blocks are decided as described above.
- Discard it (`DiscardKeptDocument`). This keeps the document as it is.

If the change service rejects a rebase, because of a stale block or a failing
gate, the app shows the reason and settles nothing.

The workspace home lists the same kind of conflict for every `.kpz` on this
machine whose working cache contains edits, inside a project or outside all
projects (`GetWorkspaceDocumentConflicts`). The caches belong to the user.
There is one per `.kpz`, keyed by its absolute path, which their metadata
records. So the list needs no open project, and each document is identified
by that path. Rebasing, discarding and deciding a block
(`RebaseWorkspaceDocument`, `DiscardWorkspaceDocument`,
`ApplyWorkspaceDocument`) go through the change service of the project that
contains the `.kpz`, or of its directory when no project contains it.

### Pages that read the context {#the-context-hub}

Five pages under Context read the project's stores and its graph: Explore,
Terms, Rules, Voice and Content memory. Suggestions, Activity, Assistants and
Sharing read the same context from Review, Home and Settings.
[The Kapi Desktop note](/contribute/implementation/surfaces/kapi-desktop#pages-that-read-the-context)
describes what each shows and the bound calls that return its data.

A page that does the work of a command shows that command at the end of the row
of tabs, where a click copies it: `kapi rules`, `kapi context atlas`,
`kapi context log`, `kapi context sync` and `kapi connect`.

The voice page resolves every point `kapi.yaml` declares twice: as
declared, and at the governance instant. If a binding's window excluded the
instant, the page draws it as a skipped rung, with its boundary date and
the binding that applies instead.

The terms and memory pages are for browsing and auditing. The CLI moves store
contents in and out as files (`kapi memory`, `kapi terms`). So the desktop has
no import or export control, and `scripts/check-desktop-interchange.sh`
prevents one from being added again.

### Exploring the context {#exploring-the-context}

Explore starts with a map of the project's files and a search over the graph,
through `@neokapi/context-explorer`. **Open the atlas** leads one step in, to the
context on its axes and over time. A context-only tab has no files to map, so
its Explore is the atlas.

The atlas loads the project once per visit through `ProjectContextAtlas`. This
call returns the `kapi context atlas --json` document
([the atlas contract](../../implementation/context/context-atlas.md)): the
axes, every record with its full status history, and the dated events. For a
tab with a checkout, the document includes the content cells. For a
context-only tab, the document is built from the log and the stores only. The
frontend draws every view from that one document. Moving the window, the
columns or the snapshot therefore makes no backend call.

`@neokapi/context-atlas` contains the views and a React-free model beside
them. The model implements:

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
country. It drills down from the world to the project's own places. It
filters to the records at every place that overlaps the selected one, with the
same overlap rule as the engine.
[The Kapi Desktop note](/contribute/implementation/surfaces/kapi-desktop#explore-map)
describes the map's framing, fill and list rules.

### Feed of recorded context operations {#the-feed-of-recorded-context-operations}

The app is designed to stay open beside an agent that is working. The agent
runs in another process, through the CLI or its MCP server. It records what
it learns as context operations in this machine account's workspace log
([Context operations](../context/context-operations.md)). The desktop reads
that log and shows it in four places:

- as each project's questions under Review
- as the sessions on its Assistants page
- in its Activity, which opens from **What changed** on Home
- in the Activity of all projects, which is the same feed read with no project
  key

The feed groups operations by session. An agent session is the session id on
its operations, so one run is one card, however long it lasts. A person at a
terminal and a tool record no session. Their operations are grouped by actor
and local day, which is the span a person recognises as their own work. Each
card shows the counts for a finished session in one line: suggestions,
corrections, kept and dropped. It shows "still working" until nothing has been
added for two minutes.

Each operation shows:

- its kind
- its actor, with the machine an agent ran on
- the rule or wording it is about
- its status (`suggested`, `established`, `contested`, `withdrawn`, `dropped`
  or `reset`). A contested entry reads "Contested by #n"
- its evidence: the file, the block and the quotation

For anything waiting for a decision, the evidence is on the card and not
behind a disclosure, so reviewers can assess the supporting text.

**Decisions go through the host API only.** The actions are keep, keep with
an edit, drop a suggestion or an established rule, widen, and reset the
context to before a session. The backend's `KeepContextSuggestion`,
`DropContextSuggestion`, `WidenContextRule` and `ResetContext` perform them,
and call `host.App.KeepContextOperation` and the host's other context
operations. A reset needs confirmation first. `ContextResetScope` lists what
the reset would set aside, and the rules among it, without recording anything.

The host owns the policy about who may do what. The desktop re-implements none
of it. The actor is `contextop.Actor{Kind: ActorPerson}` with no name, because
the app has no account and the person at the keyboard is the one acting.
Reading uses `contextop.Ledger` over the workspace. The host's reads resolve a
project from a `kapi.yaml` path, and the home screen spans projects, some of which
have no checkout on this machine. A project with no readable checkout can be
read here but not decided on, and the card states this.

Widening requires confirmation. For workspace scope, the preview lists the
affected projects. When an axis restriction is removed, it lists the newly
covered points of `kapi.yaml`. The preview states that affected content has not been
counted, because the backend does not provide that count.

The keys are the same as in the review session, so the two decision surfaces
work the same way. `j`/`k` and the arrows move between suggestions, `a`
keeps, `r` drops and `e` opens the edit. A field with focus keeps its own
keys. A contested suggestion can be dropped at once. It can be kept only after
a person drops the other side. The workspace watcher keeps the feed current,
so a suggestion recorded elsewhere appears within a second. The previous
result stays mounted while the app fetches again. This keeps the scroll
position and a half-typed edit when an agent records something in the
middle of it.

### Review {#review}

Review is one list of everything in a project that waits for a person, beside a
pane with the open item. The list, its filters and the bar with the actions are
`ReviewView` and `DecisionBar` of `@neokapi/project-screens`, which the web
client of a server draws too. So a kind of item has the same name, icon, answers
and keys in both.

| Kind | Waits when | Answers |
| --- | --- | --- |
| Suggestion | an assistant or a teammate recorded it and nobody has decided | Keep, Not a rule, Later |
| Source text | the project's `translate_after` blocks its translations | Approve, Edit, Later |
| Translation | nobody has approved the current text | Approve, Reject, Edit, Later |

- **One order.** The suggestions come first, then the source texts, then the
  translations language by language, the ones with findings first. `kapi status
  --review` lists the texts in the same order.
- **A person narrows the list and is in one place.** The filters are the kind, one
  language, the translations with findings, and one collection. An address can
  contain a kind (`review:suggestions`, `review:source`, `review:translations`),
  and a ship-gate cell or a run opens the list on its collection and language.
- **A decision is about the words on screen.** Approve and Reject send the
  revision of the text as the pane shows it, and of the original beside it. When
  the files contain another of either by then, nothing is recorded. The pane shows
  the text as it is now, and the person decides again. When the original
  changed, the pane also shows the new original.
- **After an answer the next item is open.** Later records nothing. The item
  comes back when the person opens Review again.
- **The way back is kept.** The filters and the item stay while the app runs, so
  the [document](#the-page-of-a-document) opened from an item leads back to it.
- **Approving many needs a confirmation.** *Approve all that pass* is there when
  the list shows translations alone. It takes the ones without findings, shows
  how many it approves and how many stay, and checks each again as it approves
  it. It leaves out a translation whose original has changed since it was made, and
  shows how many of those there are.

A text is shown in its document, as a [passage](passages.md), with what the
checks found and what was approved before for the same words. When a server
stores the project's decisions, Review links to the project's Review there and
shows no count of what waits on it.

A tab with no checkout on this machine has no source in which to count uses and
no texts. Its Review shows the digest instead (`host.App.ContextDigest`, the
call that `kapi context review` lists): the conflicts, the suggestions by
theme, the established rules and the drift, without the decisions. Rules
already established are dropped and widened from Activity.

### Suggestions in Review {#decide}

A suggestion about how the project writes is one question. Another page can open
Review at one of them (`conflict:<id>` or `suggested:<id>`, matched against a
question's own id or the id of one of its sides). Deciding there is for
discovery and never blocks work. Agents and checks receive a suggestion from the
moment it is recorded, and checks keep reporting a suggestion that nobody
answers.

`RulesDecideView` returns the questions that `kapi rules` prints
(`host.App.DecideRules`). The terminal and the desktop therefore show the same
questions in the same order:

| Suggestion | The question and its options |
| --- | --- |
| A name | "Which spelling should the project use?": each form with the blocks and files of the project's source that use it, most used first, and **Other…** for a form the person types |
| A word, a note or a content-memory pair | "Keep this as a rule?", with no options |
| A disagreement | "Which one applies?" (or "Which spelling should the project use?" for two names): one option per side, each with who suggested it, its blocks and files, and the effect of keeping it |

Below the options, a line states the effect of keeping the selected one:
the blocks a check would then report, and where the rule applies ("If you keep
"KapiMart": no block uses the other 2 forms. Applies to Website."). For a form
typed under **Other…**, `RulesDecideConsequence` counts the effect over the
blocks the last read counted.

A question about an English word also shows the other forms of that word, each
with the form that replaces it ("Also: clients → guests"). A form is kept with
the rule unless the person takes it out, and the effect is counted with the
forms that are left. The [terms decision](../context/terms.md) describes which
forms are offered and what a rule keeps.

Below that, the page shows the content the answer is about, each place as
a [passage](passages.md) of its document with the words marked. **What becomes a
finding** steps through the blocks a check would report once the selected option
is kept. An option that turns nothing into a finding shows **Where it was seen**:
the sentence that led to the suggestion. **Open the document** opens the
[document](#the-page-of-a-document) at the text, and **Back to Review**
returns to the same question. When the place of a suggestion is not known, the
page shows the text that was quoted, the name of the file and the reason. The
last line shows who filed the suggestion.

**Keep** (`a`), **Not a rule** (`r`) and **Later** (`l`) answer the question.
The option numbers select an option. `DecideRule` records the answer, with the
selected form and the other forms that are left, through `host.App.DecideRule`. It makes the same calls that
`kapi rules` makes for the same answers:

- Keep calls `DecideContextReview`, with the suggestion kept in the selected
  form, or with the selected side chosen.
- Not a rule drops the suggestion, or every side of a disagreement.
- Later records nothing and leaves the suggestion waiting.

The first keep writes the `kapi.yaml` of a folder opened without one.

[The Kapi Desktop note](/contribute/implementation/surfaces/kapi-desktop#decide-counting)
describes how the counts are cached between answers.

"Since you last looked" is a marker per project in this machine account's kapi
config (`context-digest.json` under the config root). It is never stored in
the log. Review
moves the marker once it lists a suggestion. Activity moves it when it opens,
because it lists every operation.

### Sharing and the ladder of reach {#sharing-and-the-ladder-of-reach}

**Sharing**, under Settings, shows how widely a project's context is shared, as two rungs: on
this machine, and a managed server. The current rung is marked. The project
rows on the home show the same value as one word.

`ShareView` reads the page from `kapi.yaml` and the last sync. It returns:

- the context backend `kapi.yaml` resolves to
- the rule count
- whether an installed plugin serves a project on a server
- whether a sign-in on this machine refers to that server

The backend comes from `host.ResolveContextBackend`. It returns the kind
(`local`, or `server` when `kapi.yaml` has a `server:` block), where it keeps
the context, and whether the server binding determined it. The page marks the
second rung when the kind is `server`, and the first otherwise.
`ContextSyncStatus` returns how far apart this machine and the server were at
the last sync, without contacting the server. A tab with no readable checkout
on this machine is on the first rung. So is a `kapi.yaml` that its check
rejects, such as one with a `context:` block, and the rung shows that message
beside it.

The first rung is the workspace itself
([the context store and graph](../context/context-store-and-graph.md)). Every
clone and worktree of the project on this machine reads the same context
store. The second rung is the server project connected by `server.url`.
Until `kapi.yaml` declares one, the rung shows the command that connects the
project, `kapi init --server`, which needs the server's plugin. Once
`kapi.yaml` declares a server, the rung shows where it points
([the project model](../context/project-model.md#converging-somewhere-else)).
For a shared project, the rung also shows the rule count, the last sync,
the counts to push and to pull, and **Sync now**.

**Sync now** makes one `host.App.SyncProjectContext` call, the same call
`kapi context sync` makes: pull and merge, push, and rewrite the rules files.
Credentials stay out of `kapi.yaml`. The host reads the sign-in stored on the
machine. When the server cannot be reached, the app shows the host's error
unchanged, and nothing changes on this machine. A sync that merged anything
emits `workspace:changed`, so the home fetches again.

### Connecting an assistant {#connecting-an-assistant}

The Assistants section has one row for each assistant that `kapi connect`
supports (Claude Code, Cursor, VS Code, Codex, Agent skills) and one for
Claude Desktop. `AssistantsView` reads the rows through
`host.App.ConnectHosts` with `HostsOnly`. This is a dry run over each
assistant's own files. It plans no rules files, resolves no context and opens
no store, so the page can be read on every workspace change.

An assistant is connected when each of its files is in place and the project has
its rules files (`host.HasRulesFiles`). When a file is kapi's own as an older
release wrote it, or for other settings of the project, the assistant is
**outdated** (`host.ConnectHost.State`). It still counts as connected
everywhere, its row has the button **Update**, and Home and `kapi explain` show
one hint to run `kapi connect`. If the files are in place and the rules files are
missing, the row reads "Not connected: rules files missing" and has the button
**Connect**. The Claude Code row
reports the plugin's check as on or pending. While it is pending, the row shows
the two commands that `host.ClaudePluginCommands` returns. `ConnectAssistant`
runs `ConnectHosts` for one assistant, as `kapi connect <assistant>` does.
Before that, the desktop writes the `kapi.yaml` of a folder opened without one.
So it writes the same files as the CLI: the rules files, the assistant's MCP
entry and its skill.

Claude Desktop reads one user-level file, `claude_desktop_config.json`, in its
application-support directory. The host layer writes only inside a project,
so the desktop backend writes that entry, through `ConnectAgentHost`. After
the person confirms, it adds a `kapi` server entry with the absolute path of
the `kapi` binary and `kapi.yaml`. It keeps every other key in the file.

Below the assistants, the page lists the newest sessions of the project's feed
([below](#the-feed-of-recorded-context-operations)) with their counts. The app
reads the assistants and the sessions separately, so a failure in one still
leaves the other on the page. A session opens **Activity** on it.

**Show what it reads**, in the page header, opens two tabs. The first shows
the rules files ([Context retrieval](../context/retrieval.md#rules-files)) as
kapi would write them. `RulesFiles` reads through a read-only planner in
`host`. The planner resolves the sections that `WriteRulesFiles` writes and
writes nothing, so opening the tab changes no file. **Write them now** calls
`host.App.WriteRulesFiles`. The second tab is the brief for one file,
described with
[the pages that read the context](/contribute/implementation/surfaces/kapi-desktop#pages-that-read-the-context).
A context-only tab has no checkout to write into, so it shows no assistants
and keeps the sessions.

### Governance editing {#governance-editing}

**General**, under Settings, edits governance. It contains the voice profile
bound as `defaults.voice`, the declared axes of the project's default point,
the default flow, and the paths a content scan skips. The collection editor
sets a collection's channel and the axes it declares there. A collection row
shows the point it resolves to.

One function rejects the structural axes. `product` and `channel` are derived
from a collection's channel. The setter therefore calls
`project.DeclarableAxis`, and the desktop returns the same error as the CLI.
The editor cannot offer an axis that `kapi apply` would reject, or word the
rejection differently
([Coordinates and governance](../context/coordinates-and-governance.md)).

### Block cache sync {#the-block-cache-follows-the-files}

The app reads a project through the block cache in the checkout's `work/`.
Building the cache is local work that calls no provider. So the app keeps it
current without any step from a person. `SyncProjectStore` compares the
resolved source files with their extract-time stamps (`DetectStoreDrift`). It
runs the shared `ExtractToProjectStore` path only when the cache is missing,
was written by another kapi version, or differs from the files. The frontend
calls it when a project tab becomes active and after the file watcher reports
a change. It returns without extracting while a run has the project, because
`kapi up` extracts before each pass.

**Languages**, under Content, contains the hero: the button that runs the project,
labelled with the work, and **Plan…**. Both appear only while the saved
`kapi.yaml` declares a target language. `declaresTargetLanguages` in
`frontend/src/lib/languages.ts` makes this check. Review also uses it to
determine whether it lists translations. On a project without a target
language, the runner shows no view of a run to the ship gates either.

The app shows the cache only through its effect. While the cache catches
up, the hero reads "Reading the project's files…". A failed read appears as an
error with its cause. Below the hero's verb, three counts separate the run's
work from a person's work:

- blocks to translate
- translations waiting for review, which open Review
- withheld collection languages, each listed with the reason
  (`convergence.LocaleCoverage`: a ship-gate shortfall, stale or rejected
  wording, a failing check, an unchecked term)

A manual read of every file stays under the collections' Advanced actions.

### Local or remote runs {#runs-go-through-the-up-venue}

The run button under Languages calls `host.App.RunUpDispatch`. It uses
`host.App.ResolveUpVenue` to resolve where the run executes: locally, or on
the server that `kapi.yaml` binds. The CLI and the MCP `up` tool
take the same route. So a project bound to a server runs there from every
surface, and the server keeps the state that a team reviews.

Live progress still works through the dispatch. The remote route reads the
plumbing's NDJSON line by line as it arrives. It folds framing records into
the result and passes the run's own events to the run view. The same fold
reads a buffered document and a streamed one. The shared engine discovers
plugins once. A run resolves where it runs through the same plugin host as the
tab. The host resolves target languages from the defaults in `kapi.yaml`, collections
and content items. A project with no target languages reconciles its source.
The desktop and CLI use the same host check to determine whether a flow needs
a provider choice. The check applies each locale's tool presets and inspects
the requirements of the configured steps.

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
  caption="A run is one call in and a stream of events out. The backend buffers the stream, so a reloaded window replays the run."
/>

The runner allows one active run across the open tabs. Each event and each
retained trace list includes the ID of the tab that owns it. A reloaded window
can replay the buffered events. Consecutive metric snapshots share one buffer
entry. Each tab keeps its own last run error until a run in that tab
succeeds.

Cancellation checks the tab ID and signals the active run. The call returns
after the worker publishes its final event and releases the runner. A new run
can then start. The runner prompts for a target language only when the flow
produces one.

### Tools in the flow editor and flows in the runner {#tools-are-described-in-the-flow-editor-flows-run-through-the-runner}

The flow editor's tool palette and step panel describe each registry tool:
what it does, its schema, what it consumes and produces, and the command that
runs it (`kapi exec <tool>`, copied from the step's terminal icon). Tools run
through the CLI and through flows. The desktop runs no tool on its own. A
third path would have to solve project isolation and AI consent again, for
little benefit.

A project's flows page lists what `kapi flows` lists for the project: the
project manifest's inline flows, then the files in its `flows_dir:` that no inline flow
shadows. A file that does not load is shown with its problem. `RunFlow`,
`GetFlow` and the preview resolve a name in the same way as `kapi run`
(`host.ResolveProjectFlow`,
[Flows and I/O binding](../engine/flows-and-io-binding.md)). The editor saves
inline flows into `kapi.yaml`. It opens a flow file read-only, because that
flow is edited in its file.

The flow editor's Run action uses the same `RunFlow` path as the collections
table and the Languages page.

The flow editor's graph edits **composition** only. Its two ends are endpoint
pickers (file, store, interchange, or none) and not draggable reader and
writer nodes. The binding is a property of the run and not of the flow
([Flows and I/O binding](../engine/flows-and-io-binding.md)).

### Sample project {#the-sample-project}

A first-run sample project is scaffolded from `backend/sample/`. It contains
a governed project manifest, and context read into the project's stores from a
`.terms.json` bundle, a voice profile and a `.memory.json` bundle. These are
the native serializations
([Content packages](../multilingual/content-packages.md)), loaded with the
same reader as the rest of the tree. Seeding bulk-loads the entries and then
rebuilds the search and fuzzy side-tables. The sample's memory therefore
supports search as well as exact lookup.

After the context import, the sample records assistant sessions and a
teammate's kept notes through the host's recording calls. Review then opens
on a disagreement, and the atlas has data on each declared axis, with no model
call. Seeding is idempotent.
[The Kapi Desktop note](/contribute/implementation/surfaces/kapi-desktop#sample-seeding)
lists what the seed records.

A scaffolded sample records the revision it was written at in
`.kapi/sample.json`. `sample.Revision` is the revision this build ships. For
an older copy that still loads, the home shows the upgrade. An older copy
whose `kapi.yaml` this build rejects is refreshed when it is opened, from Try the
sample or from the workspace home. The app keeps the old directory beside it
as `<name> (backup rN)` and scaffolds the current sample in its place. For a
sample at the current revision, and for any project that is not a sample, the
app reports the load error and leaves the directory unchanged.

### Face parity record {#three-faces-one-record}

kapi returns the same results from the CLI, over MCP and from the desktop. A
face parity suite checks all three against one recorded set of results.
`host/facetest` writes one fixture from one description and embeds one set of
expected results. Each face's own suite builds the fixture and compares its
reply. The desktop's suite does this through its backend methods. The shapes
are projections, not the faces' own structs. A known gap between two faces is
covered by a test that asserts the gap. Closing the gap therefore fails that
test.

### Shared frontend packages {#the-frontend-consumes-the-workspace-packages}

The desktop uses the monorepo's shared frontend packages and owns none of
them:

- the shadcn primitives and the preview kit from `@neokapi/ui-primitives`
  ([the visual editor data model](visual-editor.md))
- the xyflow-based `@neokapi/flow-editor`
- the graph views in `@neokapi/context-explorer`
- the atlas views in `@neokapi/context-atlas`
- the lab explorers in `@neokapi/kapi-lab`
- the contract types, reference data, status views, concept views and grid
  editor packages

All of them resolve through the single root pnpm workspace.

Its palette comes from the same place. The palette derived from the logo is
one file, `packages/ui/src/styles/kapi-colors.css`. The desktop imports it and
does not declare the values itself. That file in turn imports the semantic
tokens that define what a colour means: the judgement colours and one hue per
coordinate axis. The Storybook renders through the desktop's stylesheet, so a
story and the app use the same values. The documentation site's Infima
variables and the diagram kit's defaults are computed from that one file.
Ivory surfaces, cocoa accents and turquoise highlights follow the existing
logo. Dark mode uses warm charcoal and ochre, with dark primary-button text.
See
[Brand tokens and the documentation palette](../../implementation/repo/docs-palette.md).

The desktop also uses `@neokapi/i18n-react`
([the i18n runtime for React](i18n-runtime.md)) for its own interface
languages. The desktop's UI strings go through the same extraction and runtime
that any React application can use. The target-language catalogs are build
artefacts. They are regenerated and never written by hand.

### Configuration roots {#configuration-lives-in-two-roots}

Provider configuration and installed plugins are under the kapi config home,
shared with the CLI. `providers.json` is there, API keys are in the OS
keychain, and plugins are under `plugins/`
([the kapi CLI](kapi-cli.md)). The CLI and the desktop both read an
alternative plugin discovery root from `KAPI_PLUGINS_DIR`. Both also honour
`KAPI_PLUGINS_DIR_ONLY`, which skips the user and system roots entirely. Dev,
CI and the harness recorder use the same isolation contract.

The desktop's own preferences are in a *separate* root,
`<UserConfigDir>/kapi-desktop`, which `KAPI_DESKTOP_CONFIG_DIR` overrides. The
preferences are the theme, the interface language, hidden and custom locales
and the session's open tabs. The split is deliberate. The
CLI should not read a window preference, and resetting one root should not
affect the other.

The answer to the question about usage data is in the shared configuration file,
because one answer counts for the CLI and the desktop. The frontend reports an
event to the Go backend, which sends it with the package that the CLI uses
(`host/telemetry`). The backend counts each action of a person when the frontend
calls the method for it. A method that changes something is either in the list of
actions or in a list of exceptions with a reason, and a test compares both lists
with the methods. For Home, a project's Home and a document, the frontend also
reports the position of each click in the window. The backend adds a fixed
address for the screen, keeps the clicks in memory after a yes, and sends them in
groups. On a scrolled page, the position is that in the window, not that in the
document. No analytics library runs in the window.

### Reuse of framework primitives {#it-reuses-framework-primitives-rather-than-re-deriving-them}

Tool listings come from the same registry the CLI reads. Each tool's schema
form is generated from its JSON Schema
([the tool system](../engine/tool-system.md)). A new tool therefore appears in
the desktop with no desktop change beyond registration. Formats, plugins,
providers, block stores, the context graph and the executor also come from the
framework, and the desktop uses them directly without copies. A project that
declares a different block store opens without a change in the desktop.
Resolution goes through the `BlockStore` interface in the project
machinery.

The differences from the CLI are in presentation only: dynamic forms, event
streaming, live progress and tabbed state. The desktop has no fork of
framework behaviour.

### Distribution {#distribution}

The release workflow builds the desktop on a platform matrix. The matrix
covers macOS, Windows and Linux, on both common architectures where the
toolchain allows it. macOS ships as a Homebrew cask from the tap. Windows and
Linux ship as archives attached to the GitHub release. A signed appcast feeds
the in-app updater, so an installed desktop can update itself without the
package manager.

## Consequences {#consequences}

- The desktop uses every framework capability through `host`. It can
  therefore differ from the CLI only in presentation, and the face parity
  record detects differences in the results themselves.
- Wails and the native toolchain stay out of the CLI module. The CLI stays
  cross-compilable and small.
- The cobra-free and platform-free checks are automatic. A reintroduced `cli`
  or platform import fails `make audit-modules` without depending on review.
- A project bound to a server runs there from the desktop, as
  it does from the CLI. The team's state therefore has one home.
- The desktop writes the agent wiring and the rules files through the same
  host calls as the CLI. A project shared or
  connected from the desktop is therefore the same project that
  `kapi context sync` and `kapi init` read.
- Tabs support several open projects. Each project-scoped method requires a
  `tabID` to route operations to the correct project.
- `kapi.yaml` project manifests stay shareable workflow documents: open, edit, save,
  commit. No hidden state is stored with `kapi.yaml`. A governance edit made in
  the desktop is an edit of `kapi.yaml` that `git diff` shows.
- Any new tool, format or provider registered in the framework appears in the
  desktop with no backend change.
- The app lists projects registered by any local kapi surface and checks for
  updates with one indexed query per second.
- Every desktop edit passes the commit check and lands in the project's block
  history with the desktop as its origin. If a change was made elsewhere after
  the desktop read the content, the app shows it to the person before anything
  overwrites it.

## Related {#related}

- [The framework and its modules](../foundations/framework-and-modules.md): the module isolation contract and the license boundary
- [The processing engine](../engine/processing-engine.md): the executor and its trace events
- [The tool system](../engine/tool-system.md): the registry and schemas the forms are generated from
- [Flows and I/O binding](../engine/flows-and-io-binding.md): why the graph's ends are endpoint pickers
- [The plugin system](../engine/plugin-system.md): the plugin manager's model
- [The change contract](../engine/the-change-contract.md): the change sets that every desktop edit and decision uses
- [The project model](../context/project-model.md): `kapi.yaml` and the `.kapi/` sources a tab loads
- [The context store and graph](../context/context-store-and-graph.md): the workspace the home screen reads and the operation log it follows
- [Context operations](../context/context-operations.md): the operations the feed shows and the policy behind its decisions
- [Coordinates and governance](../context/coordinates-and-governance.md): the coordinate points the home maps and the axes the settings edit
- [Block state and the decision record](../context/block-state-and-decisions.md): what the review queue records
- [Context retrieval](../context/retrieval.md): the guide the explorer renders
- [Voice profiles](../context/voice-profiles.md): the profile the Voice page resolves and edits
- [The kapi CLI](kapi-cli.md): the shared credential store and config home
- [Agent surfaces](agent-surfaces.md): the MCP surface that the parity record also covers
- [The i18n runtime for React](i18n-runtime.md): the runtime the desktop's own interface uses
- [The visual editor data model](visual-editor.md): the preview kit the desktop hosts
- [The review model](context-centric-review.md): the model the queue's detail pane and the document view render
- [Kapi Desktop overview](/kapi/desktop/overview): the user-facing guide

## Implementation notes {#implementation-notes}

- [Kapi Desktop: implementation](../../implementation/surfaces/kapi-desktop.md): module layout, what Home reads, page addresses, the Overview regions, the pages that read the context, the map, the sample seed
- [Brand tokens and the documentation palette](../../implementation/repo/docs-palette.md): the palette the desktop imports
- [Markdown in the UI](../../implementation/repo/markdown-in-ui.md): the typeset primitive for markdown-bearing metadata
