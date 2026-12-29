---
id: project-model
sidebar_position: 1
title: "The project model"
description: "Architecture decision: a kapi project is a folder with a kapi.yaml at its root. Each checkout's own state is stored under the data root, keyed by the checkout. The project's context is stored in a per-user workspace outside every checkout."
keywords: [kapi project, kapi.yaml, .kapi, project manifest, project model, context, workspace, store.db, checkout state, architecture decision, neokapi]
---

# The project model

## Summary {#summary}

A kapi project is a folder with a `kapi.yaml` at its root. `kapi.yaml`
contains the user's declarative configuration:

- the project's identity;
- its content collections;
- its flows;
- the governance bound at points in the context space;
- any extension block for which a plugin has registered a schema.

`kapi.yaml` is committed together with the agent configuration and any flow
files.

The project's **context** (its terms, voice profiles, content memory and
decisions) is part of the context graph. It is stored in a per-user workspace
outside every checkout, with one database per project. Every clone and
worktree uses the same database
([the context store and graph](context-store-and-graph.md)).

Each checkout's own **state** is stored outside the checkout, in a directory
under the data root. The derived block store and caches are under `work/`.
The personal reader filters, a server's sync state and any redaction vault are
beside it. A checkout can contain files for importing context and generated
guidance for agents under `.kapi/`.

A `ProjectContext` resolves `kapi.yaml` into a runtime configuration. A
`Store` interface gives tools random-access storage beside the streaming
pipeline.

## Context {#context}

Real work needs to keep more than an in-flight stream of parts. Targets are
added over time, per locale. Several tools add independent annotation layers.
Re-running a flow should skip blocks whose source has not changed. Collections
group source files with different formats, outputs and target languages.

The channel-based `Part → Tool → Part` model
([the processing engine](../engine/processing-engine.md)) is a forward-only
transform with no random access. A declarative project manifest records the
configuration, and a store records the working state.

The project folder is the unit for daily work. It is also the unit that
people share, back up and commit. kapi finds it by walking up the directory
tree, as git does. Sometimes a folder cannot be shared: for a hand-off, an
archive or an air-gapped transfer. For these cases the single-file `.kpz`
parcel contains the same state without loss
([Content packages](../multilingual/content-packages.md)). A task-scoped
bilingual `.kpz` is sent to a reviewer
([Bilingual format interop](../multilingual/bilingual-interop.md)). You open a
parcel into a project, work in the folder, and pack it to send it.

## Decision {#decision}

### Project layout {#project-layout}

```
my-app/
├── kapi.yaml                   ← PROJECT MANIFEST (user edits; committed)
├── .mcp.json                   ← agent wiring written by kapi init (committed)
├── .claude/skills/kapi/SKILL.md
├── .kapi/
│   ├── rules.md                ← generated guidance for agents
│   ├── voice.yaml, terms.json  ← read by `kapi store import`
│   ├── profiles/  memory/  state/
├── flows/                      ← file-per-flow definitions named by flows_dir ([Flows and I/O binding](../engine/flows-and-io-binding.md)), when used
├── src/                        ← authored sources (user-owned)
└── i18n/                       ← writer output (generated)
```

Each area has one owner:

- **`kapi.yaml`** belongs to the user. It is hand-edited YAML and is
  committed. Because the filename is fixed and conventional, every editor and
  code host applies YAML highlighting and diffs to it without any file-type
  registration. Every other artefact that kapi writes ends in the suffix of
  its serialization, with any document marker before it (`.kbf.json`,
  `.memory.json`, `.overlays.jsonl`). Only `.kpz`, a zip that nobody edits by
  hand, has a dedicated extension.
- **The agent wiring** is the MCP entry and the short skill that `kapi init`
  writes for coding agents ([the kapi CLI](../surfaces/kapi-cli.md)).
- **Context files** under `.kapi/` are an input to the store. A gate never
  reads them directly. `kapi store import [dir]` reads a terms bundle, voice
  profiles, content-memory bundles and decision-record shards into operations
  ([Context operations](context-operations.md)). With no path it reads
  `.kapi/`. The generated `.kapi/rules.md` gives agents guidance derived
  from the context. `kapi.yaml` binds voice profiles and
  terms stores by name and contains no context file path. A `kapi.yaml` that
  contains one fails to load, and the error gives the import command that
  reads the file.
- **Sources** under `src/**` are written by the user and referenced by
  `kapi.yaml`.
- **Writer outputs** are produced by the format writers that `kapi.yaml`
  declares. The application reads them.

Shared reader filters are a project setting in the context store. Flow files
are stored in the committed directory set by `flows_dir:`
([Flows and I/O binding](../engine/flows-and-io-binding.md)).

### Checkout state {#a-checkouts-own-state}

Each checkout's own state is stored under the data root, in
`<data root>/checkouts/<key>/`, and never in the checkout. The directory
contains:

- the checkout's location record;
- personal saved filters;
- the withheld originals ([Redaction and clearance](redaction.md));
- a server's refs and sync cache
  ([Freshness and the composite ref](freshness.md));
- `work/`, which contains this checkout's projection
  ([the context store and graph](context-store-and-graph.md)) and its caches.
  It is always safe to delete.

The directory layout is in
[Checkout state](../../implementation/context/checkout-state.md#the-layout).

The state directory's key is a hash of two values: the checkout's resolved
location, and the operating system's identity for its root folder
([the key](../../implementation/context/checkout-state.md#the-key)). No file
in the checkout affects the key. A repository cloned at a path where another
project was before therefore starts with no state. Two checkouts of one
project have separate state. A rename on the same volume keeps the state. A
copy, a restored backup or a move to another volume starts with no state.
`kapi state relink --from <old>` moves the old state across after it compares
the recorded project with the checkout's project. `kapi state import` imports
state that an earlier kapi version left inside a checkout. Both commands list
every file and move exactly the files they listed. Neither command runs from
an agent or MCP.

Deleting `work/` only means a re-extraction. Deleting the whole directory
also deletes the redaction vault, whose withheld originals are local-only and
cannot be regenerated ([Redaction and clearance](redaction.md)). It also
deletes the sync position with the server and any anonymous claim token. The project's
context stays in the workspace.

The key, rename handling, notices, relink rules and the parse cache that CI
keeps between runs are described in [Checkout state](../../implementation/context/checkout-state.md).

### Project creation {#how-a-project-is-created}

`kapi init` scans the directory. It applies every `.gitignore` and skips
hidden, dependency, vendored and build directories. It writes a `kapi.yaml` with
one collection for each kind of content it recognises. The format registry
determines what counts as a document. A file in a built-in format whose
family contains documents is content wherever it is. Such files are grouped
by top-level directory and extension. i18n catalogues are recognised by the
layouts of the framework presets, or by a path that contains the source
language. A catalogue whose name contains another language is a translation and
is left out. So is a folder of documents with the name of another language,
when at least half of its files have an original at the same path without that
folder, or when it is in a folder of languages such as `i18n/`. `kapi init`
writes such a folder under `defaults.exclude`. Each collection has a comment that states what it matched. If the
project already has a `kapi.yaml`, `kapi init` does not change the collections. It
reports the content that no collection reads.

A program can store the `kapi.yaml` of a folder in memory before it writes the file
(`project.HoldDraft`). While no file is at the path, every read of the project by
that path returns the one in memory, and a file written there takes its place. Kapi
Desktop opens a folder this way
([Kapi Desktop](../surfaces/kapi-desktop.md#the-rail-and-the-overview)). A
`kapi.yaml` in memory is never found by walking up from a folder, and the
workspace does not register its project.

### `kapi.yaml` {#the-recipe}

`kapi.yaml` is a YAML document parsed into a `KapiProject`:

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
`name` is the human-readable label. `kapi.yaml` keys are snake_case. kapi rejects
a camelCase spelling, and the error gives the correct key.

`defaults.tools` contains per-tool presets. They apply wherever the tool runs
in a project flow. A step's own config overrides them per key. Resolution
happens when the tool is constructed, so the data-flow and placement gates
([the tool system](../engine/tool-system.md)) validate the same merged config
that the runtime uses. `defaults.locales` adds per-target-language presets on
top. A preset for a tool that kapi does not have, and a setting that the tool
does not have, each give a warning and no error. A tool, a setting of a tool or a
field in the wrong place gives a warning with the right place. So an earlier kapi can load a
`kapi.yaml` that has a tool or a setting of a later one.

The other `kapi.yaml` key families are described in other ADs:

- `profiles:`, `channel:`, `defaults.coordinates`, a collection's or item's
  `coordinates:`, `axes:` and `places:` place content in the context space and
  bind governance there ([Coordinates and governance](coordinates-and-governance.md),
  [Places](places.md)).
- `source_only: true` marks a collection with no target language. A
  collection that has this key and also a target is rejected at load.
- `defaults.frozen_languages` lists languages the project no longer drafts
  but still publishes. `kapi up` leaves them as they are, and a server keeps
  their stored translations in its delivery bundle. A language is either a
  target or frozen; a `kapi.yaml` that lists one in both fails to load
  ([Content delivery](../server/content-delivery.md#delivery-bars)).
- `defaults.flow`, `defaults.translate_after`, `defaults.materialize` and the
  gate keys (`ship_gate`, `ship_gates`, `established_gate`, `gates`) control
  the update loop ([The kapi loop](/kapi/convergence),
  [The context store and graph](context-store-and-graph.md#the-workspace-home)).
- `defaults.wording` contains the settings of the built-in wording check, which
  reports things described as people in English content. The check is on
  without the key, and its findings only report unless the key sets
  `fails: true` ([Plain Wording](/reference/checks/plain-wording)).
- `kapi.yaml` addresses folders and files, never blocks inside a file. A
  slot's kind, exact limits and notes are stated on the element or in a
  context file beside the content (`.kapictx.yaml` for a folder,
  `<file>.kapictx.yaml` for a file), and a `kapi.yaml` with a content item's
  `blocks:` or `constraints:` fails to load
  ([Coordinates and governance](coordinates-and-governance.md#context-files)).
- `context:` is not a `kapi.yaml` key. A `kapi.yaml` that contains it fails to load
  with `project.ErrContextBlock`, and the message gives the instruction to
  remove the block. See [remote servers](#converging-somewhere-else) for where
  the context is kept.
- `defaults.engine` and `defaults.formats` control format detection and
  reader configuration (see below). `defaults.annotations` selects which
  stand-off annotations a writer renders inline.
- `priority:` on a collection sets the order of review work (`high`,
  `normal`, `low`). Its default comes from `defaults.priority`.

The [project manifest reference](/reference/project-manifest) lists every key, and
[kapi.yaml project manifest](../../implementation/context/kapi-project-file.md)
gives the struct layouts and validation rules.

`kapi.yaml` contains provider names only. Credentials are stored in the OS
keychain ([the kapi CLI](../surfaces/kapi-cli.md)) or the environment, so
`kapi.yaml` is safe to commit.

Discovery walks up from the current directory to the first file named exactly
`kapi.yaml`. `-p <path>` overrides it, and
`KAPI_NO_PROJECT=1` opts out.

### Writing `kapi.yaml` {#writing-the-recipe}

Every write to `kapi.yaml` goes through one save function. It takes the
file's lock. It writes only if the file still has the content it was read
from. Otherwise it reports that the project manifest changed and writes nothing. A full
edit reads, edits, checks and writes under that lock. A single-field
setter edits the YAML in place and keeps comments, blank lines and key order.
A `recipe` operation in a `kapi apply` change set uses the same setter. A
person, an agent and the desktop app therefore edit `kapi.yaml` under the same
rule.

### Project identity {#project-identity}

`id:` is the stable project identity. `name:` is an editable label.
`kapi init` generates the id from a cryptographic random source only: `prj_`
followed by lowercase base32 of 128 random bits. The id is safe unquoted in
YAML, URLs and shells.

Everything kapi records about a project is keyed on the project's identity.
This includes the workspace's project key, which selects the context store
([the context store and graph](context-store-and-graph.md)), and the scope
tuple that every graph node and edge is written under. A rename, a moved
folder and a second checkout therefore all use the same context. A `kapi.yaml`
with no `id:` is keyed by its name. A `kapi.yaml` with neither is keyed by its
checkout. `kapi init --mint-id` writes an id. The setter rejects any attempt
to clear or replace an existing id, because that would disconnect the project
from its recorded context.

A project created on a server has its identity before any checkout exists. The
server generates its context key and opens its log
([Context operations](context-operations.md#surfaces)). A checkout can connect
to it with `kapi init` against the project on the server, or by connecting an
existing `kapi.yaml`. The checkout then uses that key. The key is written into
`kapi.yaml` as `id:` through the same locked save, and kapi pulls the project's
log. The checkout therefore continues the log that the server started. The
rules for the project manifest's existing id are:

- A `kapi.yaml` with no id gets the key.
- If nothing is recorded on this machine under the project manifest's id, the id is
  replaced. An example is an id that `kapi init` generated just before
  connecting.
- If context is recorded under the project manifest's id, kapi rejects the connection
  with an identity conflict and leaves `kapi.yaml` unchanged.

A checkout never generates a second identity for a project that already has
one. When a checkout creates the project on the server itself, it sends its identity,
and the server uses it as the key.

### Content paths {#content-paths}

Each content item's `path` is a doublestar glob. One item can therefore
cover a directory of mixed content, with the format detected per file. A
collection's `base` is its directory, and every path in the collection is
relative to it. An item's own `base` is the root that a matched path is made
relative to for target tokens. `target` is a path template expanded per file
and language. If a target is a directory, kapi mirrors the source tree under
it. kapi rejects a target that resolves outside the project at load time. The
token list is in the
[project manifest reference](/reference/project-manifest#source-and-target-paths).

### Project manifest extension mechanism {#recipe-extension-mechanism}

The project, its defaults, each collection and each content item store
unknown keys in an inline map. A layer built on the framework registers a
typed schema per scope at start-up (`RegisterExtensionGroup`). Validation
decodes each key that has a registered decoder. Keys with no decoder
round-trip verbatim, so binaries with different plugin sets stay compatible.
A key that neither kapi nor an installed plugin uses has no effect, and kapi prints
a warning about it. The warning gives the known key when the two are similar, or the
right place for a key in the wrong one. A key that starts with `x-` is for the notes
of a person and gives no warning. A warning never stops a command.

`requires:` maps a plugin name to a version constraint. If a `kapi.yaml` requires a
plugin whose extensions are not registered, it fails to load with an install
hint. kapi does not silently ignore the plugin's block. The scope enum,
decoders and a worked example are in
[Note: Plugin model](../../implementation/engine/plugin-model.md).

The server plugin's schema registers `preview` at collection scope. It gives the location where a collection's strings can be read in
place. It is stored on the collection's context entry and included in that
entry's hash.

### Remote servers {#converging-somewhere-else}

The `server:` block identifies a project on a
[remote server](../server/server-protocol.md). It affects two decisions.

**Where to share context.** With a `server.url`, the host keeps the
context on the server, because reviewers and checkouts need the same project
context. Without a connection, context stays local. No other key sets this.
`kapi init --server` writes the block.

**Where to run the update loop.** The framework looks up a project extension
marked as the server binding. It reads `url:` and `converge:` from that block.
A server run also needs an installed plugin that provides `server-up`.
See [choosing local or remote](../server/server-convergence.md#where-kapi-up-runs)
for the local fallback and [the `kapi.yaml` note](../../implementation/context/kapi-project-file.md#extensions-and-the-venue)
for the separate lookups.

A top-level key `kapi.yaml` no longer has, a server key of an earlier release
among them, fails the load with the key that replaced it. Kept as an unknown
extension, it would leave a connected project running as a local one.

An unknown key in a gate rule or its `when:` selector fails the load too, as does
a gate key under `defaults:` or `translate_after` at the top level. Ignored, such
a key would change which content a gate applies to, or leave the project without
the gate. The check is on the file: the governance document that a push sends
contains no gates, and a server still reads a stored document with an unknown key.

The project settings in `kapi.yaml` are sent with its governance document: the
server's `converge:` policy, `defaults.translate_after`,
`defaults.frozen_languages` and the project manifest's term rules
([Terms](terms.md#the-terms-gate)). Each is resolved to its effective
value. A push sends them in one governance write
([Context operations](context-operations.md#governance-writes)). The write
takes effect only if the pusher has permission to manage the project.
Otherwise it is stored as a suggestion. Every change needs that permission,
in either direction.

### Content collections {#content-collections}

A collection lists the source patterns that kapi extracts from, and the
reader for each. Extracted blocks pass through the project's executor. Block
state (hashes, per-locale targets, overlays) is kept in the checkout's store.
The `exec` format runs a declared command once per collection. It streams the
matched paths on stdin and reads NDJSON block records from stdout. kapi runs
the command verbatim from the project root. For this reason the exec class
needs explicit consent ([Execution trust](../engine/execution-trust.md)).

### The store interface {#the-store-interface}

Flows and tools read and write blocks and overlays through the `Store` and
its sessions. A session defines the transaction scope. Each provider reports
its capabilities: random access, concurrency, remoteness, writes and
persistence. There are two providers: an in-memory one for tests and ad-hoc
runs, and the block tables in the checkout's `work/store.db`. The browser
build uses a path-keyed in-memory store. Tools never open the database
directly.

A tool that needs random access implements `SessionTool`. It receives the
session beside the streaming channels. The executor opens one session per run
and controls the transaction boundary. Tools never commit or roll back. Term
enforcement, multi-pass statistics and whole-store checks use this path. The
interface listings are in
[kapi.yaml project manifest](../../implementation/context/kapi-project-file.md#runtime-projectcontext-and-the-store).

### ProjectContext {#projectcontext}

A `ProjectContext` connects the static project manifest to the live runtime. Every
consumer in project mode builds one. It resolves the source and target
locales, encoding and parallelism, the allowed format sources, and the
per-format defaults.

The allowed sources are `built-in` plus each plugin that `kapi.yaml` declares.
A plugin that is installed globally but not declared adds no formats, tools
or presets to the project. A flow that uses one of its tools produces a
warning at validation. Detection is content-aware and applies the project manifest's
priority overrides per call, so concurrently open projects never race on a
shared registry. A format declared on a content item skips detection. Content
resolution expands patterns, applies ignore rules and detects formats. The
CLI and the desktop app use the same code for it.

Reader configuration is part of a content unit's identity. The effective
config is `defaults.formats.<format>.config` with the item's `format.config`
applied on top. Every path that reads a declared file uses it: runs, extract,
merge, and the measurement paths (coverage, status, the review queue, the
bilingual checks). Without it, a measurement would count a different set of
units than the run produced.

## Consequences {#consequences}

- Re-running a flow translates only blocks whose source hash is not already
  recorded for the target locale.
- Term match and memory lookup run in parallel, and each writes its own
  overlay.
- Transaction semantics differ per provider. A tool that fetches one block at
  a time is slow against a remote store.
- `kapi.yaml` contains no credentials and no context file paths. It is safe to
  commit, and two branches of one project resolve the same bindings.
- State is stored outside the checkout. A fresh clone, a copied folder or a CI
  runner therefore never gets another checkout's vault or sync position by
  accident.
- Two concurrent writers of `kapi.yaml` cannot both succeed from one read.

## See also {#see-also}

- [Coordinates and governance](coordinates-and-governance.md): the
  point where content is placed and the governance that applies there.
- [The context store and graph](context-store-and-graph.md): the
  projection and the workspace that stores the context.
- [Block state and the decision record](block-state-and-decisions.md):
  the ledger and the shards a snapshot writes.
- [Processing Engine](../engine/processing-engine.md) and
  [Tool System](../engine/tool-system.md): flow execution and the
  tool interfaces.

## Implementation notes {#implementation-notes}

- [kapi.yaml project manifest](../../implementation/context/kapi-project-file.md): the schema, loading, validation and saving of `kapi.yaml`.
- [Checkout state](../../implementation/context/checkout-state.md): the state directory layout, its key, relinking and the parse cache.
