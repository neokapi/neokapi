---
sidebar_position: 13
title: "Passages: the package, the reader and the link"
description: "How core/passage implements passages: the address, request and response types, how a container is selected, how a checkout is read, how marks are gathered, the generated TypeScript contract, and how a link is encoded."
architecture: ../../architecture/surfaces/passages.md
keywords: [passage, core/passage, address, link, PASSAGE_SCHEMA_ID, contract types, implementation note]
---

# Passages: the package, the reader and the link

Implements [Passages: a place in its document](../../architecture/surfaces/passages.md).

## The package {#the-package}

`core/passage` contains the contract:

| File | Contents |
| --- | --- |
| `address.go` | `Address`, its JSON form and `Validate` |
| `passage.go` | `Request` with its strict reading, `Passage` and the types inside it, with the closed vocabularies: extents, container kinds, roles, rungs, mark kinds and the reasons |
| `link.go` | `Site`, `Site.Link` and `ParseLink` |
| `source.go` | `Source` and `Marker`, what a holder of content provides |
| `reader.go` | `Reader`, which resolves a request over a source |
| `container.go` | the choice of a container, and `RoleOf` |
| `words.go` | `FindWords` and `WordsAt`: words to a run anchor, and back |
| `only.go` | `Only`, `Standing` and `Counts`: which units a document is narrowed to, and how many units are in each state |
| `markup.go` | `MarkupOf`, the markup a unit's text is written in |
| `local.go` | `Documents`, the source of a checkout |
| `marks.go` | `TermMarks`, from the overlays term-check draws |

`check.PassageMarks` turns the findings of a check into marks. It is in
`core/check` because a check report can then use the address too.

`Address` embeds `change.Ref`. Both marshal themselves, and an address with no
words writes the same bytes as the reference inside it.

`testdata/passage.json` is a complete response. A test decodes it strictly and
encodes it again, so a change to the shape shows up as a change to that file.

## Containers and roles {#containers-and-roles}

A block with a `component` property is read with the neighbours that have the
same one. Otherwise the reader looks back for a heading, and the section runs to
the next heading of the same or a higher level. A block with neither is read
with the blocks around it.

| Bound | Blocks |
| --- | --- |
| how far a container is looked for, on each side (`Reach`) | 80 |
| a container with no edges, on each side (`Window`) | 12 |
| a page of a document (`DefaultLimit`, `MaxLimit`) | 100, 500 |

`RoleOf` reads a role from the structure annotation, then from the block's type,
and last from the element and the JSX path of a component's string.

A unit's position in a table is the one the format's reader recorded with
`model.Grid` (`StructureAnnotation.Cell`), and the size of the table is what
`format.TableSizes` wrote on the blocks while they were read. A format that gives
its tables as groups records both, except that worksheets and delimited files
state no size. A
reader leaves out empty and covered cells, so neither can be worked out from the
blocks afterwards.

A file can contain any extent for a merged cell. `boundSpans` cuts each span at
the size the table states, or at the last row and column a cell of the table
begins in, among the units of the response. A position or a size past the last
row or column of a worksheet (1,048,576 and 16,384) is left out.

A cell that repeats a text (`CellPosition.Repeats`) has no translation of its own.
`passage.Block.Shows` contains the text, and `Reader` gives the unit the text's
runs, revisions and languages. A checkout finds the text among the blocks it
parses (`model.CellTexts`). Where a hidden cell of the response comes before its
text, the checkout reads on until it has the text. A server looks among the blocks
of the response first, and reads the rest by name from the same item of the same
stream (`repeatedTexts`). It reads no more blocks than the response has units.
The list of a document's blocks gives such a cell the words of the text in the
same way. `RoleIn` is `RoleOf` for a format where each block has a key.

`passage.PlaceOf` gives a text its place from its properties and the heading above
it. A server has no reading of the document when it lists review cards, so
`HeadingsAbove` finds the heading of each card's text in one query. It looks as far
up as a container reaches (`passage.Reach`). For a cell further down than that, it
looks above the first cell of the table.

The surfaces lay a table out with `tableGrid` in `packages/ui`, and the writers and
the drawn document with `layOut` in `core/projection`. Both are tested on
`core/projection/testdata/table-layout.json`. A table with far more empty cells
than units is drawn with the columns a unit begins or ends in, and the empty
cells between them are one wide cell.

A push sends a block again when its position, the size of its table or its look
changes (`model.ComputeLayoutHash`). A table that a server received before its
reader recorded positions therefore has none there until the next push of its
file, and its units have no `cell`. A surface draws those units as a plain list.

A cursor is `p1b:` or `p1a:` followed by the base64url key of the block it
continues from. It contains a block and no offset, so an edit elsewhere in the
document leaves it valid.

## A checkout {#a-checkout}

`Documents` reads through the change service, so a unit has the revision an
operation sends back. It parses the file once, keeps the blocks of the query,
and stops at the last of them. An edition in a file of its own is joined in by
the file home. When the name sent is that of an edition's own file, the read
stops at the first block and returns the edition. The key is then translated to
the document's, and the document is read with that edition beside it.

A document read from a place is also counted, so the file is read to its end
(`Query.Count`). `Documents.Stand` completes each block with its entries in
the ledger before `Only.Keeps` is applied to it. A page that continues a
document stops at its last block.

### The marks of a checkout {#the-marks-of-a-checkout}

`host.App.Passage` reads a passage of a project and gathers its marks. Three
kinds come from the check that `kapi check` runs (`ComputeProjectCheck`), on the
one file and, for an edition, its translation:

| Kind | Read from |
| --- | --- |
| `finding`, `voice` | the findings of the check, through `check.PassageMarks` and `check.TranslationMarks` |
| `term` | the term rules at the file's point, through `passage.TermMarks` |

The anchor of a finding is over the document's own runs, also when the finding is
on a translation. `check.TranslationMarks` therefore puts a finding with an anchor
on the words of the original, and one with none on the whole translation.

A file the project does not check, or a check that did not run, leaves the three
kinds `unread`. A finding on a comment in code belongs to no unit, so it is no
mark.

A `decision` is read from the project's decision ledger (`decisions`), by
the rule the review queue grades a unit by: it applies for as long as the
translation and its source are the ones it was made on. The same read shows
whether the edition is approved or `rejected`. A rejected one is not `waiting`,
because the queue does not list it until it has a new draft. The other kinds have
no source here yet and are `unread`.

### The pictures of a checkout {#the-pictures-of-a-checkout}

The Office reader (`core/formats/openxml/pictures.go`) sends each picture as a
`Media` of its own, right after the block it is at. It scans the drawing markup
of a paragraph, a slide or a sheet's drawing part, and looks up the
relationship. A picture in the hidden half of an alternative, and one marked
hidden, is left out. A slide's pictures wait for its first text, so none of them
is placed with the slide before. With `extract_non_translatable_content` off,
the reader sends none.

| Bound | Value |
| --- | --- |
| pictures on one unit of a response | 100 |
| a picture, unpacked (`picture.MaxBytes`) | 10 MiB |
| its pixels (`picture.MaxPixels`) | 40,000,000 |
| a side of a picture, as the document states it (`model.MostPicturePixels`) | 20,000 |

An `id` is the name of the entry in the package, such as
`word/media/image1.png`. The file home opens the document again for each picture,
through the project's root, and `format.PictureOpener` opens the entry. An id is
only a name, so `picture.Read` checks by the first bytes whether the entry is a
picture at all.

Kapi Desktop's `DocumentPicture` binding returns the picture as a `data:`
address. `ProjectPictures` gives every document in a tab a `LoadPicture`, and
`DocumentPicture` in `packages/ui` requests a picture once its frame comes near
the screen. The result of the binding is kept for a minute, and read again when
a file of the project changes.

A name an application gave a picture or a shape, such as "Picture 1", is a text of
the file. Its role is `caption`, because the document shows it on no page.

## A stream of a server {#a-stream}

```text
POST /:ws/projects/:id/streams/:stream/passages/read
```

The body is a request, and the response is a passage. The caller needs
permission to view the project's content. The document is an item's path, or the
source file the item was made from (`platstore.ItemPropSourcePath`). The second
lookup costs one more query, and only when no item has the path. An error has
the status its code maps to in the change contract, and its body has the whole
`change.Error` under `refusal`. A request body of more than 64 KiB is rejected.

The block key is matched against the durable key, then the store's row id, then
the name the format gives the block. A unit's `id` is the row id, which the
server's other routes take.

A read costs a fixed number of queries, however many units it contains. The
source reads the item, its collection, the block and the rows on either side of
it, one row more than the response can contain. It also reads the decisions on
those rows, and the project's source connector for the `owner`.

A document that is counted or narrowed takes one more statement
(`PostgresStore.NarrowItem`). It returns the numbers and the ids of the nearest
rows on either side of the place, so it reads no more rows than one of
the whole document. The statement searches the text of the runs in the database.

The framework's own functions evaluate two kinds of row first, one row at a
time. `passage.Says` reads a text with a plural or a select, which has several
forms, and one with a character reference, whose characters are not in the
database. A rejection counts only for the wording it was made on, so the
revision of each rejected translation is worked out again. A store without
`ItemNarrower` gives no `counts`.

A translation fails a check when a kept verdict is negative and still applies:
it was made for the present wording, under the present checks. The server
identifies those checks by a fingerprint that covers every language with a
translation, so it first reads which languages have one (`RatedLanguages`). The
list of documents uses the same condition (`ListDocuments`), and the number that
a language shows as failing counts the same verdicts.

A write checks the translations it changes. A changed rule leaves every verdict
out of date, so a read that finds a new fingerprint has the stream checked
before it returns (`judgeUnderRules`). It checks at most 1,000 translations
itself and leaves a longer list to the pass in the background, during which the
number of failing translations grows.

A translation is `stale` when the revision it was derived from is not the one its
source has now. An approval of the same wording at the source's present revision
overrides that, and a translation with no derivation is judged by its decision
alone. In a checkout the change service reads the same from the block history and
the decision ledger (`change.DocumentStates`). An edit made outside kapi has no
revision to compare. It is `stale` when the history has it beside another source, as
in `kapi status` (`documentStates.outdatedEdit`).

One more query reads which of the rows are restricted or published
(`LimitedBlocks`). `accessPermits` then determines for each edition whether the
caller may change it. The same function applies to an edit and a re-draft.

`sourceSyncedFrom` finds the `owner`. The policies that reject an edit or a
suggestion of a source call it too.

Each marker then sends one query for all the units:

| Kind | What the server reads |
| --- | --- |
| `term` | the terms store at the item's point: the spans term-check draws, and the words a rule lists as ones to avoid |
| `finding` | the standard checks and the length limits at the item's point |
| `voice` | the patterns of the voice bound at the point, and the latest score of each block |
| `proposal` | the open proposals about the source of the blocks |
| `decision` | the decision on each edition shown. The `id` is its reference in text form |
| `change` | the latest recorded change of the translation. The `id` is its number in the block's history |
| `note` | the notes on the block |

The terms, the voice patterns and the checks run on the wording as it is read.
The terms are matched in memory. The server keeps a copy of them for each
project and reads them again when their revision has changed.
A voice score is recorded. When a finding of the score quotes words that the
translation no longer contains, it is left out. When the voice bound at the
point cannot be found, `voice` is `unread`. A stream records no changes of the
source, so a request with no edition has `change` as `not_kept`.

A `term`, `finding` or `voice` mark has a `fix` where `check.Fix` finds one. The
server leaves it out of the source of an item that a connector or a push owns,
as the changes route rejects that edit. In a translation the words are found by
their text, so words that occur there twice have no fix. A client sends the fixes
to one of two routes, which take the same change set:

```text
POST /:ws/projects/:id/streams/:stream/changes
POST /:ws/projects/:id/streams/:stream/changes/propose
```

The first writes them and needs permission to edit the source, or to translate.
The second needs permission to review, and files one source proposal for each
block. `PassageView` takes both as its `fixes`, and shows what became of each fix
at the text.

The `rendered` rung contains the preview route:

```text
GET /:ws/:id/preview/:stream?item=…&locale=…
```

It returns the document as its format renders it. With `locale`, the
content of each marked block is that edition's
(`editor.PreviewInEdition`), and a block with no translation keeps the
document's own wording. A stored listing of the blocks is no rendering, so the
rung is not reached for it. The reason is `no_copy` when the format's reader is a
`format.PreviewBuilder`, and `no_rendering` when it is not.

The Markdown renderer writes each table cell as a paragraph. When the response
contains a cell and the stored rendering does not mark it inside a table cell
(`editor.PreviewDrawsCell`), the reason is `no_table`.

## Words {#words}

`FindWords` searches each form of a plural or a select, the default form first.
A span inside a form contains that form. Inline codes have no text, so words
match across them.

## The text form {#the-text-form}

`change.Ref.String` writes `doc#block@edition`, and `change.ParseRef` reads it.
A person also types references by hand, so the reader accepts an unencoded `@`
in a document name when a block follows it (`packages/@scope/readme.md#u-1`),
or when the text after it is no edition.

## The link {#the-link}

The server part of a link is an origin. Each segment of the document name is
one path segment, so a link reads like the path in it. A space is written
as `%20` everywhere in a link. The fragment is encoded as a query is, so one
parser reads both.

A web page or a phone writes and reads the same link with `passageLink` and
`parsePassageLink` from `@neokapi/kapi-format`. The Go and the TypeScript tests
run on the same cases, `core/passage/testdata/links.json`, so a change to the
link in one language fails in the other.

With `isPassagePath`, a client detects that an address is a passage link before
the link is read. A client takes the fragment out of every such address, so the
words of a link with a mistake in it are not reported either.

A web page has to do more than take the fragment out of its address bar. The
browser keeps the address a page was opened with in the page's timing entries,
and error reporting and session replay send those entries. So a page that a link
with words opens puts the words in the tab's storage and loads itself again at
the address without them, before it starts either library. The words then live
in the state of the history entry, which survives a reload.

Inside the web app a place is opened with `passagePage`. It gives the router the
words as history state, so no address the app goes to contains them.

A link pasted over the address of an open page loads nothing. The page then
calls the browser's own `replaceState` first. A reporting library wraps the
function on `window.history`, and reads the address before it calls through.

## The phone {#the-phone}

The phone app reads the same route as the web and draws the units with its own
components (`components/passage` in the app). What the units mean is worked
out by the modules the web uses, which import neither React nor the browser:

| Module of `packages/ui/src/components` | What the phone takes from it |
| --- | --- |
| `passage/place.ts` | the marks and looks in their place, and the units as lines by role |
| `passage/marks.ts` | the state of a mark, and what was not checked |
| `passage/grow.ts`, `passage/tables.ts` | the pages of a document as one passage, and the headings of a table that begins further up |
| `preview/tableGrid.ts` | the rows and columns of a table |

React Native has no table. A table is therefore rows of cells with a fixed width
(`TablePiece.tsx`), estimated from the length of the texts and kept while the
document is open. A long table is several rows of the list, so that it is drawn as
it is read. The pieces scroll sideways together. A piece begins where a page
begins and at the text the document was opened at, so the pieces on the screen
stay as they are when the page above them arrives.

The words for codes are the phone's own (`passageWords.ts`), because its strings
are extracted from its own files.

## The TypeScript contract {#the-typescript-contract}

`make generate-contract-types` renders the structs as
`packages/contract-types/src/passage.gen.ts`, with the doc comments of their Go
declarations. `make check-contract-types` fails when the file is out of date.
Each closed vocabulary is a union and a frozen list of its members. A lookup
typed over a union, such as `Record<PassageMarkKind, …>`, stops compiling when
the vocabulary grows.
