---
sidebar_position: 5
title: Plurals and select
description: "Write a text that depends on a number or on a choice, with one React element for each form."
keywords: [plurals, select, Plural, count, ICU, neokapi-i18n, React]
---

import { PluralSelectExplorer } from "@site/src/components/react/PluralSelectExplorer";

# Plurals and select

“1 message” and “2 messages” are two forms of one block. `<Plural>` contains both, and shows the one that
fits the number.

## A text with a number {#plurals-the-authoring-form}

<span id="mixing-inline-elements-inside-a-plural-form" />

```tsx
import { One, Other, Plural } from "@neokapi/i18n-react/runtime";

<p>
  <Plural count={count}>
    <One><strong>{count}</strong> item in your cart</One>
    <Other><strong>{count}</strong> items in your cart</Other>
  </Plural>
</p>;
```

Write `{count}` in `<One>` too, and not `1`. In French, this form is also used for 0.

If the number has a long name, such as `cart.items.length`, put it in a constant first. The translator
sees the name.

## Which forms to write {#which-forms-to-declare}

For English, write `<One>` and `<Other>`. A translator adds the forms of their own language, and you
change nothing in the code:

| Language | Forms |
| --- | --- |
| English, German | one, other |
| French, Spanish | one, many, other |
| Polish, Russian | one, few, many, other |
| Arabic | zero, one, two, few, many, other |
| Japanese, Chinese, Korean | other |

Change the number and the language to see which form is used:

<PluralSelectExplorer />

### Another text for zero {#a-text-for-zero}

English has no form for zero, so `<Zero>` is not shown for 0 items in English. Use a condition:

```tsx
<p>
  {count === 0 ? (
    "Your cart is empty"
  ) : (
    <Plural count={count}>
      <One>{count} item</One>
      <Other>{count} items</Other>
    </Plural>
  )}
</p>
```

## A text with a choice {#select-choice-based-text}

```tsx
import { Case, Other, Select } from "@neokapi/i18n-react/runtime";

<p>
  <Select value={role}>
    <Case when="admin">You can change everything</Case>
    <Case when="editor">You can change texts</Case>
    <Other>You can read</Other>
  </Select>
</p>;
```

`<Other>` is shown when no case fits. The translator gets all the forms together, as one block.

## What a translator sees {#translator-authored-plurals}

<span id="why-children-not-props" /><span id="runtime-resolution" /><span id="plural-with-a-source-pivot" />

Most translation tools show the forms as an ICU message:

```text
{count, plural, one {{count} item} other {{count} items}}
```

A translator can also add forms to a text you wrote without them. For `You have {count} messages`, a
Polish translator can write:

```text
Masz {count, plural, one {# wiadomość} few {# wiadomości} many {# wiadomości} other {# wiadomości}}.
```

`#` is the number, written as the language writes it.

## Related {#related}

- [Dates, numbers and currency](./formatting): show `1,234.5` or `1.234,5`.
- [What gets translated](./writing-components): the rest of your JSX.
