---
sidebar_position: 7
title: Tools
description: "A tool does one thing with your content, such as translate it, check it or replace a word. Run one on a file, or put several in a flow."
keywords: [tools, translate, check, search and replace, script, kapi exec, flows]
---

import { FlowLab } from "@site/src/components/Lab/FlowBuilderRunner";
import { PipelineDiagram } from "@neokapi/docs-shared";

# Tools

A tool does one thing with your content, such as translate it, check it or replace a
word. A tool works on the blocks of a document, so the same one runs on a JSON file, a web page
and a Word document. The [format](/framework/formats) reads the blocks and puts them back.

<PipelineDiagram
  channelLabel=""
  stages={[
    { label: "your file", role: "io" },
    { label: "segmentation", sub: "split into sentences", role: "annotate" },
    { label: "translate", sub: "each sentence", role: "translate" },
    { label: "your file", sub: "in French", role: "io" },
  ]}
/>

## Which kinds there are {#categories-of-work}

| Kind | What it does | Examples |
| --- | --- | --- |
| Translation | Writes a translation, or fills in an approved one | [`translate`](/reference/tools/translate), [`recycle`](/reference/tools/recycle), [`pseudo-translate`](/reference/tools/pseudo-translate) |
| Quality | Reports a problem and leaves the text as it is | [`qa`](/reference/tools/qa), [`term-check`](/reference/tools/term-check) |
| Analysis | Finds something in the text, such as names or possible terms | [`entity-extract`](/reference/tools/entity-extract), [`term-extract`](/reference/tools/term-extract) |
| Text processing | Changes, splits or hides text | [`search-replace`](/reference/tools/search-replace), [`segmentation`](/reference/tools/segmentation), [`redact`](/reference/tools/redact) |

`kapi tools` lists the tools you have, and the [tool reference](/tools) has the settings of each.

## Run one tool {#how-tools-compose}

<span id="configuration-and-schemas" />

```bash
kapi exec pseudo-translate messages.json --target-lang fr -o test.json
kapi exec pseudo-translate --help       # its settings
```

`pseudo-translate` replaces letters with accented ones, so that you can test a layout before
there is a translation. The settings are flags here. In a [flow](/framework/flows), they go
under `config:`, and several tools run one after another.

Pick a tool, change its settings, and compare each block before and after:

<FlowLab scenarioIds={["build-your-own"]} defaultSampleId="messages-json" />

## Write a small tool in JavaScript {#scripting-write-a-transform-in-javascript}

The `script` tool runs a few lines of your own on each block. Use it for a rule that no other
tool has:

```js title="greeting.js"
function process(part) {
  if (part.type === "block") {
    const text = part.block.source[0].content;
    text.text = text.text.replace("Hello", "Hi");
  }
  return part;
}
```

```bash
kapi exec script messages.json --script-file greeting.js \
  --allow-source-mutation -o out.json
```

Without `--allow-source-mutation`, a script can read the original text and cannot change it.
The [script step](/contribute/script-step) page has everything a script can use. Edit one here
and run it:

<FlowLab scenarioIds={["scripting"]} defaultSampleId="messages-json" />

## Get or write more tools {#where-tools-come-from}

<span id="the-tool-interface" /><span id="part-type-dispatch-with-basetool" /><span id="wrapping-tools" />

- A [plugin](/contribute/plugins) adds tools to the kapi you have installed.
- [Write a tool](/contribute/tool-authoring) shows how to make one in Go.

## Related {#related-reading}

- [Flows](/framework/flows): put tools in order.
- [Pipeline](/framework/pipeline): run them from a Go program.
- [The tool system](/contribute/architecture/engine/tool-system): what a tool may change, and why.
