---
sidebar_position: 1
title: Introduction
slug: /react/introduction
description: "Translate a React app from the JSX you already write. neokapi-i18n finds the text when you build, so you add no keys and no wrappers."
keywords: [neokapi-i18n, React, i18n, translation, Vite, no keys]
---

import { PipelineDiagram } from "@neokapi/docs-shared";

# neokapi-i18n

neokapi-i18n translates a React app from the JSX you already write. It finds the text when
you build the app, so you add no keys and no wrappers.

## What you write {#what-neokapi-i18n-does-differently}

<span id="the-problem-with-traditional-i18n" />

With most libraries, every text becomes a call, and the words move to another file:

```tsx
<h1>{t("welcome.heading")}</h1>
<button>{t("welcome.getStarted")}</button>
```

With neokapi-i18n, the JSX stays as it is:

```tsx
<h1>Welcome</h1>
<button>Get started</button>
```

## What you do {#whats-included}

<PipelineDiagram
  channelLabel=""
  stages={[
    { label: "Your JSX", role: "io" },
    { label: "Extract", sub: "one command", role: "annotate" },
    { label: "Translate", sub: "kapi, or a person", role: "translate" },
    { label: "Your app", sub: "in each language", role: "io" },
  ]}
/>

1. Add the plugin to Vite, webpack, Rspack, Rollup, esbuild or Metro.
2. Extract the blocks into files in your repository.
3. Translate the files with [kapi](/kapi/overview), or send them to a translator.
4. Load the translations in the app, or build the app once for each language.

The [quick start](./quickstart) goes through these steps in a small app.

## What it means for your team {#what-you-stop-doing}

- **You change a text in the JSX.** The new text is translated, and until then the app shows
  it in English.
- **You move or wrap an element, and its translation stays.** Only a change of the words or of
  the element itself, such as `<p>` to `<h2>`, makes a new block to translate.
- **A text outside JSX needs one call.** Labels in an array or a message from a function go
  through [`t()`](./t-escape-hatch).
- **[Plurals](./plurals-and-select)** are React elements, one for each form.
- **Translators see the text [on the running page](./in-context-review)**, and can edit it
  there.

## When another tool fits better {#when-neokapi-i18n-isnt-the-right-fit}

- **Your app has no React build.** Translate the HTML files with
  [kapi](/kapi/overview) instead.
- **Most of your texts are put together in code**, such as `t("error." + code)`. neokapi-i18n
  can only find a text that is written out.
- **Your translations depend on the keys of another system.** neokapi-i18n has keys of its own,
  so you would have to move them.

[Alternatives](./alternatives) compares neokapi-i18n with other React libraries.

## Related {#related}

- [Quick start](./quickstart): see your app in a second language.
- [What gets translated](./writing-components): which JSX works as it is, and what to change.
- [Extract, translate, compile](./pipeline): the commands of each step.
