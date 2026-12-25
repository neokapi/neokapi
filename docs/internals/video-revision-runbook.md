# Video revision runbook: up-first scene and demo revision (2026-07)

The scene and demo revision of 2026-07 moved every asset below toward the
current CLI surface (`kapi up`, the ship gates, the `exec` raw layer). This
runbook maps each asset to its re-record decision, the infrastructure the
session needs, the Norwegian narration status, and the publish step.

Every command line in the revised scenes was verified against `bin/kapi` (see
"Verification" below). Authoring and recording are separate passes; this
runbook drives the recording.

Re-record vocabulary:

- **re-dub**: narration text changed, captured screen content still valid:
  re-run TTS + re-render (`make harness-videos`) from the existing captures.
- **re-capture**: commands, beats, or on-screen output changed: full
  `make harness-videos-staged` pass for the asset.
- **record-first-time**: no published capture exists yet.

## P1: gate / up assets

| Asset | What changed | Re-record | Infra | Norwegian (nb) | Publish |
| --- | --- | --- | --- | --- | --- |
| `web/walkthroughs/kapi-up-loop` (NEW) | New scene: `up --plan` → `up` (produce, park) → `status --review` → `check --ship` exit 3 → `apply` → `check --ship` exit 0 → `status` shippable. The gate-blocks-then-clears asset. | record-first-time. `mode: video`: a curated VHS tape must be authored under `web/scenes/kapi-up-loop/` at record time (the generator does not emit tapes for video mode). Full command sequence verified natively end to end. | none: offline content memory only, no provider, no server. | n/a: walkthrough scenes carry no nb narration | `make harness-videos-staged` → `make publish-cdn-videos` |
| `web/walkthroughs/kapi-project-workflow` | Restructured: leads with `kapi up` with `status` before/after; `ls` replaces `add` (a bare `add` records no target template, so coverage would not derive); `run`/`merge`/`extract` are now the closing "under the hood" beats; project manifest flow renamed `tm-recycle` (no-shadowing rule). Commands + narration + structure. | full re-capture + re-dub | none: offline content memory path | n/a | `make harness-videos-staged` → `make publish-cdn-videos` |
| `web/walkthroughs/kapi-under-the-hood` (NEW) | New plumbing-track scene: `exec recycle` (one tool), `run leverage-check` (one composed pass), `extract` → `merge -i` (interchange); each beat mapped to what `up` automates. Pairs with the docs page `/kapi/direct-execution-layer` (authored in parallel). | record-first-time | none: offline content memory + deterministic qa | n/a | `make harness-videos-staged` → `make publish-cdn-videos` |
| `harness/demos/bowrain-cli-getting-started` | Narration only: `status` callouts for the server / terms / venue lines, `up` prints its venue first, `--plan` mention. Script/commands unchanged. | full re-capture recommended: the narration points at the venue banner and the status server/terms/venue lines, so the capture must visibly show them. | server-stack: compose (Keycloak + bowrain-server), `make harness-seed` | n/a | `make harness-videos-staged` → `make publish-cdn-bowrain-videos` |

## P2: revised kapi assets

| Asset | What changed | Re-record | Infra | Norwegian (nb) | Publish |
| --- | --- | --- | --- | --- | --- |
| `web/walkthroughs/kapi-review-and-approve` | Closing gating-consequence beat added (`check --ship` exits 3 until the decision lands; points at kapi-up-loop). Comment beat renders in the tape. | re-capture tape + dub the new closing line; existing narration lines unchanged | none | n/a | `make harness-videos-staged` → `make publish-cdn-videos` |
| `web/walkthroughs/kapi-pseudo-translate` | Pre-flight framing in narration; closing beat now points at `kapi translate` / `kapi up`. | re-capture tape + re-dub | none | n/a | same |
| `web/walkthroughs/kapi-terminology-pretranslation` | Command change: the retired top-level term-check spelling → `kapi exec term-check`; narration framed as the front half of `up`'s default flow. | full re-capture + re-dub | none | n/a | same |
| `web/walkthroughs/kapi-terminology-checks` | Same command change; narration ties term-check to `up`'s bound checks and the gate. | full re-capture + re-dub | none | n/a | same |
| `harness/demos/kapi-desktop-flows` | Narration re-framed: built-in default flow is the zero-config hero; project flows are the escape hatch. Beats/screens unchanged. | re-dub (full oneshot track) + re-render | none | regenerate with the dogfood loop; three scenes recovered from the content memory, the re-framed rest pending (EN fallback in demo.nb.yaml) | same |
| `harness/demos/kapi-desktop-projects` | Narration: per-locale ladder (drafted → translated → reviewed) toward the gate; "Bring up to date" as the project's one main action. | re-dub (full oneshot track) + re-render | none | regenerate with the dogfood loop; ids `project-home`, `content`, `outro` pending in the content memory (EN fallback in demo.nb.yaml) | same |

## P3: bowrain assets

| Asset | What changed | Re-record | Infra | Norwegian (nb) | Publish |
| --- | --- | --- | --- | --- | --- |
| `harness/demos/bowrain-desktop-automations` | Narration: these automations are what a server-run `kapi up` executes (server-driven convergence). | re-dub + re-render | none | n/a: no nb block | `make harness-videos` → `make publish-cdn-bowrain-videos` |
| `harness/demos/bowrain-web-correction-loop` | Narration: kapi's checks are project-local; Bowrain versions them for the organisation. | re-dub + re-render | none | n/a | same |
| `harness/demos/bowrain-web-review` | Narration: single-player `status --review` / `apply` loop vs the team review surface; outro ties the round trip to the same review state. | re-dub + re-render | none | n/a | same |

## Record-first-time guardrails scenes

| Asset | What changed | Re-record | Infra | Norwegian (nb) | Publish |
| --- | --- | --- | --- | --- | --- |
| `web/walkthroughs/kapi-keep-source-on-brand` | Commands corrected to the current surface: `kapi check <file> --profile-file` carries the file-vs-profile check; `kapi voice rewrite` is stdin/`--input-text` term substitution (no `--diff`, no file positional). Former kit seeds (`product-page.md`, `voice.yaml`) did not exist in the playground kit, both are inline fixtures now, verified natively. Missing `.md` prompt file authored (was blocking embed regeneration). | record-first-time; `<PendingMedia>` is live on the public docs | none: offline voice checks | n/a | `make harness-videos-staged` → `make publish-cdn-videos` |
| `web/walkthroughs/kapi-rewrite-content` | The retired top-level `kapi rewrite` replaced by the inspect → apply pipeline (`inspect --jsonl`, `apply --dry-run`, `apply`, `check`), with real revisions baked into the change-set fixture (verified against `kapi inspect`). The pre-existing missing-`.md` issue was still true; the `.md` prompt file is now authored on this branch. | record-first-time | none: no AI provider needed by any step | n/a | same |

## Verification performed

- `bin/kapi` built with `make build` (ICU 78 pkg-config). Every
  scene command run in isolated sandboxes (`KAPI_NO_PROJECT`/`KAPI_CONFIG_DIR`/
  `XDG_*`/`KAPI_PLUGINS_DIR_ONLY` per CLAUDE.md) with fixtures matching the
  scene files: the full kapi-up-loop sequence (park → worklist → exit 3 →
  apply → exit 0 → shippable), the restructured project-workflow sequence
  (`up` converges in one pass; `run`/`merge`/`extract` beats), the
  under-the-hood beats (`exec recycle`, composed `leverage-check` flow,
  `extract` emitting `out/messages.json.en-to-fr.xliff`, `merge -i`), the brand
  check/rewrite beats, and the inspect → apply pipeline (hashes in
  `edits.jsonl` are the real ones).
- All changed/created scene and demo YAMLs parse (yq; PyYAML is absent on this
  machine).
- Retired spellings grep clean across `web/walkthroughs/` and `harness/demos/`
  (excluding `_retired/`): no retired verbs, no top-level raw-tool spellings,
  no retired count/check/report/analysis tools, no flowless `kapi run`.
- Embeds regenerated for the changed and new walkthrough ids via
  `scripts/walkthrough-gen/gen.ts` (smoke contracts synced by the generator).

## Desktop demo app: vocabulary sweep (2026-08-22), recording deferred

The recording-only desktop app (`apps/kapi-desktop/frontend/src/demo/`) is what
the `kapi-desktop-*` walkthroughs show on screen. Its copy and sample data were
swept to the fixed vocabulary. Two on-screen paths were also wrong: the demo
listed named stores under directories with the retired names, where
`namedResourceDir` puts them under `terms/` and `memory/`
(`apps/kapi-desktop/backend/memory.go`). Every published desktop capture
therefore shows a directory that does not exist.

Authoring is done; **no recording was performed**. Narration needed no change.

| Asset | What changed on screen | Re-record | Infra | Publish |
| --- | --- | --- | --- | --- |
| `harness/demos/kapi-desktop-{config,content,flows,projects}` | Not known to show the changed screens, but all five demos boot the same `demo.html` entry. | spot-check each capture's opening frames for the home copy before deciding; re-capture only those that show it | none | same |

Storybook fixtures were swept in the same pass and are **not** recorded, so they
carry no re-record debt.

## Bowrain project screens and the desktop Preview (2026-10-31), scripts only

A Bowrain project opens on its Map, and its sidebar adds Rules: the Map, the
Reader and Rules (the team queue and Kept by) in the browser. On the desktop,
Share's Preview reads the Bowrain server when `kapi.yaml` names one and this
Mac is signed in to it, and this Mac otherwise. The scripts below are
authored; **nothing was captured, narrated or rendered**. The scripts are
reviewed before any capture.

| Asset | What changed | Re-record | Infra | Norwegian (nb) | Publish |
| --- | --- | --- | --- | --- | --- |
| `harness/demos/kapi-desktop-context` | New `preview` beat after `share`: Preview opens on the Map tab, then the Rules tab with Kept by listing the rules kept earlier in the walk. Earlier beats unchanged. | re-capture (the walk gains a beat) + re-dub (one new narration line in the oneshot track) | none: the sample project, no server | n/a: no nb sidecar | `make harness-videos-staged` → `make publish-cdn-videos` |

## kapi up summary lines (2026-11-22), scripts only

A `kapi up` pass line lists what the pass drafted, recycled or held for
review, for example `pass 1 done · drafted 97 · recycled 23 · waiting for
review 60`. The count of units written to target files appears on the
`materialized` line and in the summary as `produced N`, beside
`waiting for review N`. `kapi status --json` carries an `at_least` object per
language, and `kapi up --plan` names the AI provider. Every asset below shows
these lines. The scripts are updated; **nothing was captured, narrated or
rendered**. Each scene was run on `bin/kapi` with the `demo` provider, and no
scene command fails.

| Asset | What changed on screen | Re-record | Infra | Norwegian (nb) | Publish |
| --- | --- | --- | --- | --- | --- |
| `harness/demos/kapi-bilingual-workflow` and `web/walkthroughs/kapi-bilingual-workflow` | `kapi merge` reports `memory_new=1 memory_updated=4` in place of `memory_new=5` | re-capture; narration unchanged | none | unchanged | same |
| `web/walkthroughs/kapi-up-loop` | `kapi up` shows `recycled 3 · waiting for review 3` and `produced 0`. Its narration now says that kapi up holds the three French translations for review. A closing `kapi up` step writes them to `messages.fr.json` (`produced 3`) | record-first-time | none | n/a | `make harness-videos-staged` → `make publish-cdn-videos` |
| `web/walkthroughs/kapi-project-workflow` | `kapi up` shows `produced 3` on the pass line and in the summary | re-capture; narration unchanged | none | n/a | same |
| `web/walkthroughs/kapi-under-the-hood` | `kapi merge` reports `memory_updated=3` in place of `memory_new=3` | re-capture; narration unchanged | none | n/a | same |
| `web/walkthroughs/kapi-explain-prompts` | the prompt gains a section with the block's key, given as context | re-capture; narration unchanged | none | n/a | same |
| `harness/demos/bowrain-cli-getting-started` | `kapi up` pass lines, read from `host/upprogress.go` and not run | full re-capture; narration unchanged | server stack + `make harness-seed`; build `bin/kapi-bowrain` from the same commit as `bin/kapi`, or `kapi up` refuses the server run | n/a | `make harness-videos-staged` → `make publish-cdn-bowrain-videos` |

The other scripted demos and walkthroughs print the same output apart from
paths, ids and timings. In `kapi-overview`, `kapi tools` now lists the tools in
a stable order.

## Known gaps / follow-ups

- **Browser-only steps.** The wasm build mirrors the native command set
  (`cli.BrowserCommandSet`), and only the verbs that need a subprocess, the
  keychain, the network or a socket (`plugin`, `models`, `credentials`,
  `telemetry`, `update`, `mcp`, `engine`) are stand-ins there. Scene steps that
  need AI, the network or SQLite stay `offline: false` (tape + narration only),
  and kapi-up-loop ships a pre-produced embed subset.
- **Run the W7 snippet verifier before publishing** (`make docs-verify-snippets`
  needs the wasm build + web deps); the synced smoke contracts follow the
  existing skip-list conventions (`.tmx` fixtures etc.).
- The desktop demo app's vocabulary sweep (section above) is authored but
  unrecorded.
