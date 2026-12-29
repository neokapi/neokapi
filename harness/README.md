# kapi demo harness

The harness records narrated kapi demonstrations. Claude Code demos run a
headless session with the kapi plugin, capture its transcript and output
artifacts, synthesize narration, and compose the video with
[Remotion](https://remotion.dev). Shell demos execute authored commands, and
app demos record a running application.

Recordings use real kapi commands and project infrastructure. Screenshots show
the resulting artifacts.

## What it produces

One narrated 1080p video per demo in `out/<id>.mp4`. Each video is structured as:

a title card, terminal replay, artifact views and a closing card. The
British-English narration is captioned in the lower third. Scenes use fades
and slides between artifact views. The closing card provides a next action
and reference. See [The frame grid](#the-frame-grid) for dimensions and
[The beat fields](#the-beat-fields) for scene presentation options.

## The demos

Every directory under `demos/` (bar `_retired/`) is one demo, and a page on one
of the documentation sites embeds each recording or shows a placeholder for it.
Remove a demo when its last page goes. **shell** marks a scripted shell demo and
**desktop** one recorded against a running app.

| id | What it shows |
|----|----------------|
| `05-ai-checks-guardrail`          | **shell.** `kapi check` finds a missing placeholder and a translated product name in a German file |
| `09-toolbox-find-replace`         | **shell.** `kgrep` finds a product name in Word, Excel and Markdown files, and `ksed` changes it |
| `kapi-bilingual-workflow`        | **shell.** Texts sent to a translator as XLIFF, with older translations filled in, and merged when they come back |
| `kapi-ai-wrote-it`               | **shell.** A Word file that an AI wrote: `kapi check` finds seven places that go against the project's word rules, and `kapi fix` corrects them. No page shows it yet |
| `kapi-cli-first-project`         | **shell.** A project set up in the terminal, two suggested rules kept, and one page corrected |
| `kapi-desktop-projects`          | **desktop.** A folder of help pages opened as a project and translated into French. Runs one real translation with the Claude Code of the Mac it is recorded on |
| `kapi-desktop-review`            | **desktop.** The French texts of a store read in their place: one corrected, one approved, and the rest approved together |
| `kapi-desktop-config`            | **desktop.** An AI model connected at the first start: Claude Code, or a key |
| `bowrain-cli-getting-started`    | **shell.** Your content stays in your repository: `kapi init` connects it, `push` moves the source up, and `kapi up` runs the loop on the server and pulls the results back |
| `kapi-pseudo-translate`          | **shell.** `kapi pseudo-translate` makes a test copy with longer texts, and the app page shows a button that is too narrow |
| `bowrain-desktop-automations`    | **desktop.** A rule fires on push, a run is started on camera, and what needs a person waits in review |
| `bowrain-web-editor`             | **desktop.** One block edited over the rendered page, a memory match applied in a click, and the same file in the next language |
| `bowrain-web-review`             | **desktop.** Two people, one queue, and the server refusing an approval of its author's own work |
| `bowrain-web-governance`         | **desktop.** One concept's record, the memory that answers for its wording, and that wording reaching the editor |
| `bowrain-web-correction-loop`    | **desktop.** Corrections that recur become a suggested rule, shown where the project writes the word, and it is kept in the workspace's terms |
| `kapi-desktop-context`           | **desktop.** Rules that two assistants suggested in the sample store, kept in Review, then what an assistant reads for a file |

`vpx tsx src/cli/stills.ts <id>` renders the frame each scene settles on, in both
themes, for a look before the whole video is rendered.

### Scripted shell demos (no Claude)

A demo can set `terminal: shell` with a `script:` of commands instead of a Claude
`prompt`. The commands run for real in the sandbox (via `sh -c`, so globs expand)
and their output is recorded deterministically — no live `claude`, no billing, no
Gemini. The renderer frames them as a plain terminal (a `$` prompt, no Claude
banner or tool-call chrome) and the title/outro cards use the kapi-only lockup
(`brand: kapi`). A session starts at the top of the window. Everything else — the macOS window, captions, voice-over, artifact
spotlights — is identical to the Claude demos. `09-toolbox-find-replace` is the
reference example.

Each take has a data folder of its own for kapi, empty at the start, and the
recording shows the folder's usual place on a Mac.

These manifest keys belong to this class:

- `fixturesFrom: samples/<name>` seeds the sandbox from a committed sample
  project instead of the demo's own `fixtures/`, so the tree in the recording is
  the tree a reader clones. A path that does not exist fails the capture rather
  than producing an empty sandbox.
- `project: true` turns project manifest discovery back on for a sandbox that *is* a
  kapi project, so the commands read the way a user types them instead of each
  carrying `-p`. The sandbox lives in `os.tmpdir()`, outside the repo, so the
  dogfood project is unreachable from it and the rest of the isolation contract
  still applies.
- `expectExit:` on a single `script` step declares the exit code — or codes — the
  command is recorded for. Every step is expected to exit 0 unless it has
  this key, and a step that exits any other way fails the capture stage by name,
  so a broken take cannot be narrated, rendered or published. Declare the
  exception where the non-zero result *is* the beat:

  ```yaml
  - command: kapi check            # a gate that must fail on camera
    expectExit: 3
  - command: kgrep mooring *       # "found nothing" is a legitimate answer
    expectExit: [0, 1]
  ```

  The exit code must match the declaration: a step expecting 3 also fails
  capture if it exits 0. Every nonzero exit is displayed as an error in the
  recording, including expected failures.

- `columns: 84` runs every command in a pseudo-terminal of that width, so kapi
  fits its tables to the window. The window has room for 87 characters.
- `keys: [k, k]` on a step types one line for each question the command asks.
- `clear: true` on a step clears the window before the command.
- `before:` on a step runs a command first that is left out of the recording. It
  is for what another person does meanwhile, such as a translator who fills in a
  file. State it in a comment in `demo.yaml`; it must exit with 0.

A narration scene types its commands on spoken words with `enter`, in the table
under [The beat fields](#the-beat-fields). `kapi-cli-first-project` uses all of
these keys except `fixturesFrom` and `before`.

## How it works (pipeline)

Each demo is a folder under `demos/<id>/` with a `demo.yaml` manifest, a `fixtures/`
directory (the starting project Claude works on), and the narration script inline in
the manifest. The orchestrator runs four idempotent stages:

1. **capture** (`src/driver/capture.ts`) — copies `fixtures/` into a sandbox *outside
   the repo* (so Claude doesn't pick up this repo's `CLAUDE.md`), drops in a short
   `CLAUDE.md` with the way to call kapi, then runs:
   ```
   claude -p "<prompt>" --output-format stream-json --verbose \
          --permission-mode bypassPermissions --model sonnet \
          --plugin-dir <kapi-claude-plugin>
   ```
   The stream-json transcript is normalized into `public/<id>/capture.json`. (MCP demos
   instead pass `--mcp-config` running `kapi mcp` and disable Bash.)
2. **artifacts** (`src/driver/artifacts.ts`) — Playwright screenshots the visual
   results from the sandbox snapshot (rendered HTML before/after, or kapi JSON output
   rendered into a styled report card). → `public/<id>/artifacts/*.png`
3. **narrate** (`src/narrate/synth.ts`): synthesizes the narration to audio, then
   transcribes it with whisper.cpp (token timestamps) into timed captions, and for
   a one-shot read aligns the transcript against the script to cut the track into
   measured scene spans. → `public/<id>/audio/*.wav` + `narration.json` +
   `captions.json`. See [Captions](#captions).
4. **render** (`src/remotion/`): writes `public/<id>/beats.json` from `demo.yaml`
   (the picture half of every scene: caption, crop, zoom, highlight, hold), then a
   Remotion composition replays the terminal, cuts to the artifacts, plays each
   desktop beat at its natural pace (holding the last frame when the narration is
   longer), captions the spoken words, and plays the narration. → `out/<id>.mp4`

The capture step is the only non-deterministic / billed part; once captured, artifacts,
narration and render reproduce deterministically from `public/<id>/`. A narration
that exists but has no captions yet is transcribed on the next narrate run
without a new TTS call.

For a desktop demo the natural order is narrate, then record: the recorder reads
the measured length of each beat's narration from `narration.json` and keeps the
beat on camera that long, so the recorded beat is about as long as the words over
it. A `hold:` on the scene in `demo.yaml` sets it explicitly. A walk can also wait
inside a beat for a word of its narration (`cue("choose", 11)`, read from
`captions.json`), so a click lands as the narration names it; the seconds are
the fallback when there are no captions. `clickOn(target, "choose", 11)` starts
the pointer early enough for the click to land on the word, and `pointAt` does
the same for a pointer that only shows something. The recorder reports a beat
whose acts take longer than its scene: the renderer plays such a beat faster, and
its clicks leave their words. Give the scene a longer `hold:`.

Kapi Desktop starts for each theme with an empty home: no project, no model and
no setting. A film that needs more has a function in `SETUPS`
(`src/driver/record-desktop.ts`), which runs off camera before the walk.
`windowWidth: 1024` in `demo.yaml` records a window of that width, drawn larger,
so the app's text can be read at the size of a documentation page.

The recording uses port 5174 for the frontend and 5175 for the backend. Set
`HARNESS_BRIDGE_PORT` to use another port for the backend.

## Narration backends (pluggable)

Secrets live in the **shared** `~/.config/neokapi/harness.env` (honours
`$XDG_CONFIG_HOME`) so every worktree reuses one `GEMINI_API_KEY`; a per-worktree
`harness/.env` (see `.env.example`) can override for one-off local tweaks. Default
is **Gemini TTS** (uses the same `GEMINI_API_KEY` as kapi), styled for a clear
British-English narrator voice. Narration pace/tone are committed code constants,
not env vars.

| `NARRATION_BACKEND` | Needs | Notes |
|---|---|---|
| `gemini` (default) | `GEMINI_API_KEY` | Neural TTS, prompted for a British narrator voice |
| `elevenlabs`       | `ELEVENLABS_API_KEY` (+ `ELEVENLABS_VOICE_ID`) | Studio quality |
| `openai`           | `OPENAI_API_KEY` | `gpt-4o-mini-tts` |
| `say`              | macOS only | Offline fallback, voice `Daniel` (en_GB) |

Switch with `NARRATION_BACKEND=elevenlabs pnpm run demo <id> -- --only=narrate --force`.

## Videos in other locales (`--locale`)

Demos carry their narration in English in `narration:` (the master — scene
structure, beats, holds and timing all come from it), and `demo.yaml` is
English-only. Translated narration lives in **generated** sidecar files next to
it — `demo.<locale>.yaml`, a content-memory-driven copy produced by the repo's
dogfood pipeline (the `l10n-*` make targets):

```bash
make -C .. l10n-demos    # regenerate the committed demo.<lang>.yaml sidecars
```

At load time the harness overlays a sidecar's translated narration text /
captions (and title/subtitle) onto the English master by scene `id`; sidecar
entries still identical to the English text are content memory misses (pending
translation) and fall back to English. Never hand-edit a sidecar or
author an inline `locales:` block (the loader rejects it) — corrections go
into the content memory seed `.kapi/memory/demo-narration-<lang>.memory.json`, then
regenerate.
Freshness is CI-gated by `make l10n-verify`.

Scenes without a translated override fall back to English — except for
published demos (`publishAs`), where the narrate stage requires full coverage
so a shipped video never mixes languages. Translations follow
`.kapi/voice.yaml` (nb override) and the project terms.

Select the locale with `--locale=<bcp47>` (or `HARNESS_LOCALE`) on the
narrate/render/publish stages. The default (`en`) keeps today's unsuffixed
filenames; any other locale suffixes every derived asset:

```bash
# Norwegian Bokmål pass for one published demo (after the English capture exists):
pnpm run demo kapi-desktop-projects -- --locale=nb --only=narrate,render,publish --theme=both
#   narrate → public/<id>/narration-nb.json + audio-nb/
#   render  → out/<id>-nb.mp4 + out/<id>-nb-light.mp4
#   publish → web/static/video/kapi/<publishAs>-nb-{light,dark}.webm (+ .jpg posters)
```

The docs `ThemedVideo` component automatically prefers the `-<locale>` asset
variant when the Docusaurus page locale isn't `en`, and falls back to the
English asset when the translated one hasn't been published.

Narration TTS is locale-aware: the Gemini style prompt and Live narrator
instruction ask for a native narrator in the locale's language (the kapi /
Bowrain pronunciation hints are kept in every language), and the voice can be
pinned per locale with `GEMINI_TTS_VOICE_NB` (likewise
`ELEVENLABS_VOICE_ID_NB`, `OPENAI_TTS_VOICE_NB`, `SAY_VOICE_NB` — the macOS
`say` backend *requires* a per-locale voice since its voices are
single-language).

Desktop walkthroughs: `--locale` is passed through to the recorder
(`record-desktop.ts` `uiLocale`), which persists the language on the recording
backend (wbridge `SetUILanguage`) and appends `&lang=` to the recording URL.
Note the screencast files are NOT locale-suffixed — a non-English recording pass
overwrites `public/<id>/screencast.*`, so record → render → publish one locale
at a time. Recording a genuinely translated UI additionally needs (in
`apps/kapi-desktop`) the recorder entry `real-main.tsx` to honor `?lang=` via
`loadTranslations()` and a compiled catalog at
`frontend/public/translations/<locale>.json`; until then a non-English pass
records the English UI with fully translated narration/captions.

## Usage

```bash
# one-time: put GEMINI_API_KEY in ~/.config/neokapi/harness.env, then:
# build kapi (with fts5+icu4c), regenerate the plugin bundle,
# register the harness-gemini credential, install Playwright Chromium
pnpm install
pnpm run setup

# run the whole pipeline for one demo (or `all`)
pnpm run demo 05-ai-checks-guardrail
pnpm run demo all

# run a single stage (each stage is idempotent; --force re-runs it)
pnpm run demo all -- --only=capture          # just the live Claude sessions
pnpm run demo all -- --only=artifacts,narrate,render
pnpm run demo 09-toolbox-find-replace -- --only=render --force

pnpm run list                                 # list demos
pnpm run studio                               # open the Remotion studio to preview

pnpm test                                     # unit tests (no kapi, no network, no stack)
pnpm run typecheck                            # tsc --noEmit
```

`make check` runs both.

Prerequisites: a logged-in `claude` CLI, Node ≥ 22, `ffmpeg`, Go + Homebrew `icu4c`
(for building kapi), and a `GEMINI_API_KEY` in `.env` for the AI demos.

### The TypeScript pin

The harness is a standalone pnpm project (`pnpm-workspace.yaml` with
`packages: []`), and its `typescript` devDependency is pinned to `~5.9.3`
instead of tracking the repo-wide TypeScript version.

Everything that bundles — `studio`, `render`, `videos`, and the render/publish
phases of `pnpm run demo` — goes through `@remotion/bundler`, whose esbuild
loader consumes the TypeScript **compiler API**: it reaches for `typescript.sys`
and `typescript.readConfigFile`. TypeScript 7.0 ships no compiler API at all, so
on 7.0 both are `undefined` and every bundle fails. The stable compiler API is
targeted for TypeScript 7.1, which no `@remotion/*` release runs on yet.

Upgrade trigger: **a `@remotion/*` release running on the 7.1 compiler API.**
At that point the pin is lifted and the harness rejoins the repo-wide TypeScript
version. Nothing else here needs 5.9 — `tsc --noEmit` type-checks the sources
under either major; the constraint is TypeScript as a *library* consumed by the
bundler.

## Adding a demo

1. `mkdir -p demos/<id>/fixtures` and add the starting project files.
2. Write `demos/<id>/demo.yaml` (see any existing demo). Pin output filenames in the
   `prompt` and point `artifacts[].path` at them. Keep prompts to the **reliable
   standalone** kapi surface: `translate`, `pseudo-translate`, `voice`, `terms`,
   `stats`, `formats`, `extract`, or the MCP tools.
3. `pnpm run demo <id>`.

`captures/`, `public/`, `out/`, `sandbox/` and `.env` are git-ignored. The authored
`demos/` are the source of truth — re-run the harness to regenerate everything else.

## The beat fields

A narration scene in `demo.yaml` is `id`, `kind`, `text` and, per kind, the
`artifact` or `beat` it shows. The fields below shape the picture under the
words. Every one is optional; a demo that sets none behaves as it always has.
The loader validates each against the scene kind it applies to, so a typo fails
the load rather than rendering a video that quietly ignores it.

| Field | Kinds | What it does | Default |
|---|---|---|---|
| `caption` | terminal, artifact, desktop | One line, the consequence of the beat, drawn as the chapter line above the window for the whole scene. The spoken words are captioned from the audio, so leave it out unless the line adds something the transcript does not. | none |
| `hold` | any | Seconds the scene stays on screen at least. The desktop recorder keeps the beat on camera this long; the renderer holds the last frame when the picture is still shorter. | the narration's measured length (recorder), the narration (renderer) |
| `crop` | desktop | Where the camera crops to: `{ selector: '[data-testid="x"]' }` (or a list; resolved against the live page once the beat's actions have settled, the union of their boxes) or a box `{ x, y, w, h }` in [0,1] window coordinates. See [Sizing a crop](#sizing-a-crop). | the walk's own region |
| `zoom` | desktop | A multiplier from 1 to 3 on the crop's fitted scale, for a region so small that the fitted scale clamps at 2.5. On any other crop it frames less than the region asked for, so leave it out. | 1 |
| `highlight` | terminal, artifact, desktop | What to draw attention to, hand-drawn by frame: `text: "FAILS"` (or a list; terminal lines containing it are marked as they appear; a bare string is this form), `selector: '[data-x]'` (desktop, and an artifact of source `html` or `url`, which also takes a list; resolved into a box when it is recorded), or `box: { x, y, w, h }` (desktop and artifact). | none |
| `through` | terminal, shell demos | The 1-based index of the last `script` step (command or comment) revealed by the end of the scene. Scenes that leave it unset reveal an even share between the anchors around them. | uniform reveal |
| `enter` | terminal, shell demos | The spoken word at the end of which the scene's command is entered: `enter: check`. The command is typed just before it, and its output appears just after. A scene with several commands takes a list, one word for each, in order; a word more for each of a step's `keys` types the answers on their words too. Needs `through`. | commands and output revealed evenly over the scene |

The demo's closing card takes two lines of its own:

```yaml
outro:
  line: Run the same check in CI.
  pointer: kapi check --ship
```

`line` defaults to the demo title and `pointer` to the brand's site.

One desktop beat, fully specified:

```yaml
  - id: findings
    kind: desktop
    beat: findings
    caption: One finding, anchored on the run that raised it.
    hold: 9
    crop: { selector: '[data-slot="review-findings"]' }
    highlight: { selector: '[data-slot="review-finding"]' }
    text: >-
      The checks layer shows the one finding the run raised, ...
```

And one terminal beat of a scripted shell demo:

```yaml
  - id: check
    kind: terminal
    through: 4
    enter: check
    highlight: { text: [FAILS] }
    text: >-
      Type kapi check. In one line, the number of items in the cart is missing.
```

Scenes in a row over the same output, or over the same artifact, show one still
picture, and only the marks change. A `docx` artifact with
`page: { x, y, w, h }` shows that part of the document's first page as
LibreOffice draws it (`soffice` must be on the PATH).

A selector crop or highlight is resolved by the recorder and lands in
`screencast.json` on the beat; a box is applied by the renderer as it is.
`beats.json` is regenerated from `demo.yaml` on every render, so a change to any
of these fields needs no new narration. Changing a scene's `text` or its id does:
the render warns when `demo.yaml` and `narration.json` name different scenes.

### Sizing a crop

The composition fits a crop region into the area between the chapter line and
the captions, which is wider than it is tall, and shows the whole window for
anything that does not fit at 1.15x. Height is therefore what binds:

| Target | A region crops when it is no taller than | and no wider than |
|---|---|---|
| `bowrain-web-*` (browser bar above the capture) | 0.71 of the window | 1.21 |
| every other desktop demo | 0.67 | 1.14 |

Two rules follow, and between them they cover every way a crop goes wrong:

- **Name the consequence, not the pane it sits in.** The row, the card, the
  chip, the dialog. An element whose classes size it to its parent (`h-full`,
  `flex-1`, `min-h-0`) is the window, so a crop over it does nothing;
  `scripts/check-walk-selectors.sh` fails on one. Where the app has no tight
  handle, add a `data-slot` to the component rather than writing a CSS path.
- **Leave `zoom` out.** The fitted scale already fills the frame with the
  region, so a multiplier above 1 shows *less* than the region the beat named
  and cuts its ends off the frame. It earns its place only on a region small
  enough that the fitted scale clamps at 2.5.

A region as wide as the window is the other half of the same problem: the
camera centres on it, and on a full-width row the centre is the empty middle.
Crop to the part that carries the wording, with a box where no single element
bounds it.

The recorder prints what the composition will do with every crop it resolves,
so an inert crop, a selector that matched nothing, and a zoom that cuts are all
visible in the record log rather than in the finished video.

## Captions

Every rendered video carries the spoken words as captions: one
`public/<id>/captions.json` per video (`captions-<locale>.json` for another
language), transcribed from the narration audio by whisper.cpp with token
timestamps, paged about every 1.2 s in the lower third with the word being said
emphasised. For a one-shot narration the same transcript is aligned against the
script (`src/narrate/align.ts`) to find where each scene's words begin, and the
track is cut into measured scene spans there; a scene's picture therefore
starts on its first word rather than on a word count.

whisper.cpp is built once, with `cmake`, into the user's cache directory
(`$XDG_CACHE_HOME/neokapi/harness/whisper.cpp`, `~/.cache/...` by default;
`HARNESS_WHISPER_DIR` overrides), with the `small.en` model for English and the
multilingual `small` model otherwise (`HARNESS_WHISPER_MODEL` overrides).
`HARNESS_CAPTIONS=0` skips transcription on a machine that cannot build it: no
captions file is written and a one-shot track is cut by word share.

## The frame grid

The docs embed a video at 800px wide, a 0.42 scale of the 1920x1080 frame, so
every size in `src/remotion/components/layout.ts` is the size a reader gets on
the page divided by 0.42. Key text keeps 142px from the sides and 178px from the
top and bottom; a window or screenshot keeps 100px from the top and bottom.

| Element | Size in the frame | On the page |
|---|---|---|
| Title | 120px | 50px |
| Title subtitle, prompt | 52px | 22px |
| Outro line | 64px | 27px |
| Outro pointer, chapter line | 44px | 18px |
| Captions | 46px | 19px |
| Terminal | 30px mono, 14 lines (10 with a chapter line) | 12.6px |

Check any scene at the page's scale with a still:

```bash
vpx remotion still src/remotion/index.ts <id> --frame=<n> --scale=0.42 --props='{"id":"<id>","themeMode":"light"}' out/<id>-light.png
```

Desktop apps are recorded at the frame size (1920x1080), so a full-window beat
shows the app at 1:1 and a region beat crops into it (up to 2.5x, or 3x with a
`zoom`) instead of up-scaling a smaller capture. The picture never plays slower than 0.8x: when
the narration outruns the beat, the beat plays at 1x and its last frame holds.

## Recording Bowrain Desktop (`target: bowrain-desktop`)

The desktop take hosts the real `backend.App` over its own wbridge and points it
at a running bowrain-server, exactly as the shipped app does.

## Recording the real bowrain web app (`target: web`)

Some demos (`bowrain-web-*`) record the real bowrain SPA against a running stack
instead of the kapi-desktop wbridge. Bring the stack up from the current branch:

```bash
make -C bowrain stack-up-web        # serves SPA + API at http://localhost:8080
```

Auth is a device-flow JWT planted as the `bowrain_session` cookie. A seed script
prints the token + the route params; pass them to the capture stage, e.g.:

```bash
BOWRAIN_BACKEND_URL=http://localhost:8080 \
BOWRAIN_SESSION_TOKEN=<jwt> BOWRAIN_WORKSPACE_SLUG=<slug> \
BOWRAIN_TERM_BLOCK_TEXT="<block source>" BOWRAIN_TERM_TEXT="<term>" \
  pnpm run demo bowrain-web-governance -- --only=capture --force --theme=both
```

The last two name the block the governance walk's closing beat films.
`VisualEditorLayout` docks the term sidebar for the block the terms store governs
and for no other, so the seed asks the server which block that is
(`ensureTermAnchor` in `scripts/seed-bowrain.ts`) and writes both values to
`harness/.env`. The walk steps to that block by its text and fails the take when
the sidebar is absent or names a different term, rather than filming the block's
content-memory matches under narration about terms.

### Beats in the phone app

A web demo can film some of its beats in the Bowrain phone app. The walk calls
`phoneBeat(id, { flow, word, at, seconds })`: a Maestro flow makes the gestures
on an iOS simulator, and the simulator records its own screen. The clip is cut
so that the gesture starts as the narration speaks `word`, or `at` seconds into
the beat. The scene draws a phone around the clip.

The simulator must be booted and hold a development build of the app that is
signed in to the same local server
([mobile.md](../.claude/skills/verify/mobile.md) says how to build and start
it). Name it with `PHONE_SIMULATOR=<id>`. A phone that folds has two displays,
so add `PHONE_DISPLAY=<id>` with the one to record:

```bash
xcrun simctl list devices booted
xcrun simctl io <id> enumerate
```

`phone.go(flow)` brings the app to a screen off camera. A decision made on the
phone is on the server when the next beat starts, so a walk can go back to the
web and show what it changed. To crop such a beat, give `crop` as a box in the
phone's screen, from 0 to 1. A selector finds nothing there.

### Two-user review (`bowrain-web-review`)

The review walk is recorded with two signed-in users. The camera is on the
first (Alice, `BOWRAIN_SESSION_TOKEN`); a second browser, off camera, is signed
in as another member of the workspace (Bob, `BOWRAIN_PEER_TOKEN`).

`seed-collaboration.mjs` makes both users, a project, a file, terms and content
memory. It sets the workspace separation-of-duties policy to `block`, grants Bob
the reviewer role scoped to the target locale, and has Bob write one target of
his own. That gives the walk
a list where the recorded user can approve what Bob wrote, is refused by the
server on what she wrote herself, and Bob can decide that one instead. The
refusal is a real 403 from `reviewSoD.vet`, shown in the item it refuses;
nothing about it is staged in the frontend.

```bash
node scripts/seed-collaboration.mjs > /tmp/collab.json   # both tokens, the project, the file and the language
# read the JSON and export the env it printed:
BOWRAIN_BACKEND_URL=http://localhost:8080 \
BOWRAIN_SESSION_TOKEN=<alice.token> BOWRAIN_PEER_TOKEN=<bob.token> \
BOWRAIN_PEER_NAME="<bob.name>" BOWRAIN_WORKSPACE_SLUG=<workspace> \
BOWRAIN_PROJECT_ID=<project_id> BOWRAIN_ITEM_NAME=<file_name> \
BOWRAIN_COLLAB_LOCALE=<locale> \
BOWRAIN_PEER_BLOCK_ID=<peer_block_id> BOWRAIN_SELF_BLOCK_ID=<self_block_id> \
  pnpm run demo bowrain-web-review -- --only=capture --force --theme=both
```

Without the two block ids the walk still records the list, one translation in its document and
one approval, and the two governance beats act on whichever item is selected.
