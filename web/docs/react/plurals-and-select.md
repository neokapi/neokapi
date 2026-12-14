---
sidebar_position: 5
title: Plurals and Select
description: "Count-aware and choice-based text in neokapi-i18n: author plural forms and select expressions as React components (Plural, Zero, One, Other) without writing raw ICU strings."
keywords: [plurals, select, Plural component, ICU, i18n, neokapi-i18n, count-aware, React i18n]
---

import { PluralSelectExplorer } from "@site/src/components/react/PluralSelectExplorer";

# Plurals and select

`<Plural>` and `<Select>` let you write count-aware and choice-based text as React children, one child per form. Your source holds no ICU strings, and translators still receive the ICU template their tools expect.

## Plurals: the authoring form {#plurals-the-authoring-form}

```tsx
import { Plural, Zero, One, Two, Few, Many, Other } from "@neokapi/i18n-react/runtime";

<p>
  <Plural count={n}>
    <Zero>No messages</Zero>
    <One>1 message</One>
    <Other>{n} messages</Other>
  </Plural>
</p>;
```

At render time, `<Plural>` applies the CLDR plural rules of the active locale and picks the matching form. For English `n = 1` resolves to `<One>`, everything else to `<Other>`. For Arabic, `<Zero>`, `<One>`, `<Two>`, `<Few>`, `<Many>`, `<Other>` all have distinct rules.

## Select: choice-based text {#select-choice-based-text}

```tsx
import { Select, Case, Other } from "@neokapi/i18n-react/runtime";

<p>
  <Select value={role}>
    <Case when="admin">Admin access</Case>
    <Case when="editor">Editor access</Case>
    <Case when="viewer">Viewer access</Case>
    <Other>No access</Other>
  </Select>
</p>;
```

`<Select>` picks the `<Case>` whose `when` prop equals the source value, or falls back to `<Other>`.

## Why children, not props {#why-children-not-props}

Traditional i18n libraries express plurals as a single ICU message:

```text
{count, plural, zero {No messages} one {1 message} other {# messages}}
```

That form puts every source-language form inside one opaque string literal. neokapi-i18n keeps each form as a JSX child instead, which gives you:

- **Source readability**: the English forms look like English in source, translators see English in the extract.
- **Inline elements per form**: you can write `<Other><strong>{n}</strong> items</Other>` with the strong tag preserved as a position token. ICU has no natural way to express that.
- **Placeholders per form**: `{n}` is an expression, handled by the same placeholder machinery as any JSX text.

The extractor writes the canonical ICU template for each plural or select block. You work in React, and translators work against ICU in their CAT tool.

Move the count and change the locale to see which form the runtime selects with `pluralKeyFor`, the same CLDR rules `<Plural>` applies at render time, next to the ICU template the extractor emits:

<PluralSelectExplorer />

## Mixing inline elements inside a plural form {#mixing-inline-elements-inside-a-plural-form}

```tsx
<p>
  <Plural count={items.length}>
    <Zero>Your cart is empty</Zero>
    <One>
      <strong>1</strong> item in your cart
    </One>
    <Other>
      <strong>{items.length}</strong> items in your cart
    </Other>
  </Plural>
</p>
```

Each form is extracted as a typed run sequence: `<strong>` becomes a position token (`{=m0}`), `{items.length}` becomes a placeholder (`{items.length}` or deduped like `{itemsLength}`). The translator can reorder the bold element freely within each form.

## Which forms to declare {#which-forms-to-declare}

Declare the forms your product ships. You can add a language later without a source change: its translation supplies that language's forms, and the runtime picks the right one.

| Language                  | Forms used                                   |
| ------------------------- | -------------------------------------------- |
| English                   | `one`, `other`                               |
| French                    | `one`, `other`                               |
| Russian                   | `one`, `few`, `many`, `other`                |
| Arabic                    | `zero`, `one`, `two`, `few`, `many`, `other` |
| Japanese, Korean, Chinese | `other` only                                 |

Source authors usually only need `one` + `other`, plus optional `zero` for UX polish ("No messages" vs. "0 messages"). Translators fill the rest per locale.

## `<Plural>` with a source pivot {#plural-with-a-source-pivot}

Sometimes the count variable's name doesn't match what you want translators to reference:

```tsx
<Plural count={cart.items.length}>
  <One>1 item</One>
  <Other>{cart.items.length} items</Other>
</Plural>
```

The pivot variable becomes a placeholder named after the expression (`items.length` → `length`). If that name means little to a translator, assign the count to a local first:

```tsx
const n = cart.items.length;
<Plural count={n}>
  <One>1 item</One>
  <Other>{n} items</Other>
</Plural>;
```

## Translator-authored plurals {#translator-authored-plurals}

Not every language needs plurals for every string. Italian uses the same form for 1 vs many in some constructs, Japanese has only one form, while German might want a count form where English didn't.

A translator can give a flat message per-form plural translations without a source change. The German target for `<p>You have {n} messages</p>` can carry one form per German plural category:

```
one:   Sie haben 1 Nachricht
other: Sie haben {n} Nachrichten
```

The English source stays flat, and your code does not change. The count is a placeholder the source already has, here `{n}`. `neokapi-i18n compile` accepts the per-form target, and at render time the runtime picks the form from the count and the active locale's plural rules.

## Runtime resolution {#runtime-resolution}

`<Plural>` / `<Select>` are authoring components. At render time, a locale switch re-evaluates the form through the plural rules or the case map, without remounting them. The runtime carries the CLDR plural rules of every language, so it needs no `Intl.PluralRules` and no polyfill, including on React Native's Hermes engine.

Code that needs the choice outside a `<Plural>` reads it from the same rules: `pluralKeyFor(n, locale)` returns the form for a count, and `pluralKeysFor(locale)` lists the forms the language distinguishes, `other` last. Both come from `@neokapi/i18n-react/runtime` and default to the active locale.

The pivot (the count or the case value) is a runtime value, so the form cannot be chosen at build time. Plural and select blocks therefore keep a runtime call **in both modes**: inline mode bakes the translated ICU template in as the call's fallback, so the dictionary fetch disappears, but the ~2 kB ICU resolver stays. This is the one documented exception to inline mode's zero-runtime rule (see [Runtime vs. inline modes](./modes#the-icu-exception)).

Inside a plural branch, `#` is replaced by the count **formatted for the active locale**: `1.234` in `de`, `1,234` in `en`.

## Related {#related}

- [Pipeline](./pipeline): how plural blocks round-trip through extract/translate/compile.
- [Runtime vs. inline modes](./modes): when to pick which build mode.
