---
sidebar_position: 2
title: Quick start
description: "Add neokapi-i18n to a Vite and React app, and switch the page to a test language, in about ten minutes."
keywords: [neokapi-i18n, quick start, Vite, React, install, test language, language picker]
---

# Quick start

In about ten minutes, your Vite and React app switches between English and a test language
from a picker. The test language is English with accents. A text that has none is one that a
translator would never see.

## 1. Install {#1-install}

```bash
npm install @neokapi/i18n-react
brew install neokapi/tap/kapi-cli      # macOS and Linux
winget install Neokapi.KapiCli         # Windows
```

[`kapi`](/kapi/overview) translates the [blocks](/framework/content-model). Use version 1.3.0 or later with version 3 of
the package.

## 2. Add the plugin {#2-add-the-plugin-to-viteconfigts}

```ts title="vite.config.ts"
import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";
import neokapi from "@neokapi/i18n-react/vite";

export default defineConfig({
  plugins: [neokapi({ mode: "runtime" }), react()],
});
```

With `runtime`, the app loads a language when a person selects it. You can also
[build the app once for each language](./modes).

## 3. Write JSX {#3-write-jsx-as-you-normally-would}

```tsx title="src/App.tsx"
import { LocaleSwitcher } from "./LocaleSwitcher";

export default function App() {
  return (
    <main>
      <h1>Welcome to Acme</h1>
      <p>Ship your product in every language your users speak.</p>
      <button>Get started</button>
      <LocaleSwitcher />
    </main>
  );
}
```

## 4. Add a language picker {#8-add-a-language-switcher-optional}

```tsx title="src/LocaleSwitcher.tsx"
import { loadTranslations, setTranslations } from "@neokapi/i18n-react/runtime";

async function change(locale: string) {
  if (locale === "en") setTranslations("en", {});
  else await loadTranslations(locale, `/translations/${locale}.json`);
}

export function LocaleSwitcher() {
  return (
    <select translate="no" onChange={(e) => change(e.target.value)}>
      <option value="en">English</option>
      <option value="qps">Test language</option>
    </select>
  );
}
```

`translate="no"` keeps the names of the languages as they are.

## 5. Start in English {#7-load-the-translation-at-runtime}

```tsx title="src/main.tsx"
import { createRoot } from "react-dom/client";
import { NeokapiProvider, setTranslations } from "@neokapi/i18n-react/runtime";
import App from "./App";

setTranslations("en", {});

createRoot(document.getElementById("root")!).render(
  <NeokapiProvider>
    <App />
  </NeokapiProvider>,
);
```

`NeokapiProvider` shows the page again when the language changes. Without it, the page keeps
the old texts.

## 6. Set up kapi {#6-set-up-kapi}

```bash
kapi init --framework neokapi-i18n --target-locale fr
```

This writes `kapi.yaml`, which has the folders of your translations and the languages you
translate into. It also writes a few files that a coding agent reads.

## 7. Extract, translate, compile {#4-extract-to-a-kbf-directory}

<span id="5-pseudo-translate-with-kapi" /><span id="6-compile-to-a-runtime-dict" />

```json title="package.json"
{
  "scripts": {
    "extract": "neokapi-i18n extract",
    "compile": "neokapi-i18n compile i18n/ --out public/translations"
  }
}
```

```bash
npm run extract        # writes the blocks to i18n/src/
kapi pseudo-translate i18n/src --target-lang qps -o i18n/qps/
npm run compile        # writes public/translations/qps.json
npm run dev
```

Open the app and select **Test language**. The heading is now `▒ Ŵéĺćöḿé ťö Àćḿé ▒`.

## 8. Translate into French {#what-each-step-did}

```bash
kapi up                # writes i18n/fr/
npm run compile        # writes public/translations/fr.json
```

`kapi up` sends the blocks to your
[AI provider](/kapi/recipes/choose-a-translation-provider). When you run it again, it sends
only the blocks that are new or changed. Then add `fr` to the picker, and commit `kapi.yaml`
and `i18n/`.

[Get translations](./translating-with-kapi) has the other ways, with a translator too. If a
text stays in English, see [What gets translated](./writing-components).

## Related {#related}

- [What gets translated](./writing-components): which JSX works as it is, and what to change.
- [Plurals and select](./plurals-and-select): “1 message”, “2 messages”.
- [Extract, translate, compile](./pipeline): the same steps in CI.
