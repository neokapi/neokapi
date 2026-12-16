---
id: framework-and-modules
sidebar_position: 1
title: "The framework and its modules"
description: "neokapi is an Apache-2.0 Go content and language intelligence framework. It ships as independent modules: the framework, the cobra-free host runtime, the Cobra shell, the kapi CLI, the desktop app, and the out-of-process plugins. Each module declares its dependencies in its own go.mod, and GOWORK=off builds enforce them."
keywords: [neokapi, architecture decision, Go modules, go.work, multi-module, module boundary, Apache-2.0]
---

import { PipelineDiagram } from "@neokapi/docs-shared";

# The framework and its modules

## Summary {#summary}

neokapi is an open content engine and Go framework, distributed under
Apache-2.0. It ships as independent Go modules:

- the framework itself;
- the cobra-free host runtime;
- the thin Cobra shell;
- the `kapi` binary;
- the desktop app;
- one module per out-of-process plugin.

A `go.work` file coordinates the first five. It also includes the build-support
modules under `scripts/` and the separately licensed modules that build on the
framework. The plugin modules are outside it. Every module declares its own
dependencies, and a `GOWORK=off` build of each module confirms that the
declaration is complete.

## Context {#context}

One codebase serves several deployment targets:

- a standalone file-processing CLI for engineers;
- a visual desktop app for content and language specialists;
- a library that larger systems embed.

Each target has different dependencies: Wails for the desktop app, keychain
access for credentials, SQLite for local stores, ONNX runtimes for ML plugins.
If every binary linked every dependency, builds would be slow and artifacts
large.

The framework is also the Apache-2.0 base of a wider ecosystem. Separately
licensed layers built on top of it use framework interfaces. Their dependencies
must not move down into the framework. The build enforces that boundary, so it
does not depend on convention.

## Decision {#decision}

### Identity {#identity}

neokapi provides:

- format-aware parsing of documents into one content model;
- a concurrent processing engine based on channels;
- faithful write-back;
- composable tools that edit, check, and translate the content.

All of it is a library and a toolkit. It runs no server and stores no accounts.
The framework is the place for open extension in format support, processing
tools, and AI integration.

The engine is the reusable processing layer. kapi is the project tool. It
connects existing files to the terms, writing guidance and configured checks
that apply to them. Context resolution supplies that guidance and its
provenance. It is one part of the content workflow. A graph representation
supports relationships and scoped retrieval. Consumers do not need to use a
graph database as their primary interface.

Format fidelity is a property of a reader or writer and an operation. It is not
a general claim about the engine. Separate tests cover three cases: byte
preservation when nothing is edited, preservation outside edited content, and
semantic round-trip equivalence. Check results also separate completed analysis
from analysis that was not requested or is not supported. A passing configured
gate does not certify every property of a document.

Five design principles shape the module layout:

1. **Streaming concurrency.** Documents flow through a pipeline of channels. Each
   tool runs in its own goroutine. See
   [the processing engine](../engine/processing-engine.md).
2. **Content-addressable blocks.** Units are identified by hashes of their
   normalized content and their context. This allows deduplication across
   sources and incremental processing. See [the content model](content-model.md)
   and [Identity](identity.md).
3. **Progressive complexity.** A single command on day one, a YAML flow on day
   two, an integrated project on day ten. The same content model and tool chain
   work at every scale.
4. **AI as ordinary pipeline tools.** Translation, verification, term extraction,
   and review by model are tools. They run in the same flow execution model as
   format-aware tools.
5. **Single-binary distribution.** Go compiles to static binaries. The shared
   codebase produces the `kapi` CLI and the desktop app. Basic use requires no
   JVM, no Node.js runtime, and no container.

### The modules {#the-modules}

| Module | Import path | Directory | Role |
| --- | --- | --- | --- |
| Framework | `github.com/neokapi/neokapi` | `.` | Content model, formats, tools, flows, the plugin manifest and protocol, content memory, terms, model providers |
| Host | `github.com/neokapi/neokapi/host` | `host/` | Cobra-free application runtime and services: app config, credentials, the plugin host (discovery, install, dispatch, daemon pool), flow / convergence / check services |
| CLI | `github.com/neokapi/neokapi/cli` | `cli/` | Thin Cobra shell over host: command factories, flag registration, dispatch |
| Kapi | `github.com/neokapi/neokapi/kapi` | `kapi/` | The `kapi` binary |
| Kapi Desktop | `github.com/neokapi/neokapi/kapi-desktop` | `apps/kapi-desktop/` | Wails v3 desktop app |
| Plugins | `github.com/neokapi/neokapi/plugins/<name>` | `plugins/<name>/` | One module per out-of-process plugin binary |

The dependency graph is strictly hierarchical. The runtime and the command shell
are separate modules because of where the desktop app sits in this graph:

<PipelineDiagram
  channelLabel=""
  caption="kapi builds on framework + host + cli. The desktop app builds on framework + host and links no Cobra. CI enforces both boundaries."
  stages={[
    { label: "framework", sub: "core/ · library only" },
    { label: "host", sub: "runtime + services · no cobra" },
    {
      lanes: [
        { label: "kapi", sub: "framework + host + cli" },
        { label: "kapi-desktop", sub: "framework + host · no cli, no cobra" },
      ],
      parallelLabel: "build on framework + host",
    },
  ]}
/>

### Dependency rules {#dependency-rules}

- **Framework** is library code. It has no UI toolkit, no HTTP server, no
  command framework, and no identity protocol. Nothing in it imports Wails, an
  HTTP server framework, Cobra, Viper, or OIDC. It *does* link SQLite and the OS
  keychain, because the local stores and credential storage belong to the
  framework and not to an application.
- **Host** depends only on the framework, and **must not import Cobra**. Commands
  are passed as the `host.Command` interface: a context, a `*pflag.FlagSet`, and
  the three IO streams. `*cobra.Command` satisfies this interface natively.
  Embedded runs (the desktop, MCP tools, internal orchestrators) pass a
  `host.EnvCommand` instead.
- **CLI** depends on framework + host. Cobra is used here and in no lower module.
- **Kapi** depends on framework + host + CLI.
- **Kapi Desktop** depends on framework + host. It depends on neither the cli
  module nor Cobra. An extension's recipe vocabulary reaches the desktop through
  host. A package in host registers the extension's recipe keys with the
  framework's project registry. That is how the desktop reads a recipe's declared
  run venue without depending on the extension's implementation. The desktop is
  a separate module so that Wails v3 stays out of the CLI build.
- **Plugin modules** depend on the framework only. Each builds a standalone
  binary. kapi discovers it at runtime and runs it as a subprocess. So no
  plugin's dependencies (ONNX runtimes, cgo raster libraries, media codecs)
  reach the portable `kapi` binary. See
  [the plugin system](../engine/plugin-system.md).

### How the rules are enforced {#how-the-rules-are-enforced}

Each application module declares the dependencies it needs to build on its own.
`make audit-modules` builds its packages with `GOWORK=off`. It also checks
whether `go mod tidy -diff` proposes changes to the module's manifest or
checksums.

`make check-module-boundaries` inspects the modules that provide each
application's transitive package imports. The framework and host must stay
independent of the command shell. The desktop can import host services and the
framework. Its entry point and backend follow the same rules. An unresolved
package or a forbidden dependency fails the check.

The same target checks frontend imports against the nearest ancestor `LICENSE`.
It also compares direct dependency versions between workspace and isolated
builds. CI also runs `make ci-tidy` for application modules and the plugins
under `plugins/`. To apply a reported diff, run `GOWORK=off go mod tidy` in the
affected module.

### License posture {#license-posture}

The framework and every binary built from it are Apache-2.0 throughout. This
covers framework, host, cli, kapi, kapi-desktop, and the plugin modules under
`plugins/`. They import no code under another license. Separately licensed
layers connect through the extension mechanism and the plugin registries. They
use framework interfaces (content model, tools, flows, formats). kapi discovers
them at runtime and runs them as subprocesses. They are never linked in.
Dependencies point in one direction only. The rule is expressed as import
structure, so an accidental dependency in the wrong direction fails the build.
A reviewer does not have to find it.

A source file has no license header. Its license is set by the nearest `LICENSE`
file above it in the tree, and by nothing else. This has two results. Moving a
file between subtrees relicenses it, and there is no metadata to update. No file
states its license, so the import checks above are the only protection against
an accidental change of license.

### Framework package layout {#framework-package-layout}

Within the framework module, packages are grouped by responsibility:

- `core/` contains the content model, the format and tool interfaces and their
  built-in implementations, flows, the registries, the plugin manifest and
  protocol, the canonical protobuf schemas, and the project, check and
  convergence models;
- `memory/`, `terms/` and `kpz/` contain the content memory, the terms store and
  the `.kpz` package;
- `providers/` contains the model and translation providers.

[The package layout](../../implementation/foundations/module-layout.md#the-package-layout)
lists the primary groups. The source tree is the authoritative set.

### Workspace and versioning {#workspace-and-versioning}

The root `go.work` file coordinates local development across the framework,
host, cli, kapi, and desktop modules, plus build-support modules under
`scripts/`. With the workspace active, consumers see a change to framework code
without a release. `go mod tidy` ignores `go.work`, so each child module's
`go.mod` has a `replace` directive that points at the parent modules it depends
on.

The framework module is tagged with flat semver tags (`vX.Y.Z`). Host, cli,
kapi and the desktop are never tagged separately. The workspace uses `go.work`
and `replace` directives in place of published per-module versions. Each plugin
module is released on its own prefixed tag (`<plugin>-vX.Y.Z`). The tag starts
that plugin's release workflow ([the plugin system](../engine/plugin-system.md)).
All modules target Go 1.27 or later.

`make help` is the authoritative catalog of build, test, vet, and lint targets.
It is generated from the Makefile, so it stays current.

### Configuration {#configuration}

Layered application configuration is in `host/config`, built on
[Viper](https://github.com/spf13/viper). Precedence, highest first:

1. **Command flags**: one-off overrides.
2. **Environment variables** (`KAPI_` prefix, dots replaced by underscores, so
   `plugins.directory` reads from `KAPI_PLUGINS_DIRECTORY`).
3. **The global config file**, at one fixed path. kapi does not search for it.
   `kapi config path` prints the resolved location.
4. **Legacy config locations** (`$HOME/.config/kapi/kapi.yaml`,
   `/etc/kapi/kapi.yaml`). They are merged underneath, so an existing
   installation keeps working. Precedence between these layers applies per
   top-level block, and does not apply per leaf.
5. **Code defaults**: zero-config behavior.

A project recipe is **not** an application-config layer. `kapi.yaml` in a working
directory is a recipe that describes what to converge. kapi finds it by walking
up from the current directory. It is not on the config search path. The recipe
and the config file share a filename and nothing else. See
[the project model](../context/project-model.md).

### Locale handling {#locale-handling}

`model.LocaleID` is a `string` typedef that contains a BCP-47 tag in canonical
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
canonicalization. Format readers, content-memory entries, terms, recipe fields
and command flags all call `Canonical` at their boundaries. An invalid code is
therefore never passed on silently, and the rest of the system compares locales
as plain strings.

## Consequences {#consequences}

- The `kapi` binary links no UI toolkit, no HTTP server, and no ML runtime. It
  stays small and fast to build. The heavy dependencies are in plugin binaries,
  which run only when used.
- The CLI module changes independently of its consumers. A change to the command
  shell does not force unrelated rebuilds in kapi or the desktop app.
- A `go.mod` per module is more bookkeeping than a single one. `go.work` resolves
  cross-module imports during daily development, and the release workflow handles
  multi-module builds.
- Import structure enforces the license boundary, so a violation fails the build.
- The shared host runtime lets the CLI and the desktop provide the same
  operations without duplicating command logic.
- The same content model and tool chain work for a solo developer running one
  command on local files and for a team running a full project through the
  desktop app.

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

- [The framework package layout and locale functions](../../implementation/foundations/module-layout.md): the package layout and the locale functions
