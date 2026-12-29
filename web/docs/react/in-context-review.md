---
sidebar_position: 10
title: Review in the app
description: "Hold ALT and click a block in your running React app to see its source and edit its translation. The edit goes into your translation files."
keywords: [in-context review, translator, edit translations, page title, staging, neokapi-i18n]
---

# Review in the app

In a file, “Save” is one word. On the page, it is a button that is 40 pixels wide. Review mode
lets a translator read and change each translation in its place on the page.

## Turn it on {#turn-it-on}

```ts title="vite.config.ts"
neokapi({
  mode: "runtime",
  review: true,
});
```

Compile the translations, start the dev server and select a language in the app:

```bash
npm run compile
npm run dev
```

:::warning Not in production
Review mode adds the source of each block to the page. On the dev server, anyone who opens the
page can change your translation files.
:::

## Change a translation {#review-a-string}

1. Hold **ALT**. An outline shows each block you can review.
2. Click a block. The panel shows the English text, its translation, and the
   [note of the developer](./translating-with-kapi#context-is-passed-through).
3. Edit the translation and select **Save to .kbf.json**.

The page shows the new text at once. The edit of a French translation is in `i18n/fr/`, so it is
part of the next commit and the next `npm run compile`. `kapi up` keeps it.

A language that has no files yet cannot be edited here. Run `kapi up` for it first.

This needs `@neokapi/i18n-react` 3.1.0 or later. In an earlier version, set
`reviewKbfDir: "i18n/fr"` in `vite.config.ts` to review French.

The page does not show the findings of a check. Run [`kapi check`](./translating-with-kapi#checks)
after an edit, or open the translations in [Review](/kapi/recipes/review-and-approve).

## Page titles and descriptions {#head-and-seo-strings}

A search result shows the title and the description of a page. Set them with these hooks, and
they are translated too:

```tsx
import {
  useTranslatedDescription,
  useTranslatedMeta,
  useTranslatedTitle,
} from "@neokapi/i18n-react/head";

export function Head() {
  useTranslatedTitle("Acme: your product in every language");
  useTranslatedDescription("Plan, translate and ship.");
  useTranslatedMeta("Acme: your product in every language", { property: "og:title" });
  return null;
}
```

They are not on the page itself. In review mode, select **head/SEO** to see and edit them. The
hooks need [runtime mode](./modes).

## Review on a staging site {#review-on-statically-rendered-pages}

<span id="reviewers-without-a-checkout" />

A reviewer without your repository can read the translations on a staging site. Build it with
`review: true`, and start the review view in the app:

```ts
import { initKapiReviewHosted } from "@neokapi/i18n-react/review/hosted";

initKapiReviewHosted();
```

The build also writes `translations/review.json`, with every block of the site. The reviewer can
open:

- `?kapi-review` for a list of all blocks on the page;
- `?kapi-focus=<id>` for one block. **Copy context link** in the panel makes this link.

This view is for reading. Your build can add the translations of every language to it:

```bash
npx neokapi-i18n compile i18n --out public/translations --review
```

To let reviewers save their edits, pass the address of a server that has the
[review endpoints](/contribute/implementation/surfaces/i18n-runtime#review-middleware):
`initKapiReviewHosted({ edit: true, endpoint: "https://staging.example.com/review" })`.

## Related {#related}

- [Get translations](./translating-with-kapi): the ways to fill a language.
- [Configuration](./configuration#review--reviewkbfdir): the review options.
- [Review and approve](/kapi/recipes/review-and-approve): approve translations in Kapi.
