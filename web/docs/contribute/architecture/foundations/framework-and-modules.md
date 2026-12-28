---
id: framework-and-modules
sidebar_position: 1
title: "The framework and its modules"
description: "How the CLI and desktop share the neokapi framework and host, which code runs in a separate process, and how the build checks dependencies."
keywords: [neokapi, architecture decision, Go modules, go.work, multi-module, module boundary, Apache-2.0]
---

import { TypeDiagram } from "@neokapi/docs-shared";

# The framework and its modules

## Summary {#summary}

neokapi is the Go framework. kapi and kapi-desktop use the same host
runtime to work with project files. Each application has its own interface.
You can embed the framework without either application.

## Context {#context}

A change to a term rule should have the same effect in a local check and a
server review. A change to a command flag should affect only callers of that
command. The module boundary separates reusable operations from the code
that presents them.

## Decision {#decision}

### Identity {#identity}

The framework reads documents into a common content model. Tools check,
edit and translate blocks in a [processing flow](../engine/processing-engine.md).
A format writer applies the changes to the document. The framework also
defines how to resolve terms, voice profiles and recorded decisions for a
piece of content.

The host applies those operations to a checkout and its workspace. A
[server](../server/server-protocol.md) adds shared state and runs
work on behalf of a project. You can still run a local check without
starting a server.

Format fidelity is a property of a reader or writer and an operation. It is not
a general claim about the engine. Separate tests cover three cases: byte
preservation when nothing is edited, preservation outside edited content, and
semantic round-trip equivalence. Check results also separate completed analysis
from analysis that was not requested or is not supported. A passing configured
gate does not certify every property of a document.

### The modules {#the-modules}

| Module | Import path | Directory | Role |
| --- | --- | --- | --- |
| Framework | `github.com/neokapi/neokapi` | `.` | Content model, formats, tools, flows, the plugin manifest and protocol, content memory, terms, model providers |
| Host | `github.com/neokapi/neokapi/host` | `host/` | Project operations, workspace access, plugin discovery and dispatch |
| CLI | `github.com/neokapi/neokapi/cli` | `cli/` | Cobra commands, flags and output formatting |
| kapi | `github.com/neokapi/neokapi/kapi` | `kapi/` | Assembles the command tree and starts the CLI |
| kapi-desktop | `github.com/neokapi/neokapi/kapi-desktop` | `apps/kapi-desktop/` | Wails v3 desktop app |
| Processing plugins | `github.com/neokapi/neokapi/plugins/<name>` | `plugins/<name>/` | Separate executables for capabilities such as reading a format |

<TypeDiagram
  boxes={[
    { name: "kapi", col: 0, sub: "CLI entry point", role: "io" },
    { name: "cli", col: 1, sub: "Cobra commands", role: "tool" },
    { name: "kapi-desktop", col: 1, sub: "Wails app", role: "io" },
    { name: "host", col: 2, sub: "project operations", role: "annotate" },
    { name: "neokapi", col: 3, sub: "framework", role: "translate" },
  ]}
  edges={[
    { from: 0, to: 1 },
    { from: 1, to: 3 },
    { from: 2, to: 3 },
    { from: 3, to: 4 },
  ]}
  caption="Arrows point from a caller to a dependency. These paths show how the applications reach a shared host operation. Both applications can also import the framework directly."
/>

### Dependency rules {#dependency-rules}

- The **framework** imports no other module from this repository. Wails,
  Echo, Cobra, Viper and OIDC stay outside it.
- **Host** depends on the framework. A service that needs command state can
  take a `host.Command`. It exposes the command name, context, flags and
  input and output streams. Both `*cobra.Command` and `*host.EnvCommand`
  satisfy it. Host can accept calls from the CLI and embedded callers
  without importing Cobra.
- **CLI** depends on the framework and host. **kapi** can use those modules
  and CLI. A command binds its flags in CLI and calls the host operation.
- **kapi-desktop** uses the framework and host directly. It links neither
  CLI nor Cobra. Wails stays out of the CLI build.
- A **plugin** runs as a subprocess. A format plugin can use the framework
  protocol on its own. A command plugin can reuse host and CLI in its own
  binary. kapi discovers the executable through its manifest and never
  imports its implementation. See [the plugin system](../engine/plugin-system.md).

### How the rules are enforced {#how-the-rules-are-enforced}

`make check-module-boundaries` inspects transitive Go package imports with
`GOWORK=off`. An unresolved package or forbidden dependency fails the check.
For example, host lists Cobra as an indirect dependency in `go.mod`.
The check fails if a host package imports it, even transitively.

The same target checks frontend imports against the nearest `LICENSE` and
compares direct dependency versions between workspace and isolated builds.
[The implementation note](../../implementation/foundations/module-layout.md#isolated-builds)
lists the checks and their scope.

### License posture {#license-posture}

The framework, host, CLI and desktop use Apache-2.0. A separately licensed
server can import the framework and implement its contracts. The client
modules cannot import the server implementation. Shared protocol types
belong in the framework and client operations in host.

Each source file takes its project license from the nearest `LICENSE` in the
repository. Check both locations before moving a file across module
boundaries. Dependencies and separately installed plugins have their own
license terms.

### Framework package layout {#framework-package-layout}

`core/` contains the model, formats, flows and tools. It also defines
project and workspace contracts. [The package layout](../../implementation/foundations/module-layout.md#the-package-layout)
locates the stores, protocol types and providers.

### Workspace and versioning {#workspace-and-versioning}

The root `go.work` lets developers test a framework change in its consumers
before a release. Each application module also declares its dependencies
and uses local `replace` directives for the repository modules it needs.
The modules under `plugins/` build outside this workspace. The server client
plugin belongs to the workspace and still runs as a separate process.

The framework uses `vX.Y.Z` tags. The host, CLI, kapi and desktop modules
share the checkout. See [plugin distribution](../../implementation/engine/plugin-host.md#release-shape)
for the release tags of the processing plugins.

### Configuration {#configuration}

Layered application configuration is in `host/config`, built on
[Viper](https://github.com/spf13/viper). Precedence, highest first:

1. **Command flags**: one-off overrides.
2. **Environment variables** (`KAPI_` prefix, dots replaced by underscores, so
   `plugins.directory` reads from `KAPI_PLUGINS_DIRECTORY`). A variable sets
   one setting. One with the name of a block, such as `KAPI_TELEMETRY`, hides
   none of the settings in the block. No variable sets a value of the block
   `telemetry:`, because it has the answer of the person who uses kapi.
3. **The global config file**, at one fixed path. kapi does not search for it.
   `kapi config path` prints the resolved location.
4. **Legacy config locations** (`$HOME/.config/kapi/kapi.yaml`,
   `/etc/kapi/kapi.yaml`). They are merged underneath, so an existing
   installation keeps working. Precedence between these layers applies per
   top-level block, and does not apply per leaf. The block `telemetry:` of
   `/etc/kapi/kapi.yaml` can turn usage data off for everybody who uses the
   computer, also after a yes. It gives no yes, no count of the questions and
   no identifier.
5. **Code defaults**: zero-config behavior.

The project manifest is **not** an application-config layer. The `kapi.yaml` in a
working directory describes what to keep up to date. kapi finds it by walking
up from the current directory. It is not on the config search path. `kapi.yaml`
and the config file share a filename and nothing else. See
[the project model](../context/project-model.md).

### Locale handling {#locale-handling}

`model.LocaleID` is a Go string type that contains a BCP-47 tag in canonical
form (`en`, `fr`, `pt-BR`). `core/locale` provides validation, normalization, and
display-name resolution ([its functions](../../implementation/foundations/module-layout.md#locale-functions)).

`Canonical` is the single normalization applied to every incoming locale. It
accepts what people and file formats write: POSIX separators such as `nb_NO`, a
codeset or modifier suffix such as `en_US.UTF-8`, and any case. It returns the
canonical BCP-47 form. It rejects a tag whose primary subtag is not a language.
It keeps a well-formed tag whole when CLDR does not list its other subtags
(`qps-Ploc`), and does not truncate it. `Parse` is stricter about CLDR
membership. It is for code that already has a canonical tag. Both use
`golang.org/x/text/language` for subtag parsing, script inference, and
canonicalization. Use `Canonical` at an input boundary.
`Normalize` is a lenient lookup helper. It leaves an invalid value unchanged.

## Consequences {#consequences}

- A new operation in host can serve both the CLI and the desktop. A change
  confined to CLI does not require a desktop change.
- A plugin can ship native libraries independently of kapi. The CLI build
  still needs the native dependencies of its own stores.
- The workspace simplifies local builds. Each application also needs an
  isolated build to catch a missing dependency.

## See also {#see-also}

- [The content model](content-model.md): the Part/Block/Run types every module shares
- [Identity](identity.md): hashes, reconciliation, and the store key
- [The content-model wire schema](wire-schema.md): the one canonical serialization
- [The processing engine](../engine/processing-engine.md): the streaming pipeline
- [The format system](../engine/format-system.md): readers, writers, and detection
- [The tool system](../engine/tool-system.md): the tool interface and IO contracts
- [The plugin system](../engine/plugin-system.md): how out-of-process modules connect
- [The kapi CLI](../surfaces/kapi-cli.md): the command surface over host
- [Kapi Desktop](../surfaces/kapi-desktop.md): the Wails app over host

## Implementation notes {#implementation-notes}

- [The framework package layout and locale functions](../../implementation/foundations/module-layout.md) covers package responsibilities and isolated build checks.
