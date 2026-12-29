---
sidebar_position: 18.5
title: Redaction reference
description: What redaction rules cover, how a rule finds a value, which blocks kapi leaves out, and where the originals are kept.
keywords: [redaction, rules file, placeholders, vault, kpz, entity detection, reference]
---

# Redaction reference

Look up a rule, a limit or a file here. To turn redaction on, start with
[Redaction](/framework/redaction).

## Settings {#settings}

In `kapi.yaml`, you write `redaction:` under `defaults`, on a collection, or on an item of
a collection. A file takes the one closest to it, and that one replaces the others.

| Key | Value |
| --- | --- |
| `enabled` | `true` turns redaction on. With `rules`, `detectors` or `placeholder` set and no `enabled: true`, `kapi.yaml` fails to load. |
| `rules` | The path of the rules file. |
| `detectors` | `[rules]` (the default), `[entities]` or both. `entities` needs an `entity-extract` step. |
| `placeholder` | The text a person sees in place of a value. The default is `[REDACTED:{category}]`. `{n}` adds a number. |

The rules file has `version: v1`, an optional `placeholder`, and a list of `rules`:

| Key of a rule | Value |
| --- | --- |
| `term` | The text to withhold. |
| `pattern` | A regular expression, in place of `term`. |
| `category` | Any word. It appears in the placeholder. `person`, `role`, `product`, `org`, `location` and `custom` are the usual ones. |
| `flags` | `ignorecase`, and for a term `wholeword`. |

A `redact` step with `rules` or a `rules_path` of its own applies them together with the
rules of the file. Text that is in no file, such as the text of an MCP call, takes the
rules under `defaults`.

## What the rules cover {#what-the-policy-covers}

The rules apply to everything a request to a model contains. The last column shows
what happens when a model also [finds names](#names-a-model-finds) in the flow, because
that model reads the current text of the blocks and nothing else.

| Part of the request | When names are found by a model |
| --- | --- |
| The text, with every plural form, also when it is marked not translatable | Searched for names |
| The blocks before and after it | Searched for names |
| The translations of those blocks | Left out |
| The translation beside the text | The flow stops, see below |
| The key of the text. A Markdown key is made of headings, so kapi sends its position, such as `h#2/p` | Left out |
| The earlier version and its approved translation | Left out |
| A rejected draft and the reviewer's note | Left out. The reasons the reviewer picked are sent |
| Terms, the voice profile, and an instruction in `kapi.yaml` | Sent, because you wrote them. Your rules still apply |
| An instruction from `--instruction` | kapi stops. Write it in `kapi.yaml` |

The same value has the same placeholder in the whole request. A tool that reads plain
text, such as a review, receives `[REDACTED:Person]` in place of the value. In the blocks
before and after the one to translate, the model receives `[…]`.

`external-command` counts as a request, because the program can send what it reads
anywhere. If the program drops, changes, repeats or adds a placeholder, kapi keeps the
text as it was and reports a failing finding, and `kapi exec` and `kapi up` exit 3.

## How a rule finds a value {#how-a-rule-finds-a-value}

A `term` is found as a reader sees it:

| The text has | Example |
| --- | --- |
| Another line, a no-break space or several spaces | `Project` / `Halcyon` on two lines |
| A character that shows nothing | A soft hyphen inside `Halcyon` |
| Another form of the same letter, apostrophe or hyphen | `é` as one character or two |
| Formatting inside | `Project **Halcyon**`, `Project <b>Halcyon</b>` |
| Character references or escapes | `AT&amp;T`, `Project\u00a0Halcyon` |
| A key, a path or an address | `project-halcyon`, `project%20halcyon`. Add `ignorecase` |

- With `wholeword`, a term is found only as a word of its own.
- A value kapi has withheld once is also looked for inside longer words, such as
  `Halcyons`, before a request or an extract leaves.
- When two values overlap, as `Dr Jane` and `Jane Roe` in `Dr Jane Roe`, one placeholder
  covers both.
- A `pattern` is matched exactly. Write `\s+` for a space that can be a line break, and
  `[\s\x{a0}]+` to include a no-break space.

Another spelling, an inflected form and a translation of a name each need a rule. So
does a name with letters from another alphabet that look the same.

## Blocks kapi leaves out {#texts-kapi-leaves-out}

kapi searches each finished request once more before it sends it. If a value is still in
it, kapi sends nothing for that block, continues with the others, and prints a warning:

```text
warning: no draft for docs/launch.md, block 4: the request still contains a value a redaction rule withholds, so kapi did not send it
```

- A step that checks, such as `kapi voice check --ai` or a review, stops instead.
  Otherwise the text would count as checked.
- `kapi extract` leaves such a block out of the file. `--json` lists it under `left_out`,
  and `kapi merge` leaves it as it is.
- `kapi extract` writes no file for a source whose path contains a value.

Change the text or the rule, and run the command again.

## Names a model finds {#names-a-model-finds}

`entity-extract` marks names, and a `redact` step with `detectors: [entities]` withholds
them. By default it withholds people, organizations, products and locations. Set
`entity_types` for other kinds, such as `date` or `role`.

The step calls your AI provider. Its `ner` and `hybrid` engines need a model that is
loaded in the browser, as in the
[Flow workspace lab](/framework/explorers/flow-workspace?c=redaction), and stop with an
error on the command line.

- If the model gives no answer for a block, or finds a name that is not written that way
  in the text, kapi withholds the whole text and prints a warning.
- The model reads the originals and not the translations. A flow that also sends
  translations therefore stops: one with a `review` step, a `qa` step with `mode: ai`,
  or an `external-command` step that reads translations. Take the step out, or withhold
  by rules alone.
- With `entities` under `redaction:` in `kapi.yaml`, a command without an
  `entity-extract` step stops: `kapi extract`, `kapi exec` with a tool that calls a model,
  and **Deeper look with AI**.

To write a copy of a file without names, run the built-in flow `redact-pii`. It applies
your rules before it sends the text to the model:

```bash
kapi run redact-pii -i docs/launch.md -o launch.redacted.md --provider ollama --model <model>
```

## When a rule changes {#turning-a-rule-on-or-off}

- Finished translations stay as they are.
- kapi uses no stored draft while redaction is on. A run that drafts anything also sends,
  once more, each block whose translation is a draft that nobody has approved.
- The next `kapi extract` writes every file the rule covers again. An extract that a
  translator has changed in place stays, with the translations in it. If somebody typed a
  withheld value into it, kapi reports the file and does not touch it.

## Where the originals are {#where-the-originals-live}

| You run | The originals are in |
| --- | --- |
| `secure-translate`, a flow of your own, `kapi exec` | Memory, until the run has restored them |
| `kapi extract` in a project | `vault/batches/<batch-id>.json` in the checkout's state directory |
| `kapi extract <files> -o work.kpz --redact-rules <file>` | `work.kpz.vault`, beside the package |
| Anything that records an edit in a project | `vault/redaction.json` in the checkout's state directory |

:::warning
A vault is the only copy of the originals, and kapi cannot make it again. If you delete
it while a translator has the file, `kapi merge` cannot restore the values.
:::

`kapi state path` prints the state directory. You can delete `work/` in it at any time,
and never `vault/`. kapi keeps the vault out of version control, makes it readable by you
alone, and never sends it to a server.

A vault from an earlier or a newer kapi is not read, and the message shows the file:

- **`vault/batches/…` from an earlier kapi:** run `kapi extract` again. Files from the old
  extract no longer merge.
- **`vault/redaction.json` from an earlier kapi:** move the file to another place and run
  the command again. Keep the moved file, because it has the only copy of the originals of
  recorded edits.
- **Any vault from a newer kapi:** upgrade kapi.

In a format without inline codes, such as PO, the translator sees `[REDACTED:Person]`, and
`kapi merge` restores the value by that text. `kapi merge --no-restore` keeps the
placeholders in the result.

## Packages {#redacted-kpz-packages}

With redaction on, or with `--redact-rules`, `kapi extract` writes a `.kpz` package with
placeholders in place of the values, in the source files as well as in the content memory
and the terms it includes. The vault is never in the package.

- Add `--with-source` if the receiver runs `kapi exec` on the package. Without the source,
  a tool has no text to work on.
- Run `kapi merge` where the vault is. If the vault is missing or belongs to another
  package, the merge stops before it writes a file.
- If a translation still has a placeholder after the restore, the merge stops and shows the
  file and the text.
- kapi never replaces a vault beside a package. Merge the earlier package and remove its
  vault first, or write to another name.
- If a value remains in the markup of a file, in a translation or in its path, kapi
  writes no package and shows the file.

A package can contain files of several collections. In a project with a `redaction:` on a
collection or an item, `kapi exec` therefore runs a tool that calls a model only on a
package that this project wrote with `kapi extract --format kpz`. A built-in flow applies
every rule of the project to the whole package.

## Related {#related}

- [Redaction](/framework/redaction): turn it on and use it.
- [Flows](/framework/flows): put `redact` and `unredact` into a flow.
- [Extract and merge](/kapi/bilingual-workflow): work with a translator.
- [Redaction and clearance](/contribute/architecture/context/redaction): the design.
