---
id: execution-trust
sidebar_position: 6
title: "Execution trust"
description: "Two tools and one format run code that the configuration specifies, and a comment edit runs a project's formatter. Each surface that can reach them checks whether a person chose it, and only the kapi.yaml surface and kapi apply prompt."
keywords: [neokapi, architecture decision, execution trust, exec class, external-command, script, consent, sandbox, supply chain]
---

# Execution trust

## Summary {#summary}

Two built-in tools run code that a *file* specifies. `external-command` starts
a subprocess from its own config, and `script` evaluates JavaScript from
`kapi.yaml`. One format does the same: `exec` reads content by running a shell
command. Together they form the **exec class**.

Each surface that can run an exec-class tool checks whether a person chose it.
The result depends on the surface, and is the same for every tool:

| Surface | Where the argv comes from | Result |
| --- | --- | --- |
| `kapi exec <tool>` | the command line the user typed | runs; typing the command **is** the choice |
| A `kapi.yaml` | a file in the working directory | prompts once, records the answer, prompts again when the argv changes |
| A `.kpz` package | an archive from elsewhere | stripped on ingest |
| The MCP agent surface | a model | rejected, including under `--all-tools` |

Only the `kapi.yaml` surface prompts. It is the only surface where a person is
present and could have a valid reason to say yes. The other surfaces always
give the same result, so they do not prompt.

kapi handles a comment edit's project formatter the same way, at the edit
that would run it. `kapi apply` prompts once per formatter configuration and
records the answer. Only `kapi apply` runs comment edits, so the MCP surface
starts no formatter.

## Context {#context}

### Project manifest discovery {#discovery-makes-a-recipe-an-ambient-input}

`core/project.ResolveLayout` finds a project by walking up from the working
directory, the way `git` finds a repository. This suits a tool that people run
inside checkouts. It also means that **entering a directory is enough to bind
its `kapi.yaml`**. The user does not have to open a project manifest for kapi to use it.

Most `kapi.yaml` settings have no side effects: languages, content globs, gates,
per-tool settings. Exec-class settings are different. A flow step specifies a
program, and the framework would run it with the user's privileges and the
user's whole environment. That environment includes provider API keys, which
kapi reads from conventional variables by design.

This is the `npm postinstall` threat model. In that model, nobody is ever asked
whether the code should run, even though build tooling runs code all the time.

### One classification on every surface {#the-same-classification-applied-on-every-surface}

Two surfaces reject exec-class tools outright, because neither has a user to prompt:

- **MCP** hides both tools from the agent surface and leaves them out of
  `--all-tools`. A request to *"show me every tool"* differs from a request to
  *"let a caller execute arbitrary commands"*
  ([Agent surfaces: MCP and skills](../surfaces/agent-surfaces.md)).
- **`.kpz` ingest** (`kpz.SanitizeRecipe`) strips exec-class steps, the config
  that enables them, and exec-class format bindings from a package's project manifest. A
  package has crossed a trust boundary, and a hostile packer will not remove
  them before sending it.

The `kapi.yaml` surface is the only case where the right answer can vary, so it is
the only surface that prompts.

## Decision {#decision}

### Stored decision per project and approved command {#a-sticky-per-project-decision-keyed-to-what-was-approved}

The gate is in `host.LoadProjectInteractive`. Every project-aware command
already goes through this wrapper, so every command gets the gate.
`core/project.ExecSurface` lists the exec-class sites in a loaded project manifest: flow
steps including nested `parallel:` branches, the `defaults.tools` and
`defaults.locales.*.tools` presets, and format bindings on content collections
and their items. Most project manifests, including every `kapi.yaml` in this repository, have
an empty surface. kapi then has nothing to check and shows nothing.

`ensureExecTrust` then checks these cases in a fixed order:

1. No exec sites: nothing to check.
2. The environment opt-in is set: granted for this process, not recorded.
3. A recorded decision matches the current digest: applied without a prompt.
4. A terminal is present: kapi shows what would run and prompts.
5. Otherwise: rejected.

The stored record describes *what was approved*, and does not mark a project as
trusted:

- **The key is the absolute path of `kapi.yaml`.** A second checkout of the same
  project needs its own decision. Approval is not copied with a project.
- **The record stores a digest of the exec surface only** (`ExecSurfaceDigest`):
  each site's location, kind, name, and canonical config. It does not hash the
  whole file. Adding a target language keeps the approval. Adding an argument to
  the approved command removes it. This is why a stored decision is safe: it
  applies to the argv a person read, so nobody can approve a `kapi.yaml` once and
  rewrite it afterwards.
- **The digest covers everything the project can make kapi execute**
  (`project.ExecSurfaceIn`): the project manifest's flows, presets and formats, and every
  flow file in its `flows_dir:`. `ExecSurfaceSources` lists the `kapi.yaml` fields
  that the walk reads. A test requires every `kapi.yaml` field to appear in that
  list or in `ExecSurfaceNonSources`, so any new place to declare a step is
  added to the walk. kapi's built-in flows run no exec-class tool, and a test
  checks that too. The record stores where each command is declared, so when a
  pull adds a flow file, the new prompt shows that file.
- **The digest covers the regular files the commands refer to inside the
  project, and the project's id.** kapi hashes a script file, an executable
  given by a path, and each argument that resolves to a regular file in the
  project. If a referenced file is a link out of the project, or goes through
  one, kapi rejects it and does not hash it. The prompt, the rejection and
  `kapi trust list` show three groups: the files checked by content, the things
  the commands refer to that kapi does not check, and the commands that pass a
  program code as a string, whose files kapi cannot detect. kapi checks the
  listed files. It does not check what they run or read, and it does not guess
  what `npm run`, `make` or a `PATH` lookup will execute. The record stores each
  file's hash, so the next prompt shows which file changed. The id distinguishes
  two projects at one path. It does not prove which project a `kapi.yaml`
  belongs to ([how the files are found and
  hashed](../../implementation/engine/exec-trust-record.md#the-files-a-command-names)).
- **kapi checks the decision at every build, not once per process.**
  `checkExecToolAllowed` reads the project's commands and referenced files again
  each time a flow builds an exec-class step. It rehashes a file only when the
  file's size or modification time changed. The desktop and a daemon reject a
  script that changed after the approval. The desktop prompts before each run
  with a dialog that shows the three groups. It records the answer only if the
  project's digest still matches what the dialog showed. A daemon rejects the
  run and prints the command that approves it. When there is no terminal to
  prompt at, the rejection exits 1 (`error`).
- **A `kapi.yaml` cannot set the values kapi sets.** `working_dir` and `invoke_dir`
  on a command belong to kapi. kapi rejects a `kapi.yaml` that sets either one, with
  a message, and never passes a project manifest's value to the command as
  `KAPI_INVOKE_DIR`.
- **The record is stored under `ConfigDir()`**, outside the project's `.kapi/`.
  The state directory is documented as safe to delete and regenerate. A record
  there would disappear on a routine clean, and it could also ship inside the
  project for the next person to inherit. `ConfigDir()` follows
  `KAPI_CONFIG_DIR`, so a run isolated under the in-repo dogfood contract cannot
  read or write the developer's real decisions.

kapi records declines too. When a person declines a `kapi.yaml`, kapi prints how to
change the answer, so nobody is prompted again and again for an answer they
already gave.

### Working directory for the commands of `kapi.yaml` {#a-recipes-commands-run-from-the-project-root}

kapi finds a `kapi.yaml` by walking up from the person's current directory. If a
command ran in that directory, `./tool.sh` would point to a different file in
each directory under the project, and each directory would need its own
approval. `host.recipeCommandConfig` gives the path one fixed meaning. Every
flow builds its tools through `toolFromStep` or `buildToolByName`, and both
pass an exec-class step's configuration through `host.recipeCommandConfig`. It
sets the working directory of `external-command` to the project root, and reads
a relative `script_file` from the root. kapi passes the directory it was
started in to the command as `KAPI_INVOKE_DIR`, for commands that need it. The
CLI, the desktop, a plugin daemon and a `kapi up` run all build their steps
this way. `kapi exec` builds no `kapi.yaml` step, so a command a person types runs
in their own directory. A project's formatter follows the same rule: it runs in
the directory of the configuration file that selects it, and kapi resolves its
executable to an absolute path.

### The `kapi trust` command {#kapi-trust-is-the-records-front-door}

One command family reads and changes the record. It is in
`host/exectrustadmin.go`, with a cobra shell in `cli/trust.go`. Exec is the
only trust decision kapi stores, so the family is flat and every verb works on
the exec surface:

| Verb | What it does |
| --- | --- |
| `kapi trust list` | Lists every recorded decision: path, allow or deny, when, and its status against the file at that path today. `current` means the next run applies it without a prompt. `changed` means `kapi.yaml` runs something else, and the next run prompts again. `missing` and `unreadable` mark a `kapi.yaml` that is gone or does not load. `unverified` marks a formatter decision, whose digest covers files that only `kapi apply` reads. |
| `kapi trust show [-p]` | Shows what `kapi.yaml` would run (`ExecSurface`) and the decision recorded for it, without starting a run. |
| `kapi trust revoke <path>` | Removes the decision, allow or deny, so the next run prompts again. Removing a decision that was never recorded succeeds and reports that. |
| `kapi trust allow [-p]` | Records an allow for what `kapi.yaml` runs today, without a run. It shows the surface and prompts for confirmation at a terminal. With no terminal it records nothing unless you pass `--yes`. |

`allow` accepts `--yes` and the gate does not. Running the command is itself
the explicit act that the gate's prompt requests. A person who types `kapi
trust allow --yes` has chosen this `kapi.yaml`. A script that passes `--yes` for
plugin installs has not. The environment grant applies to one process only:
`show` reports it, and neither `allow` nor the gate records it. `list` and
`show` accept `--out json`.

### The `--yes` flag {#--yes-does-not-grant-execution-trust}

`--yes` means *"do not stop for prompts I would obviously accept"*. Every
unattended script that enables plugin auto-install already passes it. If
`--yes` also approved exec-class tools, every existing automation would
silently gain the right to run any command in a checked-out project manifest. Automation
over untrusted checkouts is exactly the case the gate exists for. So `--yes`
does not grant execution trust.

`KAPI_TRUST_EXEC=1` is the separate opt-in, and its name describes what it
grants. It applies to one process and kapi never writes it to the record,
because a container's config directory is a poor place to store a decision.
`KAPI_NO_PROJECT` and `KAPI_PLUGINS_DIR_ONLY` treat any non-empty value as set.
`KAPI_TRUST_EXEC` requires an affirmative value, because reading
`KAPI_TRUST_EXEC=0` as "yes" would be the wrong failure for this switch.

With no terminal and no opt-in, kapi **stops**. It prints `kapi.yaml`, the
sites, and the ways to approve: `kapi trust allow` from a terminal, or the
opt-in. If kapi assumed yes whenever no person could be prompted, the gate
would have no effect.

### Enforcement at load and tool construction {#refusal-is-enforced-at-load-and-under-tool-construction}

The prompt is the user-facing part. The enforcement happens elsewhere. A few
internal paths load a `kapi.yaml` directly, without `LoadProjectInteractive`, and
the decision to start a subprocess must not depend on which path ran first.
`App.checkExecToolAllowed` therefore runs inside `toolFromStep` and
`buildToolByName`, the two places where configuration in `kapi.yaml` becomes a tool. It
fails to build an exec-class tool that has no decision behind it. It never
prompts, because a flow that is assembling steps has no good place to stop and
prompt. It reads the record again, so a project that was already approved keeps
working on those paths.

`kapi exec <tool>` is unchanged. It builds the tool from the registry with an
argv the user typed, so the intent comes from the user and not from a file.

### Project formatters {#a-projects-formatter-is-an-exec-site-at-the-edit-that-runs-it}

When a plugin writes a language, a comment edit in that language must pass the
formatter that the edited file's project configures
([the format system](format-system.md)). That formatter runs code the project
controls: an executable the project can install, and, for prettier and
vite-plus, a configuration that is itself code.
`core/project.FormatterExecSite` makes the formatter an exec site, and
`host/exectrust_formatter.go` handles it with the `kapi.yaml` surface's record,
prompt and environment grant.

kapi checks the formatter at the edit, not at load. No other command runs a
formatter. If the formatter were a site in the project manifest's surface, every command
in a project with a formatter configuration would prompt or fail. The record's
key is the configuration file that selected the formatter, because a
formatter's project often has no `kapi.yaml`. The plugin lists each formatter's
configuration files in the order the formatter searches for them, so the
nearest one kapi finds is the one the formatter loads. A `package.json` or
`package.yaml` counts only when it has a top-level `prettier` key. The digest
contains the SHA-256 of:

- the formatter's command and its executable;
- the interpreter that runs the executable: the program on its first line, or,
  for a `node_modules/.bin` shim, the node that the shim runs and the script it
  passes to that node;
- every configuration file in the formatter's list, from the edited file's
  directory up to the directory of the file that selected it.

A change to any of these triggers a new prompt. The digest does not cover what
that code loads in turn: the modules that the script, the interpreter or a
configuration file imports, the plugins a configuration lists, and the programs
a shell script runs. So a recorded allow covers the listed files and the
project's dependencies as installed. The formatter runs with kapi's
environment, with every non-absolute `PATH` entry removed, so a program the
formatter looks up is never found relative to the project.

`kapi apply` checks these cases in the same order as the `kapi.yaml` surface. It
prompts only when it did not read the change set from standard input. The MCP
surface writes no code comment, so its row in the table above applies to
formatters too. An agent that can write files can write the configuration a
formatter loads, and no person is present to ask. Only an answer to that prompt
records a decision.

## Consequences {#consequences}

- **No project manifest in this repository enables an exec-class tool.** No project manifest,
  sample or example here refers to one. A comment edit in this repository's own
  TypeScript does prompt: the root `vite.config.ts` imports `vite-plus`, which
  selects oxfmt, and `kapi apply` prompts before running it.
- **The tools stay available.** `external-command` and `script` keep their
  config factories, schemas, CLI commands and reference pages
  ([the tool system](tool-system.md)). A `kapi.yaml` cannot enable them silently.
- **One classification applies everywhere.** `IsExecClassTool` and
  `IsExecClassFormat` are in `core/project`, so the `kapi.yaml` surface, the gRPC
  surface, package ingest and the enforcement backstop all use the same rules.
- **kapi sanitises the text of `kapi.yaml` before it reaches a terminal.** The prompt shows
  the command in question, and an attacker may have written that text. kapi
  strips control characters and clips the summary, so the command text cannot
  repaint or scroll away the prompt.
- **Losing the record costs one prompt.** The record is not authoritative
  state. kapi treats an unreadable or corrupt file as "nothing decided yet" and
  does not report an error. `kapi trust revoke` removes a decision, and the file
  is plain JSON that a person can read.

## Related {#related}

- [The tool system](tool-system.md): `external-command` and `script` as ordinary tools
- [The format system](format-system.md): the `exec` format that reads by running a shell command, and the project formatter that a comment edit runs under execution trust
- [The project model](../context/project-model.md): how kapi finds `kapi.yaml`, project context and checkout state
- [Content packages](../multilingual/content-packages.md): `.kpz` ingest sanitisation
- [Agent surfaces](../surfaces/agent-surfaces.md): why the MCP surface rejects exec-class tools, and why `--all-tools` does not change that

## Implementation notes {#implementation-notes}

- [How the execution-trust digest finds and hashes files](../../implementation/engine/exec-trust-record.md): how the digest finds and hashes the files a command refers to
- [The comment layer (core/comment)](../../implementation/engine/comment-layer.md#the-formatter-under-execution-trust): the formatter's trust digest
