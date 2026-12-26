---
sidebar_position: 3
title: "WASM Engine ABI"
description: "The stable JS contract between the browser wasm build of kapi and the @neokapi/engine npm package: the global function set, the change contract's entry points, the kapiEngineABI feature-detection descriptor, the engine's Worker and the workspace it keeps, and the optional host-provided reverse bridges."
keywords: [wasm, WebAssembly, engine ABI, kapiEngineABI, kapiApply, kapiRead, "@neokapi/engine", browser engine, change contract, reverse bridge, Worker, OPFS, opfs-sahpool, implementation note]
architecture:
  - ../../architecture/surfaces/kapi-cli.md
  - ../../architecture/engine/the-change-contract.md
---

# WASM Engine ABI

Implements [the kapi CLI](../../architecture/surfaces/kapi-cli.md) and [the change contract](../../architecture/engine/the-change-contract.md).

The browser build of kapi (`kapi/cmd/kapi-wasm-cli`) registers a set of global
JS functions at boot. That set is a versioned contract: the ABI that the
`@neokapi/engine` npm package (`packages/engine`) uses. The package wraps it in
the typed `KapiRuntime` facade.

## Contract {#contract}

- **Single registration point.** `registerEngineABI` in
  `kapi/cmd/kapi-wasm-cli/main.go` installs the functions listed in
  `engineExports` on `globalThis`. It then installs `kapiEngineABI`
  separately. The descriptor's `functions` list contains the table's
  names. See [browser labs](browser-labs.md) for the host that loads
  the engine on the documentation site.
- **Feature detection.** `kapiEngineABI()` returns
  `{abi, version, functions}`: the ABI major version, the kapi build version,
  and the list of registered global names. A build without `kapiEngineABI`
  predates the descriptor and is treated as abi 0 (probe individual globals).
- **Additive within a version.** For one `abi` value, changes are strictly
  additive: new functions may appear in `functions`, but existing names,
  signatures, and payload shapes never change or disappear. Renaming or
  removing an entry point, or changing a signature incompatibly, bumps the
  version.
- **Boot handshake.** The host installs its `fs`/`process` shims (the
  `wasm_exec.js` environment) and the SQLite bridge (`__kapiSQL`, see
  [Storage](#storage)) before instantiation. After registering the globals,
  the engine calls the host's `__kapiCliReady()` callback. It then blocks
  forever so the globals stay callable. In a browser the host is the engine's
  Worker ([the Worker](#the-worker)). The globals are defined there, and the
  facade reaches them by message.
- **Reverse bridges.** Some features call back into optional host-provided
  globals: `__kapiPdfium` (PDF text + geometry), `kapiLocalGenerate`
  (on-device LLM), `kapiLocalNER` (on-device NER), and `kapiBrowserTranslate`
  (with the platform `Translator` API). Each feature fails with an actionable
  error when its bridge is absent. The typed interfaces are in
  `packages/engine/src/capabilities.ts`. A page installs them on its own
  `globalThis`, and the engine finds them there from the page or from a Worker.

## The Worker {#the-worker}

`bootKapiRuntime` starts the engine in a dedicated Worker
(`packages/engine/src/worker.ts`) wherever `Worker` exists: Go, SQLite and the
engine's file system run there, off the page's thread. `{ worker: false }`, or
an environment without `Worker` (Node, a test), runs it on the calling thread,
with the workspace in memory.

- **Calls by message.** The facade sends each call as a message with the
  engine global and its arguments (`packages/engine/src/protocol.ts`). The
  Worker returns the value. Calls that are not engine globals
  (`removeDatabase`, `reset`, `syncContext`, and reading back a trace) also run
  in the Worker (`packages/engine/src/local.ts`). `kbf`, `segment`,
  `segmentEngines` and `removeDatabase` return Promises on the facade, in both
  modes.
- **File system mirror.** `runtime.vol` stays synchronous. The page keeps a
  copy of the engine's file system. A write on the page reaches the Worker
  before the next call, because messages keep their order. The Worker sends the
  changes a call made before it sends the call's result. A page that reads `vol`
  after a call therefore reads the changed files. `memfs` reports each changed
  path (`onChange`) for this purpose.
- **The ABI descriptor.** The Worker sends `kapiEngineABI()` with its ready
  message, and the facade installs it on the page. `engineABI()` and
  `hasEngineFunction()` then work on the page.
- **Reverse bridges stay on the page.** With each call, the facade sends the
  list of bridges the page has. The Worker installs a stand-in for each one.
  The stand-in sends a request to the page and blocks until the reply arrives.
  A stand-in returns a Promise, so the engine waits for it on a goroutine. For
  that reason, `labSegmentAsync` is `labSegment` returning a Promise, and the
  ICU4X engine (`core/segment/icu4xjs`) accepts a Promise from its bridge. The
  Worker handles `kapiIntlSentenceBreaks` itself, because `Intl.Segmenter`
  exists in a Worker. It also mirrors the presence of the platform `Translator`
  API.
- **A shared engine, or one of the page's own.** `bootKapiRuntime()` gives
  every caller on a page the same engine. `startKapiRuntime()` starts another
  in its own Worker. That one runs in memory, writes nothing to the browser's
  storage, and stops when the signal its caller gave it aborts.
- **Loading `wasm_exec.js`.** The Worker imports it as a module, falling back
  to `importScripts` in a classic Worker. A host on another origin serves it
  with CORS, as it already does for the engine binary.
- **Stack.** Go calls nest on the browser's own stack, and a Worker has far less
  of it than a page. What goes deep when a package loads can end the engine
  before it is ready: a regular expression with a repeat such as `{1,256}` takes
  a call for each repeat to compile. `command-surface-smoke.ts` starts the engine
  on 70 KB of stack to catch that.

## Storage {#storage}

Every store in the browser build uses the native code: the workspace and its
operation log, the projector, the content memory, the terms store, the voice
store, the decision ledger, the context graph and the block cache. They are SQL
behind `core/storage`, and the browser build's driver runs that SQL on the
official SQLite WebAssembly build, `@sqlite.org/sqlite-wasm`.

- **Workspace location.** In the Worker, the engine stores its databases in
  SQLite's `opfs-sahpool` VFS, in the origin private file system. It stores the
  files of its file system in a separate database in the same pool
  (`/.kapi-engine/volume.db`, outside the driver's namespace), written after
  each call. Both survive a reload and a browser restart. Neither needs COOP or
  COEP headers, which GitHub Pages cannot set. `runtime.storage` reports which
  storage is in use: `{ kind: "opfs" }`, or `{ kind: "memory", reason }` with `reason`
  one of `disabled`, `main-thread`, `unsupported`, `another-tab`, `taken` or
  `failed`, and `describeStorage()` turns it into a sentence for a page.
  `runtime.onStorageChange()` reports each change. A key identifies the pool
  (`BootOptions.persist`, default `"kapi"`). The docs sites set the key to their
  base URL, because the stable docs, the preview channel and each pull request
  preview share an origin and serve different engines.
- **One tab per pool.** The pool keeps a synchronous handle on every file, and
  only one context may have such a handle. The Worker therefore first takes a
  Web Lock named for the pool and keeps it for its lifetime. Every tab waits
  briefly for the lock, because a reload releases it as the old page closes.
  `BootOptions.whenHeld` sets what a tab does when another tab still has the
  lock. `"memory"` (the default) runs in memory with `reason: "another-tab"`.
  `"wait"` waits until the owner releases the lock. `"take"` takes over the
  workspace. Before it installs the pool, the Worker checks that no other
  context still has the pool's files open, and waits for a context that is
  closing. In this release of `sqlite-wasm`, a failed install removes the
  pool's directory. The pool grows between calls, because growing it waits on
  the file system. It keeps spare slots for the databases and journals that a
  call creates.
- **When the pool does not open.** The tab runs in memory with
  `reason: "failed"`, and lets go of the lock and the pool's files, so another
  tab can try. An error leaves the Worker running. A browser can also leave a
  request for one of the pool's files without an answer; Chrome does so at times
  in a new profile. Opening the pool takes three steps: checking its files,
  installing it and reserving spare files. The browser has five seconds for all
  its responses together (`ANSWER_LIMIT_MS` in
  `packages/engine/src/storage.ts`). With the waits for another tab, a start
  therefore takes at most ten seconds longer. After the limit, the Worker sends
  `no-answer`. The page stops the Worker, because only its end cancels the
  request, and starts another one in memory. The new Worker fetches the engine
  again. The labs and the playground then show that the workspace could not be
  opened this time. The saved workspace is unchanged.
- **Handing the workspace over.** `runtime.takeOver()` moves the workspace to
  the tab that calls it. The calls in flight finish first. The facade then
  starts a second Worker that requests the lock with `steal: true`. Stealing
  rejects the owner's held lock request, and the owner detects the loss this
  way. The owner's Worker saves the file changes it has not saved yet, stops
  using the pool and sends `lost`. The owner's page fails the calls in flight
  and stops that Worker, which releases the pool's file handles. The page then
  starts another Worker in memory with the page's files, so `storage` becomes
  `{ kind: "memory", reason: "taken" }`. The new owner waits up to 15 seconds
  for the handles to be free. It installs the pool and replaces the tab's files
  with the saved ones. The facade moves to that Worker and stops the old one.
  When the pool cannot be opened, `takeOver()` rejects and the tab stays as it
  was. A Worker that loses the lock before it is ready is replaced by one in
  memory. The playground's files panel shows **Use the workspace here** while
  another tab has the workspace.
- **Locks between connections.** The pool's own locks only record the
  requested level. The engine opens several connections to one database, so
  the bridge installs a lock table over the pool's methods
  (`packages/engine/src/locks.ts`). The table tracks SQLite's lock levels per
  database, as `memdb` and `os_unix.c` do within one process. A write during
  another connection's transaction reports `database is locked` at once, as it
  does in memory.
- **Eviction and export.** The browser may evict data that a site stores.
  Safari removes data a script wrote after seven days without interaction. The
  workspace in a browser is therefore a cache of a log that should also be
  stored elsewhere. `kapiExportWorkspace()` packs the engine's files and the
  context of every project among them into a workspace package
  (`kpz.KindWorkspace`, `kapi-workspace`). The package has the files under
  `files/`. For each project it has a context package under `contexts/`, which
  is the operation log that `kapi store export` writes.
  `kapiImportWorkspace(bytes)` writes the files and merges each log, as
  `kapi store import` does, which rebuilds the project's stores. A terms store
  outside every project (for example, one that `kapi terms import --file`
  wrote) has no log. It is stored as a terms bundle under `termstores/`, and
  the manifest maps the bundle to the store's path. An import adds its concepts
  and relations to a store at that path. The stores in a project's `.kapi/` are
  projections of its log, so the export leaves them out. It also leaves out the
  data root, `/tmp` and the lab's own directory (`/.lab`). The facade's
  `exportWorkspace()` and `importWorkspace()` wrap these calls, and the
  playground's files panel has both.
- **Reset and re-import.** A reset removes each project from the workspace
  (`workspace.Forget`). It records `project.forget` in the log and keeps the
  operations before it for history. A store starts after the latest removal.
  The workspace treats an operation recorded only before its project's removal
  as absent. `Record` writes it again after the removal, and a pull counts it
  as new. A push leaves out every operation before the removal. The removal
  also clears the workspace's record of the project's remotes. Importing the
  package exported before a reset, in the same browser, therefore merges the
  project's log again and rebuilds its stores.
- **Sync through a folder.** `kapiSyncContext(remote, options)` pulls a
  project's context from a remote that the page provides. It then pushes what
  the engine recorded (`App.SyncProjectContextWith`, the same pull and push
  that `kapi context sync` runs). It resolves to `{pull, push}`. The remote is
  an object with `list`, `get` and `put`
  (`kapi/cmd/kapi-wasm-cli/contextremote.go`). `folderRemote(handle)`
  (`packages/engine/src/folderremote.ts`) builds one over a
  `FileSystemDirectoryHandle`, from `showDirectoryPicker()` or the origin
  private file system. The folder uses the same layout as `FileRemote` on disk:
  one file per object, each written under a dot-name and then moved into place.
  Another page that syncs with the same folder therefore reads the same
  context. The facade's `syncContext(folder, opts)` sends the handle to the
  Worker, which builds the remote. The files panel shows
  **Sync context with a folder** where `showDirectoryPicker` exists
  (Chromium).

- **The bridge.** `packages/engine/src/sqlite.ts` loads the module and installs
  one object on `globalThis`, `__kapiSQL`, before Go starts. The Go driver
  (`core/storage/driver_js.go`, `core/storage/sqlitejs_js.go`) registers with
  `database/sql` and calls the bridge synchronously through `syscall/js`, so Go
  and SQLite share the page's main thread. Arguments and result rows pass in
  one packed byte buffer per call. A failure returns SQLite's own message and
  extended result code.
- **Where the databases are stored.** Databases are identified by absolute
  path. They are stored in the pool or, in memory, in SQLite's `memdb` VFS.
  Every connection to one name shares the database. `ATTACH` by path opens it,
  because the bridge makes its VFS the default. In memory, the bridge keeps a
  connection of its own on each name. A database therefore outlives the pools
  that open and close it between commands. The engine's data root is
  `/.kapi-data` (`KAPI_DATA_DIR`), where the workspace is stored.
- **The driver's profile.** `storage.DriverProfile()` reports one connection per
  file, no WAL and no cross-process lock, and durability when the bridge reports that
  its databases outlive the page (`__kapiSQL.durable`). The busy timeout is
  zero. A second connection's wait would spin the only thread, so a lock
  conflict reports `database is locked` at once. Code on these pools never keeps
  a transaction or open rows and then waits for a second session on the same
  pool from the same goroutine. The block store's iterators read a page at a
  time and release the connection before yielding, so a caller may write while
  it iterates. A failed `COMMIT` is rolled back, as the native driver does, so
  the pool's one connection never stays inside a transaction.

  `make test-stores-oneconn` finds such code without a browser. It runs the
  store suites natively with every pool limited to one connection and WAL off.
  A call that waits 20 seconds for the pool panics with every goroutine's
  stack. A read on one pool while the same code has a write open on another
  waits out the busy timeout and fails with `database is locked`. The browser
  reports that error at once. CI runs this target beside
  `make test-wasm-stores`, and on push runs the host suite the same way
  (`make test-host-oneconn`).
- **Database files and the driver.** The driver manages database files, and
  the page's file system never contains a database. Code that checks whether a
  database exists, or removes, renames or lists databases, calls
  `storage.Exists`, `storage.Remove`, `storage.Rename`, `storage.List` and
  `storage.RemoveAll` instead of `os`. A database's directory still has to
  exist in the engine's file system, as it does natively.
- **Database files added by a page.** A SQLite file in the engine's file
  system (for example, one a reader uploads) is read into memory through
  `sqlite3_deserialize` the first time a store opens its path. Writes go to the
  copy in memory. The namespace covers such files too. `storage.Remove` deletes
  the file with the database, so a removed database stays removed. A file that
  is not a database fails to open with `file is not a database`, as it does
  natively. A file with an unflushed write-ahead log beside it fails with a
  message that reports the unflushed log.
- **Row batches.** A query's rows pass 256 at a time, or about 1 MiB at a
  time when they are large.
- **Word search.** The module includes SQLite's built-in FTS5 tokenizers and no
  ICU, so `storage.FTSWordTokenizer` is `unicode61`.
- **The asset.** `sqlite3.wasm` is served beside the engine binary, where
  `make web-wasm-cli` stages it (with `sqlite3.wasm.gz`) from the pinned
  package. The boot uses the precompressed copy when it is available.
  `bootKapiRuntime(wasmExecUrl, wasmUrl, { sqliteWasmUrl })` accepts another
  location. Measured with gzip -9, the asset is about 0.40 MB and the bundled
  JavaScript (the module's glue and the bridge, minified) about 0.07 MB.
- **The lab project.** The read-only annotators behind `labInspectAnnotated`
  look up terms in a project at `/.lab/project`. The engine creates that
  project on first use, and opens it again if a reset closed it. Its terms are
  the bundle in `kapi/cmd/kapi-wasm-cli/fixtures/terms.json`, imported through
  the projector. They are therefore operations in the workspace log, as they
  would be natively. A page can pass word rules of its own (`words`) and the
  name of a starter pack (`pack`). The findings then follow those rules in
  place of the lab's demo voice. A command typed in a lab resolves stores as it does
  natively: inside a project, to the project's stores, and outside one, to the
  standalone store that a flag or the working directory points to.
- **The pictures of a document.** `labInspectAnnotated` with `pictures: true`
  adds `pictures`: the pictures by the id of the block each stands at, as JSON, in
  the form of [a passage](passages.md#the-pictures-of-a-checkout). The ones before
  the first block are under an empty id. The page tree leaves out some blocks, such
  as the alternative text of a picture on a slide. A picture at one of those is
  given at the block before it. `labPicture(path, id)` returns a Promise of
  `{ok, type, data}` with the picture as a `Uint8Array`, or of
  `{ok: false, error, code}` with the change contract's code. It goes through the
  change service, so it reads documents below the working directory, and it applies
  the kinds and limits of `core/picture`.
- **Resetting a directory.** `kapiReset(dir)` removes from the workspace every
  project checked out at or below `dir`. It calls `App.ForgetProjectsUnder`,
  which closes the stores it has open there, reads the registry for the
  projects a previous page registered there, and calls `workspace.Forget` for
  each. `kapiReset` then removes every database there except the workspace's
  own. A project seeded there again starts with an empty context and an empty
  record. The projector replays, and the context ledger reports, only the log
  entries after a project's latest removal. A project is keyed by its project manifest's
  `id:` or `name:`. The same sample seeded in two directories is therefore one
  project with one context, and a reset under either directory removes all of
  it. For that reason, the learning labs reset their whole `/learn` tree on
  Play. `KapiRuntime.reset(dir)` calls `kapiReset` and then clears the
  directory's files. The playground's Reset button and the terminal's `rm`
  (through `KapiRuntime.removeDatabase`) use these calls.
- **Tested in Node.** `make test-wasm-stores` runs the store suites under
  `GOOS=js` in Node over the same bridge (`scripts/wasm-stores/`), and the
  change service's suites beside them ([the change
  contract](#the-change-contract)). A test that needs a subprocess (git, or a
  second writer process), directory permissions that reach a database, or
  preemption is skipped there, with a message that contains the reason.

## The change contract {#the-change-contract}

A page that edits content sends the change contract
([the change contract](/contribute/architecture/engine/the-change-contract)) to three
entry points, instead of a command line to `kapiRun`. Each takes the
contract's JSON as a string and an optional second string, the call's options,
and returns a Promise of a JSON string.

| Entry point | Takes | Resolves to |
| --- | --- | --- |
| `kapiRead(requestJSON, optionsJSON?)` | a read request: `{doc, blocks, editions, cursor, limit}` | a read page: each block's `ref` and `rev`, its text in placeholder form, its codes, plurals and selects, its other editions and the operations it accepts, and `next` for the following page |
| `kapiApply(changeSetJSON, optionsJSON?)` | a `kapi.change/v1` change set: an object with `ops`, JSONL, or an array of operations | the `kapi.change-result/v1` result |
| `kapiDescribe(requestJSON, optionsJSON?)` | `{format}` or `{doc}` | which parts of each operation the format supports |

- **Options.** `{project, actor}`. `project` identifies the project for the
  call: its `kapi.yaml`, its root, or a path inside it. Without it, the call
  uses the project that discovery finds from the engine's working directory, as
  a command without `-p` does. Outside any project, a document is a path under
  that directory. `actor` applies only to an apply. It is
  `{kind, name, session}`, with `kind` one of `person`, `agent` or `tool`.
  Without it, the sender is the one `kapi apply` records in the same
  environment: a person, unless `KAPI_ACTOR` or an agent host's marker sets
  another sender. A term from an agent or a tool is recorded as a suggestion
  for a person to keep. Memory and `kapi.yaml` operations from an agent or a tool,
  its decisions other than a pre-review (`prereview`), an `if_match` of `*` and
  the `report` gate are rejected as `not_permitted`, as they are over MCP.
- **One service.** The calls build the change service through
  `host.ReadChangesJSON`, `host.ApplyChangesJSON` and
  `host.DescribeChangesJSON`, from the same function the MCP edit tools use
  (`callChangeService`). It uses the same commit check, policy and recorder as
  `kapi apply`. The reference and revision that `kapiRead` returns match the
  ones `kapi inspect` prints for the same file, and `kapiApply` accepts either.
  Some bilingual files need the reader to be given the language of the
  translation in them, such as a PO catalog's `msgstr`. Such a file is read in
  the one non-source language that a read's `editions` or an apply's operations
  list, as `kapi apply` reads it.
- **Responses.** A request that the service rejects, including a change set
  that does not decode, resolves to a `kapi.change-result/v1` with the reason
  in `error`. The Promise rejects only for a failure that has no code in the
  contract, such as a `project` path that matches no file. On the facade,
  `read` and `describe` throw `ChangeRefused`, which contains that result.
  `apply` resolves to its result whatever the status.
- **Recording.** In a project, an applied change set is recorded in the
  workspace's log under `/.kapi-data` as one `content.edit` operation per
  document. This is the same record that `kapi apply` writes natively. The
  projector writes it into the block history. A later read shows a
  translation's basis from there. Outside a project nothing is recorded. Every edit is kept with the
  rest of the workspace ([Storage](#storage)).
- **One at a time.** The calls, the commands that `kapiRun` runs (including a
  completion) and `kapiReset` share the engine's App. The engine therefore runs
  them in turn. A command started while a call runs waits for the call, and a
  call waits for a running command. A command replaces the App's configuration,
  and a reset removes databases, so neither may run while a call waits on the
  file system. A call takes its project from its options and its source
  language from that project. It ignores the flags given to a command. Two
  writers of one file in the page still take turns at the commit. Where the
  platform has no lock between processes, the file home's lock
  (`core/storage/filelock`) is an in-process mutex.
- **Tested.** `make test-wasm-stores` runs, under `GOOS=js` over the browser's
  SQLite driver, `core/change` and its file home with the conformance suite
  (`core/change/changetest`), the lock, the host's service for a project
  through the same suite and its JSON entry points, and the engine's own test
  of the order its entry points take turns in.
  `make change-wasm-smoke` (`scripts/verify-snippets/change-smoke.ts`) boots
  the real engine in Node and runs the three calls through the facade. It
  covers a read that matches `kapi inspect`, an edit that is applied byte for
  byte and recorded, a stale replay, reading back a translation's basis, and
  the rejections.

## Command surface {#command-surface}

`kapiRun(argv)` executes the ordinary kapi CLI. The browser build therefore has
a second contract beside the global function set: the set of verbs it runs.
`kapi apply` and `kapi inspect` run there as they do natively, over the same
service as the change contract's entry points.

- **One declaration.** `cli.BrowserCommandSet` is the browser build's command
  set, mirroring `cli.KapiCommandSet` (the native binary's) verb for verb.
  `kapi/cmd/kapi-wasm-cli` registers it wholesale and declares nothing itself.
- **Unsupported verbs.** A verb the browser cannot run (one that needs a
  subprocess, the OS keychain, the network, or a socket) is recorded in
  `cli.browserGaps` with the facility it needs. The build registers a command
  for it that reports the gap. `unknown command` therefore means only that the
  verb does not exist in kapi. `--help` still works on those verbs, and their
  help text states the limitation.
- **No MCP server.** `kapi mcp` is a recorded gap, and the build leaves the
  server out entirely. The host and cli files that import the MCP SDK are built
  with `//go:build !js`, so the engine includes neither the SDK nor any MCP
  tool. `host/mcp_js.go` and `cli/mcp_js.go` provide stand-ins for the few
  names that the rest of the build uses. `make test-wasm-stores` compiles the
  host's tests for the browser. A host test that drives an MCP tool is
  therefore in a file built with `!js`: the `mcp_*_test.go` files, and the
  `*_mcp_test.go` files beside the tests they belong with.
- **No plugin host.** `kapi plugin` is a recorded gap. A plugin is a separate
  executable that kapi starts as a subprocess and calls over gRPC, and a page
  can do neither. Some `host/pluginhost` files start a plugin or talk to one:
  the daemon pool, the gRPC clients for formats, segmenters, comments and
  source connectors, and the subprocess launches. These are built with
  `//go:build !js`, so gRPC and the plugin protobuf stay out of the engine.
  Discovery and the manifest-driven host also build for the browser.
  `host/pluginhost/runtime_js.go` provides stand-ins for the launches that the
  rest of the build refers to. Each stand-in returns an error with the message
  that the browser runs no plugin. A test that drives the plugin wire is in a
  file built with `!js`.
- **Drift test.** `cli.TestBrowserCommandSurface` compares the two sets. It
  fails when a verb appears in only one of them, or when a gap's help metadata
  differs from the command it replaces. When you add a verb to
  `KapiCommandSet`, either wire it up for the browser or record why it cannot
  run there.
- **Runtime guard.** `make wasm-surface-smoke`
  (`scripts/verify-snippets/command-surface-smoke.ts`) boots the real wasm in
  Node, checks every reachable verb for `unknown command`, asserts each gap's
  message, and replays the argv that the lab explorers use. It runs in the
  docs snippet-verification workflow (`docs-verify-snippets.yml`).
- **ANSI escapes in captured output.** The engine boots with
  `CLICOLOR_FORCE=1`, so the playground terminal renders kapi's real styling.
  `runCapture` passes output to program code instead. It strips the escapes so
  that a `--json` payload parses.

`scripts/gen-refs` builds the docs from the same source. It reads
`cli.BrowserUnavailableReason` for each command's runnable-in-browser badge.
The Command Reference therefore marks a verb as runnable in the lab only when
it runs there.

## Where the pieces are {#where-the-pieces-live}

| Concern | Location |
| --- | --- |
| Registration table + `kapiEngineABI()` | `kapi/cmd/kapi-wasm-cli/main.go` |
| Browser command set + recorded gaps | `cli/browsercmds.go` |
| Surface drift guard | `cli/browsercmds_test.go` |
| Runtime surface smoke | `scripts/verify-snippets/command-surface-smoke.ts` |
| Ambient TS typings for the globals | `packages/engine/src/globals.ts` |
| Wire shapes + `engineABI()` helper | `packages/engine/src/abi.ts` |
| `KapiRuntime` facade + boot | `packages/engine/src/runtime.ts` |
| SQLite bridge (`__kapiSQL`) | `packages/engine/src/sqlite.ts` |
| The engine's Worker and its messages | `packages/engine/src/worker.ts`, `packages/engine/src/protocol.ts` |
| Where the workspace is kept (pool, Web Lock, file store) | `packages/engine/src/storage.ts` |
| Handing the workspace between tabs (`takeOver`, `lost`) | `packages/engine/src/runtime.ts`, `packages/engine/src/worker.ts` |
| Locks between connections on the pool | `packages/engine/src/locks.ts` |
| Workspace export and import (`kapiExportWorkspace`, `kapiImportWorkspace`) | `kapi/cmd/kapi-wasm-cli/workspace.go`, `kpz/workspacepkg.go` |
| Operations recorded before a project's removal | `core/workspace/local.go` (`Record`), `core/workspace/sync.go` |
| Sync through a folder (`kapiSyncContext`) | `kapi/cmd/kapi-wasm-cli/contextremote.go`, `packages/engine/src/folderremote.ts`, `host/contextsync.go` |
| Persistence smoke (reload, restart, a takeover, a waiting tab, a reset and re-import, a folder sync, an export) | `scripts/wasm-persist/`, `make wasm-persist-smoke` |
| Browser database driver + profile + namespace | `core/storage/driver_js.go`, `core/storage/sqlitejs_js.go` |
| Store suites under `GOOS=js` | `scripts/wasm-stores/`, `make test-wasm-stores` |
| Lab project for the annotators | `kapi/cmd/kapi-wasm-cli/labproject.go` |
| Starting a directory over (`kapiReset`) | `kapi/cmd/kapi-wasm-cli/reset.go`, `App.ForgetProjectsUnder` in `host/projectstore.go` |
| The change contract (`kapiRead`, `kapiApply`, `kapiDescribe`) | `kapi/cmd/kapi-wasm-cli/changes.go`, `host/changes_call.go` |
| The change contract smoke | `scripts/verify-snippets/change-smoke.ts`, `make change-wasm-smoke` |
| Reverse-bridge capability types | `packages/engine/src/capabilities.ts` |
| Payload types (ContentTree, runs, the change contract) | `@neokapi/contract-types` (generated) |

To add an entry point, add it to `engineExports`, type it in `globals.ts`, and
expose it on the facade if it is user-facing. Leave the `abi` value unchanged,
because additions do not bump it.
