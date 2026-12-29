---
sidebar_position: 3
title: What gets translated
description: "Which JSX neokapi-i18n translates as you write it, which it skips, and the few patterns you change in your components."
keywords: [React components, JSX, translatable, t(), componentMap, translate no, neokapi-i18n]
---

# What gets translated

Most JSX is translated as you write it. Use the table to look up a pattern. The sections below
it show what to change in the rest.

To see the answer for one of your own files, run
`npx neokapi-i18n explain src/App.tsx`.

## Rules at a glance {#rules-at-a-glance}

<span id="rules-in-detail" /><span id="translatable-jsx-text" /><span id="auto-promoted-containers" /><span id="summary-what-goes-where" />

| You write | Translated | What a translator sees |
| --- | --- | --- |
| `<h1>Welcome</h1>` | yes | Welcome |
| `<div>Welcome</div>` | yes | Welcome |
| `<p>Read the <a href="/d">docs</a> first.</p>` | yes | one sentence, with the link in it |
| `<p>Press <button>Save</button> to finish.</p>` | yes | one sentence, with the button in it |
| `<p>Hello, {name}</p>` | yes | Hello, `{name}` |
| `<Button><Icon /> Save</Button>` | yes | Save, with a mark for the icon |
| `<input placeholder="Search" aria-label="Search products" />` | yes | two blocks |
| `<PageHeader title="Projects" description="Your work" />` | yes | two blocks |
| `<p>{saving ? "Saving..." : "Save"}</p>` | yes | two blocks |
| `<p>Run <code>kapi up</code> first.</p>` | yes | the sentence; `kapi up` stays as it is |
| `<code>kapi up</code>` alone | no | |
| `<h1 translate="no">Acme</h1>` | no | |
| `<p>{status.label}</p>` | [no](#strings-in-js-data-structures) | |
| `` <p>{`${count} files`}</p> `` | [no](#template-literal-in-a-ternary-branch) | |

## Sentences with links and icons {#inline-children-one-block-paired-markers}

<span id="empty-inline-elements-as-standalone-markers" /><span id="controls-inside-prose" /><span id="code-spans-inside-prose" /><span id="the-explicit-space" /><span id="fragments" /><span id="an-element-in-a-plain-expression" /><span id="literals-in-a-conditionals-branches" />

Keep a sentence in one element. A translator can then move the link to where their language needs
it, and your `href` and `onClick` stay in the code:

```tsx
<p>Read the <a href="/docs">docs</a> first.</p>
// German: Lies zuerst die <a href="/docs">Dokumentation</a>.
```

### A part that is not always there {#conditional-jsx-inside-a-sentence}

```tsx
<p>Saved {unsaved && <span>with changes pending</span>} just now</p>
```

This gives two blocks: the sentence with a mark in it, and “with changes pending”. If the parts do
not fit together in another language, write two whole sentences instead:

```tsx
<p>{unsaved ? "Saved just now, with changes pending" : "Saved just now"}</p>
```

## Attributes {#translatable-attributes}

<span id="ternary-attribute-values" /><span id="attributes-on-an-inline-child" />

| Attribute | Translated on |
| --- | --- |
| `alt`, `title`, `placeholder`, `aria-label`, `aria-description`, `aria-placeholder`, `aria-roledescription`, `aria-valuetext` | every element |
| `label`, `description`, `subtitle`, `heading`, `caption`, `hint`, `tooltip`, `helpText`, `helperText`, `errorMessage`, `emptyMessage`, `emptyStateText`, `filterPlaceholder` | your own components, such as `<Field>` |

On a `<div>`, a `label` is usually data, so it is left alone.

## Your own components {#unknown-components}

Text inside your own component is translated, with a warning:

```text
[neokapi] src/Settings.tsx:19: <TabsTrigger> is an unmapped component with translatable text: extracted.
  Add a componentMap entry to stabilise hashes: { TabsTrigger: '<underlying-html-tag>' }.
```

In the entry, put the HTML element that the component renders. You can then replace
`TabsTrigger` with a component of another name later, and keep the translations. Put the entry in
a file that both the build and `extract` read:

```json title="neokapi-i18n.config.json"
{
  "componentMap": { "TabsTrigger": "button", "DialogTitle": "h2" }
}
```

[Configuration](./configuration#share-one-config-between-the-cli-and-the-plugin) shows how to use the
file in both.

## What you have to change {#what-still-needs-explicit-handling}

### Labels in an array or an object {#strings-in-js-data-structures}

<span id="dynamic-label-expressions" /><span id="module-level-t-gotcha" />

Only text in JSX is found. Put any other text in [`t()`](./t-escape-hatch), inside a function that
runs when the component renders:

```tsx
import { t } from "@neokapi/i18n-react/runtime";

const tabs = () => [
  { id: "general", label: t("General") },
  { id: "billing", label: t("Billing") },
];

export function Tabs() {
  return tabs().map((tab) => <button key={tab.id}>{tab.label}</button>);
}
```

### A template literal {#template-literal-in-a-ternary-branch}

```tsx
<p>{`${count} files left`}</p>                  // not translated
<p>{count} files left</p>                       // translated
<p>{busy ? t("{count} files left", { count }) : "Done"}</p>
```

For “1 file” and “2 files”, use [`<Plural>`](./plurals-and-select).

### A translated label with text beside it {#double-translation-already-translated-values-inside-translatable-blocks}

```tsx
<Button translate="no">
  {tab.label} ({count})
</Button>
```

`tab.label` is already translated by `t()`. Without `translate="no"`, the button is a second text
around it, and the [test language](./translating-with-kapi#pseudo-translation-for-ui-checks) shows
double marks: `▒ ▒ General ▒ (4) ▒`.

## Keep a text as it is {#opting-out-with-translateno}

<span id="non-translatable-elements" />

`translate="no"` leaves out an element and everything in it. Inside a sentence, the element stays
where the translator puts it:

```tsx
<p>Saved to <span translate="no">{path}</span> just now</p>
```

The content of `code`, `pre`, `kbd`, `samp`, `var`, `script`, `style` and `textarea` is left out
already. Write `<code translate="yes">` to include one.

### The same rule in many places {#rules-for-recurring-patterns}

Add a rule to the configuration file. A selector is a tag, a class or an attribute:

```json title="neokapi-i18n.config.json"
{
  "rules": [
    { "selector": ".serial-number", "translate": false },
    { "selector": ".legal", "locNote": "Keep the approved wording" }
  ]
}
```

## Tell the translator more {#translator-notes}

```tsx
<button data-i18n-note="Verb: closes the dialog" data-i18n-max-chars={12}>Close</button>
```

The [AI provider and the translator](./translating-with-kapi#context-is-passed-through) get the
note with the block. You can also give the [kind and the length](./configuration#slot-facts) of
a block.

## Related {#related}

- [Text outside JSX](./t-escape-hatch): `t()`, and two blocks with the same English word.
- [Lint rules](./linting): find these patterns while you write.
- [Extract, translate, compile](./pipeline#phase-0-explain-optional): why a text is missing.
