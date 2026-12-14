---
sidebar_position: 4
title: YAML Flow Authoring
description: "How to write neokapi flows as YAML: the steps-based human-authored format, sequential and parallel branches, tool configuration, and how the YAML compiles to the internal nodes-and-edges graph."
keywords: [flow authoring, YAML flows, steps format, parallel steps, pipeline YAML, neokapi, flow definition]
---

# YAML Flow Authoring

A flow is a YAML file that lists the tools a run applies, in order. You write it
as a list of steps, and kapi compiles the steps into a graph of tool nodes and
edges for execution.

## Steps format {#steps-format}

A flow is a list of sequential steps. Each step references a tool by name and optionally provides configuration:

```yaml
steps:
  - tool: pseudo-translate
    config:
      expansion_percent: 30
      prefix: "["
      suffix: "]"
```

The run supplies the target locale to every step
(`--target-lang` at the CLI, or the project's declared targets under `kapi
run` / `kapi up`), so one flow serves every locale; a `target_locale` written
into a step's config is outranked by the run's language.

### Source and sink {#source-and-sink}

A flow contains only its steps. Where content enters and leaves is set by
**bindings** that the run resolves: a file, the project store, a `.kpz`
workspace, an interchange import/export, or `none`. A flow
declares a binding only when it is intrinsic to the flow (e.g. a check flow that
produces no document sets `sink: none`), and never a path:

```yaml
sink: none        # only when intrinsic; otherwise omit it and the run sets it
steps:
  - tool: qa
```

At the CLI the binding comes from `-i` / `-o` (a plain path is detected, a
`scheme:` is explicit), the project / `.kpz` you are in, or auto-detection;
`kapi run <flow> --explain` shows the resolved `source → sink`. See
[E-04: Flow I/O Binding](architecture/engine/e-04-flows-and-io-binding).

### Step labels {#step-labels}

Add a `label` for readability in the UI graph view:

```yaml
steps:
  - tool: pseudo-translate
    label: Generate test translations
    config:
      expansion_percent: 30
```

## Sequential steps {#sequential-steps}

Steps execute in order. The output channel of one tool feeds into the input channel of the next:

```yaml
steps:
  - tool: create-target
    config:
      copy_source: true

  - tool: search-replace
    config:
      pairs:
        - search: "TODO"
          replace: ""
      target: true

  - tool: qa
```

This creates a three-step pipeline: create the target, clean up placeholder text, then run quality checks.

## Steps run in order {#steps-run-in-order}

A flow runs its steps as one ordered chain: each tool reads the Parts the step
before it emitted. To run several checks, list them one after another:

```yaml
steps:
  - tool: create-target
    config:
      copy_source: true

  - tool: qa
    label: Quality checks
  - tool: term-check
    label: Terminology checks
  - tool: xml-validation
    label: XML validation
```

Each tool runs in its own goroutine, so the checks work on different Parts at
the same time. Within one tool, `--parallel-blocks` (or a recipe's
`parallel_blocks`) spreads blocks across workers for a tool built as a plain
`tool.BaseTool` with a block handler. The AI and MT tools keep their own
processing, described in
[Parallel block processing](architecture/engine/e-01-processing-engine#parallel-block-processing).
The steps parser also accepts a `parallel:` block, but no runner executes one:
`kapi run` stops with an error before processing a flow that contains it.

## Transformers {#transformers}

Tools that rewrite the source (redaction, whitespace/markup normalization, a
source-mutating `script`) are ordinary steps in the same ordered list as
everything else. A transformer returns an edit plan; the framework applier
performs the rewrite inline and in order, rebasing surviving run-anchored
overlays (segmentation, terms) onto the new runs, so each transformer finishes
its change to the source before later steps read it.

```yaml
steps:
  - tool: redact
    config:
      detectors: [rules]
      rules_path: redaction-rules.yaml

  - tool: translate
```

A **placement pass** (`core/flow/placement.go`) validates transformer
positions beside data-flow validation at every flow build and load:

- **Error**: a transformer follows a step that produces a committed target
  (rewriting source orphans the targets). A transformer that produces targets
  itself, such as `unredact`, is exempt.
- **Error**: a recoverable transformer (`redact`) follows a step with the
  remote-source-egress or process-exec side effect, except a step producing an
  input the transformer's config-resolved contract requires (a cloud NER step feeding
  entity-driven redaction is the documented detection trade-off,
  [C-10](/contribute/architecture/context/c-10-redaction)). AI tools configured with
  a local provider (ollama, demo) carry no egress effect.
- **Warning**: a transformer placed later than its earliest valid slot, since
  every overlay present at apply time must be rebased.

A flow that declares the removed `source_transforms:` field is rejected at
load with a migration error directing you to list the transformers as ordered
steps. See the [tool-system AD](/contribute/architecture/engine/e-03-tool-system) for
the immutability model and the producer/applier split.

## How steps compile to the graph {#how-steps-compile-to-the-graph}

The `StepsToGraph()` function transforms a `StepsSpec` into `FlowNode` and `FlowEdge` slices:

1. Each sequential step becomes a **tool** node, chained by edges
2. A `parallel:` block creates multiple tool nodes, all connected from the previous node, and the step after it connects from every branch; this shape exists in the definition only and cannot run

The graph holds tool nodes only. The run supplies the flow's source and sink as
bindings ([E-04](architecture/engine/e-04-flows-and-io-binding)).

The host builds the ordered tool chain from the steps, and the `Executor` runs it: each tool becomes a goroutine connected to the next by a buffered channel.

## Example flows {#example-flows}

### Translation pipeline {#translation-pipeline}

A typical translation flow with content-memory leverage, AI translation for new blocks, and quality checks:

```yaml
steps:
  - tool: create-target
    config:
      copy_source: false

  - tool: recycle
    label: Apply memory matches
    config:
      fill_if_target_is_empty: true

  - tool: translate
    label: Translate remaining
    config:
      provider: anthropic

  - tool: qa
    label: Quality checks
```

Run it for each locale you ship:

```bash
kapi run my-translate -i input.xliff --target-lang fr
kapi run my-translate -i input.xliff --target-lang de
```

### Checks after pseudo-translation {#checks-after-pseudo-translation}

Run analysis tools over pseudo-translated output:

```yaml
steps:
  - tool: pseudo-translate
    config:
      expansion_percent: 30

  - tool: term-check
  - tool: qa
    config:
      check_absolute_max_char_length: true
      absolute_max_char_length: 200
```

```bash
kapi run pseudo-checks -i input.json --target-lang qps
```

### Script filtering {#script-filtering}

Use the JavaScript script step to filter or transform parts programmatically:

```yaml
steps:
  - tool: script
    label: Skip short blocks
    config:
      code: |
        if (part.type === 'block') {
          var text = part.block.source[0].content.text;
          if (text.length < 3) {
            skip();
          }
        }

  - tool: pseudo-translate
```

## Running flows {#running-flows}

### From the CLI {#from-the-cli}

```bash
# Run a built-in composed flow
kapi run translate-qa -i input.xliff --target-lang fr

# Run a flow defined in a kapi.yaml project file
kapi run my-flow -p kapi.yaml -i input.json --target-lang fr

# List available flows
kapi flows

# Write no file; print the change set a pass of the project would apply
kapi up -p kapi.yaml --print-ops > change.json
kapi apply -p kapi.yaml change.json
```

A run that writes a file commits each document through the file home a
change set commits through: the destination is staged beside the file and
renamed onto it under the file's lock, only while the file still holds what it
held when the run began. A file a person saved while the run was in progress keeps
the person's bytes. In a project each document the run wrote is recorded as the flow's
edit, with the source each translation was made from. `--print-ops` writes no
file and prints the operations the run would apply, addressed to the document
and the edition the run changed; `kapi apply` applies them to the same bytes.
Under `materialize: on-converge` a translation whose file does not exist yet
is stored in the workspace home, so `kapi apply` keeps it there and `kapi merge`
writes its file.
Every file left out of the change set is named on stderr, among them a target
file the run writes whole from its source where `kapi apply` would write other
bytes, and a file the change service does not keep the edition in (an `-o` path
rather than the recipe's target). In a project, `kapi run` without `-o` writes
no file, so it prints nothing. See
[E-09: The change contract](architecture/engine/e-09-the-change-contract#flows).

### Programmatically {#programmatically}

An ad-hoc programmatic run has no `--target-lang` to inherit, so the locale is
passed in each step's config:

```go
spec := &flow.StepsSpec{
    Input: "json",
    Steps: []flow.FlowStep{
        {Tool: "pseudo-translate", Config: map[string]any{
            "target_locale": "fr",
            "expansion_percent": 30,
        }},
        {Tool: "qa", Config: map[string]any{
            "target_locale": "fr",
        }},
    },
}

nodes, edges, err := flow.StepsToGraph(spec)
// Build and execute with Executor...
```

## Related {#related}

- [Tool Authoring with Parameter Schemas](/contribute/tool-authoring): building the tools a flow names.
- [JavaScript Script Step](/contribute/script-step): the JavaScript step used in the filtering example.
- [E-04: Flows and I/O binding](/contribute/architecture/engine/e-04-flows-and-io-binding): how a run resolves a flow's source and sink.
- [E-09: The change contract](/contribute/architecture/engine/e-09-the-change-contract): how a run commits what it writes.
