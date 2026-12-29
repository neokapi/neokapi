---
sidebar_position: 4
title: The grammar rule
description: Find sentences that describe a thing as a person with a parser that runs on your computer. An optional rule of kapi check for English content.
keywords: [grammar, plain wording, checks, parser, English, kapi-check, model]
---

# The grammar rule

The [Plain Wording](/reference/checks/plain-wording) check finds sentences such as `the
file says` with a list of words for things. The grammar rule finds the same mistake with
a parser: a small model that marks the subject of each verb. It finds a thing that is
not on the list, and a subject that is far from its verb.

| Text | Plain Wording | Grammar rule |
| --- | --- | --- |
| `The file says which language it is in.` | reports | reports |
| `The rule reads the text and decides.` | | reports |
| `The change was decided by the schedule.` | | reports |
| `The reviewer decides.` | | |

The rule is off until you turn it on. It only reports, so it never fails a check, also
when your project sets `fails: true` for Plain Wording.

## Turn it on {#turn-it-on}

The rule needs the `kapi-check` [plugin](/kapi/plugins) and one model, which you download once. Your
texts stay on your computer.

```bash
kapi plugin install check
kapi models pull check/kniv-v8-small-en
kapi check --grammar docs/guide.md
```

To use it in every check of a project, set the key in `kapi.yaml`:

```yaml title="kapi.yaml"
defaults:
  wording:
    grammar: true
```

The rule uses the other settings of [`wording`](/reference/project-manifest#wording) too:
your own verbs, things and people.

## When the rule cannot run {#when-the-rule-cannot-run}

- With `--grammar`, the check stops and shows the command to run, such as
  `kapi models pull check/kniv-v8-small-en`.
- With the key in `kapi.yaml`, the check goes on without the rule, and the report has a
  line that starts with `requested and not run`. The exit code is the one you get
  without the rule.
- The rule reads English. In a project with another source language, the report states
  once that the rule does not apply.

## Time {#time}

The first run over a project parses each block that has one of the verbs. kapi keeps the
parses, so the next run parses only new and changed blocks.

## Limits {#limits}

- The rule reports a finding when the parser marks a thing as the subject. A parser makes
  mistakes, more often in long sentences and in dialogue, so read a finding before you
  change the text.
- It leaves out sentences of more than 100 words or 1,000 bytes, blocks of more than
  128 KB, translations, and the comments in source code. The other sentences of the text
  are checked.
- When Plain Wording and the grammar rule find the same words, the report has one
  finding.

## The model {#the-model}

kapi downloads the model from its publisher. `kapi models pull` shows the license and
the credits before the download, and `kapi models list` shows them at any time. You are
responsible for whether these licenses fit your use.

| Part | Work | License, as its publisher states it |
| --- | --- | --- |
| Model | [kniv v8 small](https://huggingface.co/dragonscale-ai/kniv-v8-small-en), Dragonscale | Apache-2.0 |
| Base model | [ettin-encoder-32m](https://huggingface.co/jhu-clsp/ettin-encoder-32m), Johns Hopkins University CLSP | MIT |
| Training data | [Universal Dependencies English EWT](https://github.com/UniversalDependencies/UD_English-EWT) | CC BY-SA 4.0 |
| Training data | [PropBank EWT](https://github.com/propbank/propbank-release) | CC BY-SA 4.0 |
| Training data | [GUM](https://github.com/amir-zeldes/gum) (academic, bio, court, interview, news, voyage), Georgetown University | CC BY or CC BY-SA |
| Training data | [kniv-corpus-en](https://huggingface.co/datasets/dragonscale-ai/kniv-corpus-en), with labels made by spaCy and language models, Dragonscale | CC BY-SA 4.0 |

## Related {#related}

- [Grammar rule reference](/reference/checks/grammar-check): the rule id and what fixes
  a finding.
- [Checks](/framework/checks): what else kapi checks.
- [The grammar rule](/contribute/architecture/engine/grammar-rule): the design.
