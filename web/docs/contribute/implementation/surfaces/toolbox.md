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
the full kapi command tree. The standalone root owns the application lifecycle
(config load, init, shutdown) so the utility behaves identically however it was
launched.

**As hidden kapi subcommands.** `kapi kgrep`, `kapi ksed`, `kapi kcat`,
`kapi kconv`, and `kapi kdiff` are thin proxies with `DisableFlagParsing` set, so
kapi's persistent flags are *not* merged into them. Each proxy hands its raw
argument list to the very same standalone command the symlink runs. They carry
the k-names verbatim, one spelling everywhere, which also keeps every bare verb
free for something else.

`DisableFlagParsing` is what lets the utilities keep the classic option surface.
Without it, kapi's global `-v` / `-c` / `-q` would shadow the toolbox
shorthands. In standalone form the busybox root never inherits those flags at
all, so the same letters are free to define. The proxies are hidden from
`kapi --help`, which steers users to the dedicated names.

## Batch output and standard input {#batch-output-and-standard-input}

`kconv`'s `-o` becomes a **batch** when it names a directory: a trailing
separator, or a path that already is one. Each input produces one output file
named after its stem with the target extension, and the input sub-tree is
mirrored relative to the deepest directory every input shares. That root is
computed from the *resolved* inputs rather than the arguments, so a
shell-expanded glob and a kapi-expanded one behave alike, and same-named files in
sibling directories cannot collide. Two inputs resolving to one output, and an
output that would land on its own input, are reported and skipped, never
silently overwritten.

With no `FILE`, or when `FILE` is `-`, standard input is read. A terminal stdin
read is raced against the command context, so an interrupt (which the CLI traps
as cancellation rather than letting the signal kill the process) returns cleanly
rather than hanging.
