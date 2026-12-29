# Bowrain mobile on TestFlight

These are the steps that take the Bowrain mobile app (`bowrain/mobile/`) from
the repository to internal testers on TestFlight. Everything that does not need
an Apple or Expo account is already in the tree. What is left needs your
accounts, so you run it yourself.

The app's design is in [bowrain-mobile-review.md](bowrain-mobile-review.md).

## What is already in place

- `bowrain/mobile/eas.json` has four build profiles. `development` builds a
  development client for the iOS Simulator; `development-device` builds it
  for a registered device; `preview` makes an internal build; `production`
  makes a store build and raises the build number on every build (the number
  lives on EAS, `appVersionSource: remote`).
- `bowrain/mobile/app.config.ts` sets the bundle identifier
  `cloud.bowrain.app`, the `bowrain` scheme, the version, the associated
  domain `app.bowrain.cloud`, and `ITSAppUsesNonExemptEncryption: false`. Its
  runtime version follows the `fingerprint` policy (see
  [Updates and new builds](#updates-and-new-builds)).
- `bowrain/apps/web/public/.well-known/apple-app-site-association` lists the
  app for `https://app.bowrain.cloud/auth/callback` and for the Explore links,
  `/<workspace>/context/explorer?project=…`, which the app opens on its own
  page for the node (`src/app/+native-intent.tsx`). The file deploys with the
  web app, which uploads it as `application/json`; iOS reads it again when an
  app is installed or updated, and through Apple's CDN cache, so a change to
  its paths needs no new build. Android declares no app links yet: an Explore
  link opens the web there.

## Identifiers

| Value | Where it is set |
| --- | --- |
| EAS project `@neokapi/bowrain`, ID `37119e10-8ed7-40c2-b1ea-c1fad898d0b4` | `easProjectId` and `easOwner` in `bowrain/mobile/app.config.ts` |
| App Store Connect app ID `6834545030` | `submit.production.ios.ascAppId` in `bowrain/mobile/eas.json` |
| Apple Team ID `8X6GKF24MG` | `submit.production.ios.appleTeamId` in `eas.json`, and both entries in `bowrain/apps/web/public/.well-known/apple-app-site-association` |

The association file is served at
`https://app.bowrain.cloud/.well-known/apple-app-site-association` as
`application/json`.

## Steps

1. **Enrol in the Apple Developer Program** at
   [developer.apple.com/programs](https://developer.apple.com/programs/),
   as an organisation so the store lists the company as the seller. This
   needs a D-U-N-S number and can take a few days. When it is done, copy the
   Team ID from Membership details.

2. **Create the app record** in
   [App Store Connect](https://appstoreconnect.apple.com/): Apps, then the
   plus button, then New App. Use platform iOS, name Bowrain, bundle ID
   `cloud.bowrain.app` (register it under Identifiers first if it is not in
   the list), and any SKU. Open App Information and copy the Apple ID number.

3. **Sign in to Expo.** Run the EAS CLI through `vpx`, or install it
   globally and drop the `vpx eas-cli@latest` prefix.

   ```bash
   vpx eas-cli@latest login
   vpx eas-cli@latest whoami
   ```

4. **Link the project.** From `bowrain/mobile/`:

   ```bash
   eas init
   ```

   The project is `@neokapi/bowrain`, and its ID and owner are set in
   `easProjectId` and `easOwner` in `app.config.ts`. `app.config.ts` is
   dynamic, so `eas init` cannot write to it; on a new project, copy the
   values it prints into those two constants.

5. **Build for the store.** From `bowrain/mobile/`:

   ```bash
   eas build --platform ios --profile production
   ```

   The first build asks you to sign in to your Apple account and lets EAS
   create the distribution certificate and provisioning profile. Let it. EAS
   also turns on the Associated Domains capability for the bundle ID because
   the config declares it.

6. **Submit the build.**

   ```bash
   eas submit --platform ios --profile production
   ```

   Choose the build from step 5 when asked. Apple processes it in about 10 to
   15 minutes, then it shows under TestFlight in App Store Connect. Later you
   can build and submit in one step with
   `eas build --platform ios --profile production --auto-submit`.

7. **Add internal testers.** In App Store Connect, open TestFlight, create an
   internal group, and add people. Internal testers must be users of your App
   Store Connect team, up to 100 of them, and their builds need no Beta App
   Review. Testers install the TestFlight app and accept the invitation. To
   add each new build to the group automatically, put its name in
   `submit.production.ios.groups` in `eas.json`.

8. **Answer the export compliance question.** The app sets
   `ITSAppUsesNonExemptEncryption` to `false`: it uses only the encryption
   the operating system provides for HTTPS and the keychain. App Store Connect
   then marks each build as compliant without asking. If it does ask, answer
   that the app uses no non-exempt encryption.

9. **Fill in the privacy nutrition labels** under App Privacy before external
    testing or release. A starting point, which you confirm against what the
    server stores:
    - Data used to track you: none. The app carries no analytics or
      advertising SDK.
    - Contact info, email address: collected, linked to the person, for app
      functionality (the account the person signs in with).
    - Identifiers, user ID: collected, linked, for app functionality.
    - User content, other: collected, linked, for app functionality (review
      decisions and edited text sent to the Bowrain server).
    - Privacy policy URL: required. Give the URL of the Bowrain privacy
      policy, and open it first to check that it shows the policy.

## Updates and new builds

An installed build takes an over-the-air update only when both have the same
runtime version. `app.config.ts` sets the `fingerprint` policy: the runtime
version is a hash of what shapes the native app, the native dependencies,
the config plugins and the app config. `bowrain/mobile/fingerprint.config.js`
leaves out the version numbers, `eas.json` and the config's `extra` section,
which holds JavaScript data only. EAS Build and `eas update` each compute the
hash from the checkout they run on.

To see which runtime version the checkout has, from `bowrain/mobile/`:

```bash
vp exec expo-updates runtimeversion:resolve --platform ios
```

**A JavaScript-only change** keeps the hash. Publish it to the builds that
have it:

```bash
eas update --channel production --environment production --message "<what changed>"
```

**A native change** (a native package, a config plugin, a native setting in
`app.config.ts`) gives a new hash. An update made after it reaches no build
already installed: those builds keep the last update made for their hash.
Make and submit a new build, and raise `version` in `app.config.ts` for a
store release:

```bash
eas build --platform ios --profile production --auto-submit
```

### Expo SDK updates

The packages the Expo SDK pins (`react`, `react-native`, Reanimated, the
`expo-*` packages and the rest of its `bundledNativeModules.json` set) move
together with an SDK update. Dependabot opens a pull request for `expo` alone
and never for the others (`.github/dependabot.yml`).

Check first that the SDK is released. A beta has an ordinary version number,
so Dependabot proposes it like a release:

```bash
npm view expo dist-tags    # `latest` is the released SDK, `next` is the beta
```

When the pull request has a newer SDK than `latest`, leave it open until that
SDK is released.

To finish the pull request, run, from `bowrain/mobile/` on its branch:

```bash
vp exec expo install --fix
vp exec expo install --check
```

The first command moves the pinned packages to the versions the new SDK
expects. It ends with an error because it cannot write to `app.config.ts`, and
it can leave `jest-expo` where it was. The second command lists what is left:
set that version in `package.json`, and leave `typescript` at the version this
repository uses. Then run `vp install` at the repository root, and look for a
second copy of React Native's own packages:

```bash
grep -oE "^  '@react-native/[a-z-]+@[0-9.]+" pnpm-lock.yaml | sort -u
```

They all belong to the same minor version as `react-native`. When
`metro-config` and the packages it brings are older, run
`vp exec pnpm update -r --depth Infinity --no-save @react-native/metro-config`.

The update changes the runtime version, so it needs a new native build, and it
ends over-the-air updates for the build people have installed. Merge it when
that build is ready to ship.

Updates published after the change reach people once they install the new
build from TestFlight or the App Store.

The ignore list also holds back Dependabot's security updates for those
packages, so a fix to `react-native` or an `expo-*` package arrives only with
an `expo` update. When an advisory names one of them, check whether the SDK
the app is on has a patch release of `expo` whose `bundledNativeModules.json`
names the fixed version. If it has, take that `expo` release (Dependabot's
pull request, or `vp exec expo install expo@<version>`), run
`vp exec expo install --fix` from `bowrain/mobile/` on the same branch, and
treat the pull request as the native change it is. If it has not, the fix
waits for the SDK that carries it.

## Before external testing or release

External TestFlight groups and the App Store go through review. Two things
come up there:

- **A review account.** App Review needs a username and password for a
  workspace with work to review. Create one on the production server and give
  it in the review notes.
- **Account deletion.** Guideline 5.1.1(v) asks apps with accounts to let
  people delete them. **Delete account** in the app's settings opens the page
  that does it, `/account/delete` on the server, as
  [Apple describes](https://developer.apple.com/support/offering-account-deletion-in-your-app/)
  for a deletion that ends on a website. Name the row in the review notes. Do
  not delete the review account while you test it.

The production sign-in redirect should then move from `bowrain://auth/callback`
to `https://app.bowrain.cloud/auth/callback`, once the association file is
served correctly and the server's redirect allowlist accepts that URL. See
[Sign-in and permissions](bowrain-mobile-review.md#sign-in-and-permissions).
