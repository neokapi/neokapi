---
sidebar_position: 6
title: Installation
slug: /installation
description: Bowrain runs as a server your team connects to. Use the hosted service at bowrain.cloud or run your own. Most routes into a workspace need nothing installed locally.
---

# Installation

Bowrain runs as a **server** your team connects to. Use the hosted service at
[bowrain.cloud](https://bowrain.cloud), or run your own (see
[For developers: self-hosting](/server/installation)).

Most routes into a workspace need **nothing installed**: content in a content
platform, a design tool, or a repository connects server-side; see
[Connectors](/server/connectors). You install these pieces yourself:
the desktop app, and the kapi CLI to
[connect a repository](/connect).

:::tip[Beta channel]
The **beta channel** ships prereleases before the stable channel. The beta and stable
packages install the same binary on different update tracks. Pick one; they are
mutually exclusive.
:::

## The web app {#the-web-app}

The web app is served by your Bowrain server; there is nothing to install.
Open [app.bowrain.cloud](https://app.bowrain.cloud) (or your own server's URL)
in a browser and sign in.

## Bowrain Desktop {#bowrain-desktop}

A native cross-platform app that opens the same workspace as the web app, in a
window of its own.

### Homebrew (macOS) {#homebrew-macos}

```bash
brew install --cask neokapi/tap/bowrain        # stable
brew install --cask neokapi/tap/bowrain@beta   # beta channel
```

### Direct downloads {#direct-downloads}

Each link points at the release named in it. The list is regenerated on every
release from the assets attached to that release.

<!-- BEGIN:downloads-bowrain-desktop -->
Direct downloads for **Bowrain Desktop 1.5.0**:

**macOS** (Apple Silicon)
- **macOS arm64 (.dmg)**: [`bowrain-1.5.0-macOS-arm64.dmg`](https://github.com/neokapi/neokapi/releases/download/bowrain-v1.5.0/bowrain-1.5.0-macOS-arm64.dmg)

**Windows** (Authenticode-signed, portable zip; 1.4.0 until the 1.5.0 builds are signed)
- **Windows amd64**: [`bowrain-1.4.0-windows-amd64.zip`](https://github.com/neokapi/neokapi/releases/download/bowrain-v1.4.0/bowrain-1.4.0-windows-amd64.zip)
- **Windows arm64**: [`bowrain-1.4.0-windows-arm64.zip`](https://github.com/neokapi/neokapi/releases/download/bowrain-v1.4.0/bowrain-1.4.0-windows-arm64.zip)

**Linux**
- **Linux amd64 (tar.gz)**: [`bowrain-1.5.0-linux-amd64.tar.gz`](https://github.com/neokapi/neokapi/releases/download/bowrain-v1.5.0/bowrain-1.5.0-linux-amd64.tar.gz)
- **Linux arm64 (tar.gz)**: [`bowrain-1.5.0-linux-arm64.tar.gz`](https://github.com/neokapi/neokapi/releases/download/bowrain-v1.5.0/bowrain-1.5.0-linux-arm64.tar.gz)

The [release page](https://github.com/neokapi/neokapi/releases/tag/bowrain-v1.5.0) shows the SHA-256 checksum of each file.
On Windows, you can also check the signature of the app under **Properties → Digital Signatures**.
<!-- END:downloads-bowrain-desktop -->

## The mobile app {#the-mobile-app}

The Bowrain mobile app is in beta on iOS. It signs in to Bowrain Cloud or to
your own server. See [Review on your phone](/server/review-on-your-phone).

## kapi, for a repository {#kapi-for-a-repository}

To connect a local codebase, install the bowrain plugin for the
[`kapi`](https://neokapi.github.io/kapi/get-started/installation)
CLI; there is no separate `bowrain` binary. Once installed, run every bowrain
command as `kapi <command>` (for example `kapi init`, `kapi push`, `kapi up`).
[Connect a repository](/connect) has the steps that follow.

### Homebrew (macOS/Linux) {#homebrew-macoslinux}

Installs the kapi CLI together with the bowrain plugin:

```bash
brew install neokapi/tap/bowrain-cli        # stable
brew install neokapi/tap/bowrain-cli-beta   # beta channel
```

### WinGet (Windows) {#winget-windows}

Install the `kapi` CLI, then add the bowrain plugin:

```powershell
winget install Neokapi.KapiCli
kapi plugin install bowrain
```

:::note WinGet gets a release later

The Windows builds of kapi are signed after a release, so WinGet offers a new
kapi a few days after its plugin is out. Install or update the plugin when
`kapi version` prints the version of the plugin. An older kapi doesn't open a
project that a newer plugin has opened.

:::

### With kapi already installed {#with-kapi-already-installed}

```bash
kapi plugin install bowrain
```

Plugin builds are attached to the same GitHub release and indexed in the plugin
registry; kapi verifies their signatures on install. To pin a specific plugin
version, in CI or to keep a project on a known build, install by version or
pin it under `plugins:` in `kapi.yaml` (see
[`kapi plugin`](https://neokapi.github.io/reference/commands/plugin)):

```bash
kapi plugin install bowrain@<version>
```

### Verify {#verify}

```bash
kapi version
kapi plugin list
```

## Self-hosting {#self-hosting}

To run Bowrain yourself, see
[For developers: self-hosting](/server/installation). It covers the server, the
Docker images (`ghcr.io/neokapi/bowrain-server`, `-worker`, `-web`), building
from source, and configuration. Keep the server, worker and web images on the
**same version tag**.

## Next steps {#next-steps}

- [Quick start](/quickstart): get content in, from your systems or from a codebase
- [How content stays up to date](/server/staying-up-to-date): what runs on the server, and when
- [Connectors](/server/connectors): sync a CMS, design tool, or git host
- [Connect a repository](/connect): with kapi, or with the GitHub App
