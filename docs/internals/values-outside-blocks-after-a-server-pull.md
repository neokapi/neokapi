# Values outside blocks after a server pull

Status: decided 2026-12-20. The founder accepted every recommendation in
this note. Nothing here is built yet. Paths and lines
were checked on `main` at `878f9a8de`.

Issue #4361 holds this item, written against release 1.5.0-rc4:

> Run `kapi merge` after the pull in `converge-content.yml`, so values outside
> the blocks reach the 15 stale nb sidecars in one run. Not done: with rc4 a
> server-mode `kapi merge` writes nothing (the pull leaves no targets in the
> store), and a fresh pull keeps stale values outside the blocks; 21 defects
> remain. Needs a kapi change.

A value outside the blocks is anything in a target file that comes from the
source and is not a translation: a key `kapi.yaml` does not translate, such as
a narration sidecar's `setup`, `command` or `aspects`, and the file's layout.
When such a value changes in the source alone, the target file is stale until
something writes it again from the source.

This note says what `kapi pull` and `kapi merge` write today, which parts of
the item still hold, and what is left.

## What `kapi pull` writes

A pull from the server (`host/venue/source/source.go`, `Connector.Pull`) writes
target files in two passes.

1. **The translations the server sent.** For each item with a new translation,
   the pull writes the target file for each language. A target that keeps its
   source's extension is written through the change service with
   `Materialize: true` (`source.go:1858`, `pullEdition`;
   `host/venue/source/pull_edition.go:233`, `pullService`). The file is
   rendered from the source's skeleton, so every value outside the blocks
   comes from the current source. Any other target is written by
   `pullProjection` (`host/venue/source/pull_projection.go`), which reads the
   current source and writes the target through a skeleton wired from that read.
2. **Every other existing translation.** `followSources`
   (`host/venue/source/pull_follow.go:28`, called at `source.go:1901`) writes
   each existing target of a `kapi.yaml` item again from its source's skeleton,
   each block with the translation the file already holds. A file whose bytes
   already match is left alone. This pass came with #4442 (merged
   2026-12-14), after the item was written.

The second pass covers a target only when all of these hold:

- the target file exists (the pass creates no translation);
- the target keeps its source's extension (`pullsAnEdition`,
  `pull_edition.go:129`);
- its language is one the pull was asked for. With no `--lang`, that is
  `defaults.target_languages` (`source.go:1487`), and the server's list when
  `kapi.yaml` names none.

A pull leaves no translation in the project store. A service built with
`Materialize` writes every edition to its file and keeps nothing in the
workspace home (`host/changes.go:178`), and no `targets/<locale>` overlay is
written.

## What `kapi merge` writes

`kapi merge` with no `-i` runs `MergeFromProjectStore` (`cli/merge.go:55`,
`host/merge.go:262`). It has no server route. It writes a language only when
the workspace home keeps an edition of it or the block store holds a target
overlay for it (`host/merge.go:411`, `localesWithStoredTargets` at line 569).
A checkout whose translations came from a pull holds neither, so the merge
writes nothing.

Run with the binary built from `878f9a8de`, under the isolation contract, on a
project with `en.json`, a committed `fr.json` and an empty store:

```text
$ kapi merge -p .

Merge complete. wrote=0 file(s) from the project store.
```

The command exits 0 and gives no reason.

## The item's claims on `main`

| Claim | On `main` |
| --- | --- |
| A server-mode `kapi merge` writes nothing | Holds, for the reason above. |
| A fresh pull keeps stale values outside the blocks | No longer holds for a target that exists and keeps its source's extension (#4442). Every target the dogfood project's `kapi.yaml` declares has that shape. |
| 15 stale nb sidecars, 21 defects | nb left the loop on 2026-12-15 (#4511): `kapi.yaml` sets `target_languages: [qpa]` and leaves nb frozen. |

The defects are counted by `scripts/check-derived-content.mjs`, the content
check the Makefile runs over the committed tier:

- At the last convergence the loop delivered (#4352, 2026-12-16, kapi
  1.5.0-rc5, which carries #4442), all 39 qpa sidecars read as sound.
- On `main` today, qpa has 11 defects in two sidecars. Both masters changed
  after #4352: `bowrain-cli-getting-started` in #4608 and
  `kapi-cli-first-project` in #4777. No convergence has been delivered since,
  and the next delivered run writes them.
- The nb sidecars had 14 defects at #4352 and have 31 today. No run writes
  them, and the content check reads only the languages in `L10N_LANGS`
  (qpa), so nothing reports them.

## What is left

### 1. The workflow step

The pull at the end of `kapi up` already writes values outside the blocks into
every existing qpa sidecar. A `kapi merge` step in `converge-content.yml` would
add nothing, because merge reads the store and the store holds no targets. The
item's plan can be dropped.

### 2. Frozen languages

A frozen language keeps its committed translations, and its targets still go
stale outside the blocks whenever a source changes there. The follow pass
covers only the languages the pull is asked for, and on `main` a frozen
language is one that is absent from `target_languages`. The committed nb
sidecars therefore drift further with each master edit.

Options:

- **Follow frozen languages too.** The follow pass rewrites each file with its
  own block text, so it changes no translation and spends nothing. It needs a
  list of frozen languages in `kapi.yaml`. #4794 (open) adds
  `defaults.frozen_languages`; the pass would cover `target_languages` and
  `frozen_languages`.
- **Remove the frozen language's targets** from the repository. This loses the
  translations a person may bring back.
- **Leave them stale** and keep the content check on loop languages only. This
  is the current state.

### 3. `kapi merge` in a checkout that pulls

`wrote=0` with exit 0 reads as success with nothing to do. In a checkout whose
`kapi.yaml` has a `server:` block and whose store holds no target, merge could say
that the pull writes the translations and follows the sources, and that the
store holds none to write.

### 4. Limits of the follow pass

- A target file that does not exist yet is written only when the server sends
  a translation of the item.
- A target in another format than its source follows the source only when the
  server sends a new translation of that item. The dogfood project's `kapi.yaml` declares no
  such target.

## Recommendation

Drop the `kapi merge` step from the item: the pull already does what the step
was meant to do. Extend the follow pass to the project manifest's frozen languages once
#4794 adds `defaults.frozen_languages`, and give `kapi merge` a line that
explains an empty result in a checkout that pulls.
