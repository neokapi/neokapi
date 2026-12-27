# Bowrain 1.5.1

_Changes since [`bowrain-v1.5.0`](https://github.com/neokapi/neokapi/releases/tag/bowrain-v1.5.0)._

A point release with fixes and shorter documentation.

## Fixed

- **Bowrain on a phone without a connection.** The app shows what you opened last, with one line at the top for "No connection". A decision you make is kept on the phone, marked as waiting, and sent when the connection is back. A project or a card you never opened shows that and a button to try again, and a search keeps its text. A Wi-Fi without internet, as on many planes, now counts as no connection. ([#5474](https://github.com/neokapi/neokapi/pull/5474), [#5498](https://github.com/neokapi/neokapi/pull/5498), [#5515](https://github.com/neokapi/neokapi/pull/5515))
- **Review cards after you open the phone app again.** A deck you had open before showed its old cards and did not load new ones. ([#5502](https://github.com/neokapi/neokapi/pull/5502))
- **Guided tour.** A tour waits while a window is open, and goes on when you close it. ([#5438](https://github.com/neokapi/neokapi/pull/5438))
- **The feed on the phone** has the same sentences as the web app. ([#5525](https://github.com/neokapi/neokapi/pull/5525))
- **History of a term.** It shows what changed in sentences, such as “Changed “basket” (English) to Forbidden”, and each change once. ([#5516](https://github.com/neokapi/neokapi/pull/5516))
- **Pre-process in the editor** works on the document you have open, and fills only texts without a translation. Before, **Bulk recycle** and **Pseudo-translate** ran over the whole project and replaced translations that nobody had approved yet. Approved ones stayed. To get a text back, open its **History** and select **Revert to this version**. ([#5523](https://github.com/neokapi/neokapi/pull/5523))
- **Who made a change.** When your agent records a change and you sync it, the feed shows you both, such as “Alex Rivera suggested 1 note · Co-authored by claude-code”. Before, it showed your name twice. ([#5528](https://github.com/neokapi/neokapi/pull/5528))
- **Flows on the server.** A flow can use the tools and the settings that suit a server: it works on the stored content, and does not start programs or use files. The editor offers only those. A flow of yours with another step stops with a message, and runs with kapi. The built-in flow **Secure Translate** needs a project's redaction rules, which stay on your machine, so run it with kapi too. ([#5492](https://github.com/neokapi/neokapi/pull/5492), [#5490](https://github.com/neokapi/neokapi/pull/5490))
- **Connectors.** When the server can't read the password or key of one connector, the others go on. The stopped one has a button to enter it again. ([#5488](https://github.com/neokapi/neokapi/pull/5488))

## Your own server

**Update soon if other people can sign in to your server.** This version limits what a flow on the server can do.

- **Agents** can connect to a server that you start from `bowrain/deploy/docker`. Its `traefik.yml` now sends `/mcp/` to the server. ([#5466](https://github.com/neokapi/neokapi/pull/5466))
- **New people can sign in** through Bowrain's Keycloak realm. Before, nobody got the email that confirms an address, and the server refused the sign-in. A Keycloak that already runs needs [one command](https://bowrain.cloud/docs/server/self-hosting#keycloak-already-running). ([#5507](https://github.com/neokapi/neokapi/pull/5507))
- **Set `BOWRAIN_SECRETS_KEY`** so that connector secrets and AI keys are encrypted in the database. `compose.yaml` passes it to the server and the worker. Secrets that are stored already stay readable, and each one is encrypted when you enter it again. ([#5466](https://github.com/neokapi/neokapi/pull/5466))
- **Backup and restore.** The steps changed: restore into an empty database, and keep the file storage and the secrets key with the backup. ([#5466](https://github.com/neokapi/neokapi/pull/5466), [#5479](https://github.com/neokapi/neokapi/pull/5479))
- **No AI provider yet.** The message of a job that needs one lists the right variables, `BOWRAIN_PLATFORM_PROVIDER` and `BOWRAIN_PLATFORM_API_KEY`. ([#5495](https://github.com/neokapi/neokapi/pull/5495))
- **Behind your own proxy.** The stack can run behind a proxy that ends TLS for it. ([#5475](https://github.com/neokapi/neokapi/pull/5475))

## Documentation

- **Shorter pages.** Each page starts with what you want to do. [Review on your phone](https://bowrain.cloud/docs/server/review-on-your-phone) shows the app, and the pages about [your own server](https://bowrain.cloud/docs/server/self-hosting) follow the work of the person who runs it. ([#5472](https://github.com/neokapi/neokapi/pull/5472), [#5478](https://github.com/neokapi/neokapi/pull/5478), [#5479](https://github.com/neokapi/neokapi/pull/5479), [#5496](https://github.com/neokapi/neokapi/pull/5496), [#5499](https://github.com/neokapi/neokapi/pull/5499))
- **Search.** Press `/`, ⌘K or Ctrl K. The search runs in your browser. ([#5524](https://github.com/neokapi/neokapi/pull/5524))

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

The kapi CLI and Kapi Desktop are released separately, under the tag `v1.5.1`. To follow the beta channel, install `neokapi/tap/bowrain-cli-beta` or the `neokapi/tap/bowrain@beta` cask instead.

Server images are published as `ghcr.io/neokapi/bowrain-server:1.5.1`, `ghcr.io/neokapi/bowrain-worker:1.5.1`, `ghcr.io/neokapi/bowrain-web:1.5.1` and `ghcr.io/neokapi/bowrain-keycloak:1.5.1`. To pull them, sign in with `docker login ghcr.io`, with an account that can read the neokapi packages.

Plugin archives, each with a signature bundle (`.sigstore.json`), and Bowrain Desktop for macOS and Linux are attached below. `checksums.txt` lists the plugin archives. GitHub shows the SHA-256 checksum of every file below. The Windows installers and packages follow a few days after this release.
