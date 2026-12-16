---
sidebar_position: 20
id: exec-trust-record
title: "Note: How the execution-trust digest finds and hashes files"
description: How the trust gate hashes the files a recipe's commands name, reads a relative path against the project root, and decides that a command hands a program code as a string.
keywords: [execution trust, exec surface, ExecSite, WithFacts, InlineCode, digest, implementation note]
architecture: ../../architecture/engine/execution-trust.md
---

# How the execution-trust digest finds and hashes files

Implements [Execution trust](../../architecture/engine/execution-trust.md).

## The files a command names {#the-files-a-command-names}

The record covers the regular files the commands name inside the project, and
the project's id (`host.execSurfaceOf`). A `script_file`, an executable
given by a path, and each argument that resolves to a regular file in the
project (an interpreter's script, as in `node tools/x.js`) are hashed into
the digest through `ExecSite.WithFacts`, the same mechanism the formatter
arm uses for its executable and configuration. A relative path is read
against the project root and through it (`core/rootpath`); a named file
that is or passes through a link out of the project is refused rather than
hashed. The question, the refusal and `kapi trust list` show three groups:
the files checked by content; what the commands name and kapi does not
check (a directory, as in `node lib`); and the commands that hand a program
code as a string, whose files kapi cannot see. `ExecSite.InlineCode` reads
that from the shape of the invocation: a program, then a flag that takes
code (`sh -c`, `node -e`, `python -c`, `perl -e`, `--eval`, `deno eval`,
`cmd /c`). An unknown program with `-c` or `-e` is reported the same way,
since a step wrongly reported as unchecked costs a clearer question and one
passed over in silence reads as checked. Each also states that kapi
checks the files listed, not what they run or read. kapi does not guess
what `npm run`, `make`, `python -m` or a `PATH` lookup will execute: a
person who wants a script checked names it in the recipe
(`command: ./tools/run.sh`). The record keeps each file's hash, so the next
prompt names the file that changed. The id is plain text in the recipe.
It distinguishes two projects at one path and proves nothing about which one
a recipe is.
