---
sidebar_position: 3
title: Project Model
---

# Bowrain Project Model

A connected project stores its configuration in the repository and its context on Bowrain, where every checkout and every teammate reads the same terms, voice profiles and decisions. On disk it is a kapi project with a `bowrain:` block in its recipe: a single `kapi.yaml` recipe file at the project root, the same project model the `kapi` CLI uses. kapi stores the checkout's own state outside it, in a directory under kapi's data root that `kapi state path` prints.

## Directory Structure {#directory-structure}

```
my-app/
├── kapi.yaml                   # the recipe (committed); fixed, conventional filename
├── .mcp.json                   # agent wiring written by kapi init (committed)
├── flows/                      # file-per-flow definitions, named by flows_dir (optional)
└── src/
    └── locales/
        ├── en/
        │   └── messages.json
        └── fr/
            └── messages.json
```

Ownership zones at the project root:

- **`kapi.yaml`**: hand-edited and committed to git. The recipe contains the project configuration. An axis approved on the server is also written to it: the next [`kapi pull`](/cli/commands/pull) edits `defaults.coordinates`, for review in git.
- **`.kapi/`**: this checkout's cache, kept out of git. `work/store.db` stores the checkout's copy of its working tree: the block cache, the overlays a run wrote and the extraction stamps. It rebuilds from the content files. `work/cache/` contains files kapi can regenerate cheaply, and you can delete it at any time. You author nothing there: file-per-flow definitions sit in the committed directory set by the recipe's `flows_dir:` key, and kapi reads nothing from `.kapi/flows/`.
- **The project's context store**: stored by kapi in a workspace under your data directory, outside the checkout. It contains the terms, the content memory, the voice profiles and the decision ledger. Every checkout of the project shares it, and every gate and lookup reads from it. `kapi context sync` shares it through the backend the recipe declares under `context:`, and `kapi store export` writes it to one file.

kapi can run the same queries as Bowrain over a project's own context, for one project and one stream. For example, kapi can list which blocks use a given term, by collection and coordinate, with no server.

## Recipe schema {#recipe-schema}

The recipe is a YAML document. Bowrain projects layer a `bowrain:` block (and the optional top-level venue keys `hooks`, `automations`, `assets` and `brand_voice`) onto the framework's `KapiProject` schema.

```yaml
version: v1
name: My App

defaults:
  source_language: en
  target_languages: [fr, de, ja]
  collection: ui/strings
  exclude:
    - "**/*.test.json"
    - "node_modules/**"
  voice:
    profile: acme-docs
  coordinates:
    brand: acme              # a declared axis, inherited by every collection

collections:
  - path: src/locales/**/*.json
    format: json
  - path: content/docs/**/*.md
    format: markdown
    target: i18n/{lang}/docs/{path}/{filename}
  - name: legal
    channel: docs
    coordinates:
      mode: reference        # overrides the project on one axis, inherits the rest
    source_only: true        # checked, never translated
    content:
      - path: legal/**/*.md
        format: markdown

plugins:
  okapi-bridge: "^1.47.0"    # map form: name → version constraint

flows:
  pseudo:
    steps:
      - tool: pseudo-translate
        config: { method: extended }

# The bowrain: block depends on the bowrain plugin. init declares the
# requirement so a plain kapi binary (without the plugin) fails fast instead of
# silently ignoring the connection.
requires:
  bowrain: "*"

# Optional bowrain-server connection. Presence enables push/pull and makes the
# server the default venue for `kapi up`.
bowrain:
  url: https://app.bowrain.cloud/my-team/abc123
  stream: $auto              # auto-detect from git branch / CI
  converge: on-push          # on-push (default) | manual

# Top-level lifecycle policy:
automations:
  - name: pull-after-push
    trigger: post-push
    actions:
      - type: wait_translate
      - type: pull

# Top-level asset policy:
assets:
  enabled: true
  max_size: 100MB
```

### Top-level fields {#top-level-fields}

| Field          | Type           | Description                                                            |
| -------------- | -------------- | ---------------------------------------------------------------------- |
| `version`      | string         | Schema version (currently `v1`)                                        |
| `name`         | string         | Project display name                                                   |
| `defaults`     | object         | Project-wide language, context and execution defaults                  |
| `collections`  | list           | Content collections (see [Content Collections](#content-collections))  |
| `profiles`     | map            | Governance bound per product, keyed by profile name (see [Profiles and channels](#profiles-and-channels)) |
| `plugins`      | map            | Plugin dependencies as `name: version-constraint`                       |
| `requires`     | map            | Plugin name → version constraint that gates loading; a `bowrain:` block adds `bowrain` so a plain kapi binary rejects the recipe |
| `flows`        | map            | Inline flow definitions                                                 |
| `flows_dir`    | string         | A directory, relative to the recipe, containing one YAML file per flow. No default |
| `ship_gate`    | gate           | The bar a locale must clear to be shippable (see [Gates](#gates))       |
| `ship_gates`   | list           | Per-scope ship gates, each a `when:` selector plus a gate               |
| `source_gate`  | gate           | The coverage bar the source must clear for `kapi check --ship`         |
| `established_gate`, `established_gates` | gate, list | The bar for a locale to ship approved: a person approved the content |
| `gates`        | map            | Named gates the rules above may reference                               |
| `bowrain`      | object         | Bowrain-server connection coordinates (venue key)                       |
| `automations`  | list           | Local automation rules (see [Automations](#automations))               |
| `assets`       | object         | Asset (image/binary) policy                                            |
| `brand_voice`  | object         | A venue key the server also accepts for a profile and channel binding; bind the voice with `defaults.voice` or a profile's `voice:` instead |

### `defaults` block {#defaults-block}

| Field              | Type   | Description                                              |
| ------------------ | ------ | -------------------------------------------------------- |
| `source_language`  | string | BCP-47 source language (for example `en`)                |
| `target_languages` | list   | BCP-47 target languages; empty for a source-only project |
| `collection`       | string | Default collection name for organizing content           |
| `exclude`          | list   | Glob patterns to skip during scanning                    |
| `formats`          | map    | Per-format default presets and config overrides          |
| `voice`            | binding | The voice profile that applies to every collection unless a profile binds another. `profile:` selects one in the project's voice store |
| `coordinates`      | map    | The declared axes every collection inherits, `brand` and `mode` among them; the structural axes `product` and `channel` are derived from `channel:` and never written here |
| `priority`         | string | The review priority every collection uses unless it sets its own: `high`, `normal` (the default) or `low` |
| `materialize`      | string | When target files are written from the project store; `kapi up --materialize` forces `on-converge` |

### `bowrain` block {#bowrain-block}

Only the connection coordinates sit under `bowrain:`:

| Field      | Description                                                                  |
| ---------- | ---------------------------------------------------------------------------- |
| `url`      | Compound URL: `<server>/<workspace>/<project-id>` or `<server>/projects/<id>` |
| `stream`   | Server-side stream to sync against; `$auto` auto-detects from CI / git branch. `--stream` and the `KAPI_STREAM` environment variable take precedence |
| `converge` | Server-side convergence policy: `on-push` (default) or `manual`              |

### Sharing the project's context on Bowrain {#sharing-the-projects-context-on-bowrain}

When the project's context is stored on Bowrain, every checkout and every teammate
reads the same terms, kept and dropped suggestions, and decisions. In the
browser and in Kapi Desktop, Rules shows that record (see
[Overview, Reader and Rules](/server/project-overview)). From the command line,
`kapi context sync` keeps it in step with the Bowrain project the `bowrain:`
block connects to.

`kapi push` sends the same record. Each push sends the operations Bowrain
doesn't have yet, beside the content, the collections and your terms edits.
Bowrain stores all of them together or none of them, so a rejected rule never
leaves half a push on the server. The push report has one line for each part.

A project on Bowrain stores its context there. `kapi share --via bowrain
<server-url>` connects the project and moves its context in one step: it reads
the context this machine holds, writes the `bowrain` backend into the recipe and syncs. A project that is
already connected moves its context with `kapi share --via bowrain` and no
server. The recipe then reads:

```yaml
context:
  backend: bowrain
bowrain:
  url: https://app.bowrain.cloud/my-team/abc123
```

A recipe with a `bowrain:` block and no `context:` block stores its context on
Bowrain too. A recipe that connects to Bowrain and sets `backend: local`
keeps its context on the machine: `kapi share` reports the split, and a sync
is refused, with the command that moves the context,
`kapi share --via bowrain`. Content and context stay together, so reviewers read the same terms and rules the
project's agents recorded.

The `context:` block takes no other field for this backend. The project comes
from `bowrain.url`, and the URL must point to a workspace project
(`<server>/<workspace>/<project-id>`). A project has one context, so every
stream reads the same one. A recipe that sets the `bowrain` backend without a
`bowrain:` block is rejected, with the block to add.

The sync signs in as the person `kapi auth login` stored, or in CI with
`BOWRAIN_AUTH_TOKEN` and `BOWRAIN_SERVER_URL` together. The sign-in is sent
only to the server it was made for: a recipe whose `bowrain.url` points to
another server is rejected before any request, and so is a CI token with no
server URL. The
URL must use `https://`, except for a server on `localhost`. Reading the
context needs view access to the
project; sharing changes back needs permission to manage terms.
`BOWRAIN_PROJECT_URL` points the context at another project, as it does for
`kapi push`. `kapi share` calls this location *Managed on Bowrain*.

### Settings a push carries {#settings-a-push-carries}

Three recipe settings control what the server does with the project:
`bowrain.converge`, `defaults.translate_after` and the `term_rules:` the recipe
declares on its flow steps and tool presets. Every push sends all three, at
their effective values, so a key the recipe leaves unset is sent as its default
(`on-push`, `written` and no term rules). The push compares them with the values
the server stores and sends only a setting that differs, so an unchanged recipe
costs no extra request and prints nothing.

The server checks its terminology gate and its translations against the
recipe's term rules beside the workspace terms, as `kapi check --ship` does. A
language the rules list is governed on both sides, and a translation that
misses a rule keeps the language from shipping unless the rule is `advisory`.

The server applies these settings only from a push to the project's default
stream (`main` unless the project records another). A push to any other stream
sends them, and the server keeps its own values and reports that in the push
output.

On the default stream, what a push may change depends on the direction:

| Setting | Strictest to loosest |
| --- | --- |
| `translate_after` | `established`, `written`, `none` |
| `converge` | `manual`, `on-push` |
| `term_rules` | every rule the server stores, kept unchanged, with any added; a rule dropped or changed |

A change toward the strict end applies for anyone who may push the project,
including a workspace member or a CI token with the `contribute` scope. A
change toward the loose end applies only when the pusher may manage the project
(a workspace owner or admin). For anyone else the server keeps its value, and
`kapi push` and `kapi up` print a line such as:

```text
Server setting translate_after stays established: the recipe asks for none, which allows more than the project does. A workspace owner or admin (manage_project) applies it by pushing the recipe.
```

Every push repeats the line until the recipe and the server have the same
value. The server records each change it applies in the audit log, with the
pusher and the value before and after. Its runs read the value it stores.

Lifecycle (`hooks`, `automations`) and asset policy (`assets`) sit at the **top level** of the recipe, beside `bowrain:`, because they are project policy.

`bowrain:`, `automations:`, `assets:` and `brand_voice:` are bowrain **recipe extensions**. kapi reads them only when the `kapi-bowrain` plugin is installed, and keeps them unchanged otherwise. `kapi init`, `kapi init-connect` and `kapi config server.url …` declare `requires: { bowrain: "*" }` whenever they write a `bowrain:` block. A plain `kapi` binary without the plugin then rejects the recipe with a "requires the bowrain plugin" error. See [C-01: The project model](https://neokapi.github.io/contribute/architecture/context/c-01-project-model).

## Content Collections {#content-collections}

Each entry under `collections:` is a content collection. Bare entries are single-pattern collections; named collections group multiple items together.

You can edit `collections:` by hand, or with the core `kapi` commands (no bowrain plugin required; they only touch the local recipe):

```bash
kapi add "src/**/*.json"                 # append a content pattern (format auto-detected)
kapi rm  "src/legacy/*.json"             # remove the mapping, or add to the exclude list
kapi ls                                  # list the files the content tracks
kapi add "src/**/*.md" --format markdown # pass --format only to override detection
kapi ls --stats                          # with per-file block and word counts
```

`add`/`rm`/`ls` are framework commands; sync state (changed-vs-server) is [`kapi status`](/cli/commands/status).

```yaml
collections:
  # Bare entry: single source pattern
  - path: src/locales/**/*.json
    format: json

  # With output path template
  - path: content/docs/**/*.md
    format: markdown
    target: i18n/{lang}/docs/{path}/{filename}

  # Per-entry overrides
  - path: legacy/**/*.properties
    format: java-properties
    source_language: en-GB
    collection: legacy

  # Named collection: its items live under content:, relative to base:
  - name: ui
    channel: app
    base: src
    preview:
      kind: storybook
      url: https://storybook.example.com
    content:
      - path: "**/*.tsx"
        format:
          name: exec
          config:
            command: "vp neokapi-i18n extract --stream"
      - path: "i18n/en/*.json"
        format: json
```

### Collection fields {#collection-fields}

| Field              | Type            | Description                                                                |
| ------------------ | --------------- | -------------------------------------------------------------------------- |
| `name`             | string          | Collection name; required to bind a `channel:`                             |
| `base`             | string          | The directory that contains this collection; every `path`, `target` and item `base` below is written relative to it |
| `channel`          | string          | The point in the context space this content sits at: `profile/channel`, or a bare `channel` (see [Profiles and channels](#profiles-and-channels)) |
| `coordinates`      | map             | Declared axes this collection sets, overlaid on `defaults.coordinates` per axis: a collection moves on the one axis it differs on and inherits the rest |
| `source_only`      | bool            | This collection has no target language and is never translated: a run reads it, checks it, and writes nothing back. Bowrain drafts no translation of it, leaves it out of coverage and keeps it out of the review queue |
| `priority`         | string          | Review priority: `high`, `normal` or `low`, overriding `defaults.priority`. Bowrain shows high-priority collections first and low ones last, marks the first high one *Start here*, and labels low ones *Low priority* |
| `preview`          | object          | Where this collection's strings can be read in place: `kind` (`storybook`) and `url` (see [Review in place](/server/review#review-in-place)) |
| `content`          | list            | The collection's content items                                             |
| `collection`       | string          | Collection routing override                                                |
| `source_language`  | string          | Source language override                                                   |
| `target_languages` | list            | Target language override                                                   |

### Content item fields {#content-item-fields}

| Field              | Type            | Description                                                                |
| ------------------ | --------------- | -------------------------------------------------------------------------- |
| `path`             | string          | Glob pattern for source files (supports `{lang}` placeholder)              |
| `format`           | string / object | File format ID (for example `json`, `html`) or object with `name`/`config`/`preset` |
| `target`           | string          | Output path pattern for target files (supports `{lang}` and `{path}`)      |
| `base`             | string          | Directory a matched file's path is made relative to for target-token expansion; defaults to the glob's fixed prefix |
| `collection`       | string          | Collection routing override for this entry                                 |
| `source_language`  | string          | Source language override for this entry                                    |
| `target_languages` | list            | Target language override for this entry                                    |
| `assets`           | object          | Per-entry asset policy override                                            |
| `asset_max_size`   | string          | Per-entry asset max size override                                          |

A bare entry has `path`, `format` and `target` directly on the collection and has no `content:` list.

## Profiles and channels {#profiles-and-channels}

Content is written for a point in the context space. Two of its axes are structural: the **product** it belongs to and the **channel** it ships on. A key under `profiles:` is a product, the channels that profile declares are the channels that product ships on, and a named collection sets its point with one `channel:` reference. The declared axes (`brand`, `mode`, and any the project adds) come from `defaults.coordinates` and a collection's own `coordinates:`.

```yaml
profiles:
  acme:
    channels: [app, docs]
    voice:
      profile: acme-docs
  acme-labs:
    channels: [app]
    voice:
      profile: acme-labs
    termstore: acme-labs-terms
    valid_from: 2026-09-01

collections:
  - name: acme-docs
    channel: docs        # only acme declares it; the bare form resolves
    content:
      - path: docs/**/*.md
  - name: labs-app
    channel: acme-labs/app   # both declare `app`; qualify it
    content:
      - path: labs/src/i18n/**/*.kbf.json
```

| Field        | Description                                                                 |
| ------------ | --------------------------------------------------------------------------- |
| `channels`   | The channels this product ships on                                          |
| `voice`      | The voice profile that applies to this product, overriding `defaults.voice` |
| `termstore`  | A terms store, by name, bound for this product's local runs                  |
| `concept`    | A concept reference (`term:<id>`) the profile stores for display           |
| `valid_from`, `valid_to` | The profile's validity window                                   |

A profile that binds no `voice:` of its own uses the voice profile the store has under its name. Profile names and channels are slugs (lowercase letters, digits and hyphens). They are stable identifiers, sent with each push as the content's product and channel coordinates. A bare `channel:` that two profiles declare is a load error that lists both qualified spellings. A collection that binds no channel uses `defaults.voice` and the project's own terms.

A profile's `termstore:` applies to local runs only. The server applies the workspace terms instead, and a connected project that binds a terms store per profile warns about this on every run.

## Gates {#gates}

A gate sets the rung of the target ladder a scope must reach, and who may have approved it, for the scope to count as shippable.

- `ship_gate` sets the bar for every locale.
- `ship_gates` refines it per scope with a `when:` selector, so a legal collection can wait for a person while a help collection ships on checks.
- `source_gate` is the source-side coverage bar `kapi check --ship` evaluates.
- `defaults.translate_after` is the per-block hold before a run translates, and `translate_after: none` turns it off.

[Ship states](/server/review#ship-states) describes the state the server derives from these.

## Tool configuration {#tool-configuration}

A flow step's `config:` keys are the tool's own schema keys, listed in the
[tool reference](https://neokapi.github.io/reference/tools/term-check). The
wording constraint is one key everywhere it applies: `term-check`, `translate`
and `recycle` take `term_rules:`, a list of rules, each giving a term, what to
use instead, and whether a violation fails a check. The voice profile contains the same rules
under its `vocabulary:` section, and a run resolves the terms that apply at a
block's point from the profile and the bound terms store.

### Format object form {#format-object-form}

When you need to configure a format (apply a preset, pass options, run a subprocess extractor) use the object form:

```yaml
collections:
  - path: "src/**/*.tsx"
    format:
      name: exec
      config:
        command: "vp neokapi-i18n extract --stream"

  - path: "docs/**/*.html"
    format:
      name: html
      preset: strict-extraction
```

## Automations {#automations}

Automations are rules that run automatically at lifecycle points, declared at the top level of the recipe:

```yaml
automations:
  - name: checks-before-push
    trigger: pre-push
    actions:
      - type: run_flow
        config:
          flow: qa
      - type: wait_translate

  - name: auto-pull-after-push
    trigger: post-push
    actions:
      - type: pull
```

### Automation fields {#automation-fields}

| Field     | Description                                                                                |
| --------- | ------------------------------------------------------------------------------------------ |
| `name`    | Rule name                                                                                  |
| `trigger` | Lifecycle point: `pre-push`, `post-push`, `pre-pull`, `post-pull`, `pre-flow`, `post-flow` |
| `actions` | List of actions (`run_flow`, `wait_translate`, `pull`, `push`)                             |
| `enabled` | Optional boolean (defaults to `true`)                                                      |

## Project Discovery {#project-discovery}

kapi searches for a `kapi.yaml` recipe by walking up the directory tree (like git):

```bash
cd my-app/src/locales/fr/
kapi status  # finds kapi.yaml at ../../../kapi.yaml
```

All commands work from any subdirectory within the project. A directory contains at most one `kapi.yaml`, so discovery is unambiguous; an explicit `-p <path>` still overrides it.

## Version Control {#version-control}

### Commit to git {#commit-to-git}

- `kapi.yaml`: the recipe (single source of truth for configuration)
- the agent wiring `kapi init` wrote (`.mcp.json`, `.claude/skills/kapi/SKILL.md`, and the other hosts' files where it wrote them)

### Do NOT commit {#do-not-commit}

`.kapi/`: `kapi init` writes `.kapi/.gitignore` with one line, `*`, so none of the cache is committed to git.

Deleting the checkout's `work/` costs a re-extraction and nothing else. Deleting `.kapi/` also loses the sync state in the checkout's `sync/` and, if the project uses redaction, the withheld originals in the checkout's `vault/`. Those originals are local-only and cannot be rebuilt. Your context is in the workspace and survives. Deleting the workspace loses every project's terms, voice profiles, content memory and decisions, so before you remove it, push each project's context to its backend or take a copy with `kapi store export -o <file>.kpz`.

## Initialization {#initialization}

Create a new bowrain project:

```bash
cd my-app/
kapi init
```

In interactive mode (default when stdin is a terminal), `kapi init` presents a guided setup wizard where you can sign in, choose a workspace, and configure your project.

For non-interactive usage (for example CI/CD), use flags:

```bash
# Local-only project (no bowrain: block written)
kapi init --source en --targets fr,de,ja

# Connect to a server (anonymous claim)
kapi init --server https://app.bowrain.cloud --anonymous

# Apply a framework preset
kapi init --preset nextjs

# Connect to an existing project
kapi init --server https://app.bowrain.cloud --project abc123
```

### Init flags {#init-flags}

| Flag          | Description                                                       |
| ------------- | ----------------------------------------------------------------- |
| `--server`    | Server URL                                                        |
| `--workspace` | Create the project in this workspace (slug)                       |
| `--project`   | Connect to an existing project by ID                              |
| `--name`      | Project name (default: current directory name)                    |
| `--source`    | Source locale (default: `en`)                                     |
| `--targets`   | Target locales, comma-separated (for example `nb,fr`)             |
| `--anonymous` | Create a project without signing in                               |
| `--email`     | Create a project and email a link to claim it                     |
| `--preset`    | Apply a framework preset (for example `nextjs`, `react-intl`, `angular`) |

`kapi init` writes:

1. `kapi.yaml` recipe at the project root (with a `bowrain:` block when a server was supplied)
2. `.kapi/`, the checkout's cache, with a `.gitignore` of `*` that keeps the whole directory out of version control

## Server Connection {#server-connection}

The block's `url` field is a compound URL that encodes the server address, workspace, and project ID:

```yaml
bowrain:
  # Workspace project
  url: https://app.bowrain.cloud/my-team/abc123

  # Direct project (no workspace)
  # url: https://app.bowrain.cloud/projects/abc123

  stream: $auto
```

Once connected, you can sync with the server:

```bash
kapi push    # Upload local changes to the server
kapi pull    # Fetch results and recipe changes from the server
kapi status  # Coverage, ship standing, and the server delta
```

The active server URL is resolved from (first match wins):

1. `url:` under the recipe's `bowrain:` block
2. `--server` flag
3. `BOWRAIN_SERVER_URL` environment variable / `server.url` in the per-machine [bowrain config](/cli/commands/config)
4. Existing auth state (from `kapi auth login`)
5. The hosted service (`https://app.bowrain.cloud`): commands that contact a
   server fall back to it; self-hosted deployments configure one of the above

## Next Steps {#next-steps}

- [Initialize a Project](/cli/commands/init)
- [Custom Flows](/cli/flows/custom-flows)
- [Server Sync](/cli/commands/push)
