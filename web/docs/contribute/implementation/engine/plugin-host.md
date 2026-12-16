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

A consolidated dispatch cache at `$XDG_CACHE_HOME/kapi/plugins-cache.json`
(`KAPI_PLUGIN_CACHE` overrides the path) holds
parsed manifests plus pre-compiled JSON Schema validators. The cache is
invalidated by an mtime check on each discovery root: if none of the roots
changed since the last write, kapi loads the cache and skips manifest parsing
entirely.

## The daemon pool {#the-daemon-pool}

kapi opens a gRPC client to that socket and dispatches concurrent requests. The
daemon stays alive until kapi exits or hits its idle timeout (per-manifest,
default 5 minutes). Concurrent daemons are capped via `KAPI_MAX_DAEMONS`
(default 8) with LRU eviction. The transport is a Unix-domain socket, dialed by
kapi as a gRPC client over `unix`, and is POSIX-only today. Each plugin supplies
its own socket server.

## The registry index cache {#the-registry-index-cache}

A one-hour cache at `$XDG_CACHE_HOME/kapi/registry-index.json` keeps auto-install
prompts cheap; explicit `kapi plugin install / search / update-index` always
fetches fresh.

## Code layout and distribution {#code-layout-and-distribution}

The framework module keeps the parts a plugin author needs:
`core/plugin/manifest` (manifest types plus the embedded JSON Schema),
`core/plugin/proto` (the gRPC service definitions a Mode-C daemon implements),
`core/plugin/protoconvert` (Part ↔ proto translation), and
`core/plugin/conformance` (the protocol conformance suite). Those four are
importable on their own: an out-of-tree plugin repository depends on
a released framework module and nothing else.

The host-side runtime (discovery, dispatch, the daemon pool, the registry
client, cosign verification, and the Mode-C format client) is in
`host/pluginhost/`.

Native binaries ship for `linux/amd64`, `linux/arm64`, `darwin/arm64`, and
`windows/amd64`. `darwin/amd64` is not in the release matrix:
Apple has dropped Intel from new product lines and macos-13 runners on GitHub
Actions are scarce. Intel users can run the arm64 binary under Rosetta.

## Release shape {#release-shape}

A plugin releases on its own tag, `<plugin>-vX.Y.Z`, through its own workflow
(`.github/workflows/release-<plugin>.yml`). The release builds one tarball per
platform with the plugin directory at its top level (`manifest.json`, the
binary, any schemas and bundled libraries) and the plugin's `LICENSE` text
beside them, so a tarball carries the terms of the work it contains; a plugin
that bundles a third-party runtime ships that runtime's licence text too. The
GitHub release is published as not-latest, so a tool resolving the repository's
latest release still finds kapi, and the same run writes the plugin's registry
entry and renders its Homebrew formula from one set of checksums, so the two
install channels move on one tag.
