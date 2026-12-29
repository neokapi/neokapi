# @neokapi/i18n-react

Zero-config i18n for React. Write vanilla JSX. Translations happen at build time or at runtime, with no source code changes.

```jsx
// You write this:
<h1>Welcome back, {user.name}!</h1>
<button>Save changes</button>
<input placeholder="Search..." />

// That's it. No imports. No wrappers. No translation keys.
```

## How it works

The plugin applies [W3C HTML5 translatability rules](https://www.w3.org/TR/its20/) to determine what needs translation: headings, paragraphs, buttons, labels, form placeholders and more. It extracts translatable strings, and at build time either inlines translated text directly into the JSX or emits lightweight runtime calls for dynamic (OTA) loading.

## Install

```bash
npm install @neokapi/i18n-react
```

### Upgrading from 3.0.0

`extract` keeps the translations in a catalog, so `kapi translate i18n/` can add
one language after another to the same files. Before 3.0.1, `extract` removed
them.

### Upgrading from 2.x

3.0.0 writes and compiles catalogs in KBF schema 2, which carries each string's
source and translations as peer editions. Pair it with kapi 1.3.0 or later,
which reads and writes the same schema. An older kapi cannot read the catalogs
3.0.0 extracts, and 2.x compiles none of the translations a current kapi
writes. `kapi inspect <catalog>` exits with an error when the installed kapi
cannot read a catalog.

Run `neokapi-i18n extract` once after upgrading. Catalogs and translations in
schema 1 still read: 3.0.0 and kapi both take them, and write them back in
schema 2 the next time they write them.

### Upgrading from 1.2.x

1.2.3 extracted to `.klf` under a different root marker. 2.0.0 writes
`.kbf.json`, which is what `kapi` and every other reader of the format expect.

Run `neokapi-i18n extract` once after upgrading. It writes the catalogs under
the current suffix and removes the `.klf` ones it had written for the same
sources. Per-locale target trees stay where they are, whichever suffix they
carry: kapi reads both, so translations already produced keep compiling.

## Quick Start

### 1. Add the plugin to your build tool

Each adapter rewrites the JSX of `.jsx` and `.tsx` files, and the `t()` calls
of a `.ts` or `.js` file that imports `t` from `@neokapi/i18n-react/runtime`.
Files in `node_modules` are left as they are. Pass the `.ts` files to `extract`
as well (`--src "src/**/*.{ts,tsx}"`), so the catalog holds their strings.

<details open>
<summary><strong>Vite</strong></summary>

```ts
// vite.config.ts
import { defineConfig } from "vite";
import react from "@vitejs/plugin-react"; // or plugin-react-swc
import neokapi from "@neokapi/i18n-react/vite";

export default defineConfig({
  plugins: [neokapi({ locale: process.env.LOCALE }), react()],
});
```

</details>

<details>
<summary><strong>Webpack</strong></summary>

```js
// webpack.config.js
const neokapi = require("@neokapi/i18n-react/webpack");

module.exports = {
  plugins: [neokapi({ locale: process.env.LOCALE })],
};
```

</details>

<details>
<summary><strong>Next.js</strong></summary>

```js
// next.config.js
const neokapi = require("@neokapi/i18n-react/webpack");

module.exports = {
  webpack: (config) => {
    config.plugins.push(
      neokapi({
        locale: process.env.LOCALE,
        translationsDir: "./translations",
      }),
    );
    return config;
  },
};
```

</details>

<details>
<summary><strong>Rollup</strong></summary>

```js
// rollup.config.js
import neokapi from "@neokapi/i18n-react/rollup";

export default {
  plugins: [neokapi({ locale: process.env.LOCALE })],
};
```

</details>

<details>
<summary><strong>esbuild</strong></summary>

```ts
import { build } from "esbuild";
import neokapi from "@neokapi/i18n-react/esbuild";

await build({
  entryPoints: ["src/index.tsx"],
  plugins: [neokapi({ locale: process.env.LOCALE })],
});
```

</details>

<details>
<summary><strong>React Native (Metro, Expo)</strong></summary>

```js
// metro.config.js
const { getDefaultConfig } = require("expo/metro-config");
const { withNeokapi } = require("@neokapi/i18n-react/metro");

module.exports = withNeokapi(getDefaultConfig(__dirname));
```

Metro runs in runtime mode only: the application carries a dictionary per language and chooses one on the device. `withNeokapi` puts the transform in front of the Babel transformer the config already names, and rewrites the JSX of files below the project root, outside `node_modules`, along with the `t()` calls of any `.ts` or `.js` file there that imports `t` from `@neokapi/i18n-react/runtime`. Pass those files to `extract` too (`--src "src/**/*.{ts,tsx}"`), so the catalog holds their strings. The components imported from `react-native` need no `componentMap`: `Text` is inline text, the views are containers, and `TextInput`'s `placeholder`, `Button`'s `title`, `accessibilityLabel` and `accessibilityHint` are extracted. See [React Native](#react-native) for choosing the locale and validating a dictionary on the device.

</details>

<details>
<summary><strong>Rspack</strong></summary>

```js
// rspack.config.js
const neokapi = require("@neokapi/i18n-react/webpack"); // Rspack uses webpack API

module.exports = {
  plugins: [neokapi({ locale: process.env.LOCALE })],
};
```

</details>

### 2. Extract translatable content

```bash
npx neokapi-i18n extract
```

This scans your `src/` directory and produces one `.kbf.json` file per
source document under `i18n/` (override with `--out <dir>`). Each
translatable JSX element becomes a block that keeps its inline markup,
variable tokens and conditional placeholders:

```
i18n/
  src/
    App.kbf.json      # one .kbf.json per source file, one block per string
    Sidebar.kbf.json
```

Each `.kbf.json` is plain JSON. Run `jq . i18n/src/App.kbf.json` to inspect any
block.

The directory mirrors the files scanned. A catalog left there for a source
that has since been deleted, renamed or excluded from `--src` is removed on
the next extract, so the strings of a component nobody can reach never get
translated and compiled. Per-locale targets kapi writes under a subdirectory
(`i18n/<lang>/`) are left alone.

### 3. Translate (or pseudo-translate for testing)

Kapi reads the KBF directory directly; every command appends or
updates a target locale on each block in place:

```bash
# Pseudo-translate for a visual check.
kapi pseudo-translate i18n/ --target-lang qps

# Real translations. Each call adds a target locale:
kapi translate i18n/ --target-lang fr
kapi translate i18n/ --target-lang de

# Or hand the directory to your translators: each language they add is
# written beside the source of every block in the same .kbf.json files.
# Commit the directory and you're done.
```

The KBF tree in `i18n/` carries source + every target through the
whole round-trip. It's git-diffable, review-friendly, and the shape
translators can open in any editor.

### 4. Compile to the runtime dictionary

```bash
npx neokapi-i18n compile i18n/ --out public/translations
```

Produces one `<locale>.json` file per target locale with the
`{hash: flattened-text}` shape the runtime loader fetches via
`loadTranslations()`:

```json
// translations/de.json
{
  "3kF": "Willkommen, {user.name}!",
  "7xQ": "Anderungen speichern",
  "xY2": "Suchen..."
}
```

### 4. Build with translations

```bash
LOCALE=de npm run build
```

Output: translated JSX, with no runtime:

```jsx
<h1>Willkommen, {user.name}!</h1>
<button>Anderungen speichern</button>
<input placeholder="Suchen..." />
```

## Plurals and Select

When a locale needs different text per count or per category, author
it with the `<Plural>` / `<Select>` components from
`@neokapi/i18n-react/runtime`. Each form is a child component
(`<Zero>`, `<One>`, `<Two>`, `<Few>`, `<Many>`, `<Other>` for plural,
`<Case when="…">` / `<Other>` for select) and each form's body is
fully typed JSX. Inline elements, variables, and conditional
expressions inside a form stay structured, not stringified.

```tsx
import { Plural, Zero, One, Other } from "@neokapi/i18n-react/runtime";

<p>
  <Plural count={items.length}>
    <Zero>Your cart is empty</Zero>
    <One>1 item in your cart</One>
    <Other>
      <strong>{items.length}</strong> items in your cart
    </Other>
  </Plural>
</p>;
```

```tsx
import { Select, Case, Other } from "@neokapi/i18n-react/runtime";

<p>
  <Select value={user.role}>
    <Case when="admin">Welcome, admin</Case>
    <Case when="guest">You're browsing as a guest</Case>
    <Other>Welcome, {user.name}!</Other>
  </Select>
</p>;
```

At build time the plugin rewrites these into an ICU template in the
runtime call:

```js
__tx(
  "3mUQVu",
  "{items.length, plural, zero {Your cart is empty} one {1 item in your cart} other {{=m0} items in your cart}}",
  { "=m0": <strong>{items.length}</strong> },
  { "items.length": items.length },
);
```

The compiled `translations/<locale>.json` keeps the same ICU shape.
Translators get per-form text with inline markup preserved. The
runtime's CLDR plural rules pick the right form at render time, and
`<strong>` etc. splice back in via `{=mN}` tokens so the final HTML
is identical to whatever the untranslated source would render.

Pivot variables (`count`, `value`) are marked in the extracted block
as `kind: 'icu-pivot'`, and a target that drops one is left out of the
compiled dictionary, so the app shows the source text for it.

## Three Modes

### Dev mode (default)

When no `locale` or `mode` is set, the plugin does nothing. Source text renders as-is. No overhead, instant HMR.

### Inline mode (build-time translation)

Set `locale` to inline translations at build time. Output is translated JSX, and no runtime ships to the browser, with one documented exception: blocks carrying ICU (`<Plural>`, `<Select>`, or a translator-added `{n, number}`) keep a runtime call, because the pivot is only known at render. See [Inline mode and ICU](#inline-mode-and-icu).

```ts
neokapi({ locale: "de", translationsDir: "./translations" });
```

Ideal for SSR/SSG (Next.js, Remix, Astro) where the locale is known at build or request time.

### Runtime/OTA mode (dynamic loading)

Set `mode: 'runtime'` for apps that switch languages without rebuilding. The plugin emits lightweight `__t()` and `__tx()` lookups (about 5 kB gzipped).

```ts
neokapi({ mode: "runtime" });
```

```tsx
// The only code change needed: a language switcher.
import { loadTranslations } from "@neokapi/i18n-react/runtime";

function LanguageSwitcher() {
  return (
    <select
      onChange={(e) => loadTranslations(e.target.value, `/translations/${e.target.value}.json`)}
    >
      <option value="en">English</option>
      <option value="de">Deutsch</option>
      <option value="ja">Japanese</option>
    </select>
  );
}
```

All other components remain vanilla JSX, with no i18n imports and no wrappers.

The runtime provides:

```ts
import {
  t,
  useNeokapi,
  NeokapiProvider,
  setTranslations,
  loadTranslations,
  loadTranslationChunk,
  refreshTranslations,
} from "@neokapi/i18n-react/runtime";

t(text, context?, params?)                 // Mark a JS string for translation (see below)
useNeokapi()                               // React hook; re-renders on translation change
<NeokapiProvider>                          // Makes a subtree repaint on locale switches
setTranslations(locale, dict, { merge? })  // Set/merge translations synchronously
loadTranslations(locale, url | urls[], { merge? })
                                           // Fetch and activate; array = fallback chain,
                                           // primary first, most-specific wins
loadTranslationChunk(locale, url)          // Fetch one chunk and merge (deduped per locale+url)
refreshTranslations()                      // Force a repaint after an in-place dict edit
                                           // (same locale, so no remount would otherwise fire)
```

The plugin rewrites JSX text and `t()` calls into internal `__t` /
`__tx` lookups at build time. Those two are implementation detail,
not API.

> **Runtime mode is browser-only.** The dictionary is a module-level
> store with no per-request isolation, so runtime-mode components must
> not render on a server that serves concurrent locales. For SSR/RSC,
> use inline mode (per-locale builds). Its output is plain JSX with
> no runtime at all.

### Code splitting: lazy-load translations per route

For large SPAs, you can split the runtime catalog along the same lines the bundler splits code. The plugin emits a `translations-manifest.json` listing the hashes each output chunk needs, under Vite, Rollup, webpack, Rspack, and esbuild (esbuild needs `metafile: true`); the `neokapi-i18n split` CLI turns a master `{locale}.json` into per-chunk subsets; the runtime's `loadTranslationChunk()` helper fetches them lazily and merges each subset into the active dict.

```tsx
// routes.tsx: React Router v6+ lazy routes
import { loadTranslationChunk } from "@neokapi/i18n-react/runtime";

export const routes = [
  {
    path: "/settings",
    lazy: async () => {
      const [mod] = await Promise.all([
        import("./SettingsPage"),
        loadTranslationChunk(currentLocale, `/translations/${currentLocale}/SettingsPage.json`),
      ]);
      return { Component: mod.default };
    },
  },
];
```

**Build pipeline:**

```bash
# 1. Build app. The plugin emits dist/translations-manifest.json alongside JS chunks.
vite build

# 2. Compile translated .kbf.json files into master {locale}.json dicts.
neokapi-i18n compile i18n/ --out public/translations

# 3. Slice master dicts into per-chunk subsets matching the manifest.
neokapi-i18n split \
  --manifest dist/translations-manifest.json \
  --locales public/translations \
  --out dist/translations
```

The runtime's `loadTranslationChunk()` dedupes concurrent requests for the same `(locale, url)` pair, so three sub-routes requesting the same chunk cause one network round trip. Missing hashes fall back to the source text at each `__t`/`__tx` call site, so a late-arriving chunk is never fatal: users see English for ~100ms while the chunk streams in.

For app-wide loading (no code splitting), keep using `loadTranslations(locale, url)`.

### Inline elements in runtime mode

Text with `<a>`, `<strong>`, or other inline elements uses the rich `__tx()` lookup instead of `__t()`. The plugin chooses it, and the source needs no change.

```jsx
// Developer writes:
<p>Click <a href="/settings">here</a> to manage your account.</p>

// Plugin emits (runtime mode):
<p>{__tx("9qR", "Click {=m0} to continue.", { "=m0": <a href="/settings">here</a> })}</p>

// __tx() resolves translation, preserving the <a> element:
// German: "Klicken Sie {=m0}, um Ihr Konto zu verwalten." → <a> inserted at {=m0}
```

The translator can reorder `{=m0}` tokens freely. The original JSX elements are spliced in at the right positions.

A whitespace-only expression is a space rather than a variable: `<p>Read the
<a>docs</a>{" "}for more.</p>` extracts as `Read the {=m0}docs{/=m0} for
more.`, so a translator reads a sentence instead of a token standing in for a
character. A space at the start or the end of an element is shown and is no part
of the text: `<b>{name}: </b>` extracts as `{name}:`.

When one of those elements answers for the text inside it, the call carries a
fifth argument saying so: `<code>`, `<kbd>`, `<samp>` and `<var>` answer `"no"`,
and a `translate="yes"` answers `"yes"`. A runtime string transform reads those
answers off its context, so runtime pseudo mode accents the prose and hands the
reader a command that still runs.

```jsx
<p>{__tx("iup", "Say {=m0}json{/=m0} now.", { "=m0": <code>json</code> }, undefined, { "=m0": "no" })}</p>
```

## How `locale` Works

The `locale` option in the plugin config is a **build-time target locale**. It tells the plugin which translation file to load from disk. It is **not** automatic browser locale detection.

```ts
locale: "de"; // → reads translations/de.json → inlines German text
locale: "qps"; // → reads translations/qps.json → inlines pseudo-translated text
locale: undefined; // → no-op (dev mode, source text shown)
```

How the end user's locale reaches the plugin depends on your deployment model:

### Static builds (one bundle per locale)

Build once for each locale. A CDN, router, or deploy script serves the right bundle.

```bash
LOCALE=en npm run build    # → dist-en/
LOCALE=de npm run build    # → dist-de/
LOCALE=ja npm run build    # → dist-ja/
```

### SSR / SSG (Next.js, Remix, Astro)

The framework determines the locale from the URL, cookie, or `Accept-Language` header and passes it to the build:

<details>
<summary><strong>Next.js with i18n routing</strong></summary>

```js
// next.config.js
const neokapi = require("@neokapi/i18n-react/webpack");

module.exports = {
  i18n: {
    locales: ["en", "de", "ja"],
    defaultLocale: "en",
  },
  webpack: (config, { nextRuntime }) => {
    // Next.js builds each locale separately.
    // Use LOCALE env var or fall back to default.
    config.plugins.push(
      neokapi({
        locale: process.env.LOCALE || "en",
        translationsDir: "./translations",
      }),
    );
    return config;
  },
};
```

```bash
# Build all locales:
for locale in en de ja; do
  LOCALE=$locale next build
done
```

</details>

<details>
<summary><strong>Remix / Astro</strong></summary>

These frameworks typically resolve locale from the URL path (`/de/about`). Use the `LOCALE` env var per-build, or use runtime mode for dynamic switching.

```bash
LOCALE=de npm run build
```

</details>

### SPA with dynamic locale switching (OTA/runtime mode)

In runtime mode, the plugin doesn't use `locale` at all. Translations load dynamically in the browser. Your app determines the user's locale and fetches the matching translations:

```tsx
import { loadTranslations } from "@neokapi/i18n-react/runtime";

// On app startup: detect locale and load translations
const userLocale = detectLocale();
if (userLocale !== "en") {
  loadTranslations(userLocale, `/translations/${userLocale}.json`);
}

function detectLocale(): string {
  // 1. Check user preference (saved in localStorage or cookie)
  const saved = localStorage.getItem("locale");
  if (saved) return saved;

  // 2. Check URL (e.g., /de/about → "de")
  const fromUrl = window.location.pathname.split("/")[1];
  if (["de", "ja", "fr"].includes(fromUrl)) return fromUrl;

  // 3. Check browser language
  const browserLang = navigator.language.split("-")[0];
  if (["de", "ja", "fr"].includes(browserLang)) return browserLang;

  // 4. Default
  return "en";
}
```

### Summary

| Deployment         | Who detects locale        | How locale reaches the plugin                                          |
| ------------------ | ------------------------- | ---------------------------------------------------------------------- |
| Static build       | Deploy script / CI        | `LOCALE=de npm run build`                                              |
| SSR (Next.js)      | Framework from URL/header | `process.env.LOCALE` in `next.config.js`                               |
| SSG                | Build script              | One `npm run build` per locale                                         |
| SPA (runtime mode) | Your app at runtime       | `loadTranslations(locale, url)`; plugin config uses `mode: 'runtime'` |

The plugin intentionally doesn't detect locale automatically. Locale detection varies by framework, deployment, and business logic. The plugin's job is to translate; your app's job is to decide which language.

### React Native

The runtime reads no `document` or `navigator`. Choose the locale from the device's preferences with `negotiateLocale`, and activate the dictionary with `acceptTranslations`, which validates it first:

```ts
import { acceptTranslations, negotiateLocale } from "@neokapi/i18n-react/runtime";
import { getLocales } from "expo-localization";
import Storage from "expo-sqlite/kv-store";

const dictionaries = { nb: require("./translations/nb.json") };
const locale = negotiateLocale(
  getLocales().map((l) => l.languageTag),
  ["en", ...Object.keys(dictionaries)],
  "en",
);
const result = acceptTranslations(locale, dictionaries[locale], {
  syncDocumentLocale: false,
  store: {
    read: (l) => Storage.getItemSync(`translations.${l}`),
    write: (l, json) => Storage.setItemSync(`translations.${l}`, json),
  },
});
```

`acceptTranslations` activates a dictionary only when it is an object of block hash to text whose braces balance; `validateTranslations` runs the same check on its own. With a `store`, the last dictionary that passed is kept, and a later one that fails is replaced by it. A dictionary that arrives over the air, or one an update carries, then cannot stop the application from rendering. Pass `knownKeys` to also refuse a dictionary that shares no key with the build.

A `<Plural>` with no `locale` prop picks its form by the active locale.

## Fallback Locale Chain

When a translation is missing in the primary locale, fall back through a chain of related locales before showing source text:

```ts
neokapi({
  locale: "de-AT",
  fallbackLocales: ["de", "en"],
  // Merges: en.json < de.json < de-AT.json (most specific wins)
});
```

This is useful for regional variants: Austrian German (`de-AT`) inherits from standard German (`de`), which inherits from English (`en`). Only strings that differ need to be in `de-AT.json`.

```
translations/
  en.json        ← 500 strings (full coverage)
  de.json        ← 500 strings (full German)
  de-AT.json     ← 12 strings  (only Austrian-specific overrides)
```

## Missing Translation Detection

Catch untranslated strings at build time instead of shipping half-translated pages:

```ts
neokapi({
  locale: "de",
  strict: "warn", // Log warning, fall back to source text (default)
  // strict: 'error', // Fail the build on missing translations
  // strict: false,   // Silent fallback
});
```

In `strict: 'warn'` mode (default when locale is set), the build output shows:

```
[neokapi] Missing translation for "Save changes" (hash: 7xQ, locale: de)
[neokapi] Missing translation for "Search..." (hash: xY2, locale: de)
```

In `strict: 'error'` mode, the build fails on the first missing translation, which is useful in CI to enforce complete translations before deploy.

## Plurals and Gender

Plurals and gender are **translator-driven**. The developer writes plain English. The translator adds ICU MessageFormat in the translation file when the target language needs it.

### Developer writes:

```jsx
<p>
  {count} messages from {name}
</p>
```

### German translator writes ICU plural:

```json
{
  "3kF": "{count, plural, one {{count} Nachricht von {name}} other {{count} Nachrichten von {name}}}"
}
```

### Gender via ICU select:

```json
{
  "7xQ": "{gender, select, male {{name} hat sein Profil aktualisiert} female {{name} hat ihr Profil aktualisiert} other {{name} hat das Profil aktualisiert}}"
}
```

The runtime chooses plural forms with the CLDR plural rules of every
language, compiled into the runtime (`src/runtime/plural-rules.data.ts`,
written by `scripts/gen-plural-rules.mjs`). It does not call
`Intl.PluralRules`, so React Native's Hermes engine, which lacks it, chooses
the same form as a browser and needs no polyfill.

### Inline mode and ICU

In inline mode, ICU-bearing blocks keep a tiny runtime call with the
**translated template baked in**. The plural pivot is a runtime value,
so the form choice can't happen at build time, but no dictionary is
fetched and everything else on the page stays pure JSX. Without plurals
or ICU formats, inline mode ships nothing; with one, it ships the 5 kB
resolver.

## Number, Date, and Time Formatting

The runtime resolves ICU formatting arguments through the built-in
`Intl` APIs, so no formatter library ships to the browser:

```json
{
  "aB3x9": "Total: {total, number, currency/EUR}",
  "cD4y1": "{pct, number, percent} complete",
  "eF5z2": "Due {when, date, long} at {when, time, short}"
}
```

Supported: `{x, number}` (locale separators), `number, integer`,
`number, percent`, `number, currency/EUR`; `{d, date, short|medium|
long|full}` and `{t, time, …}` (accepting `Date`, epoch numbers, or
ISO strings). `#` inside plural branches is locale-number-formatted.

## Key Stability

Every string's key is a 64-bit content hash of its **flat template**
(text with `{name}` / `{=mN}` tokens) plus a descriptor that is the
element's **own tag only**, never its ancestors. Wrapping a
`<p>` in a `<div>`, a `<Card>`, or three layout containers does not
change its key, so refactors never orphan translations. Keys change
when the text changes, the element type changes, or you add explicit
context (`data-i18n-note`, `t(text, context)`).

Mapping a component **itself** in `componentMap` (e.g. `Hint → p`)
changes that element's descriptor. The plugin warns when an unmapped
component holds text, so you map it before translating, not
after.

## Translatability Rules

The plugin automatically determines what to translate using W3C HTML5 defaults:

| Translatable                          | Not translatable              | Container (children traversed)  |
| ------------------------------------- | ----------------------------- | ------------------------------- |
| `h1`-`h6`, `p`, `li`, `td`, `th`      | `code`, `pre`, `kbd`, `var`   | `div`, `section`, `form`, `nav` |
| `button`, `label`, `legend`, `option` | `script`, `style`, `textarea` | `header`, `footer`, `article`   |
| `span`, `strong`, `em`, `a`, `b`, `i` |                               | `table`, `ul`, `ol`, `dl`       |

`code`, `kbd`, `samp` and `var` sit in a sentence, so they travel with it: the
element becomes a paired marker in the parent's block and the text between the
tags comes out as a protected run, carried through to the reader verbatim. An
element holding one of them and nothing else stays out of the catalog, since
there is no prose in it to translate. `<code translate="yes">` opts one site
back in.

`button`, `label`, `select`, `input`, `output`, `img`, `audio`, `video`, `meter`
and `progress` sit in a sentence too, and join their parent's block where that
parent has words of its own: `<p><button>Try it live</button> lists the
formats.</p>` is one message with the button as a paired marker and its label
translatable inside it. Where the control is all the parent holds, the parent
stays out and the control keeps its own block, so a row of buttons is a message
each.

**Attributes on an inline child.** A block folds its inline children into one
template, and their attributes travel separately: the call site carries each
element with its own props, so `<p>Use <abbr title="Content memory">CM</abbr>
for that.</p>` is two messages. That holds however deep the nesting goes, and
for a control whose only copy is an attribute, so an icon button in a sentence
gives up neither the `aria-label` nor the prose. The key names the element and
the attribute (`abbr[title]`, `button[aria-label]`, `Badge[label]`), so a
string keeps it whether the element stands alone or sits in a sentence.

**Conditional JSX.** An expression container is spliced back into the sentence
whole, so what it renders is not part of the sentence's words. Elements inside
one are extracted and translated on their own: `<p>Saved {unsaved && <span>with
changes pending</span>} now</p>` is two messages, and the badge is rendered
through its own lookup. This covers `&&`, `||`, `??`, ternaries (a block per
branch), `.map()` and calls taking an element, along with attributes and `t()`
calls found inside. JSX passed in a prop (`actions={<Button>Publish</Button>}`)
extracts the same way.

**Literals in a conditional's branches.** A conditional renders one of its
branches as text, so each string literal in one is a block: `<Button>{saving ?
"Saving..." : "Save"}</Button>` is two messages, keyed `Button::0` and
`Button::1`, and the build rewrites each literal where it stands. The right side
of `&&`, `||` and `??` is a branch on the same terms. A slot keeps its number
whatever fills it, so a branch that is an expression today and a literal
tomorrow leaves its neighbour's key alone, and a nested ternary contributes its
own slots in place of the one it fills. A template-literal branch is one
expression that extraction reads whole, so its words need `t()`.

**A plain expression beside the text.** Every sibling expression becomes a
named placeholder the translator can move: `<div>{icon} Save changes</div>` is
one message reading `{icon} Save changes`. What the name holds is settled at
render time, so `{progress}` (a number) and `{progressSegments}` (a `<div>` of
coloured bars) can be the same shape in the source. React content renders as
itself wherever its token sits, including inside a paired marker, and every
other value substitutes as text with React's rules, where `null`, `undefined`
and a boolean contribute nothing. A message that resolves to a string has
nowhere to put an element, so an `aria-label`, a `title` and a `t()` result
warn in development when handed one.

**Translatable attributes.** HTML/ARIA attributes (`alt`, `title`,
`placeholder`, `aria-label`, `aria-description`, `aria-placeholder`,
`aria-roledescription`, `aria-valuetext`) extract from **any**
element. Convention props (`subtitle`, `description`, `label`,
`heading`, `caption`, `helpText`, `helperText`, `errorMessage`,
`hint`, `tooltip`, `emptyMessage`, `emptyStateText`,
`filterPlaceholder`) extract from **PascalCase components only**
(so `<PageHeader title="Content Memories" />` works without a
componentMap entry, while `<div label="enum-key">` is left alone).

### Auto-promotion for containers

Strict W3C semantics would mean `<div>Hello</div>` is never translated, because divs
are "containers", not text elements. In practice React codebases write a lot
of `<div>Label</div>`, `<section>Intro copy</section>`, and so on, and dropping
that text silently is the wrong default.

neokapi-i18n **auto-promotes** any container-classified element (including
unmapped React components) to translatable when it has:

1. At least one direct non-whitespace JSXText child, AND
2. Only inline children (no nested block-level elements).

Container promotion (e.g. `<div>Appearance</div>`) is silent. It's the
expected default for the dominant React idiom. For **unmapped React
components** the plugin emits a warning that suggests a `componentMap`
entry, because adding one later changes the underlying hash of every
affected block:

```
[neokapi] src/Settings.tsx:19: <TabsTrigger> is an unmapped component with
  translatable text: extracted. Add a componentMap entry to stabilise hashes:
  { TabsTrigger: '<underlying-html-tag>' }.
  ↳ <TabsTrigger value="general">General</TabsTrigger>
```

To opt out of promotion for a specific element, use standard HTML
`translate="no"` or a rule selector. Route warnings somewhere other
than the console with the `onWarning` plugin option.

### `t()`: escape hatch for JS strings outside JSX

Not every string lives in JSX. Buttons rendered from a data array,
error messages in a reducer, a title stored in a ref: these need an
explicit marker. Import `t` from the runtime:

```tsx
import { t } from "@neokapi/i18n-react/runtime";

const UI_LANGUAGES = [
  { value: "en", label: t("English", "UI Language") },
  { value: "qps", label: t("Pseudo English (qps)", "UI Language") },
];

const THEMES = [
  { value: "system", icon: Monitor, label: t("System") },
  { value: "light", icon: Sun, label: t("Light") },
  { value: "dark", icon: Moon, label: t("Dark") },
];

const greeting = t("Hello, {name}!", { name: user.name });

// Same English text, different meanings → different hashes
t("State", "US state");
t("State", "workflow status");
```

Signature: `t(text, context?, params?)`. Context (optional, 2nd arg) disambiguates identically-worded source strings by entering the hash descriptor, like gettext's `msgctxt`. Params (optional, 2nd or 3rd arg depending on whether context is present) carry `{name}` substitutions.

The plugin rewrites every `t("...")` call into a hash-based lookup at
build time; without the plugin (tests, dev-mode builds) `t` just
returns the source text verbatim, with `{name}` substitutions
applied. Only calls bound to `@neokapi/i18n-react/runtime` are
rewritten. A local `t()` helper elsewhere in the file is left
alone.

Prefer inline JSX (`<button>English</button>`) when natural; reach
for `t()` when the string genuinely belongs in data.

### `tx()`: a node inside a sentence outside JSX

`t()` answers with a string, so it has nowhere to put a React element.
When a sentence built outside JSX holds one (a name drawn in bold, a
link, an avatar), use `tx()`. It takes the same arguments, and a
parameter may be a React node:

```ts
import { tx } from "@neokapi/i18n-react/runtime";

export function pushedSentence(actor: ReactNode, count: number): ReactNode {
  return tx(
    "{count, plural, one {{actor} pushed {count, number} block} other {{actor} pushed {count, number} blocks}}",
    { actor, count },
  );
}

pushedSentence(<strong>{name}</strong>, 12); // <strong>Ana</strong> pushed 12 blocks
```

The translator reads the whole sentence with `{actor}` in it and can
move it; the node is drawn where the translation puts the token.
Concatenating a name and a phrase (`name + " " + t("pushed 12
blocks")`) fixes the order for every language, and the translator never
sees the subject.

A call whose parameters are all strings and numbers has the type
`string` and answers with one, so the same message labels a control for
a screen reader: `tx(text, { actor: name, count })`. A call with a node
parameter has the type `ReactNode`.

`tx("x")` and `t("x")` share a hash, so they are one catalog entry. The
plugin rewrites a `tx()` call into the same `__tx` lookup as JSX text
with a node in it, in both modes. Without the plugin `tx` resolves the
source text with the same plural and select rules.

### Opt out with standard HTML

```jsx
<p translate="no">API_KEY_PREFIX_12345</p>
```

Inside a sentence the marked element is an island: its text stays out
of the message and the element travels as one placeholder.

```jsx
<div>Saved to <span translate="no">{path}</span> just now</div>
// message: Saved to {=m0} just now
```

### Add translator context

```jsx
<button data-i18n-note="verb: to close a dialog, not 'nearby'">Close</button>
```

### Override rules

```ts
neokapi({
  rules: [
    { selector: ".code-block", translate: false },
    { selector: ".hero-text", translate: true },
    { selector: "[data-testid]", translate: false },
  ],
});
```

### Custom components

The plugin auto-detects what HTML element a component renders:

```tsx
// Auto-detected: Button renders <button>
function Button({ children }) {
  return <button className="btn">{children}</button>;
}

// Also auto-detected from library .d.ts types:
// ForwardRefExoticComponent<Props & RefAttributes<HTMLButtonElement>> → button
```

For components that can't be auto-detected, use `componentMap`:

```ts
neokapi({
  componentMap: {
    "Card.Title": "h2",
    "Dialog.Description": "p",
  },
});
```

## Plugin Options

```ts
type PluginOptions = {
  mode?: "inline" | "runtime"; // Default: 'inline' when locale set
  locale?: string; // Target locale (e.g., "de", "qps")
  fallbackLocales?: string[]; // Fallback chain (e.g., ['de', 'en'])
  translationsDir?: string; // Default: "./translations"
  strict?: "warn" | "error" | false; // Missing translation handling (default: 'warn')
  componentMap?: Record<string, string>; // Component → HTML element mapping
  rules?: Array<{
    // Override translatability rules
    selector: string;
    translate?: boolean;
    locNote?: string;
  }>;
  communityManifestDir?: string; // Path to library i18n manifests
  warnUnmapped?: boolean; // Warn about unmapped components (default: true in dev)
  review?: boolean; // In-context review mode (or KAPI_REVIEW=1); dev/staging only
  reviewKbfDir?: string; // KBF tree review serves + writes back to (default: "i18n")
};
```

## In-Context Review

Review translations *inside your running app*. With `review: true`
(or `KAPI_REVIEW=1`) the plugin stamps every extracted element with
`data-kapi-id` / `data-kapi-attr` / `data-kapi-loc`, mounts a review
middleware on the Vite dev server, and injects a small overlay:

```ts
// vite.config.ts: dev only; never ship review builds
neokapi({ mode: "runtime", review: true });
```

- **⌥/Alt+hover** outlines any translated element; **⌥/Alt+click**
  opens the review panel: source text, translator note, and an
  editable target for the active locale.
- **Saving writes straight into the local `.kbf.json` file** of that
  language, `i18n/fr/App.kbf.json`, so your review is a git diff, and
  the live UI repaints in place (no reload). Before 3.1.0, an edit went
  to the first file with the block, which could be another language's.
- The page shows no findings of a check. `kapi check` reports them for
  the files. Version 3.1.0 removed the **terms/checks** button, because
  no command wrote the file it read.
- Every open browser window of the dev server repaints together after
  an edit.

The middleware serves the KBF tree at `reviewKbfDir` (default:
`i18n`). Review mode needs `mode: "runtime"` for live repaint;
production builds ignore the review flag unless you set it
explicitly. Do not set it in production.

### Hosted read-only review (on a deployed site)

The overlay above is for local development (it needs the Vite middleware
and writes to your `.kbf.json` files). To let someone review translations
**in context on the deployed site** (click a unit in your TMS or review
tool and land on the live page with that string highlighted), use the
read-only hosted variant. It needs no server: it reads a static
`review.json` and never writes.

Three steps:

```ts
// 1. Stamp elements in the production build (the transform stamps
//    data-kapi-* in prod too; only the dev middleware is dev-gated).
neokapi({ mode: "runtime", review: true });
```

```bash
# 2. Emit review.json next to the runtime dictionaries. Pass the source
#    catalog and every i18n-<locale> tree so it carries source + all locales.
neokapi-i18n compile i18n i18n-* --out public/translations --review
```

```ts
// 3. Boot the read-only overlay in the app entry.
import { initKapiReviewHosted } from "@neokapi/i18n-react/review/hosted";
initKapiReviewHosted(); // fetches <base>translations/review.json
```

- **Whole-page review:** `?kapi-review` (or clicking the toolbar pill)
  highlights every translated element and opens a browsable index of all
  strings on the page, grouped by source file, with a per-locale translated
  count and an untranslated (amber) marker. Each row scrolls to and opens its
  block. This is the "view a whole file/collection in context" entry point;
  no specific block hash required. A filter box narrows the list.
- **Deep link** `?kapi-focus=<hash>` scrolls to the element with that
  block's `data-kapi-id`, outlines it, and opens a read-only panel:
  source, target for the active locale, note and other locales. Point a
  "view in context" link at `https://your-site/?kapi-focus=<hash>`.
- **⌥/Alt+click** opens the same panel for any translated element; its
  "copy context link" button yields the shareable deep link.

Fully static and read-only, so it is safe to ship on GitHub/GitLab Pages.

## Storybook Integration

Preview your components in each locale via a toolbar dropdown. Wire up
`.storybook/preview.ts` with the built-in helpers from
`@neokapi/i18n-react/storybook`:

```ts
// .storybook/preview.ts
import type { Preview } from "@storybook/react-vite";
import {
  neokapiDecorator,
  neokapiGlobalType,
  neokapiInitialGlobals,
  neokapiLoader,
} from "@neokapi/i18n-react/storybook";

const i18n = {
  locales: [
    { value: "en", title: "English" },
    { value: "qps", title: "Pseudo English", url: "/translations/qps.json" },
    { value: "de", title: "Deutsch", url: "/translations/de.json" },
  ],
};

const preview: Preview = {
  globalTypes: {
    locale: neokapiGlobalType(i18n),
  },
  initialGlobals: neokapiInitialGlobals(i18n),
  loaders: [neokapiLoader(i18n)],
  decorators: [neokapiDecorator(i18n)],
};

export default preview;
```

The vite plugin stays in `main.ts` as usual. Nothing Storybook-specific
there. The loader lazy-imports the runtime so Storybooks without i18n
pay nothing for the import.

- `neokapiGlobalType(opts)` returns a `globalTypes` entry registering
  the toolbar dropdown (icon: globe, dynamic title).
- `neokapiInitialGlobals(opts)`: returns the `initialGlobals` entry that
  selects the first locale when the preview opens.
- `neokapiLoader(opts)` fetches the active locale's catalog before the
  story renders. SSR-safe (no-ops when `fetch` is unavailable) and falls
  back to source text if the translation file can't be loaded.
- `neokapiDecorator(opts)` renders the story in the locale that is in
  force, re-keying it on a locale switch and on a host-posted dictionary.
  With `hostTranslations: true`, a host may post a dictionary into the
  story's frame; with `markKeys: true` in that message, every rendered
  message carries invisible key marks (`readKeyMarks` in the runtime), so
  the host finds a message's element by key rather than by text.

Pass the same options object to each. Storybook runs loaders, then
mounts the story, then runs its `play` function, so registering the loader
is what lets a `play` that opens a sheet or selects a row keep what it did:
without it the catalog lands after `play` has run and the story re-keys
underneath it.

## CLI

Run via `npx neokapi-i18n` once `@neokapi/i18n-react` is installed:

```bash
npx neokapi-i18n extract [options]

Options:
  --src <glob>            Source files to scan (default: "src/**/*.{tsx,jsx}")
  --out <dir>             Output directory for .kbf.json files (default: "i18n")
  --stream                Emit NDJSON block records on stdout instead of
                          writing .kbf.json files. File discovery uses --src
                          by default; reads NUL-separated paths on stdin
                          when stdin is piped (kapi's exec format does
                          this automatically).
  --config <path>         Config file with componentMap, rules, …
  --project <id>          Project id stamped into the catalog's project field
  --source-locale <bcp>   Source locale (default: "en")
  --target-locale <bcp>   Declared target locale (repeat for multiple)

npx neokapi-i18n compile <input> [options]

Options:
  --locale <bcp>          Compile only this locale (repeat for multiple).
                          Defaults to every language a block holds an
                          edition in, and manifest.project.targetLocales.
  --out <dir>             Output directory (default: "public/translations")

npx neokapi-i18n explain <file-or-glob>... [--extracted]

  Prints every element's W3C ITS classification, why it was or wasn't
  extracted (promotion, translate="no", block-level children, …), and
  the hash it received.
```

The boundary is: `neokapi-i18n` emits extracted blocks (as KBF files
or an NDJSON stream) and compiles translated KBFs back to the
runtime dictionary. Everything in between (pseudo-translate, AI
translate, content memory matching, checks, review) goes through the `kapi` CLI.

### Two output modes for extract

- **Default: per-file KBF under `--out`.**
  `npx neokapi-i18n extract` writes one `.kbf.json` per source file into
  `./i18n/` (override with `--out <dir>`). Human-readable,
  git-diffable, inspectable with `cat` or `jq`. Every kapi CLI
  command reads this layout directly.

- **`--stream`: NDJSON block records on stdout.**
  `npx neokapi-i18n extract --stream` reads NUL-separated paths from
  stdin and writes one JSON block record per line to stdout, for a
  consumer you write yourself.

Both modes produce the same hashes and the same block content.

### Compile accepts three inputs

- `npx neokapi-i18n compile i18n/`: a directory of `.kbf.json` files.
- `npx neokapi-i18n compile i18n/src/App.kbf.json`: a single `.kbf.json` file.
- `npx neokapi-i18n compile -`: NDJSON block records on stdin.

Pick whichever is convenient at the hand-off point.

## Pseudo-Translation Workflow

Test your UI with pseudo-translated text to catch truncation, layout
issues, and hardcoded strings:

```bash
# 1. Extract to i18n/ as per-file .kbf.json
npx neokapi-i18n extract --target-locale qps

# 2. Pseudo-translate in place. Every .kbf.json gains a qps target
kapi pseudo-translate i18n/ --target-lang qps

# 3. Compile to public/translations/qps.json
npx neokapi-i18n compile i18n/

# 4. Build or dev with the pseudo-locale
LOCALE=qps npm run dev   # (or set the locale via your UI language picker)
```

All text becomes `[àccéntéd ànd pàddéd]`, which is
visible in the UI. Placeholders like `{user.name}` and inline elements
like `<a>here</a>` are preserved through every step.

## How It Compares

The table describes each library from its own documentation as of December
2026. [Alternatives](https://neokapi.github.io/react/alternatives)
compares them in more detail, with FormatJS and Paraglide.

|                    | @neokapi/i18n-react                                          | react-i18next                                       | Lingui                                                          | fbtee                                         |
| ------------------ | ------------------------------------------------------------ | --------------------------------------------------- | --------------------------------------------------------------- | --------------------------------------------- |
| Marking a string   | Plain JSX; `t()` outside JSX                                 | `t("key")` or `<Trans>`                             | `<Trans>` or `` t`…` `` macro                                   | `<fbt desc="…">`, `fbt()`                     |
| Message identifier | Source text and the element's own tag                        | A key you choose (source text with `keySeparator: false`) | Generated from the source text, unless you give an `id` | Source text and its description               |
| Build step         | unplugin with an SWC transform                               | None                                                | Babel macro, or an experimental SWC plugin; `lingui compile`    | Oxc-based compiler with Vite and Next.js plugins |
| Runtime            | None in inline mode (about 5 kB gzipped with ICU); one lookup in runtime mode | The i18next runtime                          | `@lingui/core` with compiled catalogs                           | The fbtee runtime                             |
| Plurals and select | `<Plural>` / `<Select>` in JSX; translators edit ICU forms   | Plural suffixes on keys                             | ICU MessageFormat                                               | `<fbt:plural>`, `<fbt:pronoun>`, `<fbt:enum>` |
| React version      | 18 or 19                                                     | 18 or later                                         | 16.14 or later                                                  | 19                                            |

## License

Apache-2.0
