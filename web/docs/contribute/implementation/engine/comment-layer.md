---
sidebar_position: 17
id: comment-layer
title: "Note: The comment layer (core/comment)"
description: How each comment provider locates comments in Go, plugin languages, YAML, XML, HTML, Markdown, MDX, PO and properties files, how directives are set aside, how a comment is rewritten and held to its formatter, and the canaries that guard a rewrite.
keywords: [core/comment, comment provider, directives, comment rewrite, Contain, formatter, write canary, sourcecode plugin, implementation note]
architecture:
  - ../../architecture/engine/format-system.md
  - ../../architecture/engine/execution-trust.md
---

# The comment layer

Implements [the format system](../../architecture/engine/format-system.md) and [Execution trust](../../architecture/engine/execution-trust.md).

The comment layer (`core/comment`) locates each comment with a half-open byte
span and an inclusive line range, and builds a block from it for checking.

## The Go provider {#the-go-provider}

A file that no format reader covers is passed to the layer through a language provider.
The Go provider uses `go/parser` for positions and `go/doc/comment` for the
interior, from the standard library. It classifies directives, generated files,
the cgo preamble and example output as not addressable, and turns code blocks
and references to declarations into placeholders, so a check reads sentences
only. The parser consumes a list item's marker, so each item opens with a
placeholder of type `list:item` (`comment.TypeListItem`) that keeps one item's
prose apart from the next. A provider is not a format: nothing registers one in the format registry,
and a recipe declares such files with `comments: true` on a content item, which
every path that reads values then passes over (`ResolvedFile.CommentsOnly`).

## Plugin providers {#plugin-providers}

A plugin can supply language providers too. The sourcecode plugin lists the
languages it reads in its manifest, such as TypeScript, Python and CSS, and the
host registers a provider for each language's extensions that sends a file's
bytes to the plugin and reads back the located comments. The plugin parses each
file with the language's tree-sitter grammar, so a marker inside a string, a
template literal, a regular expression, JSX text, a heredoc or an unquoted CSS
`url()` is content. It sets aside the directives the language's tools read, such
as `eslint-disable`, `# noqa`, `# shellcheck` and the shebang, every comment in
a file whose header marks it as generated, and blank comment lines. In
TypeScript and JavaScript a `/** */` block is a doc comment only when nothing
but whitespace separates it from a declaration, and its tags, inline links and
code spans are placeholders. In Rust `///` and `/** */` document the item after
them and `//!` and `/*! */` the module they sit in. Java's Javadoc and C#'s XML
documentation comments document the declaration after them, and their HTML and
XML tags are placeholders. C and C++ files are also read by a lexical scan that
shares nothing with the grammar, and a file is located only when the tree
reports a comment at exactly the spans the scan reads. A file whose macros leave
syntax errors in the tree is still located, and one where the grammar misplaces
any comment is not. A comment has the subject `comment` and documents nothing
when the declaration it documents, or one its subject path names, holds a
syntax error. A Ruby file
the sourcecode format reads has its declared comments read through the same
plugin's comment provider, beside the format's strings: a format that supplies
no comments of its own falls back to the provider for the file's language. A file the grammar cannot parse whole is not
located, and its comment check did not run. The canary comes from
the plugin's manifest and goes through the plugin beside every real file. When no
installed plugin reads a declared file's language, a check over the project
reports the file unread and names the plugin to install.

## Format providers {#format-providers}

A format whose reader parses a file can supply that file's comments too. Such a
provider scans the bytes and rejects a document when its scan and the
format's parser find different comments, so a comment is never placed approximately. The
YAML format scans for comments outside quoted scalars and block scalar bodies,
and holds the scan to the comment lines the YAML parser reports.

Every format whose reader reads a plain XML file shares the XML format's
provider, registered under each format's own name. It scans for `<!-- -->`
outside tags, CDATA sections, processing instructions and declarations, and
checks each comment against the offsets `encoding/xml` reports. It rejects a document
the parser rejects, such as one holding `--` inside a comment, which the XML
specification forbids, and one with a comment inside its DOCTYPE, which the
parser reads as part of the declaration. Each comment is named for the element
it sits on, as in `comment/resources/string[greeting]`. A line of commented-out
markup becomes a placeholder, and the suppressions Prettier, the JetBrains IDEs
and ReSharper read are directives. A format that keeps its XML inside an archive
supplies no comments, because a comment there has no span in the file.

The HTML format reads comments by the HTML tokenizer's rules. It scans for
`<!--` outside tags, doctypes, bogus comments and the text of raw text elements
such as `<script>`, `<style>` and `<textarea>`, closes a comment on `-->` or
`--!>`, and reads `<!-->` and `<!--->` as empty comments. It holds each comment
to the offsets the `x/net/html` tokenizer reports, and to the comments the HTML
parser finds, which reads SVG and MathML content by rules of its own. It rejects
a document where the three results differ, and one that ends inside a comment. A comment
is named for the element that follows it, as in `comment/p[greeting]`.
Conditional comments, server-side includes, markdownlint instructions and the
markers React writes into a page it renders on the server are directives.

The Markdown format reads a document as its reader does, with front matter set
aside and the body parsed by the Markdown parser. A comment is an inline HTML
comment, or a comment inside an HTML block, which the HTML format's scan
locates. Every `<!--` in the body must open one of those or sit in content, such
as a code span, a fenced or indented code block, an HTML tag or a backslash
escape, or the document is refused. So is a comment closing on `--!>`, which the
Markdown parser and an HTML parser close in different places. A comment is named
for the section it sits in, as in `comment/install/from-homebrew`. The
Docusaurus `truncate` marker, kapi's `kapi:owned` mark on its rules files and
the `kapi:rules` and `kapi:voice` sections earlier versions wrote, the
markers of a generated region and markdownlint and Prettier instructions are
directives.

The MDX format reads a document with its reader's own scan, which separates
Markdown from ESM statements, JSX elements and top-level expressions. A comment
is a top-level expression that holds one `/* */` comment, such as
`{/* A note. */}`. Every `{/*` and `<!--` in the file must open such a comment,
sit inside one, or sit in content: code or front matter in a Markdown span, which
the Markdown format reads, code in the Markdown children of a JSX element, or an
ESM statement. A document with an expression
comment inside a JSX element or a paragraph, an HTML comment, which MDX does not
allow, or an expression holding more than one comment is rejected. A file whose
first comment contains `DO NOT EDIT` is generated, and its comments are
set aside as generated. Prettier, Docusaurus `truncate`, markdownlint and ESLint
instructions are directives.

The PO format reads a comment as a line that opens with `#`, other than an
obsolete entry's `#~` line, and holds its scan to the comments the PO reader
parses. Translator comments are prose, named for the entry they sit in, as in
`comment/menu/Goodbye`. An extracted comment (`#.`) is rewritten by the next
extraction and set aside as generated, and references, flags and a previous
msgid are read by gettext's tools and set aside as directives. A file the
reader reads transcoded, such as one in UTF-16, is refused, since a span in the
text the reader reads is not a span in the file.

The properties format reads a comment as a line that opens with `#` or `!`
outside a value's continuation, holds its scan to the lines the properties
reader reads as comments, and names each comment for the key that follows it.
Okapi's extraction directives, such as `#_skip`, and IntelliJ's
`# suppress inspection` are directives.

## Declaring comments in a recipe {#declaring-comments-in-a-recipe}

For a file its reader parses, `comments: true` adds the comment blocks to the
reader's blocks for checking, and the file converges through its reader
unchanged. `comments: {only: true}` makes the comment blocks the file's whole
content: the format's provider locates them, the reader never reads the values,
and a check that requests reader validation reports it unsupported. One
predicate, `ResolvedFile.CommentsOnly`, holds for such a file and for a file no
reader covers, and every path that reads values passes over the file by it:
extraction and drift detection (`project.ExtractToBlockStore`,
`project.CompareSourceStamps`), convergence, flow runs, merge, `kapi extract`,
the source and target units behind coverage, the plan and the ship gates, the
implicit inputs of `kapi inspect --stats` and `kapi inspect`, and the scan a push reads.
A check reads such a file through `checkFormats.commentsOnly` and a source
unit narrowed by `VerifyUnit.OnlyComments`, for which `readSource` reads no
value. A check of files named on the command line or through MCP `check_file`
reads their values too, at the point the content resolves to past the item
(`KapiProject.ContentItemForPath`). An item declared for comments alone claims
the values of no file, wherever the recipe lists it: the first other item that
matches a file claims and reads its values, and `ResolvedFile.CommentItem` names
the item at whose point the comments sit, so a check reads both layers of that
file. Loading rejects `only` beside a target, target languages, a redaction, or
a reader's config or preset. A declared format that supplies no comments leaves the comment check
not run, and a format with no comment formatter reports the formatter as
unsupported.

## The conformance suite {#the-conformance-suite}

Every provider passes one conformance suite, `core/comment/commenttest`. A
provider's test supplies fixtures and its own scan of the same bytes, made
without the provider, and the suite holds what the provider located to that
scan. Each comment sits in exactly one addressable comment or one exclusion. A
span begins at the comment's opening marker and ends with the comment, and its
line range is counted from the bytes. The runs keep no marker, a marker inside a
string or other literal context is never a comment, and the provider's canary
is located with its doubled word flagged by the hygiene check.

## Directives {#directives}

A provider sets aside the directives its language's toolchain reads. The
markers a project's own tools read, such as the `okapi-skip:` lines a contract
audit collects, are declared in the recipe, under `defaults.comments.directives`
or an item's `comments: {directives: [...]}`, and the layer sets them aside for
every provider in the same way (`comment.Locate`). A comment line whose text,
after its comment marker and leading whitespace, starts with a declared marker
is an exclusion with `ReasonDirective` and the marker as its form. A marker
inside a comment splits it. The provider reads the file a second time with the
marker lines blanked, each piece keeps the subject of the comment it came from,
and the layer holds that reading to the first byte for byte: away from the
markers it must locate the same comments with the same bytes, and inside a split
comment its pieces and the markers must hold every byte once. A reading that
disagrees leaves the file's comments unlocated. What a comment documents comes
from the first reading, because blanking a line changes what sits between a doc
comment and its declaration, and a provider may attach it differently in the
second. A provider's share of this is `LineText`, which reads
one comment line and removes its marker. A line inside a delimited comment that
runs over several lines holds no marker of its own, so no declared directive
marks it.

## Governance point and comment marks {#governance-point-and-comment-marks}

A recipe can also place a file's comments at a governance point of their own,
with an item's `comments: {channel: ...}` or `defaults.comments.channel`. A
check then holds each comment block to the voice and terms of that point and
each block the reader extracts to the item's point
([Coordinates and governance](/contribute/architecture/context/coordinates-and-governance)). The
layer marks its blocks (`comment.IsBlock`), and a check uses that mark to tell the two
apart.

A block also records whether its comment documents a declaration
(`comment.doc`) and whether it documents the package or module its file belongs
to (`comment.package`, `comment.PackageDoc`). The Go provider and the sourcecode
plugin's Java provider give that comment the subject `package`, and the Rust
provider gives a file's inner doc comment the subject `module`. No other
provider has one. The comment limits a voice profile sets
([Checks](/framework/checks#the-check-families)) read both marks to choose the
limit a comment is held to. `File.LineKinds` classifies each line of a file
from the spans a provider located, as code, comment, package doc, set aside or
blank, and the density limit counts a change's added lines with it.

## Rewriting a comment {#rewriting-a-comment}

A comment can also be rewritten. A provider that implements `comment.Rewriter`
renders prose into its language's comment syntax, and `comment.Rewrite` holds
the result to `comment.Contain` before anything is written. Contain requires
every byte before and after the comment's span to be identical. The provider
must locate the rewritten file with the same comments and set-aside lines, moved
by the rewrite and otherwise equal. The rewritten comment must sit on the same
subject, with the same deprecation marker and the same placeholders: code
blocks, links, references and list items. Where the language has a formatter,
it must agree with the rewritten comment and with every comment it agreed with
before, and it must leave as they are the lines of the file it left as they were
before. The last rule holds code a formatter aligns with a comment, such as the
body of a one-line function after a `/* */` comment in its signature. A rewrite
that fails any of these is refused with a reason, and nothing is written.

The Go provider rewrites line comments and `/* */` comments. It keeps a line
comment's indentation and line ending, and writes each line with the marker
gofmt uses. It reflows a paragraph or list item only when one of its lines is
wider than the comment's widest line, or 80 columns, whichever is wider. A
comment in the position gofmt reformats as a doc comment goes through
`go/doc/comment`'s printer, as gofmt does. Directives, generated files, the cgo
preamble and example output are not addressable, and a refusal names what the
file sets aside.

A `/* */` comment is written in the layout it already has, which
`comment.ParseLayout` reads from its bytes: the delimiters as written, such as
`/**`, the space beside them, whether text starts on the opener's line or ends
on the closer's, the prefix each line below the opener's opens with, such as a
line of ` * `, how an empty line between paragraphs is written, the blank lines
above and below the text, and the line ending. The text of the comment is what
remains, and the Go provider reads the comment's prose from that same text, so
a check and a rewrite read one comment the same way. Rendering a comment's own
text in its layout reproduces its bytes. A delimited comment ends at the first
`*/`, so text holding `*/`, or text whose first character completes one with
the prefix before it, is refused as `terminator`. No escape for `*/` exists
inside a Go comment, and a rewrite that changed the text to avoid it would write
prose nobody wrote. A comment made of several comments, such as a `/* */`
comment beside line comments in one group, has no one layout and is refused as
`layout`. `TestProseP3_go` rewrites every Go comment in the repository with its
own prose, and `TestProseP4_go` does the same for every `/* */` comment in the
repository and in the Go toolchain's source tree, and requires each file to
stay byte-identical.

## Rewriting a plugin language's comment {#rewriting-a-plugin-languages-comment}

A comment in a language the sourcecode plugin reads is written when the plugin's
manifest declares that language writable (`rewrite` on a `capabilities.comments`
entry). The host writes it, never the plugin. It reads the comment's layout from
the file's bytes through the markers the manifest names, `comment.ParseLayout`
for a delimited comment and `comment.ParseLineLayout` for a group of line
comments, renders the text into that layout and splices it in. `Contain` then
has the plugin locate the rewritten file through `LocateComments`, so the check
a rewrite is held to runs in the plugin's grammar and shares no code with the
renderer. The text is not reflowed, and the entry's `width` does not apply.

Such a rewrite is held to the formatter the file's project uses, which runs in
the host because its configuration and ignore files belong to the project and
the plugin receives only bytes. The host looks for the marker files each formatter
the manifest lists, such as `.prettierrc` or a `vite.config.ts` that loads
vite-plus, in the file's directory and the directories above it, and runs the
nearest one's command on the file's bytes, from `node_modules/.bin` or `PATH`.
The path it gives the formatter has its symbolic links resolved, since a
formatter matches its ignore files against that path. Before its output is
trusted, the formatter must rewrite the manifest's formatter canary at the
file's own path. A formatter that is not configured, not installed, or leaves the
canary as it is did not run: `Contain` returns `comment.ErrFormatterNotRun`, and
the entry reports did-not-run with the reason `formatter` and writes nothing. A
check of a file in such a language does not run the formatter, which it reports
as unsupported.

## The formatter under execution trust {#the-formatter-under-execution-trust}

Running that formatter runs code the project controls. The project can install
the executable in `node_modules/.bin`, and a formatter installed anywhere loads
the project's configuration: prettier imports a JavaScript configuration file and
the plugins a `.prettierrc` names, and the vite-plus `oxfmt` evaluates
`vite.config.ts`. So the formatter is an exec site under execution trust
([Execution trust](../../architecture/engine/execution-trust.md)), decided when an edit would run it. Its record
is keyed by the configuration file that selected it, and its digest holds the
formatter's name and command, the resolved executable's bytes and that file's
bytes, so a new executable or an edited configuration requires a new trust decision. The digest also
holds the interpreter that runs the executable and every configuration file the
formatter can load between the edited file and that file; what that code imports
is outside it. `kapi apply` runs the formatter under `KAPI_TRUST_EXEC`, on a
recorded allow, or after asking a person at a terminal, whose answer it records,
and a change-set read from standard input leaves no one to ask. Comment edits
run through `kapi apply` alone, so the agent surface starts no formatter: an
agent that may write files can write the configuration a formatter loads.
Without trust the edit
did not run, with the reason `formatter`, and no formatter process starts. When
the host looks for the executable on `PATH`, it skips an entry that is not an
absolute path, since such an entry names a directory relative to the working
directory, and a not-installed detail lists the entries it skipped. A Go comment
is held to `go/format`, the library gofmt is built on, inside the kapi binary, so
a Go edit runs no formatter executable.

## TypeScript, TSX and JavaScript {#typescript-tsx-and-javascript}

TypeScript, TSX and JavaScript are declared writable. A JSDoc block's tags,
their types and names, and its `{@link}` references are placeholders, so a
rewrite that drops or adds one is refused as `structure`. An entry naming a file
whose comments only a plugin reads, when no such plugin is installed, did not
run, with the reason `no-reader` and the command that installs the plugin.
`TestProseP3_typescript`, `TestProseP3_tsx` and `TestProseP3_javascript` rewrite
every comment of their language in the repository with its own prose, through
the plugin, and require each file to stay byte-identical.

Each comment form their code uses is rewritten in the layout it is written in:
groups of line comments and comments after code, `/* */` comments on one line
or several, JSDoc blocks including those whose text starts on the opener's line,
and comments inside JSX (`{/* */}`). Text holding `*/` is refused in each
delimited form and written in a line comment, where it closes nothing. A legacy
HTML-like comment (`<!--`) in a script opens with no delimiter the manifest
declares, so it has no layout to keep and is refused as `layout`; no code in
this repository writes one. `TestProseP4_typescript`, `TestProseP4_tsx` and
`TestProseP4_javascript` rewrite each form with exact bytes, with the plugin
reading the result and oxfmt agreeing with the file.

## Applying a rewrite {#applying-a-rewrite}

`kapi apply` runs the rewrite through a `set_content` operation on the
comment's block, addressed by file and the id a check reports, its `if_match`
the comment's revision (`r:` and the first sixteen hex digits of the
fingerprint); MCP `apply_edits` rejects a comment as `unsupported`. A check gives each finding on a
comment `location.comment_sha256`, the SHA-256 of the comment's bytes
(`comment.Fingerprint`), and the entry carries it back as the guard: a comment
whose bytes differ is refused as changed, and one that only moved to other
lines is rewritten where it now sits. An entry may carry the prose as it was
read, `current_text`, instead, and an entry with neither guard is rejected
before any entry is applied. Before the first comment of a language is written
in a run, `comment.VerifyRewriter` runs a write canary: a known comment
rewritten with its own prose must stay byte-identical, and a known-bad text, a
rewrite guarded by a fingerprint the comment does not have, and a splice one
byte before the comment must each be refused. A language with `/* */` comments
adds one to the canary, which must also rewrite to itself, and text holding its
closer must be refused as `terminator`. When the
canary fails, no comment of that language is written. A file's edits apply from
its last comment to its first, the file is read again before it is written, and
a check scoped to the written change comes back with the result.
