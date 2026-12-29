---
sidebar_position: 9
title: Get translations
description: "Translate the blocks of a React app with AI, with a translator, or into a test language, and keep the translations when a block changes."
keywords: [kapi up, translate, translator, XLIFF, pseudo-translation, terms, React, neokapi-i18n]
---

# Get translations

`npm run extract` writes your blocks to `i18n/src/`. This page has three ways to fill
`i18n/fr/`: with AI, with a translator, and with a test language.

All three start from the `kapi.yaml` that `kapi init --framework neokapi-i18n` writes. It has
your languages and your folders:

```yaml title="kapi.yaml"
defaults:
  source_language: en
  target_languages:
    - fr
collections:
  - path: "i18n/src/**/*.kbf.json"
    format: kbf
    target: "i18n/{lang}/{path}.kbf.json"
```

To add a language, add its code to `target_languages`. If `kapi init` also added a collection for
`index.html`, remove it: the page of a React app is empty until the app starts.

## With AI {#ai-translation}

<span id="drive-it-from-a-project" /><span id="translate-a-subset" />

```bash
npm run extract
kapi up
npm run compile
```

`kapi up` translates each language that is behind, and writes one folder for each. It needs an
[AI provider](/kapi/recipes/choose-a-translation-provider), such as Anthropic, OpenAI or a
model on your own computer.

Run the same three commands after a change. Only the blocks that are new or changed go to the
provider. The other translations stay as they are, also the ones a person has edited.

| To see | Run |
| --- | --- |
| what the next run would translate | `kapi up --plan` |
| how far each language is | `kapi status` |

### One file for all languages {#one-file-for-all-languages}

Without a `kapi.yaml`, `kapi translate` adds each language to the `.kbf.json` files that
`extract` wrote. There is no `i18n/fr/` folder then:

```bash
npm run extract
kapi translate i18n/ --target-lang fr
kapi translate i18n/ --target-lang de
npm run compile
```

The next `extract` keeps the translation of every block that has not changed. This needs
`@neokapi/i18n-react` 3.0.1 or later.

## With a translator {#with-a-translator}

A translator can work in the app or in a file:

- **On the page.** They hold ALT, click a block and edit its translation. See
  [Review in the app](./in-context-review).
- **In a translation tool.** Send an XLIFF file, and read it back:

```bash
kapi extract --target-lang fr       # writes out/i18n-src-App.en-to-fr.xliff
kapi merge -i out/                  # after the translator returns the files
npm run compile
```

### Explain a block to the translator {#context-is-passed-through}

A short text such as “Open” can be a verb or a state. Add a note:

```tsx
<button data-i18n-note="Verb: opens the selected file">Open</button>
```

The AI provider gets the note with the block. A translator reads it when they click the text on
the page, and in the XLIFF file. A new or changed note does not translate the block again.

## Into a test language {#pseudo-translation-for-ui-checks}

```bash
kapi pseudo-translate i18n/src --target-lang qps -o i18n/qps/
npm run compile
```

`Welcome to Acme` becomes `▒ Ŵéĺćöḿé ťö Àćḿé ▒`. No provider is used. On the page you see:

- a text without accents: it was not extracted, so see
  [What gets translated](./writing-components);
- a block without its last `▒`: it does not fit, and a longer language will not fit either.

<span id="pseudo-translation-in-ci" />

You can run your browser tests in this language too. While you write code,
[`setPseudoMode`](./modes#runtime-pseudo-translation) shows the same accents without these
commands.

## Use your terms and earlier translations {#reuse-past-translations-from-content-memory}

<span id="terminology-consistency" />

```bash
kapi terms import terms.csv -s en -t fr
kapi memory import earlier-translations.tmx -s en -t fr
```

`kapi up` then uses your word for each term in `terms.csv`. A block that is already in the TMX
file gets that translation, and is not sent to the provider. See
[Terms](/framework/terminology) and [Content memory](/framework/content-memory).

## Check the result {#checks}

```bash
kapi check --ship
```

It checks the translations in every language, and fails on a lost link or `{name}`, on an empty
translation, and on a word your terms do not allow. Run it in CI before a release.
[Ship gates and CI](/kapi/recipes/ship-gates-and-ci) shows how to require more, such as
a review of every French text.

## Let an assistant do it {#drive-it-from-claude}

`kapi init` also sets up Claude Code and other coding agents. Ask for the result: “Translate the
new blocks into French, run the checks and fix what fails.”

## Related {#related}

- [Offer only the languages that are ready](./ship-aware-picker): a language picker that
  follows `kapi status`.
- [Translate content with kapi](/kapi/recipes/translate-content): providers, cost and review.
- [Project manifest](/reference/project-manifest): every key of `kapi.yaml`.
