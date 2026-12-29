---
id: metadata-i18n
sidebar_position: 7
title: "Metadata in other languages"
description: "The English literal is the lookup key. JSON generated from the Go registries is the extraction source. A committed JSON catalog is the review surface, and the build compiles it to an embedded MO. Translation happens in one pass where metadata leaves the process."
keywords: [neokapi, architecture decision, metadata, translated interface, gettext, MO catalog, locale resolution, tool schema]
---

import { CycleDiagram } from "@neokapi/docs-shared";

# Metadata in other languages

## Translated surfaces {#the-surface}

kapi's frontends are translated through the ordinary content pipeline. The
pipeline extracts the translatable blocks from source, runs them through the
loop, and compiles per-locale runtime catalogs. The Go backends behind those
frontends also emit their own text. This includes a tool's, format's or
plugin's display name and description, a parameter's title and description,
enum labels and descriptions, and group labels. The CLI emits text too, in
command help and in the fixed chrome of its table output.

If this backend text stayed in English, half of every screen would be English
beside a translated frontend. So the same pipeline covers three surfaces:

| Surface | Source of truth | Scope prefix |
| --- | --- | --- |
| tool and format metadata | Go registry structs | `tools.` / `formats.` |
| a plugin's own texts | the plugin's `manifest.json` | `plugins.` / `formats.` / `cli.commands.` |
| command help (short, long, examples) | the cobra command tree | `cli.commands.` |
| output chrome (table headers, fixed messages) | a string table in the output package | `cli.output.` |

All other text stays in English by design. Ad-hoc error strings are outside
the translated surface.

The same catalogs also translate the reference pages of the documentation
site. The generator writes the dataset behind `/tools`, `/formats`,
`/commands` and `/models` in English from the registries. Beside it, it writes
one variant for each locale that has a catalog. In each variant, the tool and
format names and descriptions, the command help and the model notes are looked
up under the same scopes. The authored dossiers are overlaid from their
translations. A string that the catalog lacks stays in English. When the site
builds for a locale, it swaps in that locale's variant. The reference
therefore appears in a locale as soon as the loop has written a catalog for
it, without a second extraction of the same prose.

## Four sequenced decisions {#four-sequenced-decisions}

### English text as the lookup key {#the-english-text-is-the-lookup-key}

Registry structs keep their English literals. Translation is a read-side
projection keyed by `(scope, source)`. The scope separates entries that would
otherwise collide, and the source *is* the English text. The frontend uses the
same convention. A translator therefore sees one kind of source artefact
across the whole stack, instead of a message id on one side and a sentence on
the other.

`Scope` is the dot-separated full key path of the value in the canonical
document: `tools.translate.displayName`,
`tools.translate.properties.provider.title`,
`cli.commands.kapi.extract.short`. Homonyms stay separate. "Description" in
many tools gives many entries, one per tool. An enum value's description
resolves under its own container, `<base>.enumDescriptions.<value>`, so the
sentence beside an enum label is translated as well as the label.

The first path segment of a command scope is always `kapi`, whatever the root
command is called. A catalog therefore stays valid for every binary built on
the shared CLI base.

### JSON as the extraction source {#json-is-the-extraction-source}

The JSON format supports regex-matched key extraction and full-key-path block
names. It round-trips through the tools the framework ships
([the format system](../engine/format-system.md)). Plugins already store their
metadata on disk as a manifest plus schema files, so the JSON reader reads
them directly.

Builtins keep their metadata in Go structs, not on disk, so generators fill
the gap. One generator emits an object-keyed metadata document from the
in-process registries. Another rebuilds the full command set from the
exported command factories and emits one entry per translatable help string.
Both outputs are committed, and a CI clean-diff check confirms they are up to
date.

The generated documents are **object-keyed** (`tools.<id>`, `formats.<id>`,
`cli.commands.<path>`) instead of array-keyed. The block names that the JSON
reader derives therefore stay stable when a tool or a command is added or
removed.

### JSON as the committed catalog and MO as the runtime format {#json-is-the-committed-catalog-mo-is-the-runtime-format}

The gettext MO format suits the runtime. It is a binary indexed catalog. Its
message-context field maps directly onto the `(scope, source)` lookup, and a
mature pure-Go loader exists for it. But a compiled catalog is build output,
and nobody can read the diff of a binary file in version control.

So the repository stores the **translated catalog as JSON in the shape of its
source document**. The loop writes this file, and reviewers read it. Before
anything that embeds a catalog compiles, a build-time compiler turns each JSON
catalog into an MO file beside it.

<CycleDiagram
  steps={[
    { label: "Go registries", sub: "English literals" },
    { label: "generated JSON", sub: "committed, CI-gated" },
    { label: "the loop", sub: "per-locale catalog JSON" },
    { label: "compiled MO", sub: "gitignored build output" },
    { label: "embedded catalog", sub: "//go:embed" },
  ]}
  caption="The two readable artefacts are committed. Every build derives the binary catalog from them."
/>

The compiler reads its extraction configuration from `kapi.yaml` instead of
repeating it. The message context it writes is therefore *by construction*
the same key path the catalog JSON uses, and the same scope the runtime uses
for lookup. The compiler pairs source and translation by that key path. The
message id is the English source, and the message string is the translation.
The compiler leaves out a string that the locale has not translated, or has
copied verbatim. The runtime then returns the source, which is the expected
result of target-language drift.

Compilation is a build prerequisite. A build that skips it fails, so it cannot
silently ship English.
[The metadata catalogs note](/contribute/implementation/multilingual/metadata-catalogs#catalog-compiler)
describes how the compiler runs in the build.

### Translation at the boundary {#translate-at-the-boundary}

Translation happens in one pass, where metadata leaves the process. This keeps
translation in one place, and tool constructors contain no lookups. Tool and
format metadata both serialize as the same component-schema type, so one pass
over that type covers both. At startup, one walk of the command tree
translates the command help. Output chrome goes through the output package's
own table lookup.

Two details of that walk matter. The walk leaves a command untouched if its
name contains a path separator, because the separator would corrupt the
scope. And if a multi-line help string comes back from translation without
line breaks, the walk rejects it and uses the English source. The content
memory's plain-text path normalizes whitespace. A leveraged catalog can
therefore contain a long help text collapsed into one unreadable paragraph.
Using the source in that case follows the same rule as leaving an
untranslated string out of the catalog.

## Runtime lookup {#runtime-lookup}

At startup, kapi builds the translator from the first locale that resolves.
The order is: the `--lang` flag, then `KAPI_LANG`, then the language in the
user's config, then `LC_ALL`, `LC_MESSAGES` and `LANG`. The fallback is
English. Every value, whatever its source, passes through the one
canonicalization the framework applies at every ingress
(`core/locale.Canonical`). So `en_US.UTF-8` becomes `en-US`, `fr_CA@euro`
becomes `fr-CA`, and `--lang nb_NO` becomes `nb-NO`. `C` and `POSIX` are not
locales. They fall back to the English source and are not rejected, because a
catalog lookup is the wrong place to reject a bad locale.

English needs no catalog, because the message ids *are* the English source.
The comparison uses the minimal form, so `en-US` also skips the lookup. A
distinct locale such as `en-GB` still gets a lookup.

Catalog lookup follows the locale's fallback chain: the exact tag, then the
CLDR-minimal form, then the bare language. A config that still sets `nb-NO`,
or a `LANG` of `nb_NO.UTF-8`, therefore finds the `nb` catalog and does not
silently fall back to English.

Catalogs merge. The framework's builtin catalog is embedded in the framework
module, and the CLI's catalog is embedded in the CLI module. Their scopes do
not overlap, so their order does not matter. The catalogs of the installed
plugins come last. A miss in every catalog falls back to the English source.

## Plugin catalogs {#plugin-catalogs}

A plugin archive can include an optional `i18n/` directory beside its schemas,
with one MO file per locale:

```
plugin-dir/
├── manifest.json
├── schemas/
└── i18n/
    ├── fr.mo
    └── ja.mo
```

kapi reads the catalogs of every plugin it uses when it builds the translator,
and Kapi Desktop reads them again when a plugin is installed, updated or
removed. The lookup is the same as for kapi's own texts: the locale's fallback
chain, then the key path and the English source together.

A plugin's catalog adds translations and never replaces one that kapi ships,
because kapi's own catalogs are searched first. A plugin without a catalog for
the locale keeps its English texts, silently. A file that is not a compiled
catalog is left out, and kapi prints a warning with its path.
[The plugin guide](/contribute/plugins#translations) lists the keys.

## Consequences {#consequences}

- **One authoring workflow across the stack.** Frontend and backend ship
  catalogs with the same English-source convention. A translator sees one
  kind of source artefact, whether the string comes from a React component or
  a Go struct.
- **Adding a locale takes a loop run and a commit.** It needs no tool
  registration changes and no schema edits.
- **The English source in the registry structs stays the authority.**
  Translation only adds. A missing translation falls back to the English
  source, never to a placeholder or an error.
- **The CLI surface grows very little.** It gains one persistent flag and no
  new subcommands.

## Scope boundaries {#scope-boundaries}

Two paths are outside the translated surface on purpose: placeholder runs in
compiled catalogs, and the desktop backend's raw schema accessor.
[The metadata catalogs note](/contribute/implementation/multilingual/metadata-catalogs#scope-boundaries)
gives the reasons.

## Related {#related}

- [The format system](../engine/format-system.md): the JSON reader that extracts and the MO writer that compiles
- [The tool system](../engine/tool-system.md): the component-schema surface that is translated
- [The plugin system](../engine/plugin-system.md): the plugin manifest and how kapi finds a plugin
- [The kapi CLI](../surfaces/kapi-cli.md): the `--lang` flag, where the translator is installed, and the locale canonicalization every ingress shares
- [Kapi Desktop](../surfaces/kapi-desktop.md): the frontend this design matches
- [The i18n runtime](../surfaces/i18n-runtime.md): the runtime catalogs the frontend half compiles to

## Implementation notes {#implementation-notes}

- [Metadata catalogs: compiler and scope](../../implementation/multilingual/metadata-catalogs.md): how the catalog compiler runs, and what stays untranslated
