# The dogfood loop in CI

This repository uses kapi to maintain its own multilingual content. The CI
workflow combines kapi's convergence process with extraction, compilation and
checks specific to the repository.

Related: [CLAUDE.md](../../CLAUDE.md) for the isolation contract and the
target-drift rule; `kapi.yaml` itself for what each collection is.
[i18n-toil.md](i18n-toil.md) is a different document: the rubric kapi grades
*other* frameworks with.

## Where the loop's context comes from

The loop uses the **system-installed** released kapi. Project context is stored
in the user's workspace: terms, voice profiles, approved wording and decisions.

The project manifest's `server:` block connects the project to Bowrain, so the
project's context is kept on the Bowrain project, beside the content. A CI runner starts with an empty workspace.
`kapi pull`, `kapi push` and `kapi up` read the context before they do
anything else, and `kapi up` sends the decisions the run recorded when it
ends. The one separate context step left is in a plan dispatch of the nightly:
`kapi up --plan` writes nothing, so it reads no context, and the workflow reads
it first with `kapi context sync --no-push`. They authenticate with the `BOWRAIN_AUTH_TOKEN` secret, which
the workflows export as `KAPI_SERVER_TOKEN`, beside `KAPI_SERVER_URL`.

`make import-dogfood-context` pulls the context into the isolated store used by
the prose checks, and `make l10n-context-import` pulls it for the convergence
loop. The loop's make targets run `bin/kapi`, a development build, in a data
root of their own (`.kapi-iso/loop-data/`), so a local run uses the context it
pulled and leaves your workspace alone. `make l10n-context-push` shares what a
local run recorded there.

The isolated store has no sign-in, so a local run of the prose checks needs
`KAPI_SERVER_TOKEN` and `KAPI_SERVER_URL` exported; the *Reference data*
workflow sets both, the token from the `BOWRAIN_AUTH_TOKEN` secret, which Dependabot pull requests read from
the Dependabot secret of the same name.
The isolation contract in [CLAUDE.md](../../CLAUDE.md) prevents other in-repo
invocations from accessing the developer's project context.

## One verb, between two build stages

`kapi.yaml` declares each multilingual surface as a content collection with a
`target:` template. The build runs extraction, convergence and compilation:

| Stage | Make target | Whose job |
| --- | --- | --- |
| 1. Extract | `l10n-extract` | ours: the React extractors and two `go:generate`s |
| 2. Converge | `l10n-converge` | kapi: one `kapi up` |
| 3. Compile | `l10n-compile` | ours: catalogs into what each runtime loads |

`make l10n` runs all three as recursive submake calls, so the order holds under
`make -j`, with the `qps` probe (`l10n-pseudo`) between converge and compile and
the collapse guard (`l10n-collapse-check`) after them.

Extraction and compilation run outside `kapi.yaml` because
[Execution trust](../../web/docs/contribute/architecture/engine/execution-trust.md)
requires explicit approval before a `kapi.yaml` can execute subprocesses. This
build runs the React extractors and catalog compilers through Make.

Stage 2 runs `kapi up` over the imported project context. It extracts blocks
from the working tree, processes the project manifest's collections and languages, and
writes targets according to `defaults.materialize: on-converge`.

Preserve the store between stages. It contains both imported git context and
context pulled from a venue, including server-side review approvals that are
absent from the export.

The source-only `neokapi-docs-reference` collection covers authored dossiers
under `scripts/gen-refs/nativedocs/`. It has no `target:`, so convergence skips
it. `make generate-reference-docs` compiles the dossiers into the reference
dataset; `make generate-reference-pages` produces the Format and Tool Reference.
Edit the dossiers rather than the generated pages.

`make check-reference-prose` checks the source collection and fails on any
failing finding. `reference-data-drift.yml` runs it alongside the
dataset and page checks.

Four collections at `source/comments` declare the comments of the repository's
Go, TypeScript, JavaScript, CSS, YAML, Markdown, MDX and HTML trees. Every item
in them is `comments: {only: true}`: `kapi check` reads those comments against
the comment voice `source-comments`, which `profiles.source.voice` binds by
name from the project's context, and the loop passes
over the files. A push leaves their patterns out of the scope it declares, so
the venue holds and removes exactly what it held before they were declared.
`make check-comment-coverage` fails when a tracked file in one of those families
sits in no collection and under no `defaults.exclude` pattern. It runs in
`make lint`, `make pre-push` and the *Repo guards* job, and every generated tree
the exclude list names carries its reason beside it in `kapi.yaml`.

`kapi.yaml` uses `flow: memory-recycle` to reuse exact content-memory matches
without provider credentials or network access. AI convergence happens at the server venue, on the org's keys; a deliberate local AI pass is
`kapi run translate-ai`. `make l10n` pins the local venue by discovering no
plugins (`KAPI_PLUGINS_DIR_ONLY=1`), so an install that carries kapi-bowrain
does not silently turn a developer's regeneration into a server run.

Stage 3 compiles a catalog into whatever its runtime loads. The SPAs, the
landing page and the transactional emails take compiled dictionaries and
rendered HTML from `@neokapi/i18n-react`. The Go binaries take gettext MO: `make
i18n-catalogs` compiles each committed `core/i18n/catalogs/<lang>.json` and
`host/i18n/catalogs/<lang>.json` into the sibling `<lang>.mo` that `//go:embed
catalogs/*.mo` picks up. Version control carries the JSON, text a reviewer
reads in a diff, and never the MO. That is why the compiler is pure Go in the
framework module rather than a kapi invocation: it links neither package it
writes for, so there is no bootstrap cycle, and every target that builds, tests,
vets or lints those modules can declare it as a prerequisite. A build that skips
it fails on the embed pattern rather than silently shipping English.

Each locale is compiled where its catalogs are on disk and skipped where they
are not, because two walks share this stage: `make l10n` arrives with the loop's
target catalogs, and `make l10n-build` arrives with only the `qps` probe.

The reference dataset is compiled here too. The docs site's `/tools`,
`/formats`, `/commands` and `/models` pages print names, descriptions, command
help and model notes from `packages/reference-data/data/*.json`, which
`make generate-reference-docs` writes in English. The same run, and this stage
with `gen-refs -locales-only`, derive one variant per locale that has a Go
catalog (`packages/reference-data/data/<lang>/`) by walking the catalogs beside
`core/i18n/builtins/metadata.json` and `host/i18n/commands.json`, and by
overlaying the translated dossiers the loop writes to
`scripts/gen-refs/nativedocs/<lang>/`, the way the English dossiers are overlaid
onto the English dataset. A string the catalog lacks keeps its English and is
counted in a warning. The site's `reference-locale` plugin swaps the variant in
for the locale it is building. The `qps` variant and the `qps` dossiers are
build-derived and byte-gated; a target locale's are loop output that follows
its catalog, and `make check-reference-docs` holds both to the committed
English dataset, catalogs and dossiers.

The `qps` pseudo-locale is that probe (`l10n-pseudo`). It answers a
runtime-correctness question (does the UI survive expanded, marked-up text?)
rather than carrying project content, so it is not a target language in
`kapi.yaml`. The pass runs under `$(KAPI_ISO_ENV)`; the landing page and its shell
head bind `kapi.yaml` with an explicit `-p` only so that `defaults.locales.qps`
can turn the markers off for the published pseudo builds. It expands the
extracted source catalogs mechanically, which is why its output is byte-gated
where the loop's is not.

Deterministic regeneration requires removing obsolete intermediate catalogs.
`neokapi-i18n extract` removes catalogs for deleted, moved or excluded source
files. `l10n-pseudo` clears each `i18n-qps/` tree before writing targets.
Otherwise, stale catalogs could reach runtime dictionaries and cause a
previously used checkout to produce different output from a clean one.

The two Docusaurus sites are pseudo-translated too, for a local preview:
`scripts/pseudo-docs-i18n.sh` writes each site's `i18n/qps/` tree, which is
gitignored, and the docs workflows regenerate it with a released kapi
(`.github/actions/pseudo-locale`) immediately before each site build. Nothing of
it is committed, so nothing of it is byte-gated.

## App pseudo-locale dictionaries

The app surfaces' `qps` dictionaries are build output too, and git carries none
of them: `public/translations/qps.json` under Kapi Desktop, the bowrain web and
desktop shells and ctrl. Each is a function of its app's source, so the
app regenerates it where it is built. One make target per surface does the
work: `kapi-desktop-qps`, `bowrain-app-qps` (both bowrain shells), `bowrain-ctrl-qps`
and `bowrain-mobile-qps`, with `app-qps` running all four. Each extracts the
surface's source catalogs, pseudo-translates them into a scratch directory with
`QPS_KAPI` (`bin/kapi` when it exists, else the `kapi` on `PATH`) and compiles
the result into each shell's dictionary.

| Consumer | How it gets the dictionary |
| --- | --- |
| `vp dev`, `vp build`, Wails dev and build, Playwright's dev server | each app's `vite.config.ts` loads `scripts/vite-qps-catalog.mjs`, which runs the surface's target once at build start |
| Both Storybooks | `.storybook/main.ts` runs the target from `viteFinal`, before the static `public/` tree is served |
| Deploy and release workflows, Storybook preview | `.github/actions/app-pseudo-locale` installs a pinned kapi and runs the target before the build |
| The nightly's content gate | `converge-content.yml` runs `make app-qps` before `scripts/check-loop-output.sh` |
| `make l10n-report`, `make l10n-content-check` | both depend on `app-qps` |
| Docker images | the image carries whatever dictionary the build context holds; none when it holds none |

The vite plugin never fails a build. With no `make`, no kapi, or a failing run
it warns, and the app's `qps` locale renders the English source. It skips under
Vitest, under `CI` (where the workflows run the target themselves and fail on
an error) and when `NEOKAPI_SKIP_QPS` is set. `make l10n` and `make l10n-build`
still compile these dictionaries from the `i18n-qps/` trees, because the content
reports measure each target dictionary against them, and `l10n-derived-paths`
leaves them out.

## Two tiers, and what may be asserted about each

Every committed artifact this pipeline owns is a function of one of two things,
and that is what decides how it is checked.

**Build-derived** is a function of committed source alone: the two generated
inventories (`core/i18n/builtins/metadata.json`, `host/i18n/commands.json`), the
English email renders, and the committed `qps` tier: the `qps` probe of each
Go-surface catalog, the reference dataset's `qps` variant, the landing page's
dictionary and head, and the `qps` email renders and subjects. The app dictionaries above are not
in it. Nothing here passes through the project store, so regenerating it must reproduce it byte for byte. `make
l10n-verify` runs `make l10n-build` (extraction, the probe, and the compilations
that read neither the store nor a target locale) and diffs the set that `make
l10n-derived-paths` prints, so the Makefile and CI cannot disagree about it. It
also fails on *untracked* output, because `git diff` alone cannot see an artifact
for a surface that did not exist before.

**Loop-owned** artifacts are target-language outputs materialized from the
project store: Go-surface catalogs, runtime dictionaries, subject catalogs,
translated email templates and demo narration sidecars. Their wording may
include server-side review decisions unavailable in a clean checkout, so this
tier is not checked for byte-for-byte reproducibility.

Instead, checks verify that artifacts parse, preserve source interpolation
placeholders and leave machine identifiers unchanged. Coverage is reported
separately: missing translations fall back to source and remain pending work.
Malformed translations require corrections in the context that produces them;
regeneration alone will reproduce the defect.



- `scripts/check-derived-content.mjs`: the content reader. Every artifact is
  measured against the document it derives from: the `qps` probe where a surface
  has one, its source document otherwise, and for a narration sidecar the
  `demo.yaml` master it overlays. `make l10n-content-check` reads the whole
  committed tier; `scripts/check-loop-output.sh` reads what a run wrote, and
  with `--hold-back` removes the defective leaves, or holds back one language,
  rather than refusing the run that produced them.
- `make l10n-report`: per-locale coverage and placeholder parity, posted to the
  `l10n` workflow's job summary. It reports and cannot fail: an English change
  that leaves nb behind is pending work, not a build break. Coverage and
  soundness are two readings of one relation, which is why both take their pairs
  from `make l10n-content-pairs`.
- `make l10n-collapse-check`: existence. A catalog that carried entries at HEAD,
  in a locale the committed content memory still holds pairs for, may not come
  back empty. Partial coverage passes. It runs inside `make l10n`, in the walk
  that produced the files, because that is the only place that can tell an empty
  catalog from an unchanged one.
- `scripts/check-loop-output.sh`: the return-leg gate, below.

`make l10n-orphans-report` is the mirror image of coverage: the memory entries
that produced nothing.
It reports and never gates either.

`make l10n-stale-report` is the mirror image of *that*, and the two together
cover both ways a source rewrite lands. A KBF catalog keys on the source text, so
rewording changes the key: the old target stops being emitted and the locale
falls back to English: pending work, reported by the orphan report. The
Go-surface catalogs are addressed by scope path, so rewording keeps the scope and
the previous translation stays attached to a sentence the source no longer
contains. Nothing falls back, and the locale ships a wrong translation that looks
exactly like a current one. The wording a translation was produced from survives
a clone in exactly one place, the target's own git history, which is what this
reads. It reports and never gates: re-translating an entry, or removing it so the
locale falls back until the next convergence, is a decision rather than a build
step.

Three make targets print the three path sets, one definition each, so nothing
re-derives a list:

| Target | Set | Read by |
| --- | --- | --- |
| `l10n-derived-paths` | build-derived | `l10n-verify`, `scripts/l10n-autofix.sh` |
| `l10n-loop-owned-paths` | loop-owned | a reviewer asking what may move with no source change behind it |
| `l10n-owned-paths` | both | `scripts/check-loop-output.sh`, the nightly's delivery step |

The gate and the delivery step read the union because a convergence run may
legitimately have written either tier, and anything else it touched is foreign.

The agent rules files kapi owns (`.kapi/rules.md` and
`.claude/rules/kapi-*.md`) are in neither set. The gate classifies them on
their own: a run refreshes them from the context it read, so the gate lets them
through without reading their content, and the delivery step stages them beside
the owned paths. The hand-written `AGENTS.md` and `CLAUDE.md` load the root
file with the line `@.kapi/rules.md`; a run that edited either is refused as
foreign, and such a change reaches the repository only through a pull request
a person writes.
The byte gate reads only the first, because only the first is reproducible.

## In CI

Two workflows.

**`.github/workflows/l10n.yml`** is the build-derived gate. Path-gated on the
sources the extractors read, the Go sources behind the two generated
inventories, the committed catalogs (for the `qps` sibling beside them), and the
extractor/compiler packages. It runs `scripts/l10n-autofix.sh`, which runs `make
l10n-build` and then:

- no drift → pass;
- drift on a **same-repo pull request** → commit exactly the owned paths as
  `github-actions[bot]` and push to the PR head branch. Regeneration is
  deterministic, so a rerun on the bot commit finds nothing. The push uses
  `GITHUB_TOKEN`, so GitHub starts no workflow runs for the bot commit, or
  starts them as `action_required`. Branch protection reads the checks of the
  pull request's new head, which is the bot commit, so the pull request cannot
  merge until CI runs on it: someone closes and reopens it, or pushes another
  commit, and the checks run again from the start. `make pre-push` runs `make
  l10n-verify` when a change touches a source this tier derives from, so the
  drift is found before the push;
- drift **anywhere else** (fork PR, push to main, a human's laptop) → fail, like
  `make l10n-verify`.

Every artifact under the gate is a deterministic function of committed
source, which is what makes the auto-commit safe, and the walk it runs has no
convergence in it for the same reason. Because each bot commit stalls its pull
request for a CI cycle, the app dictionaries, which change with most UI edits,
are build output rather than gated artifacts. A job that regenerated the
target tier from the committed bundles and committed the result would overwrite
every approval the loop had brought home: the regeneration would be green, the
diff would look routine, and the wording would be gone.

The job's summary carries `make l10n-report`: coverage and placeholder parity
per locale, standing and never gating.

The same job holds the extractors to the warnings they raise. Each extract
target writes its warnings with `--warnings-json` to `.extract-warnings/`, and
`make l10n-extract-warnings-check` compares them with
`scripts/extract-warnings-baseline.json`. A warning the baseline does not record
fails the job; the recorded ones pass, so existing debt never blocks a pull
request. A warning is counted by surface, file, kind and tag rather than by
line, so moving code does not read as a new warning. A pull request that fixes
warnings lowers the record with `make l10n-extract-warnings-baseline`.

This is the only job in the repository that holds `contents: write` for
multilingual reasons, and it writes only to the pull-request branch under
review. The convergence loop below writes nothing to the repository itself:
Bowrain does, as its GitHub App.

**`.github/workflows/converge-content.yml`** is the convergence loop against
bowrain.cloud, nightly and on demand. It is deliberately unremarkable:

```yaml
- uses: neokapi/setup-kapi@v1
  with:
    version: "1.6.0"
    plugins: bowrain@1.6.0
    auth-token: ${{ secrets.BOWRAIN_AUTH_TOKEN }}
- run: make l10n-extract
- uses: neokapi/kapi-action@v1
  with:
    command: up
- run: make l10n-compile
```

`setup-kapi` installs the **released** CLI and the bowrain plugin from the
registry rather than building either from the checkout, so the nightly is a test
of the product rather than of the working tree. Both are pinned to one version,
and the pin is what carries a new CLI or plugin into the nightly. `latest`
resolves final releases only, so a release candidate needs a pin. The same pair
is in `push-content.yml` and in `.github/actions/pull-translations`: change the
three together. `kapi-action` runs the convergence verb and reports; the
workflow delivers.

A push (`push-content.yml`) and a convergence run never run at the same time.
Their jobs share the concurrency group `bowrain-content`, so one waits for the
other. Each workflow also has a group of its own: a newer push replaces an older
one, also one that waits, and convergence runs line up one after the other. The
shared group therefore holds two jobs at most, one that runs and one that waits.

A push needs no retry in the workflow. While the server gives no response, such
as during a deployment, kapi sends a request again for up to two minutes.

The two non-standard steps are the pipeline's own build stages, run here for the
reason they exist at all: `kapi.yaml` may not name a subprocess. `make
l10n-extract` comes first because the collections that declare
`i18n/**/*.kbf.json` catalogs take them from the extractors, which produce them
from React source: build artifacts, gitignored by design, so a run from a clean
checkout would carry nothing for them. Source catalogs only: the target side is the loop's job, and target drift must never gate a push.

### Pulling translations before a build

Every workflow that ships a product (the web and ctrl deploys, the
server images and the release) runs `.github/actions/pull-translations` first.
It installs the same pinned CLI and plugin as the convergence loop, extracts
the source catalogs, reads the project's context, runs `kapi pull` and compiles
what it wrote. A run without the `BOWRAIN_AUTH_TOKEN` secret skips the pull
and builds with the committed translations.

The action sorts a failure by whether the commit being built carries it:

| Failure | Result |
| --- | --- |
| The pinned kapi or plugin does not install | the job fails |
| The pinned kapi does not load `kapi.yaml` (`kapi config name -p kapi.yaml`, which reads `kapi.yaml` without contacting the server) | the job fails |
| Node, Go or `make l10n-extract` fails | the job fails |
| The server cannot be reached, or refuses the token (HTTP 401 or 403) | the build carries the last known translations, or the committed ones, and warns |
| `kapi pull` holds a translation back | the string keeps what its file held, and the job summary names it |
| `kapi pull` cannot read the project's context | the pull checks each translation without the voice profiles and terms, and warns |
| The compile does not finish | the build carries the committed translations and warns |

A failure of the first kind fails again on a rerun, and only a change to the
repository fixes it: a `kapi.yaml` the pinned release does not accept, or a pin
that names no release. Building on would ship the committed translations as if
the server were down. Each one ends the job with an `::error` that names the
step and the reason. A failure of the second kind depends on the server's state
or on how far the translations have come, so it never blocks a build. An
expired or revoked token is in this group: the secret is not part of the
commit, and kapi reports a refused sign-in with the same exit code as other
pull failures.

### The extract root is declared, and moving it re-keys a surface

A catalog records the source file it came from, and that path is two things at
once: what a reviewer reads in bowrain, and the document's identity: it spells
`doc.path`, `doc.id` and every block id under it.

Left to the working directory it is only the first of those. A surface whose
`--src` reaches outside its own package records
`../../apps/bowrain/frontend/src/App.tsx`, which names a real file only to
someone who knows where the extract ran; bowrain, holding the catalog and not
the checkout, showed a reviewer a row reading
`apps/bowrain/frontend/src/App.kbf.json`, a path that looks like a repository
path and is not one. So the two surfaces whose roots cross packages declare
`--source-root` at the repository root (`KAPI_DESKTOP_SOURCE_ROOT`,
`BOWRAIN_APP_SOURCE_ROOT`), and every path they record means the same thing read
from anywhere. `ctrl`, `emails` and `landing` scan only their own
`src/`, where the working directory already is the root, so they declare nothing.

**Declared, never derived.** A root inferred from the common ancestor of
whatever globs matched would make every block id a function of which files
happened to exist: add a `--src` reaching one level further up and the whole
collection re-keys, silently. A root someone wrote down moves when they move it.

Moving one is therefore a data decision, not a flag change. Every block id
changes, and a push declares an item's key set rather than diffing ids, so the
old ids read as removed and the new ones as added: the item is rewritten rather
than migrated, and each block starts again with no target, no review state and
no history. The surface's stored blocks are reset with it
(`bowrain-infra/docs/runbooks/data-reset.md`). What does *not* move is the
message hash, taken over the text and its descriptor and never over the path, so
no translated catalog entry is orphaned and the loop refills from content
memory.

This is the one in-repo kapi invocation that binds the root project manifest against the
server venue. Everything else must isolate itself per the contract in CLAUDE.md.

Three steps sit between `kapi up` and delivery, in this order.

The first counts what `kapi up` sent back, the loop's return leg for unit
decisions. `kapi up` records the server's approved decisions in the project's
decision ledger and, when it ends, sends those operations to the Bowrain
project, where the next run and every checkout read them. The step reads the
`context` record of the run's output: `sent` is the count, and a `send_error`
or `not_read` fails the job. What was not sent stays recorded, and the next
run sends it.

The terminology return leg needs no step: the concept pull merges approved term
decisions into the terms bundle itself, upsert-only and byte-stable, so a night
with no new decisions writes nothing.

`make l10n-compile` is the pipeline's third stage, and it runs here rather than
only on a developer's machine because no runtime loads a catalog: the SPAs and
the landing page load compiled dictionaries, the transactional emails rendered
per-locale HTML, the Go binaries embedded MO. A night that delivered catalogs
alone would leave every surface compiled from them behind until someone ran
`make l10n` by hand. It reads what the loop materialized, so it runs after the
return leg and before the gate, which classifies the compiled dictionaries and
the per-locale renders as owned output alongside the catalogs they come from.

`scripts/check-loop-output.sh` then reads what the run wrote, which is why it
runs last. It separates derived artifacts from the agent rules that kapi
writes and treats every other change git reports as foreign. The project
store lives outside the checkout. This repository tracks `.kapi/rules.md`
and ignores the other files under `.kapi/`. The nightly runs the check
with `--hold-back`. It removes each defective leaf from the artifact and
names it in the step log, the job summary and the pull request. The run
delivers the rest of the changes. Every runtime that
reads this tier falls back to the source string for a key it cannot find, so a
withheld string reads as the pending work it is.

Some defects have no leaf to remove: an artifact that does not parse, a
narration sidecar that stopped overlaying its master scene for scene, and a
leaf whose removal would empty its artifact, which is the erasure `make
l10n-collapse-check` reads. With `--hold-back`, the check holds back each target
language that has such a defect or an undecided removal. Each of its files goes
back to what HEAD has, a file HEAD lacks is removed, and the check reads what is
left again. The other languages are delivered, with the strings withheld from
them in every pass. The step log, the job summary and the pull request name each
held language and the reason. `make l10n-loop-locale-paths` says which files
belong to which language. A defect in every target language, in a build-tier
artifact, or beside a foreign file refuses the run by name, and the nightly goes
red. A bare run holds nothing back, because a
reading is not a run. The gate also refuses
anything foreign: an indiscriminate delivery would otherwise carry a source edit
into main with no review and no CI.

The gate does not require the run to have decided anything. A night that
converged and approved nothing is the ordinary night for a repository whose
source moves daily and whose reviewers approve in batches. What the run brought
home to the context is reported by the step that counts the operations `kapi up`
sent to Bowrain.

It does require a decision behind a **removal**. A rewrite carries content to
read; a deletion carries none. The nightly passes the number of operations
`kapi up` sent as `--decisions`, and a catalog or a sidecar that
disappeared in a run that shared none is an erasure. A run that brought
decisions home may remove an owned artifact, which is how a narration sidecar
that became identical to its source is dropped. The decisions account for the
removal only: the content of every other artifact the run wrote is still read.

Delivery is `scripts/bowrain-deliver.sh`. It sends what survives the gate to
Bowrain, against the commit the run checked out, through the project's forge
connector. Bowrain commits the files as its GitHub App on the connector's
delivery branch (`bowrain/translations`) and opens or refreshes the one pull
request from it against main, titled "Converged content from Bowrain". A person
reads approved wording before it ships, and because the App made the commit,
the pull request's checks start without approval. Bowrain accepts the files
and delivers them in the background, and the script polls the delivery until
it ends, then logs whether it opened the pull request, updated it, or changed
nothing because the files already match. A night that brought nothing home
sends nothing. Both scripts carry a `--self-test` that runs in the
repo-guards job, because nothing on a pull request exercises either of them.

The connector is `auth: app` with `delivery_only: true`, bound to the dogfood
project in the `bowrain-hq` workspace, whose installation of the App covers
this repository. Delivery-only means Bowrain does nothing else with the
repository: a push to main ingests nothing, and a convergence run on the
server delivers nothing through the connector. The content comes from `kapi up`
in CI, and the connector only carries it. A workspace owner creates it once:

```bash
curl -X POST "https://app.bowrain.cloud/api/v1/bowrain-hq/connectors" \
  -H "Authorization: Bearer $BOWRAIN_AUTH_TOKEN" -H "Content-Type: application/json" \
  -d '{"type": "forge", "config": {"auth": "app", "delivery_only": "true",
       "repo": "https://github.com/neokapi/neokapi.git", "branch": "main",
       "project_id": "uek630Q5", "name": "neokapi",
       "pr_title": "Converged content from Bowrain"}}'
```

The answer's `id` is the `BOWRAIN_DELIVERY_CONNECTOR` variable below.

### What CI needs configured

Nothing is created by this repository; both already exist and are referenced by
name.

| Kind | Name | Used by | Purpose |
| --- | --- | --- | --- |
| Secret | `BOWRAIN_AUTH_TOKEN` | `converge-content.yml` | a `bwt_` workspace API token of a member who manages connectors; `setup-kapi` exports it as the CLI's auth (`KAPI_SERVER_TOKEN`), and the delivery sends it to Bowrain |
| Variable | `DOGFOOD_SYNC_ENABLED` | `converge-content.yml` | must equal `true` or every job skips; no secret is read and no content moves |
| Variable | `BOWRAIN_DELIVERY_CONNECTOR` | `converge-content.yml` | the id of the delivery-only forge connector above |

`l10n.yml` needs neither: it uses the built-in `GITHUB_TOKEN` and never talks to
a server. Unsetting `DOGFOOD_SYNC_ENABLED` disarms the dogfood completely and
reversibly.

## What is left, and why each one survives

| Piece | One-line justification |
| --- | --- |
| `l10n-extract` (and the extractors under it) | The execution trust AD: a `kapi.yaml` may not name a subprocess |
| `l10n-context-import` | pulls the project context from Bowrain into the local store before the run |
| `l10n-compile` | compiles catalogs into dictionaries for apps, HTML for emails and embedded MO files for Go |
| `l10n-converge` | the loop itself, one `kapi up` over the whole project manifest |
| `l10n-build` | the build tier with no loop in it: what the byte gate regenerates and what a pull request may safely have committed back |
| `l10n-pseudo` | `qps` is a correctness probe, not project content, so it is not a target language |
| `i18n-catalogs` | the Go binaries' embedded MO is build output, and `//go:embed` resolves at compile time, so it is a build prerequisite rather than a stage anyone runs by hand |
| `l10n-verify` / `l10n-derived-paths` | a generated-vs-source gate over the build tier, and its single source of truth for what that set is |
| `l10n-loop-owned-paths` / `l10n-owned-paths` | the target tier, and the union the erasure gate and the delivery step classify against |
| `l10n-report` | coverage and placeholder parity over the target tier, reported and never gating |
| `l10n-content-pairs` | what each derived artifact derives from, defined once for the report and the gate |
| `l10n-content-check` | the soundness question over the whole committed tier: the standing burndown of what is already in git |
| `l10n-collapse-check` | existence, not coverage: a catalog that carried entries may not come back empty, asserted in the walk that produced it |
| `l10n-review-export` | emits the lossy interchange views (TMX/CSV) a human reviewer asks for; read-only, and wording is still decided in the ledger |
| `l10n-extract-warnings-check` / `l10n-extract-warnings-baseline` | an extractor warning is text that ships untranslated or keys unstably, and a ratchet stops new ones without failing on the ones already in the tree |
| `l10n-orphans` / `l10n-orphans-report` | content memory matches on text, so an entry whose source string is gone is wording any surface can pick up again, and the only safe version of keeping it is seeing it |
| `l10n-stale-report` | a scope-addressed catalog keeps a translation attached to its scope when the sentence under it is rewritten, and git is the only record of what it was a translation of that survives a clone |
| `scripts/l10n-autofix.sh` | the deterministic-regeneration commit; nothing standard commits the output of a stage that is not kapi's |
| `make l10n-extract` in the dogfood workflow | the loop cannot carry collections whose source catalogs do not exist yet |
| `make l10n-compile` in the dogfood workflow | a night that delivered catalogs alone would ship every runtime compiled from the previous one |

Anything not in that table should not exist. If a new surface needs a new make
target, ask first whether `kapi.yaml` can declare it instead; it usually can,
and then the answer is a collection, not a target.
