/**
 * W3C HTML5 HTML5 default translatability rules.
 * Pure data — no AST dependencies. Shared by the SWC transform and the
 * unplugin adapters (vite, webpack, rollup, esbuild).
 */

export const nonTranslatableElements = new Set([
  "script",
  "style",
  "code",
  "var",
  "kbd",
  "samp",
  "pre",
  "textarea",
]);

export const translatableElements = new Set([
  "h1",
  "h2",
  "h3",
  "h4",
  "h5",
  "h6",
  "p",
  "li",
  "dt",
  "dd",
  "figcaption",
  "caption",
  "summary",
  "blockquote",
  "td",
  "th",
  "label",
  "legend",
  "option",
  "optgroup",
  "button",
  "a",
  "span",
  "strong",
  "em",
  "b",
  "i",
  "u",
  "s",
  "small",
  "mark",
  "abbr",
  "cite",
  "q",
  "dfn",
  "sub",
  "sup",
  "time",
  "data",
  "ruby",
  "bdi",
  "bdo",
  "ins",
  "del",
]);

/**
 * Phrasing elements that sit inside a sentence. Membership decides whether an
 * element travels with its parent's block as a paired code, so it is wider than
 * the translatable set: `code`, `kbd`, `samp` and `var` are in both this list
 * and `nonTranslatableElements`. They belong to the sentence around them, and
 * their own text is a command or an identifier, which `extract/runs.ts` carries
 * as a `noTranslate` run.
 */
export const inlineElements = new Set([
  "a",
  "abbr",
  "b",
  "bdi",
  "bdo",
  "br",
  "cite",
  "code",
  "data",
  "dfn",
  "em",
  "i",
  "kbd",
  "mark",
  "q",
  "ruby",
  "s",
  "samp",
  "small",
  "span",
  "strong",
  "sub",
  "sup",
  "time",
  "u",
  "var",
  "wbr",
  "del",
  "ins",
]);

/**
 * Phrasing-content controls and embedded content: the form controls, `button`,
 * and the media elements. HTML5 lets an author put any of them in the middle of
 * a sentence, and `button` in particular is written that way all the time.
 *
 * Membership here is positional rather than absolute, which is what separates it
 * from `inlineElements`. Each of these also stands alone as the whole content of
 * a wrapper, so folding one into its parent unconditionally would pull every
 * `<div><Button>Save</Button></div>` label into a parent block and re-key it for
 * nothing. `isAllInlineContent` accepts one only where the parent already holds
 * prose of its own, so a paragraph around a button becomes a single block with
 * the button as a paired code, and a button on its own keeps its own block and
 * its own key.
 */
export const phrasingControlElements = new Set([
  "audio",
  "button",
  "img",
  "input",
  "label",
  "meter",
  "output",
  "progress",
  "select",
  "video",
]);

export const containerElements = new Set([
  "div",
  "section",
  "article",
  "aside",
  "main",
  "nav",
  "header",
  "footer",
  "form",
  "fieldset",
  "details",
  "dialog",
  "figure",
  "table",
  "thead",
  "tbody",
  "tfoot",
  "tr",
  "colgroup",
  "col",
  "ul",
  "ol",
  "dl",
  "menu",
  "hgroup",
  "search",
  "output",
  "template",
]);

/**
 * HTML-standard + ARIA attributes carrying user-visible text — always
 * extracted, on any host element.
 */
export const htmlTranslatableAttributes = new Set([
  "alt",
  "title",
  "placeholder",
  "aria-label",
  "aria-description",
  "aria-placeholder",
  "aria-roledescription",
  "aria-valuetext",
]);

/**
 * React-component prop-name conventions: the names UI libraries
 * (shadcn, mui, radix wrappers, our own `<PageHeader>` /
 * `<EmptyState>` / `<SelectableList>`) use for visible text. Adding
 * them to the default set means `<PageHeader title="Translation
 * Memories" />` just works.
 *
 * Scoped to **PascalCase components only** — on plain HTML elements
 * these generic names (`label`, `data`, `heading`, …) are far more
 * often DOM props, enum keys, or data-binding fields than
 * user-visible copy, and extracting them swept up strings nobody
 * wanted translated.
 */
export const componentTranslatableAttributes = new Set([
  "subtitle",
  "description",
  "label",
  "heading",
  "caption",
  "helpText",
  "helperText",
  "errorMessage",
  "hint",
  "tooltip",
  "emptyMessage",
  "emptyStateText",
  "filterPlaceholder",
  // React Native's accessibility props: what a screen reader says for a
  // control, and the hint it reads after. They are the native counterpart of
  // `aria-label` and `aria-description`.
  "accessibilityLabel",
  "accessibilityHint",
]);

/**
 * Union of both buckets — the full prop-name vocabulary. Prefer
 * `isTranslatableAttribute` for extraction decisions (it applies the
 * component scoping); this set exists for tools that only need the
 * vocabulary (lint rules, docs).
 */
export const translatableAttributes = new Set([
  ...htmlTranslatableAttributes,
  ...componentTranslatableAttributes,
]);

/**
 * Extraction predicate: HTML/ARIA attributes on any element;
 * convention props only on PascalCase components. Opt out a specific
 * site with `translate="no"` or a rule selector.
 */
export function isTranslatableAttribute(attrName: string, tag: string): boolean {
  if (htmlTranslatableAttributes.has(attrName)) return true;
  if (!componentTranslatableAttributes.has(attrName)) return false;
  const first = tag[0] ?? "";
  return first >= "A" && first <= "Z";
}

export function getTranslatability(htmlElement: string): "yes" | "no" | "container" {
  if (nonTranslatableElements.has(htmlElement)) return "no";
  if (translatableElements.has(htmlElement)) return "yes";
  if (containerElements.has(htmlElement)) return "container";
  return "container";
}
