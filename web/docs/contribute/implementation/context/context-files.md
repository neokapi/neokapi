---
sidebar_position: 14
title: "Context files"
description: How kapi reads .kapictx.yaml files, layers their slot facts and placements onto a governance point, and carries them to a server in the governance document.
architecture: ../../architecture/context/coordinates-and-governance.md
keywords: [context file, kapictx, slot facts, precedence, governance document, implementation note, neokapi]
---

# Context files

Implements [Coordinates and governance](../../architecture/context/coordinates-and-governance.md#context-files).

The user-facing schema is in the [context file reference](/reference/context-files).
This note covers how the files are read, how their facts layer onto a point,
and how a server resolves the same facts as the checkout.

## Schema {#schema}

[`ParseContextFile`](https://github.com/neokapi/neokapi/blob/main/core/project/contextfile.go)
decodes one file into a `ContextFile`:

```go
type ContextFile struct {
    Coordinates     map[string]string   `yaml:"coordinates,omitempty"`
    Channel         string              `yaml:"channel,omitempty"`
    constraint.Slot `yaml:",inline"`     // kind, max_chars, max_lines, note, translate
    Blocks          []ContextBlockEntry `yaml:"blocks,omitempty"`
}

type ContextBlockEntry struct {
    Keys            []string            `yaml:"keys,omitempty"`
    Signals         map[string]string   `yaml:"signals,omitempty"`
    Channel         string              `yaml:"channel,omitempty"`
    Coordinates     map[string]string   `yaml:"coordinates,omitempty"`
    constraint.Slot `yaml:",inline"`
}
```

Decoding rejects an unknown key. A `kapi.yaml` key that binds governance
(`voice`, `termstore`, `profiles`, `surface`, `allowance`, `redaction`) gets an
error with the instruction to bind it at a point in `kapi.yaml`. `channels:` and
`constraints:` get errors that show the context file's own form. A folder's file
(`.kapictx.yaml`) holding `blocks:` fails, because a key glob matches blocks of
one file.

`validateContextFiles` then checks each file against `kapi.yaml`: a
`channel:` must resolve to a declared `profile/channel`, a coordinate axis
must be one `kapi.yaml` declares (`DeclaredAxisNames`) other than `product`
and `channel`, the slot facts must validate (`Slot.Validate`), and a block
entry needs keys or signals and at least one fact or placement.

The parsed files are held on the project as `KapiProject.ContextFiles`,
keyed by project-relative path. The field carries `yaml:"-"`, so a `kapi.yaml`
cannot set it, and `json:"context_files"`, so the governance document
carries it.

## Discovery {#discovery}

`KapiProject.LoadContextFiles(fsys)` reads from an `fs.FS` rooted at the
project directory. For each content item it reads:

- the folder `.kapictx.yaml` files on the path from the root to the fixed prefix of
  the item's pattern (`src/locales/en/*.json` gives `.kapictx.yaml`,
  `src/.kapictx.yaml`, `src/locales/.kapictx.yaml` and
  `src/locales/en/.kapictx.yaml`);
- for a literal path, the file's own `<file>.kapictx.yaml`;
- for a glob, every context file in the folders a matching file can sit in.

`contentDirs` expands a pattern's braces (`ExpandBraces`, which stops at
`maxBraceExpansions` and leaves such a pattern to a walk from its fixed
prefix) and gives each alternative its fixed folder and a depth: the
number of folders below it a match can sit, or any number when the folders
hold a `**` (`*/*.yaml` walks the root and one level, `*.md` the root alone).
`contextWalks` drops a walk inside a deeper one. The walk skips hidden
folders, `node_modules`, folders the ignore rules match
(`ignore.ForProjectDir`) and folders an `exclude:` entry ending in `/**`
names, the same folders content resolution prunes.

The walk opens each folder from its parent's `os.Root` by its own name, lists
up to 16 folders at once, and keeps each folder's listing in a process-wide
cache keyed by the project directory and folder and checked against the
folder's modification time, so a later load lists only the folders that
changed. A folder a walk lists needs no separate read of its folder file
(`walkedBy`). `HoldContextDiscovery` goes further for one command: while a
hold is out, a load reuses the walks the first one made and reads only the
files. `RunCheck` and `RunStatus` hold it for their run, and a load after the
last release walks again. Loads that need only the project manifest's own declarations
(`recipeAxes`, the source language) pass `LoadOptions.SkipContextFiles`. The
terms-store lookup loads them, because a `.kapictx.yaml` with `channel:` can
place a file under a profile that binds a store of its own.

On this repository's own project manifest a cold discovery takes about 80 ms, once per
process. `kapi check` of three files takes about 0.1 s more than a build
without discovery, `kapi status` about 0.08 s more, and a whole-project
check the same time.

`LoadWithOptions`, `Edit`,
`EditDocument` and `host/venue/project.LoadRecipe` call `LoadContextFilesAt`,
which opens the directory with `os.OpenRoot` so a symbolic link cannot lead
the read out of the project.

At a git commit the same function reads an `fstest.MapFS` built from
`git ls-tree` and `git show` of the `.kapictx.yaml` files in that commit
(`contextFilesAt` in `host/governancepush.go`). A checkout's working tree and
a commit therefore produce the same governance document from the same files.

## Precedence {#precedence}

`contextChain(rel)` returns the files that describe the file at `rel`, from
the outermost folder to the file's own context file. `contextChainAt(point)`
returns no chain for a comments point, a profile point, or a point with no
path, because a comment fills no slot.

Each consumer walks the chain in that order:

| Fact | Where it is layered | Rule |
| --- | --- | --- |
| `kind`, `note`, `translate` | `constrain()` in `surfaces.go`, through `Slot.Over` | A later (narrower) layer replaces the value |
| `max_chars`, `max_lines` | `Slot.Over` | The smaller positive value is kept, so every limit applies |
| `channel` | `declaredChannelsFor` in `profiles.go` | The file's own, then the nearest folder's, after a block placement and before the content item's |
| `coordinates` | `CoordinatesAt` in `axes.go` | Overlaid per axis, outermost first, then the block placement's |
| Block entries | `BlockEntries`, then `constraint.AtBlockRule` | Applied at the block, after the file's facts |

At the block, `constraint.Resolve` joins the format's own facts: a kind the
element records (`DisplayHint.ContentType`) wins over a kind any context file
states, and the element's limits join the others under the strictest rule.
`Constraint.ConstraintFields` records the context file each layer came from,
which `kapi context` and the explain answer report.

Block entries that set `channel:` or `coordinates:` become placements
([Block placement](block-placement.md)). `BlockPlacement.At` encodes the
entry's coordinates into `GovernancePoint.BlockCoordinates`, a sorted
`axis=value` string, because `GovernancePoint` is a map key and must stay
comparable. `CoordinatesAt` decodes it.

## Fingerprints and caches {#fingerprints}

A `note` and `translate: false` enter `constraint.Limit` (`Limit.Note`,
`Limit.Untranslated`) and its `Fingerprint`, so a change to either moves the
governing context of the blocks it reaches. `ContextFilesDigest` hashes every
loaded file. The check cache's run key and the project snapshot fingerprint
(`recipeInputsSum` in `host/checkcache.go`) combine it with the bytes of `kapi.yaml`,
so editing a context file invalidates a cached check. Flow input grouping
(`groupKey` in `host/collectionbindings.go`) includes the resolved limit's
fingerprint, so files with different facts run in different groups.

The translate tools skip a block whose limit is `Untranslated`, and pass
`Limit.Note` to the prompt as the author's note
(`core/ai/prompt/context_sections.go`).

## Where a server gets the facts {#server}

`EncodeGovernance` serializes `KapiProject.GovernancePart()`, which keeps
`ContextFiles`. A push carries that document, and the server stores it per
stream. When the server decodes it (`DecodeGovernance`) the project holds the
same `.kapictx.yaml` files the checkout loaded, so `ResolveGovernanceFor`,
`BlockPlacements` and `constraint.Resolve` give the server the same limits,
kinds, notes and placements. No server route or table changes for context
files.

`host.GovernanceAt` computes the document at a commit, with the commit's
`.kapictx.yaml` files. `recipeAgreesAt` uses it to check whether the governance
a push carries is the governance recorded at a commit, so a context file
edited but not committed makes the two disagree, as an uncommitted project manifest
edit does.

## Checks {#checks}

`kapi check` on the whole project reports two advisory rules from
`host/check_points.go`:

- `context.file-unused`: a context file that describes no file of any
  collection. `UnusedContextFiles` compares the loaded files with the
  content, and a walk of the project (honouring the ignore file, skipping
  hidden directories and `node_modules`) finds `.kapictx.yaml` files that discovery
  never read.
- `context.block-entry-unmatched`: a block entry that matched no block of
  its file in this run.

A context file the walk finds outside discovery is parsed and validated
(`strayContextFile`: `ParseContextFile`, then `ValidateContextFile` against
`kapi.yaml`) before it is reported unused. One that fails is reported as
`context.file-invalid`, with the file and the parser's or validator's
message, and that rule fails the check. A malformed file inside discovery
fails the project load instead.

## Kept as written {#kept-as-written}

`translate: false` reaches the block as `Translatable = false`, where a
format's own classification would put it, so every consumer that already
skips a non-translatable block skips it too:

- `KapiProject.KeepAsWritten(rel, block)` applies the narrowest `translate`
  (`Translates`): block entries of the file's own context file over the file's
  context file over its folders.
- The flow runner calls the `FileRunnerConfig.SeedBlockState` hook for each
  block as it leaves the reader, the cached-parse path included
  (`seededFeed`), and `host` sets the hook to `keepAsWrittenHook`. In a run that
  holds texts back, `App.sourceHoldHook` follows it: it leaves what the word
  rules and the voice find in the block for the `translate-after` step, which
  rejects a block nobody judged.
- `App.readBlocksAs`, the read behind status, coverage, checks and
  `kapi up`, applies it after the read.
- A target file is resolved to its source (`keptProject.sourceRel`, from the
  resolved content and `expandTargetTemplate`), because each `.kapictx.yaml`
  is named for the source.
- The edit recorder counts no translation for a kept block, so a run's
  produced count matches its units.
- `KeepAsWritten` also sets the advisory property `@kept_as_written`
  (`model.PropKeptAsWritten`). The redact tool redacts a block that carries
  it, as it does a translatable one, so a later step that reads the block
  (`entity-extract`, `voice-check`) sends the model redacted text. Being
  advisory, the property stays out of the block's context hash.

The server reads blocks without this hook; its translation tools skip a block
whose slot is `Untranslated`.

## `kapi context` {#kapi-context}

`ResolveContextAt` puts the note and `translate: false` into the limits line,
and lists under `Limits.Blocks` (`ContextBlockFacts`) each block entry of the
file's own context file: what it matches, the slot facts and placement it
states, and the entry it came from (`ui/en.json.kapictx.yaml: blocks[3]`). A
comments point lists none. The text answer prints each value from a context
file through `termtext.Plain`, so a control character or a line break in it
prints as a space; the JSON answer carries the value as written.
