---
id: check-functions
sidebar_position: 10
title: Check functions
description: How an application runs a WebAssembly check on content blocks and receives findings without giving the function direct access to its files or services.
keywords: [neokapi, architecture decision, checks, WebAssembly, WASI, function, findings]
---

import { PipelineDiagram } from "@neokapi/docs-shared";

# Check functions

## Summary {#summary}

A **check function** is a WebAssembly module that examines blocks and
reports findings. An application selects the module, the content and the
limits. The framework hosts the module and validates its messages. The
function supplies the rule.

<PipelineDiagram
  channelLabel=""
  stages={[
    { label: "Application", sub: "blocks and settings", role: "io" },
    { label: "Host", sub: "batches" },
    { label: "Function", sub: "check the runs" },
    { label: "Host", sub: "validate findings" },
    { label: "Application", sub: "handle results", role: "io" },
  ]}
/>

## Context {#context}

A product name may appear in a sentence, inside a plural form or in a
placeholder. A spelling check needs to distinguish those cases and point
to the exact run that needs attention. The check can do that on the
[content model](../foundations/content-model.md) alone. It has no use for
the project's files, credentials or provider connections.

## Decision {#decision}

Use the versioned `function/v1` contract for this extension. A function
runs inside a fresh instance for each invocation. An application can reuse
the compiled module across checks. The [plugin system](plugin-system.md)
handles extensions that run as separate programs.

- **Application.** Choose which code to run and which data to share.
  Supply a `CheckCall` with the function name, settings, locales and a
  `BlockSource`. The application owns access control, storage and any
  transport to a remote worker.
- **Host.** Expose the blocks in batches. Pass large inputs by opaque
  handles scoped to this invocation. Keep storage credentials inside the
  host. Bound the guest's memory, execution time, calls and output.
  Measure the time limit on the wall clock, and report beside it the CPU
  time the invocation got, so that a run that waited for a CPU reads
  differently from a slow function.
- **Function.** Read the source or the requested target. Emit findings
  for blocks already supplied. An empty locale points to the source.
  A nonempty locale must match the requested target. Finish with a response that
  shows whether the check completed.

A finding can fail a content rule even when the function completes
successfully. The host supplies the check name on each finding. The rules of the
calling application determine which findings affect acceptance of the content.

## Consequences {#consequences}

The host can stream findings as they arrive. A finding for an unknown
block or an unrelated locale ends the invocation, as does a failing
result callback. Findings already delivered remain visible. If the
invocation fails, treat them as partial results. A caller that needs an
all-or-nothing report must wait for successful completion before
publishing it.

The host and module can evolve independently while retaining the wire
contract. Keep existing field names and numbers and give new fields fresh
numbers, as in the [wire schema](../foundations/wire-schema.md).

## Implementation notes {#implementation-notes}

- [Running a check function](../../implementation/engine/check-functions.md)
