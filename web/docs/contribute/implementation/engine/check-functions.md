---
id: check-functions
sidebar_position: 22
title: "Note: Running a check function"
description: Test a Go check with the native stub, build a WASI reactor and trace its blocks, findings and errors through the function host.
keywords: [implementation note, WASI, WebAssembly, sdk, check, protobuf, wazero]
architecture: ../../architecture/engine/check-functions.md
---

# Running a check function

Implements [Check functions](../../architecture/engine/check-functions.md).

## Test a name check {#test-a-name-check}

The Go example in `examples/functions/names/main.go` registers a handler
with `sdk.HandleCheck` in `init`. Its `names` setting lists the expected
spellings. It reports changes in letter case and suggests the configured
spelling. The handler leaves the content intact.

Run these commands from the repository root.

```sh
go test ./examples/functions/names
GOOS=wasip1 GOARCH=wasm go build -buildmode=c-shared -o names.wasm ./examples/functions/names
go test ./core/function/...
```

The first test package drives the handler through `sdk.Stub`. In
`TestCheckThroughStub`, the handler flags the product name after
`Install ` at rune offsets 8 through 14. It skips a placeholder with
the same spelling and identifies the plural form that contains a
second error. The stub uses the same protobuf messages and
`protocol.Session` as the WebAssembly host.

The build produces a WASI reactor. The host tests build their own
modules in a temporary directory, exercise the reactor and verify that
the host refuses a WASI command. They also cover concurrent invocations,
timeouts, limits and large replies.

## Compile and invoke {#compile-and-invoke}

`core/function/function.go` wraps wazero. Create a runtime with
`function.NewRuntime` and compile the module with `Runtime.Compile`. The
runtime accepts function imports from WASI preview 1 and the
`kapi_function_v1.call` import. The module must export
`kapi_function_v1_invoke` with no parameters and one `i32` result.
An exported `_start` identifies a command and fails validation.

`Module.Check` adapts a `CheckCall` to the invocation request. Use
`function.PartsSource` to supply blocks from model parts. It skips
other resources. Pass a new source on each run. The host creates a
fresh instance, runs `_initialize` if present, then calls the export.
The guest has no preopened filesystem, network access, environment
variables or command-line arguments.

The runtime sets the linear memory limit when it compiles the module.
At the lower-level invocation API, `InvokeWithin` can reduce the time,
log and session limits for a run. It leaves the memory limit unchanged.
Close the runtime after the last call. A shared compilation cache must
outlive the runtimes that use it.

## Follow one request {#follow-one-request}

`core/proto/function/v1/function.proto` defines the messages.
`core/function/sdk/abi_wasm.go` passes each encoded `HostCall` to the
import and decodes the `HostReply`. When the reply exceeds the buffer,
the host returns the negative of the required size. The SDK grows its
buffer and collects the pending reply with an empty request. This
avoids repeating an operation that already consumed a batch.

1. `GetInput` returns the request with the first batch. The SDK checks
   the ABI version and dispatches the request to the handler.
2. `CheckRequest.Blocks` yields the blocks. It sends `NextBatch` when
   the batch has `more` set. A block larger than `BatchBytes` travels
   alone. The session retains delivered block IDs to validate findings.
3. The example uses `sdk.SourceRuns` or `sdk.TargetRuns`. It skips
   absent targets. `sdk.TextRuns` visits text inside plural and select
   branches. `TextRun.Range` records the branch path, run index and
   half-open rune range.
4. `Context.Report` buffers findings and sends them in groups with
   `EmitFindings`. The session checks the IDs, locales and cumulative
   count and byte limits. `Module.Check` calls `OnFinding` for each
   accepted finding or collects the results when the callback is nil.
5. `SetOutput` carries the final response. A response with an error
   yields `function.ErrFunction`. Returning from the export without
   a response yields `function.ErrNoResponse`. Check the returned error
   before using the results. When an `Invocation` is available, inspect
   its `Log` and `LogTruncated` fields for diagnostics.

`Context.Logf` and `Context.Warnf` send one `Log` call per line. The
runtime keeps up to `Limits.MaxLogBytes` of log. When a line does not
fit, the session answers it with the reply error `log full`
(`protocol.ErrLogFull`), and the SDK drops later lines without a host
call. A guest that keeps logging therefore does not spend its host
call budget on lines the log would drop.

## Move binary data {#move-binary-data}

`core/function/protocol/blobs.go` keeps the bytes behind a `BlobStore`
interface. A session grants read access to the named inputs. The guest
can create a blob, append chunks and close it. Closing commits the blob
and switches its handle from writable to readable. `EmitBlob` associates
a readable handle with a name in `Invocation.Session.Emitted`.

A session without a store refuses blob operations. An unreadable handle
produces a reply error that the guest can handle. Exceeding the blob
budget ends the invocation.
