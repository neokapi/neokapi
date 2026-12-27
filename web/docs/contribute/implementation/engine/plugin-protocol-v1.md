---
sidebar_position: 9
id: plugin-protocol-v1
title: "Plugin protocol v1"
description: "The versioned, language-neutral specification for kapi plugins: the manifest model, the three transport modes, the Mode-C gRPC surface and wire format, and the conformance suite that an out-of-tree plugin repository runs against a released kapi to report its own conformance."
keywords:
  [
    plugin protocol,
    protocol v1,
    manifest,
    conformance,
    gRPC,
    BridgeService,
    Mode A,
    Mode B,
    Mode C,
    stdio handshake,
    Unix socket,
    specification,
  ]
architecture: ../../architecture/engine/plugin-system.md
---

import { LanesDiagram } from "@neokapi/docs-shared";

# Plugin protocol v1

Implements [the plugin system](../../architecture/engine/plugin-system.md).

This is the **versioned, language-neutral specification** for kapi plugins. A
plugin author in any language implements this page and verifies the result
with the [conformance suite](#conformance-suite). The suite runs against a
*released* kapi module, so a plugin repository never needs to be inside this
one.

[The plugin system](/contribute/architecture/engine/plugin-system) describes the
architecture. [Note: Plugin model](plugin-model.md) covers the in-process Go
registries that a Go plugin binary uses internally. This page specifies the
wire protocol.

## Versioning {#versioning}

The protocol is versioned as a whole, independently of any kapi release:

- **`conformance.ProtocolVersion`** (`core/plugin/conformance`) is the revision
  that this repository implements. It is `1`.
- **`manifest.CurrentVersion`** / **`manifest.SupportedVersions`**
  (`core/plugin/manifest`) are the manifest-document revisions that a kapi
  binary accepts. A manifest declares its own revision with
  `manifest_version`.

Within a protocol version, the rules below only grow. Capabilities, manifest
fields and conformance checks may be **added**. An existing rule stays the
same, and a conformance check ID is never renamed or reused. A change that
would break a conforming plugin requires a new protocol version.

A plugin's target revision is implicit: the plugin passes that revision's
conformance suite. There is no protocol-version handshake on the wire. kapi
reads the manifest before it launches any process, so it detects
incompatibility from disk instead of negotiating at runtime.

## Manifest {#manifest}

Every plugin installs into a single directory named for the plugin, directly
under a discovery root, with a `manifest.json` at its root:

```
~/.local/share/kapi/plugins/
  myplugin/
    manifest.json            # identity + capabilities + daemon config
    installed.json           # version + registry provenance (written by kapi)
    kapi-myplugin            # the executable named by manifest.binary
    schemas/
      server.json            # any JSON Schemas the manifest references
```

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
    "mcp_tools": [],
    "formats": [],
    "tools": [],
    "segmenters": [],
    "comments": [],
    "source_connectors": [],
    "schema_extensions": [],
    "command_contributions": [],
    "config_namespaces": [],
    "selfcheck": true
  },
  "daemon": {
    "idle_timeout_seconds": 300,
    "startup_timeout_seconds": 30,
    "handshake": { "type": "stdio-handshake", "fields": ["socket", "version"] }
  },
  "models": []
}
```

The canonical Go types are in `core/plugin/manifest/manifest.go`. The JSON
Schema is embedded at `core/plugin/manifest/schema.json` and returned by
`manifest.SchemaJSON()`. A plugin's own build can therefore validate its
manifest against the same schema that kapi uses.

`capabilities.features` is an optional list of strings (`manifest.Feature*`).
`context.exchange` states that the plugin's `pull`, `push` and `server-up`
read and send the project's context. Without it, kapi runs the command and
prints a notice with `kapi context sync` and the update command
(`pluginhost.NoContextExchangeNotice`). The connector's `PullRequest` sets
`lists_context` when kapi prints the report itself. A daemon without support for
the field writes the report to its standard error.

### Manifest rules {#manifest-rules}

The host enforces these rules at discovery time. If a manifest breaks any of
them, the plugin does not register, usually without any message. The
conformance suite therefore checks each rule by name.

| Rule                                                                                                        | Why it matters                                                                                |
| ----------------------------------------------------------------------------------------------------------- | --------------------------------------------------------------------------------------------- |
| `manifest_version` is in `manifest.SupportedVersions`                                                       | An unsupported revision is rejected outright.                                                  |
| No keys outside the schema (`additionalProperties: false`)                                                  | A misspelled key would otherwise be silently ignored.                                           |
| `plugin` matches the install directory's name, and matches `[a-z0-9][a-z0-9-]*`                              | Discovery checks that the two match and drops the plugin when they differ.                      |
| `binary` is relative to the plugin directory, resolves inside it, and is executable                         | Every transport execs this path.                                                               |
| At least one capability section is populated                                                                | A plugin with no capabilities cannot be dispatched to.                                          |
| `daemon` is present **exactly** when a `formats`, `tools`, `segmenters`, `comments`, or `source_connectors` is declared | The host reads the daemon's timeouts and handshake shape before it execs it.                     |
| Every `comments[]` entry specifies a `language` matching `[a-z][a-z0-9]*`, its `extensions`, its comment `markers` (`line`, `block`), and a `canary` with `source` and `block` | The host reads every file with one of those extensions through the plugin, together with the canary, and reads single comment lines through the markers. |
| Every `segmenters[].side_effects` value is `api-call`, `local-model`, `remote-source-egress` or `process-exec` | The host uses them to decide whether a project's redaction rules apply to the engine ([below](#segmenter-side-effects)). |
| Every referenced JSON Schema resolves inside the plugin directory and parses                                | An unreadable schema degrades the validation of `kapi.yaml` to a structural-only check.                      |
| Every non-bundled `models[].files[]` pins a 64-hex lowercase `sha256` and an `https` URL                     | The signed manifest is the only trust root for model bytes; the host rejects an unpinned one.     |
| At most one model asset is `default`                                                                        | Otherwise "the default model" is ambiguous.                                                    |

Capability names must not collide **between plugins**. kapi drops the
conflicting entry from its dispatch table and reports the conflict. An
ambiguous capability is not dispatched until one plugin is removed. A
collision with a *built-in* is resolved in favour of the plugin, because
installing a plugin for a format is an explicit request to use it.

### Side effects of a segmentation engine {#segmenter-side-effects}

A segmentation engine reads the text of a project. Its `side_effects` list
states what the engine does with the text outside its own process:

| Value                  | Meaning                                                                                       |
| ---------------------- | --------------------------------------------------------------------------------------------- |
| `remote-source-egress` | The engine sends the text to a service.                                                        |
| `api-call`             | The engine calls a model or another API. This counts as `remote-source-egress` too, unless the list also has `local-model`. |
| `local-model`          | The model that the engine calls is on the user's machine.                                      |
| `process-exec`         | The engine gives the text to another program.                                                  |

An empty list states that the text stays in the engine. If the manifest has no
`side_effects`, kapi treats the engine as one that sends the text to a service.
In a project with redaction rules, such an engine then reads placeholders, and a
flow that uses it needs a `redact` step first.

### Discovery {#discovery}

Discovery only reads the filesystem. **kapi launches no subprocess to list
capabilities.** It scans roots in precedence order. In a name conflict, the
root with the lower order number wins:

| Order       | Root                                                                                             | Source             |
| ----------- | ------------------------------------------------------------------------------------------------ | ------------------ |
| 1 (highest) | `$KAPI_PLUGINS_DIR` (OS path list, `:` separated, `;` on Windows)                                 | dev / CI / sandbox |
| 2           | `$XDG_DATA_HOME/kapi/plugins` (default `~/.local/share/kapi/plugins`)                              | per-user install   |
| 3           | `/opt/homebrew/share/kapi/plugins`, `/usr/local/share/kapi/plugins`, `/usr/share/kapi/plugins`      | system install     |

`$KAPI_PLUGINS_DIR_ONLY=1` restricts discovery to root 1. This repository's
own tests and scripts use it to stay isolated from a developer's installed
plugins. With it set, an install without an explicit target directory
(`pluginhost.InstallTarget`) writes to the first root 1 entry. It fails with
`ErrEmptyPluginsDir` when root 1 is empty. kapi never searches `$PATH`.

Results are cached as JSON at `$KAPI_PLUGIN_CACHE`, or else at
`$XDG_CACHE_HOME/kapi/plugins-cache.json`. The cache records each root's
directory mtime. kapi discards the cache when the binary's cache version
changes, when `GOOS`/`GOARCH` differ, when the set of roots changes, or when a
root's mtime is newer than the recorded one.

## Standard verbs {#standard-verbs}

Every plugin binary must handle these verbs, whichever transports it declares:

```
<binary> version           # print the plugin's version, exit 0
<binary> doctor            # self-check, exit 0 when healthy (only if selfcheck)
```

kapi calls `version` to confirm that an installed binary matches its manifest,
and to warm up the first exec on macOS. `kapi plugins doctor` runs `doctor`. A
plugin that bundles native libraries, models or in-process engines declares
`capabilities.selfcheck`, and its `doctor` checks that those load.

An **unrecognised** first argument must exit non-zero. A catch-all dispatcher
would silently accept verbs added by a later protocol revision instead of
failing visibly. This is therefore a required rule.

## The three transports {#the-three-transports}

A manifest's capability sections determine which transports kapi uses. A
plugin may declare any subset.

| Capability section      | Transport | Invocation                              |
| ----------------------- | --------- | --------------------------------------- |
| `commands`              | Mode A    | `<binary> command <name> [args...]`     |
| `command_contributions` | Mode A    | `<binary> command <handler> [flags...]` |
| `mcp_tools`             | Mode B    | `<binary> mcp-server`                   |
| `formats`               | Mode C    | `<binary> daemon`                       |
| `tools`                 | Mode C    | `<binary> daemon`                       |
| `segmenters`            | Mode C    | `<binary> daemon`                       |
| `comments`              | Mode C    | `<binary> daemon`                       |
| `source_connectors`     | Mode C    | `<binary> daemon`                       |
| `schema_extensions`     | none      | validated in-process by kapi            |

### Mode A: one-shot subprocess {#mode-a-one-shot-subprocess}

```
<binary> command <name> [sub...] [args/flags...]
```

- stdin / stdout / stderr are inherited from kapi. (A data-returning contribution
  is the exception: kapi captures stdout and discards stderr.)
- The environment contains `KAPI_PLUGIN_DIR`, `KAPI_PLUGIN_NAME` and
  `KAPI_PLUGIN_VERSION` in addition to kapi's own environment, **minus the
  provider API-key variables** (`ANTHROPIC_API_KEY`, `OPENAI_API_KEY`,
  `GEMINI_API_KEY`, `GOOGLE_API_KEY`, `AZURE_OPENAI_API_KEY`). A plugin is
  separate software that the user installed. Installing it does not give it
  kapi's model credentials. Everything else is inherited: `PATH`, `HOME`,
  `TMPDIR`, `XDG_CACHE_HOME`, and any variables that the plugin's own `models`
  declarations resolve to. A plugin that needs to reach a model provider should
  declare this in its manifest, and should not read the host's key by
  inheritance. The conformance harness (`core/plugin/conformance`) removes the
  same variables. A plugin that reads one therefore fails under
  `kapi plugin conform` in the same way as under kapi. The list is defined in
  one place, `core/credentials/providerenv`.
- The **exit code is passed on** to kapi's caller.
- The process exits after each command. No state is kept between commands.
- A command name that the manifest does not declare must exit non-zero.

#### Command contributions {#command-contributions}

To add an optional connection step to project setup, declare a handler
under `capabilities.command_contributions`. This example uses a plugin
named `example`. Its executable must implement `command connect`.

```json
{
  "manifest_version": "1",
  "plugin": "example",
  "version": "1.0.0",
  "binary": "kapi-example",
  "capabilities": {
    "command_contributions": [{
      "command": "init",
      "handler": "connect",
      "engage_when": "destination",
      "flags": [
        { "name": "destination", "type": "string" },
        { "name": "preview", "type": "bool" }
      ]
    }]
  }
}
```

| User input | What the executable receives after successful setup |
| --- | --- |
| `kapi init --name Help` | No call |
| `kapi init --preview` | No call |
| `kapi init --name Help --destination staging --preview=false` | `command connect --destination staging --preview=false` |

`engage_when` must be one of the declared flags. Without it, any
explicitly supplied flag from this contribution activates the handler.
Explicit `false` counts as supplied. Defaults alone never activate it.

`cli/pluginattach/attach.go` checks the whole contribution before adding
flags. A duplicate name, a conflicting name or shorthand, or a shorthand
longer than one byte skips the contribution. This includes collisions
with inherited flags and earlier contributions. See
[command ownership](../../architecture/engine/plugin-system.md#command-contributions).

Only supplied flags from this contribution are forwarded, in declaration
order. A true Boolean is a bare flag. Integers and strings take a separate
value. A `stringSlice` is joined with commas into one value.
`host/pluginhost/contribexec.go` starts the process in the directory
selected by `--dir` or the current directory and sets `KAPI_PROJECT_DIR`
to the same path. Cancellation propagates to the process.

### Mode B: session subprocess (MCP over stdio) {#mode-b-session-subprocess-mcp-over-stdio}

```
<binary> mcp-server
```

- One long-lived process per `kapi mcp` session.
- The transport is **newline-delimited JSON-RPC 2.0** on stdin/stdout (the MCP
  stdio transport). **stdout contains nothing else.** A stray log line corrupts
  the stream and ends the session in the middle of a call. Diagnostics go to
  stderr.
- The server responds to `initialize` with a `protocolVersion` and a
  `serverInfo.name`, and then serves `tools/list` and `tools/call`.
- `tools/list` must include **every** tool that the manifest declares. A
  declared tool that the server does not serve is a dead entry in kapi's
  dispatch table.
- **Closing stdin ends the session.** The process must exit, or kapi leaks one
  process per session.

### Mode C: daemon over a Unix socket {#mode-c-daemon-over-a-unix-socket}

```
<binary> daemon
   ↓ first stdout line, within daemon.startup_timeout_seconds (default 30)
{"socket":"/tmp/kapi-daemon-myplugin-12345.sock","version":"1.4.0","pid":12345}
```

- The daemon binds a **Unix-domain socket** and prints exactly one JSON line,
  the **handshake**. It then keeps stdout open. Everything after that first
  line is log output, which kapi forwards to its own stderr.
- The handshake's `socket` is required and must be an **absolute path**. kapi
  dials `unix://<socket>` and nothing else. It never connects over TCP.
- The socket should be **owner-only** (mode `0600`, under `$TMPDIR`). kapi
  dials it with insecure transport because only the user can access it.
- kapi brings the connection to `READY` before dispatching. A daemon that bound
  its socket but never serves therefore fails immediately, and not on first
  use.
- The daemon runs until kapi exits or the daemon reaches
  `idle_timeout_seconds` (default 300). `$KAPI_MAX_DAEMONS` limits the number
  of concurrent daemons (default 8), with LRU eviction. A per-plugin spawn lock
  stops a burst of concurrent first calls from starting extra processes.
- The daemon must **exit on SIGTERM** and remove its socket file. Eviction,
  idle timeout and kapi's own exit all stop daemons with SIGTERM. A stale
  socket file blocks the next bind at that path.
- `$KAPI_DAEMON_SOCKET_<PLUGIN>` (for example `KAPI_DAEMON_SOCKET_MYPLUGIN`)
  points kapi at the socket of a daemon that is already running, and skips
  `exec` entirely. A benchmark uses this to measure per-call cost without
  paying the startup cost each time.

Mode C works on POSIX systems only. The transport is a Unix socket, and the
host returns an error on Windows.

## Mode-C gRPC surface {#mode-c-grpc-surface}

A Mode-C daemon serves `BridgeService`, defined in
`core/plugin/proto/v2/neokapi_bridge.proto`:

```protobuf
service BridgeService {
  // Full document processing cycle. Bidirectional streaming; supports
  // read-only, read-write, and single-pass modes.
  rpc Process(stream ProcessRequest) returns (stream ProcessResponse);

  // Run a single pipeline step over a stream of parts.
  rpc ProcessStep(stream StepRequest) returns (stream StepResponse);

  // Segment one run of text with a declared segmentation engine.
  rpc Segment(SegmentRequest) returns (SegmentResponse);

  // Locate the comments in one source file, for a declared comment language.
  rpc LocateComments(LocateCommentsRequest) returns (LocateCommentsResponse);

  // Shut down gracefully.
  rpc Shutdown(ShutdownRequest) returns (ShutdownResponse);
}
```

Only the RPCs for declared capabilities need real implementations. A
formats-only plugin may leave `Segment` and `LocateComments` unimplemented. A
segmenter-only plugin may leave `Process` unimplemented. `Shutdown` is
recommended but optional. Without it, the host uses SIGTERM.

A daemon that serves gRPC without registering `BridgeService` returns
`Unimplemented` for every call. This looks the same as a plugin that provides
nothing. The conformance suite tests for this case explicitly.

### LocateComments {#locatecomments}

A plugin that declares `capabilities.comments` implements `LocateComments` for
each language it lists. The request contains the language, the file's path and
the file's bytes. The response is the comment layer's `comment.File` on the
wire. It lists:

- every addressable comment as a `CommentSpan`: a half-open byte span into the
  bytes sent, an inclusive line range, the style, the subject, the doc and
  deprecated flags, and the runs;
- every excluded comment as a `CommentExclusion`, with its reason and, for a
  directive, its form.

Together the two lists cover every comment in the file, each exactly once. A
line comment's span runs from its marker to the end of its line. A block
comment's span includes both delimiters.

If the plugin read a file but could not place its comments exactly, for
example because the file does not parse, it sets `unlocated` and puts the
reason in `error`. The host then reports the language's comment check as not
run. Any other failure sets `error` only. The host rejects a response with
spans outside the bytes it sent.

An entry's `markers` list the language's comment delimiters. Each `line` marker
runs to the end of its line. Each `block` marker has an opening and a closing
delimiter. A block marker set as `nested`, as in Rust, closes only after every
comment opened inside it has closed. A `splice`, such as C's backslash,
continues a line comment onto the next line when the line ends with it. The
host uses the markers to read one comment line for the comment layer's
`LineText`, without calling the plugin. A line comment is complete to the end
of its line, unless a splice ends the line. A delimited comment is complete
only when it closes on the line where it opens. When a `kapi.yaml` declares comment
directives, the host locates a file a second time with the marker lines
blanked. The plugin's result must therefore depend only on the bytes.

Each entry's `canary` is a small file in the language. Its comment `block`
contains a doubled word. The host sends the canary through `LocateComments`
together with every real file, and runs the hygiene check over the returned
comment. If a plugin misses the comment, or returns other text, the check is
invalid.

An entry's optional `rewrite` lets kapi write the language's comments back. No
RPC performs a write. The host renders and inserts the text, and locates the
rewritten bytes through `LocateComments`. The `rewrite` block contains:

- `canary`: the write canary that the host runs before the first comment of
  the language is written in a run. `name` is the file name used to locate it,
  `source` is its text, and `block` is a comment that must rewrite to its own
  bytes. `refused` is text that a rewrite of `block` must reject, such as text
  that turns the comment into a directive. A language with delimited comments
  also gives a delimited comment in `delimited`, and in `terminator` text that
  contains its closing delimiter. That text must be rejected as `terminator`.
- `formatters`: the formatters that a project in the language may use, in the
  order the host tries them within one directory. Each has a `name`, `detect`
  marker files, and a `command`. The markers are the configuration files that
  the formatter loads, in its search order. The host hashes every marker file
  it finds between the edited file and the marker that selected the formatter.
  A marker has a `file` name, and either `contains` or `key`. `contains` means
  that only a file containing that text marks the project. `key` means that the
  file is a JSON or YAML document, and the formatter reads only that top-level
  key from it. The `command` reads a file's bytes on standard input and prints
  the formatted bytes, with `{file}` replaced by the file's resolved path. The
  command's first element is looked up in `node_modules/.bin` from the
  marker's directory upward, and then on `PATH`.
- `formatter_canary`: a file in the language with a comment that every listed
  formatter rewrites. If a formatter returns it unchanged at a file's path, as
  a formatter configured to ignore the file does, the formatter did not run for
  that file.

### Process lifecycle {#process-lifecycle}

One `Process` stream handles a full document:

1. **kapi sends `ProcessHeader`**: format name (`filter_class`), input document
   (`ContentRef`: path, inline bytes, or URI), the document's name
   (`input_name`, sent however the bytes are transferred, for a reader that
   infers the document's syntax from the name), source/target locale,
   encoding, MIME type, parameters, an optional output destination, and a
   `subscribe_parts` filter.
2. **The plugin reads** its document, converts subscribed events to
   `ContentBlock`s, batches them into `ContentBlockBatch` (up to 1024 blocks per
   message), and streams them back.
3. **kapi processes blocks** through the flow's tool chain and sends each
   processed block back individually.
4. **The plugin applies** the returned translations and writes its output.
5. **The plugin sends `ReadDone`** once everything has been read and written.
6. **kapi closes its send side** to signal no more processed parts.
7. **The plugin sends `ProcessComplete`** with an output path or inline bytes.

`ProcessComplete` ends every `Process` stream, including a failed one. A failed
stream puts its reason in the `error` field. kapi fails a read or a write whose
stream ends without `ProcessComplete` (`io.ErrUnexpectedEOF`, a truncated
run). It fails the run when `error` is set. A plugin may send
`ProcessComplete` before step 6. okapi-bridge does this once its pipeline has
written the document. kapi accepts that completion when its own processed-part
stream ends, and waits at most as long as the run's context allows. After a
successful completion, and once the plugin has returned from `Process`, kapi
discards any processed parts it still has, because the document is already
written.

A **read-only** run omits both the output reference and the output locale.
kapi closes its send side immediately after the header, and the plugin streams
blocks without a writer.

### Wire format {#wire-format}

Two lightweight message types keep gRPC framing cheap. `ContentBlock` is a
reduced block, roughly a tenth the size of a full `BlockMessage`. It omits the
skeleton and referent flags, which stay on the plugin's side.
`ContentBlockBatch` spreads the framing cost over up to 1024 blocks:

```protobuf
message ContentBlockBatch {
  repeated neokapi.content.v1.ContentBlock blocks = 1;
}
```

`ProcessHeader.subscribe_parts` controls which part types are sent over the
wire. Empty means all of them (backwards compatible). `[5]` means blocks only,
so the plugin writes structural events directly without a round-trip. On a
large spreadsheet this reduces message counts by roughly 3–4×, far more than
any buffer tuning.

Batching depends on direction:

- **Plugin → kapi is batched.** The plugin sends all its blocks before it waits
  for any translation, so a partial batch is never left unsent.
- **kapi → plugin is not batched.** Batching the return path would deadlock.
  The final partial batch would wait until the processed-part stream closes.
  That requires `ReadDone` from the plugin, which requires the translations.
  Sending each part separately breaks the cycle.

Content is referenced three ways:

```protobuf
message ContentRef {
  oneof location {
    bytes  inline = 1;
    string path   = 2;
    string uri    = 3;
  }
}
```

**Prefer `path`.** With a real filesystem path, the plugin can resolve
relative references, linked rule files, stand-off annotations and companion
assets, and no bytes move over the socket. The host raises the per-message
limit to 256 MB because plugins that use `inline` stream whole documents.

### Concurrency inside a daemon {#concurrency-inside-a-daemon}

A daemon serves concurrent RPCs, because a gRPC connection is multiplexed. The
plugin author chooses the internal design, but two patterns are required.
Without them, the protocol deadlocks.

<LanesDiagram
  handoff="internal queue"
  lanes={[
    {
      title: "Reader side",
      sub: "bounded pool",
      role: "io",
      steps: [
        "open the document",
        "create the writer BEFORE iterating",
        "for each event:",
        "  if subscribed: send to kapi FIRST",
        "  then enqueue for the writer",
        "enqueue end-of-events",
      ],
    },
    {
      title: "Writer side",
      sub: "unbounded pool",
      role: "translate",
      steps: [
        "dequeue until end-of-events:",
        "  apply returned translations",
        "  write the event",
      ],
    },
  ]}
  caption="Convert and send a subscribed event before you enqueue it. Applying translations and writing change the event in place, so reading it first avoids a race. Separating the two sides prevents the circular deadlock that a single thread hits when it must both send on the stream and empty the translation queue. Bound the queue for back-pressure. Keep the writer pool unbounded so a busy reader pool cannot starve it. A read-only run needs no writer side."
/>

Reject excess concurrent streams with `RESOURCE_EXHAUSTED` instead of queueing
without limit. Put a time limit on the translation-queue poll, so a stuck
stream aborts and does not block a worker forever.

### Parameters {#parameters}

Format, tool and segmenter parameters arrive as `map<string, string>`
(`ProcessHeader.filter_params` and `SegmentRequest.params`). The JSON Schema
referenced by the manifest describes them (`capabilities.formats[].schema`,
`capabilities.tools[].schema`, `capabilities.segmenters[].schema`). The host
loads those schemas through `core/format/schema` for CLI introspection and UI
forms. The plugin must validate each parameter's *value* itself, because only
the plugin defines what it accepts.

### Project manifest schema extensions {#recipe-schema-extensions}

`schema_extensions` never crosses a process boundary. Each entry binds a
`kapi.yaml` YAML key at a scope (`project`, `defaults`, `collection`, `item`) to a
JSON Schema file in the plugin directory:

```json
{
  "name": "server",
  "scope": "project",
  "group": "myplugin",
  "json_schema": "schemas/server.json"
}
```

kapi compiles that schema at registration time, and validates the project manifest's
value under that key at parse time. If a schema cannot be read, parsed or
compiled, kapi falls back to a structural-only check and prints a warning. One
plugin's broken schema never stops a `kapi.yaml` from loading. For that reason the
conformance suite treats an unreadable schema as a plugin failure.

## Model assets {#model-assets}

A plugin declares large data dependencies and does not download them itself.
Downloads then work the same way as in the rest of kapi, with one cache, one
progress bar and one integrity check. The plugin binary only computes:

```json
"models": [
  {
    "id": "my-model", "version": "1", "default": true,
    "license": "Apache-2.0",
    "files": [
      { "path": "weights.onnx", "url": "https://…/resolve/<commit>/weights.onnx",
        "sha256": "<64 lowercase hex>", "size": 123456 }
    ]
  }
]
```

The host stores a model under
`$XDG_CACHE_HOME/kapi/models/<plugin>/<id>/<version>/` and passes that
directory to the plugin. The plugin never accesses the network. Every
non-bundled file **must** pin a lowercase 64-hex `sha256`. Its URL should pin
an immutable upstream revision, and not a moving branch. A declared asset has
no unsafe override. The manifest ships inside the signed tarball, so those
digests are the root of trust. A `bundled: true` asset ships inside the
tarball and needs only a `path`.

Two optional fields describe a model. `purpose` connects it to the check or tool of
kapi that uses it. `credits` lists the works it is made of. kapi writes the license and
the credits to standard error before it downloads a model, also when it starts a daemon
that needs one, and `kapi models list` shows them:

```json
"credits": [
  { "role": "model", "name": "my-model", "author": "Acme", "license": "Apache-2.0" },
  { "role": "base_model", "name": "base-encoder", "license": "MIT" },
  { "role": "training_data", "name": "A treebank", "license": "CC BY-SA 4.0",
    "url": "https://example.com/treebank" }
]
```

`role`, `name` and `license` are required. The role is `model`, `base_model`,
`training_data` or `tokenizer`. Write each license as the publisher of the work states
it.

## Distribution {#distribution}

A release tarball contains a single top-level directory named after the
plugin, so a user can install it without kapi:

```
kapi-myplugin-1.4.0-darwin-arm64.tar.gz
└── myplugin/
    ├── manifest.json
    ├── LICENSE
    ├── kapi-myplugin
    └── schemas/server.json
```

The plugin's `LICENSE` text ships inside the tarball, so the archive includes
the terms of the work inside it. A plugin that bundles a third-party runtime
also ships that runtime's licence text. A plugin's GitHub release is published
as not-latest, so a tool that looks up the repository's latest release finds
kapi and not the plugin.

```bash
tar -xzf kapi-myplugin-*.tar.gz -C ~/.local/share/kapi/plugins/
```

A registry is a JSON index over HTTPS. It maps plugin → version →
per-platform tarball URL, SHA-256, Sigstore bundle URL, and the pinned cosign
certificate identity plus OIDC issuer. `kapi plugin install` checks the
SHA-256 against the hash pinned in the registry. It then checks the bundle's
signing certificate against the pinned identity with
[`sigstore-go`](https://github.com/sigstore/sigstore-go), using the same
keyless defaults as `cosign verify-blob` (SCT, transparency-log and
observer-timestamp thresholds of 1). A registry entry without `signature`,
`cert_identity` or `cert_oidc_issuer` is rejected unless `--unsafe` is passed.
kapi never installs an unsigned plugin silently.

Tarballs are fetched with Go's HTTP client, not a browser. The extracted
binary therefore never has the macOS quarantine attribute, and plugins need no
Apple notarization or Authenticode signature. The supply-chain layer (cosign +
SHA-256) provides the guarantee, and kapi enforces it on every platform. See
[the plugin system](/contribute/architecture/engine/plugin-system).

## Conformance suite {#conformance-suite}

`core/plugin/conformance` is the executable form of this specification. It is a
black-box driver that tests an installed plugin directory against the same
contract the host depends on. It reads no plugin source, so the plugin may be
written in any language.

It is in the **framework** module (`github.com/neokapi/neokapi`). An
out-of-tree plugin repository therefore depends on a released kapi version and
imports nothing else: no CLI, no cobra, no platform code.

```go
import "github.com/neokapi/neokapi/core/plugin/conformance"

func TestProtocolConformance(t *testing.T) {
    conformance.RunT(t, conformance.Suite{Dir: pluginInstallDir})
}
```

`RunT` logs the full transcript and fails the test once for each failing
required check. For a caller outside a test (a release gate, a `doctor`-style
command), use `Run` and inspect the report:

```go
report, err := conformance.Run(ctx, conformance.Suite{Dir: dir})
if err != nil {           // the suite could not run at all
    return err
}
fmt.Print(report.Text())  // human transcript
data, _ := report.JSON()  // stable machine artifact for CI
if !report.OK() {
    return report.Err()   // every required failure, summarised
}
```

A failing check is never an `error` from `Run`. `Run` returns an error only
when the suite could not start. Callers check `report.OK()`.

### What it checks {#what-it-checks}

Checks are grouped and named `<group>.<name>`. The authoritative list is
`conformance.Checks()`. It returns every check without running anything: the
ID, title, transport, whether the check is required, and one line on what
breaks in kapi when it fails. CI can therefore compare coverage over time.

| Group      | Covers                                                                                                                                                                                                                    |
| ---------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `manifest` | Every rule in [Manifest rules](#manifest-rules): presence, parse + validation, supported version, no unknown keys, name/directory agreement, binary resolution, capability/daemon consistency, schema files, model pinning |
| `binary`   | The [standard verbs](#standard-verbs): `version` succeeds and matches the manifest, `doctor` succeeds when `selfcheck` is declared, an unknown verb is rejected                                                            |
| `modeA`    | An undeclared command is rejected; optionally, one declared command is invoked and its exit code and output asserted                                                                                                       |
| `modeB`    | The MCP handshake completes, `tools/list` covers every declared tool, stdout contains only JSON-RPC, and closing stdin ends the process                                                                                    |
| `modeC`    | The handshake line, the bound socket and its permissions, gRPC reaching `READY`, `BridgeService` being registered, `Segment` responding for declared segmenters, `LocateComments` locating each declared comment language's canary, `Shutdown`, and SIGTERM termination with the socket removed |

A check is **required** or **advisory**. An advisory failure is reported but
does not clear `report.OK()`. It reports something that the host accepts but
that a well-behaved plugin should fix. Two checks are advisory: a `version`
verb that does not match the manifest, and a socket that other users can
reach.

A check that does not apply is **skipped**, never failed. A plugin that
declares no MCP tools skips the whole `modeB` group. Mode C is skipped on
Windows. Each opt-in probe is skipped when it is not configured. A skip is not
a defect.

When a prerequisite fails, the dependent checks are skipped with a reference
to the root cause, so the cause is reported once. A daemon that never printed
its handshake produces exactly one failure, not nine.

### Opt-in probes {#opt-in-probes}

By default, the suite never invokes a plugin capability that could have side
effects. It runs only the read-only standard verbs, plus deliberately invalid
arguments that test whether the plugin rejects them. Real work is opt-in,
because only the plugin author knows which capabilities are safe to run
unattended:

```go
conformance.Suite{
    Dir: dir,
    // Invoke one declared command and assert its result.
    CommandProbe: &conformance.CommandProbe{
        Command: "status", WantExit: 0, WantStdout: "ok",
    },
    // Read a real document through a declared format. The suite stages the
    // bytes on disk and hands the daemon the path, as the host would.
    FormatProbe: &conformance.FormatProbe{
        Format: "myfmt", Input: fixture, Filename: "sample.myfmt", MinBlocks: 3,
    },
    // Call a declared segmentation engine.
    SegmentProbe: &conformance.SegmentProbe{
        Engine: "myseg", Text: "One. Two.", MinBoundaries: 1,
    },
}
```

The format probe passes only when the stream ends in a `ProcessComplete` with
no `error`. The host applies the same condition (see
[Process lifecycle](#process-lifecycle)).

`Suite` also has `Env` (extra environment for every started process),
`Only` / `Skip` (check IDs or group names), and `Logf` (a trace line per
check). `Only` limits which checks are *reported*. The suite's own setup still
runs, so `Only: []string{"modeC"}` still resolves the manifest that those
checks need.

### Time budgets {#three-budgets-not-one}

A run has three independent time budgets. The suite spends time in three
different ways, and one setting cannot control all of them:

| Field | Bounds | Default |
| --- | --- | --- |
| `Timeout` | the work a single check does | `DefaultTimeout` (60s) |
| `StartupTimeout` | how long a Mode-C daemon may take to print its handshake | the manifest's `daemon.startup_timeout_seconds`, else `DefaultStartupTimeout` (30s) |
| `ShutdownGrace` | how long a daemon may take to exit after `Shutdown` or SIGTERM | `DefaultShutdownGrace` (5s) |

The two daemon-lifecycle budgets are waits on the *plugin's* process, and are
separate from the suite's own work. `Timeout` therefore does not limit them. A
check that uses one of them gets its `Timeout` plus that wait. With separate
budgets, a caller can shorten the teardown grace, which a healthy plugin never
uses in full, for a test case that checks whether a daemon ignores SIGTERM.
Startup keeps its full budget. With a single budget, a loaded machine would
report every negative Mode-C case as the same startup timeout, and not as the
protocol violation that the case tests for.

A startup timeout is reported as a separate failure mode. The detail gives the
startup budget. The dependent checks are skipped with a reference to the
timeout, and not a generic "the daemon did not start". `Result.Err` wraps
`ErrStartupTimeout`. An overloaded machine can produce this Mode-C outcome by
itself, so it is reported apart from a protocol violation, which is a defect in
the plugin.

### The reference plugins {#the-reference-plugins}

The suite's own tests check two plugins in this repository, so the
specification and its examples cannot drift apart:

- **`examples/plugins/hello/`**: a minimal Mode A + B plugin with no
  third-party dependencies. If it stops conforming, the suite fails.
- **`core/plugin/conformance/testdata/probedaemon/`**: a Mode A + C fixture that
  implements the whole protocol. Environment switches make it break one rule
  at a time: no handshake, non-JSON handshake, missing socket field, relative
  socket, unregistered service, permissive socket, missing `Shutdown`, ignored
  SIGTERM, leaked socket, and a `Process` stream that ends without
  `ProcessComplete` or with an `error` in it. Every negative path in the suite
  is tested against a real subprocess, not a mock.

Outside this repository,
[neokapi/okapi-bridge](https://github.com/neokapi/okapi-bridge) is the
reference implementation in a language other than Go. It is a JVM daemon that
exposes the Okapi Framework's Java filters over Mode C. It tests the protocol
against released kapi versions and reports conformance on a schedule. These
external checks do not block changes to this repository.
