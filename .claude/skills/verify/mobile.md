# Verify a change to the mobile app

For a diff under `bowrain/mobile/` or a package it imports
(`packages/bowrain-client`, `kapi-format`, `contract-types`). Run the checks,
then run the development build on an iOS simulator against a local Bowrain
stack and drive the change. Read `bowrain/mobile/AGENTS.md` first. Run
everything from a checkout that has had `vp install`.

## Checks

From `bowrain/mobile`:

```bash
vpr typecheck   # 3 s
vpr test        # 10 s, jest-expo
vpr export      # 21 s, Metro resolves the workspace for iOS and Android
```

Pull request CI runs `vpr test` in the `frontend-packages` job
(`make ci-frontend-packages`), which runs when a pull request touches
`bowrain/mobile/`, `packages/`, the lockfile or the Makefile. No pull
request job runs `vpr export`, so run it yourself.

## What the machine needs

```bash
xcrun simctl list devices available | grep -E 'iPhone (16e|17e|17 Pro)'
pod --version; maestro --version
```

When one is missing, stop and ask the person to install it. Never use Expo Go:
it lacks the app's native modules. An installed development build older than
the last native change looks like a bug in yours, so compare:

```bash
git log -1 --format=%ci -- bowrain/mobile/package.json bowrain/mobile/app.config.ts
ls -ld ~/Library/Developer/CoreSimulator/Devices/*/data/Containers/Bundle/Application/*/Bowrain.app
```

## Build the development build

```bash
SIM=<udid from the list>; xcrun simctl boot "$SIM"
rm -rf ios      # an ios/ that is there already keeps the domain it was made with
BOWRAIN_LINK_DOMAIN=localhost vpr ios --no-bundler --device "iPhone 17 Pro"   # prebuild and pod install: 2 min
```

Maestro opens a page on the app's link domain (`/__maestro_swc_refresh`), and
iOS fetches the association file of that domain. `BOWRAIN_LINK_DOMAIN` sets
the domain for this build, so neither request goes to `app.bowrain.cloud`.
Never set it for `eas build` or `eas update`: it changes the runtime version.

With Xcode 27.2 this ends with `CommandError: No code signing certificates are
available to use`, with `--device` and without it. Xcode 27's `xcrun devicectl
list devices` lists the simulators too, and Expo CLI 58 reads every entry
there as a physical device, so the simulator is built for a phone. The cause
is in Expo CLI, not in this repository. The prebuild and pods are done by
then, so finish with Xcode:

```bash
xcodebuild -workspace ios/Bowrain.xcworkspace -scheme Bowrain -configuration Debug \
  -destination "id=$SIM" -derivedDataPath ios/build build        # 5 min cold
xcrun simctl install "$SIM" ios/build/Build/Products/Debug-iphonesimulator/Bowrain.app
```

`ios/` is generated and gitignored. Never edit it.

## The server

Never point a build at production data. A development build signs in to
`http://localhost:8080` unless `EXPO_PUBLIC_BOWRAIN_SERVER_URL` is set when
Metro starts. The `preview` and `production` EAS profiles name the production
service: never verify with them.

```bash
make -C bowrain stack-up-e2e     # stack, password sign-in, user e2e-reviewer@example.com
```

If yours must run beside another stack, give it a project name and host ports
of its own. Every published port comes from a `STACK_*_PORT` variable (listed
at the top of `bowrain/compose.full.yaml`), and the URLs the app follows
(Keycloak, the OIDC public URL, S3 and the realm's redirect URIs) follow them:

```bash
COMPOSE_PROJECT_NAME=bowrain-mobile STACK_SERVER_PORT=18080 STACK_KEYCLOAK_PORT=18180 \
  STACK_POSTGRES_PORT=15432 STACK_REDIS_PORT=16379 STACK_S3_PORT=19000 \
  STACK_SQS_PORT=19324 STACK_SQS_UI_PORT=19325 STACK_MAILPIT_PORT=18025 \
  STACK_SMTP_PORT=11025 make -C bowrain stack-up-e2e
```

Then point the app at `http://localhost:18080`.

## Run and drive the app

```bash
EXPO_PUBLIC_BOWRAIN_SERVER_URL=http://localhost:8080 vpr start   # run_in_background; 6 s
```

Never set `CI=1`: Expo then stops watching files and edits never reach the
app. The background task can report failure while Metro keeps serving, so
check `lsof -nP -iTCP:8081 -sTCP:LISTEN`. A second `vpr start` takes 8082,
where the app does not look. Open the app on Metro from a clean install:

```bash
maestro --device "$SIM" test e2e/subflows/launch.yaml   # 30 s for the first bundle
```

The flow clears the app's state, opens the development client's link to
Metro, and turns off the development menu's onboarding sheet and floating
Tools button, which covers the app's server cog. A source edit then reloads
in place; if a change does not show, run the flow again. Screenshot with
`xcrun simctl io "$SIM" screenshot <file>.png` and Read the file.

## The Maestro flows

Run the committed flows for every change under `bowrain/mobile/`. They run
here and nowhere else: no CI job runs them. With the stack and Metro up, from
`bowrain/mobile`:

```bash
maestro --device "$SIM" test $(node e2e/seed.mjs) e2e/   # 8 flows, 10 min
```

`e2e/seed.mjs` makes a project in the test user's workspace whose strings a
second account has translated into `nb`, and prints the `-e WORKSPACE=… -e
PROJECT=… -e LOCALE=…` the deck flows take. A reviewer may not approve their
own translation, which is why a second account writes them. It signs both in
through the local stack's device flow and refuses any server but a local one.
Each flow starts from a clean install (`e2e/subflows/launch.yaml`) and signs
in through the real Keycloak. Record each flow's result line.

Both `e2e/seed.mjs` and the flows sign in to `http://localhost:8080` unless
`SERVER_URL` names another server. For a stack on other ports, pass that
server to both. Otherwise the seed fills one stack while the app signs in to
another, which has no seeded project, and the deck flows fail:

```bash
URL=http://localhost:18080
maestro --device "$SIM" test $(SERVER_URL=$URL node e2e/seed.mjs) -e SERVER_URL=$URL e2e/
```

Leave the source alone while the flows run. An edit, or a `vp check --fix`
that reformats a file in the bundle, makes Metro push a Fast Refresh, and a
tap that lands during the refresh is lost: the `reject` flow then fails with
its sheet unopened or open. The recording shows the blue "Refreshing..."
banner at the tap. `e2e/seed.mjs` deletes the projects of earlier runs, so
run one seeded suite at a time against one stack, never two simulators at
once.

A flow that fails on a tap that left the screen unchanged may have lost the
touch to a window that appeared over the app (#4361). Run it again through
`e2e/touch-windows.sh`, which lists the windows that took the run's touches:

```bash
e2e/touch-windows.sh "$SIM" maestro --device "$SIM" test $(node e2e/seed.mjs) e2e/reject.yaml
```

A passing run sends every touch to one window. Two windows confirm the lost
touch; keep that run's `--debug-output` for the issue.

Check `uptime` before a suite. At a load average near 60 the XCUITest driver
Maestro runs on the simulator times out evaluating a UI query, restarts, and
every later flow fails with "Device unreachable". That failure is the
machine's, not the change's: run the suite again when the load has dropped.

## A change to a response shape

The app keeps the server's responses on the device. An update drops them when
their shapes changed: `answer-shapes.js` computes a hash of the source that
determines them (`src/lib/queryClient.ts`, tested in
`src/__tests__/queryCacheUpdate.test.ts`). A new file that puts a kept response
together belongs in the list there. Decisions are kept across updates in
a record of their own, checked entry by entry when it is read
(`src/lib/decisionStore.ts`, tested in `src/__tests__/keptDecisions.test.tsx`):
a change to what a decision holds needs a check there. A development build
has the hash of the moment Metro started, so an edit after that restores the old
cache. Use that to test the
start-up that crashed on 2026-11-20 (#3609): run the screen on the code before
your change so the cache fills, background the app, switch to your change,
then stop and launch the app without clearing state. It must start and render.
This step was not rehearsed when the recipe was written.

## Devices, evidence, cleanup

Check a changed screen on a small phone (iPhone 16e or 17e) and a large one
(17 Pro Max), light and dark (`xcrun simctl ui "$SIM" appearance dark`). The
same `.app` installs on each; boot and install take 50 s. Record each command
and exit code, each screenshot with a line on what it shows, and each flow's
result line. Then:

```bash
kill $(lsof -tiTCP:8081 -sTCP:LISTEN); xcrun simctl shutdown "$SIM"   # yours only
make -C bowrain stack-down       # or: docker compose -p <name> ... down -v
```
