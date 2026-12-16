---
id: content-packages
sidebar_position: 6
title: "Content packages"
description: "A family of deterministic, lossless JSON formats, one per content atom, and a .kpz container that bundles them with the project recipe into a portable file. The container has three profiles: a whole-project snapshot, a bilingual interchange file for one task, and a project's shared context with its history."
keywords: [neokapi, architecture decision, kpz, package, content bundle, memory bundle, terms bundle, pack, unpack, interchange, workspace, determinism]
---

import { LanesDiagram } from "@neokapi/docs-shared";

# Content packages

## Summary {#summary}

neokapi defines a family of native, deterministic, lossless serialization
formats, one for each content atom. A **`.kpz` package container** bundles them
into a portable snapshot of a project's authoritative content:

| Atom | Native format (lossless) | Package member | Interchange format (lossy) |
| --- | --- | --- | --- |
| blocks and targets | content bundle (`.kbf.json`) | `blocks/*.kbf.json` | XLIFF / PO |
| stand-off overlays | overlay records (`.overlays.jsonl`) | `annotations/*.overlays.jsonl` | none |
| content memory | memory bundle (`.memory.json`) | `memory.json` | TMX |
| terms | terms bundle (`.terms.json`) | `terms.json` | TBX |
| voice profiles | profile document (`voice.yaml`) | `voice/*.yaml` | none |
| the decision record | state shards (`.jsonl`) | `decisions/*.jsonl` | none |
| media | opaque blobs | `media/*` | none |

Every format in the family is JSON, and its suffix shows this. A marker segment
before `.json` identifies the kind of file. `jq`, a code host, and editor
syntax highlighting still recognize it as JSON. A bare custom extension would
add the marker but break every tool that detects JSON by extension. Only
`.kpz` has its own extension, because it is a binary zip that nobody edits by
hand.

Inside a package, the memory and terms members use the plain conventional
names. If you unzip a package by hand, you see the names the rest of the
tooling uses. The names are **for display only**. Unmarshalling routes every
member by its manifest content type, never by filename. A member's path can
therefore change without changing how kapi reads the package.

The package itself is a deterministic zip with a manifest. The manifest lists a
SHA-256 for each member and a Merkle root hash. The package is the **at-rest
counterpart** of the sync wire's chunk set and uses the same content types.

## Why native formats {#why-native-formats-at-all}

The content bundle already gives blocks a deterministic, hashable, lossless
form on disk. The other content a project owns had no such form, and the
interchange formats cannot provide one:

- **TMX** keeps the multilingual variants a translation tool understands. It
  drops, without warning, the extra data a memory entry has: entity mappings
  including the cross-link to a term concept, provenance origins and import
  sessions, properties for each entry, and notes.
- **TBX** maps the standard terminology fields. It drops a concept's native
  fields: whether a term came from terminology or from a voice vocabulary, the
  competitor flag, and the extensible property map.

Without a lossless serialization, you cannot back up a whole project, move it
between machines, seed a new working copy, or build a deterministic test
fixture. A lossy serialization also cannot correctly **rebuild the derived
stores** that a runtime builds from this content.

A second point shaped the design. The project already separates
**authoritative content** (the content files and the context in its store) from
everything a run derives from them: the checkout's projection and the cache,
which you can delete at any time
([the context store and graph](../context/context-store-and-graph.md)). A package
should contain the authoritative content. It should never contain the derived
stores or the secrets.

## One tier per store {#one-tier-per-store}

Each atom's native format round-trips its full model, and all formats follow
the same rules. Each has a `kind` magic string and a `MAJOR.MINOR` schema
version. A reader rejects an unknown major version and accepts an unknown minor
version. Each has a **deterministic** encoder (sorted keys and records, no HTML
escaping, a trailing newline), so output stays stable for content hashing and
for `git diff`.

- The **content-memory bundle** converts wire records to and from memory
  entries. Variant content reuses the canonical run serialization. Inline
  codes, placeholders, and plural and select constructs therefore survive
  exactly as they do in the blocks of a content bundle.
- The **terms bundle** uses the concept type directly, which already has JSON
  tags. There is one source of truth and no separate wire type that could drift
  from it, so every native field is kept by construction.

There is exactly **one tier per store**: the bundle. A project commits it,
because reviewers must be able to diff memory and terms line by line. The
compound `.json` suffix makes that diff readable in a browser and searchable
with `jq`. A second, compressed form for each store would add nothing that
`zip` and `gzip` do not already provide.

The **suffix** identifies a bundle, and the location does not, because a
project can have more than one bundle per store. Terms are the exception. A
project has exactly one set of terms, so it has a conventional location
([Terms](../context/terms.md)). Content memory has no conventional location,
because a project builds up one bundle per content area, and no single file
could serve as a default.

## The container {#the-container}

The `.kpz` format is a deterministic zip (stored entries, fixed timestamps,
sorted order). It contains a manifest and one member per content type. The
manifest lists each member with its content type and SHA-256. A Merkle root
hash over the sorted member hashes gives the package a stable content identity
that does not depend on the zip framing. Unmarshalling validates the envelope,
every member checksum, and the root hash.

Membership is set **per table, not per file**. Whether a subsystem is present
depends on its rows, not on a file. A pack therefore includes only the parts
that contain data. An empty subsystem adds no member, the same as an absent
one.

## Two tiers: native and interchange {#two-tiers-native-and-interchange}

- **Native (lossless)**: the format family and `.kpz`. Use these for packing,
  caching, hashing, and any flow that must rebuild project state exactly.
- **Interchange (lossy)**: XLIFF and PO for blocks, TMX for content memory,
  TBX for terms. Use these to send content outside your organization to the
  wider translation industry. They remain the export path and are **never**
  package members, because they cannot represent the native fields
  ([Bilingual format interop](bilingual-interop.md)).

## Parcels and workspaces {#a-parcel-and-the-workspace-it-opens-into}

Daily work happens in an **ambient project**. kapi finds it with a git-style
upward walk ([the project model](../context/project-model.md)), and you never type
its path in a command. A `.kpz` is a **parcel**: a file that you send across a
boundary, and you only refer to it at that boundary. You do not work *inside*
one. To work on a parcel you receive, you open it into a project, and you pack
it again to send it. This is the same split as between a working tree and a
bundle. It is also why you never type a `.kpz` path in the everyday loop.

| Boundary | Parcel | Fidelity | Verbs |
| --- | --- | --- | --- |
| Time or space, in-ecosystem (backup, transfer, seeding) | **project `.kpz`** | lossless native | `pack` / `unpack` |
| To a translator or reviewer | **bilingual `.kpz`** | lossless native | `extract` / `merge` |
| To a third-party translation tool | XLIFF 2.x / PO | interoperable, lossy | `extract` / `merge` |
| To a hosted platform layer | the sync wire, the package's network counterpart | lossless, streamed | `push` / `pull` |
| One project's shared context, with its history | **context `.kpz`** | lossless native | `context export` / `context import` |

One container therefore supports **three exchange profiles**. The manifest
kind distinguishes them:

- **Project profile** (`kapi-project`): the whole project, with every locale,
  the full recipe, content memory, terms, overlays, source identity and
  skeletons. This is the snapshot that `pack` and `unpack` move.
- **Bilingual profile** (`kapi-interchange`): a slice for one task and one
  source→target pair. It contains the blocks with faithful inline codes, the
  segmentation and alignment overlays, the skeleton of each source, and the
  relevant memory matches and term context. It excludes other locales, the full
  recipe, and raw source. This is neokapi's native interchange format: the
  parcel that `extract` sends and `merge` reads. Its interchange task records,
  by block id, the revisions each unit was extracted against. `merge` uses them
  to apply the returned targets through the change service and writes each
  translation from the project's source
  ([Bilingual format interop](bilingual-interop.md)).
- **Context profile** (`kapi-context`): one project's shared context in the
  layout a context backend uses. It contains the segments of its operation log
  under `log/` and the blobs they refer to under `blobs/`. `kapi store export`
  writes one. `kapi store import <file>.kpz` merges it the same way a pull
  merges from a backend, history included. A file has no authority of its own,
  so the import replays the log and checks each operation against the actor it
  records. The profile contains no checkpoint. Content files, blocks and
  skeletons are excluded
  ([the context store and graph](../context/context-store-and-graph.md)).

A fifth profile, the checkpoint (`kapi-checkpoint`), is internal. It contains a
project's projection tables as of one operation. A rebuild and a first pull
start from it instead of replaying every earlier operation. A table too large
for the archive is stored in parts, as blobs listed in its manifest. On a
context backend, these are under `blobs/` next to the blobs the log refers to.

These profiles are exchange archives. Open or merge their contents before you
work on them.

The context profile has one member kind, `layout`. Its path is the file's path
in the layout. kapi rejects a layout member outside `log/`, `blobs/` or
`checkpoints/` on write and on read. Members are content and are included in
the archive's root hash.

## Working state, hand-off, and resume {#working-state-hand-off-and-resume}

A `.kpz` is both an at-rest snapshot of finished content **and** a container
for work in progress. You can stop work, move it between machines, and continue
where you stopped. Existing mechanisms provide this, and there is no separate
family of step-by-step verbs.

<LanesDiagram
  lanes={[
    {
      title: "ad-hoc workspace",
      sub: "no project: the parcel is the unit",
      steps: [
        "extract <sources> -o work.kpz",
        "run / exec transforms the cache in place",
        "merge work.kpz emits the documents",
        "pack work.kpz writes back to the file",
      ],
      role: "io",
    },
    {
      title: "cached resume",
      sub: "inside a project",
      steps: [
        "a run executes against the persistent block store",
        "a tool appends an overlay keyed by (kind, blockHash)",
        "re-running skips work whose overlay is present",
      ],
      role: "tool",
    },
    {
      title: "project snapshot",
      sub: "the whole project as a parcel",
      steps: [
        "pack exports overlays, content, skeletons, recipe",
        "unpack restores into another machine's .kapi/",
        "the recipe comes back as a runnable kapi.yaml",
      ],
      role: "annotate",
    },
  ]}
  handoff="same store, same overlays"
  caption="Three ways to move work. All three read and write the same content-addressed overlays."
/>

**The ad-hoc workspace.** A `.kpz` is the portable bundle. At runtime, kapi
uses a persistent **shadow cache** keyed by the file's absolute path, so the
working directory stays a single file. Three pipeline-stage verbs work without
a project. `extract <sources> -o work.kpz` reads the sources and records a
recipe. Running any tool or flow *on* the `.kpz` transforms it in place against
the cache's block store for each source. This is incremental and does not
rewrite the file. `merge work.kpz` writes the finished documents from the
cache, one file per source and locale. kapi rewrites the `.kpz` itself only
when you write it back explicitly with `kapi pack work.kpz`.
`kapi unpack --list work.kpz` reports whether the cache is **dirty**, which
means its content root hash differs from the packed file. Block ids are unique
only within one document, so each source has its own store and each overlay is
tagged with its source. A transform reuses overlays that already exist instead
of computing them again, so the output is the same as a one-shot run.

**Cached resume in a project.** A project run executes against the project's
persistent block store. That store is append-only and content-addressed. A tool
appends an *overlay* keyed by kind and block hash and does not rewrite a block.
A session tool therefore caches its result for each block and loads it on a
later run. Running a flow again skips work that is already done. The store is
the workspace, and to resume you run the flow again.

**The project snapshot.** `pack` exports the block-store overlays, the content
memory and terms, the source identity and skeletons, and the **full project
recipe** into a portable `.kpz`. `unpack` restores it into another machine's
state directory and rebuilds a complete recipe. A `.kpz` relates to a project
directory as a bundle relates to a repository. Because it includes the recipe,
it is a *runnable* bundle.

### Progress from content {#progress-is-derived-from-content}

The store is content-addressed. Whether step X has run therefore depends only
on the content: *does X's overlay exist, anchored to the current block
hashes?* This makes cached resume correct and idempotent. Running again does
nothing where the overlay exists. A changed source gets a new block hash, so
only the affected work runs again. Crash safety comes for free. If a crash
happens before an overlay is committed, the overlay is absent and the next run
redoes the work. There is nothing to reconcile.

The design **avoids** an authoritative progress journal on purpose. A journal
would be a second source of truth that can drift from the content. It also
cannot stay correct when the content changes underneath it: a block with a new
hash makes a "done" entry wrong without any warning. To keep a journal correct,
you would have to rebuild the content addressing that the store already
provides.

The one durable record beyond content is **advisory provenance**. `pack --log`
appends a hash-chained line to a history member. This gives a hand-off a
tamper-evident chain of custody. `unpack` verifies it and warns if the chain is
broken. It always ranks below content: it is excluded from the package root
hash, kapi never reads it to make a decision, and you can delete it without
losing work. A default pack is byte-deterministic. A journal *is* the right
tool for actions with effects outside the content (sent mail, a charged card, a
paid API call). Those belong to the audit subsystem. Progress tracking stays
entirely in the overlays.

## Package contents {#what-a-package-carries}

A `.kpz` is the portable counterpart of a project. It contains the project's
**portable authoritative state**, both its content and the intent recorded
about it, and nothing specific to one environment. One principle sets what
goes in:

> Pack authoritative state, not caches or secrets. **Content** defines the
> package identity (the Merkle root hash). The **recipe** is metadata and is
> excluded from it. Secrets are never packed. They stay in the OS keychain and
> never appear in a recipe. Caches are rebuilt on unpack. A `.kpz` has no
> runtime, so any recipe part with side effects is packed **inert**. It becomes
> active again only when it is unpacked into a project, with explicit
> re-authorization and opt-in re-enabling.

**The whole recipe is packed as intent.** A package embeds the project recipe
as is (flows, plugin declarations and requirements, defaults, content, preset,
and any platform extension blocks). It uses the same schema as a `kapi.yaml`,
so there is one source of truth and no separate intent model. Flows are
ordinary framework intent, so they are packed like any other recipe field. A
standalone `.kpz` can run its own named flows, and `unpack` rebuilds a complete
recipe. This makes a package a **project in a file**
([Flows and I/O binding](../engine/flows-and-io-binding.md): a flow is portable
composition and has no I/O of its own).

**Source is packed as identity plus skeleton. Raw bytes are opt-in.** A package
always records each source's identity (logical path, format, content hash) and
the skeleton of each source. The skeleton is the round-trip template `merge`
reuses. That is enough for the core loop. An in-place transform reads only
blocks and overlays. `merge` rebuilds the per-locale files from the skeleton.
`unpack --list` detects drift from the source hash. You only need the raw bytes
to *re-extract* with different settings. kapi therefore embeds them only on
request (`--with-source`), so a default package does not duplicate source that
is already under version control. The skeleton is the derived extract and not
the original document.

`unpack` writes those raw bytes back into the working tree under their logical
paths, because re-extracting on the receiving side is the reason to include
them. If a file already exists, unpack leaves it unchanged. The working tree is
authoritative for its own sources, the same rule as for the recipe. If a
member's logical path would lead outside the project root, unpack rejects it
and does not write it.

| Concern | In a project | In a `.kpz` | Disposition |
| --- | --- | --- | --- |
| flows | recipe + flow files | recipe `flows` | **packed** |
| plugin declarations and requirements | recipe | recipe | packed (binaries re-resolved via the registry) |
| defaults, content, preset | recipe | recipe | packed |
| extension blocks with side effects, at any scope | recipe extras | recipe extras | packed **inert** |
| path-valued recipe fields | recipe | recipe | packed **contained** |
| content memory / terms | the project's context store | `memory.json` / `terms.json` | packed (lossless) |
| blocks, targets, overlays | block tables (derived) | bundle + overlay members (authoritative) | packed |
| unit state | the decision ledger | the bilingual profile ([Bilingual format interop](bilingual-interop.md)) | packed |
| source identity | working tree | the manifest | packed |
| source skeleton | extraction cache | `skeletons/<id>` | packed |
| raw source bytes | working tree | `source/<name>` | opt-in |
| secrets | OS keychain | none | **never packed** |
| derived stores and caches | the work directory | none | regenerated on unpack |
| plugin binaries | user or system install | none | re-resolved via the registry |
| provenance | none | the history member | opt-in, excluded from the root hash |
| a project's identity and display name | the workspace registry | `workspace.json` | packed (workspace profile) |
| the directories a project was worked in | the workspace registry | none | **never packed** |

## Path containment on ingest {#a-packaged-recipe-may-only-name-places-inside-the-project-it-lands-in}

The format relied on the *packer* to remove anything unsafe to share, and a
hostile packer would not do that. kapi therefore runs the same cleanup again on
**ingest**, at the single point where this binary opens every package. The
cleanup removes exec-class steps and formats, and the per-tool config that
would enable them. It removes extension blocks with side effects at every scope
where they can be registered. It also removes any path-valued field that leads
out of the project or starts at the root: the terms and memory source bindings,
the redaction rules file, the voice profile file, and the base and target
templates of each content entry.

The difference is intended. A project's **own** recipe may specify an absolute
destination, because its owner has the right to publish outside the tree. A
recipe from a package was written for a different machine. No removal is fatal.
kapi reports each removal, so the recipient sees what the author intended.
Every one of these fields has a defined meaning when it is unset.

Plugin **requirements** stay on purpose. They declare which plugins the
package's flows need. Removing them would delete a statement of fact without
removing any capability. A recipe installs nothing by itself, and a missing
plugin that is not declared just fails later with a worse error. Any install
kapi prompts for comes from the signed plugin registry. A package can request a
plugin that neokapi publishes, but it cannot supply code of its own.
[Execution trust](../engine/execution-trust.md) draws the same line. "Install the
plugin this recipe requires" and "run the commands this recipe lists" are
different classes of decision, and kapi withholds only the second.

**Source of truth on round trip.** When a package is unpacked into a project,
or sits next to one, the recipe on disk is authoritative and the package is a
snapshot. A standalone package is authoritative by itself. Intent never lives
in two active places that can drift apart.

With **no** project in scope, `unpack` creates one. It is a directory next to
the snapshot, named after the recipe, with that recipe as its `kapi.yaml`.
This write is the only time unpack turns a package into intent, so unpack
prompts you at that point. If you accept, a later run here executes flows that
someone else wrote. If you decline, unpack leaves nothing behind and says so,
because the content needs a project and a project needs a recipe. Unpacking the
same snapshot again finds the project it created and updates the state without
prompting.

## Consequences {#consequences}

- A project's full content serializes without loss and can be restored into
  new stores. A round-trip test enforces this: fill real stores, pack, unpack
  into new stores, pack again, and check that the bytes are identical.
- TMX and TBX remain the formats for industry interchange. Their data loss is
  documented and intended.
- Every member is deterministic and hashable, so a package and each of its
  members has a stable content hash. The Merkle diff that the sync engine runs
  over the network also works for packages at rest.
- The content bundle format is unchanged. The family is built around it and
  does not extend it.
- You can hand off working state and resume a flow against a warm store.
  Progress comes from content, without a journal. Recipe content with side
  effects is packed inert. Receiving a package therefore cannot trigger a
  network call, a hook, or an automation until you adopt it into a project.

## Related {#related}

- [The content model](../foundations/content-model.md): the runs and overlays every bundle serializes
- [Identity](../foundations/identity.md): content hashing and the Merkle root
- [The content-model wire schema](../foundations/wire-schema.md): the schema-version contract the family shares
- [Flows and I/O binding](../engine/flows-and-io-binding.md): why a flow is portable and can be packed in a recipe
- [Execution trust](../engine/execution-trust.md): the rule the ingest cleanup enforces
- [Bilingual format interop](bilingual-interop.md): the bilingual profile in use
- [The project model](../context/project-model.md): the ambient project you open a parcel into
- [The context store and graph](../context/context-store-and-graph.md): the derived store a package excludes on purpose
- [Terms](../context/terms.md) · [Content memory](../context/content-memory.md): the two bundles' models
- [Kapi format family and the .kpz package](/reference/serialization/project-archive): the reference for each member

## Implementation notes {#implementation-notes}

None.
