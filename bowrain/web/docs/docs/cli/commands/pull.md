---
title: pull
sidebar_position: 4
---

# kapi pull

Bring the team's work into your checkout: the results of server runs and
review, the workspace's governed terms, and the recipe changes a person
approved. `kapi pull` only moves content and drafts nothing. A teammate in the
browser or in Kapi Desktop sees the same results on the server.

## Usage {#usage}

```bash
kapi pull [flags]
```

## Examples {#examples}

```bash
# Pull everything that changed on the server
kapi pull

# Pull only French results
kapi pull --locale fr

# Pull several locales
kapi pull --locale fr --locale de

# Show what would be pulled without changing files
kapi pull --dry-run

# Re-download everything, unchanged blocks included
kapi pull --force

# Refresh only the workspace's governed terms into the local terms store
kapi pull --concepts

# Pull the translations a release tag holds
kapi pull --at v2.4.0

# Pull the latest published bundle, without the server
KAPI_BUNDLE_BASE=https://cdn.bowrain.cloud/content/<workspace id>/<project id> \
  kapi pull --bundle latest

# Write only the files of two collections
kapi pull --collection docs --collection app

# Example output:
# Pulled 12 blocks for 2 locales
# Updated 4 file(s)
```

## Options {#options}

| Flag         | Description                                                                 | Default |
| ------------ | --------------------------------------------------------------------------- | ------- |
| `--locale`   | Target locales to pull (repeatable)                                         | all     |
| `--force`    | Re-download everything, ignoring what the tree already contains             | `false` |
| `--dry-run`  | Show what would be pulled without changing files                            | `false` |
| `--stream`   | Stream to pull from (default: auto-detected from git/CI)                    | `$auto` |
| `--concepts` | Sync only the workspace terms (concepts + relations) into the local terms store; no content transport, no automations | `false` |
| `--fail-on-unwritten` | Exit `1` when a translation could not be written, or when the server could not be reached and no last known translations were recorded | `false` |
| `--last-known` | File the last known translations are kept in, for a build to cache | the checkout's sync state |
| `--at`       | Release tag to pull the translations of, as they stood when it was made | the live translations |
| `--bundle`   | Published bundle to pull, read without the server: `latest` (under `$KAPI_BUNDLE_BASE`), the project's delivery root URL, or the URL or path of a pointer or manifest | none |
| `--collection` | Recipe collection whose files to write (repeatable). The checkout's position in the stream stays where it was | all |

## What pull writes {#what-pull-writes}

A pull reads the server's tree and the changes since the ref the client last
committed or pulled (the protocol is described once, on
[`kapi push`](/cli/commands/push)), and writes several things into the tree:

- **Project context**, first. Pull reads the rules, suggestions and decisions
  other members shared, and stores them in your workspace. When the rules
  changed, it rewrites the project's rules files (`.kapi/rules.md` and the
  files in `.claude/rules/`) and lists each file it wrote. A change you made
  to one of these files by hand is replaced. When the rules did not change,
  pull leaves the files alone.
- **Recipe changes.** A change made on the server to a value the recipe owns
  waits as a pending recipe change. Pull writes it into `kapi.yaml` and marks
  it settled on the server:
  - an axis a [context scan](/server/context-scan) proposed and a person
    approved, as `defaults.coordinates.<axis>`;
  - the project's target languages, changed in the web or through the MCP
    `update_project` tool, as `defaults.target_languages`;
  - the converge policy, changed in the project settings, as
    `server.converge`.

  A value the recipe already contains counts as applied. An axis or a
  collection channel that differs from what the recipe already says is
  reported as a conflict for you to resolve. You review recipe changes in git,
  so a failure here never fails the pull.
- **Content.** Targets produced by runs and promoted by review are written to
  the target files that the recipe's `collections:` list, with the format's own
  writer.
  A file whose targets did not change is left untouched. A target file an
  earlier pull wrote and that is gone from the checkout, for example after a
  clean build, is written again: the pull reads every translation of its
  languages from the server and says which file it is writing again.
  Every other existing target file of the recipe's target and frozen
  languages is written again from its current source, with the translations
  it holds. A value outside the translated text that changed in the source,
  such as a key the recipe does not translate, reaches the target this way. A
  file that already matches is left untouched. The pull keeps no translation
  in the project store, so `kapi merge` in this checkout writes nothing and
  says so.
- **Decisions.** Review decisions made on the server are recorded in the
  project's decision ledger, where they take effect at once and every checkout
  of the project reads them. The pull writes no file.
- **Governed terms.** When the project is claimed into a workspace, pull
  snapshots the workspace's concepts and their relations into the project's
  terms store and records a baseline, so a later
  [`kapi push`](/cli/commands/push) can diff local terms edits against it and
  [`kapi check --ship`](/cli/use-cases/brand-terminology-ci) gates offline
  against the same governed terms.

Pull also reports what it did not apply:

- **Skipped items.** Pull skips an item the server still sends when its source
  file is not in this checkout. It prints one line per collection, with the
  number of items and languages and the reason. Either no file in the checkout
  matches the collection's pattern, as for files a build generates and this
  checkout did not, or other files under the pattern are here and this one is
  gone. `--json` lists each item under `skipped`.
- **Blocks without a file.** A block the server sends with an empty item name,
  or with one that points outside the project, has no file to write to. Pull
  skips it, prints how many it skipped with the first block ids, and moves
  past it, so the next pull continues from there.
- **Governance divergence.** Pull reports the collections the server stores and
  the governance settings it has for them. For a collection this recipe
  declares, the setting in `kapi.yaml` wins. Pull reports a point, channel or
  voice that differs on the server, and you resolve it in git.
- **Unwritten translations.** A translation that your checkout cannot write to
  its file is skipped. The recipe may keep its block out of translation, or the
  file's format may have no place for the change. Pull writes every other
  translation, in the same file and in every other file. It lists each
  unwritten one with its file, block, language and the reason, and exits `0`.
- **Held translations.** A translation that is unsound against its source is
  held back and not written. See [Held translations](#held-translations).

## Pulling some collections {#pulling-some-collections}

`--collection` limits the pull to the files of the collections you name, and
an unknown name fails the pull with the list of declared ones. The pull still
reads every change the server has since your last pull, so the checkout's
position in the stream stays where it was: a later pull without
`--collection` writes the other collections' files. Decisions, governed terms
and the project context are pulled as usual.

## Held translations {#held-translations}

Pull checks each translation against its source before it writes it. A build
ships what pull writes with no person reading it first, so a translation is
held back when it:

- drops or adds an inline code, or the plural or select its source chooses by;
- drops or adds a placeholder such as `{path}` or `%s`;
- drops or adds a tag, a link, or a template action such as `{{.Link}}`;
- no longer parses as an ICU message when its source is one;
- was made from a source other than the one your checkout holds.

Pull takes only the translated text from the server. Each inline code it
writes is your source's own, so a code whose data differs from the source's,
such as a link with another `href`, is held. Markup in the text is held
unless the source's text holds the same tag, comment or template action. A tag
may differ only in its `alt`, `title`, `aria-label` or `placeholder` value.

A translation may open a plural on an argument that its source holds as a
plain placeholder, as the editor's **Make plural** does. A plural may write
only the forms its language uses, plus `other`: a Japanese plural that writes
`other` alone is written.

A held translation is not written, so its block keeps what the file held. In
a file no earlier pull wrote, that is the source, and the product shows the
source for that string. Pull lists each held translation with its file, block,
language, the rule it failed and the reason:

```text
1 translation was held back: each is unsound against its source, so its block keeps what the file held (its source, in a file no pull wrote before):
  msgs/nb.json (nb), block saved: placeholders: Placeholder {path} is missing from the nb target (source 1×, target 0×)
```

`kapi pull --json` prints the same list under `held`, one object per
translation with `file`, `block`, `language`, `rule` and `reason`. Pull stores
each held translation and tries it again on every later pull of its language,
until the server sends a sound one.

A held translation never makes pull exit non-zero, `--fail-on-unwritten`
included. The language lags for that one string, which is ordinary pending
work.

## When the server cannot be reached {#when-the-server-cannot-be-reached}

A build pulls translations when it builds, and never fails because the server
is down. When pull cannot reach the server, or the server answers with an
error of its own (a `5xx` status), it falls back:

1. **Last known.** Every pull that reaches the server records the
   translations it brought. A pull that cannot reach it writes those, through
   the same checks.
2. **Source.** With nothing recorded, pull writes nothing, and every file
   keeps what it held.

A refusal is not an outage: an expired sign-in or a project that does not
exist still fails the pull.

Pull says which level it wrote, and `kapi pull --json` names it under
`level`, with the reason under `level_reason`. The level is `live` for the
server's translations, `pinned` for a release tag's, `bundle` for a published
bundle's, and `last-known` or `source` for a pull that fell back:

```text
Wrote the last known translations: the server could not be reached (...); wrote the translations of the last pull that reached it, at 2026-12-13T22:10:04Z
```

When the project's context cannot be read, pull says so and continues with the
context your machine read last. `kapi pull --json` gives the reason under
`context.not_read`.

A pull that falls back moves nothing your checkout holds about the server, and
pulls no governed terms. The next pull that reaches the server continues where
the last one stopped.

The last known translations are kept in your checkout's sync state, one file
per stream, so each branch falls back to its own. A file records the server,
project and stream it came from. Pull ignores a file recorded for another
one, and replaces it on the next pull that reaches the server. A CI runner
starts empty, so name a file with `--last-known` and cache it between runs:

```bash
kapi pull --last-known .cache/kapi/last-known.json.gz
```

## Release tags and published bundles {#release-tags-and-published-bundles}

Two options read a fixed set of translations instead of the stream's live ones.
Neither moves what your checkout holds about the stream, so the next ordinary
pull continues where the last one stopped.

- **`--at <tag>`** pulls the translations a release tag holds. Tag a release
  with `kapi stream tag <name>` when you cut it: the server keeps a copy of the
  stream's translations as they stand, and a later build of that release pulls
  the same translations however the stream moves on. A tag the server does not
  know fails the pull.
- **`--bundle`** pulls the translations Bowrain published for a public project
  (see [Content delivery](/server/content-delivery)). It reads the delivery
  address and never the server, so it needs no sign-in. `latest` reads the
  stream's newest publication under the root `KAPI_BUNDLE_BASE` names. Each
  object is checked against its digest. A bundle that was never published, was
  taken down or cannot be reached falls back like an unreachable server: to
  the last bundle the checkout read, then to the source. A bundle published for
  another project, or one whose content does not match its digest, fails the
  pull.

`--at` and `--bundle` name two different sets of translations, so a pull takes
one or the other. Both write through the same checks and writers as any other
pull.

## Unwritten translations {#unwritten-translations}

Pull stores each unwritten translation in the checkout's state and moves on, so
the server sends nothing twice. Every later pull of that language tries the
stored translations again. A translation is removed from the list when it is
written, or when the server sends a newer translation of the same block.
`kapi pull --force` reads everything from the server again and stores none.

```text
pulled 12 blocks across 1 locales; wrote 3 files
1 translation was not written. Every other translation was written, and the next pull tries these again:
  site/nb.json (nb), block title: unsupported: site/en.json marks block title as content an edit does not change, such as code
```

[`kapi up --json`](/cli/commands/up) includes the same list in its `result`
record, under `unwritten`: one object per translation, with `file`, `block`,
`language` and `reason`.

A file is written only when its writer accepts every new translation of it.
When the writer rejects every one, the file stays as it was. A file no earlier
pull wrote then does not exist, so the list also includes each other translation
it would contain, with the reason that the file was not written. Those are
written with the file once the rejected translation can be, and only the
rejected one is stored.

A stored translation whose block was not stored with it cannot be tried again.
The next pull lists it once more with that reason, and stops storing it.

A file that cannot be written at all still fails the pull: a format no
installed plugin reads, or a path the checkout cannot write. Nothing is kept
for it, and the next pull is sent the same changes again.

## Exit codes {#exit-codes}

- `0`: success (changes pulled or already up to date), unwritten and held
  translations reported
- `1`: error (auth failed, a file that cannot be written,
  and so on)
- `--fail-on-unwritten` moves a pull that could not write a translation into
  `1`, for a pipeline that would rather stop than deliver the rest. A held
  translation does not count, and neither does a pull that fell back to the
  last known translations. A pull that fell back to the source does

## Related commands {#related-commands}

- [`kapi push`](/cli/commands/push): the protocol, and what a push declares
- [`kapi status`](/cli/commands/status): coverage, ship standing, and what is pending
- [`kapi diff`](/cli/commands/diff): the changed blocks, per file
- [`kapi up`](/cli/commands/up): push, run on the server, pull

## When to use {#when-to-use}

Pull from Bowrain Server to:

- **Fetch results** of runs and review completed by teammates
- **Take an approved axis** into the recipe, for review in git
- **Sync governed terms**, so `kapi check --ship` gates offline
- **Update source content** that entered Bowrain through another connector

Source content can also come from a server-side connector: a content platform,
a design tool or a git host. `kapi pull` brings those changes down, so the
checkout mirrors content that entered Bowrain elsewhere.
