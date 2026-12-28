---
id: project-screen-bindings
sidebar_position: 11
title: "Project screen bindings"
description: "How project data reaches shared React views through local bindings or a server client. Where to change a response and test it across Go and TypeScript."
keywords: [ProjectScreensPort, Wails, fixtures, shared components, implementation note]
architecture: ../../architecture/surfaces/shared-project-screens.md
---

# Project screen bindings

Implements [shared project screens](../../architecture/surfaces/shared-project-screens.md).

## Trace a read {#read}

Start in `packages/project-screens/src/`. The `*View` components accept
data and callbacks. The `*Screen` components in `screens.tsx` read through
`ProjectScreensPort` in `port.ts`. Choose the path that matches the host.

| Host | Entry point | Data source |
| --- | --- | --- |
| Local desktop tab | `OverviewPage`, `DocumentPage`, `ReviewPage` | The page reads through `frontend/src/hooks/useApi.ts` and passes data to the parts it draws, such as `NeedsYou` and `FilesList`. The questions in Review go through the port of `frontend/src/lib/questions.ts`. |
| Desktop preview | `VenuePreviewSheet` | `frontend/src/lib/previewPort.ts` supplies a read-only `OverviewPort` for the tab or server. |
| Web application | `NeedsYou`, `DocumentChecks`, `DecideScreen` | The application's port resolves the current project and stream, calls its API and converts replies to screen data. |
| Documentation example | `web/src/components/home/OverviewPreviewInner.tsx` | A prepared summary goes directly to `OverviewView`. |

The desktop paths above start in `apps/kapi-desktop/`. The API module
loads the generated Wails bindings. For example, a local file read reaches
`App.ReaderFile` in `backend/reader.go`. It returns ordered blocks, findings on
blocks, findings about the whole file, and the rules for its original.
`App.ReaderRules` reads the rules for a translation.
`host/screens/readerbuild.go` places findings and computes their keys.
The verdict can be `passed`, `failed` or `did_not_run`.

### Preview the server's copy {#preview}

`previewSource` selects the server when the sharing view has a server
host and a matching sign-in. Otherwise the preview reads the local tab.
Neither port exposes a fix or a rule decision.

The remote port calls `App.VenuePreview` in `backend/venue_preview.go`.
`host/venue/client/screens.go` reads the [server routes](../server/server-wire.md#read-views).
The port identifies a document by its path. The server finds the item with that
path, or the item whose content came from that file. A passage is the
fifth part of `VenuePreview`: its item is the request as JSON, and its response
is what the `Passage` binding returns. A rejected server read becomes a
`PreviewRefusalError`. The port does not replace that response with a local
file.

A document opens in the sheet as `DocumentView` with `DocumentChecks` in its
panel. It has no `fixes` and no `renderPlace`, so nothing on it writes. An error
with an `action` takes the place of the document. The view shows any other
failed read in place, with a control to try again.

### Show the queue of decisions {#queue}

`ReviewView` draws the list, the filters and the keys of
[Review](../../architecture/surfaces/shared-project-screens.md#answers). It reads
nothing: the host passes the entries and the counts, and draws the open entry in
`detail`. `queue.ts` defines the shapes, the key of an entry and the order of the
kinds. `DecisionBar` lays out the buttons of a pane, and `QuestionScreen` sends
the answer to one question through the port. The web application's route is
`routes/workspace/review.tsx`, and `review-address.ts` beside it writes and reads
the address of an entry.

### Count apart from the questions {#counts}

A port with `decideCounts` returns questions marked `uncounted` from
`decideView`. The screen requests the counts once the questions are there, and
`withCounts` in `counts.ts` adds them to the questions by key and position. The
signal ends the read when the screen closes or reads its questions again. The
counts of an earlier read stay on screen until the next ones are there. The
web application's port has this second read, since its server
[counts over a stream](../server/server-wire.md#decide-counts). A local project
is counted before its questions are shown.

## Keep reads and actions in scope {#scope}

Keep a port stable while it represents the same data source. `PortScope`
remounts its children when the host replaces the port. `DocumentChecks` also
keys its content by path. An optional `subscribe` callback signals a new
Overview, Reader or Decide read. The kept rules view listens for Decide
changes.

`usePortRead` has one read in flight at a time. However many changes the port
signals during a read, one more read follows it, so a project that changes
often does not start reads that overlap. The hook ignores a response for an
earlier path or port, and one to a read that started before the person recorded
an answer on the screen. It unsubscribes on cleanup.

The desktop's own page of a document is described in
[Kapi Desktop](kapi-desktop.md#document-page).

The web application opens the target `reader` on its document page, which draws
`DocumentView`. Its panel has two tabs: `TextContext`, what is recorded about
the text at the place, and `DocumentChecks`. `DocumentChecks` lists each finding
once with the number of its places, and leads to the next place after the one
the page is at. The host's `useDocumentFixes` sends the `fix` of a mark, or
every `fix` of the file, to the [two routes](passages.md#a-stream) that write and
propose a change set. Which one depends on the member's permissions.

`useDocumentText` sends edits and decisions for the text at the place.
`DocumentView` calls its `renderPlace` for what to draw there: the shared editor
in place of the text, or the acts beneath it. The hook sends change sets through
a `DocumentTextPort`, whose `rights` apply to one text at a time. The page calls
`unsaved` before it goes to another text or address, and `hold` makes the editor
show that its text is not saved. After a save the editor shows the saved
wording until the page has read the passage at its new revision.

A navigation host implements `navigate` and can restrict destinations
through `canNavigate`. Without the restriction, `opens` accepts every
target. The desktop preview accepts only `overview`, `reader`, `rules`
and `kept`.

## Show an item in its document {#passages}

`DecideView` draws the addresses in a response with `PassagePlaces`
(`@neokapi/ui-primitives/passage`), which reads one place at a time through the
port's `passage`. A port rejects with `PassageRefused` when the place is gone,
and the view then shows this. `PassageAt` reads again when it is given another
function, so a host changes the function when the content does: `useTabPassages`
on the desktop, `useStreamPassages` in the web application. Decide requests no
marks. A checkout gathers marks by checking the whole file, and the question is
about the words alone.

The words of an address are content. The web application sends them in the body
of a request and never in an address, because servers, analytics and error reports
record addresses. `data-sensitive` on the view marks the text that a session
recording masks. The shared dialog, sheet, popover, tooltip, menu and select
have the mark themselves, because the browser draws them outside the view.

## Change a response {#change-an-answer}

For example, to add evidence to a question in Decide, start with
`host/screens/screentypes/decide.go` and the conversion in
`host/screens/decide.go`. Check each producer of that reply and the
corresponding TypeScript declaration in `packages/project-screens/src/types.ts`.
Screen types are maintained by hand. They reuse generated types such as
`Run` and `Anchor` from `@neokapi/contract-types`.

The contract tests use the same JSON files in
`packages/project-screens/fixtures/`.

1. Run `go test -tags fts5 ./host/screens -run TestFixtures`. The test
   compares Go output with each committed reply. For an intentional
   change, set `KAPI_UPDATE_GOLDEN=1` for that command and review the diff.
2. From `packages/project-screens`, run `vp check` and `vp test run`.
   `src/fixtures.ts` checks the types. `src/__tests__/fixtures.test.ts`
   checks values the views use. `screens.test.tsx` covers reads and actions.
3. Check the application binding separately. A fixture cannot verify
   which project a host selects or which actions it authorizes.

## Related components {#related-components}

Several other packages render project data. Each has its own input.

| Package under `packages/` | What the caller supplies |
| --- | --- |
| `concept-ui` | A `ConceptDataSource` in `src/adapter.ts` lists concepts and reads a concept and its relations. Optional operations and explicit capability overrides control editing. The desktop adapter is `localConceptSource.ts`. |
| `context-explorer` | A `ContextDataSource` in `src/source.ts` implements `governs` for a scope. Search, maps and impact queries are optional. See `localContextSource.ts` in the desktop. |
| `context-atlas` | [Atlas data](../context/context-atlas.md) for comparing records by place, time and other dimensions. |
| `editor` and `editor-grid` | The [visual editor](visual-editor.md) consumes editing and preview data. |
| `flow-editor` | Flow definitions and tool descriptions. `defAdapter.ts` converts between a definition and the editor's specification. The host runs the flow. |
| `status-views` | The host supplies run events to `reduceRun` and passes the resulting model to `ConvergenceRunView`. The desktop does this in `frontend/src/lib/convergeRun.ts` and its run view. |
