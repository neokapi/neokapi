---
sidebar_position: 12
title: neokapi-i18n vs. Alternatives
description: "A comparison of neokapi-i18n with react-i18next, FormatJS (react-intl), LinguiJS, fbtee, and Paraglide, covering source identifiers, JSX wrapping, extraction, format, and runtime tradeoffs."
keywords: [react-i18next, FormatJS, react-intl, LinguiJS, fbtee, Paraglide, alternatives, i18n comparison, neokapi-i18n]
---

# Alternatives

If you use or are evaluating another React i18n library, these tables show where neokapi-i18n differs: how a string is identified, how much you wrap, and what ships at runtime. Each section describes the other library from its own documentation as of December 2026.

## react-i18next {#react-i18next}

react-i18next uses keys you choose and a `t(key)` / `<Trans>` runtime.

|                   | react-i18next                         | neokapi-i18n                                                  |
| ----------------- | ------------------------------------- | ----------------------------------------------------------- |
| Source identifier | A key you choose (source-text keys with `keySeparator: false`) | Source text + own element tag                               |
| JSX wrapping      | `t("key")` or `<Trans i18nKey="...">` | Plain JSX                                                   |
| Extraction        | `i18next-cli`, or by hand | Plugin during normal build                            |
| Format            | JSON (nested or flat); plural forms as `_one` / `_other` key suffixes | KBF with structural context, placeholders, plural forms |
| Runtime cost      | Ships the i18next runtime (interpolation, plural resolution, resource store); dict loaded at runtime | Inline mode: zero runtime (~2 kB if you use ICU/plurals); runtime mode: one dict lookup |

Migrating from react-i18next typically means dropping the `t()` / `<Trans>` wrappers and re-running the extract against the bare JSX. Existing translations can be loaded as-is if you key them by the same source text; otherwise it's a one-time re-translation pass through your content memory.

## FormatJS (react-intl) {#formatjs-react-intl}

FormatJS uses message descriptors you write, with ICU message strings.

|                   | FormatJS                                               | neokapi-i18n                                   |
| ----------------- | ------------------------------------------------------ | -------------------------------------------- |
| Source identifier | An id you choose (or a hash of the descriptor) | Source text + own element tag                |
| JSX wrapping      | `<FormattedMessage>` or `useIntl().formatMessage()`    | Plain JSX                                    |
| Plurals / select  | Raw ICU message strings                                | `<Plural>` / `<Select>` authoring components |
| Extraction        | `@formatjs/cli`                                        | Plugin during normal build                   |
| Runtime cost      | Ships `intl-messageformat`; precompiling to AST skips parsing at runtime, and aliasing the parser to its no-parser build removes it from the bundle | Inline mode: zero runtime (~2 kB if you use ICU/plurals); runtime mode: one dict lookup |

With FormatJS, developers and translators both work in ICU message strings. neokapi-i18n keeps the source in React components and gives translators' CAT tools the ICU template.

## Lingui {#lingui}

Lingui also starts from source text. Its macros (`<Trans>`, `t` tagged templates) rewrite the text into lookups by a generated id at build time.

|                   | Lingui                                   | neokapi-i18n                                                  |
| ----------------- | ---------------------------------------- | ----------------------------------------------------------- |
| Source identifier | An id generated from the source text, unless you give one (Babel macro, or an experimental SWC plugin) | Source text + own element tag (via SWC plugin)              |
| JSX wrapping      | `<Trans>Hello</Trans>`, `t\`...\`` macro | Plain JSX                                                   |
| Extraction        | `lingui extract`                         | Plugin during normal build                                  |
| Format            | PO (default), PO with gettext plurals, JSON, CSV | KBF with structural context, placeholders, plural forms |
| Runtime cost      | `@lingui/core` and catalogs compiled with `lingui compile`; dict lookup | Inline mode: zero runtime (~2 kB if you use ICU/plurals); runtime mode: one dict lookup |

Lingui and neokapi-i18n both derive the key from the source text. They differ on opt-in. With Lingui you put every string into a macro (`<Trans>`, `` t`...` ``). neokapi-i18n extracts JSX text by default and keeps `t()` for strings outside JSX.

## fbtee {#fbtee}

fbtee describes itself as a continuation of Meta's `fbt`, rebuilt for TypeScript, ESM, React 19, Vite, Next.js and Oxc. It keeps fbt's authoring model: each translatable string is wrapped in an explicit `<fbt>` marker, and the source text is the key.

|                   | fbtee                                                  | neokapi-i18n                                               |
| ----------------- | ------------------------------------------------------ | -------------------------------------------------------- |
| Source identifier | Source text + `desc` (none for `<fbt common>`)         | Source text + own element tag                           |
| JSX wrapping      | `<fbt desc="...">`, `fbt()` / `fbs()`                  | Plain JSX                                                |
| Plurals / gender  | `<fbt:plural>`, `<fbt:pronoun>`, `<fbt:enum>`          | `<Plural>` / `<Select>` authoring components             |
| Extraction        | `fbtee collect` → `prepare-translations` → `translate` | Plugin during normal build                               |
| Format            | JSON (`source_strings.json` and a file per locale)     | KBF with structural context, placeholders, plural forms |
| Runtime cost      | Ships the fbt runtime to resolve params/plural/pronoun at render; translations loaded | Inline mode: zero runtime (~2 kB if you use ICU/plurals); runtime mode: one dict lookup |

fbtee also uses the source text as the key, and wraps each translatable string in an `<fbt>` marker with a `desc`. The marker lets the compiler and the ESLint plugin (`@nkzw/eslint-plugin-fbtee`) check and extract each string statically, with plural and gender forms declared inline. neokapi-i18n extracts plain JSX with no wrapper.

## Paraglide (Inlang) {#paraglide-inlang}

Paraglide generates a typed function for each message at build time. A message `welcome` becomes `m.welcome()`.

|                   | Paraglide                                            | neokapi-i18n                       |
| ----------------- | ---------------------------------------------------- | -------------------------------- |
| Source identifier | A message id you choose                              | Source text + own element tag |
| JSX wrapping      | Generated function call (`m.welcome()`)              | Plain JSX                        |
| Tree-shakeability | Every message is a function; bundlers drop unused ones | Dict lookup; the dict is one object |
| Runtime cost      | Per-message functions; unused messages are removed by the bundler | Inline mode: zero runtime (~2 kB if you use ICU/plurals); runtime mode: one dict lookup |

Paraglide's messages are typed functions named by message id. neokapi-i18n keys by source text. The two can coexist in one codebase, though most projects pick one.

## Two properties the tables leave out {#two-properties-the-tables-leave-out}

- **Keys survive refactoring.** The key comes from the source text *and the element's own tag*, and never from its ancestors. You can wrap a section in a new `<div>`, move a paragraph into a `<Card>` or restructure the page around it, and every key and translation stays. The element still keeps a button's "Open" apart from a menu item's. Where it doesn't, you add a note to tell them apart.
- **[Review happens on the running app](./in-context-review).** ALT+click a string to see its source and edit its target. Terminology and check findings appear on the live text, and the edit is written back to the `.kbf.json` as a git diff. Review needs no account and no network, because the strings are files in your repository. Anyone with a checkout can review.

## Which to pick {#which-to-pick}

- **You want zero-wrapper ergonomics and your strings mostly live in JSX** → neokapi-i18n.
- **You want typed message functions that tree-shake to the messages you use** → Paraglide.
- **You write messages as ICU strings in the source** → FormatJS.
- **You want explicit, compile-time-checked inline markers with declarative plural/gender** → fbtee.
- **You have a large existing react-i18next codebase** → stay with react-i18next unless you're doing a rewrite anyway.

## Related {#related}

- [When neokapi-i18n isn't the right fit](./introduction#when-neokapi-i18n-isnt-the-right-fit): the cases where another approach serves you better.
- [Quick start](./quickstart): try neokapi-i18n in a Vite + React project.
