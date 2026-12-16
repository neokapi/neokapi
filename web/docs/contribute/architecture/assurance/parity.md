---
id: parity
sidebar_position: 2
title: "Parity with the Okapi Framework"
description: "The parity suite is in the okapi-bridge repository and compiles against a released neokapi module. Every week it runs each Go port against the Okapi Framework reference and compares extracted text and code structure on a canonical projection, without byte-level markup. It produces a report and blocks nothing in this repository."
keywords: [parity, Okapi Framework, format fidelity, test harness, canonical projection, tikal, conformance, architecture decision, neokapi]
---

import { PipelineDiagram } from "@neokapi/docs-shared";

# Parity with the Okapi Framework

## Summary {#summary}

Some formats and tools here are meant to match an Okapi filter or step. For each
of them, the **parity suite** runs both implementations on the same input and
checks that the output is equivalent. The suite is in the
[okapi-bridge repository](https://github.com/neokapi/okapi-bridge), under
`parity/`, as its own Go module. It requires a **released**
`github.com/neokapi/neokapi` module. It installs a released `kapi`, builds the
bridge plugin from that repository's checkout, runs every case, and writes a
JSON report. A scheduled workflow in that repository runs the suite weekly and
on demand, and publishes the report as a workflow artifact.

Parity is a **fidelity check on Go ports, for maintainers**. It is outside the
product surface and the plugin contract. This repository never builds or tests
the bridge, and no check here depends on it. No workflow here checks out the
bridge, and no release waits on a parity run. A separate, durable guarantee
applies across repositories: that a plugin implements the plugin protocol at
all. That guarantee is
[protocol conformance](#parity-is-not-conformance). It is in the framework
module and needs no bridge checkout.

## Context {#context}

Two independent stacks must produce the same output:

- **The Go implementation**: native readers, writers, and tools compiled into the
  `kapi` binary.
- **The bridge plugin**: a Java plugin built from the Okapi Framework JARs. It is
  developed in its own repository and started as a daemon on demand over a local
  socket. It is the reference implementation of a third-party plugin in a
  language other than Go. For parity, it gives a second result for what an Okapi
  filter produces. Users never see it as part of the product.

When a Go port and a bridge filter both read the same format, kapi uses the Go
port. kapi registers a daemon-backed reader only where no native reader exists.
That is the right choice for users, because native is faster. But it hides
regressions in the Go port: the bridge would have caught them, and the bridge
never runs. The suite reverses this. It runs both implementations side by side
on the same input and reports where the outputs differ.

## Parity and conformance {#parity-is-not-conformance}

Parity and conformance are easy to confuse, because both involve running the
bridge. They must stay separate so that the bridge and the suite can live in
another repository.

| | Parity | Protocol conformance |
| --- | --- | --- |
| Question | Do two implementations of the same filter produce the same output? | Does this plugin implement the plugin protocol? |
| Subject | This project's Go readers, writers, and tools, at a released version | Any plugin, in any language |
| Needs | a built bridge, an Okapi version pin, a JVM, a released `kapi` | only the plugin directory |
| Location | `okapi-bridge/parity/`, build tag `parity` | `core/plugin/conformance/`, framework module, no build tag |
| Audience | maintainers of the Go ports | plugin authors, in their own repositories |
| Runs where | the bridge repository, weekly and on dispatch, against the latest release | wherever the plugin's repository is, against a released `kapi` |
| Report | a workflow artifact | a text transcript plus a stable JSON artifact |

Conformance is the contract between repositories. With it, a plugin repository
can check on its own whether it still works with kapi. It needs no checkout of
this repository, and this repository does not run its tests.

Parity covers a narrower question in the other direction. It measures the
fidelity of *this* implementation, with the bridge as the reference. It uses
released modules and binaries, so it measures a change here after the change
ships. It is only a report, in both directions. It blocks no pull request in the
bridge repository and nothing here.

## Design {#design}

### Architecture {#architecture}

<PipelineDiagram
  channelLabel="[]Part"
  caption="One input, two implementations, one canonical projection. A third implementation is added when the reference CLI is available."
  stages={[
    { label: "one spec, one input", sub: "spec.yaml + fixtures", role: "io" },
    {
      parallelLabel: "run the implementations side by side",
      lanes: [
        { label: "native", sub: "in-process Go reader" },
        { label: "bridge", sub: "daemon → JVM" },
        { label: "tikal", sub: "reference CLI, when built" },
      ],
    },
    { label: "canonical projection", sub: "reports differences", role: "qa" },
  ]}
/>

### One module version {#one-module-version}

The suite's `go.mod` pins a released `github.com/neokapi/neokapi`. It requires
nothing from the `host` or `cli` modules. The native side of every comparison is
the reader compiled from that module. The suite also reads the format specs
(`core/formats/<id>/spec.yaml`) from the same module's source directory. Each
spec declares the format's bridge filter class, its reference-CLI case and its
parity skips. So the specs and the readers under test always come from the same
version.

The suite implements the daemon launcher with the plugin protocol's Mode C
handshake. It starts the launcher with `daemon`, reads the socket from the first
line of stdout, and dials it over gRPC. See
[Plugin protocol v1](/contribute/implementation/engine/plugin-protocol-v1).

### The sandbox {#the-sandbox}

The suite ignores user plugin directories, data-home overrides, and any
system-installed plugin. Its sandbox contains:

1. the `kapi` binary under test, copied from a release (in CI, installed by
   `setup-kapi`);
2. the bridge plugin, built from the bridge checkout and unpacked;
3. the published `okapi-testdata` corpus, which provides binary fixtures for the
   round-trip pass;
4. a launcher for the reference CLI when a built JAR is present. When no JAR is
   present, the third comparison is skipped.

Tests find the sandbox from the environment, or by walking up from the working
directory to a built one. When there is none, the tests **fail**. A silent skip
would let a run report parity as passing with nothing compared. The suite skips
only when an explicit environment variable allows it.

[The parity suite note](/contribute/implementation/assurance/parity-suite#build-tags-and-hygiene)
describes how the suite keeps its build configuration complete and leaves the
machine it runs on unchanged.

### Comparison {#comparison}

The suite compares two part streams on a **canonical projection**. The
projection includes:

- the sequence of part types: block, layer, group, data, media;
- block IDs and the translatable flag;
- source text, with inline codes shown as **structural placeholders**
  (`{<id}`, `{>id}`, `{ph:id}`) in place of the format-specific code data;
- target locale text in the same shape;
- layer, group, data, and media identity fields.

The projection **excludes** several fields on purpose. These are
**parity-safe carriers**: a native reader may fill them with more information
than the bridge writes, and parity still passes. They are:

- the placeholder `Equiv` and `Disp` fields, which contain portable equation
  renderings ([Math and equations](../multilingual/math-and-equations.md));
- the block's structure and geometry annotations;
- dynamic properties;
- stand-off annotations ([the content model](../foundations/content-model.md)).

A format reader stores anything it adds for downstream consumers (retrieval
ingestion, the editor, cross-format export) in one of these carriers, because
the comparator does not read them.

The default comparison hides inline-code data on purpose. Implementations
represent paired codes differently. The reference serializes them as display
markers. The Go HTML reader writes the raw markup. Both are valid. A byte-for-byte
comparison would report this difference and hide the useful test, which is
"same extracted text plus same code structure". A byte comparator is available
for tests that need byte-level fidelity. It is usually run on a writer's
round-trip output.

### Three passes per format {#three-passes-per-format}

A format spec runs up to three passes. Each pass reports its own row, so the
per-filter summary shows them side by side and one cannot hide another.

- **Read**: the native reader and the bridge reader run on the same input. The
  suite compares them on the canonical projection.
- **Round-trip**: read, then write. This pass runs only when both
  implementations declare a writer. The suite compares bytes.
- **Reference CLI**: the suite compares the native round-trip output with an
  extract-then-merge run of the Okapi CLI. A difference here means the native
  side reads or writes the format differently from the canonical reference. When
  the CLI and the bridge both have output and they match, the bridge plumbing is
  correct even where the native side differs. This pass is skipped when the CLI
  is not available, so the suite still passes on a machine with no Okapi build.
  It is also skipped when the reader has non-default parameters. Running at
  defaults in that case would compare two different configurations without
  reporting it.

### Configuration and defaults {#same-semantic-config-same-results}

Parity means matching the reference **under the same semantic configuration**.
It does not require matching the reference's *defaults*. A native reader may use
a richer default, as long as the matching configuration still reproduces the
reference's output. The contract is "same semantic config → same results".

The most important case is content-fidelity surfacing. By default, native readers
surface non-modifiable content (code, captions, formulas) as
`Block{Translatable: false}` for model and retrieval ingestion. The reference
has no such concept and keeps this content in the skeleton. A comparison with
surfacing on would always differ. So the spec runner sets the matching
configuration. It finds the reader config's surfacing setter by duck typing and
turns it **off** before reading. The native stream is then byte-identical to the
reference. Surfacing is an opt-in convenience for ingestion, added on top of a
core that matches the reference. A new format option that changes *defaults*
without changing *semantics* must provide the same off switch, so parity can pin
it. See [the format system](../engine/format-system.md).

### Known divergences {#known-divergences}

A divergence that is understood and accepted is recorded in one of two places:

- an `expected_fail` with a `divergence_kind` on the example in the format's
  `spec.yaml` in this repository;
- a per-fixture annotation in the suite's `annotations/<format>.yaml`, for the
  round-trip corpus.

Each record contains the severity, the tracking issue and the spec citation.
The suite reports these cases as `expected_fail` or `parity_warn`, never as
regressions. It also reports an expected failure that passes, so the record can
be removed.

### Reporting {#reporting}

Each pass writes one row that states what was verified. A per-filter summary
combines the rows into one line per filter or step. The scheduled workflow
uploads both. The row fields are listed in
[the parity suite note](/contribute/implementation/assurance/parity-suite#report-rows).

The row results are not published. The
[format-maturity dashboard](/format-maturity) uses less from parity: it uses
only whether a format has a parity case, as one signal on its engine axis.
No product claim is based on a parity row.

## Consequences {#consequences}

- **Regressions in Go ports appear after release, on a schedule.** Suppose a
  reader change drops a paragraph break. The first weekly run after the release
  that contains the change reports it. The always-on native spec tests in
  `core/formats/<id>/` catch it before merge.
- **No bridge code in this repository.** No CI job here checks out, builds or
  installs the bridge, and no release depends on a parity run. The bridge's Okapi
  version matrix, its JVM and its build time stay in the bridge repository.
- **Bridge-only filters stay tested.** Where no Go port exists and a text
  fixture is available, the suite checks that the bridge produces stable output
  for a fixed input. If a new Okapi release breaks a filter, the report shows it,
  even if no one uses that filter in production.
- **Binary-container filters show as gaps.** Formats with no committed binary
  corpus have an explicit skip. The skip comes from the format's own spec where
  one exists, and is inline otherwise. These formats show as gap rows in the
  summary and do not pass silently with nothing checked.
- **Schema drift between the repositories shows in the report.** If the bridge
  does not copy a schema change, the next report shows it. The run does not
  fail.

## Adding a parity case {#adding-a-parity-case}

A format's parity case is declared in its `spec.yaml`, the same file used by its
always-on native test. A tool's parity case is declared in the suite's tool
table. The steps are in [the parity suite note](/contribute/implementation/assurance/parity-suite#adding-a-parity-case).

## See also {#see-also}

- [Testing and documentation](testing-and-documentation.md): the test pyramid below this suite
- [The content model](../foundations/content-model.md): the fields the canonical projection excludes
- [The content-model wire schema](../foundations/wire-schema.md): the schema the two repositories share
- [The format system](../engine/format-system.md): readers, defaults, and surfacing
- [The plugin system](../engine/plugin-system.md): the daemon dispatch the bridge uses
- [Plugin protocol v1](/contribute/implementation/engine/plugin-protocol-v1): the conformance contract
- [Format maturity](/format-maturity): the published quality report

## Implementation notes {#implementation-notes}

- [Parity suite: hygiene, report rows and new cases](../../implementation/assurance/parity-suite.md): build tags, report fields and how to add a case
