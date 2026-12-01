---
id: e-06-execution-trust
sidebar_position: 6
title: "E-06: Execution trust"
description: "Two tools and one format run code the configuration names, and a comment edit runs a project's formatter; every surface that can reach them answers whether a person chose it, and only the recipe surface and kapi apply ask."
keywords: [neokapi, architecture decision, execution trust, exec class, external-command, script, consent, sandbox, supply chain]
---

# E-06: Execution trust

## Summary

Two built-in tools exist to run code a *file* chooses: `external-command` spawns
a subprocess from its own config, and `script` evaluates recipe-supplied
JavaScript. So does one format: `exec` reads content by shelling out. Together
they are the **exec class**.

Every surface that can name an exec-class tool answers one question, *did a
person choose this?*, and the answer is a property of the surface rather than
of the tool:

| Surface | Where the argv comes from | Answer |
| --- | --- | --- |
| `kapi exec <tool>` | the command line the user typed | runs; this **is** the choice |
| A `kapi.yaml` recipe | a file in the working directory | prompts once, records the answer, prompts again when the argv changes |
| A `.kpz` package | an archive from elsewhere | stripped on ingest |
| The MCP agent surface | a model | refused, including under `--all-tools` |

Only the recipe row can ask, because it is the only one with a person present and
a legitimate reason to say yes. The rest have a fixed answer, so they do not ask.

A comment edit's project formatter is decided the same way, at the edit that
would run it: `kapi apply` prompts once per formatter configuration and records the answer.
Comment edits run through `kapi apply` alone, so the MCP surface starts no
formatter.

## Context

### Discovery makes a recipe an ambient input

`core/project.ResolveLayout` finds a project by walking up from the working
directory, the way `git` finds a repository. This is the right behaviour for a
tool people run inside checkouts, and it means **entering a directory is enough
to bind its recipe**. A recipe is therefore something the user stood next to rather
than something they opened.

Most of what a recipe declares is inert: languages, content globs, gates,
per-tool settings. The exec class is not: a flow step names a program and the
framework would run it, with the user's privileges and the user's whole
environment. That environment includes provider API keys, which resolve from
conventional variables by design.

This is the `npm postinstall` threat model. What distinguishes that model is
that running the code was never surfaced as a decision; build tooling runs code
constantly.

### The same classification, applied on every surface

Two surfaces reject exec-class tools outright, because neither has a user to prompt:

- **MCP** withholds both tools from the agent surface, and does not
  fold them into `--all-tools`, because *"show me every tool"* and *"let a caller
  execute arbitrary commands"* are different requests
  ([S-03](../surfaces/s-03-agent-surfaces.md)).
- **`.kpz` ingest** (`kpz.SanitizeRecipe`) strips exec-class steps, their arming
  config, and exec-class format bindings from a package's recipe, because a
  package has crossed a trust boundary and a hostile packer will not sanitise on
  the way out.

The recipe arm is the one case where the answer legitimately varies, so it is the
one arm that prompts.

## Decision

### A sticky, per-project decision, keyed to what was approved

The gate is in `host.LoadProjectInteractive`, the wrapper every project-aware
command already routes through, so every command inherits it at once.
`core/project.ExecSurface` enumerates the exec-class sites in a loaded recipe:
flow steps including nested `parallel:` branches, the `defaults.tools` and
`defaults.locales.*.tools` presets, and format bindings on content collections
and their items. An empty surface, which is every recipe in this repository and
the overwhelming majority of real ones, means there is nothing to decide and
nothing is shown.

`ensureExecTrust` then resolves the question in a fixed order: no exec sites →
nothing to decide; the environment opt-in set → granted for this process, not
recorded; a recorded decision at the current digest → honoured silently; a
terminal → show what would run and prompt; otherwise → reject.

The stored record answers *what was approved*, not *which project was trusted*:

- **It is keyed by absolute recipe path**, so a second checkout of the same
  project is a second decision. Approval is not copied with a project.
- **It carries a digest of the exec surface alone** (`ExecSurfaceDigest`), each
  site's location, kind, name, and canonical config, rather than of the whole
  file. Adding a target language keeps the approval; adding an argument to the approved
  command does not. This is what makes a sticky decision safe: it attaches to the
  argv a person read, so a recipe cannot be approved once and rewritten
  afterwards.
- **It covers everything the project can make kapi execute**
  (`project.ExecSurfaceIn`): the recipe's flows, presets and formats, and
  every flow file in its `flows_dir:`. `ExecSurfaceSources` names the recipe
  fields the walk reads, and a test holds every field of the recipe to that
  list or to `ExecSurfaceNonSources`, so a new place a step can be declared
  joins the walk. kapi's built-in flows run no exec-class tool, which a test
  also holds. The record keeps where each command is declared, so a flow file
  a pull adds triggers a new prompt that names the file.
- **It covers the regular files the commands name inside the project, and
  the project's id** (`host.execSurfaceOf`). A `script_file`, an executable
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
- **It is checked at every build, not once per process.**
  `checkExecToolAllowed` reads the project's commands and named files again
  each time a flow builds an exec-class step, rehashing a file only when its
  size or modification time changed. The desktop and a daemon reject a script
  changed after the answer. The desktop prompts before each run through a dialog
  that shows the three groups. It records the answer only while the project
  still digests to what it showed. A daemon rejects the run and prints the approving
  command. A rejection with no terminal to prompt at exits 1 (`error`).
- **A recipe cannot set what kapi sets.** `working_dir` and `invoke_dir` on a
  command are kapi's own: a recipe that sets either is rejected with a message,
  and a recipe's value is never passed to the command as `KAPI_INVOKE_DIR`.
- **It is stored under `ConfigDir()`**, not in the project's `.kapi/`. The state
  directory is documented as safe to delete and regenerate, so a record there
  would evaporate on a routine clean, and could also ship inside the project
  for the next person to inherit. `ConfigDir()` honours `KAPI_CONFIG_DIR`, so a
  run isolated per the in-repo dogfood contract cannot read or write the
  developer's real decisions.

Declines are recorded too. A declined recipe prints how to answer again,
so a person is never prompted repeatedly for an answer they have already given.

### A recipe's commands run from the project root

A recipe is found by walking up from wherever the person stands, so a
command that ran in the invoking directory would mean a different
`./tool.sh` from each directory under the project, and its approval would
have to ask again in each. `host.recipeCommandConfig` fixes the meaning
instead: every flow builds its tools through `toolFromStep` or
`buildToolByName`, both pass an exec-class step's configuration through it,
and it sets `external-command`'s working directory to the project root and
reads a relative `script_file` from the root. The directory kapi was started in is passed to the command as
`KAPI_INVOKE_DIR`, for a command that needs it. The CLI, the desktop, a
plugin daemon and a convergence run all build their steps there. `kapi exec`
builds no recipe step: the command a person types runs in their own
directory. A project's formatter already follows the same rule: it runs in
the directory of the configuration file that selects it, with its executable
resolved to an absolute path.

### `kapi trust` is the record's front door

The record is read and changed through one command family, in `host/exectrustadmin.go`
with a cobra shell in `cli/trust.go`. Exec is the only trust decision kapi
keeps, so the family is flat and every verb is about the exec surface:

| Verb | What it does |
| --- | --- |
| `kapi trust list` | Every recorded decision: path, allow or deny, when, and how it stands against the file at that path now. `current` means the next run honours it silently; `changed` means the recipe runs something else and the next run prompts again; `missing` and `unreadable` name a recipe that is gone or does not load; `unverified` is a formatter decision, whose digest covers files only `kapi apply` reads. |
| `kapi trust show [-p]` | What the recipe would run (`ExecSurface`) and the decision recorded for it, without starting a run. |
| `kapi trust revoke <path>` | Withdraws the decision, allow or deny, so the next run prompts again. Withdrawing a decision nobody recorded succeeds and reports that. |
| `kapi trust allow [-p]` | Records an allow for what the recipe runs now, without a run. It shows the surface and confirms at a terminal; with no terminal it records nothing unless `--yes` is given. |

`allow` takes `--yes` where the gate does not, because the command is itself
the explicit act the gate's prompt requests: a person who types `kapi trust
allow --yes` has chosen this recipe, which a script passing `--yes` for plugin
installs has not. The environment grant stays process-scoped: `show` reports
it, and neither `allow` nor the gate records it. `list` and `show` take
`--out json`.

### `--yes` does not grant execution trust

`--yes` means *"do not stop for prompts I would obviously accept"*, and it is
already passed by every unattended script that enables plugin auto-install. Reusing
it as the key for this decision would mean every existing automation silently
acquired the right to run whatever a checked-out recipe named, and automation
over untrusted checkouts is precisely the population the gate exists for. The
flag would have granted the thing it was introduced to gate.

`KAPI_TRUST_EXEC=1` is the separate opt-in, named for what it grants. It is
process-scoped and never written to the record: a container's config directory is
not a place to persist a decision. Unlike `KAPI_NO_PROJECT` and
`KAPI_PLUGINS_DIR_ONLY`, which treat any non-empty value as set, it requires an
affirmative value; reading `KAPI_TRUST_EXEC=0` as "yes" would be the wrong
failure for a switch like this.

With no terminal and no opt-in, kapi **stops**, and prints the recipe, the sites,
and the ways to answer: `kapi trust allow` from a terminal, or the opt-in.
Assuming yes when no person can be prompted would make the gate a formality.

### Refusal is enforced at load and under tool construction

The prompt is the user experience; it is not the enforcement point. A handful of
internal paths load a recipe directly rather than through
`LoadProjectInteractive`, and whether a subprocess spawns should not depend on
which of them got there first. `App.checkExecToolAllowed` therefore sits on
`toolFromStep` and `buildToolByName` (the two chokepoints through which
recipe-driven configuration becomes a tool) and fails to build an exec-class
tool with no decision behind it. It never prompts: by the time a flow is
assembling steps there is no sensible place to stop and prompt. It re-reads the
record instead, so a project already approved keeps working on those paths.

`kapi exec <tool>` is untouched. It builds from the registry with an argv the
user typed, which is the user's own intent rather than a file's.

### A project's formatter is an exec site at the edit that runs it

A comment edit in a language a plugin writes is held to the formatter the edited
file's project configures ([E-02](e-02-format-system.md)). That formatter runs
code the project controls: an executable the project can install, and a
configuration that for prettier and vite-plus is code. `core/project.FormatterExecSite`
makes it an exec site, and `host/exectrust_formatter.go` resolves it with the
recipe arm's record, prompt and environment grant.

It is decided at the edit rather than at load. No other command runs a formatter,
and a site in the recipe's surface would make every command in a project with a
formatter configuration prompt or fail. The record is keyed by the configuration
file that selected the formatter, since a formatter's project often has no
recipe. The plugin lists each formatter's configuration files as the formatter
searches for them, so the nearest one kapi finds is the one the formatter loads,
and a `package.json` or `package.yaml` counts only when it holds a top-level
`prettier` key. The digest holds the SHA-256 of:

- the formatter's command and its executable;
- the interpreter that runs the executable: the program its first line names,
  or, for a `node_modules/.bin` shim, the node the shim runs and the script it
  hands that node;
- every configuration file in the formatter's list, from the edited file's
  directory up to the directory of the one that selected it.

A change to any of them triggers a new prompt. What that code loads in turn is outside the
digest: the modules the script, the interpreter or a configuration file imports,
the plugins a configuration names, and the programs a shell script runs. So a
recorded allow covers the files it names and the project's dependencies as
installed. The formatter runs with kapi's environment, with every `PATH`
entry that is not an absolute path removed, so a program the formatter looks up
is never found relative to the project.

`kapi apply` resolves the question in the recipe arm's order, and prompts only when
the change set was not read from standard input. The MCP surface writes no code
comment, so its row in the table above holds for formatters too: an agent that
may write files can write the configuration a formatter loads, and nobody is
present to ask. A decision is recorded only by answering that prompt.

### A folder context store is decided in the same record

A recipe's `context:` block with `backend: file` names a directory that a sync
writes the project's operation log to and merges into the person's context.
A cloned recipe can name any directory, so whoever can write there could add
decisions and terms to that person's context. `host/contextstoretrust.go`
checks the folder against the same record. The key is the recipe's key with a
`#context-store` suffix. The digest is the SHA-256 of the project's id and the
folder with every link resolved, so another repository cloned to the same
path, a recipe that names another folder, and a path that now leads
elsewhere all ask again. A folder inside the project that is or passes
through a link is refused outright, because a pull can replace a directory
with one. A `path:` starting with `~` or naming an environment variable is
refused, since neither is expanded.

The gate sits in `contextSync`, before the remote is opened. With no allow
recorded for the project it does not touch the folder; with one, it resolves
the folder again and compares. `kapi context sync` and `kapi share` prompt at a
terminal. A status read and a venue push never prompt. They fail and print the
command that records an allow, `kapi trust allow --context-store`. A person
naming the folder (`kapi share --via folder`, the desktop's setup dialog)
records the allow. The desktop prompts through a dialog that shows the resolved
folder and records the allow only for the folder it showed.

`workspace.FileRemote` opens the approved folder once as an `os.Root` and does
every read, listing and write beneath it, so a link another writer plants
inside the folder leads nothing out of it, and replacing the path after the
open does not move the remote. The gate takes the folder's identity as it
resolves it, and the remote rejects a directory that is not the same file
(`os.SameFile`), so a component replaced between the two is refused too. A
listing reports what it passes over (links, devices), and the pull reports it
as `passed_over`. A folder that does not exist yet is announced with the
ancestor it will be created under; the first sync creates it through a root
opened at that ancestor and resolves it again, and fails when it resolves
anywhere other than the folder that was allowed.

What the gate holds against: a recipe cannot answer, a tool call through the
MCP server cannot answer, and an assistant that announces itself (an agent
actor, or an agent host's marker beside `KAPI_ACTOR=person`) is refused. An
assistant with a shell on the machine acts with the person's permissions; it
can run `kapi trust allow` or edit `trust.json`, and the gate does not
contain it.

An allow covers where the context is kept, never what the folder holds. A
pull checks object names against the layout and nothing about who wrote an
entry, so anyone who can write to the folder can add entries naming any
actor.

## Consequences

- **No recipe in this repository arms an exec-class tool.** No recipe here, no
  sample, and no example names one. A comment edit in this repository's own
  TypeScript does prompt: the root `vite.config.ts` imports `vite-plus`, which
  selects oxfmt, and `kapi apply` prompts before running it.
- **The tools are not removed, deprecated, or hidden.** `external-command` and
  `script` keep their config factories, their schemas, their CLI commands, and
  their reference pages ([E-03](e-03-tool-system.md)). The change is that a
  recipe cannot arm them silently.
- **A single classification, applied everywhere.** `IsExecClassTool` and
  `IsExecClassFormat` are in `core/project` so the recipe arm, the gRPC arm, the
  package-ingest arm, and the enforcement backstop cannot drift from one another.
- **Recipe text reaching a terminal is sanitised.** The prompt shows the command
  it is asking about, and that text is attacker-authored. Control characters are
  stripped and the summary is clipped, so the question cannot be repainted or
  scrolled away by the thing it is asking about.
- **Losing the record costs one prompt.** It is not authoritative state; an
  unreadable or corrupt file is treated as "nothing decided yet" rather than as
  an error. `kapi trust revoke` withdraws a decision, and the file is plain
  JSON for a person reading it.

## Related

- [E-03: The tool system](e-03-tool-system.md): `external-command` and `script` as ordinary tools
- [E-02: The format system](e-02-format-system.md): the `exec` format that reads by shelling out, and the project formatter a comment edit runs under execution trust
- [C-01: The project model](../context/c-01-project-model.md): recipe discovery by upward walk, and the `.kapi/` state directory
- [M-06: Content packages](../multilingual/m-06-content-packages.md): `.kpz` ingest sanitisation
- [S-03: Agent surfaces](../surfaces/s-03-agent-surfaces.md): why the MCP surface rejects exec-class tools, and why `--all-tools` does not change that
