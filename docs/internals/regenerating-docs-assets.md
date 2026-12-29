# Regenerating documentation assets (videos, screenshots, scenes)

This is the maintainer runbook for re-recording and republishing every media
asset embedded on the three public surfaces:

| Surface | Path | Asset home |
|---|---|---|
| kapi docs + landing | `web` (baseUrl `/`) | the S3 + CloudFront CDN (`kapi/{video,img,models}/`) |
| bowrain landing | `bowrain/web/landing` | committed in `bowrain/web/landing/public/` |
| bowrain docs | `bowrain/web/docs` (baseUrl `/docs/`) | the S3 + CloudFront CDN (`bowrain/{video,img}/`) |

The ordered list for the 1.3 release, with what to check in each take, is
[re-recording the walkthroughs for 1.3](rerecord-1.3.md).

Both docs sites also serve a second channel built from `main`, at `/next/` and
`/docs/next/`. Assets are shared: a CDN object is referenced by URL from either
channel. See [documentation release
channels](docs-release-channels.md) for how the channels are built and deployed.

**Landing pages** carry their own committed images; nothing to regenerate
unless a screenshot in `public/` is replaced. Everything below is about the two
Docusaurus docs sites, whose video/image assets are **gitignored** and published
to the CDN bucket (`$CDN_BUCKET`, served at `$DOCS_CDN_URL`) by
`scripts/publish-cdn-assets.sh`; the sites reference them by URL via
`ThemedVideo` / `ThemedImage` / the Vision Lab (CI never records, never
stages; see `web/docs/contribute/implementation/repo/cdn-assets.md`).

## 0. One-time setup

```bash
# Shared Gemini key for narration (all worktrees read this; honours $XDG_CONFIG_HOME)
mkdir -p ~/.config/neokapi
printf 'GEMINI_API_KEY=...\n' > ~/.config/neokapi/harness.env && chmod 600 ~/.config/neokapi/harness.env

brew install vhs ffmpeg            # vhs records the walkthrough tapes
make build build-bowrain-plugin    # kapi + the kapi-bowrain plugin (fts5 + icu4c)
make harness-deps                  # harness node deps + Playwright chromium
cd harness && vpx tsx src/cli/run.ts --list   # sanity: list demos
```

The harness auto-detects the enclosing checkout as the repo. Narration
pace/voice live in committed constants (`harness/src/narrate/synth.ts`), never
in env.

## Asset inventory: what produces what

| Asset family | Embedded on | Produced by | Lands in |
|---|---|---|---|
| kapi walkthrough scenes (`web/walkthroughs/<id>.scene.yaml`) | `web/docs/walkthroughs/<id>.mdx` | `scripts/walkthrough-gen/gen.ts` emits the VHS tape and the playground embed from the scene spec; `vhs` records the tape in `web/scenes/<id>/` | `web/static/video/kapi/` |
| kapi shell recordings (`kapi-first-project`, `kapi-send-to-translator`, `kapi-rename-product`, `kapi-check-translation`, `kapi-pseudo-translate`, `kapi-ai-wrote-it`) | `kapi/get-started/first-project.mdx`, `kapi/bilingual-workflow.mdx`, `toolbox/overview.mdx`, `framework/checks/rule-checks.md`, `kapi/recipes/pseudo-translate.mdx`, `kapi/recipes/verify-content.mdx` | harness demos `kapi-cli-first-project`, `kapi-bilingual-workflow`, `09-toolbox-find-replace`, `05-ai-checks-guardrail`, `kapi-pseudo-translate`, `kapi-ai-wrote-it` (scripted shell; the last one draws a Word page with `soffice`) | `web/static/video/kapi/` |
| Kapi Desktop clips (`kapi-{connect-ai,translate-folder,keep-rules,review-translation}`) | `kapi/recipes/choose-a-translation-provider.mdx`, `kapi/get-started/add-languages.mdx`, `kapi/suggestions.mdx`, `kapi/recipes/review-and-approve.mdx` | harness desktop demos `kapi-desktop-{context,projects,config,review}` | `web/static/video/kapi/` |
| bowrain CLI videos (`/video/bowrain-cli/bowrain-cli-*`) | `connect/index.mdx` | harness demo `bowrain-cli-getting-started` (needs a server) | `bowrain/web/docs/static/video/bowrain-cli/` |
| bowrain web framed videos (`/video/bowrain-web/bowrain-web-*`) | `server/context-voice.mdx` | harness demos `bowrain-web-{editor,governance,review,correction-loop}` (need a server) | `bowrain/web/docs/static/video/bowrain-web/` |
| bowrain desktop framed videos (`/video/bowrain-desktop/bowrain-desktop-*`) | no page | harness demos `bowrain-desktop-{dashboard,automations}` | `bowrain/web/docs/static/video/bowrain-desktop/` |
| bowrain walkthrough scenes (`bowrain/web/docs/scenes/<id>/0N-*.webm`) | bowrain walkthroughs | committed recordings; no recorder is checked in, so a change means re-recording by hand and committing the file | `bowrain/web/docs/scenes/<id>/` |
| bowrain web screenshots (`/img/web-app/{light,dark}/*.png`) | `getting-started/` and `server/` pages | `make docs-screenshots` (`harness/scripts/shoot-docs-screens.ts bowrain`, from the seeded stack) | `bowrain/web/docs/static/img/web-app/` |
| Kapi Desktop screenshots (`/img/desktop/{light,dark}/*.png`) | `kapi/desktop/` pages | `make docs-screenshots` (`harness/scripts/shoot-docs-screens.ts desktop`, from the Kapi Storybook build), and [the `app` mode](#1b-kapi-desktop-screenshots-from-the-app) for the pictures of the whole app | `web/static/img/desktop/` |
| bowrain desktop screenshots (`/img/bowrain/{light,dark}/*.png`) | no page | same: no producer is checked in | `bowrain/web/docs/static/img/bowrain/` |

## 1. kapi docs

```bash
# walkthrough tapes (cheap, no AI/stack): regenerate from the scene specs, then record
node --experimental-strip-types scripts/walkthrough-gen/gen.ts --all
(cd web/scenes/<id> && vhs 01-*.tape)

# desktop tour, one at a time (each self-manages an isolated real stack via wbridge)
cd harness
for id in context projects config review; do
  vpx tsx src/cli/run.ts kapi-desktop-$id --force --theme=both
done

# shell recordings (scripted, no AI and no stack)
for id in kapi-cli-first-project kapi-bilingual-workflow 09-toolbox-find-replace 05-ai-checks-guardrail kapi-pseudo-translate kapi-ai-wrote-it; do
  vpx tsx src/cli/run.ts $id --force --theme=both
done
cd ..

# publish to the CDN (videos + images), then make it live. The sync takes the
# bucket name from CDN_BUCKET and uses the AWS profile you are signed in to
# (`aws sso login --profile bowrain-prod`). It uploads every file under
# web/static/video. Remove any render you do not intend to ship before you run it.
export AWS_PROFILE=bowrain-prod CDN_BUCKET="$(gh variable get CDN_BUCKET)"
make publish-cdn-videos publish-cdn-images
# CloudFront caches a video for a day. Invalidate the paths you replaced
# (EN0FVQVKTDYOZ is the distribution serving cdn.bowrain.cloud)
aws cloudfront create-invalidation --distribution-id EN0FVQVKTDYOZ \
  --paths "/kapi/video/kapi/<publishAs>-*"
gh workflow run docs-kapi.yml --ref main                     # the /next/ channel
gh workflow run docs-kapi.yml --ref main -f ref=docs/stable  # production
```

Both dispatches deploy through `pages-deploy.yml` on success. A CDN object is
referenced by URL from either channel, so publishing it once covers both; the
two dispatches rebuild the pages that point at it.

The harness publish stage writes `<publishAs>-{light,dark}.webm` + `.jpg`
posters straight into `web/static/video/kapi/`.

### 1b. Kapi Desktop screenshots from the app

The pictures of a project's Home, Languages, Assistants and the atlas show the
whole app with its samples. `shoot-docs-screens.ts app` takes them from the
running app. Set up the sandbox of the
[desktop recipe](../../.claude/skills/verify/desktop.md), with these additions:

- Write a `.gitconfig` with a made-up `user.name` into the sandbox's `home`
  before the import, because the app shows the name of the person who works in it.
- Create the folder `Library/Application Support/Claude` in the sandbox's `home`,
  as on a Mac with Claude Desktop. Without it, that row has no **Connect** button.
- Open two projects: compass, and the sample of the app with
  `{"method":"CreateSampleProject","args":["kapimart"]}` on the bridge.
- In compass, run `kapi connect claude` and `kapi connect cursor`. In KapiMart,
  run `kapi connect claude`.
- Select a Claude subscription as the AI model, with
  `{"method":"SetDefaultModel","args":["sonnet","claude-code"]}` on the bridge,
  and delete `provider: demo` from the flow in your copy of compass, which
  overrides it. The Languages page then shows no estimate of the tokens.

Then take the pictures:

```bash
cd harness
vpx tsx scripts/shoot-docs-screens.ts app ../web/static/img/desktop
```

Look at each picture before you publish it. When a picture changes, give it a
new name in the script and in the pages, so no cache returns the older one. Keep
the older file on the CDN, because published pages of an earlier release show it.

## 2. bowrain docs (needs a running stack)

```bash
# Bring up the full local stack (server + worker + deps, keyless `demo` provider)
make -C bowrain stack-up-web        # serves SPA + API at http://localhost:8080
export BOWRAIN_BACKEND_URL=http://localhost:8080

# Seed the BowMart workspace + content and mint record tokens into harness/.env
# (device flow: the JWT is planted as the bowrain_session cookie by the recorder)
make harness-seed
```

`make harness-videos-staged` runs the whole bowrain pass unattended: stack up,
seed, record every screencast, stack down, then narrate and package offline.
The steps below are the same pass by hand.

### 2a. bowrain framed videos (harness)

```bash
cd harness
# the review film has two users; seed both first:
node scripts/seed-collaboration.mjs > /tmp/collab.json   # prints both tokens + project/item/locale
# export the env it printed (BOWRAIN_SESSION_TOKEN, BOWRAIN_PEER_TOKEN, …), then:
for id in editor governance review correction-loop; do
  vpx tsx src/cli/run.ts bowrain-web-$id --force --theme=both \
    --docs-dir=../bowrain/web/docs/static/video/bowrain-web
done
for id in dashboard automations; do
  vpx tsx src/cli/run.ts bowrain-desktop-$id --force --theme=both \
    --docs-dir=../bowrain/web/docs/static/video/bowrain-desktop
done
vpx tsx src/cli/run.ts bowrain-cli-getting-started --force --theme=both \
  --docs-dir=../bowrain/web/docs/static/video/bowrain-cli
cd ..
```

### 2b. bowrain walkthrough scenes and screenshots

`make docs-screenshots` writes the Bowrain web app screenshots from the seeded
stack to `bowrain/web/docs/static/img/web-app/` and the Kapi Desktop
screenshots from the Kapi Storybook to `web/static/img/desktop/`, in light and
dark, and `make publish-cdn-bowrain-images` and `make publish-cdn-images`
publish them. To take a few of them again, run the script with `--only` and
their names.

The review plan shows a message about a missing AI provider when the server has
none. Before you take its picture, start the stack with
`BOWRAIN_PLATFORM_PROVIDER: demo` in the environment of `bowrain-server`, in an
extra compose file (`-f compose.full.yaml -f <yours>`).

The walkthrough scenes under `bowrain/web/docs/scenes/<id>/` are committed
`.webm` files, and the gallery under `bowrain/web/docs/static/img/bowrain/` is
a gitignored CDN asset; neither has a recorder checked in. Re-record a scene
or capture that gallery by hand against the seeded stack, keep the file names
the pages reference, and commit the scene files.

### 2c. publish + deploy

```bash
make publish-cdn-bowrain-videos publish-cdn-bowrain-images
gh workflow run deploy-landing.yml --ref main                     # landing + /docs/next/
gh workflow run deploy-landing.yml --ref main -f ref=docs/stable  # /docs/
```

`docs-bowrain.yml` builds pull-request previews only; production is
`deploy-landing.yml`.

## 3. Verify live

CloudFront edges can serve a stale object briefly after an overwrite.
**Verify by byte size, not HTTP 200**: compare the live `Content-Length` on the
CDN against the local file and re-publish until they match.

```bash
# example: compare one asset on the CDN
live=$(curl -sI "$DOCS_CDN_URL/kapi/video/kapi/kapi-translate-folder-dark.webm" | awk '/content-length/{print $2}' | tr -d '\r')
local=$(stat -f%z web/static/video/kapi/kapi-translate-folder-dark.webm)
echo "live=$live local=$local"
```

## Notes / footguns

- **One render at a time** keeps CPU sane; the harness already renders demos
  sequentially; don't fan them out.
- All recordings run against **real** backends (no mocks): real Keycloak/`demo`
  provider, real bowrain-server, a real PostgreSQL database.
- `ThemedVideo` (`@neokapi/docs-shared`) resolves `src` through `useBaseUrl`;
  always use root-absolute `/video/...` / `/img/...` paths in MDX, never bare.
- Every served `.webm` must be **bt709 / limited-range**; the harness publish
  step re-tags accordingly (Chrome's VP9 path is strict; Safari is lenient).
- bowrain videos carry the **Bowrain** brand lockup (logo + indigo wordmark);
  this is the `brand: bowrain` card brand in `harness/src/remotion/components/Cards.tsx`.

## Desktop/web render reliability

The framed desktop/web videos embed a Playwright screencast that the
composition plays with `<Video>` from `@remotion/media`, which decodes the
file in the render browser itself. Each scene is premounted a second ahead,
so a beat's first frame has decoded before it is visible, and the render
needs no video proxy and no seek workaround. What still matters:

- **Separate capture from render for bowrain.** Capture needs the Docker stack
  up (server + Playwright). Rendering needs RAM: Docker Desktop's VM holds
  ~15 GB even when containers are only stopped. Workflow that works:
  1. Stack up, then `--only=capture` every bowrain demo (web + desktop).
  2. **Quit Docker Desktop entirely** (`osascript -e 'quit app "Docker"'`), not
     just `compose stop`, to free the VM RAM. Volumes persist on disk, so the
     seed survives a Docker quit/restart (only `down -v` wipes it).
  3. `--only=narrate,render,publish` every demo from cache.
- The render runs four browser tabs at once by default; on a loaded machine
  set `HARNESS_RENDER_CONCURRENCY=1`, and `HARNESS_RENDER_TIMEOUT_MS` raises
  the per-frame budget (default 60 s). A browser that dies mid-render is
  retried once.
- The screencast is re-encoded to dense-keyframe VP9 at capture time
  (`reencodeDenseKeyframes` in `record-desktop.ts`) so any frame decodes from
  a short GOP.
- **`--only=capture` skips narration**; always include `narrate` in the render
  pass (`--only=narrate,render,publish`) or the video ships silent with fallback
  timing. The narrate stage also transcribes the audio into the captions the
  composition shows, and builds whisper.cpp into `~/.cache/neokapi/harness/`
  the first time (see the harness README, "Captions").
- For a desktop demo, narrate before you record: the recorder reads each
  beat's narration length from `narration.json` and keeps the beat on camera
  that long, so the picture is about as long as the words over it.

## Auth / seeding for bowrain captures

- Device-flow JWTs are short-lived. Re-mint before a capture session; a stale
  token silently redirects the SPA to Keycloak and you capture a login page.
  Verify by extracting a frame (`ffmpeg -ss 3 -i screencast-dark.webm -vframes 1`).
- The session cookie (`bowrain_session`) is scoped to **`path: /api/`**; match
  that in any Playwright auth helper, not `/`.
- Workspace routes are bare-slug (`/<workspace>/...`): the content memory at
  `/<workspace>/memory`, terms at `/<workspace>/terms`.
  `harness/scripts/seed-collaboration.mjs` seeds project + file + content memory +
  terms + a second user and prints all the env the recorder needs.
