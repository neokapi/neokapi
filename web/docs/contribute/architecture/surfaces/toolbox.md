---
id: toolbox
sidebar_position: 4
title: "Toolbox utilities"
description: "kcat, kgrep, ksed and kdiff are format-aware versions of cat, grep, sed and diff, and kconv converts between formats. They are busybox-style names for the kapi binary, work on one block-text projection, and use grep-style exit codes."
keywords: [neokapi, architecture decision, toolbox, kcat, kgrep, ksed, kdiff, kconv, busybox, multi-call, block projection, exit codes]
---

import { PipelineDiagram } from "@neokapi/docs-shared";

# Toolbox utilities

## Summary {#summary}

`kcat`, `kgrep`, `ksed`, and `kdiff` are format-aware versions of `cat`,
`grep`, `sed`, and `diff`. They work on the **text inside** any format kapi
reads (a Word document, a JSON catalog, XLIFF, Markdown) instead of on raw
bytes. `kconv` has no classic equivalent. It converts a document into another
format: it passes the blocks, and the role of each block, to a different
format's writer. All five are the **same `kapi` binary under different names**.
The binary dispatches on `argv[0]`, in the style of busybox. Each utility works
on one shared block-text projection and uses the grep-style exit-code
convention.

## Context {#context}

Users often need to read, search, and edit the human-readable content of files
that an editor or a classic Unix tool cannot handle well. A Word document is a
zipped XML container. An XLIFF file mixes source and target inside markup. A
JSON catalog hides strings among keys and structure. `grep` on those byte
streams matches markup and misses content split across runs. `sed` on them
corrupts the structure.

kapi already has the code to do this correctly. It has format detection, readers
that produce blocks, and writers that rebuild structure faithfully through the
skeleton store ([the format system](../engine/format-system.md)). The toolbox
puts that code behind commands that engineers already know by heart.

Two goals shaped the design. **Zero marginal footprint**: the utilities must not
add binaries to build, sign, and distribute. **Fidelity to the classics**: the
options and the exit codes should match what a `grep` or `sed` user expects.
This includes the short option letters that a CLI's global flags would otherwise
take.

## Decision {#decision}

### Multi-call dispatch {#multi-call-dispatch}

The commands are in the shared CLI base (`cli/toolbox*.go`) and are built into
`kapi`. You can run them in two ways.

**As multi-call names.** The build and the Homebrew formula create `kgrep`,
`ksed`, `kcat`, `kconv`, and `kdiff` as symlinks to `kapi`. When the binary runs
under one of these names, it starts a standalone root command for that utility.

**As hidden kapi subcommands.** `kapi kgrep`, `kapi ksed`, `kapi kcat`,
`kapi kconv`, and `kapi kdiff` run the same standalone command. kapi's own
global flags are kept out, so the utilities keep the classic options. These
proxies are hidden from `kapi --help`, which points users to the dedicated
names.

[The toolbox note](/contribute/implementation/surfaces/toolbox#multi-call-dispatch)
describes how the binary dispatches on its program name and how the proxies
keep kapi's flags out.

### One block-text projection {#one-block-text-projection}

Every utility uses the same projection. It streams the document through its
format reader, takes each block part in document order, and works on its text.
This is the only place that defines what "the text" of a file is for the
toolbox.

<PipelineDiagram
  stages={[
    { label: "Input", sub: "file or stdin", role: "io" },
    { label: "Resolve format", sub: "-f, the project, else detection", note: "binary guard on the fallback" },
    { label: "Reader", sub: "DataFormatReader" },
    { label: "Block text", sub: "in document order", role: "annotate", note: "markup is never included" },
    { label: "Utility", sub: "print · match · edit · convert · compare", role: "tool" },
  ]}
  channelLabel=""
  caption="The projection is defined once and shared. Every utility treats the same content as the text of a file, and this matches the rest of the pipeline."
/>

**Format resolution.** An explicit `--format` / `-f` takes priority. Otherwise
the framework's canonical detection cascade runs: first the extension, then
container-aware content sniffing. If nothing matches, it falls back to
plaintext. Standard input has no usable path, so detection for it uses only the
content, through the same detector. A piped Word document or JSON catalog is
still recognised.

**A file of a project.** Inside a project, a utility reads each of the project's
files with the settings that a run reads it with, so both have the same text. The
project is the one around the working directory, or the one in `KAPI_PROJECT`. The
format is the one of the file's collection. The reader takes the format
configuration of `kapi.yaml` for that collection, and the project's encoding and
source language. The file of a translation takes the settings of its source, and a
file in no collection takes the project's defaults for its format. `--format` and
`--encoding` take priority. `kconv` configures its writer too: with the settings of
the collection for the file's own format, and with the project's defaults for
another format. A `kapi.yaml` that does not load is an error for the files of that
project, and has no effect on other files.

**The binary guard.** The plaintext fallback lets extensionless prose work.
Without a limit, it would also make `kcat ~/Downloads/*` print a disk image. The
fallback therefore has a guard. If no format matched the input *and* its bytes
are binary, the utility fails with a dedicated error. Each utility reports this
error per file and then continues with the next one. The rule is git's: a NUL
byte in the first 8000 bytes. Input that starts with a Unicode byte-order mark is
exempt, because UTF-16 and UTF-32 text contains many NUL bytes and the mark
identifies it. The guard is in the single format-resolution helper, so every
utility gets it. It cannot trigger for a format kapi reads, because detection has
already matched those. `-f` bypasses the guard, because it skips detection
entirely.

**Read path** (`kcat`, `kgrep`). The stream helper opens the input, resolves the
format, and calls back for each block in order. `kcat` prints each block's
source text, or a `--target LOCALE` translation, one block per line. `kgrep`
matches each block's text against the pattern. Markup and non-translatable
structure never enter the projection. The text is what a person reads
(`model.RunsReadText`). A character reference that the reader kept as an inline
code, such as `&eacute;`, reads as its character.

**Edit path** (`ksed`). `ksed` reads the document through the change service
([the change contract](../engine/the-change-contract.md)). It compiles each
substitution into `replace_text` operations. The regex runs over each edition's
text with its inline codes left out. It runs over each branch of a plural or
select separately. The codes around a change therefore stay, and a match never
spans a whole plural. A character reference reads as the character it represents,
as in the read path. When a match contains a reference, `ksed` describes the
matched text with a find whose tokens identify the references. The service then
replaces each reference with the text, or keeps it where the replacement still
contains its character. Each operation includes, as `if_match`, the revision
that `ksed` read. The service applies the operations through the file home. The
file home writes through the format's writer with the skeleton connected, so a
faithful format round-trips its structure and only the edited text changes. A
substitution that changes nothing compiles to no operations. Edits apply to the
source unless `--target LOCALE` selects the translation stored in a bilingual
file. With `-i` the file is replaced atomically, with a backup when a suffix is
attached. Without `-i`, the change is applied to a private copy, the copy is
written to standard output, and the file stays unchanged. An archive member is
edited in a separate change set. In-place editing requires a file argument and
rejects stdin. If a format does not support edits, the service rejects the
operation as `unsupported` and the document stays unchanged. `--print-ops`
prints the change set instead of applying it, in the form that `kapi apply`
reads.

**Convert path** (`kconv`). The input is read and then written through a
*different* format's writer. The writer comes from `--to` (a format id or an
extension) or from the `-o` extension. The skeleton store and the source bytes
are connected to the writer **only when the reader and writer are the same
format**. A same-format conversion round-trips faithfully through the skeleton.
A cross-format conversion rebuilds the output from the content model and the
block roles, so the source's byte skeleton never appears in the output. The file
runner applies the same format-match guard. A same-format conversion always
uses the format's registered writer. Only a cross-format conversion to JSON or
YAML switches to the structural writers, which write the blocks as records. The
reason is that a document has no catalog keys for the catalog writers to use. If
the reader declares `format.WriteOnlyReader` (MO), the conversion fails with an
error. If `--to` specifies a format that has a reader and no writer, kconv
rejects the request before it reads any input.

**Compare path** (`kdiff`). Both inputs are projected to block text, and kdiff
**aligns blocks** instead of lines. Structural noise, such as a re-zipped
document, a reflowed container, or a reordered catalog, therefore never shows up
as a diff. Alignment is selected per pair. **Keyed** sides have blocks with stable
semantic keys, such as a JSON key path or an XLIFF unit id. These align by key,
so added, removed, changed, and reordered keys are found directly. A reorder is
reported as *moved*, through a longest-common-subsequence (LCS) pass over the
order of the shared keys. **Positional** sides have ids that only encode
document order. These align by an LCS over the block text, so an inserted
paragraph shows as one added block and does not cause a series of changes.
`--by id|content` overrides the heuristic. The LCS table has a size cap. Past the
cap, kdiff falls back to positional alignment and logs that it did so. One input
plus `--target LOCALE` switches to **coverage mode**. It compares source with
translation within one file and reports untranslated and source-identical
blocks. `kdiff` only reads. It never writes a document back.

The projection consists of the translatable blocks. The utilities therefore use
the content model's definition of what is translatable
([the content model](../foundations/content-model.md)) and do not derive their
own.

### Valid conversion targets {#which-valid-conversion-targets-exist}

A cross-format conversion rebuilds the target from the content model and never
uses a skeleton from another format. The valid `--to` targets are therefore
exactly the **generative, non-interchange** writers. These are declared writer
capabilities in [the format system](../engine/format-system.md).
Skeleton-bound formats (Word, PowerPoint, ODF, IDML, EPUB) can be converted
*from* and cannot be converted *to*. You reach bilingual interchange formats
through `kapi extract` and `kapi merge`
([Bilingual format interop](../multilingual/bilingual-interop.md)) instead of
through conversion. [`kapi formats`](/reference/commands/formats) reports both
capabilities for each format. It reads them from the declarations and does not
load a plugin.

### Flag surface {#flag-surface}

Each utility has its classic options plus a few kapi-specific additions. All of
them accept `--target LOCALE` (work on a translation instead of the source) and
`--format` / `-f`.

- **`kgrep`**: `-i`, `-v`, `-c`, `-n`, `-o`, `-l` / `-L`, `-w`, `-F`, `-r`,
  `-H` / `--no-filename`, repeatable `-e`, `-q`, plus `--color` and `--json`.
- **`ksed`**: repeatable `-e` (`s/regexp/replacement/flags`), `-i` with an
  optional attached backup suffix, `-R` to recurse, `--print-ops`, and `--force`
  to write an edited binary document to a terminal. The
  script supports backreferences, the `g` and `i` flags, and any single-byte
  delimiter. sed's attached-suffix form (`-i.bak`) is normalised before
  dispatch.
- **`kcat`**: `-n`, `--id` (prefix each block with its source id), `-r`, and
  `--json`.
- **`kdiff`**: `--by auto|id|content`, `-q` / `--brief`, `--stat`, `--color`,
  and `--json`. It takes one or two `FILE` arguments instead of a glob, and
  never edits in place.
- **`kconv`**: `-t` / `--to FORMAT`, `-o` / `--output PATH`, `-r`, and
  `--timing`.

Recursion is `-R` on `ksed` and `-r` on the other utilities. Here, matching the
classic tools takes priority over internal consistency. In sed, `-r` means
`--regexp-extended`. If `ksed` used that letter for recursion, a user who asked
for a regexp dialect would rewrite a whole tree without warning. `-r` has no
meaning on `ksed`, so typing it gives an error.

When `kconv`'s `-o` points to a directory, kconv runs a **batch**. It mirrors
the input tree, with one output per input. If two inputs resolve to one output,
or an output would overwrite its own input, kconv reports it and skips that
file. It never overwrites silently. With no `FILE`, or when `FILE` is `-`, kconv
reads standard input, and an interrupt exits cleanly. The batch layout and the
stdin handling are in
[the toolbox note](/contribute/implementation/surfaces/toolbox#batch-output-and-standard-input).

### Grep-style exit codes {#exit-codes-follow-grep}

The utilities report a *result* as an exit status and do not print it as an
error. `kgrep` exits `0` when any block matched, `1` when none matched, and `2`
on an operational problem. A no-match returns the `ErrSilentExit` sentinel, so
the exit status is non-zero and no error line is printed. The CLI runner maps
the sentinel to a non-zero exit and suppresses the message, because the command
has already written its own output, or deliberately wrote none.

`kdiff` uses the same mechanism for the classic `diff` convention. It exits `0`
when the inputs are equivalent, `1` when they differ (or, in coverage mode, when
translation work is pending), and `2` on a problem. It prints the diff first and
then returns the sentinel, so no extra error line follows a valid result.

The whole CLI uses the same set of exit codes
([the kapi CLI](kapi-cli.md)): success, error, usage, gate, and cancellation
mapped to the signal code. Scripts and agent skills can therefore branch on
toolbox results reliably.

## Consequences {#consequences}

- Engineers can grep and sed the *content* of formats that classic tools read only
  as bytes. They need no new binary.
- The utilities reuse the readers, writers, and skeleton store. A faithful format
  therefore round-trips its structure on edit and only the prose changes.
- `kconv` uses the same code to convert between formats. A same-format
  conversion round-trips faithfully. A cross-format conversion maps the
  document's structure through block roles into the target. A Word document
  becomes clean Markdown or HTML without its source packaging.
- `kdiff` compares content instead of bytes. Re-saving a document or reordering
  a catalog produces no diff. Only real prose changes do. The block-shaped change
  set is exactly the input that a re-translation pass uses.
- The projection is defined once, so "the text" is the same for every utility
  and matches the rest of the pipeline.
- With grep-style exit codes, scripts can distinguish "no match" from "error"
  without parsing output. Agent skills depend on the same behaviour
  ([Agent surfaces: MCP and skills](agent-surfaces.md)).

## Related {#related}

- [The content model](../foundations/content-model.md): blocks, which the toolbox projects to text
- [The format system](../engine/format-system.md): readers, writers, writer output modes, and the skeleton store
- [The kapi CLI](kapi-cli.md): the CLI base that contains the utilities, and the exit-code contract they extend
- [Agent surfaces](agent-surfaces.md): the skill that drives the toolbox, and `kapi apply` as the reviewed-edit counterpart of `ksed`
- [Bilingual interop](../multilingual/bilingual-interop.md): where to reach interchange formats instead
- [CLI tools](/toolbox/overview): the user-facing guide to each utility

## Implementation notes {#implementation-notes}

- [Toolbox utilities: dispatch and batch output](../../implementation/surfaces/toolbox.md): multi-call dispatch, kconv batches and stdin
