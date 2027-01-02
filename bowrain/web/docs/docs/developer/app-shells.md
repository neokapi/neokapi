---
title: One app, two shells
sidebar_position: 15
description: The browser app and the desktop app are one application. The surfaces and the route tree are shared packages; each shell adds what its host provides.
---

# One app, two shells

The browser app and the desktop app are one application. The surfaces and the
route tree live in two shared packages. Each shell mounts them over its own
API transport and host adapter, and adds the screens its host needs.

## What the shells share {#what-the-shells-share}

| Package | Path | Contains |
| --- | --- | --- |
| `@neokapi/ui` | `bowrain/packages/ui` | The surfaces: the app shell (the places, their tabs, the project picker and the top bar), the project languages and the feed of Home, the document page and the editor, the review surfaces, the context hub and explorer, the content memory and terms explorers, automations, connectors, streams, members and settings panels, and the `RestApiAdapter`. |
| `@neokapi/bowrain-app` | `bowrain/packages/app` | `BowrainApp` and the router: the routes of the four places and Settings, the flows editor under a project's automations, the account pages (login, join, claim, welcome, device verification, email confirmation) and the pricing page. |

A shell gives `BowrainApp` two things: an `ApiAdapter`, which sends every
request to the server, and a `PlatformAdapter`
(`bowrain/packages/app/src/platform.tsx`), which provides what a route needs
from its host. A route never imports shell code. Where the shells differ, the
route reads `platform.kind` or feature-detects an optional adapter member.

On a server with [terms of service](/server/configuration#terms-of-service), the
shared app shows them in place of a workspace until the person has accepted them
(`bowrain/packages/app/src/terms.tsx`). The welcome page has them beside its
button. The phone app has no such step.

## What the web shell adds {#what-the-web-shell-adds}

The web shell is `bowrain/apps/web`. It mounts the shared app over the
`RestApiAdapter` with cookie sessions and browser history.

- Sign-in on the page `/signin`, or on the identity provider's own page if the
  server has no [sign-in page](/developer/workspace-access#sign-in-page). An
  expired session redirects to `/api/v1/auth/login`, which leads to either of
  them. The join, claim, device and GitHub setup pages handle the round-trip
  themselves.
- Links to a place in a document. The words in such a link are content, so
  the page takes them out of its address before it starts error reporting or
  analytics, and keeps them in the tab across sign-in
  (`bowrain/packages/app/src/passage-link.ts`).
- The account pages and the pricing page, reached by their URLs.
- Live updates over a same-origin event stream.
- The **Open in Bowrain Desktop** banner on a project and on a document, which
  opens the same page in the desktop app through a `bowrain:` link.
- Error reporting and [usage data](/server/security-and-privacy#analytics) for
  the hosted service. The shared app starts and stops usage data with the
  account's answer; each shell supplies the client
  (`bowrain/packages/app/src/usage-data.tsx`). The shared app passes on the id
  of an account and of a workspace, and no name or email address
  (`bowrain/packages/app/src/platform.tsx`). An event contains the pattern of a
  page in place of its address (`bowrain/packages/app/src/page-pattern.ts`).

## What the desktop shell adds {#what-the-desktop-shell-adds}

The desktop shell is `bowrain/apps/bowrain`. A Wails app hosts the same route
tree in a webview over hash history, with a Go backend that manages the server
connection. The backend has no local store: every request goes to the chosen
server through the same REST API the web app uses, by way of a proxy that adds
the Bearer token from the OS keychain. Uploads behave as in the browser.

- A connection gate before the app mounts: the **ServerConnect** screen signs
  in with PKCE against the server you enter, through the browser and a
  `bowrain://auth/callback` redirect, and the **OfflineLaunch** screen retries
  when that server cannot be reached and offers to switch servers.
- Workspace selection, and a watcher that relays the server's change events
  and presence to the page.
- A connection indicator with a retry when the server drops mid-session. The
  backend reconnects on its own.
- A close guard: closing the window or quitting waits while the page still has
  saves on their way to the server.
- Links from the operating system. A `bowrain:` link is the address of a page
  with that prefix, and opens the same page in the app. The app opens it only on
  the server you are signed in to. For another server it shows a prompt first,
  and sends that server nothing until you confirm.
- Native menus and the in-app updater.
- A flow that needs a browser origin, such as registering a passkey, paying
  for a plan or deleting the account, opens the same page of the web app in the
  browser.

## How the documentation treats them {#how-the-documentation-treats-them}

The [user documentation](/finding-your-way) describes one application. A
surface both shells share is documented and recorded once, and the page does
not state which shell it was recorded in. [The desktop app](/server/desktop-app)
documents what the desktop shell adds, as additions to the same application.

## Clients with separate interfaces {#other-clients}

The phone app has its own review screens and reads the same server
decisions. It deletes an account on the page of the web app too, and afterwards asks
the server whether the account still exists (`isAccountDeleted` in
`@neokapi/bowrain-client`). It is the client that keeps a context card approving a change
that waits for review: it shows the card's difference and sends back the
approval from the card (`ContextCard.approval` in `@neokapi/bowrain-client`).
When the server records an approval as a self-review, it returns the op code
`self_reviewed`, and the app files the card as decided while it waits for
another member. A reject returns `waiting` when the member may not withdraw a
teammate's change to the rule. The reject is then a suggestion, and the app
shows whose change a reviewer still decides
(`ContextDecisionResult.proposed_by`). A card for a suggested term rule shows the
other forms of its words, which the app reads with the effect of the rule
(`ruleConsequence`). A keep sends back the forms that the card showed
(`ContextDecision.word_forms`), and the server adds only those. An app from before
this field keeps the word alone. A checkout sends content and
retrieves results through the kapi plugin. The public activity dashboard and operator console have
separate API clients. None of these clients mounts the shared browser
and desktop application.

The phone app reads the link to a place in a document
(`bowrain/mobile/src/lib/exploreLink.ts`). It opens the document at the block and
in the language given in the link, on the `main` stream only.

It reads a document as
[passages](https://neokapi.github.io/next/contribute/architecture/surfaces/passages),
from the route the web application reads. The two draw a document with components of
their own, and share the modules that determine where each block, mark and table cell
is. A review card shows where its text is, from the `place` the server sends.

## Implementation pages {#implementation-pages}

- [Client adapters and review sessions](/developer/clients)
- [Local development](/developer/local-development): running the web shell and the server on your machine
