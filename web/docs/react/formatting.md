---
sidebar_position: 6
title: Dates, numbers and currency
description: "Show dates, numbers and prices the way each language writes them, with the language of your app and the browser's Intl functions."
keywords: [dates, numbers, currency, Intl, useNeokapi, locale, date-fns, Luxon, neokapi-i18n]
---

# Dates, numbers and currency

`1,234.5` in English is `1.234,5` in German. Take the language from `useNeokapi()` and format the
value with `Intl`, which every browser has.

## Format a value {#start-with-native-intl}

<span id="formatting-outside-translated-strings-the-integration-surface" />

```tsx
import { useNeokapi } from "@neokapi/i18n-react/runtime";

export function Price({ amount }: { amount: number }) {
  const { locale } = useNeokapi();
  return <span>{new Intl.NumberFormat(locale, { style: "currency", currency: "EUR" }).format(amount)}</span>;
}
```

The component renders again when the language changes.

:::note Set the language when the app starts
Call `setTranslations("en", {})` before the first render, as in the
[quick start](./quickstart). Until then `locale` is empty, and `Intl` throws an error.
:::

| Value | Code | English | German |
| --- | --- | --- | --- |
| Price | `new Intl.NumberFormat(locale, { style: "currency", currency: "EUR" })` | €1,234.50 | 1.234,50 € |
| Date | `new Intl.DateTimeFormat(locale, { dateStyle: "medium" })` | Jul 11, 2026 | 11.07.2026 |
| Time ago | `new Intl.RelativeTimeFormat(locale, { numeric: "auto" }).format(-2, "day")` | 2 days ago | vorgestern |
| List | `new Intl.ListFormat(locale).format(names)` | apples, pears, and cherries | Äpfel, Birnen und Kirschen |

To sort names, use `new Intl.Collator(locale).compare`.

## In a sentence {#formatting-inside-translated-strings}

Format the value first, and put the result in the sentence. A translator can move it:

```tsx
const { locale } = useNeokapi();
const saved = new Intl.DateTimeFormat(locale, { dateStyle: "medium" }).format(date);

return <p>Last saved {saved}.</p>;
```

React cannot show a `Date`, so do not write `{date}` in JSX. A plain number, such as `{count}`, is shown
without separators: `1234.5`.

### What a translator can change {#what-a-translator-can-change}

In [runtime mode](./modes#runtime-mode), a translator can format a plain number in the translation:

```text
Du hast {count, number} ungelesene Nachrichten.
```

| In the translation | English | German |
| --- | --- | --- |
| `{count, number}` | 1,234.5 | 1.234,5 |
| `{count, number, integer}` | 1,235 | 1.235 |
| `{share, number, percent}` | 18% | 18 % |
| `{total, number, currency/EUR}` | €1,234.50 | 1.234,50 € |

## One function for the whole app {#reusable-formatter-hooks}

```tsx
import { useMemo } from "react";
import { useNeokapi } from "@neokapi/i18n-react/runtime";

export function useCurrency(currency: string) {
  const { locale } = useNeokapi();
  return useMemo(
    () => new Intl.NumberFormat(locale, { style: "currency", currency }),
    [locale, currency],
  );
}
```

Use it as `const price = useCurrency("EUR")`, and then `price.format(amount)`.

## With a date library {#third-party-libraries}

Give the library the same `locale`:

| Library | Code |
| --- | --- |
| Luxon | `DateTime.fromJSDate(date).setLocale(locale).toLocaleString(DateTime.DATE_MED)` |
| Day.js | `dayjs(date).locale(locale).fromNow()`, after `import "dayjs/locale/fr"` |
| date-fns | `formatDistance(date, new Date(), { locale: fr })`, with `fr` from `date-fns/locale` |

Day.js and date-fns need an import for each language.

## Related {#related}

- [Plurals and select](./plurals-and-select): “1 message”, “2 messages”.
- [Runtime or inline](./modes): how the app gets its language.
