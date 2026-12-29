---
sidebar_position: 5
title: Plugin System
description: neokapi plugins are manifest-driven, signed, out-of-process executables. Each plugin ships a manifest.json declaring the commands, MCP tools, formats, tools, source connectors, and kapi.yaml schema it provides; kapi discovers them by location and dispatches over one of three transport modes.
keywords: [plugin system, manifest.json, gRPC, daemon, Mode A B C, Okapi bridge, kapi plugin install, requires, neokapi plugins]
---

# Plugin System

neokapi plugins are **manifest-driven, signed, out-of-process executables**. The
default `kapi` binary is Apache-2.0 and links no plugin's code: a plugin is
discovered on disk through its manifest and dispatched as a subprocess, so its
dependencies and its licence stay in its own binary. Everything beyond the
core (cloud sync, the Okapi filter bridge, third-party formats) ships that
way.

[Plugin System](/contribute/architecture/engine/plugin-system)
contains the design rationale; the [Plugin model note](/contribute/implementation/engine/plugin-model)
covers the in-process side: how the Go code _inside_ a plugin
binary wires its features into the shared `cli.App`.

## The manifest {#the-manifest}

Every plugin's directory contains a `manifest.json` declaring its identity
(`plugin`, `version`, `binary`, `license`, `min_kapi_version`, `group`) and the
capabilities it provides:

```json
{
  "manifest_version": "1",
  "plugin": "myplugin",
  "version": "1.4.0",
  "binary": "kapi-myplugin",
  "license": "Apache-2.0",
  "min_kapi_version": "1.0.0",
  "capabilities": {
    "commands": [...],
    "mcp_tools": [...],
    "formats": [...],
    "tools": [...],
    "source_connectors": [...],
    "schema_extensions": [...]
  },
  "daemon": {
    "idle_timeout_seconds": 300,
    "handshake": { "type": "stdio-handshake", "fields": ["socket", "version"] }
  }
}
```

The `daemon` block appears only when a plugin declares formats, tools, or source
connectors (the Mode-C transport, below).

A `formats` entry describes the format (`name`, `display_name`, `extensions`,
`mime_types`, `family`) and lists its `capabilities` (`read`, `write`,
`generative`, `interchange`, `multilingual`). Declare `multilingual` when one file
of the format contains each text in every language and the writer adds a language
beside the others. A writer that can write a changed attribute of an
inline code declares `writable_attrs`, a code type (`link:hyperlink`, or `*`)
mapped to the attributes it writes; one that can write a new paired code declares
`synthesizes`, the vocabulary types it writes. The change applier applies
`set_attribute` and `mark` to the format's blocks only where these declare them,
and the plugin's writer receives the code with the new value among its
attributes, or a new code with its type and attributes and no data, and spells it
in the document. When the plugin's writer replaces a built-in writer of the same
format, these declarations replace the built-in's, so a plugin that declares
neither takes neither operation. The canonical Go types are in
[`core/plugin/manifest/manifest.go`](https://github.com/neokapi/neokapi/blob/main/core/plugin/manifest/manifest.go),
and the embedded JSON Schema at `core/plugin/manifest/schema.json`.

kapi reads every manifest at startup and builds dispatch tables from them. A
capability dispatches only if a manifest declares it; kapi never falls back to a
name match or a `$PATH` lookup.

## Translations {#translations}

A plugin can ship translations of its own texts. Put one compiled gettext catalog
per language into an `i18n/` directory beside `manifest.json`, named after the
language: `i18n/nb.mo`. kapi uses it when that is the language of the interface
(`--lang`, `KAPI_LANG`, or `language` in the configuration). `nb.mo` also covers
`nb-NO`.

Each entry has the key of the text as its context (`msgctxt`) and the English text
from the manifest as its `msgid`:

```po
msgctxt "formats.demo.displayName"
msgid "Demo file"
msgstr "Demofil"
```

Compile the file with `msgfmt -o i18n/nb.mo nb.po`. The keys are:

| Text in `manifest.json` | Key |
| --- | --- |
| `description` of the plugin | `plugins.<plugin>.description` |
| `display_name` of a format | `formats.<format>.displayName` |
| `short` and `long` of a command | `cli.commands.kapi.<command>.short`, `.long` |
| `description` of a flag that the plugin adds to a kapi command | `cli.commands.kapi.<command>.flags.<flag>.usage` |

Write a command as the user types it, with a dot between the words:
`cli.commands.kapi.demo.config.short` for `kapi demo config`. The help of a command
is built before kapi reads its flags, so it follows `KAPI_LANG` and the
configuration, and not `--lang`. What the plugin's own executable prints, such as
the flags of its own commands, is for the plugin to translate.

A text stays in English when the catalog has no entry for it, or when the English
text in the manifest has changed since. A plugin can't replace kapi's own
translations. If the file is not a compiled catalog, kapi prints a warning and shows
the English texts.

## Discovery {#discovery}

Plugins are discovered structurally by location, in precedence order:

| Order       | Location                                                       | Purpose                       |
| ----------- | -------------------------------------------------------------- | ----------------------------- |
| 1 (highest) | `$KAPI_PLUGINS_DIR` (`:`-separated; `;` on Windows)            | Dev / CI / sandbox            |
| 2           | `$XDG_DATA_HOME/kapi/plugins/` (`~/.local/share/kapi/plugins/`) | `kapi plugin install` target  |
| 3           | system roots (`/opt/homebrew/share/kapi/plugins/`, `/usr/local/share/kapi/plugins/`, `/usr/share/kapi/plugins/`) | OS package managers |

Set `KAPI_PLUGINS_DIR_ONLY=1` to search `$KAPI_PLUGINS_DIR` alone (an empty
value then means no plugins at all). An isolated test or CI run uses it to keep
user-installed and Homebrew-installed plugins out of the picture. With it set,
`kapi plugin install` and `kapi plugin update` write to the first
`$KAPI_PLUGINS_DIR` entry, and fail when `$KAPI_PLUGINS_DIR` is empty.

Within each location, every direct entry that resolves to a directory containing
a `manifest.json` is a plugin. A symlink counts, so a system root works: a
package manager stages the plugin inside its own package prefix
and links it into the shared root (Homebrew links
`/opt/homebrew/share/kapi/plugins/<plugin>` to the formula's keg).
First-match-wins on plugin name. Two or more different plugins declaring the
same capability is an error: kapi prints the providers and dispatches that
capability to none of them. A consolidated dispatch cache at
`$XDG_CACHE_HOME/kapi/plugins-cache.json` skips manifest parsing when nothing
discovery read has changed.

### Which plugins kapi runs {#which-plugins-kapi-runs}

A plugin is an executable kapi runs as you, so kapi loads one only when no
other user can replace it. For the binary, the plugin's directory and the root
it was found in, in every root including the system ones:

- the owner is you or root;
- no other user may write it;
- its group may write it only when that group is root's or an administrators'
  group (`admin`, `wheel`, `sudo`). Homebrew's plugin directories, owned by you
  with mode 755, pass.

kapi checks when it discovers plugins and again just before it runs a binary.
A rejected plugin is listed by `kapi plugin list` and `kapi plugin doctor` with
the reason and the command that fixes it, such as `chmod o-w <path>`. The fix
takes effect on the next command. The dispatch cache is read only when nobody
else can write it, and kapi takes each cached plugin's root from the roots it
searches now, not from the cache file.

The check does not cover:

- the directories above a plugin root, such as `$HOME` or
  `/opt/homebrew/share`, which kapi neither creates nor inspects;
- Windows, where access is an access control list rather than mode bits. A
  faithful check would read each path's owner and access control list and
  reject an entry that lets anyone but you, SYSTEM and Administrators write.
  kapi does not do that, so on Windows the check rejects nothing;
- a change between the check and the moment the binary starts.

## Three transport modes {#three-transport-modes}

A plugin declares one or more capability sections; kapi picks the transport per
capability type.

- **Mode A: one-shot subprocess** (`commands`). kapi forks `<binary> command <name> [args]`
  once per invocation, inheriting stdio and propagating the exit code. No state
  survives across calls.
- **Mode B: session subprocess** (`mcp_tools`). kapi spawns `<binary> mcp-server`
  once per `kapi mcp` session and proxies tool calls over MCP-over-stdio.
- **Mode C: daemon over Unix socket** (`formats`, `tools`, `source_connectors`).
  kapi spawns `<binary> daemon`; the plugin binds a Unix-domain socket and prints
  one JSON handshake line on stdout, then serves gRPC on the socket:

  ```
  {"socket":"/tmp/kapi-daemon-myplugin-12345.sock","version":"1.4.0"}
  ```

  kapi opens a gRPC client to that socket and dispatches concurrent requests. The
  daemon stays alive until kapi exits or hits its idle timeout (per-manifest,
  default 5 min). Concurrent daemons are capped via `KAPI_MAX_DAEMONS` (default 8)
  with LRU eviction. Format and tool capabilities register into the standard
  `FormatRegistry` / `ToolRegistry` and are indistinguishable from native ones at
  the API level. The Okapi bridge is the canonical Mode-C plugin; see
  [Standard plugins](#standard-plugins).

The host-side runtime (discovery, dispatch, the daemon pool, the registry
client, and signature verification) is in
[`host/pluginhost/`](https://github.com/neokapi/neokapi/tree/main/host/pluginhost).

## Declaring a plugin dependency {#declaring-a-plugin-dependency}

A `kapi.yaml` declares the plugins it needs as a map of name → semver
constraint:

```yaml
version: v1
name: my-app
requires:
  myplugin: "^1.0"
  okapi-bridge: ">=1.47.0"
```

Loading `kapi.yaml` fails if a named plugin is not registered. On a TTY, kapi
offers to install it and retries; in CI it prints an actionable error pointing at
`kapi plugin install`.

A `kapi.yaml` can also imply a plugin without naming it: declaring a top-level key
that a plugin's `schema_extensions` own (`server:`, from the platform plugin) is
the declaration. Typing one of that plugin's verbs without it installed gets the
same offer rather than an unknown-command error: a prompt on a terminal, an
install under `--yes`, then the verb runs; in CI or under `--quiet` it exits
with code 2. A mistyped verb is left alone, keeping cobra's suggestions. See
[The plugin system](/contribute/architecture/engine/plugin-system#missing-plugin-verbs).

A `schema_extensions` entry may also set `"venue": true`, marking its key as the
project manifest's binding to a remote server. kapi reads `url:` and
`converge:` out of that block to determine where `kapi up` runs, and finds the
block by the flag rather than by the key's name. See
[The plugin system](/contribute/architecture/engine/plugin-system#the-venue-extension).

## Lifecycle commands {#lifecycle-commands}

```bash
kapi plugin list                       # show installed plugins
kapi plugin install <name>             # download + verify signature + register
kapi plugin install <name>@<version>   # pin a specific version
kapi plugin update <name>              # upgrade to latest matching constraint
kapi plugin remove <name>              # uninstall
kapi plugin info <name>                # show manifest details
kapi plugin search <query>             # list registry candidates
kapi plugin verify <name>              # re-check sha256 + signature
kapi plugin update-index               # refresh the cached registry index
kapi plugin rebuild-cache              # force a rebuild of the plugin dispatch cache
```

`kapi plugin install` resolves the plugin from a registry: a JSON index served
over HTTPS that maps plugin → versions → per-platform tarball URL, SHA-256, and a
cosign certificate identity. Tarballs are cosign-signed via Sigstore keyless
OIDC; install verifies the SHA-256 and the signing certificate against the
registry-pinned identity before unpacking. Installing an unsigned plugin fails
without `--unsafe`.

## Standard plugins {#standard-plugins}

- **A platform plugin**: cloud-server sync (`push` / `pull` / `auth`),
  distributed separately on its own license terms. It demonstrates how a
  separately-licensed plugin attaches over the manifest model without
  re-licensing `kapi`: installed via its own Homebrew formula, which drops its
  binary into `share/kapi/plugins/<plugin>/`.
- **okapi-bridge**: a JVM-backed Mode-C daemon exposing the Okapi Framework's
  Java filter library to neokapi, developed in its own repository,
  [neokapi/okapi-bridge](https://github.com/neokapi/okapi-bridge). It is outside
  the product surface as the reference implementation of a third-party kapi
  plugin in a non-Go language, and its CI runs the
  [conformance suite](/contribute/implementation/engine/plugin-protocol-v1#conformance-suite)
  against released kapi versions. Any plugin repository can verify itself against
  the contract the same way.
- **On-device ML sidecars**: cgo plugins that run native ML in their own
  subprocess so the heavy stack (onnxruntime, whisper.cpp, PDFium, ffmpeg,
  tree-sitter grammars) never enters the portable `kapi` binary: `kapi-sat`
  (segmentation), `kapi-vision` (OCR/layout), `kapi-asr` (speech-to-text),
  `kapi-av` (audio/video), `kapi-pdfium` (PDF), and `kapi-sourcecode` (product copy
  inside source files).

For on-device **LLM** text generation (translation, chat, checks, voice), kapi
drives a local [Ollama](https://ollama.com) runtime. Ollama runs GGUF models on
the GPU (Metal/CUDA), and you manage it through `kapi models ollama` and
`--provider ollama`. In the browser, the
[Flow workspace lab](/framework/explorers/flow-workspace) runs a local model via WebGPU instead, since a web
page cannot reach a local daemon.

A minimal Go reference plugin in
[`examples/plugins/hello/`](https://github.com/neokapi/neokapi/tree/main/examples/plugins/hello)
covers Mode A + B with no third-party dependencies.

## Retiring a plugin {#retiring-a-plugin}

kapi marks a superseded plugin **retired**. `kapi-llm` is one: the built-in
Ollama provider does its work. An installed binary can still be on disk, and
the registry may be offline or pinned, so retirement is signalled in two places:

- **A compiled-in tombstone** (`host/pluginhost/tombstones.go`) is the
  offline-authoritative source. It records the plugin name, the kapi version that
  retired it, the reason, and the replacement. Its mere presence in a build is the
  version gate: an older kapi has no entry. Retirement therefore applies
  with no network and with the binary still installed.
- **A registry `deprecated` field** on the plugin entry is the faster,
  reversible, network-side signal. It blocks new installs and takes the plugin
  out of `kapi plugins search` without waiting for a kapi release. When the two
  differ, the built-in tombstone wins for load-time enforcement.

A retired plugin stays **listed but inert**: kapi registers none of its dispatch
routes (commands, formats, segmenters), so it is never loaded or run, and it
contributes no models to `kapi models`. `kapi plugins list` shows it as `retired`
with the reason and replacement; `kapi plugins install` rejects a (re)install of it.
kapi leaves software on disk in place until you run **`kapi plugins prune`**. It
removes retired user installs after confirmation (`--yes`, `--dry-run`), prints
the OS command for system (Homebrew) installs, and leaves those installs,
downloaded model caches and configuration alone.

## Related {#related}

- [Plugin System](/contribute/architecture/engine/plugin-system): full design rationale and the registry/signing model
- [Plugin model note](/contribute/implementation/engine/plugin-model): the in-process registry contract a plugin binary uses to wire features into `cli.App`
- [Plugin protocol v1](/contribute/implementation/engine/plugin-protocol-v1): the language-neutral specification an out-of-tree plugin repository builds and verifies against
