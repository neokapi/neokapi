---
sidebar_position: 16
id: writer-edit-capabilities
title: "Note: Edit capabilities of the built-in writers"
description: What the HTML, Markdown and XML writers write and refuse for set_attribute and mark, how the operations matrix proves each declaration, the kept-content cells, and where the JSON, YAML and ARB writers add and remove a block.
keywords: [AttrWriter, CodeSynthesizer, StructureEditor, ContentKeeper, operations matrix, set_attribute, insert_block, delete_block, implementation note]
architecture:
  - ../../architecture/engine/format-system.md
  - ../../architecture/engine/the-change-contract.md
---

# Edit capabilities of the built-in writers

Implements [the format system](../../architecture/engine/format-system.md) and [the change contract](../../architecture/engine/the-change-contract.md).

## Attributes and new codes {#attributes-and-new-codes}

`AttrWriter.WriteAttr` spells a new value into the code's native data, escaped
for where it sits, updates the code's attributes to match what the reader would
read, and returns the same runs in the same order. `CodeSynthesizer` returns both
halves of a new code as the format's reader would read them back, native data,
subtype, display and constraints included. The change applier calls them when it
applies the operation (`change.WriterCapabilities` hands it the writer), so the
block holds the bytes it is written with, and every write path, skeleton replay
included, writes them. A plugin's writer runs outside the process: the code it
receives carries the new value among its attributes, or a new code carries its
type and attributes and no data, and the plugin's writer spells it.

Each declaration also rejects what it cannot write, with the reason in the
rejection:

| Format | Writes | Rejects, with a reason |
| --- | --- | --- |
| HTML | `href` of `link:hyperlink`, `src` of `media:image`; new `fmt:bold` and `fmt:italic` in the elements the format's projection of the vocabulary names (`<strong>`, `<em>`), and new `link:hyperlink` (`<a href>`) | a title or alt text, which the reader surfaces as a block of its own; a new code in an attribute value, the document title or a textarea; a link inside or around a link or a button, whether that element is a code of the block or markup the block sits inside |
| Markdown | the destination of an inline link or image; new `**…**`, `*…*` and `[…](href)` | a reference link, whose destination is in a definition other links may share; an autolink; a title, which is text of the block; a link after a `!`, which would read as an image; markup a backslash in the text would escape; emphasis CommonMark would not read as emphasis, such as one starting with a space; a new code in a code span or a literal block |
| XML | any attribute an inline element's code records (`*` for every type and attribute) | an attribute the element does not spell, since the format has no schema to say which it may carry; a namespace declaration; an attribute the reader surfaces as a block; an attribute the reader reads as an instruction |

The XML reader records on an inline element's code the attributes
`set_attribute` can change, so a read shows them. It leaves out the attributes
whose value determines how the document is read: `xml:lang`, `xml:space` and the
other `xml:` attributes, the ITS attributes, and any attribute a rule of the
reader's configuration or of the document's ITS rules selects, tests or points
at. A change to one of those would change what the next read extracts.

The Markdown writer parses a new code's markup in place, with the text around
it, using the reader's parser, and writes the code only where it reads back as
that code over exactly the range and leaves every other piece of markup in the
block reading as before. The rejections above give the common causes a reason of
their own, and the parse rejects any other. In a table cell a link's
destination spells a pipe as `\|`, and the reader reads it without the
backslash, so a destination set with a pipe reads back as set.

An edit that changes a block's codes and leaves its text as read (a
`set_attribute`, a `mark`) is written by the HTML writer as a patch of the
block's own bytes: each changed code's markup is replaced, each new code is
inserted where it sits in the text, and the line breaks, indentation and
characters the reader normalized or the encoding pass would respell keep the
document's spelling.

The operations matrix proves every declaration. `TestCapabilityMatrix`
(`core/formats/opsmatrix_capabilities_test.go`) reads a fixture, applies the
operation through the change applier with the writer's capabilities, writes
the document through the same writer, and asserts that the output is the input
with exactly the cell's change, spelled and escaped as the cell names it, and
that every block reads back as the operation left it. Each `mark` cell also runs
as a `set_content` naming the new code in a runs payload. Refusal cells assert
the reason and an unchanged document. `TestCapabilityMatrixCoversEveryDeclaration`
fails the build when a built-in writer declares an attribute, a type, a
structural or a native operation that no cell proves. A wildcard attribute
declaration counts as proven only with passing cells on two attributes and a
cell that rejects one.

## Kept content {#kept-content}

A writer also declares what its format does not keep of a block's content. A
Markdown paragraph holds no white space at its ends, so a paragraph written
with a space after its last word reads back without one. Such a writer
implements `format.ContentKeeper` (`core/format/kept.go`): `KeptRuns` returns
the part of a block's runs the format keeps, and returns content the reader
gave as it is. The file home answers with it for each edition a file of the
format holds (`change.Place.Keeps`). A `set_content` or `replace_text` whose
content, as the format keeps it, is the content the file holds is `unchanged`,
and nothing is written. A writer that does not implement it declares that its
format keeps content whole, and a write that leaves its file's bytes as they
were is refused as a dropped change. The kept-content cells of the operations
matrix (`core/formats/opsmatrix_kept_test.go`) write each built-in format's
fixture with a space or a line break at an end of every block and hold the
format to reading it back whole or as `KeptRuns` gives it.

## Adding and removing blocks {#adding-and-removing-blocks}

A new block goes where a reader would look for its key path. Readers name a
value in a nested object and one under a flat dotted key the same way
(`nav.checkout`), so the writer puts the new key in the deepest object or
mapping that the start of its key path names, beside its anchor or last there,
and builds the objects or mappings the path names that the document lacks. An
object that already names values by flat dotted keys takes the rest of the
path as one key. An anchor outside that object is refused.

The JSON, YAML and ARB writers declare both operations:

- JSON adds a member with the indentation, line breaks and colon spacing the
  object already uses, and a built object follows the same layout one step
  deeper. It removes a member with the comma before or after it and a comment
  that ends on the member's own line. A value in an array is named by its
  position and is never added or removed. A configuration that reads a block's
  note, id or metadata from the members beside it (`note_rules`, `id_rules`,
  `use_id_stack`, `generic_meta_rules`, `maxwidth_rules`) declares neither
  operation, and under `use_full_key_path` a name such as `/nav/home` is read as
  the key path it spells.
- YAML adds a line at the indentation of the mapping's keys, after every line
  of the anchor's value, or above the comment directly over the key it goes
  before. It removes a key's lines with that comment, which the reader reads as
  the block's note, and leaves every other comment where it is. A key in a flow
  mapping, on a sequence item's dash line, reached through an alias, holding an
  anchor, or inside a node with an anchor is refused. A new key or value is
  written plain where YAML 1.2 and YAML 1.1 parsers both read it back as the
  same string, and double-quoted otherwise (`yes`, `off`, `1:20`), and
  removing a mapping's last key leaves it `{}`, after the tag it carries.
- ARB keeps a message's `@` metadata beside it: a message added after another
  goes after that message's metadata, one added before goes before metadata
  that precedes it, and a removed message takes its metadata with it. An id
  starting with `@` is refused.
