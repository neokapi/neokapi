---
sidebar_position: 7
title: Extract, translate, compile
description: "The three commands between your JSX and an app in another language, what each one writes, and how to run them in CI."
keywords: [extract, compile, translations, KBF, CI, code splitting, neokapi-i18n]
---

import { PipelineDiagram } from "@neokapi/docs-shared";

# Extract, translate, compile

Three commands go from your JSX to an app in another language. The
[quick start](./quickstart) sets them up.

<PipelineDiagram
  channelLabel=""
  stages={[
    { label: "src/App.tsx", role: "io" },
    { label: "i18n/src/", sub: "npm run extract", role: "annotate" },
    { label: "i18n/fr/", sub: "kapi up", role: "translate" },
    { label: "translations/fr.json", sub: "npm run compile", role: "io" },
  ]}
/>

Commit `i18n/`. The JSON files are built from it.

## Extract {#phase-1-extract}

```bash
npx neokapi-i18n extract
```

```text
Scanning 3 files...
Extracted 3 blocks from 1 file → i18n/
```

There is one `.kbf.json` file for each source file: `src/App.tsx` becomes
`i18n/src/App.kbf.json`. Extract again after each change in the JSX. A file of a component you
deleted is removed, and the translations in `i18n/fr/` stay.

| Option | What it does | Default |
| --- | --- | --- |
| `--src <glob>` | The files to read. Repeat it for more folders. | `src/**/*.{tsx,jsx}` |
| `--ignore <glob>` | Files to leave out, such as stories and tests. | |
| `--strict` | Fails on a warning. Use it in CI. | off |
| `--config <file>` | A JSON file with your [`componentMap` and `rules`](./configuration). | |
| `--source-locale <code>` | The language of your JSX. | `en` |

A `.ts` file with `t()` calls is read only when `--src` includes it:
`--src "src/**/*.{ts,tsx,jsx}"`. `npx neokapi-i18n extract --help` has every option.

### Find out why a text is missing {#phase-0-explain-optional}

```bash
npx neokapi-i18n explain src/App.tsx
```

```text
src/App.tsx
  L5    <main>                       [container] skipped: has block-level children (they extract separately)
  L6    <h1>                         [translatable] extracted  hash=J5j68omdX5
  L9    <LocaleSwitcher>             [container] skipped: no translator-editable text
```

Each element has a line with the reason. [What gets translated](./writing-components) shows
what to change.

## Translate {#phase-2-translate}

```bash
kapi up
```

It writes `i18n/fr/App.kbf.json`, and a folder for each other language.
[Get translations](./translating-with-kapi) has the other ways: a translator, the running page,
or a test language.

## Compile {#phase-3-compile}

```bash
npx neokapi-i18n compile i18n/ --out public/translations
```

```text
Compiled 3 entries → public/translations/fr.json
```

There is one JSON file for each language, and the app loads it with
[`loadTranslations`](./modes). A translation that has lost a placeholder, such as `{name}`, is
left out, and the app shows that block in English.

## Load only the blocks of a page {#phase-4-split-optional}

If your app loads its routes on demand, it can load their translations the same way. Build the
app first, then split the files:

```bash
vite build
npx neokapi-i18n split --manifest dist/translations-manifest.json \
  --locales public/translations --out dist/translations
```

```text
dist/translations/fr/
├── index.json             the blocks of the first page
└── SettingsPage.json      the blocks of the settings route
```

Then load the file together with its route:

```tsx
import { loadTranslationChunk } from "@neokapi/i18n-react/runtime";

const settings = {
  path: "/settings",
  lazy: async () => {
    const [page] = await Promise.all([
      import("./SettingsPage"),
      loadTranslationChunk(locale, `/translations/${locale}/SettingsPage.json`),
    ]);
    return { Component: page.default };
  },
};
```

A block whose file has not arrived yet is in English. With esbuild, set `metafile: true`.

## Run it in CI {#ci-re-extract-on-every-build-fail-on-drift}

This step fails when a developer changed a block and did not extract it:

```yaml title=".github/workflows/ci.yml"
- run: npm run extract
- run: git diff --exit-code i18n/
```

A translation that is still missing does not fail a build. To delay a release until a language
is ready, see [Ship gates and CI](/kapi/recipes/ship-gates-and-ci).

## Related {#related}

- [Runtime or inline](./modes): load a language in the browser, or build the app once for each.
- [Configuration](./configuration): your own components, other bundlers and Storybook.
- [Content bundle](/reference/serialization/content-bundle): the format of a `.kbf.json` file.
