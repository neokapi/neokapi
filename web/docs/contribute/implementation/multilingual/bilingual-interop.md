---
sidebar_position: 3
title: "Bilingual interop: the extraction manifest"
description: "Where kapi extract records each batch in the checkout's state directory, the fields of the kapi-extraction manifest, and the inputsHash and sourceHash match that lets an incremental re-extract reuse a file's work."
architecture: ../../architecture/multilingual/bilingual-interop.md
keywords: [kapi extract, extraction manifest, inputsHash, incremental extract, skeleton, implementation note]
---

# Bilingual interop: the extraction manifest

Implements [Bilingual format interop](../../architecture/multilingual/bilingual-interop.md).

## Extraction manifest {#extraction-manifest}

Project extraction to XLIFF or PO writes a `project.ExtractionManifest` to
`work/cache/extractions/<batch-id>/manifest.yaml` in checkout state. Each
`ExtractionPair` groups the records for a target locale. An `ExtractionFile`
links one source hash to the skeleton filename in the batch directory.

```yaml
schemaVersion: 1
kind: kapi-extraction
batchId: 6f2e8a1c-...
generator: { id: kapi, version: v1.x }
createdAt: 2026-04-24T10:00:00Z
inputsHash: sha256:...
sourceLocale: en
options: { format: xliff2, xliffVersion: "2.2" }
pairs:
  - targetLocale: fr
    output: out/src-locales-en-app.json.en-to-fr.xliff
    files:
      - source: src/locales/en/app.json
        sourceHash: sha256:...
        blocks: 412
        segments: 640
        leverage: { exact: 108, fuzzy: 67, new: 237 }
        skeleton: skel-<source-hash>.bin
        batch: 6f2e8a1c-...
        redaction: sha256:...
```

`batch` is the batch that wrote the output. The notes in the output contain its
ID too. A later batch that reuses the output records the same one.
`redaction` is a hash of the redaction policy that governed the source and of the
bytes of its rules file, `--redact` and `--redact-rules` included. It is absent
when no policy did.

`leftOut` on a file lists the numbers of the texts that are not in
the output because each still contained a withheld value
([Redaction](../context/redaction.md#extract-and-merge)). A reused file keeps
the list, so the next extract lists the same texts.

Each file is named for its source and its languages. The name is the source's path
with a dash for each slash and with its own extension, then `<source>-to-<target>`.
Two sources that would share a name, `docs/a.md` and `docs-a.md`, are rejected
before anything is written.

## Incremental extraction {#incremental-extraction}

`project.ExtractionInputsHash` in `core/project/extraction.go` hashes
the bytes of `kapi.yaml` and the XLIFF version, memory switch, segmentation
switch and format. The contents of the memory store are outside the
fingerprint. An unchanged file can therefore keep an earlier prefill.
Use `kapi extract --force` to refresh it after a memory change.

`loadReusablePrior` in `host/extract.go` indexes matching batches by
target locale, source path, source hash and `redaction`, so a file whose policy
changed is extracted again and the others are not. Only entries with a skeleton
and a `batch` qualify. The notes in the output must still contain that batch ID
(`priorBatch.reuse`). They do when a translator has worked in the output, and
that work is kept. An older extract at the same path contains another batch ID,
and extraction writes the output again. If copying the prior result fails,
extraction processes the source again.

Under a policy a reused output is searched as a new one is
(`reusedHolds`). When it contains a withheld value, which somebody
put there after kapi wrote it, the pair fails and the file stays as
it is.

## Native packages {#native-packages}

`kapi extract --format kpz` writes a bilingual package for each source
and target locale. `extractOneKpz` records `ifMatch` and `basis` by block
ID in `InterchangeTask.Revisions`. `MergeOneKpz` reads that task from the
returned package. This path uses the archive manifest. It creates no
XLIFF or PO extraction batch.

When a project snapshot restores skeletons, the `unpacked` batch has
no `inputsHash`. A subsequent pack can find those templates without
mistaking them for prior bilingual output. See
[package encoding and verification](content-packages.md).
