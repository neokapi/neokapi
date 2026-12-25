---
sidebar_position: 17
id: comment-layer
title: "The comment layer (core/comment)"
description: How each comment provider locates comments in Go, plugin languages, YAML, XML, HTML, Markdown, MDX, PO and properties files, how directives are set aside, how a comment is rewritten and checked against its formatter, and the canaries that guard a rewrite.
keywords: [core/comment, comment provider, directives, comment rewrite, Contain, formatter, write canary, sourcecode plugin, implementation note]
architecture:
  - ../../architecture/engine/format-system.md
  - ../../architecture/engine/execution-trust.md
---

# The comment layer

Implements [the format system](../../architecture/engine/format-system.md) and [Execution trust](../../architecture/engine/execution-trust.md).

The comment layer (`core/comment`) locates each comment with a half-open byte
span and an inclusive line range, and builds a block from it for checking.

## Go provider {#the-go-provider}

A file that no format reader covers goes to the layer through a language
provider. The Go provider uses two standard library packages: `go/parser` for
positions and `go/doc/comment` for the comment text. It classifies directives,
generated files, the cgo preamble and example output as not addressable. It
turns code blocks and references to declarations into placeholders, so a
check reads only sentences. The parser consumes the marker of a list item. So
each item starts with a placeholder of type `list:item` (`comment.TypeListItem`),
which separates the prose of one item from the next.

A provider is a separate thing from a format, and the format registry has no
entry for it. A `kapi.yaml` declares such files with `comments: true` on a content
item. Every path that reads values then skips the file
(`ResolvedFile.CommentsOnly`).

## Plugin providers {#plugin-providers}

A plugin can also supply language providers. The sourcecode plugin lists its
languages in its manifest, such as TypeScript, Python and CSS. For the
extensions of each language, the host registers a provider. The provider sends
the file's bytes to the plugin and reads back the located comments.

The plugin parses each file with the tree-sitter grammar of its language. So a
marker inside a string, a template literal, a regular expression, JSX text, a
heredoc or an unquoted CSS `url()` counts as content. The plugin sets aside:

- the directives that the language's tools read, such as `eslint-disable`,
  `# noqa`, `# shellcheck` and the shebang;
- every comment in a file whose header marks it as generated;
- blank comment lines.

Doc comments differ by language:

- In TypeScript and JavaScript, a `/** */` block is a doc comment only when
  only whitespace separates it from a declaration. Its tags, inline links and
  code spans become placeholders.
- In Rust, `///` and `/** */` document the next item. `//!` and `/*! */`
  document the enclosing module.
- Java's Javadoc and C#'s XML documentation comments document the next
  declaration. Their HTML and XML tags become placeholders.

C and C++ files are also read by a lexical scan that is independent of the
grammar. kapi locates a C or C++ file only when the tree reports a comment at
exactly the spans that the scan finds. If macros leave syntax errors in the
tree, the file is still located. If the grammar misplaces any comment, the
file is not located. A comment gets the subject `comment` and documents
nothing when its declaration, or a declaration in its subject path, contains a
syntax error.

For a Ruby file that the sourcecode format reads, the same plugin's comment
provider reads its declared comments, next to the format's strings. A format
that supplies no comments of its own falls back to the provider for the file's
language. If the grammar cannot parse a whole file, the file is not located,
and its comment check reports that it did not run. The canary comes from the
plugin's manifest and goes through the plugin together with every real file.
If no installed plugin reads the language of a declared file, a project check
reports the file as unread and gives the plugin to install.

## Format providers {#format-providers}

A format whose reader parses a file can also supply the file's comments. Such
a provider scans the bytes. It rejects a document when its scan and the
format's parser find different comments, so every comment is placed exactly.
The YAML format scans for comments outside quoted scalars and block scalar
bodies. It checks the scan against the comment lines that the YAML parser
reports.

Every format whose reader reads a plain XML file shares the provider of the
XML format, registered under the name of each format. The provider scans for
`<!-- -->` outside tags, CDATA sections, processing instructions and
declarations. It checks each comment against the offsets that `encoding/xml`
reports. It rejects a document that the parser rejects. Examples are a
document with `--` inside a comment, which the XML specification forbids, and
a document with a comment inside its DOCTYPE, which the parser reads as part
of the declaration. Each comment's id comes from the element it
belongs to, as in `comment/resources/string[greeting]`. A line of commented-out markup
becomes a placeholder. The suppressions that Prettier, the JetBrains IDEs and
ReSharper read are directives. A format that stores its XML inside an archive
supplies no comments, because a comment there has no span in the file.

The HTML format reads comments by the rules of the HTML tokenizer. It scans
for `<!--` outside tags, doctypes, bogus comments and the text of raw text
elements such as `<script>`, `<style>` and `<textarea>`. It closes a comment
on `-->` or `--!>`, and reads `<!-->` and `<!--->` as empty comments. It
checks each comment against two other results: the offsets that the
`x/net/html` tokenizer reports, and the comments that the HTML parser finds.
The parser reads SVG and MathML content by its own rules. The provider rejects
a document where the three results differ, and a document that ends inside a
comment. Each comment's id comes from the next element, as in
`comment/p[greeting]`. Conditional comments, server-side includes,
markdownlint instructions and the markers that React writes into a
server-rendered page are directives.

The Markdown format reads a document in the same way as its reader. It sets
the front matter aside, and the Markdown parser parses the body. A comment is
an inline HTML comment, or a comment inside an HTML block, which the HTML
format's scan locates. Every `<!--` in the body must open one of those, or be
part of content such as a code span, a fenced or indented code block, an HTML
tag or a backslash escape. Otherwise the provider rejects the document. It
also rejects a comment that closes on `--!>`, because the Markdown parser and
an HTML parser close it in different places. Each comment's id comes from its
section, as in `comment/install/from-homebrew`. These are directives:

- the Docusaurus `truncate` marker;
- kapi's `kapi:owned` mark on its rules files, and the `kapi:rules` and
  `kapi:voice` sections that earlier versions wrote;
- the markers of a generated region;
- markdownlint and Prettier instructions.

The MDX format reads a document with its reader's own scan. The scan separates
Markdown from ESM statements, JSX elements and top-level expressions. A
comment is a top-level expression with one `/* */` comment, such as
`{/* A note. */}`. Every `{/*` and `<!--` in the file must open such a
comment, be inside one, or be part of content. Content here means code or
front matter in a Markdown span, which the Markdown format reads, code in the
Markdown children of a JSX element, or an ESM statement. The provider rejects
a document with any of these:

- an expression comment inside a JSX element or a paragraph;
- an HTML comment, which MDX does not allow;
- an expression with more than one comment.

If the first comment in a file contains `DO NOT EDIT`, the file is generated,
and its comments are set aside as generated. Prettier, Docusaurus `truncate`,
markdownlint and ESLint instructions are directives.

The PO format reads a comment as a line that starts with `#`, except the `#~`
line of an obsolete entry. It checks its scan against the comments that the PO
reader parses. Translator comments are prose, and each one's id comes from its
entry, as in `comment/menu/Goodbye`. The next extraction rewrites an extracted
comment (`#.`), so the provider sets it aside as generated. gettext's tools
read references, flags and a previous msgid, so the provider sets them aside as
directives. The provider rejects a file that the reader transcodes, such as a
file in UTF-16, because a span in the transcoded text is not a span in the
file.

The properties format reads a comment as a line that starts with `#` or `!`
outside a value's continuation. It checks its scan against the lines that the
properties reader reads as comments. Each comment's id comes from the next key.
Okapi's extraction directives, such as `#_skip`, and IntelliJ's
`# suppress inspection` are directives.

## Declaring comments in a `kapi.yaml` {#declaring-comments-in-a-recipe}

For a file that its reader parses, `comments: true` adds the comment blocks to
the reader's blocks for checking. Its reader still reads
and writes the file. `comments: {only: true}` makes the comment blocks the whole content
of the file. The format's provider locates them, and the reader never reads
the values. A check that requests reader validation reports it as unsupported.

One predicate, `ResolvedFile.CommentsOnly`, is true for such a file and for a
file that no reader covers. Every path that reads values uses it to skip the
file:

- extraction and drift detection (`project.ExtractToBlockStore`,
  `project.CompareSourceStamps`);
- the update loop, flow runs, merge and `kapi extract`;
- the source and target units behind coverage, the plan and the ship gates;
- the implicit inputs of `kapi inspect --stats` and `kapi inspect`;
- the scan that a push reads.

A check reads such a file through `checkFormats.commentsOnly` and through a
source unit narrowed by `VerifyUnit.OnlyComments`. For that unit,
`readSource` reads no value. A check of files given on the command line or
through MCP `check_file` also reads their values, at the point the content
resolves to beyond the item (`KapiProject.ContentItemForPath`).

An item declared for comments alone never claims the values of a file,
wherever `kapi.yaml` lists it. The first other item that matches the file
claims and reads its values. `ResolvedFile.CommentItem` returns the item that
sets the point for the comments, so a check reads both layers of that file.
Loading rejects `only` together with a target, target languages, a redaction,
or a reader's config or preset. If a declared format supplies no comments, the
comment check does not run. If a format has no comment formatter, the check
reports the formatter as unsupported.

## Conformance suite {#the-conformance-suite}

Every provider passes one conformance suite, `core/comment/commenttest`. A
provider's test supplies fixtures and its own scan of the same bytes, made
without the provider. The suite compares what the provider located with that
scan. It checks these rules:

- Each comment is in exactly one addressable comment or one exclusion.
- A span starts at the comment's opening marker and ends with the comment.
- The line range is counted from the bytes.
- The runs contain no marker.
- A marker inside a string or other literal context is never a comment.
- The provider locates its canary, and the hygiene check flags the canary's
  doubled word.

## Directives {#directives}

A provider sets aside the directives that its language's toolchain reads. A
project's own tools may read other markers, such as the `okapi-skip:` lines
that a contract audit collects. You declare these in `kapi.yaml`, under
`defaults.comments.directives` or an item's `comments: {directives: [...]}`.
The layer then sets them aside in the same way for every provider
(`comment.Locate`). Take the text of a comment line after its comment marker
and leading whitespace. If that text starts with a declared marker, the line
is an exclusion with `ReasonDirective` and the marker as its form.

A marker inside a comment splits the comment. The provider reads the file a
second time with the marker lines blanked. Each piece keeps the subject of the
comment it came from. The layer compares the second reading with the first,
byte for byte. Away from the markers, both readings must locate the same
comments with the same bytes. Inside a split comment, the pieces and the
markers together must cover every byte exactly once. If the readings differ,
the file's comments stay unlocated. The subject of each comment comes from the
first reading. Blanking a line changes the text between a doc comment and its
declaration, so a provider may attach the comment differently in the second
reading. The provider's part of this work is `LineText`, which reads one
comment line and removes its marker. A line inside a multi-line delimited
comment has no marker of its own, so a declared directive never matches it.

## Governance point and comment marks {#governance-point-and-comment-marks}

A `kapi.yaml` can also place a file's comments at a separate governance point, with
an item's `comments: {channel: ...}` or `defaults.comments.channel`. A check
then applies the voice and terms of that point to each comment block. It
applies the item's point to each block that the reader extracts
([Coordinates and governance](/contribute/architecture/context/coordinates-and-governance)).
The layer marks its blocks (`comment.IsBlock`), and a check uses that mark to
tell the two kinds apart.

A block also records whether its comment documents a declaration
(`comment.doc`), and whether it documents the package or module of its file
(`comment.package`, `comment.PackageDoc`). The Go provider and the sourcecode
plugin's Java provider give that comment the subject `package`. The Rust
provider gives a file's inner doc comment the subject `module`. Other
providers do not set this subject. The comment limits of a voice profile
([Checks](/framework/checks#the-check-families)) use both marks to choose the
limit for a comment. `File.LineKinds` classifies each line of a file from the
spans that a provider located: code, comment, package doc, set aside or blank.
The density limit uses it to count the lines that a change adds.

## Rewriting a comment {#rewriting-a-comment}

A comment can also be rewritten. A provider that implements `comment.Rewriter`
renders prose into the comment syntax of its language. Before anything is
written, `comment.Rewrite` checks the result with `comment.Contain`. Contain
applies these rules:

- Every byte before and after the comment's span must be identical.
- The provider must locate the same comments and set-aside lines in the
  rewritten file. They may move because of the rewrite, and must otherwise be
  equal.
- The rewritten comment must have the same subject, the same deprecation
  marker and the same placeholders: code blocks, links, references and list
  items.
- Where the language has a formatter, the formatter must accept the rewritten
  comment and every comment it accepted before. It must also leave unchanged
  every line of the file that it left unchanged before.

The last rule protects code that a formatter aligns with a comment, such as
the body of a one-line function after a `/* */` comment in its signature. If a
rewrite breaks any rule, kapi rejects it with a reason and writes nothing.

The Go provider rewrites line comments and `/* */` comments. It keeps the
indentation and line ending of a line comment, and writes each line with the
marker that gofmt uses. It reflows a paragraph or list item only when one of
its lines is wider than the limit. The limit is the comment's widest line or
80 columns, whichever is wider. A comment in a position that gofmt reformats
as a doc comment goes through the printer of `go/doc/comment`, as gofmt does.
Directives, generated files, the cgo preamble and example output are not
addressable. When kapi rejects a rewrite of one of them, the reason gives what
the file sets aside.

kapi writes a `/* */` comment in its existing layout. `comment.ParseLayout`
reads the layout from the comment's bytes. The layout consists of:

- the delimiters as written, such as `/**`, and the space next to them;
- whether the text starts on the opener's line, or ends on the closer's line;
- the prefix at the start of each line below the opener, such as ` * `;
- how an empty line between paragraphs is written;
- the blank lines above and below the text;
- the line ending.

The rest is the comment's text. The Go provider reads the comment's prose from
that same text, so a check and a rewrite read a comment in the same way.
Rendering a comment's own text in its layout reproduces its bytes. A delimited
comment ends at the first `*/`. So kapi rejects, as `terminator`, text that
contains `*/`, or text whose first character forms `*/` with the prefix before
it. Go comments have no escape for `*/`. A rewrite that changed the text to
avoid `*/` would write prose that nobody wrote. A comment made of several
comments, such as a `/* */` comment next to line comments in one group, has
no single layout, and kapi rejects it as `layout`. `TestProseP3_go` rewrites
every Go comment in the repository with its own prose. `TestProseP4_go` does
the same for every `/* */` comment in the repository and in the Go
toolchain's source tree. Both tests require each file to stay byte-identical.

## Rewriting a plugin language's comment {#rewriting-a-plugin-languages-comment}

kapi writes a comment in a language that the sourcecode plugin reads when the
plugin's manifest declares that language writable (`rewrite` on a
`capabilities.comments` entry). The host writes the comment, and the plugin
never does. The host reads the comment's layout from the file's bytes, using
the markers in the manifest. It uses `comment.ParseLayout` for a delimited
comment and `comment.ParseLineLayout` for a group of line comments. It renders
the text into that layout and splices it in. `Contain` then asks the plugin to
locate the rewritten file through `LocateComments`. So the rewrite check runs
in the plugin's grammar and shares no code with the renderer. The text is not
reflowed, and the entry's `width` does not apply.

Such a rewrite is checked against the formatter of the file's project. The
formatter runs in the host, because its configuration and ignore files belong
to the project, and the plugin receives only bytes. For each formatter in the
manifest, the host looks for its marker files, such as `.prettierrc` or a
`vite.config.ts` that loads vite-plus. It searches the file's directory and
the directories above it. It runs the command of the nearest formatter on the
file's bytes, from `node_modules/.bin` or `PATH`. The host resolves symbolic
links in the path it passes to the formatter, because a formatter matches its
ignore files against that path. Before kapi trusts the output, the formatter
must rewrite the manifest's formatter canary at the file's own path. If the
formatter is not configured, is not installed, or leaves the canary unchanged,
it counts as not run. `Contain` returns `comment.ErrFormatterNotRun`. The
entry reports did-not-run with the reason `formatter`, and writes nothing. A
check of a file in such a language does not run the formatter, and reports it
as unsupported.

## Formatter and execution trust {#the-formatter-under-execution-trust}

The formatter runs code that the project controls. The project can install the
executable in `node_modules/.bin`. A formatter installed anywhere loads the
project's configuration. For example, prettier imports a JavaScript
configuration file and the plugins listed in a `.prettierrc`, and the
vite-plus `oxfmt` evaluates `vite.config.ts`. So the formatter is an exec site
under execution trust
([Execution trust](../../architecture/engine/execution-trust.md)). kapi makes
the trust decision when an edit would run the formatter.

The trust record is keyed by the configuration file that selected the
formatter. Its digest covers the formatter's name and command, the bytes of the
resolved executable and the bytes of that configuration file. So a new
executable or an edited configuration requires a new trust decision. The
digest also covers the interpreter that runs the executable, and every
configuration file that the formatter can load between the edited file and the
selecting file. The digest does not cover the modules that this code imports.

`kapi apply` runs the formatter in three cases: under `KAPI_TRUST_EXEC`, on a
recorded allow, or after it asks a person at a terminal and records the
answer. With a change set read from standard input, there is no one to ask.
Comment edits run only through `kapi apply`, so the agent surface never starts
a formatter. An agent that may write files can write the configuration that a
formatter loads. Without trust, the edit reports did-not-run with the reason
`formatter`, and no formatter process starts.

When the host looks for the executable on `PATH`, it skips any entry that is
not an absolute path, because such an entry is relative to the working
directory. The not-installed detail lists the skipped entries. A Go comment is
checked with `go/format`, the library that gofmt is built on, inside the kapi
binary. So a Go edit runs no formatter executable.

## TypeScript, TSX and JavaScript {#typescript-tsx-and-javascript}

TypeScript, TSX and JavaScript are declared writable. In a JSDoc block, the
tags, their types and names, and the `{@link}` references are placeholders.
So kapi rejects, as `structure`, a rewrite that drops or adds one. Consider an
entry for a file whose comments only a plugin reads. If no such plugin is
installed, the entry reports did-not-run with the reason `no-reader` and the
command that installs the plugin. `TestProseP3_typescript`,
`TestProseP3_tsx` and `TestProseP3_javascript` rewrite every comment of their
language in the repository with its own prose, through the plugin. They
require each file to stay byte-identical.

kapi rewrites each comment form in these languages in its existing layout:

- groups of line comments, and comments after code;
- `/* */` comments on one line or several;
- JSDoc blocks, including blocks whose text starts on the opener's line;
- comments inside JSX (`{/* */}`).

kapi rejects text that contains `*/` in each delimited form. It writes such
text in a line comment, where `*/` closes nothing. A legacy HTML-like comment
(`<!--`) in a script starts with a delimiter that the manifest does not
declare. So it has no layout to keep, and kapi rejects it as `layout`. No code
in this repository writes one. `TestProseP4_typescript`, `TestProseP4_tsx` and
`TestProseP4_javascript` rewrite each form with exact bytes. The plugin reads
the result, and oxfmt must accept the file.

## Applying a rewrite {#applying-a-rewrite}

`kapi apply` runs the rewrite through a `set_content` operation on the
comment's block. The operation addresses the block by file and the id that a
check reports. Its `if_match` is the comment's revision: `r:` and the first
sixteen hex digits of the fingerprint. MCP `apply_edits` rejects a comment as
`unsupported`.

A check gives each finding on a comment a `location.comment_sha256`, the
SHA-256 of the comment's bytes (`comment.Fingerprint`). The entry sends it
back as the guard. kapi rejects a comment whose bytes differ as changed. A
comment that only moved to other lines is rewritten at its new position. An
entry may send the prose as it was read, `current_text`, as the guard
instead. kapi rejects an entry with neither guard before it applies any entry.

Before kapi writes the first comment of a language in a run,
`comment.VerifyRewriter` runs a write canary. The canary requires:

- a known comment, rewritten with its own prose, stays byte-identical;
- kapi rejects a known-bad text;
- kapi rejects a rewrite guarded by a fingerprint that the comment does not
  have;
- kapi rejects a splice one byte before the comment.

For a language with `/* */` comments, the canary adds one such comment. It
must also rewrite to itself, and kapi must reject text that contains its
closer as `terminator`. If the canary fails, kapi writes no comment of that
language. kapi applies a file's edits from its last comment to its first. It
reads the file again before it writes it. The result includes a check scoped
to the written change.
