---
sidebar_position: 1
title: "Parity suite: hygiene, report rows and new cases"
description: "How the Okapi parity suite passes its build tags and stops Okapi steps from opening windows, the fields of each report row and the per-filter summary, and the steps for adding a format or tool parity case."
architecture: ../../architecture/assurance/parity.md
keywords: [parity, okapi-bridge, parity suite, spec.yaml, report rows, implementation note]
---

# Parity suite: hygiene, report rows and new cases

Implements [Parity with the Okapi Framework](../../architecture/assurance/parity.md).

## Build tags and machine hygiene {#build-tags-and-hygiene}

The suite passes every build tag it needs in one `-tags` flag. Go uses only
the last of repeated `-tags` flags. A second `-tags parity` would therefore
silently drop the SQLite full-text capability. Nothing would fail, because the
dropped tag controls a runtime capability and is not a compile gate.

The suite also leaves the machine it runs on alone. By default, several Okapi
analysis steps open the report they just wrote in the desktop's browser. The
tool specs pass `autoOpen=false` through their step parameters. The steps still
write their reports, and a run never opens a window.

## Report rows {#report-rows}

Each pass reports one row with these fields:

- `Kind`: format, round-trip, reference CLI, fixture, feature, or step
- `ID`: the Okapi short id
- `Name`
- `Status`
- `Mode`: what was verified (head-to-head, bridge-only, byte, or reference CLI)
- a short detail on failure or skip

A second tool combines those rows into a per-filter summary, with one row per
filter or step and its current status, mode, and skip detail. The scheduled workflow
uploads both files as an artifact.

## Adding a parity case {#adding-a-parity-case}

1. Identify the Okapi filter id (`okf_<name>`) or step id from the bridge
   manifest.
2. **For a format:** add or extend the `spec.yaml` under `core/formats/<name>/`
   in this repository. The same `spec.yaml` drives the always-on native test in
   that package. It is the single source for the bridge filter class, the
   reference-CLI corner, and the parity skips. Then, in the bridge repository,
   add a spec test under `parity/formats/` that loads it and runs the spec
   runner. Wire the native reader for a head-to-head comparison, or leave it
   unset for a bridge-only stability snapshot.
   **For a tool:** add a row to the tool spec table in `parity/tools/`. The
   single table-driven test picks it up automatically. There are no per-tool
   test files.
3. The runner derives `Mode` and writes it with the report row. The mode is
   head-to-head when a native reader or tool is wired, and bridge-only
   otherwise. It is never assigned by hand.
4. Run the suite in the bridge repository (`make parity-test`) and iterate until
   green. The spec test reads the `spec.yaml` from the released module that the
   suite pins. The suite picks up a spec change here after a release includes
   it. Locally, you can point the suite at a checkout instead.

A scanner in the suite extracts the harvested fixtures under `parity/formats/`
from the upstream Okapi Java tests. An ordinary test run does not regenerate
them.
