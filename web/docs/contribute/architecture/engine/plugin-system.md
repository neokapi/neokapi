---
id: plugin-system
sidebar_position: 5
title: "The plugin system"
description: "Plugins are manifest-driven, signed, out-of-process executables. kapi discovers them by location and runs them as subprocesses over gRPC, against a versioned protocol with a conformance suite that an out-of-tree repository can run."
keywords: [neokapi, architecture decision, plugin system, manifest, gRPC, protocol, conformance, out-of-process, cosign, sigstore, daemon]
---

# The plugin system

## Summary {#summary}

Plugins are manifest-driven, signed, out-of-process executables. Every plugin
ships a `manifest.json` that declares everything it provides: commands, MCP
tools, format readers and writers, segmenters, comment languages, source
connectors, project manifest schema extensions, config namespaces, command contributions,
and whether it supports the standard self-check. kapi reads all manifests at
startup and builds dispatch tables from them. There is no name fall-through.
kapi discovers plugins by their location
(`$KAPI_PLUGINS_DIR` > `$XDG_DATA_HOME/kapi/plugins/` > system roots) and never
reads `$PATH`. Each capability uses its own transport:

- **Mode A**: one-shot subprocess (commands)
- **Mode B**: long-lived stdio subprocess (MCP tools)
- **Mode C**: long-lived daemon over a Unix socket + gRPC (formats,
  segmenters, comment languages, source connectors)

The manifest schema also has a `tools` list for flow tools. kapi validates the
list and the conformance suite counts it, but the host registers no flow tool
from it. A plugin adds content processing through a format, a segmenter or a
comment language. If a plugin served a flow tool, that tool would write content
through the change contract ([the change contract](the-change-contract.md)),
and the host would turn the blocks it returns into operations.

Plugin tarballs are signed with cosign through Sigstore keyless OIDC. Before
unpacking, `kapi plugin install` verifies the SHA-256 and the Sigstore JSON
bundle against a certificate identity pinned in the registry. First-party and
third-party plugins use the same model. The default `kapi` binary is Apache-2.0
and contains no plugin code. A plugin is a separate executable. kapi finds it
through its manifest and runs it as a subprocess, so no plugin's licence or
dependencies are linked into the binary.

The contract is **versioned** and **independently verifiable**. The protocol is
specified in [Plugin protocol v1](/contribute/implementation/engine/plugin-protocol-v1).
`core/plugin/conformance` is that specification as executable code: a Go
package that a plugin repository imports from a released kapi to report its own
conformance in its own CI.

## Context {#context}

Plugins let third-party formats, tools, connectors and providers change
independently of the framework. The main requirements are:

- **License clarity.** kapi is Apache-2.0. If kapi bundled a plugin under a
  more restrictive licence, the combined binary would have to be distributed
  under those terms. The plugin model must let vendors ship their own binaries
  under their own licence terms, without re-licensing kapi.
- **Discoverability and consent.** When a teammate's `kapi.yaml` declares
  `requires: { myplugin: "^1.0" }`, kapi should offer a clear, one-step way to
  install the plugin, instead of a cryptic "extension group not registered"
  error.
- **Security.** Plugins run with full user privileges. Signature verification
  makes tampering and supply-chain attacks harder. This is supply-chain signing
  (cosign / Sigstore), which is separate from OS code signing and notarization.
  See [Plugin signing vs. OS notarization](#plugin-signing-vs-os-notarization).
- **Performance for format-heavy workloads.** A format plugin may process large
  binary documents at high throughput, while its runtime takes hundreds of
  milliseconds to start (a JVM, a Python interpreter, a model load). The model
  must support long-lived daemons that serve many concurrent requests. Then the
  startup cost is paid once per kapi session, and not once per document.
- **Any language from the start.** kapi publishes a language-neutral, versioned
  protocol spec, and plugin authors implement it in any language. A minimal Go
  reference plugin ships in `examples/plugins/hello/`.
- **Verifiable outside the repository.** A plugin does not have to live in this
  repository to be trusted. A plugin repository that depends only on a
  *released* kapi must be able to check the contract. Otherwise only tests in
  this repository could show whether a plugin still works, and every plugin
  would again depend on this repository's release cycle.

## Decision {#decision}

### Manifest {#manifest}

Every plugin's directory contains a `manifest.json`. It declares the plugin's
identity (`plugin`, `version`, `binary`, `license`, `author`, `homepage`,
`min_kapi_version`, `group`, `models`) and the capabilities it provides:

```json
{
  "manifest_version": "1",
  "plugin": "myplugin",
  "version": "1.4.0",
  "binary": "kapi-myplugin",
  "license": "Apache-2.0",
  "min_kapi_version": "1.0.0",
  "capabilities": {
    "commands": [],
    "command_contributions": [],
    "mcp_tools": [],
    "formats": [],
    "tools": [],
    "segmenters": [],
    "comments": [],
    "source_connectors": [],
    "schema_extensions": [],
    "config_namespaces": [],
    "selfcheck": true
  },
  "daemon": {
    "idle_timeout_seconds": 300,
    "handshake": { "type": "stdio-handshake", "fields": ["socket", "version"] }
  }
}
```

The required fields are `manifest_version`, `plugin`, `version` and `binary`.
`capabilities.features` optionally lists behaviour that an earlier release of
the plugin lacks. kapi uses the list to report what an older plugin leaves
undone, and ignores an unknown entry. An entry of `segmenters` states in
`side_effects` whether the engine sends the text of a project to a model, a
service or another program. If it states nothing, kapi treats the engine as one
that does, and applies the project's redaction rules
([Redaction](../context/redaction.md)). The `daemon` block is present only for
plugins that declare formats, segmenters, comment languages or source connectors
(Mode C). An entry of `models` pins each file it downloads and gives the license of
the model. It can also list the works the model is made of, with their licenses. kapi
shows the license and the works before it downloads the model.
`manifest.SupportedVersions` lists the manifest-document revisions
that a kapi binary accepts. The full schema is embedded at
`core/plugin/manifest/schema.json`, and the canonical Go types are in
`core/plugin/manifest/manifest.go`. The wire contract is specified in
[Plugin protocol v1](/contribute/implementation/engine/plugin-protocol-v1): every
manifest rule, all three transports, the Mode-C gRPC surface and the
conformance suite.

### Discovery {#discovery}

kapi scans this fixed list of locations in precedence order:

| Order       | Location                                                                | Purpose                      |
| ----------- | ----------------------------------------------------------------------- | ---------------------------- |
| 1 (highest) | `$KAPI_PLUGINS_DIR` (`:`-separated; `;` on Windows)                     | Dev / CI / sandbox           |
| 2           | `$XDG_DATA_HOME/kapi/plugins/` (default `~/.local/share/kapi/plugins/`) | `kapi plugin install` target |
| 3           | `/opt/homebrew/share/kapi/plugins/` (macOS, Homebrew)                   | OS package manager           |
| 3           | `/usr/local/share/kapi/plugins/` (macOS and Linux)                      | OS package manager           |
| 3           | `/usr/share/kapi/plugins/` (Linux distributions)                        | OS package manager           |

In each location, every direct entry that resolves to a directory with a
`manifest.json` is a plugin. kapi follows symlinks. A package manager installs
the plugin inside its own package prefix and links it into the shared root. For
example, a Homebrew formula stages `share/kapi/plugins/<plugin>` in its keg,
and `brew link` publishes it at `/opt/homebrew/share/kapi/plugins/<plugin>`. A
scan that only read names, or skipped links, would find nothing there. The
first match for a plugin name wins. If two or more different plugins declare
the same capability, kapi reports an error, lists the providers, and
dispatches that capability to none of them, however many declare it.
`KAPI_PLUGINS_DIR_ONLY` limits discovery to the first root. This keeps an
in-repo kapi isolated from the developer's installed plugins.
`kapi plugin install` then writes into that root, and fails when the root is
empty.

**Precedence over built-ins.** A plugin format registered under the *same
name* as a built-in format replaces the built-in's reader and writer. An
example is kapi-pdfium's `pdf` over the core PDF reader. A plugin that ships a
format under the framework's own name is written to replace it. A plugin format
with its own name that registers an *extension* of a built-in (`okf_json` beside
`json`) does not replace the built-in. Detection checks native formats
first. The plugin's format handles the extension only where no built-in
registers it, or where the user selects the plugin's engine with `--engine`, a
project manifest's `defaults.engine` or `defaults.formats.<name>.engine`, or the
config's `formats.engine` (see [the format
system](format-system.md#format-detection)). `SetFormatSource` gives a plugin's
formats `format.DefaultPluginPriority`, which is below
`format.DefaultBuiltInPriority`. So a detector that ranks by priority alone
(MIME type) gives the same result as the engine order. When two plugins use
the same name, kapi keeps the first registration.

kapi caches the parsed manifests and their compiled validators. It skips
manifest parsing when no discovery root changed
([the dispatch cache](../../implementation/engine/plugin-host.md#the-dispatch-cache)).

### Three transport modes {#three-transport-modes}

A plugin declares one or more capability sections in its manifest. kapi selects
the transport for each capability type.

#### Mode A: one-shot subprocess {#mode-a-one-shot-subprocess}

Used for `commands`. kapi forks and executes the plugin once per invocation:

```
<binary> command <name> [extra args/flags]
```

The plugin inherits stdin, stdout and stderr. The environment includes
`KAPI_PLUGIN_DIR`, `KAPI_PLUGIN_NAME` and `KAPI_PLUGIN_VERSION`. It inherits
kapi's environment **except** the provider API-key variables, because
installing a plugin does not give it the user's model credentials. The plugin
keeps no state between calls.

A command that fails prints the reason on stderr and exits with a code above
zero. kapi passes the code through and prints nothing more, so with `--json`
stderr contains the plugin's one object. A plugin that a signal ends prints no
reason, so kapi reports that failure itself.

#### Extending an existing command {#command-contributions}

A built-in command keeps its name and flags when a plugin is installed.
A plugin can provide its own command under a group or contribute an
optional step to a built-in command.

- **New command.** The group name defaults to the plugin name. If the
  group is available, the plugin's command is reachable as
  `kapi <group> <verb>`. An available verb can also appear at the top
  level. A built-in with the same name keeps the top-level spelling.
  A hidden command stays callable and is omitted from help and completion.
- **Extra step.** A contribution owns a set of flags on a built-in
  command. It cannot extend another plugin's command. The set attaches
  together so a conflict cannot leave a partial set or let an existing
  option trigger the handler. A conflict produces a warning. A string flag
  in the set can take an optional value (`optional_value`). Given with no
  `=`, kapi forwards the command's first argument as its value, or an empty
  value that the handler resolves to its own default.

The built-in action must succeed before an engaged handler runs.
For example, a setup command can write a local project manifest before a
contribution connects to a server. If the connection fails, the command
reports failure and `kapi.yaml` remains. The handler must tolerate another
attempt on that project. See [activation and forwarding](../../implementation/engine/plugin-protocol-v1.md#command-contributions).

#### Mode B: session subprocess {#mode-b-session-subprocess}

Used for `mcp_tools`. kapi starts one plugin process per `kapi mcp` session and
proxies tool calls over MCP-over-stdio:

```
<binary> mcp-server
```

#### Mode C: daemon over a Unix socket {#mode-c-daemon-over-a-unix-socket}

Used for `formats`, `segmenters`, `comments` and `source_connectors`. kapi
starts a long-lived plugin process. The plugin binds a Unix-domain socket,
prints one JSON line on stdout (the canonical handshake), and then serves gRPC
on the socket:

```
<binary> daemon
   ↓
{"socket":"/tmp/kapi-daemon-myplugin-12345.sock","version":"1.4.0"}
```

kapi opens a gRPC client to that socket and sends concurrent requests. The
daemon runs until kapi exits or the daemon reaches its idle timeout (set per
manifest). The number of concurrent daemons is capped
([the daemon pool](../../implementation/engine/plugin-host.md#the-daemon-pool)).
The transport is a Unix-domain socket and works only on POSIX systems at
present. Each plugin provides its own socket server.

The source-connector routes (`push`, `pull`, `status`, `ls`) parse their
arguments in kapi before kapi gets a daemon. `--help` prints the route's help.
A flag or a path that the route does not accept fails the command. In neither
case does a daemon start. kapi's persistent flags are parsed there and are not
passed on. The project resolves the same way as for every kapi command: `-p`,
then `KAPI_NO_PROJECT`, `KAPI_PROJECT` and the upward walk from the working
directory. The daemon receives the project's absolute root in `ProjectRef`.
With `KAPI_NO_PROJECT` set and no `-p`, the route does not run. A route that
fails under `--json` prints
[the error envelope](../surfaces/kapi-cli.md#exit-codes-and-the-error-envelope),
as kapi's own commands do.

### Lifecycle commands {#lifecycle-commands}

```
kapi plugin list                              # show installed plugins
kapi plugin install <name>                    # download + verify + register
kapi plugin install <name>@<version>          # pin a specific version
kapi plugin install <name> --channel beta     # pick a channel; persists for updates
kapi plugin update <name>                     # upgrade to latest matching constraint
kapi plugin update-index                      # explicit registry-index refresh
kapi plugin remove <name>                     # uninstall
kapi plugin prune                             # drop superseded installs
kapi plugin info <name>                       # show manifest details
kapi plugin search <query>                    # list registry candidates
kapi plugin verify <name>                     # re-check sha256 + signature
kapi plugin doctor                            # diagnose discovery and dispatch
kapi plugin registry add|list|remove          # manage registry indexes
kapi plugin rebuild-cache                     # force regenerate the dispatch cache
```

The generated [command reference](/reference/commands/plugin) lists each
command's flags.

### Project manifest `requires:` syntax {#recipe-requires-syntax}

A `kapi.yaml` declares plugin dependencies as a map from plugin name to
semver constraint:

```yaml
version: v1
name: my-app
requires:
  myplugin: "^1.0"
  okapi-bridge: ">=1.47.0"
```

Validation fails if a listed plugin is not registered. On a TTY, kapi prompts
to install the missing plugin and runs the command again. In CI it prints an
error that points to `kapi plugin install`. kapi rejects the bare-list form
(`requires: [myplugin]`) with a hint on how to fix it.

### The server extension {#the-venue-extension}

A `schema_extensions` entry can set `"venue": true`. This marks the key as the
project manifest's binding to a remote server: a server that stores the
content memory, runs the loop on organization keys, and has a review queue.
`KapiProject.Venue()` uses the flag to find the binding. It reads `url:`
and `converge:`. A server run also needs the plugin's `server-up` route.
Other fields under the key belong to the extension's own schema. At most one key across all installed plugins should set
the flag.

```json
{"name": "myvenue", "scope": "project", "group": "myvenue", "venue": true}
```

An unregistered key supplies no remote server. The native CLI can
still resolve the context backend from `server.url`. See
[the server protocol](../server/server-protocol.md#two-contracts) for the
requests that run inside the CLI and those that go through the plugin.

A manifest that declares a top-level key `kapi.yaml` no longer has, as a plugin
released before the key was renamed does, has that extension skipped. kapi
warns on each run with the plugin's update command, since project manifests now use
the replacing key and no plugin would read it.

The plugin's per-machine settings (`config_namespaces`) live in the config file
of the namespace's `app`, under the user config directory. `<APP>_CONFIG_DIR`
moves it, and without that variable `KAPI_CONFIG_DIR` does. The server plugin's
app is `kapi-server`, which also contains the sign-in metadata (`auth.json`), so
either variable moves both.

### Missing-plugin verbs {#missing-plugin-verbs}

A `kapi.yaml` does not need a `requires:` entry to depend on a plugin. A top-level
key that a plugin's `schema_extensions` own also declares the dependency. When
the plugin that decodes the key is absent, the key stays in `kapi.yaml`
unchanged.

The manifest model alone leaves one gap. When the plugin is not installed, its
verbs are not in the command tree, so cobra rejects them as unknown commands.
The error gives neither the cause nor the fix. kapi handles this the same way
as `requires:`. When the typed verb belongs to a plugin, no installed plugin
routes it, and `kapi.yaml` declares that plugin's key, kapi reports that the
plugin is missing and can install it. It prompts on a terminal, installs
under `--yes`, and then runs the verb the user typed. In CI, behind a pipe, or
under `--quiet`, it prints both install routes (`kapi plugin install`, at the
version released with this kapi, and the Homebrew formula) and exits
`ExitUsage`. A mistyped verb that belongs to no plugin keeps cobra's error and
its suggestions.

To do this, kapi needs one piece of data that is in the missing manifest: the
verbs the plugin provides. A compiled-in `host.PluginHint` table stores them:
the plugin name, the `kapi.yaml` key it owns, its non-colliding top-level verbs, and
its Homebrew formula. kapi reads this table **only** to build this message, and
never for dispatch, which stays manifest-driven. A drift test in the plugin's
own module checks each entry against that plugin's real manifest. So adding or
removing a verb fails the build until the table is updated.

### Missing-plugin formats {#missing-plugin-formats}

A collection can use a format that a plugin supplies. So the same `kapi.yaml` reads
on a machine with the plugin installed and fails to read on a machine without
it. Every command that works over the project's declared content must handle
this: `kapi status` and its review queue, a bare `kapi check`,
`kapi check --ship`, a check scoped to a diff, `kapi up` and its plan,
`kapi merge`, and the Checks, Review and run views in Kapi Desktop. Any
of them may find that one collection out of twenty cannot be opened.

These commands report that collection as unread, and check or measure the rest.
If they stopped instead, one optional dependency would make a whole project
impossible to report on. Also, the collections that do read are almost always
the ones the user asked about.

kapi always reports the skip. Coverage computed over content that was never
opened looks the same as coverage over content that was read and found
complete. So the run returns the unread files and their formats:

- `kapi status` lists the formats under `source.unreadable` in its JSON output.
- The check commands add a `format.no_reader` warning for each file to the
  `warnings` array of their JSON output, with the file in `source`. A check
  scoped to a diff also lists the file in its scope with the status
  `no_reader`. The Checks panel includes the same warnings in its result and
  shows them beside the verdict.
- Each command prints a warning on stderr with the format, the files and the
  plugin to install. `kapi up` and `kapi up --plan` include the same warnings
  in their result. A run emits an event on the run's event stream for each
  format it skipped, as the source settle does for a format it could not read.

An unread file never counts as checked or up to date. A check that reads part of
the declared content gives its verdict from that content. A run brings the
collections it can read up to date. If all content for a check, or for a `--ship` gate,
was unread, the check did not run, and the cause is `content_not_checked`. If
all content for a `kapi up` run was unread, the run fails and reports that
nothing was brought up to date. kapi never reports zero coverage as a pass.

kapi skips only on a missing reader. `registry.ErrUnknownFormat` is a sentinel,
so callers match it with `errors.Is` and not on the message text. An unknown
format means the file was never opened. Any other read error means the file was
opened and is broken, and that still fails the command.

The skip applies to files that kapi finds through `kapi.yaml`. A file given on
the command line, or content read under a format set with `--format`, still
fails the command when no reader for that format is installed. A `kapi up` run
with `--fail-on-unknown` fails the same way. A request for one unit in such a
file, such as reviewing, approving or editing it, also fails, and its error
gives the plugin to install. Nothing is recorded for the unit.

A file declared for its comments, in a language that only a plugin reads, is
reported the same way when that plugin is absent. Without a manifest, kapi
looks up the plugin in a compiled-in table in `host/check_comments_plugin.go`.
The table maps each extension to its language and plugin, and a test checks the
table against the plugin's manifest. The warning gives the language's comments
and the plugin to install, and the file never counts as checked.

A gate written for content in a plugin format installs that plugin
(`make check-governed-prose` stages it). The skip applies to the project-wide
sweep, and not to a gate built for the collection.

### Registry and signing {#registry-and-signing}

A registry is a JSON index served over HTTPS. The default registry is
`https://neokapi.github.io/registry/manifest-plugins.json`. The schema maps
plugin name → versions → per-platform tarball URL, SHA-256, and cosign
certificate identity:

```json
{
  "plugins": {
    "okapi-bridge": {
      "versions": {
        "1.47.0": {
          "channel": "stable",
          "min_kapi_version": "0.1.0",
          "platforms": {
            "darwin/arm64": {
              "url": "https://github.com/.../kapi-okapi-bridge_1.47.0_darwin_arm64.tar.gz",
              "sha256": "...",
              "signature": "https://.../kapi-okapi-bridge_1.47.0_darwin_arm64.tar.gz.sigstore.json",
              "cert_identity": "https://github.com/neokapi/okapi-bridge/.github/workflows/release.yml@refs/tags/v2.46.0",
              "cert_oidc_issuer": "https://token.actions.githubusercontent.com"
            }
          }
        }
      }
    }
  }
}
```

`kapi plugin install` downloads the tarball and the Sigstore JSON bundle. It
verifies the SHA-256 against the hash pinned in the registry. It then verifies
the bundle's signing certificate against the pinned identity and OIDC issuer
with [`sigstore-go`](https://github.com/sigstore/sigstore-go). If a registry
entry lacks a signature, certificate identity or OIDC issuer, the install fails
unless you pass `--unsafe`. `--unsafe` skips both the hash check and the
signature check, and prints a warning.

Auto-install prompts read a cached registry index. An explicit
`kapi plugin install / search / update-index` always fetches a fresh copy
([the index cache](../../implementation/engine/plugin-host.md#the-registry-index-cache)).

### Plugin signing vs. OS notarization {#plugin-signing-vs-os-notarization}

Plugin signing is a different trust layer from the OS code signing on the kapi
CLI and desktop apps. The two layers are independent and check different
things:

| Layer | Question | Mechanism | Triggered by |
| ----- | -------- | --------- | ------------ |
| **Supply chain** | Is this the genuine, untampered plugin? | cosign / Sigstore bundle + SHA-256, verified at install | every `kapi plugin install` |
| **OS Gatekeeper / SmartScreen** | Will the OS let the binary run without a warning? | Apple Developer ID + notarization (macOS); Authenticode (Windows) | the `com.apple.quarantine` xattr, set only by browser and mail downloads |

Plugins use the **supply-chain** layer only. `kapi plugin install` fetches
tarballs over HTTPS with Go's HTTP client, which does **not** set the
quarantine attribute, and unpacks them under the data directory. The extracted
binary is never quarantined, so macOS Gatekeeper and Windows SmartScreen never
check it. A plugin needs no Apple notarization or Authenticode signature to
run. The cosign signature and the SHA-256 check provide the integrity
guarantee, and kapi enforces them on every platform.

The kapi CLI and desktop apps are the opposite case. They **are**
Developer-ID-signed and notarized (macOS) and Authenticode-signed (Windows).
Users download them in a browser, so they arrive quarantined and must pass
Gatekeeper or SmartScreen on first launch.

The same reasoning applies to a plugin that is native code, for example a JVM
app-image with a bundled runtime. Installed without quarantine by
`kapi plugin install` and verified by cosign and SHA-256, it runs without
OS-level signing. We do not deep-sign and notarize such a plugin (the launcher
plus every bundled dynamic library, for each version × OS × architecture),
because it adds nothing for the programmatic install path. A plugin would need
OS code signing only if it were also distributed as a **direct browser
download**, which is out of scope for the registry-driven model.

### JSON Schema validation for `schema_extensions` {#json-schema-validation-for-schema_extensions}

A plugin can declare project manifest schema keys that it owns:

```json
{
  "schema_extensions": [
    { "name": "myplugin", "scope": "project", "json_schema": "schemas/myplugin.json" }
  ]
}
```

When the plugin is registered, kapi loads `<plugin-dir>/schemas/myplugin.json`,
compiles it, and registers an extension decoder with `core/project`. When a
`kapi.yaml` is loaded, the decoder validates the YAML payload against the compiled
schema. Errors show `kapi.yaml` path prefix and the JSON Schema constraint that
failed.

### Protocol versioning and conformance {#protocol-versioning-and-conformance}

The protocol has one version for the whole protocol, separate from kapi
releases. `conformance.ProtocolVersion` is the revision that this repository
implements. Within a version, the rules are **additive**. New capabilities,
manifest fields and conformance checks can be added. An existing rule does not
change, and a check ID is never renamed or reused. A change that would break a
conforming plugin requires a new protocol version.

There is **no protocol-version handshake on the wire**. kapi reads the
manifest from disk before it launches any process. So kapi detects
incompatibility from the manifest instead of negotiating at runtime, and
discovery launches no subprocess.

`core/plugin/conformance` is the specification as executable code. It is a
black-box driver that tests the manifest rules, the standard verbs, and the
transports that a manifest declares, against an installed plugin directory.
Three properties make it usable outside this repository, and each one limits
where the package can live:

- **It is in the framework layer, so it is cheap to import.** It is in the
  framework module and depends only on `core/plugin/manifest`,
  `core/plugin/proto` and gRPC. It uses no host module, no CLI, no cobra tree
  and nothing under a copyleft licence. A plugin repository adds one `require`
  on a released `github.com/neokapi/neokapi`.
- **It is black-box, so it works for any language.** It reads no plugin
  source, and it starts the plugin the same way the host does. The same code
  checks a JVM plugin and a Go plugin.
- **It has no side effects by default.** It runs only the read-only standard
  verbs, plus invalid arguments that test whether a plugin rejects them.
  Running a declared command, reading a document through a declared format, or
  calling a segmenter is opt-in. Only the plugin author can judge which
  capabilities are safe to run unattended.

Checks are `required` or `advisory`. An advisory failure is reported but does
not prevent conformance. It marks something the host accepts today that a
plugin should still fix. A check that does not apply is skipped and never
failed. The authoritative check list is `conformance.Checks()`.

This lets a plugin repository own its tests. It runs the suite against released
kapi versions on its own schedule and reports its own conformance. None of this
builds, tests or gates anything in this repository.

### First-party plugins {#first-party-plugins}

The first-party plugins are under `plugins/`, one module each. They are listed
in the [registry](https://github.com/neokapi/registry) like any third-party
plugin. They cover the capability kinds that the framework keeps out of its own
binary: native-library formats (PDF through PDFium, source code through
tree-sitter), ML segmentation, speech and media recognition, vision layout, and
the embedding model behind the similarity checks. Two of them are described
here because they affect the format system. The others are described with
their capability ([Segmentation](../multilingual/segmentation.md),
[Multimodal content](../multilingual/multimodal-content.md),
[Document structure tiers](document-structure-tiers.md)).

**kapi-pdfium** (`plugins/pdfium/`) is a first-party Mode-C format plugin. It
provides a high-fidelity `pdf` reader based on Google's PDFium (via cgo). It
extracts correct text, including CID/Type0 fonts and CJK, per-block and
per-glyph geometry, and document structure. It runs as an isolated daemon, so a
crash on a malformed PDF ends the subprocess and not kapi. The CLI's Homebrew
formula depends on the plugin's formula, so `brew install` installs it too. Any
other install adds it with `kapi plugin install pdfium`. The desktop app
installs it on demand the first time you open a PDF. Both hosts run it through
the same discovery and daemon pool, so there is one engine for all hosts. The
full PDF subsystem is described in
[Document structure tiers](document-structure-tiers.md).

**kapi-sourcecode** (`plugins/sourcecode/`) is a first-party Mode-C format
plugin. It provides a `sourcecode` reader over tree-sitter grammars. It finds
which strings in a program are prose, which no other reader can do. A Homebrew
cask contains both `desc "Desktop workbench…"` and
`zap trash: ["~/Library/Caches/Kapi"]` as string literals. A pattern cannot
distinguish them. The syntax tree can, because it records that the first is an
argument to `desc` and the second is an element of an array. A `kapi.yaml` lists
the calls that contain prose with `node_path_patterns`, in the same way it
lists the keys that contain prose in YAML or JSON.

The reader is **read-only**. It is declared as `capabilities: ["read"]`, and
neither side of the boundary has a writer. A round-trip error in a document
damages a paragraph. In a program, it produces code that does not compile, or
code that compiles with a changed string escape. Writing into source code is a
codemod, a separate discipline with its own correctness conditions, and it is
out of scope.

Like the PDF reader, it runs as a daemon, so a parser fault stays in the
subprocess. Its config is in core (`core/formats/sourcecode`) while the cgo
code stays in the plugin. So the format has one config definition, and the
grammars stay out of the framework.

The same plugin locates comments for the languages that its manifest lists
under `capabilities.comments`, such as TypeScript, Python and CSS, for the
comment layer ([the format system](format-system.md#the-comment-layer)). The
host sends a file's bytes over the `LocateComments` RPC and reads back the same
data that a built-in comment provider returns: byte spans, subjects, doc flags,
runs and the comments that were set aside. The manifest declares each
language's canary, so the host stores the canary's bytes and sends them
through the same RPC beside every real file. The manifest also lists each
language's comment markers. The host uses them to read a single comment line
when a `kapi.yaml` declares comment directives.

For a language whose entry declares `rewrite`, the host writes comments back,
and the plugin still writes nothing. The host renders the text into the
comment's layout and inserts it into the file. It then sends the rewritten
bytes through `LocateComments`, and the plugin's reading of the result checks
the rewrite. There is no call for writing. The declaration includes a write
canary and the formatters that a project in the language can use. The host
runs the formatter that the file's project configures, and writes nothing when
no formatter runs ([the format system](format-system.md#the-comment-layer)).

A **separately licensed platform plugin** shows the licence boundary that the
model is designed for. It attaches through the manifest model and is
distributed under its own terms through its own Homebrew formula. That formula
depends on `kapi` and places its binary in `share/kapi/plugins/<plugin>/`. It
requires no re-licensing of `kapi`.

A minimal Go reference plugin in `examples/plugins/hello/` covers Mode A and
Mode B with no third-party dependencies.

## Code layout and distribution {#code-layout-and-distribution}

The framework module contains the parts a plugin author needs: the manifest
types and schema, the gRPC service definitions, the Part conversion and the
conformance suite. Each can be imported on its own, so an out-of-tree plugin
repository depends only on a released framework module. The host-side runtime
is in `host/pluginhost/`. A plugin releases on its own tag, and its tarball
includes its own licence text
([layout, platforms and release shape](../../implementation/engine/plugin-host.md#code-layout-and-distribution)).

## Related {#related}

- [The format system](format-system.md): how plugin and bridge formats register into the one registry
- [The tool system](tool-system.md): plugin-contributed tool-group members, such as segmentation engines
- [Flows and I/O binding](flows-and-io-binding.md): the `source_connectors` capability as a provider binding
- [Document structure tiers](document-structure-tiers.md): the first-party PDF plugin in detail
- [The project model](../context/project-model.md): `requires:` and `kapi.yaml` schema extensions plugins own
- [`core/plugin/manifest/`](https://github.com/neokapi/neokapi/tree/main/core/plugin/manifest): Go types and embedded JSON Schema
- [`host/pluginhost/`](https://github.com/neokapi/neokapi/tree/main/host/pluginhost): host-side runtime (discovery, dispatch, daemon pool, registry, cosign)
- [`examples/plugins/hello/`](https://github.com/neokapi/neokapi/tree/main/examples/plugins/hello): minimal Go reference plugin
- [`core/plugin/conformance/`](https://github.com/neokapi/neokapi/tree/main/core/plugin/conformance): the protocol conformance suite, importable from a released kapi
- [neokapi/okapi-bridge](https://github.com/neokapi/okapi-bridge): a third-party plugin in a non-Go language (a JVM Mode-C daemon exposing the Okapi Framework's filters); it uses released kapi versions and reports conformance on its own schedule
- [neokapi/registry](https://github.com/neokapi/registry): the published plugin index

## Implementation notes {#implementation-notes}

- [Plugin protocol v1](../../implementation/engine/plugin-protocol-v1.md): the versioned protocol specification and conformance suite
- [Plugin model (the in-process registry contract)](../../implementation/engine/plugin-model.md): the in-process registry a plugin binary composes its features with
- [The plugin host and plugin distribution (host/pluginhost)](../../implementation/engine/plugin-host.md): the dispatch cache, daemon pool, index cache, code layout and release shape
