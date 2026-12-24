---
sidebar_position: 13
title: "Passages: the package, the reader and the link"
description: "How core/passage implements passages: the address, request and answer types, how a container is chosen, how a checkout is read, how marks are gathered, the generated TypeScript contract, and how a link is encoded."
architecture: ../../architecture/surfaces/passages.md
keywords: [passage, core/passage, address, link, PASSAGE_SCHEMA_ID, contract types, implementation note]
---

# Passages: the package, the reader and the link

Implements [Passages: a place in its document](../../architecture/surfaces/passages.md).

## The package {#the-package}

`core/passage` holds the contract:

| File | Contents |
| --- | --- |
| `address.go` | `Address`, its JSON form and `Validate` |
| `passage.go` | `Request` with its strict reading, `Passage` and the types inside it, with the closed vocabularies: extents, container kinds, roles, rungs, mark kinds and the reasons |
| `link.go` | `Site`, `Site.Link` and `ParseLink` |
| `source.go` | `Source` and `Marker`, what a holder of content provides |
| `reader.go` | `Reader`, which answers a request over a source |
| `container.go` | the choice of a container, and `RoleOf` |
| `words.go` | `FindWords` and `WordsAt`: words to a run anchor, and back |
| `markup.go` | `MarkupOf`, the markup a unit's text is written in |
| `local.go` | `Documents`, the source of a checkout |
| `marks.go` | `TermMarks`, from the overlays term-check draws |

`check.PassageMarks` turns the findings of a check into marks. It is in
`core/check` because a check report can then use the address too.

`Address` embeds `change.Ref`. Both marshal themselves, and an address with no
words writes the same bytes as the reference inside it.

`testdata/passage.json` is a complete answer. A test decodes it strictly and
encodes it again, so a change to the shape shows up as a change to that file.

## Containers and roles {#containers-and-roles}

A block with a `component` property is read with the neighbours that carry the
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
`model.Grid.Place` (`StructureAnnotation.Cell`). Markdown, MDX, delimited files,
worksheets and slides record it. A reader leaves out empty and covered cells, so
the position cannot be worked out from the blocks afterwards.

A push sends a block again when its content, name, type or properties change.
The position is none of these (`model.ComputeContextHash`). A table that a server
received before its reader recorded positions therefore has none there until its
blocks are sent again, and its units have no `cell`. A surface draws those units
as a plain list.

A cursor is `p1b:` or `p1a:` followed by the base64url key of the block it
continues from. It names a block and no offset, so an edit elsewhere in the
document leaves it valid.

## A checkout {#a-checkout}

`Documents` reads through the change service, so a unit has the revision an
operation sends back. It parses the file once, keeps the blocks of the query,
and stops at the last of them. An edition in a file of its own is joined in by
the file home. When the name sent is that of an edition's own file, the first
block says so. The key is then translated to the document's, and the document is
read with that edition beside it.

### The marks of a checkout {#the-marks-of-a-checkout}

`host.App.Passage` reads a passage of a project and gathers its marks with the
check that `kapi check` runs (`ComputeProjectCheck`), on the one file and, for an
edition, its translation. Three kinds come from there:

| Kind | Read from |
| --- | --- |
| `finding`, `voice` | the findings of the check, through `check.PassageMarks` and `check.TranslationMarks` |
| `term` | the term rules at the file's point, through `passage.TermMarks` |

The anchor of a finding is over the document's own runs, also when the finding is
on a translation. `check.TranslationMarks` therefore puts a finding with an anchor
on the words of the original, and one with none on the whole translation.

A file the project does not check, or a check that did not run, leaves the three
kinds `unread`. The other kinds have no source here yet and are `unread` too.
A finding on a comment in code sits on no unit, so it is no mark.

## Words {#words}

`FindWords` searches each form of a plural or a select, the default form first.
A span inside a form names it. Inline codes have no text, so words match across
them.

## The text form {#the-text-form}

`change.Ref.String` writes `doc#block@edition`, and `change.ParseRef` reads it.
A person also types references by hand, so the reader accepts an unencoded `@`
in a document name when a block follows it (`packages/@scope/readme.md#u-1`),
or when the text after it is no edition.

## The link {#the-link}

The server part of a link is an origin. Each segment of the document name is
one path segment, so a link reads like the path it names. A space is written
as `%20` everywhere in a link. The fragment is encoded as a query is, so one
parser reads both.

## The TypeScript contract {#the-typescript-contract}

`make generate-contract-types` renders the structs as
`packages/contract-types/src/passage.gen.ts`, with the doc comments of their Go
declarations. `make check-contract-types` fails when the file is out of date.
Each closed vocabulary is a union and a frozen list of its members. A lookup
typed over a union, such as `Record<PassageMarkKind, …>`, stops compiling when
the vocabulary grows.
