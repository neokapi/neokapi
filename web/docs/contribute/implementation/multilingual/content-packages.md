---
sidebar_position: 7
title: "Package encoding and verification"
description: "How the Go package writes and verifies .kpz members, where each profile gets its records and how a restored skeleton reaches the next snapshot."
architecture: ../../architecture/multilingual/content-packages.md
keywords: [kpz, archive, snapshot, interchange, checkpoint, implementation note]
---

# Package encoding and verification

Implements [Content packages](../../architecture/multilingual/content-packages.md).

## Write a package {#write-a-package}

In `kpz/kpz.go`, `Package.WriteTo` serializes structured members and
reads file-backed members once to compute their SHA-256 digests.
It sorts the member list by path. For each member except `history`, it
feeds the following bytes into the root SHA-256 computation in order.

1. The content type and a zero byte.
2. The member path and a zero byte.
3. The lowercase hexadecimal member digest and a newline.

`Package.RootHash` uses the same calculation. `manifest.json` contains the
root, the member list and profile-specific fields. A `kapi.yaml` is a YAML
document encoded as a JSON string in the manifest. The writer sorts all
ZIP entries, including the manifest, by path and uses stored entries
and a fixed modification time.

Each `Content.Open` call must yield a fresh stream. The writer checks the
digest a second time as it copies the stream to the ZIP. If the input
changes, the writer returns an error. Discard the partial output. The
context exporter in `host/contextexport.go` writes a temporary sibling
before renaming it into place.

## Verify and read {#verify-and-read}

`kpz.OpenFile` and `kpz.Unmarshal` share the reader. It checks ZIP
limits, the manifest kind and version, and the paths before returning
content. One guard enforces cumulative limits during verification.
The reader verifies each declared member and the root. An unknown member
type fails decoding.

`OpenFile` leaves whole files, media, skeletons and raw source available
through file-backed streams. Keep the returned closer open until the
last stream has finished. `Unmarshal` accepts a complete archive in
memory. The host's `LoadWorkspace` uses this path and applies
`kpz.SanitizeRecipe` to the embedded project manifest. `RunPack` also applies
the sanitizer before writing.

## Project snapshots {#project-snapshots}

`host/workspace_project.go` builds a `kapi-project` snapshot from
the local stores and the extraction manifests.

| Archive member | Input |
| --- | --- |
| `blocks/project.kbf.json` | The exported block records |
| `overlays.json` | The stored overlays |
| `memory.json` | Entries encoded by `memory/kmb` |
| `terms.json` | Concepts passed to `terms/ktb.FromConcepts` |
| `skeletons/<source>` | A template from an extraction batch in checkout state |
| `source/<source>` | A source file under the project root when `--with-source` is set |
| `history.jsonl` | The advisory history requested with `--log` |

`collectProjectSources` visits each source path once. Its manifest
identity associates a skeleton member with a source path, format and
content hash. The packer reopens each file relative to its owning root.
A missing template leaves the identity without a skeleton member.

`unpackSkeletons` validates the skeleton names before writing any
template. It records the templates in the `unpacked` batch under
`work/cache/extractions/` in the receiving checkout's state directory.
The batch manifest indexes the templates by source path for a later
pack. It has no bilingual output or input fingerprint to reuse as an
incremental translation job.

## Other producers and consumers {#other-producers-and-consumers}

- **Bilingual task.** `host/extract.go` writes a `kapi-interchange`
  package for one source and target locale. `host/merge.go` reads the
  task revisions and target overlays. See [extraction bookkeeping](bilingual-interop.md).
- **Project context.** `host/contextexport.go` pushes operations to an
  in-memory remote with checkpoint creation disabled. Each object under
  `log/` or `blobs/` becomes a `layout` member. Import checks the project
  identity and pulls from a temporary remote with `projector.JudgePulled`.
- **Browser workspace.** `kapi/cmd/kapi-wasm-cli/workspace.go` assembles
  `files/`, `contexts/` and `termstores/`. The manifest maps each nested
  context package to a project root and each standalone terms bundle to
  its store path. `kpz/workspacepkg.go` validates those mappings.
- **Checkpoint.** `kpz/checkpoint.go` describes `projection/<table>.jsonl`
  and the `CheckpointMark`. The mark contains the project and the last included
  operation. Large tables can use ordered parts stored as blobs.

## Verify a handoff {#verify-a-handoff}

`host/workspaceroundtrip_test.go` checks a lean snapshot by restoring it
in a fresh checkout, packing again and comparing the template bytes.
`kpz/context_test.go` covers streaming and changes to an input between
passes. `kpz/workspace_test.go` checks the history chain and its exclusion
from the content root. `kpz/workspacepkg_test.go` exercises workspace
files, contexts and standalone terms stores.
