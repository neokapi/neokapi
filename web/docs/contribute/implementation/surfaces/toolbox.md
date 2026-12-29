---
sidebar_position: 9
title: "Toolbox utilities: dispatch and batch output"
description: "How the kapi binary dispatches the toolbox names (the busybox root and the flag-isolated hidden proxies), how kconv lays out a batch output directory, and how a terminal stdin read stays interruptible."
architecture: ../../architecture/surfaces/toolbox.md
keywords: [toolbox, kgrep, ksed, kcat, kconv, kdiff, busybox, multi-call, implementation note]
---

# Toolbox utilities: dispatch and batch output

Implements [Toolbox utilities](../../architecture/surfaces/toolbox.md).

## Multi-call dispatch {#multi-call-dispatch}

**As multi-call names.** The build and the Homebrew formula create `kgrep`,
`ksed`, `kcat`, `kconv`, and `kdiff` as symlinks to `kapi`. At startup
`cli.BusyboxRoot(app, os.Args[0])` normalises the program name, stripping any
`.exe`, and on a match returns a standalone root for that utility instead of
the full kapi command tree. The standalone root runs the application lifecycle
(config load, init, shutdown). The utility therefore behaves the same way
however it was launched.

**As hidden kapi subcommands.** `kapi kgrep`, `kapi ksed`, `kapi kcat`,
`kapi kconv`, and `kapi kdiff` are thin proxies with `DisableFlagParsing` set.
kapi does not merge its persistent flags into them. Each proxy passes its raw
argument list to the same standalone command that the symlink runs. The
subcommands use the k-names exactly, so each utility has one spelling
everywhere. The bare verbs stay free for other commands.

`DisableFlagParsing` lets the utilities keep their classic options. Without
it, kapi's global `-v` / `-c` / `-q` would shadow the toolbox shorthands. In
standalone form, the busybox root does not inherit those flags, so a utility can
define the same letters. The proxies are hidden from `kapi --help`, so users see
the dedicated names instead.

## The settings of a project {#project-settings}

`App.ReadInProject` resolves the project of the command and puts it into the
context of the run. `App.openText` builds the reader for a document from it, for
`kcat`, `kgrep`, `kdiff`, `kconv` and `kapi inspect --stats`. The project is loaded
for the first file under its root, so the text of a file elsewhere needs no valid
`kapi.yaml`.

`textProjectOf` finds what `kapi.yaml` sets for a file. It uses the functions of
the change service's project layout (`projectChangeLayout`), which `ksed` edits
through: `sourceFile` for a file of a collection, `translationFile` for the file of
a translation, and `formatConfig` for the configuration. A file of a collection is
matched on its own. The collections are expanded only for a path that a `target:`
can spell (`mayNameTranslation`), and once for each run.

## Batch output and standard input {#batch-output-and-standard-input}

`kconv` runs a **batch** when `-o` is a directory: a path with a trailing
separator, or a path that is already a directory. Each input produces one
output file, named after the input's stem with the target extension. The output
mirrors the input sub-tree relative to the deepest directory that all inputs
share.

`kconv` computes that root from the *resolved* inputs, not from the arguments.
A shell-expanded glob and a kapi-expanded glob therefore give the same layout,
and files with the same name in sibling directories cannot collide. `kconv`
reports and skips two inputs that resolve to one output. It also reports and
skips an output that would land on its own input. It never overwrites either
one silently.

With no `FILE`, or when `FILE` is `-`, the utility reads standard input. A
read from a terminal stdin is raced against the command context. The CLI traps
an interrupt as cancellation, so the signal does not kill the process. The read
then returns cleanly instead of hanging.
