# Bowrain 1.4.0

_Changes since [`bowrain-v1.3.0`](https://github.com/neokapi/neokapi/releases/tag/bowrain-v1.3.0)._

Bowrain 1.4.0 is the server-side companion to kapi 1.4.0. It contains the kapi-bowrain plugin, Bowrain Desktop and the server, and adds the Bowrain mobile app for review. Review on the server follows a review plan, ordered by how many blocks each decision affects. A project's activity appears in a feed, and edits on the server are checked against the revision the person saw, so one edit cannot silently overwrite another.

## Breaking changes

- **Update the server and the plugin together.** kapi 1.4.0 needs the 1.4.0 bowrain plugin to run `kapi up` on a server, and the convergence estimate's `via_tm` field is now `via_memory`. Run `kapi plugin update bowrain` or `brew upgrade bowrain-cli`. ([#3724](https://github.com/neokapi/neokapi/pull/3724), [#3474](https://github.com/neokapi/neokapi/pull/3474))
- **Update Bowrain Desktop and reload open browser tabs.** Saving a flow, a content-memory entry, a market, a voice profile or a concept now requires the revision the edit started from. A request without it fails with HTTP 428, and a save over a newer revision fails with a conflict. Older Bowrain Desktop builds cannot save these until updated. ([#3733](https://github.com/neokapi/neokapi/pull/3733), [#3757](https://github.com/neokapi/neokapi/pull/3757), [#3763](https://github.com/neokapi/neokapi/pull/3763), [#3771](https://github.com/neokapi/neokapi/pull/3771))
- **A connected project's context is stored on Bowrain.** `kapi share --via bowrain` moves the context from the earlier backend. A recipe with a `bowrain:` block that sets another context backend fails to load; run `kapi share --via bowrain`. A voice profile edit pushed from a project is not applied once the workspace contains that profile; edit it in Bowrain. ([#3497](https://github.com/neokapi/neokapi/pull/3497), [#3763](https://github.com/neokapi/neokapi/pull/3763))
- **Pushed source approvals need review permission.** A source approval in a push takes effect only if the member has review permission for the source language. Otherwise the server files it as a proposal for a reviewer. A push made with an API token includes no approvals. ([#3926](https://github.com/neokapi/neokapi/pull/3926), [#3936](https://github.com/neokapi/neokapi/pull/3936))
- **Machine tokens are tool tokens.** The token field `agent_name` is now `tool_name`, and the recorded identity is `tool/<name>` instead of `agent/<name>`. ([#3545](https://github.com/neokapi/neokapi/pull/3545))
- **No rollback across a migration.** The server, the worker and `bowrain-server --migrate-only` fail to start against a database that a newer release migrated. Roll forward with a fix instead. ([#3861](https://github.com/neokapi/neokapi/pull/3861))
- **The server and worker images run as uid and gid 10001.** A self-hosted deployment that stores blobs on a local volume (`BLOB_STORAGE_LOCAL_DIR`) must make it writable by that user. ([#3741](https://github.com/neokapi/neokapi/pull/3741))
- **The `bowrain-keycloak` image is stock Keycloak with the Bowrain theme and realms.** The Apple identity provider is removed. An authenticated SMTP relay needs `KC_SMTP_AUTH=true` beside the username and password. Set `BOWRAIN_ADMIN_INITIAL_PASSWORD` and `BOWRAIN_SVC_CLIENT_SECRET`; when unset, each gets a random value. ([#3996](https://github.com/neokapi/neokapi/pull/3996))
- **Bowrain Desktop requires macOS 13 or later.** ([#3715](https://github.com/neokapi/neokapi/pull/3715))

## The Bowrain mobile app

- An iOS app for review: a deck of swipe cards per language, split by collection and ordered by collection priority. Identical translations appear once. ([#3472](https://github.com/neokapi/neokapi/pull/3472), [#3492](https://github.com/neokapi/neokapi/pull/3492), [#3519](https://github.com/neokapi/neokapi/pull/3519), [#3564](https://github.com/neokapi/neokapi/pull/3564), [#3565](https://github.com/neokapi/neokapi/pull/3565))
- A decision waits five seconds with Undo before it is sent, and Reviewed lists your decisions. ([#3555](https://github.com/neokapi/neokapi/pull/3555), [#3559](https://github.com/neokapi/neokapi/pull/3559))
- A card shows where its text ships. A swipe down opens the text in its React component, document section or surrounding blocks, and the live preview shows a component in its Storybook. Inline codes appear as muted text, never as their native data. ([#3562](https://github.com/neokapi/neokapi/pull/3562), [#3573](https://github.com/neokapi/neokapi/pull/3573), [#3575](https://github.com/neokapi/neokapi/pull/3575), [#3576](https://github.com/neokapi/neokapi/pull/3576), [#3571](https://github.com/neokapi/neokapi/pull/3571), [#3581](https://github.com/neokapi/neokapi/pull/3581))
- Home lists what waits for review and the plan's next step. The coordinates map is a treemap. ([#3523](https://github.com/neokapi/neokapi/pull/3523), [#3606](https://github.com/neokapi/neokapi/pull/3606), [#3591](https://github.com/neokapi/neokapi/pull/3591))
- App updates are applied on the next return to the app. Sheets stay usable at the largest text size. ([#3484](https://github.com/neokapi/neokapi/pull/3484), [#3557](https://github.com/neokapi/neokapi/pull/3557), [#3815](https://github.com/neokapi/neokapi/pull/3815))

## Review by reach

- The review plan counts the work at each level: coordinates, context, exceptions, interfaces and policy. Decisions that affect the most blocks come first. The plan settles after each run, and the server reads it from a snapshot refreshed after changes. ([#3582](https://github.com/neokapi/neokapi/pull/3582), [#3584](https://github.com/neokapi/neokapi/pull/3584), [#3597](https://github.com/neokapi/neokapi/pull/3597), [#3599](https://github.com/neokapi/neokapi/pull/3599), [#3605](https://github.com/neokapi/neokapi/pull/3605))
- A manager can set review involvement per coordinate, for example `product=docs` at context level. ([#3603](https://github.com/neokapi/neokapi/pull/3603))
- The context review deck orders candidate terms by reach and shows them in sessions of ten cards, with the origin of items that bulk operations brought in. ([#3520](https://github.com/neokapi/neokapi/pull/3520), [#3524](https://github.com/neokapi/neokapi/pull/3524), [#3583](https://github.com/neokapi/neokapi/pull/3583), [#3590](https://github.com/neokapi/neokapi/pull/3590))
- The term scan starts when content arrives, and target-language terms are proposed for kept terms automatically. Kept terms can have forms. ([#3586](https://github.com/neokapi/neokapi/pull/3586), [#3595](https://github.com/neokapi/neokapi/pull/3595), [#3600](https://github.com/neokapi/neokapi/pull/3600))
- A term kept in a project applies to that project. A concept with no project scope still applies to the whole workspace. ([#3601](https://github.com/neokapi/neokapi/pull/3601))
- Each review decision records its reasons and note. The next draft of a rejected unit receives them, with redaction applied, and drafting stops after three rejections. ([#3768](https://github.com/neokapi/neokapi/pull/3768), [#3772](https://github.com/neokapi/neokapi/pull/3772), [#3858](https://github.com/neokapi/neokapi/pull/3858), [#3863](https://github.com/neokapi/neokapi/pull/3863))
- A review inbox lists waiting work across projects. ([#3494](https://github.com/neokapi/neokapi/pull/3494), [#3610](https://github.com/neokapi/neokapi/pull/3610))

## Feed and activity

- Each project has a feed of cards on the web and on mobile, with a detail page per entry. A review entry lists its decisions, with Undo on your own. ([#3489](https://github.com/neokapi/neokapi/pull/3489), [#3490](https://github.com/neokapi/neokapi/pull/3490), [#3491](https://github.com/neokapi/neokapi/pull/3491), [#3556](https://github.com/neokapi/neokapi/pull/3556), [#3561](https://github.com/neokapi/neokapi/pull/3561))
- Context changes and every voice profile write go to the audit log, the ledger and the feed. People appear by name or handle. ([#3488](https://github.com/neokapi/neokapi/pull/3488), [#3544](https://github.com/neokapi/neokapi/pull/3544), [#3547](https://github.com/neokapi/neokapi/pull/3547))
- Proposed source approvals are counted in the feed, on mobile and in the push precheck, including a push that sends only approvals for review. ([#3962](https://github.com/neokapi/neokapi/pull/3962), [#3989](https://github.com/neokapi/neokapi/pull/3989))

## Sign-in and tokens

- `kapi auth login` opens the browser and returns to the terminal (authorization code with PKCE). Over SSH, in CI or without a display, it uses the device grant, also available with `--use-device-code`. ([#3498](https://github.com/neokapi/neokapi/pull/3498))
- Bowrain Desktop signs in with a one-time code, and stays in the app during a reconnect attempt. ([#3470](https://github.com/neokapi/neokapi/pull/3470), [#3476](https://github.com/neokapi/neokapi/pull/3476), [#3743](https://github.com/neokapi/neokapi/pull/3743))
- A member can create a tool token for automation such as a CI job, so the work is recorded as the tool's. Revoking an API token takes effect at once, including for a session exchanged from it. ([#3545](https://github.com/neokapi/neokapi/pull/3545), [#3926](https://github.com/neokapi/neokapi/pull/3926))

## Pushes and runs

- `kapi push` is applied in one server transaction, and blocks the server already holds unchanged are skipped. ([#3499](https://github.com/neokapi/neokapi/pull/3499), [#3943](https://github.com/neokapi/neokapi/pull/3943))
- Workspace AI work runs on its own provider key. Runs stop when the provider's quota is exhausted, and the phone names each stop reason. ([#3516](https://github.com/neokapi/neokapi/pull/3516), [#3514](https://github.com/neokapi/neokapi/pull/3514), [#3587](https://github.com/neokapi/neokapi/pull/3587))
- The worker runs four extraction loops by default. Jobs that only waited in the queue are no longer failed as stale. Event consumers act once per event id. ([#3572](https://github.com/neokapi/neokapi/pull/3572), [#3570](https://github.com/neokapi/neokapi/pull/3570), [#3939](https://github.com/neokapi/neokapi/pull/3939))
- API lists return in a stable, documented order. ([#3700](https://github.com/neokapi/neokapi/pull/3700))

## Installation

**Homebrew (kapi and the bowrain plugin):**
```
brew install neokapi/tap/bowrain-cli
```

**Homebrew (Bowrain Desktop, macOS):**
```
brew install --cask neokapi/tap/bowrain
```

**Into an existing kapi install:**
```
kapi plugin install bowrain
```

The kapi CLI and Kapi Desktop are released separately, under the tag `v1.4.0`. To follow the beta channel, install `neokapi/tap/bowrain-cli-beta` or the `neokapi/tap/bowrain@beta` cask instead.

Server images are published as `ghcr.io/neokapi/bowrain-server:1.4.0`, `ghcr.io/neokapi/bowrain-worker:1.4.0`, `ghcr.io/neokapi/bowrain-web:1.4.0` and `ghcr.io/neokapi/bowrain-keycloak:1.4.0`.

Plugin archives for macOS, Linux and Windows, each with a signature bundle (`.sigstore.json`), and Bowrain Desktop for macOS and Linux are attached below. Verify a download against `checksums.txt`. The signed Windows build of Bowrain Desktop is added to this release after it is published.
