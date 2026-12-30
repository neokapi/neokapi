---
sidebar_position: 8
title: Flows
description: A flow is a list of steps that kapi runs on your content, in order. Use a built-in one, or write your own in kapi.yaml.
keywords: [flows, steps, kapi.yaml, kapi run, order of steps, content preparation, translation]
---

import { FlowBuilderRunner } from "@site/src/components/Lab/FlowBuilderRunner";
import { PipelineDiagram } from "@neokapi/docs-shared";

# Flows

A flow is a list of steps that kapi runs on your content, in order. Each step is a
[tool](/framework/tools) that does one thing, for example translate or check. With a flow
you do them all with one command, and in the same way each time.

## Run a built-in flow {#built-in-flows}

<span id="running-a-flow" />

```bash
kapi flows                                                # lists them
kapi run translate-qa -i messages.json --target-lang fr
```

`translate-qa` translates the file into `messages_fr.json`, and a model then reviews the
result. To try it without
an account, add `--provider demo`. The output is then only an illustration.

## Write your own {#steps-the-human-authored-form}

<span id="a-flow-is-a-sequence-of-tools" /><span id="the-two-authored-representations" />

In a project, a flow has a name under `flows:` in `kapi.yaml`:

```yaml title="kapi.yaml"
defaults:
  flow: release            # what `kapi up` runs
flows:
  release:
    steps:
      - tool: recycle
        config:
          fill_if_target_is_empty: true
      - tool: translate
        label: Translate the rest
      - tool: qa
```

<PipelineDiagram
  channelLabel=""
  stages={[
    { label: "your files", role: "io" },
    { label: "recycle", sub: "approved translations", role: "translate" },
    { label: "translate", sub: "the rest", role: "translate" },
    { label: "qa", sub: "findings", role: "qa" },
    { label: "the project", role: "io" },
  ]}
/>

`kapi run release` runs it once, for all files and languages of the project. `kapi up` runs
the flow in `defaults.flow` until every language is finished or waits for a person. The
[tool reference](/tools) has the settings that go under `config:`. A project with many flows
can keep [each one in a file](/reference/project-manifest#flow-files).

<span id="graph-the-canonical-form" />

In Kapi Desktop, you build the same flow as a picture, under **Settings → Flows**. Try it
here: add a step, then press **Run flow**.

<FlowBuilderRunner defaultSampleId="support-reply" />

## Put the steps in order {#transformers}

<span id="putting-it-in-a-flow" /><span id="what-later-stages-read" />

Each step works with what the steps before it left. This order suits most projects. Take
the steps you need:

| | Step | Why it is here |
| --- | --- | --- |
| 1 | <span id="1-settle-the-source" />`redact` | Your [rules](/framework/redaction) replace names and prices before a provider receives the text. Put `unredact` right after `translate`, to bring the originals back. |
| 2 | <span id="2-segment" />`segmentation` | [Splits paragraphs into sentences](/framework/segmentation), if you want to reuse and check each sentence. |
| 3 | <span id="3-recognize-the-named-things" />`entity-extract` | Finds names with a model, so that an approved “Welcome, Bob” also fits “Welcome, Alice”. |
| 4 | `recycle` | Fills in the translations you have [already approved](/framework/content-memory). |
| 5 | `translate` | Translates what is left, with your terms and your voice. |
| 6 | <span id="4-check" />`qa`, `term-check` | [Checks](/framework/checks/rule-checks) the result: numbers, placeholders, terms. |

In a project, `translate` leaves every translation that you approved, corrected or had
before kapi, also in a flow without `recycle`. A step after it that changes translations
changes these too.

A step that changes the original text, such as `redact`, belongs before the first step that
writes a translation. A translation made earlier would no longer fit the text. kapi checks
the order first. If it is wrong, kapi stops before it reads a file, and the message shows
which step to move.

## Where the result goes {#source-and-sink-the-flows-ends}

| You run | kapi writes |
| --- | --- |
| `kapi run <flow>` in a project | The translations in the project. `kapi merge` writes the files. |
| `kapi run <flow> -i a.json --target-lang fr` outside a project | A file beside it, `a_fr.json` |
| The same with `-o out.json` | `out.json` |
| The same with `-o 'out/{name}_{lang}.{ext}'`, for several files | One file each, such as `out/a_fr.json` |
| The same with `-o a.xliff` | An XLIFF file for a translator. The extension sets the format |
| The same with `-o none` | Nothing. The steps still run, so a model is called as usual |
| `kapi run <flow> -i work.kpz --target-lang fr --pack` | The [package](/reference/serialization/project-archive), which contains documents and their translations |

Add `--explain` to see where a run reads and writes before it starts:

```bash
$ kapi run translate-qa -i messages.json --target-lang fr --explain
flow translate-qa: file(messages.json) → file
```

## Related {#related-reading}

- [Translate with your AI](/kapi/recipes/translate-content): the whole task, from the first draft to the file.
- [Pipeline](/framework/pipeline): run steps from a Go program.
- [Flow authoring](/contribute/flow-authoring): every key of a flow, and the rules for the order.
- [Flows and I/O binding](/contribute/architecture/engine/flows-and-io-binding): the design.
