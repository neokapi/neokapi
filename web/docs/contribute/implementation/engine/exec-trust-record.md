---
sidebar_position: 20
id: exec-trust-record
title: "How the execution-trust digest finds and hashes files"
description: How the trust gate hashes the files that a project manifest's commands refer to, resolves a relative path against the project root, and detects a command that passes code to a program as a string.
keywords: [execution trust, exec surface, ExecSite, WithFacts, InlineCode, digest, implementation note]
architecture: ../../architecture/engine/execution-trust.md
---

# How the execution-trust digest finds and hashes files

Implements [Execution trust](../../architecture/engine/execution-trust.md).

## Files that commands refer to {#the-files-a-command-names}

The record covers two things: the regular files inside the project that the
commands refer to, and the project's id (`host.execSurfaceOf`). kapi hashes
these files into the digest through `ExecSite.WithFacts`:

- a `script_file`;
- an executable given by a path;
- each argument that resolves to a regular file in the project, such as an
  interpreter's script in `node tools/x.js`.

The formatter arm uses the same mechanism for its executable and
configuration.

kapi resolves a relative path against the project root and reads it through
the root (`core/rootpath`). If a file is a link out of the project, or its
path passes through one, kapi rejects it and does not hash it.

The trust question, the rejection message and `kapi trust list` show three
groups:

- the files kapi checks by content;
- the things the commands refer to that kapi does not check, such as a
  directory in `node lib`;
- the commands that pass code to a program as a string. kapi cannot find the
  files behind these.

`ExecSite.InlineCode` detects the third group from the shape of the
invocation: a program, followed by a flag that takes code (`sh -c`,
`node -e`, `python -c`, `perl -e`, `--eval`, `deno eval`, `cmd /c`). kapi
reports an unknown program with `-c` or `-e` the same way. A step that is
wrongly reported as unchecked only makes the question clearer. A step that
is skipped without a report would look checked.

Each of these outputs also states that kapi checks the listed files and does
not check what those files run or read. It gives no estimate of what `npm run`,
`make`, `python -m` or a `PATH` lookup will execute. To have a script
checked, put its path in `kapi.yaml` (`command: ./tools/run.sh`).

The record stores each file's hash, so the next prompt can show which file
changed. The project id is plain text in `kapi.yaml`. It distinguishes two
projects at one path. It does not prove which project a `kapi.yaml` belongs to.
