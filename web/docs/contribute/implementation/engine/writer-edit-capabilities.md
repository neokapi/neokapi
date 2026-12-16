---
sidebar_position: 16
id: writer-edit-capabilities
title: "Note: Edit capabilities of the built-in writers"
description: What the HTML, Markdown and XML writers write and reject for set_attribute and mark, how the operations matrix tests each declaration, the kept-content cells, and where the JSON, YAML and ARB writers add and remove a block.
keywords: [AttrWriter, CodeSynthesizer, StructureEditor, ContentKeeper, operations matrix, set_attribute, insert_block, delete_block, implementation note]
architecture:
  - ../../architecture/engine/format-system.md
  - ../../architecture/engine/the-change-contract.md
---

# Edit capabilities of the built-in writers

Implements [the format system](../../architecture/engine/format-system.md) and [the change contract](../../architecture/engine/the-change-contract.md).

## Attributes and new codes {#attributes-and-new-codes}

`AttrWriter.WriteAttr` writes a new value into the code's native data, escaped
for its position. It updates the code's attributes to match what the reader
would read, and returns the same runs in the same order. `CodeSynthesizer`
returns both halves of a new code in the form the format's reader would read
them back, including native data, subtype, display and constraints.

The change applier calls these methods when it applies the operation
(`change.WriterCapabilities` passes it the writer). The block therefore
contains the bytes it will be written with, and every write path, including
skeleton replay, writes those bytes. A plugin's writer runs outside the
process. The code it receives has the new value among its attributes, or a new
code has its type and attributes and no data. The plugin's writer then writes
it.

Each declaration also rejects what the writer cannot write, and the rejection
gives the reason:

| Format | Writes | Rejects, with a reason |
| --- | --- | --- |
| HTML | `href` of `link:hyperlink`, `src` of `media:image`; new `fmt:bold` and `fmt:italic` in the elements given by the format's projection of the vocabulary (`<strong>`, `<em>`), and new `link:hyperlink` (`<a href>`) | a title or alt text, which the reader extracts as a separate block; a new code in an attribute value, the document title or a textarea; a link inside or around a link or a button, whether that element is a code of the block or markup around the block |
| Markdown | the destination of an inline link or image; new `**…**`, `*…*` and `[…](href)` | a reference link, whose destination is in a definition that other links may share; an autolink; a title, which is text of the block; a link after a `!`, which would read as an image; markup that a backslash in the text would escape; emphasis that CommonMark would not read as emphasis, such as one starting with a space; a new code in a code span or a literal block |
| XML | any attribute recorded on an inline element's code (`*` for every type and attribute) | an attribute that the element does not already have, because the format has no schema that lists the allowed attributes; a namespace declaration; an attribute that the reader extracts as a block; an attribute that the reader reads as an instruction |

The XML reader records on an inline element's code the attributes that
`set_attribute` can change, so a read shows them. It leaves out attributes
whose value controls how the document is read: `xml:lang`, `xml:space` and the
other `xml:` attributes, the ITS attributes, and any attribute that a rule of
the reader's configuration or of the document's ITS rules selects, tests or
points at. A change to one of those would change what the next read extracts.

The Markdown writer parses a new code's markup in place, with the text around
it, using the reader's parser. It writes the code only where the markup reads
back as that code over exactly the range, and where every other piece of markup
in the block reads as before. The rejections in the table give specific reasons
for the common causes. The parse rejects any other case. In a table cell, a
link's destination writes a pipe as `\|`, and the reader reads it without the
backslash, so a destination set with a pipe reads back as set.

Some edits change a block's codes and leave its text as read (a
`set_attribute`, a `mark`). The HTML writer writes such an edit as a patch of
the block's own bytes. It replaces each changed code's markup and inserts each
new code at its place in the text. Line breaks, indentation, and characters
that the reader normalized or the encoding pass would rewrite keep the
document's original form.

The operations matrix tests every declaration. `TestCapabilityMatrix`
(`core/formats/opsmatrix_capabilities_test.go`) reads a fixture, applies the
operation through the change applier with the writer's capabilities, and
writes the document through the same writer. It asserts two things: the output
is the input with exactly the cell's change, written and escaped as the cell
specifies; and every block reads back as the operation left it. Each `mark`
cell also runs as a `set_content` that includes the new code in a runs
payload. Rejection cells assert the reason and an unchanged document.

`TestCapabilityMatrixCoversEveryDeclaration` fails the build when a built-in
writer declares an attribute, a type, a structural operation or a native
operation that no cell tests. A wildcard attribute declaration counts as tested
only when cells pass on two attributes and one cell rejects an attribute.

## Kept content {#kept-content}

A writer also declares which parts of a block's content its format drops. For
example, a Markdown paragraph has no white space at its ends. A paragraph
written with a space after its last word reads back without it.

Such a writer implements `format.ContentKeeper` (`core/format/kept.go`).
`KeptRuns` returns the part of a block's runs that the format keeps, and
returns the reader's content unchanged. The file home reports this for each
edition in a file of the format (`change.Place.Keeps`). Consider a
`set_content` or `replace_text` whose content, reduced to what the format
keeps, equals the content in the file. It is reported as `unchanged`, and
nothing is written.

A writer that does not implement `ContentKeeper` declares that its format keeps
content whole. A write that leaves its file's bytes unchanged is then rejected
as a dropped change.

The kept-content cells of the operations matrix
(`core/formats/opsmatrix_kept_test.go`) write each built-in format's fixture
with a space or a line break at one end of every block. They require the format
to read it back whole, or as `KeptRuns` returns it.

## Adding and removing blocks {#adding-and-removing-blocks}

A new block goes where a reader would look for its key path. Readers treat a
value in a nested object and a value under a flat dotted key the same way
(`nav.checkout`). The writer therefore puts the new key in the deepest object
or mapping that matches the start of its key path, beside its anchor or at the
end. It creates any objects or mappings in the path that the document lacks.
In an object that already uses flat dotted keys, the rest of the path becomes
one key. An anchor outside that object is rejected.

The JSON, YAML and ARB writers declare both operations:

- JSON adds a member with the indentation, line breaks and colon spacing that
  the object already uses. A new object follows the same layout one level
  deeper. JSON removes a member together with the comma before or after it, and
  any comment that ends on the member's own line. A value in an array is
  identified by its position and is never added or removed. Some configurations
  read a block's note, id or metadata from neighbouring members (`note_rules`,
  `id_rules`, `use_id_stack`, `generic_meta_rules`, `maxwidth_rules`). These
  configurations declare neither operation. Under `use_full_key_path`, a name
  such as `/nav/home` is read as the key path it spells.
- YAML adds a line at the indentation of the mapping's keys. The line goes
  after every line of the anchor's value, or above the comment directly over
  the key it precedes. YAML removes a key's lines together with that comment,
  which the reader reads as the block's note, and leaves every other comment in
  place. YAML rejects a key in these positions: in a flow mapping, on a
  sequence item's dash line, reached through an alias, with an anchor, or
  inside a node with an anchor. A new key or value is written plain when YAML
  1.2 and YAML 1.1 parsers both read it back as the same string, and
  double-quoted otherwise (`yes`, `off`, `1:20`). Removing a mapping's last key
  leaves `{}`, after the mapping's tag.
- ARB keeps a message's `@` metadata beside the message. A message added after
  another goes after that message's metadata. A message added before another
  goes before the metadata that precedes it. A removed message takes its
  metadata with it. An id that starts with `@` is rejected.
