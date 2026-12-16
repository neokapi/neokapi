---
sidebar_position: 19
id: plugin-host
title: "Note: The plugin host and plugin distribution (host/pluginhost)"
description: The dispatch cache, the daemon pool limits, the registry index cache, the packages a plugin author imports, the release platforms, and the shape of a plugin release.
keywords: [pluginhost, dispatch cache, daemon pool, KAPI_MAX_DAEMONS, registry index, release, tarball, implementation note]
architecture: ../../architecture/engine/plugin-system.md
---

# The plugin host and plugin distribution

Implements [the plugin system](../../architecture/engine/plugin-system.md).

## The dispatch cache {#the-dispatch-cache}

A single dispatch cache at `$XDG_CACHE_HOME/kapi/plugins-cache.json` stores
parsed manifests and pre-compiled JSON Schema validators. `KAPI_PLUGIN_CACHE`
overrides the path. kapi invalidates the cache with an mtime check on each
discovery root. If no root has changed since the last write, kapi loads the
cache and skips manifest parsing.

## The daemon pool {#the-daemon-pool}

kapi opens a gRPC client to the daemon's socket and sends concurrent requests.
The daemon runs until kapi exits or the daemon reaches its idle timeout. The
timeout is set per manifest and defaults to 5 minutes. `KAPI_MAX_DAEMONS`
limits the number of concurrent daemons (default 8), with LRU eviction.

The transport is a Unix-domain socket. kapi dials it as a gRPC client over
`unix`, so the transport works on POSIX systems only. Each plugin supplies its
own socket server.

## The registry index cache {#the-registry-index-cache}

A one-hour cache at `$XDG_CACHE_HOME/kapi/registry-index.json` keeps
auto-install prompts cheap. The explicit commands
`kapi plugin install / search / update-index` always fetch a fresh index.

## Code layout and distribution {#code-layout-and-distribution}

The framework module contains the packages a plugin author needs:

- `core/plugin/manifest`: manifest types plus the embedded JSON Schema.
- `core/plugin/proto`: the gRPC service definitions that a Mode-C daemon
  implements.
- `core/plugin/protoconvert`: Part ↔ proto translation.
- `core/plugin/conformance`: the protocol conformance suite.

You can import these four on their own. An out-of-tree plugin repository
depends only on a released framework module.

The host-side runtime is in `host/pluginhost/`. It covers discovery, dispatch,
the daemon pool, the registry client, cosign verification and the Mode-C
format client.

Native binaries ship for `linux/amd64`, `linux/arm64`, `darwin/arm64` and
`windows/amd64`. The release matrix excludes `darwin/amd64`, because Apple has
dropped Intel from new product lines and macos-13 runners on GitHub Actions are
scarce. Intel users can run the arm64 binary under Rosetta.

## Release shape {#release-shape}

Each plugin is released on its own tag, `<plugin>-vX.Y.Z`, through its own
workflow (`.github/workflows/release-<plugin>.yml`). The release builds one
tarball per platform. The plugin directory sits at the top level of the
tarball: `manifest.json`, the binary, and any schemas and bundled libraries.
The plugin's `LICENSE` text sits beside them, so each tarball includes the
terms of the work inside it. A plugin that bundles a third-party runtime also
ships that runtime's licence text.

The GitHub release is published as not-latest, so a tool that looks up the
repository's latest release still finds kapi. The same workflow run writes the
plugin's registry entry and renders its Homebrew formula from one set of
checksums. Both install channels therefore update from one tag.
