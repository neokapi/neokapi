---
sidebar_position: 12
title: Alternatives
description: "How neokapi-i18n compares with react-i18next, FormatJS (react-intl), Lingui, fbtee and Paraglide: keys, wrappers, extraction, file format and what the browser loads."
keywords: [react-i18next, FormatJS, react-intl, LinguiJS, fbtee, Paraglide, alternatives, i18n comparison, neokapi-i18n]
---

# Alternatives

These tables compare neokapi-i18n with five other React libraries: how a text gets its key, what you
write in JSX, and what the browser loads. The facts about each library are from its own
documentation, as of December 2026.

## react-i18next {#react-i18next}

You choose a key for each text. `t("key")` or `<Trans>` looks the text up when the page is shown.

|                   | react-i18next                         | neokapi-i18n                                                  |
| ----------------- | ------------------------------------- | ----------------------------------------------------------- |
| Source identifier | A key you choose (source-text keys with `keySeparator: false`) | Source text + own element tag                               |
| JSX wrapping      | `t("key")` or `<Trans i18nKey="...">` | Plain JSX                                                   |
| Extraction        | `i18next-cli`, or by hand | `neokapi-i18n extract` |
| Format            | JSON (nested or flat); plural forms as `_one` / `_other` key suffixes | KBF with structural context, placeholders, plural forms |
| Runtime cost      | Ships the i18next runtime (interpolation, plural resolution, resource store); dict loaded at runtime | Inline mode: nothing, or about 5 kB (gzip) with plurals or a value in `t()`. Runtime mode: about 5 kB and one dict lookup |

To move an app, write each text in the JSX in place of its key. You can keep your translations:
export them as a TMX file, and import the file into the kapi project of the app. `kapi up` then uses
each translation whose English text is the same, and translates the rest.

```bash
kapi memory import translations.tmx -s en -t fr
kapi up
```

## FormatJS (react-intl) {#formatjs-react-intl}

You write each text as a message descriptor, in ICU syntax.

|                   | FormatJS                                               | neokapi-i18n                                   |
| ----------------- | ------------------------------------------------------ | -------------------------------------------- |
| Source identifier | An id you choose (or a hash of the descriptor) | Source text + own element tag                |
| JSX wrapping      | `<FormattedMessage>` or `useIntl().formatMessage()`    | Plain JSX                                    |
| Plurals / select  | Raw ICU message strings                                | `<Plural>` / `<Select>` authoring components |
| Extraction        | `@formatjs/cli`                                        | `neokapi-i18n extract` |
| Runtime cost      | Ships `intl-messageformat`; precompiling to AST skips parsing at runtime, and aliasing the parser to its no-parser build removes it from the bundle | Inline mode: nothing, or about 5 kB (gzip) with plurals or a value in `t()`. Runtime mode: about 5 kB and one dict lookup |

With FormatJS, developers and translators both work with ICU messages. With neokapi-i18n, a developer
writes [React elements](./plurals-and-select), and a translator sees the ICU message.

## Lingui {#lingui}

You write the text in a macro, such as `<Trans>` or `` t`...` ``. The build makes an id from the text.

|                   | Lingui                                   | neokapi-i18n                                                  |
| ----------------- | ---------------------------------------- | ----------------------------------------------------------- |
| Source identifier | An id generated from the source text, unless you give one (Babel macro, or an experimental SWC plugin) | Source text + own element tag              |
| JSX wrapping      | `<Trans>Hello</Trans>`, `` t`...` `` macro | Plain JSX                                                   |
| Extraction        | `lingui extract`                         | `neokapi-i18n extract` |
| Format            | PO (default), PO with gettext plurals, JSON, CSV | KBF with structural context, placeholders, plural forms |
| Runtime cost      | `@lingui/core` and catalogs compiled with `lingui compile`; dict lookup | Inline mode: nothing, or about 5 kB (gzip) with plurals or a value in `t()`. Runtime mode: about 5 kB and one dict lookup |

Both make the key from the text. With Lingui, you choose the texts to translate by putting each one in
a macro. neokapi-i18n takes all the text in the JSX, and you use `t()` for text outside it.

## fbtee {#fbtee}

fbtee continues Meta's `fbt`, for TypeScript, ESM, React 19, Vite, Next.js and Oxc. You put each text
in an `<fbt>` element with a description, and the two together are the key.

|                   | fbtee                                                  | neokapi-i18n                                               |
| ----------------- | ------------------------------------------------------ | -------------------------------------------------------- |
| Source identifier | Source text + `desc` (none for `<fbt common>`)         | Source text + own element tag                           |
| JSX wrapping      | `<fbt desc="...">`, `fbt()` / `fbs()`                  | Plain JSX                                                |
| Plurals / gender  | `<fbt:plural>`, `<fbt:pronoun>`, `<fbt:enum>`          | `<Plural>` / `<Select>` authoring components             |
| Extraction        | `fbtee collect` → `prepare-translations` → `translate` | `neokapi-i18n extract` |
| Format            | JSON (`source_strings.json` and a file per locale)     | KBF with structural context, placeholders, plural forms |
| Runtime cost      | Ships the fbt runtime to resolve params/plural/pronoun at render; translations loaded | Inline mode: nothing, or about 5 kB (gzip) with plurals or a value in `t()`. Runtime mode: about 5 kB and one dict lookup |

With fbtee, the compiler and an ESLint plugin (`@nkzw/eslint-plugin-fbtee`) check each `<fbt>` element,
and plural and gender forms are written inside it. With neokapi-i18n, you write plain JSX, and a
description only where a translator needs one.

## Paraglide (Inlang) {#paraglide-inlang}

You choose an id for each message, and the build makes a typed function from it. The message `welcome`
becomes `m.welcome()`.

|                   | Paraglide                                            | neokapi-i18n                       |
| ----------------- | ---------------------------------------------------- | -------------------------------- |
| Source identifier | A message id you choose                              | Source text + own element tag |
| JSX wrapping      | Generated function call (`m.welcome()`)              | Plain JSX                        |
| Tree-shakeability | Every message is a function; bundlers drop unused ones | The app loads the dict of a language, or of one page with `neokapi-i18n split` |
| Runtime cost      | Per-message functions; unused messages are removed by the bundler | Inline mode: nothing, or about 5 kB (gzip) with plurals or a value in `t()`. Runtime mode: about 5 kB and one dict lookup |

With Paraglide, TypeScript reports an id that does not exist. With neokapi-i18n, you write no id: the
text itself is in the JSX.

## Two more differences {#two-properties-the-tables-leave-out}

- **A translation stays when you move the text.** The key is made from the text and its own element,
  such as `<h1>` or `<button>`. You can put a section in a new `<div>` or move a paragraph to another
  component, and nothing has to be translated again. “Open” on a button and “Open” in a menu item
  are two blocks.
- **[You can review on the page of your app](./in-context-review).** Click a block with ALT held down to see
  the English and edit the translation. The edit is saved in a file of your repository, so you see
  it in a git diff. You need no account.

## Which to pick {#which-to-pick}

| What you want | Library |
| --- | --- |
| Plain JSX, with most of your text in it | neokapi-i18n |
| A typed function for each message, and only the messages you use in the bundle | Paraglide |
| ICU messages in the source | FormatJS |
| A description on each text, with plural and gender forms written inline | fbtee |
| A macro around each text, and PO files | Lingui |
| To keep a large app that uses react-i18next | react-i18next |

## Related {#related}

- [When another tool fits better](./introduction#when-neokapi-i18n-isnt-the-right-fit): apps that
  neokapi-i18n is not made for.
- [Quick start](./quickstart): see your app in a second language.
