---
title: Client adapters and review sessions
description: How web, desktop, mobile and checkout clients reach the same Bowrain project.
---

# Client adapters and review sessions

Architecture: [One app, two shells](/developer/app-shells).

## Browser and desktop {#shared-app}

In `bowrain/packages/app/src/platform.tsx`, `PlatformAdapter` defines
what the host supplies to a shared route. `ApiAdapter` in
`bowrain/packages/ui/src/api/adapter.ts` defines the operations a page
can ask the server to perform. Keep host-specific work behind the first
interface and server operations behind the second.

Follow a request through `bowrain/packages/ui/src/api/rest-adapter.ts`.
The browser mounts the app from `bowrain/apps/web/src/main.tsx`. In
Bowrain Desktop, `bowrain/apps/bowrain/backend/proxy.go` forwards requests
to the chosen server. `connection.go` owns the connection and `watcher.go`
relays updates. The separate kapi-desktop application can open local
projects through the framework host.

## Phone {#phone}

The mobile app has its own routes under `bowrain/mobile/src/app`.
`packages/bowrain-client/src` supplies the client and types it uses for
plans, terms and activity. It does not mount the browser's route tree.

`bowrain/mobile/src/lib/contextDeck.ts` starts with the cards in server
order. A decision removes a card locally. Putting one off moves it to the
end. After a lost response the client can use the activity feed to
distinguish an earlier successful attempt, someone else's decision or a
card that simply disappeared. The server owns the set of valid actions.
See [Review plans, decks and decisions](/developer/review).

## Checkout and automation {#checkout}

The `kapi-bowrain` plugin adds a connection step to the framework's
`init` command. `bowrain/plugin/cmd/kapi-bowrain/manifest.json` declares
`server` as the flag that activates it. `commands/init_connect.go` connects
the recipe. `host/venue/source` implements the checkout side of
[content exchange](/developer/connectors#connector-interfaces).
A checkout can hold local files, working state and a copy of project
context. Sharing a server URL does not give the web app access to those
files.

## Other clients {#other-clients}

`bowrain/apps/ctrl/src/api.ts` serves the operator console.
`bowrain/apps/pulse/src/api.ts` reads the public activity API.
Neither is a workspace route in the shared application. For remote tools
and conversational requests, see [Agent and tool requests](/developer/execution#agents).
