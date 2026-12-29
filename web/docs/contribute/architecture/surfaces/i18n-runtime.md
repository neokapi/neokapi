---
id: i18n-runtime
sidebar_position: 5
title: "The i18n runtime for React"
description: "@neokapi/i18n-react extracts translatable content from JSX and TypeScript at build time into the framework's own Run sequences. It keys each block on its text and not on the tree, renders translations through React elements, and supports review on the running app through DOM stamps and a dev-server write-back."
keywords: [neokapi, architecture decision, i18n-react, JSX extraction, Run, content hash, ICU, in-context review, DOM stamping, CSS Custom Highlight]
---

import { PipelineDiagram } from "@neokapi/docs-shared";

# The i18n runtime for React

## Summary {#summary}

`@neokapi/i18n-react` extracts translatable content directly from React and JSX
source at build time. It produces `Block` records whose source edition is a
typed `Run[]`, the framework's canonical inline-content model
([the content model](../foundations/content-model.md)). An inline JSX element
with children becomes a paired open/close run triple in its parent's sequence.
So `<p>Click <a href="/docs">here</a> to read.</p>` extracts as **one** block,
and in every language the translator keeps the link around the right word. A
small runtime puts the original React elements back at the marker positions. A
lint package (`@neokapi/i18n-react-lint`) keeps the source extractable. A
review layer lets a person fix a translation **on the running app**. The fix is
written back into the same interchange files that the pipeline already uses.

## Context {#context}

Multilingual React apps have two hard problems, and a third that appears later.

**Authoring.** Developers write JSX. Translators need sentences with their
inline structure intact (links, emphasis, variables, icons), and not opaque
placeholders or fragments. If every string must go through a `t("hello-key")`
call, the component's reading order breaks and inline structure moves into
separate sub-keys.

**Runtime.** The translated string must be combined with the original React
elements, and keep their event handlers, refs and props. A round-trip through an
HTML string loses the handlers and bypasses reconciliation.

**Review.** The file format loses context. A reviewer looking at a spreadsheet
row cannot see that a word ended up on a forty-pixel button, that the German
wraps to two lines, or that the register is wrong for a destructive-action
dialog. Whether a translation is right or wrong depends on *where it renders*,
and extraction removes exactly that information.

## Decision {#decision}

### Build-time extraction into `Run[]` {#build-time-extraction-into-run}

An SWC-AST walker (`src/extract/walker.ts`) walks each module to find
translatable JSX. The element vocabulary, plus the user-supplied `componentMap`
and `rules`, determine what is translatable. For each translatable element, the
walker emits a block whose source run sequence `extract/runs.ts` builds. The
blocks are written as KBF schema 2.0 (`@neokapi/kapi-format`). There, a block
stores its content as peer editions: the source under the empty edition key,
and each translation under its locale.

The element vocabulary has one definition. `plugin/defaults.ts` contains the
W3C HTML5 translatability table. It lists which elements' text is for the
translator, which elements must stay byte for byte, and which attributes
contain visible copy. `scripts/gen-translatability.ts` writes it as
`core/translatability/data/w3c.json` for the markdown and MDX readers. So the
Go side classifies the same elements the same way, and
`make check-translatability` fails if the two drift apart.

TypeScript modules are extracted too. A `.ts` file is parsed for `t()` calls.
Its extension sets the syntax, in one function that the extractor and the
transform share, so the two cannot disagree. `tsx` is enabled only for `.tsx`,
because in a `.ts` file `<Foo>x` is a type assertion. A file the parser cannot
read is reported as a failure, and never as a file with nothing to translate.

The main rule: **an inline JSX element with at least one child becomes a paired
inline code in its parent's run sequence.**

```tsx
<p>
  Click <a href="/docs">here</a> to read the docs.
</p>
```

This extracts as one block whose source is a `TextRun`, a `PcOpenRun`, a
`TextRun`, a `PcCloseRun`, and a `TextRun`. Type and subtype follow the JSX
vocabulary in `@neokapi/kapi-format`. Every JSX element uses
`type: "jsx:element"`, with the resolved HTML tag, or the unmapped React
component name, in `subType`. The vocabulary entry controls editor rendering,
chip labels and editing constraints
([the visual editor data model](visual-editor.md)).

Pairs nest last-in-first-out. Inner content can contain text, expressions,
placeholders or more pairs:

| Source | Runs |
| --- | --- |
| `<a>here</a>` | open + text + close |
| `<a><Icon/></a>` | open + placeholder + close |
| `<strong>{count}</strong>` | open + placeholder + close |
| `<a>read <em>the</em> docs</a>` | open + text + open + text + close + text + close |

This leaves the choice to the translator. A German translation can put the link
around a different word, and a French one can move it to another place in the
sentence.

Constructs without children become a single placeholder run instead, typed
`jsx:element`, `jsx:var`, or `jsx:node`. These are self-closing icons, line
breaks, unmapped components with no children, expression containers and
conditional nodes. Variable containers keep the JavaScript identifier as their
equivalence text. So the flat form reads naturally to a translator, and at
runtime it is substituted through the standard named-parameter path.

A container element with at least one direct non-whitespace text child and
only inline children is promoted to translatable automatically. Promotion is
silent, because the pattern is too common in real interfaces to warn on each
case. To opt out, use `translate="no"` or a `rules` entry. Fragment roots are
extracted on the same terms, under a reserved descriptor in place of the tag
they lack. Authors use a fragment for "inline content where I cannot add a
wrapper". If fragments were skipped, authors would add a `<span>` they do not
want in the DOM.

Translatable attributes come from two vocabularies with different scopes. The
HTML and ARIA names (`alt`, `title`, `placeholder`, `aria-label`, …) are
standardised as user-visible text, so they are extracted on **any** element.
React's prop-name conventions (`label`, `description`, `heading`, `helpText`,
…) are extracted on **PascalCase components only**. The conventional names are
not reserved. On a plain HTML element, `label` or `heading` is far more often a
DOM prop, an enum key or a data-binding field than copy. Extracting them put
unwanted strings into the catalog. One predicate makes the choice, and both the
walker and the transform call it.

### Text-based keys {#the-key-is-the-text}

**The key is FNV-1a 64 over `JSON.stringify(flatText) + "|" + desc`,
base62-encoded.** `flatText` is the block's flat template (text verbatim,
expressions as `{name}`, inline elements as `{=mN}`), and `desc` is a
structural descriptor.

The descriptor is the element's **own resolved tag**: `"p"`, `"button"`,
`"fragment"`, or a context-qualified form for an explicit `t()` call. It
deliberately leaves out ancestors.

The key is the contract with the translator. The requirement is that **a key
changes when, and only when, a translator should look at the string again.**
Rewording changes the key. Moving a paragraph into a new wrapper does not,
because that is a layout refactor and the German text is still correct.

Two alternatives were rejected for specific reasons. A **full ancestor path**
would make every layout refactor silently orphan many strings. If you wrap a
section in one new `<div>`, every string below it gets a new key, loses its
translation, and falls back to source without notice. Structure changes more
often than anything else in a React codebase, so a key based on it would be the
least stable choice. **Flat text alone** gives `<p>Save</p>` and
`<button>Save</button>` the same key, so a translator could never use different
words for the noun and the verb. The immediate tag is the cheapest
disambiguator that survives refactoring and reflects a real difference.

When the tag is not enough, for example two buttons that both read "Open", one
a verb and one a state, the disambiguator is *explicit*: a `data-i18n-note`
attribute or a context argument, added to the descriptor. The author, who knows
that the two strings differ, makes the choice, and an incidental detail of the
DOM tree does not.

The hash is 64 bits. With a 32-bit hash, the chance of a birthday collision is
about even at around eighty thousand strings, which a large application can
reach. 64 bits leaves room for corpora of a million strings.

`componentMap` and `rules` are inputs to the hash, so the extract CLI and the
build plugin **must** use the same configuration. A mismatch gives no error:
both sides run and compute different keys, and every affected string falls back
to source. Projects should keep one configuration file that both sides read.

### Shared template builder {#one-template-builder-two-consumers}

Extract and transform must produce the same flat template **byte for byte**.
Extract hashes it into the interchange file, and transform hashes it to look up
the translation. Two independent walks over the same AST would drift apart
without any error, because nothing compares them. Examples are a paired inline
element that leaks a literal close token into the DOM, or a plural that emits
unparseable JSX.

So the code structure enforces agreement. `extract/runs.ts` contains the single
`buildRuns()` builder, and the transform **calls** it. The transform takes both
the flat text and a list of occurrence spans, one per appearance, and maps them
back onto the source to rewrite the JSX. Parity comes from the code structure,
and does not depend on two authors keeping two walks in sync. Any future front
end connects at the same point.

### Runtime rendering {#runtime-rendering}

<PipelineDiagram
  stages={[
    { label: "JSX source", sub: "SWC AST", role: "io" },
    { label: "buildRuns", sub: "extract/runs.ts", note: "one builder" },
    { label: "Block + hash", sub: "Run[] → interchange", role: "annotate" },
    { label: "Translate", sub: "the kapi pipeline", role: "translate" },
    { label: "Dictionary", sub: "hash → flat template" },
    { label: "Render", sub: "elements re-interleaved", role: "io" },
  ]}
  channelLabel=""
  caption="Extraction and rendering share the flat template. The same builder produces the text that is hashed, translated and parsed back."
/>

At extract time, the transform replaces the original JSX with a runtime call
site. It bundles a per-locale dictionary that maps each hash to a translation
in the **runtime textual projection**. This is a flattened string where
variables are `{identifier}`, standalone JSX placeholders are `{=mN}` with no
matching close, and paired elements are `{=mN}` … `{/=mN}` around their inner
content. The runtime parses only this textual form. Every other consumer uses
one of the framework's other projections.

Compiling a dictionary also compares each target with its source in that
flattened form. The placeholder and marker tokens are counted, and a match
requires the same counts. One token where the source had two still loses a
value, and a token the source never had renders as a literal brace. A
translation whose tokens do not match the source is left out of the dictionary,
and the compile output lists it. The runtime then falls back to source for that
key. The reader sees pending target-language work, and not a sentence with a
missing count, name or link.

The runtime resolves the hash, substitutes the named-variable tokens, and walks
the remaining markers. It scans the resolved text once to find pair scopes. An
open token with a matching close in the same scope forms a **paired** range.
An open token without one is **standalone**. For a paired range, the runtime
renders the text between the tokens as children and clones the original element
with those children, keeping its handlers and props. For a standalone token, it
substitutes the element directly. The output is a fragment of interleaved
strings and elements with no wrapping `<span>`. Layouts that rely on spacing
between direct children are not affected.

ICU is inside the translated string. Plural forms resolve through the CLDR
plural rules compiled into the runtime. Select forms resolve by the value.
Number, date and time skeletons resolve through the matching `Intl` formatters.
The runtime includes its own plural rules because Hermes, the React Native
engine, has no `Intl.PluralRules`. The format is in the *string*, so a
translator can add one to a target without a source change. For example,
German uses a grouped number where English did not.

A translator can also turn a flat target into a plural when the target
language needs categories that the source did not. The target becomes a
`plural` run on a placeholder that the source already has, and the source stays
flat. `upgradeTargetToPlural` and `downgradePluralTarget` in
`@neokapi/kapi-format` are the data-model operations that an editor calls to
make this change for one locale and to undo it. `PluralTargetEditor` in
`@neokapi/ui-primitives`, which kapi-desktop uses, calls them.
`neokapi-i18n compile` accepts the plural over a flat source and writes it as
an ICU plural on that placeholder.

**Inline mode** writes the translation into the JSX at build time. For rich
text, this means *rebuilding* the element. The pairs in the translated template
are matched last-in-first-out. Each range is wrapped again in the original
child's opening and closing tags, with props and handlers kept verbatim.
Standalone tokens insert the child's source. The translator can reorder and
renest, and the JSX follows. Anything the builder cannot match is escaped as
text, and never emitted raw. An interchange token leaking into the DOM must
never happen.

ICU is the documented exception. A plural depends on a runtime value, so the
form cannot be selected in the build. Blocks with ICU therefore keep a runtime
call **even in inline mode**, with the translated template written in as the
call's fallback. The dictionary fetch goes away, and the small resolver stays.
Emitting the source-locale form would be silently wrong, and inlining a runtime
choice would produce invalid JSX.

### Entry points {#entry-points}

The package exposes one build adapter per bundler (`./vite`, `./webpack`,
`./rollup`, `./esbuild`), the runtime (`./runtime`, with `./runtime/pseudo` for
the pseudo locale), the head hooks (`./head`), the review layer (`./review`,
`./review/hosted`, `./review/manifest`), the ship-status picker (`./ship`, with
`./ship/react`), and two more entry points for hosts that the adapters cannot
reach:

- `./loader` is a plain webpack loader, referenced by a path string in
  `module.rules`. It is for a host that evaluates its config through a
  transpiler that cannot load the unplugin adapter. Docusaurus is the current
  case. The loader contains only the per-file transform. So inline mode works
  exactly as it does through the adapter. Runtime mode's chunk manifest and the
  review overlay's script injection work at bundle level, and are not
  available.
- `./storybook` provides a locale toolbar and a decorator that applies a
  dictionary to a story, so a published Storybook renders in each locale.

### Lint for extractable source {#lint-keeps-the-source-extractable}

`@neokapi/i18n-react-lint` is a source-authoring plugin. It works unchanged
with both ESLint flat config and oxlint. oxlint's plugin API is a strict subset
of ESLint's, so no adapter is needed. It ships shareable `recommended` and
`recommended-strict` configurations.

Its rules flag patterns that would fragment extraction or escape it: a
non-literal first argument to `t()`, concatenation or interpolation inside
`t()`, concatenation or a ternary in a translatable attribute, a bare string
literal in a JSX expression container, a ternary with string-literal branches
as a child, and label props or expressions that should be wrapped. It validates
the *source* and not the translated output. Translation checks run through
kapi, and the compile step only flattens target runs into per-locale
dictionaries.

### Head strings {#head-strings-have-no-dom-node}

A `<title>`, a meta description or a card title is page metadata, and is not
rendered content. There is nothing to hover over or outline, yet these are
often the most important strings on the page. You reach them through the
opt-in head hooks. A head string never gets a DOM text node, so the build
transform cannot rewrite it the way it rewrites a call site.

Instead, the hook **computes its own hash** of its source at render time. It
uses a browser port of the build hasher over a dedicated head descriptor
channel, and looks up the translation in the runtime dictionary. The extractor
recognises the same hook calls and emits a matching block. So the hash that the
hook computes and the block hash that the extractor writes are identical by
construction. This extends the hash-parity invariant to the head, and a test
checks it.

When the hook applies the string, it registers its kind, hash and source in a
small framework-free registry that the review overlay reads. So head strings are
listed and edited through the same write-back as a body string. Nothing scrapes
arbitrary head markup. Only strings that the pipeline translated are
registered, and a page with none shows no panel.

## Review on the running app {#review-on-the-running-app}

### DOM stamps at build time {#stamp-the-dom-at-build-time}

Under `review: true` (or `KAPI_REVIEW=1`), the transform adds three attributes
to each extracted element:

| Attribute | Contains |
| --- | --- |
| `data-kapi-id` | the block hash |
| `data-kapi-loc` | `file:line`, for jump-to-source |
| `data-kapi-attr` | the hashes of the element's translatable attributes |

The identifier goes in an *attribute*, and never in the text. Two other
mechanisms were considered and rejected. **Fiber inspection**, which reads
React's internal tree for debug source information, does not work, because
React 19 exposes none. **In-band markers**, which are invisible characters or
private-use code points inside the rendered text, need no build step. But then
the rendered string differs from the string the application computed. The marker
is part of every equality comparison, measurement and copy/paste. An attribute
value also has no text node to put a marker in. Review must not change what it
observes: the application under review must behave exactly as it does in
production.

The build already has a chance to write an attribute, so an attribute works as
an out-of-band channel. The rendered string stays byte-identical, `===` still
works, and attribute blocks can be addressed the same way as children. The
plugin already visits every extracted element to rewrite it. So the stamp needs
no extra traversal and no runtime identification code.

This feature is for development and staging, and requires an explicit flag. It
puts source paths in the DOM and mounts a middleware that writes to disk.

### Dev-server review middleware {#the-dev-server-serves-the-interchange-tree}

The build plugin mounts a review middleware on the dev server over the local
interchange directory. The middleware reads a block, writes a target back into
the file of its language, and broadcasts changes to every open tab. The routes
are described in
[the i18n runtime note](/contribute/implementation/surfaces/i18n-runtime#review-middleware).

### Reviews as diffs {#a-review-is-a-diff}

A reviewed target is written into the file of its language as the block's
edition for that locale, and recorded as a person's edit. A language without a
file gets none: the edit is rejected, because kapi would not read it from the
file of another language. The obvious alternative, a
review database with comments, states and an approve button, was rejected.

That file tree is *already* the contract between developers and translators.
Extraction produces it, translation fills it, the checks read it, and
compilation ships it. Writing a reviewed target into it makes the review a
**git diff**. You can review it in a pull request, revert it and attribute it,
and the next compile uses it with no sync step. A reviewer's fix follows the
same path as a translator's, because it is the same artifact. Review also needs
no server, no account and no network.

The cost is that local review has no workflow state (assignment, approval,
threaded comments). This is deliberate. Those features belong to a platform
tier, and the same stamps and hashes move the overlay there unchanged.

### Strings in their components {#reading-a-string-inside-the-component-that-ships-it}

A catalog shows a reviewer the text of a string. The component shows how it
looks in the button. In a JSX project, the component is usually already
published as a story. The two are joined by convention, at the time someone
looks. A bundle records the component file that each block came from, and a
Storybook's index records the file that each story was written in. No story id
is written into the catalog. That would couple the extractor to the way the
consuming Storybook derives ids, and fix a stale id into every bundle.

The review surface posts the translation in, and does not read it from the
published build. A story renders the dictionary it was built with. So the
review surface sends the reviewer's current text, drafts included, and the
`./storybook` decorator merges it over what the story already had. The strings
under review come from the reviewer, and everything else stays translated
instead of falling back to source. The runtime looks up a string by its block
hash. The KBF reader copies the hash into block properties, so a block in a
bundle has the same address inside a running page.

### Render-mode-independent review {#content-addressing-makes-review-render-mode-independent}

`data-kapi-id` is the block's content hash. The build computes it the same way
whether it **inlines** the translation for a static or server-rendered page or
emits a **runtime** call. This is the same hash-parity invariant. The stamp does
not depend on a runtime dictionary.

To make a statically rendered page self-sufficient, the plugin emits a
read-only review manifest whenever review is on. The manifest depends on review
and not on mode, so an inline build emits it as well as a runtime build. A
**hosted overlay** fetches that manifest and finds elements by `data-kapi-id`.
It needs neither a dev server nor the application's i18n runtime. Deep-linking
to a single block, a whole-page index and read-only inspection all work on a
plain static deploy. With editing enabled, the overlay writes through the same
`PUT` protocol and repaints by patching the element's text directly. It patches
text only, so blocks with inline codes or ICU plurals are saved to the store
but not repainted live. Richer manifests, covering every locale and the term
and check annotations, still come from the compile step over the whole tree.

### Findings drawn beside the DOM {#findings-are-painted-beside-the-dom}

Terminology and check findings are stand-off annotations anchored to run-index
ranges, the framework's existing overlay model
([the content model](../foundations/content-model.md)). The browser renders
them through the CSS Custom Highlight API. `Range` objects are registered in
named highlights and styled with `::highlight(kapi-term)` and
`::highlight(kapi-check)`.

Nothing is inserted into the DOM. The classic approach wraps matched text in a
styled `<span>`. That changes the tree that React manages, which causes layout
shifts and hydration mismatches, and a re-render silently removes the
highlights. Custom Highlight paints in the text renderer, *beside* the DOM.
React's tree is unchanged, so the reviewer sees the application without any
added instrumentation. Mapping a stand-off range to a `Range` is direct, because
both are offsets into the same flat text that the block already contains.

### Shipping a locale {#shipping-a-locale}

A separate subpath turns the project's ship status into a render model for a
language picker. The CLI emits a minimal manifest. For each locale it records
whether the locale is *shippable* (nothing withholds it, so it is safe to
offer) and its ship state. The states are `established` when the locale passes
its approval gate, `established_gate` (a person approved the content),
`translated` when it passes its ship gate only, `withheld`, or `not_gated` when
no gate matches it. A not-gated locale is offered unless the caller requests
gated locales only. A locale that ships but is not approved is AI work. It is
the only case that this layer marks with a badge. Display labels come from each
locale code's endonym through `Intl.DisplayNames`, so no per-locale label table
is needed. An explicit label still takes priority, for the codes that `Intl`
has no name for. See
[Block state and the decision record](../context/block-state-and-decisions.md)
for the meaning of the gates.

## Consequences {#consequences}

- **One block per translatable element.** Inline structure stays inside the
  block. So the content memory keys on whole sentences, and translators see
  sentences with their context. Model and machine-translation quality is
  better for sentences with inline links and emphasis than for the fragments
  that a sub-key scheme produces.
- **One emit path.** An inline element with children always becomes a pair,
  whatever its content. There is no special case for "only an icon inside" or
  "only one variable inside".
- **One textual grammar.** The vocabulary consists of named variables, an
  element token and its closing half. The runtime finds out whether a token is
  standalone or paired by looking for a matching close in scope, so no separate
  marker prefix is needed.
- **Keys that survive refactors.** Rewording orphans a translation, and
  restructuring does not. This keeps a large React codebase manageable.
- **One translatability table.** The JSX transform and the Go readers classify
  the same elements the same way, and a change on either side fails a gate.
- **A broken target never ships silently.** A target that lost a placeholder is
  left out and listed. The reader sees the source sentence and not a broken
  one.
- **The framework convention covers JSX.** The output uses the same `Run[]`
  model as the HTML reader, the same paired-code semantics and the same
  projections at boundaries. The visual editor, interchange round-trip, memory
  matching and translation tools work on it with no special cases.
- **The reviewer sees the application.** Truncation, wrapping, tone in place,
  and a term that reads wrong next to the button beside it are all visible at
  review time.
- **Review is a diff.** The local tier needs no import, export or sync step,
  and no platform dependency.
- **Checks and terminology become visual.** The checks that kapi already runs
  become marks on the words they refer to, instead of a list of line numbers.
  Reviewers act on them only in that form.
- **The stamp connects the tiers.** The same identifier lets a local overlay
  and a hosted overlay find a block. A platform tier is a different backend
  behind the same client contract, and not a different feature.
- **Enable review on purpose.** It puts `file:line` in the DOM, mounts a writer
  and writes a manifest. Use it for development and preview deploys, and turn
  it off for the production build that end users get.

## Related {#related}

- [The content model](../foundations/content-model.md): run sequences, inline codes, stand-off overlays, projections at boundaries
- [Identity](../foundations/identity.md): content-addressed block identity
- [The format system](../engine/format-system.md): how an extractor connects to the pipeline, and the readers that share the translatability table
- [The tool system](../engine/tool-system.md): the tools that consume extracted blocks
- [Block state and the decision record](../context/block-state-and-decisions.md): the ship and established gates the picker reads
- [Content packages](../multilingual/content-packages.md): the interchange files review reads and writes
- [The visual editor data model](visual-editor.md): the vocabulary that styles these runs
- [React i18n guide](/react/introduction): the user-facing documentation
- [In-context review](/react/in-context-review): the review guide

## Implementation notes {#implementation-notes}

- [i18n runtime: review middleware](../../implementation/surfaces/i18n-runtime.md): the dev-server routes in-context review uses
