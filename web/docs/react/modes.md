---
sidebar_position: 8
title: Runtime or inline
description: "Load each language in the browser with runtime mode, or build the app once for each language with inline mode."
keywords: [runtime mode, inline mode, loadTranslations, language picker, build, pseudo-translation, neokapi-i18n]
---

import BrowserOnly from "@docusaurus/BrowserOnly";
import { PseudoModeExplorer } from "@site/src/components/react/PseudoModeExplorer";

# Runtime or inline

You choose how the translations get to the browser. Your components are the same in both modes.

| | Runtime | Inline |
| --- | --- | --- |
| Builds | one | one for each language |
| Change the language | on the page | opens another address, such as `/fr/` |
| Translations | the app loads a file for the language | are in the build already |
| A missing translation | is shown in English | can fail the build |
| Fits | apps that people sign in to | websites with an address for each language |

<span id="mode-comparison" />

## Runtime mode {#runtime-mode}

```ts title="vite.config.ts"
neokapi({ mode: "runtime" });
```

### Start in the reader's language {#load-once-subscribe-to-changes}

Load the translations before the first render, so that the page does not start in English:

```tsx title="src/main.tsx"
import { createRoot } from "react-dom/client";
import { loadTranslations, negotiateLocale, setTranslations } from "@neokapi/i18n-react/runtime";
import App from "./App";

const locale = negotiateLocale(navigator.languages, ["en", "fr"], "en");

if (locale === "en") setTranslations("en", {});
else await loadTranslations(locale, `/translations/${locale}.json`);

createRoot(document.getElementById("root")!).render(<App />);
```

`negotiateLocale` picks the first language of the reader that you have, and `en` when you have none
of them. Both functions also set `lang` and `dir` on the `<html>` element.

### Change the language on the page {#change-the-language-on-the-page}

Call the same functions from your picker, as in the [quick start](./quickstart#8-add-a-language-switcher-optional). Then the page has to
render again. There are two ways:

- **`useNeokapi()`** in the component at the top of your app. The texts change, and a half-filled
  form keeps its content. A component in `React.memo` needs a call of its own.
- **`<NeokapiProvider>`** around the app. Every component starts again, so the content of a form is
  lost.

```tsx
import { useNeokapi } from "@neokapi/i18n-react/runtime";

export default function App() {
  useNeokapi();
  return <Pages />;
}
```

### Fill gaps from another language {#fallback-chain}

Pass a list, with the most specific file first. Here a block without a Brazilian translation is shown
in the general Portuguese one:

```ts
await loadTranslations("pt-BR", ["/translations/pt-BR.json", "/translations/pt.json"]);
```

### Load only the blocks of a page {#lazy-loading-per-route-code-splitting}

An app that loads its routes on demand can load their translations with them. See
[Load only the blocks of a page](./pipeline#phase-4-split-optional).

### Accents while you write code {#runtime-pseudo-translation}

`setPseudoMode` shows every block of the running app with accents, without a translation file. A block
without accents is one that a translator would never see:

<BrowserOnly>{() => <PseudoModeExplorer />}</BrowserOnly>

```tsx title="src/main.tsx"
import { setPseudoMode } from "@neokapi/i18n-react/runtime/pseudo";

if (import.meta.env.DEV) setPseudoMode({ expansion: 30 });
```

`expansion: 30` makes each block 30% longer, as a translation often is. `setPseudoMode(null)` turns it
off.

## Inline mode {#inline-mode}

<span id="typical-inline-setup" />

```ts title="vite.config.ts"
import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";
import neokapi from "@neokapi/i18n-react/vite";

const locale = process.env.VITE_LOCALE ?? "en";

export default defineConfig({
  plugins: [
    neokapi({
      mode: "inline",
      locale,
      translationsDir: "./public/translations",
      strict: locale === "en" ? false : "error",
    }),
    react(),
  ],
});
```

Tell the app its language too. Plurals, dates and the `lang` attribute need it:

```tsx title="src/main.tsx"
import { setTranslations } from "@neokapi/i18n-react/runtime";

setTranslations(import.meta.env.VITE_LOCALE, {});
```

Then build once for each language:

```bash
for locale in en fr; do
  VITE_LOCALE=$locale npx vite build --outDir dist/$locale --base /$locale/
done
```

With `strict: "error"`, the build stops at a block without a translation:

```text
Error: [neokapi] Missing translation for "Welcome, Acme" (hash: EoWLX8Uvte, locale: fr)
```

With `"warn"`, which is the default, the build prints this line and uses the English text.

### Fill gaps from another language {#build-time-fallback-chain}

```ts
neokapi({ mode: "inline", locale: "de-AT", fallbackLocales: ["de"] });
```

A block without an Austrian translation gets the German one, and then the English text.

## Related {#related}

- [Extract, translate, compile](./pipeline): make the files that both modes read.
- [Offer only the languages that are ready](./ship-aware-picker): what your picker lists.
- [Configuration](./configuration): every option of the plugin.
