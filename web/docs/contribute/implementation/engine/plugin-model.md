---
sidebar_position: 8
id: plugin-model
title: "Plugin model (the in-process registry contract)"
description: "The in-process registry mechanism: how plugin packages blank-imported into a binary wire features into cli.App via init() registration (commands, MCP tools, project manifest schema), and how kapi discovers and dispatches to plugin binaries."
keywords: [plugin model, in-process registry, cli.App, init registration, blank import, plugin binary, implementation note]
architecture: ../../architecture/engine/plugin-system.md
---

# Plugin model: the in-process registry contract

Implements [the plugin system](../../architecture/engine/plugin-system.md).

This implementation note covers the **in-process registry mechanism**. A plugin binary uses it to connect its features to the shared `cli.App`. `cli.App` is an alias of the host module's `host.App`, the cobra-free application runtime that the `cli` shell wraps. A plugin binary's `main` blank-imports the plugin packages. Their `init()` functions register features in process-global registries through direct function calls. Inside the binary there is no gRPC and no dynamic loading.

This note covers one half of the plugin model: how the Go code _inside_ a plugin binary is composed. [Plugin System](../../architecture/engine/plugin-system) covers the other half: how `kapi` **discovers** that binary on disk and **dispatches** to it at runtime (the `manifest.json` model and the A/B/C transport modes). The `kapi` binary itself links no vendor plugins. The registries below are filled inside the plugin binary. In the worked example below, that binary is `kapi-gitlab` (built from `gitlab-plugin/cmd/kapi-gitlab/`).

Use this note as the reference for how the registries work, how to write the Go side of a new plugin, and when to use the schema-only registry instead of the larger ones.

## When to use which registry {#when-to-use-which-registry}

The framework, the host module and the shared CLI module expose four registries. A plugin can use any subset. (`cli.RegisterMCPToolFactory` is a re-export of `host.RegisterMCPToolFactory`. MCP tools are cobra-free and live in the host module. The two command registries belong to the cli module.)

| Registry                         | Location       | Plugin extends with                                              |
| -------------------------------- | ----------------- | ---------------------------------------------------------------- |
| `core/project.RegisterExtension` | framework         | Project manifest schema (typed YAML decoders for keys under `Extras`)      |
| `cli.RegisterCommandFactory`     | shared CLI module | Top-level cobra subcommands (`push`, `pull`, …)                  |
| `cli.RegisterAppInitializer`     | shared CLI module | Mutates `*cli.App` after construction (sets fields, wires hooks) |
| `cli.RegisterMCPToolFactory`     | shared CLI module | MCP tools served by the shared `mcp` subcommand                  |

A plugin that only declares schema can be a small module with one decoder file and no CLI dependencies. A schema-only plugin module (only a `schema/` package) has this structure. A plugin with a full user interface (commands, MCP tools, a source connector) adds more on top, and its schema part can still ship on its own.

## The schema registry {#the-schema-registry}

```go
type ExtensionDecoder interface {
    Decode(node yaml.Node) error
}

type Scope int  // ScopeProject | ScopeDefaults | ScopeCollection | ScopeItem

type Extension struct {
    Name      string
    Scope     Scope
    Group     string
    Decoder   ExtensionDecoder
    DependsOn string
    Venue     bool
}

func RegisterExtension(ext Extension)
func RegisterExtensionGroup(group string, exts []Extension)
func HasExtensionGroup(group string) bool
```

`Scope` determines which `Extras` map a key is matched against:

- `ScopeProject`: top-level keys on `kapi.yaml` (a plugin's own key, such as `gitlab:`)
- `ScopeDefaults`: keys nested under `defaults:`
- `ScopeCollection`: keys on a `Collection` (named-collection wrapper or bare entry)
- `ScopeItem`: keys on a `ContentItem` (per-item fields)

Registering the same `(Scope, Name)` pair twice panics, because competing init functions are almost always a bug. The same name in different scopes does not conflict (`collection` at `ScopeItem` and at `ScopeDefaults` are distinct).

`Group` lets a `kapi.yaml` declare `requires: { gitlab: "*" }`. Validation then fails when no extension in that group is registered. Use this when a `kapi.yaml` is useless without the plugin. For example, `gitlab-push` does not work unless the gitlab plugin is installed, so a `kapi.yaml` with a `gitlab:` block usually declares `requires: { gitlab: "*" }`. The map form is required. Each entry maps a plugin name to a semver constraint, and `"*"` means any version. The bare-list form (`requires: [gitlab]`) is rejected with an error that says how to fix it.

`KapiProject.Validate()` calls `HasExtensionGroup` to enforce `requires:`. Plugins usually do not need to call it.

`DependsOn` gives a sibling key at the same scope that must be present for this key to have any effect. A plugin's dependent keys depend on its own top-level key. A `kapi.yaml` that sets the dependent key without its dependency still parses. The host reports the field as inert and continues loading.

`Venue: true` marks the key as the project manifest's binding to a remote server. The framework reads `url:` and `converge:` from it through `KapiProject.Venue()`. It finds the key by asking the registry for the extension with this flag, and does not look up a key by name. The [context backend](../context/kapi-project-file.md#extensions-and-the-venue) reads `server.url` independently of this registry. `VenueKey()` returns the same key without a `kapi.yaml`, so a message about a missing block can still say which block to add. At most one key across all installed plugins should set the flag.

### Forward compatibility {#forward-compatibility}

A `kapi.yaml` with an unknown extension key (no decoder registered for `(scope, key)`) loads successfully. The value stays in `Extras` and round-trips through `Save`. This is intentional. A kapi binary built without a given plugin can still load a `kapi.yaml` that uses the plugin. The loader skips validation by that extension. A `kapi.yaml` author who wants loading to fail when the extension is missing adds a `requires:` declaration.

## The CLI registries {#the-cli-registries}

```go
type CommandFactory func(parent *cobra.Command, app *App)
type AppInitializer func(app *App)
type MCPToolFactory func(server *mcp.Server, app *App)

func RegisterCommandFactory(f CommandFactory)
func RegisterAppInitializer(f AppInitializer)
func RegisterMCPToolFactory(f MCPToolFactory)
```

The plugin binary calls each `CommandFactory` once, after it builds the built-in command tree. In the worked example this happens inside `kapi-gitlab`, which builds its `command` subtree from the registered factories:

```go
// gitlab-plugin/cmd/kapi-gitlab/main.go
cli.ApplyCommandFactories(cmd, app)
```

Plugins usually register one factory per command file, for example `gitlab-plugin/commands/push.go`:

```go
func init() {
    cli.RegisterCommandFactory(func(parent *cobra.Command, a *cli.App) {
        parent.AddCommand(buildPushCmd(a))
    })
}
```

The host's `PersistentPreRun` calls each `AppInitializer` after `app.Init()`. A plugin uses it to capture or configure the fully initialized `App`, for example to keep a handle that its command bodies read.

The shared `app.NewMCPCmd("kapi")` calls each `MCPToolFactory` when the `mcp` subcommand starts. Each registered factory receives the `*mcp.Server` and the `*cli.App` and adds its tools.

### MCP proxy for plugin tools {#one-agent-facing-surface}

The registries above run inside one binary. A plugin ships as its own binary, so its MCP tools would be on a separate server, which only a client configured to launch it could reach. `kapi mcp` solves this. It starts each installed plugin's `mcp-server` subcommand once per session and forwards `tools/call` to it. An agent connected to kapi therefore calls a plugin's tools through the same surface as kapi's own tools. An agent gets the same functions as a person, and `kapi push` already has a form for people.

The proxy is in `host/mcp_plugin_proxy.go`. It is registered through `RegisterLateMCPToolFactory`, so it runs after every ordinary factory and can read the finished core surface. Five rules make its behaviour predictable:

- **The manifest is the contribution list.** The proxy forwards only the tools that a plugin declares under `mcp_tools`. A plugin binary built on the shared CLI also serves the whole core surface. Proxying its full `tools/list` would publish a second copy of every kapi tool. Names come from the manifest. The input schema and description come from the plugin's live server, because the manifest contains neither.
- **kapi wins a name collision.** The SDK's `AddTool` silently replaces a tool of the same name. The proxy therefore reads the server's tool names first and skips a plugin tool that would replace one. The skip is reported on stderr.
- **A plugin that does not respond is skipped.** A binary that fails to start, or that does not list its tools within the startup time limit, contributes nothing, and the session continues. Other plugins are unaffected.
- **The sessions last as long as the run.** Each started server runs for the life of the MCP session, and `App.Shutdown` closes it.
- **The plugin acts on kapi's project.** The server starts with the host's environment minus the provider keys. `KAPI_PROJECT` is set to the project that `kapi mcp` resolved at start. `KAPI_NO_PROJECT` is removed, because kapi has already applied it. A plugin tool takes the same optional `project` argument as kapi's own tools and resolves it through `App.RequireMCPCallProject`. A call without a project therefore acts on the default project of kapi's tools.

### Project resolution for plugins {#a-plugin-never-finds-its-own-project}

`host.ResolveProjectPath` selects the project for a command, once. It checks `-p`, then `KAPI_NO_PROJECT`, then `KAPI_PROJECT`, then walks upward from the working directory. A plugin route reads the path that this function returns and loads exactly that `kapi.yaml` (`host/venue/project.Load`, which never walks). The paths are:

- The daemon receives the project as `ProjectRef.Root` from the host's dispatcher.
- `kapi status` and `kapi ls` pass `--project=<path of kapi.yaml>` to the plugin's `server-status` and `server-ls` plumbing.
- `kapi up` passes the same to `server-up`.
- Every command that the plugin serves itself takes `-p` and resolves through `cli.RequireProjectPath`.

With `KAPI_NO_PROJECT` set and no `-p`, each of them fails before it contacts a server. A second walk from the working directory once caused a run that was given one project to push another.

### Flag declarations for dispatched commands {#a-dispatched-command-declares-the-flags-it-reads}

`kapi up` parses the user's flags against its own command and passes the server run to `server-up`. It forwards only the flags that the plugin's manifest lists under that command's `flags`. It rejects every other flag before dispatch. The embedded dispatch, used by the MCP `up` tool and the desktop, uses the same list.

A missing `flags` key and `"flags": []` mean different things:

- A missing key declares nothing. kapi rejects the server run and prints how to update the plugin, based on how it was installed: `brew upgrade <formula>` for a plugin in a Homebrew Cellar, `kapi plugin update <name>` for a plugin that kapi's installer manages, and otherwise the plugin's directory, to be replaced with a newer release.
- `"flags": []` declares that the command reads no flags.

A plugin keeps the list equal to the flags that its server run reads. A test (`TestManifestDeclaresTheServerRunFlags`) checks that the two are equal.

kapi links no plugin code here either. The proxy talks MCP to a subprocess over stdio, so a plugin's dependencies and its licence stay inside its own binary.

## Writing a new plugin: a worked example {#writing-a-new-plugin-a-worked-example}

Suppose you want to add a `gitlab` source connector that pushes content to a GitLab repository as branches with a locale suffix. The plugin layout:

```
gitlab-plugin/
├── go.mod
├── plugin.go         // anchor: imports the sub-packages
├── schema/
│   ├── extension.go  // init() registers RegisterExtensionGroup("gitlab", ...)
│   └── server.go     // GitLabServer { URL, Token, Branch, ... } + Validate
└── commands/
    └── push.go       // init() registers a "gitlab-push" command factory
```

### `gitlab-plugin/schema/server.go` {#gitlab-pluginschemaservergo}

```go
package schema

import (
    "errors"
    "net/url"
    "gopkg.in/yaml.v3"
)

type GitLabServer struct {
    URL    string `yaml:"url"`
    Branch string `yaml:"branch,omitempty"`
}

func (s *GitLabServer) Validate() error {
    if s == nil { return nil }
    u, err := url.Parse(s.URL)
    if err != nil || u.Scheme == "" {
        return errors.New("url is required and must be a valid URL")
    }
    return nil
}
```

### `gitlab-plugin/schema/extension.go` {#gitlab-pluginschemaextensiongo}

```go
package schema

import (
    coreproj "github.com/neokapi/neokapi/core/project"
    "gopkg.in/yaml.v3"
)

const Group = "gitlab"

func init() {
    coreproj.RegisterExtensionGroup(Group, []coreproj.Extension{
        {
            Name:  "gitlab",
            Scope: coreproj.ScopeProject,
            Decoder: coreproj.ExtensionDecoderFunc(func(n yaml.Node) error {
                var s GitLabServer
                if err := n.Decode(&s); err != nil { return err }
                return s.Validate()
            }),
        },
    })
}
```

### Project manifest {#recipe}

```yaml
version: v1
name: my-app
requires:
  gitlab: "*"
gitlab:
  url: https://gitlab.example.com/team/project
  branch: main
collections:
  - path: src/locales/**/*.json
    format: json
```

A binary that links `gitlab-plugin/schema` validates such a `kapi.yaml` successfully. That binary is the plugin binary, or a desktop app that blank-imports the schema for validation. A `kapi` with no gitlab plugin installed fails to validate `kapi.yaml`:

```
invalid project manifest /srv/site/kapi.yaml: kapi.yaml requires plugin "gitlab" (*) but no matching extension is registered (install with `kapi plugin install gitlab`)
```

### Adding a command {#adding-a-command}

```go
// gitlab-plugin/commands/push.go
package commands

import (
    "github.com/neokapi/neokapi/cli"
    "github.com/spf13/cobra"
)

func init() {
    cli.RegisterCommandFactory(func(parent *cobra.Command, a *cli.App) {
        parent.AddCommand(buildGitLabPushCmd(a))
    })
}

func buildGitLabPushCmd(a *cli.App) *cobra.Command {
    return &cobra.Command{
        Use:   "gitlab-push",
        Short: "Push translations to a GitLab project",
        RunE: func(cmd *cobra.Command, args []string) error {
            // ... implementation that loads kapi.yaml and pushes
            return nil
        },
    }
}
```

To ship the plugin, build it as its own binary that blank-imports the anchor. Add a `manifest.json` that declares the `gitlab-push` command and any formats, tools or connectors. `kapi` discovers the binary and dispatches to it:

```go
// gitlab-plugin/cmd/kapi-gitlab/main.go
package main

import _ "example.com/gitlab-plugin"
```

## Packaging and the license boundary {#packaging-and-the-license-boundary}

A plugin ships as its own binary plus a `manifest.json`. It is installed into a kapi plugin directory and is never linked into `kapi`. The plugin runs as a separate process, so its license is independent of `kapi`'s license. The `kapi` binary stays Apache-2.0 and links no plugin code. A plugin binary (for example `kapi-gitlab`) contains that plugin's packages under the plugin's own license. This works in both directions. A plugin may have a more restrictive license than `kapi` without affecting it. A plugin with the same or a looser license is still a separate binary, reached the same way. There is no `-tags pure` / `kapi-pure` split. `kapi` never contains plugins, and you install plugins into it.

See [Plugin System](../../architecture/engine/plugin-system) for the manifest schema, discovery precedence, install paths (`kapi plugin install <name>`, Homebrew), and the A/B/C transport modes.

## Initialization order {#initialization-order}

Within one Go binary:

1. All `init()` functions run during binary startup, in package import order. The init order across packages is undefined. The registries are append-only, so the order does not affect correctness.
2. The binary's `main()` constructs `*cli.App` and calls `app.InitRegistries()` (built-in formats and tools).
3. Cobra's `init()` builds the command tree. The host then calls `cli.ApplyCommandFactories(root, app)`.
4. `cobra.Execute()` runs. `PersistentPreRun` calls `app.Init()` and then `cli.ApplyAppInitializers(app)`.
5. The chosen subcommand's `RunE` runs.

`AppInitializer` runs _after_ `Init`, so plugins can rely on populated registries (FormatReg, ToolReg, Credentials, Config). `CommandFactory` runs at `init()` time of the host's main package. The registries must be ready by then, so `InitRegistries` also runs at cobra init.

## Goroutines and async work {#goroutines-and-async-work}

Plugins that need their own background goroutines can start them inside their commands or connectors. The registries impose no concurrency model. For example, a source connector can run concurrent block uploads with `errgroup` inside its `Push`. The plugin contract does not require a plugin to expose its async work to the host.

## Testing plugins {#testing-plugins}

Unit-test the schema decoders directly:

```go
func TestGitLabServerDecodes(t *testing.T) {
    var node yaml.Node
    require.NoError(t, yaml.Unmarshal([]byte(`url: https://gitlab.example.com/team/proj`), &node))
    var s GitLabServer
    require.NoError(t, node.Decode(&s))
    require.NoError(t, s.Validate())
}
```

Tests that change the global registries should call `coreproj.ResetExtensionsForTest()` and `cli.ResetPluginRegistriesForTest()` in setup, so state does not leak between tests.

## Relationship to runtime dispatch {#relationship-to-runtime-dispatch}

The registries on this page are purely in-process. They assemble the command tree, MCP tools and `kapi.yaml` schema _inside_ a single plugin binary. How that binary is found and invoked is a runtime matter, covered in [Plugin System](../../architecture/engine/plugin-system): `manifest.json` discovery and the A/B/C transport modes. The modes are one-shot command execution, an MCP-over-stdio session, and the gRPC daemon used by formats, tools and source connectors, including the Java Okapi bridge.

This note is the contract for the Go code _inside_ a plugin. [The plugin system](../../architecture/engine/plugin-system.md) is the contract for the process _around_ it.
