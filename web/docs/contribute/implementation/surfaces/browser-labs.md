---
id: browser-labs
sidebar_position: 12
title: "Browser labs and the learning player"
description: "How the docs site connects an explorer or lesson to the browser engine, prepares a sample and checks what a chapter does."
keywords: [labs, browser, learning, fixtures, sandbox, WebAssembly, implementation note]
architecture:
  - ../../architecture/surfaces/kapi-cli.md
  - ../../architecture/assurance/testing-and-documentation.md
---

# Browser labs and the learning player

Implements [the kapi CLI](../../architecture/surfaces/kapi-cli.md) and [testing and documentation](../../architecture/assurance/testing-and-documentation.md).

## Pick the right example {#example}

Suppose you want to show why a check flagged a product name. If the reader
needs to change a name and inspect the findings, use an explorer. If the
reader needs to keep a rule and see its effect in the next chapter, use a
learning lab. A short command with a prepared input can use a runnable
snippet.

| What the reader does | Start here | What controls the result |
| --- | --- | --- |
| Runs a snippet or opens a terminal | `packages/kapi-playground/src/` | The command, current directory and files in the browser workspace |
| Inspects a file or builds a flow | `packages/kapi-lab/src/` | The explorer's inputs and the operations it calls on the runtime |
| Follows a lesson | `packages/kapi-learn/src/` | The curriculum, sample project, current chapter and session state |

## From a page to the engine {#runtime}

The site resolves the URLs for `wasm_exec.js` and `kapi-cli.wasm` in
`web/src/components/KapiPlayground/config.ts`. A configured CDN with a
published version serves the matching engine. Local builds and previews
without a published version use paths under the site base URL.

The front page opens a visitor's file in an engine of its own
(`web/src/components/open-file/pageEngine.ts`). It runs in memory and stops
when the visitor leaves the page, so the file is never in the browser's
storage. `web/scripts/assert-opened-file-stays.mjs` checks this on a
production build, and CI runs it for every pull request that builds the site.
The labs and the playground share the engine described here.

The front page also shows a finding's replacement, with the changed file as a
download. `inspectAnnotated` with `fix: true` gives the finding a change
operation, and the page gives it back to `apply`. The engine gives none for a
file that changes when kapi only reads it and writes it back, such as a Word
file with tracked changes. Before the page shows an operation, it makes it in a
copy and reads the copy back (`web/src/components/open-file/fixes.ts`). It
leaves out one that reads back as anything other than what the engine reported.

The pictures of an Office file are on the page too. `inspectAnnotated` with
`pictures: true` returns where each one stands, and `picture` reads one out of
the file when a visitor comes near it
(`web/src/components/open-file/pictures.ts`). Pictures requested together are
read with the file handed to the engine once. The page shows each through a
`blob:` address of its own, keeps it until the file is closed, and requests
nothing. A picture that the file only links to stays a frame.

The playground supplies the configuration to its consumers. Its plugin
manager in `src/plugins.ts` shares boot progress and calls `bootKapiRuntime`.
The playground wrapper in `src/runtime.ts` adds a PDF bridge. It fetches
the PDF engine on demand. The lower-level `@neokapi/engine` package runs
Go, manages storage and exposes typed calls. See [the engine ABI](wasm-engine-abi.md)
for the Worker, bridge calls and browser command gaps.

The site supplies a workspace key derived from its base URL. The stable
site, the next release and pull request previews can share an origin
without opening each other's workspace. Check `runtime.storage` before
assuming data will survive a reload. For example, when another tab holds
the workspace the default behavior is to run in memory.

## Run an explorer {#explorer}

`web/src/components/Lab/index.tsx` loads interactive components on the
client. In `packages/kapi-lab/src/useLabRuntime.ts`, the hook connects
the explorer to the shared plugin manager. It can inspect a document,
read or apply a change, and run a flow with a trace. Captured command
output has terminal color codes removed so a component can parse JSON.
The interactive terminal retains the colors.

An explorer can also appear inside a lesson. The host resolves the stage
in `web/src/components/Learn/stages.tsx`. The player selects the chapter
and loads the assets it requests through `player/useExplorerSession.ts`
in the learning package.

## Run a command lesson {#lesson}

`packages/kapi-learn/src/player/useLabSession.ts` manages a command
lesson. The transcript and file pane reflect one session.

1. The player boots the engine and requests a reset of `/learn`. Two
   labs using the same `kapi.yaml` name can share project context even if
   their directories differ. Resetting the learning tree clears that
   state. If reset fails the player logs a warning and continues, so
   earlier decisions can still affect the result.
2. The player writes the seed files into the lab directory and changes
   the working directory. `samples.gen.ts` carries the generated project
   samples. File comparisons start from the seeded content.
3. Chapter commands and typed commands go through `runLine`,
   exported by `src/shell/index.ts`. Moving back shows an earlier
   chapter without undoing commands. A jump ahead runs missing chapters
   in order. In the tour layout the reader can view a chapter before
   running it.
4. Reset starts from the seed again. Use it to repeat a change from the
   original project state.

## Check an example {#verification}

From the repository root, run the check that covers what changed.

| Check | Evidence |
| --- | --- |
| `make learn-gen-check` | The generated module matches the current project samples. Run `make learn-gen` after an intentional sample change. |
| `make learn-verify` | The verifier runs command chapters through the learning shell against the WebAssembly build and compares exit codes and expected output. |
| `make docs-verify-snippets` | The snippet harness runs non-editable commands and walkthrough smoke contracts. Editable templates are outside its exit-code assertions. |

These checks do not exercise React interactions or confirm that a browser
kept a project after a reload. The docs verification workflow also runs
`scripts/wasm-persist/run.ts` in Chromium. For an explorer change, open
the relevant stage in the site and exercise its controls.
