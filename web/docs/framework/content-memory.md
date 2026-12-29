---
sidebar_position: 10
title: Content memory
description: Content memory keeps the translations you have approved, and kapi uses them again when the same text comes back.
keywords: [content memory, reuse, recycle, prior version, fuzzy matching, inline markup, TMX]
---

import { ReuseLadderDiagram } from "@neokapi/docs-shared";

# Content memory

Content memory keeps the translations you have approved, each with its source text, its
links and its formatting. When the same text comes back, in another file or after an
edit, kapi uses the approved translation again and calls no model for it.

## When a past translation is used {#content-aware-matching}

<span id="pipeline-integration" />

`kapi up` and the `recycle` step search the memory before anything is translated. For
each block, the first of these that applies is used:

<ReuseLadderDiagram
  rungs={[
    { label: "same text", sub: "names and links may differ", outcome: "translation filled in" },
    { label: "small edit", sub: "same words, other punctuation, case or spacing", outcome: "translation filled in" },
    { label: "changed text", sub: "the text had an approved translation", outcome: "sent to the model as reference", outcomeSub: "earlier text + its translation" },
  ]}
  fallthrough={{ label: "new text", sub: "translated without reference" }}
  caption="kapi fills in a translation only for the first two."
/>

| Approved source | New source | What happens |
| --- | --- | --- |
| Save your changes | Save your changes | Filled in |
| Save your changes | Save your changes! | Filled in |
| Welcome, Bob | Welcome, Alice | Filled in with the new name, if both names are [marked as names](/reference/commands/memory-annotate) |
| Save your changes | Save the changes | Translated again, with the earlier version as reference |

A similar text is never filled in, however high its score. One word can turn a sentence
into its opposite, and the score would still be high.

kapi also leaves a translation out when its placeholders differ from those of the
source, when it breaks a term rule, or when two approved translations fit equally well.

## What a filled translation takes from the text {#what-a-fill-takes}

- **Words** come from the approved translation.
- **Links, images and other codes** come from the text. If you correct a link in the
  source, the translation gets the corrected link.
- **A link that you changed on purpose in the translation**, such as a page in its own
  language, stays if the source still has the link it had when you approved it.

If the links are not the ones you approved, the translation waits for review. A sentence
that you repeat with three different links is therefore reviewed three times.

If a paragraph has been [split into sentences](/framework/segmentation), `recycle`
searches for each sentence. It fills in the paragraph only when every sentence has a
translation. The matches it did find are kept for the reviewer.

## The earlier version of a changed block {#governed-prior-version-reuse}

When you edit a block, kapi sends the model the earlier text and its approved
translation. The model can then keep the wording you accepted and change only what is
new.

kapi does this only if the voice and the terms are still the ones the translation was
approved under. To translate without the earlier version, set `reuse: none` on the
`translate` step.

## Use it in a flow {#use-it-in-a-flow}

```yaml title="kapi.yaml"
steps:
  - tool: recycle
    config:
      fill_if_target_is_empty: true   # keep the translations that are there
  - tool: translate
```

Each filled translation records that it came from the memory, with its score. See the
[`recycle` reference](/reference/tools/recycle) for every setting.

## Search it yourself {#cli-usage}

```bash
kapi memory lookup "Save the changes" -s en -t fr   # similar texts, best first
kapi memory search "welcome" -s en                  # texts that contain a word
kapi memory stats
kapi memory import translations.tmx                 # from another tool
kapi memory export -o backup.memory.json
```

A lookup also returns similar texts, with a score from 70% up. TMX is the exchange format
of other translation tools. A `.memory.json` file contains everything in an entry, and a TMX
file does not.

<span id="resource-location" /><span id="storage-backends" />

In a project, these commands use the project's memory, which is in the
[project store](/kapi/project-store). Add `--name my-memory` to use one of your own, or
`--file memory.db` to use a file.

## Content memory or terms {#content-memory-and-terminology}

The memory contains whole blocks and their translations. The
[terms store](/framework/terminology) contains the words to use today. When a term
changes, a translation in the memory that breaks the new rule is not filled in.

## Related {#related}

- [Reuse what you've translated](/kapi/recipes/pre-translate-from-memory): the steps, with an example.
- [Translate with your AI](/kapi/recipes/translate-content): the whole task, from the first draft to the file.
- <span id="go-library" /><span id="interface" /><span id="key-types" /><span id="example" /><span id="tmx-import--export" />[Content memory, terms and voice from Go](/framework/stores-from-go#content-memory): the Go packages.
- [Content memory](/contribute/architecture/context/content-memory): the design.
