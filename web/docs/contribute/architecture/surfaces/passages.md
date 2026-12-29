---
id: passages
sidebar_position: 10
title: "Passages: a place in its document"
description: "Architecture decision: every surface uses one address, one request and one link for a place in a document. An address consists of a document, a block, an edition and the exact words. A passage contains the units around the place, the ways to draw them, and everything recorded about them."
keywords: [neokapi, architecture decision, passage, address, block, edition, container, context ladder, marks, link, core/passage]
---

# Passages: a place in its document

## Summary {#summary}

A **passage** is a stretch of a document around one place, with everything
recorded about it. Every surface that shows a finding, a suggestion, a decision
or a change shows it inside its passage. The contract has three parts:

- An **address** identifies the place: a document, a block, an edition, and
  optionally the exact words.
- A **request** gets the place in its container, or in the whole document a page
  at a time. The response contains the units in reading order, how they can
  be drawn, and the marks on them.
- A **link** opens the same place on the web, on a phone and on a desktop.

The contract is the Go package `core/passage`. A checkout and a server return
the same shape, so a surface draws one response wherever the content is stored.

## Context {#context}

A block means little on its own. "Open" is a verb on a button and an adjective
in a status line. [The review model](context-centric-review.md#a-block-is-reviewed-inside-its-container)
states the rule for reviewers: content is decided inside its container. The
same rule applies to everybody else. An author reading a finding, a manager
reading a list of changes and an agent reading a suggestion each need the
sentence, the text around it, and what is already known about both.

That has three requirements. The surfaces must refer to a place in one way, or a
finding from one cannot be opened in another. One request must return the
surroundings and the marks together, or each surface gathers its own part and
they differ. And the place must have one link, or a message about it leads
nowhere on some devices.

## Decision {#decision}

### The address {#the-address}

An address extends the reference that [the change contract](../engine/the-change-contract.md#addressing-and-revisions)
defines (`change.Ref`). An address with no words is that reference, so a
surface can copy it into an operation.

| Part | Meaning |
| --- | --- |
| `doc` | the document, as in the change contract: a project-relative path, `container!entry` for an archive member, or an item of a stream. A stream's item can also be addressed by the source file it was made from, and the response then contains the item |
| `block` | the block key a read reports |
| `edition` | the edition, such as `nb` or `en;channel=short`; left out, the document's own |
| `words` | the exact words, as the edition reads with its inline codes left out |
| `occurrence` | which of several places with the words, counting from 1; left out, the first |

- **The words are text and never an offset.** An offset is silently wrong
  after an edit earlier in the sentence. Words either are still there or are
  not, and the response shows which. It gives their position as a run anchor
  ([the content model](../foundations/content-model.md)).
- **The parts agree.** Words need a block, an occurrence needs words, and an
  address always has a document. A request with any other combination is
  rejected.
- **A request is read strictly, and a response is not.** A request with an
  unknown field is rejected, because a misspelled field would otherwise return
  something other than what was requested. A client ignores an unknown field in
  a response, so an older client can read the response of a newer server. The
  reference inside each unit is the change contract's, which stays
  strict: a new part of a reference is a new version of that contract.
- **The text form is `doc#block@edition`.** Commands print it and accept it.
  The signs `%`, `#` and `@` are percent-encoded inside a document name or a
  block key. The words are in the JSON form and in the link.

### The request {#the-request}

A request (`passage.Request`) has an address and an **extent**:

- `container`, the default, is the component, the section or the stretch of
  the document a reader meets the block in. It needs a block. A section that
  contains nothing but the block comes with the block after it, or with the one
  before it at the end of the document.
- `document` is the whole document, a page at a time. With a block, the first
  page is the one around it. Without a block, it is the start of the document.

`marks` limits which kinds of mark are gathered. An empty list means none.

`only` narrows a document to some of its units (`passage.Only`), and a
container is always read whole:

- `text` keeps the units with these words, in the document's own edition or in
  the requested one. The words match as a reader sees them on a page
  (`passage.Says`): in upper or lower case, with any white space between two
  words, and with a character reference as its characters. Any other inline code
  has no text, so words match across it. Each form of a plural or a select is
  searched.
- `standing` keeps the units whose translation is `untranslated`, `waiting` or
  `rejected`, as the editions in the response show it, or `failing` a check, by
  the verdict its holder keeps of it.

The block in the address stays in the response, so a reader who approves a text
keeps it on the page. The cursors go from one unit that was kept to the next.

The address and `only` can contain words from the content. Over HTTP, a request
is therefore sent in the body and never in the URL, which servers and proxies
log. An error message never quotes them.

### The response {#the-answer}

A passage (`passage.Passage`, schema `kapi.passage/v1`) contains:

- **The canonical address.** The holder of the content may use another key for
  the block than the one sent. The response contains the key that every later
  request should use.
- **The document**: its name, title, format, language and collection. When its
  own edition is written elsewhere, the `owner` shows where: a `repository` or a
  `connector`, and its name where the holder has one. The holder then takes no
  edit of that edition, and a surface has no control for one. An owner of kind
  `unread` means that the holder could not read who owns the text. It takes no
  edit until it can. Translations stay open to edits.
- **The container**: its kind (component, section, window or document), its
  title, and whether it goes on past the units on either side.
- **What the document was narrowed to**, as `only`, and `counts`: how many units
  of the whole document are untranslated, waiting, rejected and failing, of all
  those with the words. The holder counts them in one reading, when a
  document is read from a place. A holder that keeps no verdicts, such as a
  checkout, counts none as failing. A page that continues it has none. A holder
  that narrows no document gives no `counts` and rejects `only` with
  `unsupported`. So a surface shows the choice where it has the `counts`, and a
  whole document is never returned as part of one.
- **The units**, one per block, in reading order. A unit has its address, its
  role and heading level, the number of a list item as the document shows it, the
  document's own edition, and the requested edition.
  Each edition contains its runs, the revision an operation sends back, and
  its status. A translation is `waiting` until a reviewer decides it, and `stale`
  once the text it was made from has changed. An approval means that the
  translation is valid for the text as it is now, so it ends both. A rejection ends
  the wait, and the translation is `rejected` until a new draft or an edit
  replaces its wording. It is `rejected` and `waiting` when the new draft has
  the same wording again, because a person has to decide then. An edition that
  not everybody who may write its language may change has its `access`: the
  state, `restricted` or `published`, and `yours` when this reader may change it
  all the same. On a surface, you can then write a new wording or request a
  draft only where it is `yours`. Deciding changes no wording, so `access` does
  not limit it. An edition without `access` is open. Text that stays the same in
  every language, such as a code sample, is a unit too, because a reader sees
  it.
- **The position in a table**, on a unit that is in one: the table, the row,
  the column, and how many rows and columns a merged cell covers. Rows and
  columns are counted from the start of the table, so a passage that begins in
  the middle of one gives the same numbers. An empty cell is no unit, and it
  keeps its number. The numbers are safe to lay out: a merged cell never covers
  more than the table has, and a unit whose position no table can have has none.
  The table is identified by a key of its first block. A client that has a cell
  without its column heading requests the document at that key. The reader of
  the format records the position, and a unit whose reader records none has
  none. A cell of a worksheet also has the `name` it has in its sheet, such as
  `B4`.
- **The size of a table**, because no unit represents what is empty. Each unit
  of a table contains its number of columns. The first unit is marked, so the
  rows above it are empty ones, and the last contains the number of rows when
  empty ones follow it. A table with no text at all is recorded with its size on the
  unit before it, or after it at the start of a document. A worksheet and a
  delimited file state no size, and end at their last text. **A surface draws an
  empty cell as a cell**, with its border and no text, no count and no mark. The
  size comes from the document and can be wrong, so a surface draws no more
  empty cells than the units account for, and joins those that are next to one
  another beyond that.
- **A text that is in several cells.** A workbook stores such a text once,
  however many cells show it, and so does the project. The text is the unit of the
  first cell that is not hidden, in the order of the sheets, and of the first of all
  where each is hidden. `others` on its position counts the other cells. Each of
  those is a unit that `repeats` the text: it refers to the text's block and has
  its words in both editions, also where a hidden cell comes before the text.
  Marks, edits and decisions belong to the text. When you open one of them at a
  cell that repeats the text, the surface goes to the cell of the text. The name
  of the repeated text comes from whoever sent the document, so the holder looks
  it up in that document and nowhere else. A cell that refers to no text of the
  document shows its own words.
- **What the document does not show.** A unit is `hidden` when it is in a hidden
  sheet, row or column. For a text that several cells show, that means that none of
  them is visible. A unit is `outside` when it is on no page, such as a
  property of the file or a text of a workbook that no cell shows. Units that are
  outside come after the pages and are in no section of them. A surface draws
  both and labels them, because their words are translated and written to the
  file like all others.
- **What the document looks like**, on a unit and on parts of its own edition:
  alignment, colours and relative size, by the names of the
  [content model](../foundations/content-model.md#appearance). The colour of a
  table cell is recorded with its position, and the colours of empty cells with the
  position of the text they are next to. A part of a text has a look only in the
  edition the document was read in. A translation shows what applies to its whole
  text and its cell. A surface keeps every text readable on the background it
  draws, and draws the marks over the document's colours.
- **The pictures of the document**, on the unit each one is beside, described
  below.
- **The ladder**, described below.
- **The marks**, described below.
- **The link**, when the project is connected to a server.

The content is sent as runs, and a surface draws them through a declared run
projection. No field contains a flattened copy of a unit's text.

**A surface draws each unit by its `role`.** The holder of the content reads the
role from what the format recorded. A surface never works one out from a unit's
type or its position. A section can begin at a paragraph, so the first unit of a
response is a title only when its role is `heading`. A block whose reader
recorded no role is a `paragraph`. In a format where each block has a key in the
file, such as JSON or gettext, it is a `text`: a string that a surface shows
under its `name`.

**A surface shows the place of a text in words from the document.** Only a unit
of a format with a key for each text has a `name`. In other formats, the name of
a text is the position where a program finds it, such as an entry of a
workbook's list of strings. That name stays in the address, and no surface shows
it. A list that shows a text without its document, such as a review card, gives
its `passage.Place`:

| Field | What it contains |
| --- | --- |
| `title` | the component, the nearest heading above the text, or the sheet. A heading has none |
| `cell` | the name of its cell in a worksheet |
| `key` | its key, in a format with a key for each text |

A cell reads as "Prices, B4". A text with none of the three has no place, and the
surface shows the name of its document alone.

#### Pictures {#pictures}

A picture has no text of its own, so no unit represents it. It is listed on the
unit it is beside, as `pictures`, and a response contains what a surface needs to
leave room for it:

| Field | What it contains |
| --- | --- |
| `at` | where it is: `above` the unit, `below` it, or `in_text` at the inline code in `code` |
| `row`, `column` | its cell in a worksheet, in the table of its unit |
| `slide` | the number of its slide, when that slide has no text at all |
| `text` | what it shows, in words, in the language of the document |
| `captioned` | the same words are also in the document as a unit of their own |
| `width`, `height` | the size the document gives it, in CSS pixels |
| `crop` | the parts of each side that the document leaves out |
| `id` | the name to request the picture by |
| `linked` | the picture is at an address and not in the document |

- **A response contains no picture and no address of one.** A surface requests a
  picture from the holder of the content by the document and the `id`, when a
  reader comes near it. The same permissions apply to that request as to one for
  the text beside the picture.
- **A linked picture is never requested.** The request would show its author
  that somebody opened the document. It has no `id`.
- **The holder reads the kind of a picture from its first bytes**, and never
  from the type in the document. It returns pictures of a kind that can't run a
  script, and rejects others as `unsupported`. One over the limits of
  `core/picture`, in bytes or in pixels, is rejected as `budget_exceeded`,
  before anything decodes it.
- **Every picture has a trace on the page.** A surface draws a frame of the
  picture's size, with its words or the word "Picture", where it has no picture to
  draw: a linked one, one that was rejected, and every picture when nobody can
  open the document. The frame shows the reason, when the surface has one.
- **A holder that keeps no pictures lists none.** A server is one.

#### How it can be drawn {#the-ladder}

The [context ladder](context-centric-review.md#a-block-is-reviewed-inside-its-container)
has four rungs, richest first. The response lists all four, with where each one
is served, or why it is not reached.

| Rung | Reached when | Otherwise |
| --- | --- | --- |
| `live` | the block comes from a component, and its collection has an address where components run | `no_component`, `no_host` |
| `rendered` | the format renders a document, and the holder can serve a copy in the requested edition that shows what the units do | `no_rendering`, `no_copy`, `no_table` |
| `laid_out` | something records a component, a heading or a table around the block | `no_structure` |
| `neighbours` | always | |

Three reasons cover the cases without a complete rendered document. A
format such as a key and value file renders none (`no_rendering`). A format can
render one of which the holder keeps no copy (`no_copy`). A copy can also draw a
table of the passage as a list of its cells (`no_table`), and the units then show
the reader more than the copy does.

`rung` is the richest rung reached. A surface that cannot draw it, such as a
phone with no component host, takes the next one the ladder marks as reached.
The reasons are codes, so each surface can phrase them in its reader's
language.

#### The marks {#the-marks}

A mark is one thing recorded about a unit. Every mark has a kind, an address, an
`id` that opens the rest, and a title of one line. A mark about some words gives
them in its address and gives their run anchor.

| Kind | What it records | Its state | What the `id` opens |
| --- | --- | --- | --- |
| `term` | a term the wording uses, misses or should avoid | `state`, `fails`, `suggested` | the concept, or the rule |
| `finding` | what a check found | `fails`, `suggested` | the rule |
| `voice` | what a voice rule or a voice score found | `fails`, `suggested` | the rule or the dimension |
| `proposal` | a wording somebody proposed and nobody has decided | `state` | the proposal |
| `decision` | a recorded decision on an edition | `state`: `approved` or `rejected`, or the status it gave | the decision |
| `change` | the latest recorded change of an edition's wording | `state`: `added`, `modified` or `removed` | the change |
| `note` | what a person or an agent wrote about the block | `by`, `at` | the note |

The state of a term is one of four:

| State | The wording |
| --- | --- |
| `used` | renders the term as its rule requires |
| `missed` | does not render a term the document's own edition uses, or renders it only inside a word to avoid. The mark is on the words that require it |
| `wanted` | does not exist yet, and the document's own edition uses the term |
| `avoid` | uses a word that its rule lists as one to avoid |

`fails` and `suggested` mean what they mean in a check report. A mark that fails
breaks the check. A term rendered only inside a word to avoid is a `missed` mark
that does not fail, because the `avoid` mark on that word is the finding. One raised by a rule nobody has established is a suggestion
and never fails.

A mark whose rule has the words to write instead has a `fix`: the
`replace_text` operation of [the change contract](../engine/the-change-contract.md)
that puts the wording right. It contains the revision the holder read, so it
changes only the text the reader sees. A surface sends it as it is and never
works out an edit of its own. A holder that takes no edit of the wording leaves
the `fix` out, for example when the document has an `owner`. Whether the reader
may send it is the reader's permission and no part of the passage.

The engine records each position, and a surface draws the position it is given.
It never searches the text for the words again
([positions from the engine](context-centric-review.md#a-surface-draws-the-positions-the-engine-recorded)).

### Bounds {#bounds}

A passage never reads a whole project, and a response never contains a whole
document to show a part of one. A store reads only the blocks a response can
contain, and counts without reading them. A file can only be parsed from its start,
so a checkout parses the one document.

- A container has a fixed reach on either side of the block. When the container
  goes on past it, the response shows this.
- A document is read in pages. `before` and `after` are cursors to the units on
  either side of a response, and an empty one means the document ends there. The
  response for a container has them too, so a surface can grow the view outwards
  from the place it opened.
- Marks are gathered for the units in the response and for no others.

### The link {#the-link}

One link opens a place on every device:

```text
<server>/<workspace>/p/<project>/s/<stream>/at/<document>?block=…&edition=…#words=…&occurrence=…
```

`passage.Site.Link` writes it and `passage.ParseLink` reads it. Each part is
percent-encoded, and a part the address leaves out is left out of the link. The
link contains the place and no screen, so it stays valid when a screen moves. It
grants nothing: whoever opens it sees what they may see on that server. A
project that is not connected to a server has no link, and its surfaces print
the text form.

**The words are content, so they stay out of every log.** They are in the
fragment, the part after `#`, which a browser sends to no server and leaves out
of the referrer. A script on the page can still read the fragment, and
analytics and error reporting often send the whole address. So a client that
opens a link has three duties:

- It reads the words, and takes them out of the address, before it reports an
  address to anyone.
- It keeps them on the device across sign-in, and never in a cookie or a URL.
- It has a test that no analytics event and no error report contains them.

The document, the block key and the edition stay in the address. A block key
from a catalog is the name its author gave the string, so it can be read there,
as in every other address of the project.

### When a place is gone {#when-a-place-is-gone}

The errors are the change contract's (`change.Error`), so a caller handles
one set of codes.

| Situation | Response |
| --- | --- |
| The document does not exist, or the caller may not see it | `not_found` on `doc`. The two cases read the same |
| The document exists and the block has gone | `not_found` on `block`. A surface opens the document from its start, and shows that the text is no longer in it |
| The project does not write the edition's language | `not_found` on `edition`, with the editions it does write |
| The edition has not been written for a unit | a passage. The unit's edition has the revision `absent` and no runs |
| The edition no longer has the words | a passage, with `words.found` false. The block is still the place |
| The block a cursor continues from has gone | `stale` on `cursor`. Read the passage again |
| A kind of mark could not be read | a passage. `unread` contains the kind, and whether it is never kept or could not be read this time |

The last row matters most. An empty list of findings means that a check found
nothing, so a surface must be able to distinguish it from a check that did not
run.

### The source of the blocks {#the-source}

A checkout keeps documents as files and a server keeps them in a store. Each
provides one reading, `passage.Source`: a bounded stretch of one document around
a block, in reading order. `passage.Reader` works out everything else over that
reading: the container, the roles, the ladder, the cursors and the errors. Each
kind of mark is gathered by a `passage.Marker`, which is called for the units of
one response at a time.

The source applies the permissions of its caller. A document outside the
caller's reach is reported as one that does not exist.

## Consequences {#consequences}

- A finding printed on a command line, a row in a review queue and a line in an
  email refer to the same place in the same way, and each can open the other's.
- A finding is put right at the text it is about, on every surface that draws a
  passage, by the operation `kapi fix` applies.
- The containers are selected in one package, for a checkout and for a server.
  A section therefore ends at the same block on both.
- A surface needs no knowledge of formats. It draws roles and runs, or shows a
  rendering it is given.
- A new kind of mark is one more value in `passage.MarkKind`. The generated
  TypeScript union requires each surface to state how it draws it.

## Related {#related}

- [The change contract](../engine/the-change-contract.md): references, revisions
  and errors
- [The review model](context-centric-review.md): why a block is decided inside its container
- [The content model](../foundations/content-model.md): runs, anchors and overlays
- [Agent surfaces: MCP and skills](agent-surfaces.md): the tools an agent reads a place with
- [Server protocol](../server/server-protocol.md): the boundary between a checkout and a server

## Implementation notes {#implementation-notes}

- [Passages: the package and the link](../../implementation/surfaces/passages.md): the types, the TypeScript contract and the encoding of an address
