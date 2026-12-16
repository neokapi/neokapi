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

Each `kapi extract` run writes a manifest under
`work/cache/extractions/<batch-id>/` in the checkout's state directory, alongside the per-source skeletons,
for the next extract to reuse:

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
    output: out/northsea-en-to-fr.xliff
    files:
      - source: src/locales/en/app.json
        sourceHash: sha256:...
        blocks: 412
        segments: 640
        leverage: { exact: 108, fuzzy: 67, new: 237 }
        skeleton: skel-<source-hash>.bin
```

`inputsHash` is a fingerprint of every input other than a source file's own
bytes that affects its output: the recipe's format config, redaction and
segmentation settings, the memory used for the pre-fill, and the output
options. An incremental re-extract reuses a prior batch's work for a file only
when both `inputsHash` and the file's `sourceHash` match. A changed recipe or a
changed memory therefore causes a re-extract. `--force` skips the reuse
entirely.
