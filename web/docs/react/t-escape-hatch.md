---
sidebar_position: 4
title: Text outside JSX
description: "Translate a text that is not in your JSX, such as a label in an array or a message from a function, with t()."
keywords: [t(), translate function, strings, labels, disambiguation, neokapi-i18n]
---

# Text outside JSX

Text in JSX is translated as it is. A label in an array, a message from a function or the text of
a notification needs `t()`:

```tsx
import { t } from "@neokapi/i18n-react/runtime";

toast(t("Settings saved"));

function errorMessage(code: number) {
  return code === 404 ? t("Page not found") : t("Something went wrong");
}
```

<span id="the-pattern" /><span id="why-a-separate-marker" /><span id="where-the-hash-comes-from" />

## With a value {#parameters}

```tsx
t("Hello, {name}!", { name: user.name });
```

A translator sees `Hello, {name}!` and can move `{name}`. In a test without the plugin, `t()` gives
the English text with the value in it.

Write the text as a plain string. A
variable or a template literal, such as `t(message)`, cannot be found when you build the app.

## Two blocks with the same English word {#context-disambiguating-identical-source-strings}

In English, “State” is a place in an address and the condition of a task. Say which one with a
second argument, and each gets its own translation:

```tsx
t("State", "address");
t("State", "task");
t("Hello, {name}!", "greeting", { name: user.name });
```

## Call it when the component renders {#module-level-t-gotcha}

`t()` returns the text in the language the app has at that moment. At the top of a module, that is
before the translations are loaded, so the text stays in English:

```tsx
const LABEL = t("Utility"); // stays in English

function label() {
  return t("Utility"); // follows the language
}
```

Labels in a list work the same way: make the list in a function. See
[What gets translated](./writing-components#strings-in-js-data-structures).

## `t()` or JSX {#when-to-use-t-vs-refactor-to-jsx}

<span id="ternary-children-with-string-literals" />

If the text can be in the JSX, put it there. A link inside it then works too:

```tsx
<p>Read the <a href="/docs">docs</a>.</p>
```

`t()` and JSX are separate for a translator. `t("Save")` and `<button>Save</button>` are two blocks,
and can have two translations.

## If you already have a function named `t` {#import-name-tracking}

Only a `t` that you import from `@neokapi/i18n-react/runtime` is used. You can give it another name:

```tsx
import { t as translate } from "@neokapi/i18n-react/runtime";
```

## Related {#related}

- [What gets translated](./writing-components): the JSX that needs nothing.
- [Plurals and select](./plurals-and-select): a text that depends on a number.
- [Lint rules](./linting): find a text that should be in `t()`.
