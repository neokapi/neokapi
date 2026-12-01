---
sidebar_position: 5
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
the desktop app, and the kapi CLI for the [developer
route](/server/connectors/kapi).

:::tip[Beta channel]
The **beta channel** ships prereleases before the stable channel. The beta and stable
packages install the same binary on different update tracks. Pick one; they are
mutually exclusive.
:::

## The web app

The web app is served by your Bowrain server; there is nothing to install.
Open [app.bowrain.cloud](https://app.bowrain.cloud) (or your own server's URL)
in a browser and sign in.

## Bowrain Desktop

A native cross-platform client that connects to the same server, with offline
support.

### Homebrew (macOS)

```bash
brew install --cask neokapi/tap/bowrain        # stable
brew install --cask neokapi/tap/bowrain@beta   # beta channel
```

### Direct downloads

Each link points at the release named in it. The list is regenerated on every
release from the assets attached to that release.

<!-- BEGIN:downloads-bowrain-desktop -->
Direct downloads for **Bowrain Desktop 1.3.0-rc10**:

**macOS** (Apple Silicon)
- **macOS arm64 (.dmg)**: [`bowrain-1.3.0-rc10-macOS-arm64.dmg`](https://github.com/neokapi/neokapi/releases/download/bowrain-v1.3.0-rc10/bowrain-1.3.0-rc10-macOS-arm64.dmg)

**Windows** (Authenticode-signed, portable zip)
- **Windows amd64**: [`bowrain-1.3.0-rc10-windows-amd64.zip`](https://github.com/neokapi/neokapi/releases/download/bowrain-v1.3.0-rc10/bowrain-1.3.0-rc10-windows-amd64.zip)
- **Windows arm64**: [`bowrain-1.3.0-rc10-windows-arm64.zip`](https://github.com/neokapi/neokapi/releases/download/bowrain-v1.3.0-rc10/bowrain-1.3.0-rc10-windows-arm64.zip)

**Linux**
- **Linux amd64 (tar.gz)**: [`bowrain-1.3.0-rc10-linux-amd64.tar.gz`](https://github.com/neokapi/neokapi/releases/download/bowrain-v1.3.0-rc10/bowrain-1.3.0-rc10-linux-amd64.tar.gz)
- **Linux arm64 (tar.gz)**: [`bowrain-1.3.0-rc10-linux-arm64.tar.gz`](https://github.com/neokapi/neokapi/releases/download/bowrain-v1.3.0-rc10/bowrain-1.3.0-rc10-linux-arm64.tar.gz)

Verify a download against [`checksums.txt`](https://github.com/neokapi/neokapi/releases/download/bowrain-v1.3.0-rc10/checksums.txt).
<!-- END:downloads-bowrain-desktop -->

## The mobile app

The Bowrain mobile app is in beta on iOS. It signs in to Bowrain Cloud or to
your own server. See [Review on your phone](/server/review-on-your-phone).

## The kapi CLI (the developer route)

To connect a local codebase, install the bowrain plugin for the
[`kapi`](https://neokapi.github.io/kapi/get-started/installation)
CLI; there is no separate `bowrain` binary. Once installed, run every bowrain
command as `kapi <command>` (for example `kapi init`, `kapi push`, `kapi up`).
This is the [kapi connector](/server/connectors/kapi), one of several ways to
bring content into Bowrain.

### Homebrew (macOS/Linux)

Installs the kapi CLI together with the bowrain plugin:

```bash
brew install neokapi/tap/bowrain-cli        # stable
brew install neokapi/tap/bowrain-cli-beta   # beta channel
```

### WinGet (Windows)

Install the `kapi` CLI, then add the bowrain plugin:

```powershell
winget install Neokapi.KapiCli
kapi plugin install bowrain
```

### With kapi already installed

```bash
kapi plugin install bowrain
```

Plugin builds are attached to the same GitHub release and indexed in the plugin
registry; kapi verifies their signatures on install. To pin a specific plugin
version, in CI or to keep a project on a known build, install by version or
pin it in the recipe's `plugins:` map (see
[plugins](/cli/commands/plugins)):

```bash
kapi plugin install bowrain@<version>
```

### Verify

```bash
kapi version
kapi plugin list
```

## Self-hosting

To run Bowrain yourself, see
[For developers: self-hosting](/server/installation). It covers the server, the
Docker images (`ghcr.io/neokapi/bowrain-server`, `-worker`, `-web`), building
from source, and configuration. Keep the server, worker and web images on the
**same version tag**.

## Next steps

- [Quick start](/quickstart): get content in, from your systems or from a codebase
- [Keeping content caught up](/the-loop): how a project stays current
- [Connectors](/server/connectors): sync a CMS, design tool, or git host
- [Walkthrough](/walkthroughs/bowrain-getting-started): the kapi developer path
