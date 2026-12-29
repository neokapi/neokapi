---
sidebar_position: 11
title: Terminology
description: Decide once what a thing is called in each language, and let kapi use that word and check for it.
keywords: [terminology, terms, TBX, concepts, term enforcement, quality checks]
---

import { StreamDiagram } from "@neokapi/docs-shared";

# Terminology

A customer opens the **dashboard** from the menu, reads about it in the help, and gets
an email that mentions it. In French, all three should say **tableau de bord**. You make
that decision once, in the terms store. kapi then gives the word to the model that
translates, and checks each translation for it.

To try it, follow [Keep terms consistent](/kapi/recipes/terminology-checks).

## Concepts and terms {#concept-oriented-model}

A **concept** is one meaning. It has an ID, a domain and a definition. A **term** is a
name of that concept in one language, with a status of its own.

<StreamDiagram
  title="Concept ui-dashboard"
  ariaLabel="The account dashboard has one definition and approved names in English and French"
  items={[
    { kind: "Domain", detail: "ui", role: "meta" },
    { kind: "Definition", detail: "Page showing account activity", role: "meta" },
    { kind: "Term · en", detail: "dashboard", role: "block", note: "approved" },
    { kind: "Term · fr", detail: "tableau de bord", role: "block", note: "approved" },
  ]}
/>

- **Two meanings, two concepts.** The dashboard of a car gets a concept of its own, with
  another domain.
- **A synonym** is another term of the same concept, so you can review it separately.
- **A plural or another inflection** is a form of the term. Record `tableaux de bord` as a
  form of `tableau de bord`, or a check reports it. [`kapi terms expand`](/reference/commands/terms-expand)
  adds the regular forms of English terms, and gets those of other languages from a model.
- **A product name** that is the same in every language: mark the concept
  `do_not_translate`. You need no term for each language.

Keep the ID when you add a language or change a name.

## Statuses {#term-lifecycle-statuses}

| Status | Meaning |
| --- | --- |
| `proposed` | Nobody has reviewed it yet. |
| `approved` | Writers can use it. |
| `preferred` | Use this one first when several are allowed. |
| `admitted` | An allowed alternative. |
| `deprecated` | No longer in use. |
| `forbidden` | Do not use it. |

<span id="status-transitions" />

A change to a preferred name can affect many pages. Look at
[where the term occurs](/reference/commands/terms-occurrences) before you decide.

## What kapi does with terms {#pipeline-integration}

| Step | What it does |
| --- | --- |
| [`term-extract`](/reference/tools/term-extract) | Suggests terms from your text. You choose which to keep. |
| [`translate`](/reference/tools/translate) | Receives the terms that occur in the text. |
| `kapi check` | Finds words you do not want, also in one language. A rule marked `advisory` only reports. |
| [`term-check`](/reference/tools/term-check) | Compares source and translation. For “Open the dashboard”, it reports “Ouvrez le panneau”, because the approved French name is missing. |

A finding points to a word. Whether the sentence as a whole is right is for a reviewer.

## Regions of a language {#regions}

A term you add for a language also applies in its regions. With *panier* for `fr`, a
translation into `fr-CA` has to use *panier* as well. If people in Québec say *chariot*,
add that word for `fr-CA` to the same concept. From then on, only *chariot* is required
there.

- A word to avoid in `fr` is also one to avoid in `fr-CA`.
- A word you add for `fr-CA` changes nothing in `fr` or in `fr-FR`.
- From `en` into `en-GB`, kapi requires only the words you add for `en-GB`.
- Chinese has two scripts. A word for `zh-Hant` applies in `zh-TW` and `zh-HK`, and a word
  for `zh` in `zh-CN`.

Translations you already have stay as they are. `kapi check` reports the ones without the
word. To replace one, [draft the text again](/kapi/recipes/review-and-approve#draft-one-block-again)
or write it yourself.

## Relations between concepts {#concept-relations}

Concepts can be connected: the dashboard is `PART_OF` the account area. Other relations
include `BROADER`, for a more general concept, and `REPLACED_BY`, for its successor. To
prefer one name of the same concept over another, use the status and not a relation.

<span id="relation-and-term-validity" />

A term or a relation can be limited to a period or to tags, for example a name that
applies in one market until a certain date. The start date is included, and the end date
is not.

## Where terms are kept {#cli-usage}

<span id="resource-location" /><span id="storage-backends" />

In a project, `kapi terms` uses the terms store of the project. Outside one, it uses
`terms.db` in the current directory, or a store you choose with `--name`. See
[The project store](/kapi/project-store).

<span id="import--export" />

```bash
kapi terms import products.csv -s en -t fr --header  # from a spreadsheet
kapi terms lookup "dashboard" -s en -t fr
kapi terms export -o acme.terms.json                 # with the relations
```

A CSV file contains pairs. When its first row has the column names `source` and `target`,
the columns can be in any order. A [terms bundle](/reference/serialization/terms) (`.terms.json`)
also contains the definitions and the relations. The
[import reference](/reference/commands/terms-import) lists every format and every
column name.

## Terms or content memory {#terminology-and-content-memory}

The [content memory](/framework/content-memory) shows how somebody translated “Open the
dashboard” before. The terms store contains the word to use today. If they differ, the term
is right, and kapi does not reuse the old translation.

## Related {#related}

- [Keep terms consistent](/kapi/recipes/terminology-checks): a worked example.
- [Voice profiles](/framework/checks/voice): how a text should sound.
- <span id="go-library" /><span id="interface" /><span id="key-types" /><span id="example" />[Content memory, terms and voice from Go](/framework/stores-from-go#terms): the Go packages.
- [Terms](/contribute/architecture/context/terms): the design.
