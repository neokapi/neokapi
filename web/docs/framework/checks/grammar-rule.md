---
sidebar_position: 4
title: The grammar rule
description: Find sentences that describe a thing as a person, and other forms of the words you avoid, with a parser that runs on your computer. An optional rule of kapi check for English content.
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

The parser also gives the base form of each word, so kapi finds
[other forms of the words you avoid](#unlisted-forms), and it can report
[a word only where it is a verb](#part-of-speech), for example.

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

## Forms of a word to avoid {#unlisted-forms}

A [word rule](/framework/terminology) finds the word and the forms that it lists. When
the rule on *client* has no plural, a check does not find *clients*. With the grammar
rule on, the check reports such a form as `grammar.unlisted-form`:

```text
FAILS    terms.vocabulary       Forbidden term "client" found
                                ↳ Use "customer" instead
REPORTS  grammar.unlisted-form  "clients" is an unlisted form of "client"
                                ↳ Use "customers" instead, and add "clients" to the
                                  forms of the rule so that every check finds it
```

Only a listed word can fail a check. The result is then the same on every computer, with
or without the plugin. To add the regular forms of all English words in your terms, run
[`kapi terms expand --locale en`](/kapi/recipes/terminology-checks#other-forms).

kapi leaves these out:

- a word with `exact: true`, the name of a product or a competitor, and a rule that
  depends on capital letters, such as *ripgrep* for *Ripgrep*;
- a word that the parser marks as a name;
- a form that begins another way than the word, such as *bought* for *buy*. Add it to the
  forms of the word.

## A word to avoid as one part of speech {#part-of-speech}

Some words are fine in one use and not in another one. You may want to avoid the verb in
`We leverage the cache`, and keep the noun in `This gives us leverage`. Add
`part_of_speech` to the word rule:

```yaml
terms:
  - term: leverage
    replacement: use
    part_of_speech: verb
```

A concept in the terms store has the same field on its term. The values that kapi
compares are `noun`, `verb`, `adjective` and `adverb`. A name counts as a noun. Any other
value, such as `properNoun` from a TBX file, stays information about the term.

A check compares the field only in English content with the grammar rule on:

| | Grammar rule off | Grammar rule on | On, and the parser cannot run |
| --- | --- | --- | --- |
| `We leverage the cache.` | fails | reports | reports, "if it is a verb here" |
| `This gives us leverage.` | fails | | reports, "if it is a verb here" |

A rule with a part of speech never fails a check when the grammar rule is on, because the
result would depend on whether the parser is on the computer. The report has a line for
it:

```text
  1 word rule has a part of speech, so it reports and never fails.
```

With `--json`, the numbers are in `execution.part_of_speech`: `report_only` is the number of
these rules, and `checked` is `false` when the parser did not run.

A word in inline code has no part of speech, so kapi reports it with "if it is a verb
here". `kapi fix` writes the replacement for a finding that fails, so it leaves these
uses for you.

`kapi context` and the rules files for your agents add the part of speech to the line:

```text
- use, not "leverage" as a verb
```

They do so only when no other use of the word can fail a check: for a rule with
`advisory: true`, as in the starter packs, and in a project with the grammar rule on. In
all other cases the line is `use, not "leverage"`, because the noun can fail too. That
includes two kinds of projects with the grammar rule on: one that translates to English,
because kapi checks a translation without the rule, and one that is connected to a server,
because the server checks the text without it.

## When the rule cannot run {#when-the-rule-cannot-run}

- With `--grammar`, the check stops and shows the command to run, such as
  `kapi models pull check/kniv-v8-small-en`.
- With the key in `kapi.yaml`, the check goes on without the rule, and the report has a
  line that starts with `requested and not run`. The exit code is the one you get
  without the rule.
- The rule reads English. In a project with another source language, the report states
  once that the rule does not apply.

## Time {#time}

The first run over a project parses each block that has one of the verbs, or a word that
begins as a word to avoid does. kapi keeps the parses, so the next run parses only new and
changed blocks.

## Limits {#limits}

- The rule reports a finding when the parser marks a thing as the subject. A parser makes
  mistakes, more often in long sentences and in dialogue, so read a finding before you
  change the text.
- It leaves out sentences of more than 100 words or 1,000 bytes, blocks of more than
  128 KB, translations, and the comments in source code. The other sentences of the text
  are checked.
- When Plain Wording and the grammar rule find the same words, the report has one
  finding. The same is true for a listed form and an unlisted one.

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
