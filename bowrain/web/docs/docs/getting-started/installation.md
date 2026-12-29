---
sidebar_position: 5
title: Install the apps
slug: /installation
description: The web app needs nothing installed. Install Bowrain Desktop, get the phone app, or add kapi to work with a repository.
---

# Install the apps

| App | What to do |
| --- | --- |
| Web | Nothing to install. Open [app.bowrain.cloud](https://app.bowrain.cloud) or your team's own server |
| [Desktop](#bowrain-desktop) | Install it on macOS, Windows or Linux |
| [Phone or tablet](/server/review-on-your-phone) | In beta on iPhone and iPad |
| [kapi](#kapi-for-a-repository) | Only to work with the files of a repository |

To run your own server, see [Self-hosting](/server/overview).

## Bowrain Desktop {#bowrain-desktop}

[Bowrain Desktop](/server/desktop-app) opens your workspace in a window of its own.

### Homebrew (macOS) {#homebrew-macos}

```bash
brew install --cask neokapi/tap/bowrain        # stable
brew install --cask neokapi/tap/bowrain@beta   # beta
```

The beta gets a version before the stable one does. Install only one of them.

### Direct downloads {#direct-downloads}

<!-- BEGIN:downloads-bowrain-desktop -->
Direct downloads for **Bowrain Desktop 1.6.0**:

**macOS** (Apple Silicon)
- **macOS arm64 (.dmg)**: [`bowrain-1.6.0-macOS-arm64.dmg`](https://github.com/neokapi/neokapi/releases/download/bowrain-v1.6.0/bowrain-1.6.0-macOS-arm64.dmg)

**Windows** (Authenticode-signed, portable zip, version 1.5.0 until 1.6.0 is signed)
- **Windows amd64**: [`bowrain-1.5.0-windows-amd64.zip`](https://github.com/neokapi/neokapi/releases/download/bowrain-v1.5.0/bowrain-1.5.0-windows-amd64.zip)
- **Windows arm64**: [`bowrain-1.5.0-windows-arm64.zip`](https://github.com/neokapi/neokapi/releases/download/bowrain-v1.5.0/bowrain-1.5.0-windows-arm64.zip)

**Linux**
- **Linux amd64 (tar.gz)**: [`bowrain-1.6.0-linux-amd64.tar.gz`](https://github.com/neokapi/neokapi/releases/download/bowrain-v1.6.0/bowrain-1.6.0-linux-amd64.tar.gz)
- **Linux arm64 (tar.gz)**: [`bowrain-1.6.0-linux-arm64.tar.gz`](https://github.com/neokapi/neokapi/releases/download/bowrain-v1.6.0/bowrain-1.6.0-linux-arm64.tar.gz)

The release pages of [1.6.0](https://github.com/neokapi/neokapi/releases/tag/bowrain-v1.6.0) and [1.5.0](https://github.com/neokapi/neokapi/releases/tag/bowrain-v1.5.0) show the SHA-256 checksum of each file.
On Windows, you can also check the signature of the app under **Properties → Digital Signatures**.
<!-- END:downloads-bowrain-desktop -->

## kapi, for a repository {#kapi-for-a-repository}

[kapi](https://neokapi.github.io/kapi/get-started/installation) with the bowrain plugin
[connects a repository](/connect) to your workspace.

### Homebrew (macOS and Linux) {#homebrew-macoslinux}

This installs kapi and the plugin together:

```bash
brew install neokapi/tap/bowrain-cli        # stable
brew install neokapi/tap/bowrain-cli-beta   # beta
```

### WinGet (Windows) {#winget-windows}

```powershell
winget install Neokapi.KapiCli
kapi plugin install bowrain
```

WinGet offers a new kapi a few days after its plugin is out. Install or update the
plugin once `kapi version` prints the version of the plugin: an older kapi cannot open a
project that a newer plugin has opened.

### With kapi already installed {#with-kapi-already-installed}

```bash
kapi plugin install bowrain
kapi plugin list
```

kapi checks the plugin's signature when it installs it. To stay on one version, such as
in CI, add it to the command, `kapi plugin install bowrain@<version>`, or set it under
`plugins:` in `kapi.yaml`.
See [`kapi plugin`](https://neokapi.github.io/reference/commands/plugin).

## Next steps {#next-steps}

- [Quick start](/quickstart): your first document
- [Connect a repository](/connect): with kapi, or with the GitHub App
- [The desktop app](/server/desktop-app): signing in, and what the window adds
