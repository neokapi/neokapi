---
id: project-model
sidebar_position: 1
title: "The project model"
description: "Architecture decision: a kapi project is a folder with a kapi.yaml recipe at its root. Each checkout's own state is under the data root, keyed by the checkout, and the project's context is in a per-user workspace outside every checkout."
keywords: [kapi project, kapi.yaml, .kapi, YAML recipe, project model, context, workspace, store.db, checkout state, architecture decision, neokapi]
---

# The project model

## Summary {#summary}

A kapi project is a folder with a `kapi.yaml` recipe at its root. The recipe
holds the user's declarative intent: the project's identity, its content
collections, its flows, the governance bound at points in the context space,
and any extension block a plugin has registered a schema for. It is committed
with the agent configuration and any flow files.

The project's **context** (its terms, voice profiles, content memory and
decisions) is part of the context graph and is stored in a per-user workspace
outside every checkout, one database per project, reached by every clone and
worktree ([the context store and graph](context-store-and-graph.md)).

Each checkout's own **state** sits outside the checkout, in a directory under
the data root: the derived block store and caches under `work/`, and beside
them the personal reader filters, a venue's sync state and any redaction vault.
kapi reads nothing inside a checkout as state. `.kapi/` in a checkout holds
only context files a project chooses to commit.

A `ProjectContext` resolves the recipe into a runtime configuration, and a
`Store` interface gives tools random-access storage beside the streaming
pipeline.

## Context {#context}

Real work persists more than an in-flight stream of parts. Targets are added
over time, per locale. Several tools contribute independent annotation layers.
Re-running a flow should skip blocks whose source has not changed. Collections
group source files with different formats, outputs and target languages.

The channel-based `Part → Tool → Part` model
([the processing engine](../engine/processing-engine.md)) is a forward-only transform with
no random access. A declarative recipe captures intent, and a store captures
working state.

The project folder is the day-to-day working unit, and the unit people share,
back up and commit. kapi finds it by a git-style upward walk. When a folder
cannot be shared (a hand-off, an archive, an air-gapped transfer), the
single-file `.kpz` parcel carries the same state losslessly
([Content packages](../multilingual/content-packages.md)), and a task-scoped bilingual
`.kpz` goes to a reviewer ([Bilingual format interop](../multilingual/bilingual-interop.md)).
You open a parcel into a project, work in the folder, and pack it to ship.

## Decision {#decision}

### Project layout {#project-layout}

```
my-app/
├── kapi.yaml                   ← RECIPE (user edits; committed)
├── .mcp.json                   ← agent wiring written by kapi init (committed)
├── .claude/skills/kapi/SKILL.md
├── .kapi/                      ← context files a project commits, when it keeps any
│   ├── voice.yaml, terms.json  ← read by `kapi store import`
│   ├── profiles/  memory/  state/
├── flows/                      ← file-per-flow definitions named by flows_dir ([Flows and I/O binding](../engine/flows-and-io-binding.md)), when used
├── src/                        ← authored sources (user-owned)
└── i18n/                       ← writer output (generated)
```

Each zone has one owner:

- **`kapi.yaml`** is the user's: hand-edited YAML, committed. The fixed,
  conventional filename gets YAML highlighting and diffs in every editor and
  code host with no file-type registration. Every other artefact kapi writes
  ends in the suffix of the serialization it is, with any document marker ahead
  of it (`.kbf.json`, `.memory.json`, `.overlays.jsonl`). Only `.kpz`, a zip
  nobody hand-edits, has a dedicated extension.
- **The agent wiring** is the MCP entry and the short skill `kapi init` writes
  for coding agents ([the kapi CLI](../surfaces/kapi-cli.md)).
- **Context files** under `.kapi/` are an input to the store and never a source
  a gate reads. `kapi store import [dir]` reads a terms bundle, voice profiles,
  content-memory bundles and decision-record shards into operations
  ([Context operations](context-operations.md)); with no path it reads `.kapi/`. kapi
  writes nothing there. The recipe binds voice profiles and terms stores by name
  and contains no context file path; a recipe that names one fails to load with
  the import that reads it.
- **Sources** under `src/**` are user-authored and referenced by the recipe.
- **Writer outputs** are produced by the format writers the recipe declares for
  the application to consume.

Shared reader filters are a project setting in the context store. Flow files sit in the committed
directory `flows_dir:` names ([Flows and I/O binding](../engine/flows-and-io-binding.md)).

### A checkout's own state {#a-checkouts-own-state}

Each checkout's own state sits under the data root, in
`<data root>/checkouts/<key>/`, and never in the checkout. It holds the
checkout's location record, personal saved filters, the withheld originals
([Redaction and clearance](redaction.md)), a venue's refs and sync cache
([Freshness and the composite ref](freshness.md)), and `work/`, which holds this
checkout's projection ([the context store and graph](context-store-and-graph.md))
and its caches and is always free to delete. The directory layout is in
[Checkout state](../../implementation/context/checkout-state.md#the-layout).

The state directory's key is a hash of the checkout's resolved location and the
operating system's identity for its root folder
([the key](../../implementation/context/checkout-state.md#the-key)). Nothing the checkout
contains feeds the key, so a repository cloned where another project lived
starts with no state, and two checkouts of one project keep separate state.
A rename on the same volume keeps the state; a copy, a restored backup or a
move to another volume starts fresh, and `kapi state relink --from <old>` brings
the rest across after comparing the recorded project with the checkout's.
`kapi state import` takes state an earlier kapi left inside a checkout. Both
list every file and take exactly what they listed, and neither runs from an
agent or MCP.

Deleting `work/` costs a re-extraction and nothing more. Deleting the whole
directory also loses the redaction vault, whose withheld originals are
local-only and not regenerable ([Redaction and clearance](redaction.md)), and the venue
position with any anonymous claim token. The project's context stays in the
workspace.

The key, rename handling, notices, relink rules and the parse cache CI carries
between runs are in [Checkout state](../../implementation/context/checkout-state.md).

### How a project is created {#how-a-project-is-created}

`kapi init` scans the directory, honouring every `.gitignore` and skipping
hidden, dependency, vendored and build directories, and writes a recipe with a
collection per kind of content it recognises. The
format registry decides what is a document: a built-in format whose family
carries documents is content wherever it sits, grouped by top-level directory
and extension. i18n catalogues are recognised by the framework presets' layouts
or by a path that names the source language; a file named for another language
is a translation and is left out. Each collection carries a comment stating
what it matched. On a project that has a recipe, `kapi init` leaves the
collections alone and reports the content no collection reads yet.

### The recipe {#the-recipe}

The recipe is a YAML document parsed into a `KapiProject`:

```yaml
version: v1
id: prj_k3m7xq2vw9ta5r8ybn4dcp
name: Northsea App

profiles:
  northsea:
    channels: [app, docs]

collections:
  - name: ui
    channel: northsea/app
    content:
      - path: "src/**/*.{tsx,jsx}"
        format:
          name: exec
          config:
            command: "vp neokapi-i18n extract --stream"
        target: "i18n/{lang}.json"

plugins:
  okapi: "^1.47.0"

flows:
  translate:
    steps:
      - tool: recycle
      - tool: translate
      - tool: qa

defaults:
  source_language: en
  target_languages: [fr, de, ja]
  tools:
    redact:
      detectors: [rules]
```

`version: v1` is required and must equal the current schema version. Every
content item has a non-empty `path`, and every flow has at least one step.
`name` is the human label. Recipe keys are snake_case; a camelCase spelling is
refused with the key to write instead.

`defaults.tools` holds per-tool presets, applied wherever the tool runs in a
project flow; a step's own config overrides per key. Resolution happens at tool
construction, so the data-flow and placement gates
([the tool system](../engine/tool-system.md)) validate the merged config the runtime
uses. `defaults.locales` adds per-target-language presets on top.

The other recipe families belong to other ADs:

- `profiles:`, `channel:`, `defaults.coordinates`, a collection's or item's
  `coordinates:`, `axes:` and `places:` place content in the context space and
  bind governance there ([Coordinates and governance](coordinates-and-governance.md),
  [Places](places.md)).
- `source_only: true` asserts a collection has no target language; one that
  also carries a target is rejected at load.
- `defaults.flow`, `defaults.translate_after`, `defaults.materialize` and the
  gate keys (`ship_gate`, `ship_gates`, `established_gate`, `gates`) drive
  convergence ([Convergence](/kapi/convergence),
  [The context store and graph](context-store-and-graph.md#the-workspace-home)).
- `context:` names where the project's context is shared: this machine only,
  or a directory, a git ref, an object-storage bucket or a hosted venue
  ([the context store and graph](context-store-and-graph.md)).
- `defaults.engine` and `defaults.formats` steer format detection and reader
  configuration (below); `defaults.annotations` selects which stand-off
  annotations a writer draws inline.
- `priority:` on a collection, defaulted by `defaults.priority`, orders review
  work (`high`, `normal`, `low`).

The [project file reference](/reference/project-file) lists every key, and
[kapi.yaml project file](../../implementation/context/kapi-project-file.md)
gives the struct layouts and validation rules.

The recipe holds provider names only. Credentials are in the OS keychain
([the kapi CLI](../surfaces/kapi-cli.md)) or the environment, so the recipe is safe
to commit.

Discovery walks up from the current directory to the first file named exactly
`kapi.yaml`. `-p <path>` overrides it, and
`KAPI_NO_PROJECT=1` opts out.

### Writing the recipe {#writing-the-recipe}

Every write to `kapi.yaml` goes through one save that holds the file's lock and
writes only while the file still holds what it was read from; otherwise it
reports that the recipe changed and writes nothing. A whole edit reads, edits,
checks and writes under that lock, and a single-field setter edits the YAML in
place, keeping comments, blank lines and key order. A `recipe` operation in a `kapi apply` change set uses the same setter, so a
person, an agent and the desktop edit the recipe under one rule.

### Project identity {#project-identity}

`id:` is the stable project identity; `name:` is an editable label. `kapi init`
mints the id from a cryptographic random source alone: `prj_` and
lowercase base32 of 128 random bits, safe unquoted in YAML, URLs and shells.

Everything kapi records about a project is keyed on the project's identity:
the workspace's project key, which selects the context store
([the context store and graph](context-store-and-graph.md)), and the scope tuple every graph node
and edge is written under. A rename, a moved folder and a second checkout
therefore all keep one context. A recipe with no `id:` is keyed by its name,
and one with neither by its checkout; `kapi init --mint-id` writes an id. The setter
refuses to clear or replace an existing id, because that would disconnect the
project from its recorded context.

A project created on a venue has its identity before any checkout exists: the
venue mints its context key and opens its log
([Context operations](context-operations.md#surfaces)). A checkout that connects to it,
by `kapi init` against the venue project or by connecting an existing recipe,
adopts that key. The key is written into the recipe
as `id:` through the one locked save, and the project's log is pulled, so the
checkout continues the log the venue began. A recipe with no id takes the key.
A recipe whose id has nothing recorded under it on this machine, such as the
one `kapi init` minted a moment before connecting, has it replaced. A recipe
whose id has recorded context is refused with an identity conflict and left as
it is. A checkout never mints a second identity for a project that has
one. When a checkout creates the venue project itself, it sends its identity,
which the venue keeps as the key.

### Content paths {#content-paths}

Each content item's `path` is a doublestar glob, so one item covers a directory
of mixed content with the format detected per file. A collection's `base` is
the directory it sits in, and every path below it is relative to that. An
item's own `base` is the root a matched path is made relative to for target
tokens. `target` is a path template expanded per file and language; a target that names a directory mirrors the
source tree under it. A target that resolves outside the project is refused at
load. The token list is in the
[project file reference](/reference/project-file#source-and-target-paths).

### Recipe extension mechanism {#recipe-extension-mechanism}

The project, its defaults, each collection and each content item capture
unknown keys in an inline map. A layer built on the framework registers a typed
schema per scope at start-up (`RegisterExtensionGroup`), and validation decodes
each key it has a decoder for. Keys with no decoder round-trip verbatim, so
binaries with different plugin sets stay compatible. An unknown key one edit
away from a known field is reported as a likely typo.

`requires:` maps a plugin name to a version constraint. A recipe that requires
a plugin whose extensions are not registered fails to load with an install
hint, rather than silently ignoring its block. The scope enum, decoders and a
worked example are in
[Note: Plugin model](../../implementation/engine/plugin-model.md).

The framework's venue client registers one collection-scoped key,
`preview`, naming where a collection's strings can be read in place. It is
stored on the collection's context entry and folded into that entry's hash.

### Converging somewhere else {#converging-somewhere-else}

The framework defines the sync wire and a client for it, and no venue key of
its own. A layer that adds a server registers a project-scoped extension marked
as the venue, and the framework then reads exactly two fields from it, `url:`
and `converge:`. It finds the venue by that registration and never by a
key name. [The server venue](../server/the-server-venue.md) describes what a
server behind the binding owes kapi.

The recipe's project settings travel with its governance document: the
venue's `converge:` policy, `defaults.translate_after` and the recipe's term
rules ([Terms](terms.md#the-terms-gate)), each resolved to its effective
value. A push carries them in one governance write
([Context operations](context-operations.md#governance-writes)), which takes
effect only for a pusher who may manage the project and otherwise stands as a
suggestion. Every change needs that permission, whichever way it moves a
setting.

### Content collections {#content-collections}

A collection lists the source patterns kapi extracts from and the reader for
each. Extracted blocks flow through the project's executor, and block state
(hashes, per-locale targets, overlays) is kept in the checkout's store. The
`exec` format runs a declared command once per collection, streams the matched
paths on stdin and reads NDJSON block records from stdout. kapi runs the
command verbatim from the project root, which is why the exec class needs
explicit consent ([Execution trust](../engine/execution-trust.md)).

### The store interface {#the-store-interface}

Flows and tools read and write blocks and overlays through the `Store` and
its sessions. A session holds the transaction scope, and each provider reports
its capabilities: random access,
concurrency, remoteness, writes and persistence. Two providers back it: an
in-memory one for tests and ad-hoc runs, and the block tables in the checkout's
`work/store.db`. The browser build uses a path-keyed in-memory store. Tools
never open the database directly.

A tool that needs random access implements `SessionTool`, which receives the session beside the streaming
channels. The executor opens one session per run and owns the transaction
boundary; tools never commit or roll back. Term enforcement, multi-pass
statistics and whole-store checks take this path. The interface listings are in
[kapi.yaml project file](../../implementation/context/kapi-project-file.md#runtime-projectcontext-and-the-store).

### ProjectContext {#projectcontext}

A `ProjectContext` joins the static recipe to the live
runtime, and every consumer in project mode builds one. It resolves the source
and target locales, encoding and parallelism, the allowed format sources, and
the per-format defaults.

The allowed sources are `built-in` plus each plugin the recipe declares. A
plugin installed globally but not declared contributes no formats, tools or
presets to the project, and a flow naming one of its tools warns at validation.
Detection is content-aware and applies the
recipe's priority overrides per call, so concurrently open projects never race
on a shared registry. A format declared on a content item bypasses detection.
Content resolution expands patterns, applies ignore rules and detects formats;
the CLI and the desktop share it.

Reader configuration is part of a content unit's identity. The effective config
is `defaults.formats.<format>.config` overlaid by the item's `format.config`,
and every path that reads a declared file uses it: runs, extract, merge, and
the measurement paths (coverage, status, the review queue, the bilingual
checks). A measurement that ignored it would count a different set of units
than the run produced.

## Consequences {#consequences}

- Re-running a flow translates only blocks whose source hash is not already
  recorded for the target locale.
- Term match and memory lookup run in parallel, each writing its own overlay.
- Transaction semantics vary per provider, and a tool that fetches one block at
  a time is slow against a remote store.
- The recipe holds no credentials and no context file paths, so it is safe to
  commit, and two branches of one project resolve the same bindings.
- State outside the checkout means a fresh clone, a copied folder and a CI
  runner never inherit another checkout's vault or sync position by accident.
- Two concurrent writers of the recipe cannot both succeed from one read.

## See also {#see-also}

- [Coordinates and governance](coordinates-and-governance.md): the
  point content sits at and the governance that applies there.
- [The context store and graph](context-store-and-graph.md): the
  projection and the workspace holding the context.
- [Block state and the decision record](block-state-and-decisions.md):
  the ledger and the shards a snapshot writes.
- [Processing Engine](../engine/processing-engine.md) and
  [Tool System](../engine/tool-system.md): flow execution and the
  tool interfaces.

## Implementation notes {#implementation-notes}

- [kapi.yaml project file](../../implementation/context/kapi-project-file.md): the schema, loading, validation and saving of the recipe.
- [Checkout state](../../implementation/context/checkout-state.md): the state directory layout, its key, relinking and the parse cache.
