---
sidebar_position: 13
title: "Passages: the package and the link"
description: "How core/passage implements passages: the address, request and answer types, the generated TypeScript contract, the text form of a reference, and how a link is encoded."
architecture: ../../architecture/surfaces/passages.md
keywords: [passage, core/passage, address, link, PASSAGE_SCHEMA_ID, contract types, implementation note]
---

# Passages: the package and the link

Implements [Passages: a place in its document](../../architecture/surfaces/passages.md).

## The package {#the-package}

`core/passage` holds the contract:

| File | Contents |
| --- | --- |
| `address.go` | `Address`, its JSON form and `Validate` |
| `passage.go` | `Request` with its strict reading, `Passage` and the types inside it, with the closed vocabularies: extents, container kinds, roles, rungs, mark kinds and the reasons |
| `link.go` | `Site`, `Site.Link` and `ParseLink` |

`Address` embeds `change.Ref`. Both marshal themselves, and an address with no
words writes the same bytes as the reference inside it.

`testdata/passage.json` is a complete answer. A test decodes it strictly and
encodes it again, so a change to the shape shows up as a change to that file.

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
