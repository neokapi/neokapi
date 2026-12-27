---
sidebar_position: 18
title: Redaction
description: Redaction replaces sensitive spans (people, product names, internal roles, secrets) with protected placeholders before external translation, then restores the originals afterward.
keywords: [redaction, sensitive content, privacy, placeholders, translation, data protection]
---

import { PipelineDiagram, RedactionDiagram } from "@neokapi/docs-shared";

# Redaction

Redaction replaces sensitive content (people, unreleased product names,
internal roles, secrets) with protected placeholders before a document is
sent for AI translation or handed to an external translator, then restores the
originals once the translation comes back. The originals are kept in a vault on
your machine. [What redaction doesn't cover](#what-redaction-does-not-cover)
lists the ways content is read without it.

<RedactionDiagram
  original="Email Sarah Chen the Project Halcyon launch date."
  redact={[
    { text: "Sarah Chen", label: "<x id=p1/>" },
    "Project Halcyon",
  ]}
  translated="Envoyez à Sarah Chen la date de lancement de Project Halcyon."
  notes={["", "what the model receives: opaque tokens", "originals restored locally"]}
/>

For the architecture and design decisions behind this, see
[Content Redaction](/contribute/architecture/context/redaction).

In the CLI, `redact` and `unredact` are pipeline steps. They run in four places:

- the built-in `secure-translate` flow runs redact, translate, unredact
  (`kapi run secure-translate`), with the rules of your project;
- a project flow can place the same steps around its own pipeline;
- `kapi extract --redact` protects a translator hand-off;
- in a project that declares a redaction policy, `kapi exec <tool>` puts the
  two steps around a tool that calls a model, for each file under the policy
  that covers it (see [Redaction in `kapi.yaml`](#recipe-configuration)).

Under `kapi exec`, the steps apply the policy's rules to every block the tool
reads, blocks marked not translatable included, to each translation beside the
source, plural forms included, and to everything the tool sends with them (see
[What the policy covers](#what-the-policy-covers)). A policy that detects
entities stops the run, because no step ahead of the tool finds them. A tool
with no declared contract does not run under the policy, because kapi cannot
determine whether it calls a model. See [Understanding the CLI
layers](/kapi/direct-execution-layer) for the flow and
single-tool surfaces.

`kapi exec redact` applies your project's rules, together with the rules file you
give with `--rules-path`. With neither, it stops and writes nothing. It finds no
names by itself: with `--entity-types` or `--detectors entities` it stops when the
file has no entity marks. The flow `redact-pii` finds and withholds names. When your
project has rules, the flow applies them first. It then sends the text to the
model you name, so name one on your machine when the other names may not leave it:

```bash
kapi run redact-pii -i docs/launch.md --target-lang fr --provider ollama --model <model>
```

The policy also covers `external-command`, because the program it runs may
send what it reads anywhere. The program reads each withheld value as its
placeholder, and kapi puts the original back into the program's output. This
holds for `kapi exec external-command` and for a flow, which needs a `redact`
step ahead of the tool. When the output drops, alters, repeats or adds a
placeholder, the block's content is left unchanged and the run reports a failing
finding with the block and the placeholder, and `kapi exec` and `kapi up` exit 3.

## What the policy covers {#what-the-policy-covers}

Under a declared policy, the policy's rules apply to every piece of the
project included in a request to a model:

- the blocks the tool reads, blocks marked not translatable included, each
  translation beside the source, and every plural form;
- the blocks before and after a block, sent to show where it sits;
- the block's key in its document. A Markdown block takes its key from the
  headings above it, so under a policy kapi sends its position (`h#2/p`)
  instead;
- the block's previous version and its approved translation, read from the
  content memory;
- the term rules: each term, its replacement, and the do-not-translate terms;
- the voice profile: its guidance, style, patterns and examples;
- the instruction, from `--instruction` or `kapi.yaml`;
- the review feedback on a rejected block: each rejected draft and the
  reviewer's note;
- the domain named for term extraction and voice inference;
- the text an MCP tool call passes, and the translation passed beside it.

This holds for `kapi exec`, for each step of a flow that runs after its
`redact` step (`kapi run`, `kapi up`), for the MCP tools, for **Deeper
look with AI**, and for the AI actions in Kapi Desktop's review (Fix with AI,
Retranslate, Explain and the AI pre-review). A value withheld from a block
reads as the same placeholder wherever it appears in the request. A value that
appears only beside the block, in a term rule say, gets a placeholder of its
own, and kapi restores it when the model copies it into a translation. A tool
that reads text alone, such as term extraction, review or voice inference,
reads each withheld value as its visible placeholder (`[REDACTED:Person]`).

Entity detection reads the current text of the blocks and no other part of a request.
With the `entities` detector, kapi therefore leaves out what can name a person nobody
looked for:

- the block's previous version and its approved translation;
- the wording of a rejected draft and the reviewer's note. The reasons the reviewer
  picked are sent;
- the block's key;
- an instruction typed with `--instruction`. kapi stops such a run before the first
  request. Write the instruction in `kapi.yaml` instead.

The voice profile, the term rules and an instruction in `kapi.yaml` are your
project's own rules, so kapi sends them. A person named there is redacted when a
rule matches them, or when a block of the same request withholds the same text.

Entity detection reads your originals and not their translations. A name can stand
in a translation only, or be spelled another way there. With the `entities` detector,
kapi therefore stops a flow that sends translations, before the first request:
one with a `review` step, a `qa` step with `mode: ai`, or an `external-command` step
that reads translations. To run it, set `detectors: [rules]`, take the step out, or set
`apply_target: false` on the command. With rules alone these steps run, and a rule
reads each translation too.

`kapi voice check --ai` applies the policy of the file it reads, or
`defaults.redaction` for text given inline. `kapi terms expand` applies the
rules of `defaults.redaction` to the terms it sends, and writes no forms for
a term the policy withholds.

The rules cover text only, so they do not apply to the image crop or speech clip
`media-refine` sends. A machine-translation engine from a plugin reads
the redacted block, each withheld value as a placeholder element it keeps in
place, and nothing else from the project.

### How a rule finds a value {#how-a-rule-finds-a-value}

A `term:` rule finds the text you give it. In your content, in a request and in an
extracted file, kapi also finds that text when it is written:

- over two lines, with a no-break space or with several spaces;
- with a soft hyphen inside, or another character that shows nothing;
- with an accented letter as one character or as two, with a curly apostrophe,
  or with a no-break hyphen;
- with formatting inside, as in `Project **Halcyon**` or
  `Project <b>Halcyon</b>`;
- with character references or escapes, as in `AT&amp;T`,
  `Project&nbsp;Halcyon` and `Project\u00a0Halcyon`;
- as a key, a path or an address, as in `project-halcyon`, `project_halcyon` and
  `project%20halcyon`. These are often in lower case, so give the rule the
  `ignorecase` flag.

The placeholder replaces all of it, and restoring it gives back the text of the
file. With the `wholeword` flag, a term is found only as a word of its own. A sign
such as ™ ends a word, and so does a character that shows nothing.

When two rules find values that overlap, such as `Dr Jane` and `Jane Roe` in
`Dr Jane Roe`, one placeholder covers both. It has the category of the value that
starts first.

Before a request or an extract leaves, kapi also looks for each name it has
withheld inside longer words, `Halcyons` for `Halcyon`, whatever the flag. In a
request the name gets a placeholder there. An extract leaves such a text out,
and a warning lists it.

A `pattern:` rule is a regular expression and is matched exactly: a space in it
matches one plain space. Write `\s+` where the value can stand over two lines, as
in `Halcyon\s+[0-9]+`. To cover a no-break space as well, write
`Halcyon[\s\x{a0}]+[0-9]+`. kapi reads formatting, escapes and addresses for a
pattern as it does for a term, and also matches it without the characters that
show nothing.

Another spelling, an inflected form or a translation of a name needs a rule of
its own. So does a name with look-alike letters from another alphabet, and a term
with a sign inside it, such as `Halcyon™ Labs` for `Halcyon Labs`.

With the `entities` detector, the wording of a new translation can differ more from
the version before, because the model sees neither that version nor a reviewer's
note.

### Texts kapi leaves out {#texts-kapi-leaves-out}

Before a request goes to a model or a machine-translation engine, kapi searches
the finished request again. If it still finds a value, it sends nothing for that
text. The text gets no draft, the others go on, and the run prints its file and
its number there:

```text
warning: no draft for docs/launch.md, text 4: the request still holds a value a redaction rule withholds, so kapi did not send it
```

With the `entities` detector, `entity-extract` can return a name the text
doesn't write that way, `John Roe` for `J. Roe`. kapi then has no words to
withhold, so it withholds the whole text and prints the same warning.

`entity-extract` can also return a name that is partly withheld already,
`[REDACTED:Person] Roe`. kapi then withholds the rest too, unless it is an ending
such as the `’s` in `[REDACTED:Person]’s`.

A text that `entity-extract` didn't look at is also withheld whole, because it
may contain a name. This happens when the recognizer fails, or when the model
returns nothing for the text. The run also prints how many texts that was:

```text
warning: entity-extract did not look for names in 2 texts: the model gave no answer for them
```

A check that calls a model (`kapi voice check --ai`, a quality check, a review)
stops with that message, because a check that skips a text would report it as
fine.

### Turning a rule on or off {#turning-a-rule-on-or-off}

A changed policy doesn't make kapi translate finished texts again. A project that
is up to date stays up to date. While a policy is enabled, kapi doesn't reuse a
stored draft: a run that drafts anything also sends the model, once more, the
texts of the project whose translation is a draft nobody has approved.

## What redaction doesn't cover {#what-redaction-does-not-cover}

- **A server.** kapi can't keep a withheld value out of everything a push
  sends yet, so it sends nothing. While a `redaction:` in `kapi.yaml` is
  enabled, `kapi push`, `kapi push --dry-run`, `kapi context sync`, and
  `kapi up` in a project connected to a server stop before the first request.
  See [Redaction and a connected project](#redaction-and-a-connected-project).
- **An agent that reads your files.** An agent with access to the project's
  files reads the originals in them. kapi's MCP tools for reading and editing
  content (`read_blocks`, `context_search` and the others) return the originals
  too. The policy applies to what a kapi tool sends to a model, and not to what
  kapi returns to the agent that called it.
- **The files and the stores on your machine.** Your source files, the
  translations kapi writes, the content memory and the terms store contain the
  originals.

## How it stays local {#how-it-stays-local}

A redacted span becomes a **placeholder**, the same protected inline-code
primitive kapi uses for variables and tags, with a type like
`redaction:person`. The placeholder contains only a category and a stable token;
the original text is held in a local **vault** and is never written into the
content that leaves the machine.

For AI translation the protection is structural: kapi sends the model an opaque
token (`<x id="…"/>`) in place of each placeholder, so the model receives
neither the original text nor its visible label, then re-attaches the
placeholder by token when the translation returns. For external translation the
placeholder is sent in the bilingual file as ordinary protected markup while
the original↔token mapping stays behind in a gitignored sidecar.

## Detection {#detection}

Redaction finds sensitive spans with one or both detectors:

- **Rules** (default) are literal terms and regular expressions you declare.
  Fully offline and deterministic.
- **Entities** (opt-in) are named entities (people, organizations, products,
  locations, dates, …) recognized automatically and redacted by category. A fast
  local model keeps detection on the machine; a cloud model trades that for
  broader coverage during the detection step. The same detection feeds
  entity-generalized [content-memory](/framework/content-memory) reuse, so one
  annotation serves both.

  The `entity-extract` step selects the detector with `engine`: `llm` (the
  configured AI provider; the default), `ner` (an on-device model, with no
  provider call, no credentials and nothing leaving the machine), or `hybrid`
  (both, merged).
  With `engine: ner` the step has no remote-egress side effect, so the
  placement pass accepts it ahead of `redact` without qualification. The
  browser [Flow workspace lab](/framework/explorers/flow-workspace?c=redaction) runs this end to end with a GLiNER ONNX model loaded
  in the page.

  This detector works in a flow that runs `entity-extract` before `redact`. A
  command that runs no such step stops under a policy that lists `entities`:
  `kapi extract`, `kapi exec` with a tool that calls a provider, and the deeper
  look with AI.

  When your rules apply and `entity-extract` uses a cloud model, the flow needs
  a `redact` step ahead of it as well. Without that step kapi stops the flow,
  because the model would read the values your rules withhold:

  ```yaml
  steps:
    - tool: redact                 # the project's rules
    - tool: entity-extract
    - tool: redact                 # the names the model found
      config:
        detectors: [entities]
    - tool: translate
    - tool: unredact
  ```

Each match is assigned a category. The recommended categories are `person`,
`role`, `product`, `org`, `location`, and `custom`, but categories are
free-form, so use whatever the placeholder template should display.

## Rules file {#rules-file}

The term list is itself sensitive, so it is stored in a dedicated file outside the
committed `kapi.yaml`. Keep it gitignored:

```yaml
# redaction.yaml: bind it with defaults.redaction.rules, and gitignore it
version: v1
placeholder: "[REDACTED:{category}]"   # {category} and {n} are substituted
detectors: [rules]
rules:
  - term: "Sarah Chen"
    category: person
  - term: "Project Halcyon"            # unreleased codename
    category: product
  - pattern: "ACME-[A-Z]+-\\d+"        # regular expression: internal SKUs
    category: product
    flags: [ignorecase]                # also: wholeword (literal terms)
```

## Workflows {#workflows}

### In-process: secure-translate {#in-process-secure-translate}

The built-in `secure-translate` flow redacts, AI-translates against the
placeholders, and restores the originals, all in a single run, so the secret
is only ever in memory. It takes its rules from your project, so
[declare them in `kapi.yaml`](#recipe-configuration) first. Then run it in the
project:

```bash
kapi run secure-translate -i src/locales/en.json --target-lang fr
```

Without rules for the file, or outside a project, the flow stops before it sends
anything.

<PipelineDiagram
  stages={[
    { label: "reader", role: "io" },
    { label: "redact", sub: "placeholders + vault" },
    { label: "translate", sub: "receives tokens only", role: "translate" },
    { label: "unredact", sub: "restore originals" },
    { label: "writer", role: "io" },
  ]}
/>

`redact` is an ordinary [transformer step](/framework/flows#transformers): the framework
applier rewrites the source, replacing sensitive spans with placeholders and
vaulting the originals fail-closed, before the next step observes it. Because
redaction's edit plan is structured, run-anchored overlays attached upstream
(terms, entities) survive the rewrite by rebasing; only spans overlapping a
redacted span are dropped. The flow's placement pass keeps the ordering safe:
it rejects a `redact` placed after any step that sends source to a remote
service. `unredact` is an ordinary late step that restores the originals on
the way out. You can compose both into your own flows as ordered steps:

```yaml
steps:
  - tool: redact
  - tool: translate
  - tool: unredact
```

In a project, a `redact` step redacts each file under the policy `kapi.yaml`
declares for that file. A step with a `rules_path` or `rules` of its own applies
them together with the policy's rules. A step with no rules from either place, and
no entity detection, would withhold nothing, so kapi stops the flow.

### External: extract, translate, merge {#external-extract-translate-merge}

When a human translator or CAT tool does the translation, redact on the way out
and restore on the way back. `kapi extract --redact` emits a bilingual file
containing only placeholders and writes the originals to a local vault sidecar;
`kapi merge` restores them after the translator returns the file. The
translations a source file already holds are redacted with its texts.

```bash
# Emit redacted XLIFF: originals stay in vault/batches/<batch>.json, in the checkout's state directory
kapi extract --redact

# ... translator fills in targets, preserving the placeholders ...

# Restore the originals into the merged target
kapi merge -i out/app.json.en-to-fr.xliff
```

kapi searches each text as it writes it into the file, with its notes, its
context, and the links inside it. A text that still holds a value is left out,
and a warning shows its number in the file, also when `kapi extract` reuses an
earlier extract. `kapi extract --json` lists every such text under `left_out`. The
merge leaves the text as it is.
The path of the source file is written into every extract, so kapi writes no
extract of a file whose path holds a value.

A changed rule reaches the next `kapi extract`, which then writes every file the
rule covers again. kapi uses an earlier extract again only when the file is still
the one it wrote under the same rule. An extract somebody has translated in place
counts as that file, so the translations stay. If a value was typed into it,
kapi reports the file and leaves it as it is.

Pass `--redact-rules <path>` to point at a rules file directly, or enable
redaction in `kapi.yaml` (below) so plain `kapi extract` redacts. Use
`kapi merge --no-restore` to keep the placeholders in the merged output.

## Redaction in `kapi.yaml` {#recipe-configuration}

Declare redaction in `kapi.yaml`, and kapi applies it in `kapi exec`,
`kapi extract`, **Deeper look with AI** and the record kept of each edit. A
policy can be declared in three places:

- `defaults.redaction`, for every file of the project;
- `redaction:` on a collection, named or bare, for the files it holds;
- `redaction:` on a content item, for the files that item matches.

Each file is redacted under the most specific declaration that covers it: its
item's, else its collection's, else the defaults. That declaration replaces the
others for the file. Its fields are not merged with theirs, so a collection that
sets its own `rules` file is redacted with that file alone, and one that
needs the default rules as well lists them in its own rules file. A
`redaction:` at any of the three places that sets `rules`, `detectors` or
`placeholder` must set `enabled: true`, and `kapi.yaml` fails to load if it
does not; `enabled: false` alone turns redaction off for those files.

```yaml
defaults:
  source_language: en
  target_languages: [fr, de]
  redaction:
    enabled: true
    rules: redaction.yaml
    detectors: [rules]
    placeholder: "[REDACTED:{category}]"

collections:
  - name: legal
    redaction:              # replaces defaults.redaction for legal/
      enabled: true
      rules: legal-redaction.yaml
    content:
      - path: "legal/*.md"

  - path: "src/locales/*.json"
    format: json
    redaction:
      enabled: false        # no redaction for this entry
```

Content that sits in no file, such as the text an MCP tool call passes, is
redacted under `defaults.redaction`. A `.kpz` package holds files of every
collection, so in a project that declares a collection's or an item's policy,
`kapi exec` rejects a tool that calls a model over a package; run it on
the project's files instead. A redacted package (below) that
`kapi extract --format kpz` wrote in this project is the exception: its files
already hold placeholders, so the tool runs and reads them. A built-in flow with a
`redact` step, such as `secure-translate`, runs over a package and applies the
rules of every policy in `kapi.yaml` to all of it.

A flow places its own `redact` step, and
kapi rejects a flow that sends source to a remote provider without one.
A project flow runs over every file of the run, so it needs the step when any
declaration in `kapi.yaml` turns redaction on. A built-in flow run on one file
needs it when a policy covers that file. The flow behind `kapi translate` has no
`redact` step, so under a policy the command stops and prints the
`kapi run secure-translate` command to use instead. A project flow without the step
does run when its model is on your machine, and that model reads the text as it is.

### Redaction and a connected project {#redaction-and-a-connected-project}

A project whose `kapi.yaml` sets a server and enables a redaction policy sends
the server nothing. The commands that would send content or context stop before
the first request with an error that includes the policy:

- `kapi push`, with `--dry-run` and `--preview` too, and for named files no
  policy covers, because a push also carries the decisions and the context of
  the whole project;
- `kapi up`, with `--local` too, because it pushes the results when its loop
  ends;
- `kapi context sync`; with `--no-push` it reads what others shared and sends
  nothing.

The same holds in Kapi Desktop, for the MCP tools, and for a push an automation
runs. `kapi pull`, `kapi up --plan`, `kapi exec` and `kapi extract` work.

If the server may hold the values, set `enabled: false`, or remove the
`redaction:` block. If it may not, remove the `server:` block and work on your
machine: `kapi up` then runs its loop there.

## Where the originals live {#where-the-originals-live}

| Workflow | Vault |
| --- | --- |
| In-process (`secure-translate`, custom flows, `kapi exec`) | In memory on the block; removed after restore, and never written to output |
| External (`extract --redact` → `merge`) | `vault/batches/<batch-id>.json` in the checkout's state directory, in a directory kept out of version control and written private (`0700`, files `0600`) |
| Package from source files (`extract <files> -o work.kpz --redact-rules <file>` → `merge work.kpz`) | `work.kpz.vault` beside the package, written private (`0600`) |

The vault sits in the checkout's `vault/`, beside the checkout's `work/` and outside it.
Everything under `work/` rebuilds, so you can delete it; a withheld original
cannot be rebuilt. The vault is never committed and never synced
to a server, so the only copy is the one on your machine. `rm -rf "$(kapi state path)/work"`
stays safe at any time; deleting `.kapi/` wholesale strands any batch you have
out with a translator, because the merge that would restore the originals has
nothing left to read.

Restoration matches placeholders back to originals by token where the format
preserves inline structure (in-process pipelines and XLIFF), and by the unique
visible token text where the format flattens placeholders to plain text (such
as JSON). On `extract`, redaction runs before content-memory pre-fill, and a
translation from the content memory that holds a value is left out of the file.

A vault stores each original under the file it came from, the block, and the
placeholder's token. Block IDs and tokens repeat from file to file, so two files
that each withhold a different name have both names stored, and `kapi merge` gives each
file its own.

A vault written by an earlier kapi records no file, and kapi rejects it. The
message shows the vault file and what to run:

- For a batch vault under `vault/batches/` in the checkout's state directory, run `kapi extract` again. The
  new extraction writes a new vault with new files to translate, and a file
  returned from the old extraction no longer merges.
- For the project vault, `vault/redaction.json` in the checkout's state directory, move the file aside and
  run the command again. kapi writes a new vault from the content it reads. A
  recorded edit whose originals are in the old file keeps its placeholders, and
  the moved file is the only copy of those originals.

A vault written by a newer kapi is rejected too; upgrade kapi to read it.

A PO file has no inline codes, so `kapi extract --format po` writes each
withheld value as its visible placeholder (`[REDACTED:Person]`), and
`kapi merge` restores it by that text.

### Redacted `.kpz` packages {#redacted-kpz-packages}

Under a redaction policy, or with `--redact-rules`, `kapi extract --format kpz`
and `kapi extract <files> -o work.kpz` write a redacted package. Each source
file in it holds the visible placeholder (`[REDACTED:Person]`) wherever the
policy withholds a value: the skeleton, the raw source that `--with-source`
adds, and the content-memory matches and terms included in the package. A
match or a term in which the policy's rules find a value stays out of the
package. The package's manifest records that it is redacted and the ID of the
vault that restores it.

The vault is never included in the package:

- `kapi extract --format kpz` stores it in the project, at
  `vault/batches/<vault-id>.json` in the checkout's state directory, one vault for every package of the run.
- `kapi extract <files> -o work.kpz --redact-rules <file>` writes it beside the
  package, as `work.kpz.vault`. Extract never replaces a vault already at that
  path: merge the package it restores first and remove the vault, or extract to
  another name.

Whoever receives the package works on the placeholders. A receiver who runs
`kapi exec` on the package needs the source text in it, so extract it with
`--with-source`: a package that contains only skeletons gives a tool no text to
work on, and merges empty values. `kapi merge` restores each file's values,
in every plural form, from the vault whose ID the manifest records: in the
project for a project package, and beside the package for `merge work.kpz`.
When the vault is not there, or its ID differs, the merge stops before it
writes a file and reports the vault it looked for. Keep the placeholders intact
during translation: a translation that still holds a placeholder after the
restore stops the merge, and the error shows the file and the block.

`kapi exec` runs a tool over a redacted package on the placeholders and never
reads the vault, so the package contains placeholders until the merge. In
a project that declares a collection's or an item's policy, a tool that calls a
model runs over a package only when `kapi extract --format kpz` wrote the
package in this project, so its vault is among the project's batch vaults.

Extract rejects a file it cannot redact into a package: one in which the
policy's rules still find a value once the blocks are redacted (in its markup,
in a translation beside its text, or in a field kapi does not read as a block),
one whose path holds a value, and one whose block IDs change once the values are
withheld.

## Related {#related}

- [Content Redaction](/contribute/architecture/context/redaction): the design.
- [Flows](/framework/flows#transformers): transformer steps and the placement pass.
- [Bilingual workflow](/kapi/bilingual-workflow): extract and merge with a translator.
