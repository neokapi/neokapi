---
id: kapi-cli
sidebar_position: 1
title: "The kapi CLI"
description: "The kapi binary is a thin Cobra shell over the cobra-free host runtime. It groups verbs by intent, finds projects with a git-style upward walk, and uses one output format contract and a stable exit-code table that scripts and agents can rely on."
keywords: [neokapi, architecture decision, kapi CLI, command surface, project resolution, exit codes, output format, credential store, MCP]
---

import { PhaseFlow } from "@neokapi/docs-shared";

# The kapi CLI

## Summary {#summary}

`kapi` is the binary a person types. It is a thin [Cobra](https://github.com/spf13/cobra)
shell (`cli/`) over the cobra-free host runtime (`host/`), assembled in
`kapi/cmd/kapi`. Verbs are grouped by what you want to do, and the groups do
not follow subsystems (*Work*, *Languages*, *Assets*, *Advanced*). Every verb
runs either ad hoc on files you list or inside a project. The CLI finds the
project by walking up the directory tree to a `kapi.yaml`, as git does.
Three contracts make the commands scriptable: one output-format resolution
shared by every command, one exit-code table, and one JSON error envelope.
Configuration is stored in the user config directory. Provider API keys are
stored in the OS keychain. The same binary also runs as the toolbox commands
([Toolbox utilities](toolbox.md)) and starts an MCP server for agents
([Agent surfaces: MCP and skills](agent-surfaces.md)).

## Context {#context}

The framework serves three kinds of caller. They use the same capabilities, but
they invoke them in very different ways.

An engineer processing a file needs one command, no state, and a useful exit
code. A team running a repeatable workflow needs the same capability tied to a
`kapi.yaml` under version control, so that running it again gives the same result
on another machine. An AI assistant needs typed input and output, and a signal
it can act on without reading prose.

Three separate binaries would split the behaviour three ways. A single binary
with progressive complexity keeps it in one place. The ad-hoc invocation is
the project invocation without the project. The agent entry points call the
same host functions over a different transport.

The module boundary follows from this. `host/` contains the runtime
(registries, services, project resolution, the storage layer) and has no
dependency on Cobra. `cli/` is the Cobra shell that binds flags to it. `kapi/`
is the binary that wires up the shell and adds the release-channel and
self-update behaviour. It embeds nothing else. See
[the framework and its modules](../foundations/framework-and-modules.md) for the
full dependency direction.

## Decision {#decision}

### Binary and module layout {#binary-and-module-layout}

`kapi` is a Go binary at `kapi/cmd/kapi/`, in the `kapi` module. It depends on
the framework, `host`, and `cli`, and on no plugin's code. kapi discovers each
plugin at runtime through the manifest model and runs it as a subprocess
([the plugin system](../engine/plugin-system.md)). The binary's dependencies are
therefore the three modules above, with nothing from any plugin. The module's
directory layout is described in [the CLI conventions note](/contribute/implementation/surfaces/cli-conventions#binary-layout).

`cli.KapiCommandSet(app)` is the single source of truth for the commands the
binary exposes. The root command adds them, then attaches plugin commands and
contributions. Built-ins always register first, so installing a plugin can
never change the meaning of an existing verb. If a plugin command has the same
name as a built-in, it attaches under its plugin group instead. The browser
build registers `cli.BrowserCommandSet`. That set matches the native set verb
for verb and records the verbs a browser cannot run ([WASM Engine ABI](/contribute/implementation/surfaces/wasm-engine-abi)).

A contribution adds flags to a built-in verb and runs the plugin's handler
after it. A string flag the manifest marks `optional_value` may be given
alone. kapi forwards it as `--flag=<value>`, with the value after `=`, else
the verb's first argument, else empty, and the handler applies its own default
for an empty value. `kapi init --server` is the case in point: the
server plugin connects the project to the URL given, or to the server this
machine is configured for or signed in to.

### Browser hosts {#browser-hosts}

A browser host can offer a terminal or call the engine from a form. For
example, an explorer can inspect a document and show its blocks without a typed
command. Both forms run the browser build. The host supplies the assets and sets
which optional capabilities are available. A browser lab cannot assume a
native executable or a desktop plugin is available.

The browser engine advertises its interface version and available
functions through `kapiEngineABI()`. A host can check for an entry
point before exposing a feature. New functions can be added within an
interface version. An incompatible change to an existing call needs a
new version. Some calls need a service supplied by the page, such as
PDF extraction. Support for an entry point alone does not guarantee the
page supplies that service.

The browser uses its own workspace. A host with persistence must
distinguish storage in the browser from a session in memory. A
lesson must also provide a way to start over when previous decisions
would change the result. See [browser labs](../../implementation/surfaces/browser-labs.md).

### Command groups {#verbs-are-grouped-by-intent}

`kapi --help` shows four groups (`cli.AddCommandGroups`). The group a verb is
in reflects who it is for.

| Group | What it contains |
| --- | --- |
| **Work** | the loop over a project's own content: bringing it up to date, checking it, reading its status, recording decisions, applying an edit, looking up the context that applies, and the project-composition verbs |
| **Languages** | the built-in flows with guardrails, over files you list: a real translation pass and its pseudo-translation pre-flight |
| **Assets** | the long-lived resources a project uses: content memory, terms, voice profiles, models, credentials |
| **Advanced** | the low-level commands the higher-level ones are built from, and the tooling around them: one named flow, one registry tool, the bilingual hand-off, the package verbs, block-level inspection and measurement, the registry listings, plugin management, configuration, and the MCP server |

A command family is split the same way when its verbs serve different readers.
`kapi context` (Work) lists the verbs a person uses (`review`, `reset`,
`search`, `sync`) under *Commands*. It lists the two an assistant uses
(`note`, `log`) under *For assistants*. Maintenance of the store those verbs
read is a separate command, `kapi store` (Advanced: `import`, `export`,
`rebuild`, `locales`) ([Context operations](../context/context-operations.md#surfaces)).

Version, update, telemetry and shell completion have no group. Registry tools
have no root group at all, and `kapi hook` is hidden. The
[command reference](/reference/commands/up) is generated from the binary, so it
gives the current list. This page may lag behind it.

Two verbs show the layering directly. `kapi run <flow>` runs one named flow.
`kapi exec <tool>` runs exactly one registry tool with nothing around it. The
higher-level verbs are built from that layer. A project catch-up runs many
tools across many files. A translation pass is a flow with recycling and checks
around it. Use the low-level verbs when you want exactly one tool's behaviour.

### Edits from the command line {#verbs-for-people-change-sets-for-scripts}

The change service writes every edit to a file
([the change contract](../engine/the-change-contract.md)). The command line has
two ways to send it one. People use verbs that describe what they do. `ksed`
compiles a substitution into `replace_text` operations. Each operation is
guarded by the revision `ksed` read, and `ksed` applies them through the
service. Scripts and agents send a kapi.change/v1 change set to `kapi apply`.
`kapi apply` reads one JSON object, JSONL or an array of operations from a file
or standard input. It applies the whole set or nothing. It previews the set
with `--dry-run`, prints the kapi.change-result/v1 result with `--json`, and
prints the contract's schema with `--schema`. The command line records the
actor from the environment. A change set does not specify one.

`kapi inspect` is the matching read command. It reads through the same
service. Inside a project (the one `-p` points to, or the one discovery finds)
it uses the format and configuration `kapi.yaml` sets. It prints each block's
reference and revision, so an operation copies what the read printed instead of
building an address. A file in the project is identified by its
project-relative path. A file outside it is identified by its absolute path.
`kapi apply` in the project resolves both the same way. `ksed` resolves its
input files the same way too. `--print-ops` therefore prints the change set
`ksed` would apply, and `kapi apply` applies it as printed, from any directory
of the project. `kapi apply --print-ops` prints the set as decoded. A person
and an agent use the same readable format. The flow verbs (`kapi translate`,
`pseudo-translate`, `run`, `up`, and `kapi exec` for a tool that writes) also
take `--print-ops`. With it, the run writes no file and records no change. It
prints the change set it would apply, and `kapi apply` applies that set to the
same bytes. The run lists each file it leaves out on stderr
([the change contract](../engine/the-change-contract.md#flows)).

Registry tools are not top-level verbs. You run them through `kapi exec`. The
generated [command reference](/reference/commands/exec) lists each one with its
schema, so the list comes from the registry and is not copied into prose.

### Ad-hoc and project modes {#ad-hoc-and-project-modes}

Most verbs work on files you list. Where a project would supply defaults, the
verb takes `-p` / `--project` (registered by `host.AddProjectFlag`). It
resolves the project through one shared helper, `host.ResolveProjectPath`,
re-exported as `cli.ResolveProjectPath`.

<PhaseFlow
  nodes={[
    { label: "Explicit -p <path>", sub: "always used", role: "io" },
    { label: "KAPI_NO_PROJECT set", sub: "stop: no implicit project", edge: "not given", role: "qa" },
    { label: "KAPI_PROJECT", sub: "environment override", edge: "not set" },
    { label: "Upward walk", sub: "project.ResolveLayout(cwd)", edge: "empty", role: "annotate" },
    { label: "Ad-hoc mode", sub: "or \"not a kapi project\"", edge: "nothing found" },
  ]}
  caption="Project resolution: an explicit flag takes priority, an opt-out stops discovery, and otherwise the walk finds the nearest kapi.yaml the way git finds .git."
/>

The upward walk makes a project work like a repository. Run a verb anywhere
inside the tree and it binds to the `kapi.yaml` above it. `KAPI_NO_PROJECT` turns
discovery off. Anything that runs *inside* a project tree but must not act on
it (a test harness, a nested build) depends on it. Setting `KAPI_PROJECT` to
the empty string does not disable discovery. Only a non-empty
`KAPI_NO_PROJECT` does.

Once a project resolves, it supplies defaults that a flag would otherwise have
to set: source and target locales, concurrency and encoding, the bound stores,
and the plugin scoping that limits format detection to the formats `kapi.yaml`
declares ([the project model](../context/project-model.md)).

kapi canonicalizes every locale that comes in through a flag, an environment
variable, a `kapi.yaml` or a file. `core/locale.Canonical` accepts the forms people
and file formats write (`nb_NO`, `en_US.UTF-8`, `NB-no`). It returns the
BCP-47 form the rest of the system stores. It rejects a value that is not a
locale, so a typo cannot become an unchecked identity. The project manifest's
`locale_format` (`bcp-47`, the default, or `posix`) controls only how a locale
is spelled in the paths kapi writes. Internally there is one spelling.

`kapi exec <tool>` takes `-p` / `--project` like every other project-aware
command. Its progress bar is `--progress`, with no shorthand. Specifying a
project changes the configuration for the run (the project manifest's tool presets, term
rules and stores). The files on the command line stay the same files. kapi
reads each one with the format its extension indicates.

### Output format {#one-output-contract}

Every command that produces output resolves its format through `host/output`.
That package registers `--json`, `--text`, `--output-format`, and `--jq` once.
Resolution follows this precedence, highest first:

1. `--jq <expr>`: a filter implies JSON.
2. `--json`.
3. `--text`.
4. `--output-format=<text|table|json|yaml>`.
5. Default: text.

YAML emits the same structured record as JSON. Text is for people: tables,
aligned columns, and colour when the terminal supports it and `--color` /
`NO_COLOR` allow it.

Each command declares its result as a concrete Go type with `json` tags. The
type must be complete. It must not be a copy of what text mode shows. Types
that render themselves implement one interface:

```go
type TextFormatter interface {
    FormatText(w io.Writer) error
}
```

A type without it falls back to formatted JSON. A new command is therefore
always readable, even before it has a polished text form.

### Exit codes and the error envelope {#exit-codes-and-the-error-envelope}

| Code | Symbol | Meaning |
| --- | --- | --- |
| 0 | `ExitOK` | success |
| 1 | `ExitError` | operational error, the default for a failed command |
| 2 | `ExitUsage` | usage error, and the toolbox's grep-style "trouble" status |
| 3 | `ExitGate` | a quality or voice gate was not met, or `kapi apply` rejected a change set (nothing was written) |
| 4 | `ExitNotRun` | a check reached no verdict: it checked no content, or an analyzer missed its canary |
| 5 | `ExitUnreachable` | kapi could not reach the context backend that `kapi context sync` uses, or a change set's backend; nothing changed on either side |
| 130 | `ExitSignal` | interrupted (128 + SIGINT) |

A draft that scores below its threshold is different from a crash. A script that
cannot distinguish them must either ignore real failures or treat every
low score as one. A check over no content is a third case. It did not pass,
and it has no findings to fix. `host.ErrQualityGate` maps to `ExitGate`, and
`host.ErrCheckNotRun` maps to `ExitNotRun`. When a pull or push cannot reach
its backend, it tags its error with `ExitUnreachable`, so a CI job can retry
it. A command can request any other code by tagging its error with
`host.WithExitCode`. `host.ErrSilentExit` requests a non-zero exit with no
message. The toolbox uses it to report "no match" as a status without an
error line ([Toolbox utilities](toolbox.md)).

Under `--json`, a failure is a structured envelope instead of a line of text.
The code symbol matches the exit code, unless the error has a code of its own
(`output.ErrorWithFields`):

```json
{
  "error": "failed to connect to server",
  "code": "unreachable"
}
```

An error that a person has to act on can print a report above its line
(`output.ErrorWithReport`). A push that two members' changes stop does both: it
shows the two versions as text, and under `--json` it returns them as `records`
with the code `both_changed`.

A failure is reported once. A plugin command prints its own envelope on the
person's terminal, so kapi passes its exit code on and adds no second one
(`host.ErrorShown`).

Long-running verbs can also stream progress to stderr as NDJSON with
`--progress=jsonl`. Stdout stays reserved for the result. The full machine
contract is documented in [Scripting & JSON contract](/reference/cli-contract).

### Credentials and configuration {#credentials-and-configuration}

The credential store is in `host/credentials/`, and Kapi Desktop uses it too
([Kapi Desktop](kapi-desktop.md)). Non-secret provider configuration is JSON in
`providers.json` in the kapi config directory. API keys go to the OS keychain
under the service name `kapi`: macOS Keychain, Windows Credential Manager, or
libsecret on Linux. Where no keychain exists, kapi reads a provider key from
its conventional environment variable, as listed in
`core/credentials/providerenv`. The host removes those variables from the
environment of every plugin subprocess, so kapi never passes one of its keys to
a plugin by accident.

Application configuration is in the same directory: `~/.config/kapi` on Linux,
`~/Library/Application Support/kapi` on macOS. You can override it with
`KAPI_CONFIG_DIR`, and `kapi config path` prints it. When that variable is set,
the directory in it is the whole configuration:

- kapi reads no settings from another place, such as `~/.config/kapi` or
  `/etc/kapi`.
- The server sign-in lies beneath it, unless `KAPI_SERVER_CONFIG_DIR` is set to
  another place.
- Provider keys and server tokens are stored in the keychain under a name that
  belongs to the directory, so two configurations on one machine never read,
  replace or delete each other's secrets.

The directory contains:

```
kapi.yaml                # global settings
providers.json           # provider configs (keys in the keychain)
plugins/                 # installed plugins
```

`kapi.yaml` here contains global defaults: output format, log level, plugin
directory, UI language, update channel, the answer about usage data
([Telemetry](../../../reference/telemetry.md)), default provider.
This is the *global* config file. It is separate from the project manifest, the
`kapi.yaml` at a project root ([the project model](../context/project-model.md)). CLI
flags override configuration values. `KAPI_`-prefixed environment variables
override the file. `KAPI_PLUGINS_DIR` sets an alternative plugin root.

### Project initialization {#kapi-init-proposes-and-wires-the-agents}

`kapi init` creates a project without interactive prompts. It proposes content
collections from existing files and records the matches in comments in `kapi.yaml`
([the project model](../context/project-model.md)). It also writes agent configuration:

- an MCP server entry that starts `kapi mcp --project kapi.yaml`, with
  `--tools writing,translation` when `kapi.yaml` declares target languages, in
  each host's own configuration file (`.mcp.json`, `.cursor/mcp.json`,
  `.vscode/mcp.json`, `.codex/config.toml`);
- a short `SKILL.md` that describes context retrieval, notes about what the
  project does and what a person changed, and checks, with CLI and MCP equivalents and guidance on reporting a session.

Running initialization again keeps existing collections and reports content
that no collection covers. It is also how an existing project is connected to
a server, through the `--server` contribution above; the project manifest's `server:`
block then determines where the project's context is kept, and no other
`kapi.yaml` key does. It updates generated MCP entries to match `kapi.yaml`
and keeps custom entries. It identifies obsolete generated skill files by
their content and removes them. Files a user wrote stay as they are.

### Help topics {#kapi-help-topic-serves-the-guidance}

The skill stays short because the binary contains the rest of the guidance.
`kapi help` prints the command overview and then the topics. `kapi help <topic>`
prints one topic from the embedded skill references (`host/skills`). Links
between references are rewritten as the `kapi help` command that prints each
one. An agent therefore reads the guidance that matches the binary it runs. A
topic with the same name as a command (`check`, `context`, `translate`,
`voice`) prints the guide and points to the command's own `--help`.

### Agent and toolbox entry points {#agent-and-toolbox-surfaces-on-the-same-binary}

`kapi mcp` starts an MCP server over stdio. It serves the tool sets listed in
`--tools`. With no `--tools`, it serves `writing` and the `context://`
resources. `--all-tools` and `--all-flows` add tools that are in no set, for
debugging. `--all` serves every set and both extras. `kapi hook` provides the
assistant-integration hooks. Both are covered in
[Agent surfaces: MCP and skills](agent-surfaces.md).

The binary also runs as `kcat`, `kgrep`, `ksed`, `kconv`, and `kdiff` when
invoked under those names, busybox-style. It includes them as hidden
subcommands, so `kapi kgrep` and `kgrep` behave the same way ([Toolbox utilities](toolbox.md)).

## Consequences {#consequences}

- One binary covers ad-hoc processing, project workflows, agent integration,
  and the toolbox, with no build flags and no separate distributions.
- The CLI is a shell over `host`, so every capability it exposes is reachable
  without Cobra. Kapi Desktop and embedded runs therefore share the
  implementation instead of reimplementing it.
- Grouping by intent organizes the help output by the task you want to do
  instead of by subsystem. It also gives the split between high-level and
  low-level commands a place in the interface itself.
- The shared output contract makes `jq` and language-specific parsers work the
  same way everywhere. With the JSON error envelope, a script never parses
  prose.
- The separate gate exit code lets CI and agents tell "below threshold" from
  "crashed" without reading output. The assistant loops in
  [Agent surfaces: MCP and skills](agent-surfaces.md) depend on this.
- Keychain storage keeps API keys out of shell history and out of anything
  committed. kapi accepts a key from the environment and removes it from every
  subprocess.
- The system uses one locale spelling internally. A target language written
  three ways in three places still resolves to one translation.
- Ad-hoc mode has no state beyond the input file, so a CI job needs nothing
  set up in advance to run one.

## Related {#related}

- [The framework and its modules](../foundations/framework-and-modules.md): the module boundary under the CLI
- [The processing engine](../engine/processing-engine.md): flow execution behind `kapi run`
- [The tool system](../engine/tool-system.md): the registry behind `kapi exec`
- [The plugin system](../engine/plugin-system.md): runtime plugin discovery and `kapi plugin`
- [Model providers](../engine/model-providers.md): the credentials in the store
- [The project model](../context/project-model.md): the `kapi.yaml` that project mode loads
- [Kapi Desktop](kapi-desktop.md): the desktop app, which shares this credential store
- [Agent surfaces](agent-surfaces.md): MCP, skills, and the hooks
- [Toolbox utilities](toolbox.md): the multi-call names on this binary
- [The review model](context-centric-review.md): what `kapi status --review` renders
- [WASM Engine ABI](/contribute/implementation/surfaces/wasm-engine-abi): the browser build's command set and its recorded gaps
- [Command reference](/reference/commands/up): the generated reference for each command
- [Scripting & JSON contract](/reference/cli-contract): structured results, progress events, exit codes

## Implementation notes {#implementation-notes}

- [CLI conventions](../../implementation/surfaces/cli-conventions.md): input, output, exit codes and project mode for every command; the module layout
- [WASM Engine ABI](../../implementation/surfaces/wasm-engine-abi.md): the browser build's JS contract and command set
- [Browser labs and the learning player](../../implementation/surfaces/browser-labs.md) covers the host, sample data and session lifecycle.
