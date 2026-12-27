---
id: content-packages
sidebar_position: 6
title: "Content packages"
description: "Which project data a .kpz archive contains, how a recipient checks it, and when to transfer a translation task, a snapshot or shared context."
keywords: [neokapi, architecture decision, kpz, package, content bundle, memory bundle, terms bundle, pack, unpack, interchange, workspace, determinism]
---

import { LanesDiagram } from "@neokapi/docs-shared";

# Content packages

## Summary {#summary}

A translator needs the source and the revision of each translation to
review. A maintainer moving a project needs working content. A colleague
joining the project may already have the files and need the decisions that
govern them. Each handoff uses a different **profile** of the `.kpz`
container. The manifest declares which profile the receiver should read.

A profile defines what crosses that boundary. The archive's integrity
checks establish that the members match the manifest. Authority to change
a project comes from the receiving application.

## Why native formats {#why-native-formats-at-all}

A source sentence and its translation alone cannot represent the inline
codes, overlays and revisions that a subsequent edit depends on. Native
bundles preserve the records a receiving neokapi implementation needs.
A package groups related bundles and their supporting files so that they
can be sent together.

The project tree and its shared context have different lifetimes. Source
files can be transferred through version control. A context transfer must preserve
the decisions and the operations that led to them, even if the recipient
already has the source files.

## One tier per store {#one-tier-per-store}

The same bundle format serves as an individual exchange file and as a
member of a package. The producer of a package sets which records it includes.

- The content bundle contains [blocks and editions](../foundations/content-model.md).
- The memory bundle contains [content memory](../context/content-memory.md)
  entries and their variants.
- The [terms bundle](/reference/serialization/terms) can contain concepts and
  their relations. A project snapshot includes the concepts. To transfer
  the graph as well, export a terms bundle with relations or transfer the
  shared context.

The receiving application imports those records into its own stores. A
bundle does not prescribe a database implementation or a location for
the receiving checkout's state.

## The container {#the-container}

The manifest identifies each member by a path, a content type and a
SHA-256 digest. A reader uses the type to select a decoder. It uses the
path to find the member and resolve its links to other records. The
container can contain multiple members of one type.

The content root depends on the paths, types and digests of the content
members. `kapi.yaml` and other manifest metadata lie outside that root.
So does the optional provenance log. Two packages can therefore describe
different execution settings and still have the same content root.
Compare `kapi.yaml` separately when those settings matter.

A reader rejects an unknown profile, an incompatible schema version,
missing declared members, invalid paths and digest mismatches. It bounds
the work of reading an archive. See [package encoding and verification](../../implementation/multilingual/content-packages.md).

## Two tiers of interchange {#two-tiers-native-and-interchange}

Use the native interchange profile when both tools can read the package.
Use XLIFF or PO when a third-party translator needs those formats. The
[bilingual interchange decision](bilingual-interop.md) specifies how the
returned units identify the source and target revisions. TMX and TBX serve
a similar role for memory and terms.

## Parcels and workspaces {#a-parcel-and-the-workspace-it-opens-into}

| Profile | Who uses it | What the handoff preserves |
| --- | --- | --- |
| `kapi-project` | A project maintainer using `pack` and `unpack` | The available working content and the portable part of `kapi.yaml` |
| `kapi-interchange` | A translator using `extract` and `merge` | A task for a language pair, its source identity and the revisions each unit was based on |
| `kapi-context` | A project member using `store export` and `store import` | The project's shared operation log and the blobs it references |
| `kapi-workspace` | A browser session transferring its workspace | Files, the context of each project and standalone terms stores |
| `kapi-checkpoint` | The projection layer | A project's projected tables through a particular operation, for rebuilding state |

A context recipient checks the project identity and applies the same
admission policy as a pull. A person cannot grant an operation authority
by packing it. A checkpoint serves a different purpose. A reader can start
from a compatible checkpoint and replay later operations. The ordinary
file export of shared context leaves out checkpoints so that the receiver can
check the operations.

## Working state, hand-off, and resume {#working-state-hand-off-and-resume}

<LanesDiagram
  lanes={[
    {
      title: "Website checkout",
      sub: "Move working content",
      steps: ["Extract source files", "Pack a project snapshot", "Unpack into another checkout"],
      role: "io",
    },
    {
      title: "Translation task",
      sub: "Return a French draft",
      steps: ["Extract a bilingual package", "Edit the target", "Merge with revision checks"],
      role: "tool",
    },
    {
      title: "Shared context",
      sub: "Transfer reviewed decisions",
      steps: ["Export the project log", "Import for the same project", "Apply the admission policy"],
      role: "annotate",
    },
  ]}
  caption="Choose the transfer by what the receiver needs to do."
/>

The file-based workflow also supports an ad hoc workspace. Extracting
explicit source files with `-o work.kpz` creates a project package with a
workspace marker. This differs from the browser's `kapi-workspace` profile.
A tool can edit the ad hoc workspace in a local cache. Merge writes the
resulting documents and `pack work.kpz` writes the changed workspace back
to the archive. A project flow operates on project files. To run one
tool on a package, use `kapi exec`.

### Progress from content {#progress-is-derived-from-content}

The cache tracks each source independently. Two documents can reuse the
same block ID, so an overlay needs a source as well as a block identity.
An overlay in a snapshot shows what work was recorded. Each consumer checks
whether that result still applies to the current source and settings.

An optional history records provenance. A broken history chain produces a
warning on unpack. Corruption of a member's declared bytes still fails the
archive's integrity check, including for a history member.

## Package contents {#what-a-package-carries}

A project snapshot takes the available blocks and overlays, content
memory entries and term concepts. Empty stores contribute no members.
A `kapi.yaml` and source identities alone do not constitute a snapshot.
Use `kapi pack --dry-run` and `kapi unpack --list` to compare the project
and archive inventories.

The source inventory comes from extraction manifests. When an extraction
has recorded a skeleton, the snapshot can transfer that template to another
checkout. A subsequent pack can find the restored template even if the
recipient has no source file. Some formats emit no skeleton. To include
available raw source files as well, select `--with-source`.

A project snapshot does not replace the shared context log or back up
every file in the project tree. Keep source control and context transfer
in the recovery plan. In particular, transfer shared decisions and voice
profiles through [project context](../context/context-store-and-graph.md).

## Path containment on ingest {#a-packaged-recipe-may-only-name-places-inside-the-project-it-lands-in}

The recipient controls where files can land. Member paths stay inside
their permitted directories. Restoring raw source leaves existing source
files in place. The `kapi.yaml` of an existing project remains authoritative. When
no project exists, the recipient must accept the packaged project manifest before
kapi creates a project from it.

The host removes executable steps, external bindings and non-local output
paths from a packaged project manifest. It applies this policy again when opening
the archive, independently of the producer. A plugin requirement can
identify a dependency. The receiving host still controls installation
and [execution trust](../engine/execution-trust.md).

## Consequences {#consequences}

- The same inputs and metadata produce deterministic archive bytes.
  A creation timestamp or provenance change can change those bytes
  without changing the content root.
- A recipient can move content between implementations without exchanging
  a live database. The recipient reconstructs local state and checks the
  applicable revision and authority constraints.
- Choosing the wrong profile loses information the receiver may need.
  A task sent for translation cannot replace a project backup.

## Related {#related}

- [Bilingual format interop](bilingual-interop.md)
- [The project model](../context/project-model.md)
- [The context store and graph](../context/context-store-and-graph.md)
- [Project archive reference](/reference/serialization/project-archive)

## Implementation notes {#implementation-notes}

- [Package encoding and verification](../../implementation/multilingual/content-packages.md)
