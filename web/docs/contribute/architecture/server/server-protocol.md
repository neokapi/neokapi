---
id: server-protocol
sidebar_position: 1
title: "Server protocol"
description: "Architecture decision: the server contract that lets a project run the update loop, review and deliver on a server. The contract is the Apache code in core/venue and host/venue. It covers the kapi.yaml binding, the server plugin routes, the HTTP wire, sign-in, and how a client detects what a server supports."
keywords: [server protocol, remote, core/venue, host/venue, server plugin, sign-in, device authorization, PKCE, refresh token, claim token, workspace, project, error envelope, architecture decision, neokapi]
---

import { SwimlaneDiagram } from "@neokapi/docs-shared";

# Server protocol

## Summary {#summary}

A **remote server** is a server that a project's `kapi.yaml` connects to. The
server stores the project's content for each stream and runs the update
loop on the team's shared keys. It also stores reviewers' decisions and can
publish the project's translations for builds to read. kapi can process the
same project on one machine without a server. A server adds the shared state a
team needs.

This series describes the server as a contract. The contract covers the
requests kapi sends, the responses it expects, and the guarantees on each
side. The contract is defined by the Apache code that implements it:
`core/venue` (the shared types and hashes), `host/venue/client` (the HTTP
client), `host/venue/auth` (sign-in), `host/venue/bundle` (the delivery format)
and the related packages. Any server that responds to that code as this series
describes works with kapi. The series does not describe any particular server.

## Context {#context}

kapi reads files into blocks, writes translations back through format writers,
checks content against the project's context, and records decisions in the
project's own record ([Block state and the decision record](../context/block-state-and-decisions.md)).
None of that needs a server. A team needs three things a single checkout
cannot provide:

- one copy of the content and its decisions, shared by every checkout and
  reviewer;
- a loop that runs on shared keys and shared content memory when no laptop is
  open;
- a location where a build can fetch the current translations.

The server does these three jobs, and kapi does the rest. The split must be
exact, because both sides evaluate the same content. Suppose a server resolved
governance differently from a checkout, or graded a decision against a
different revision of the source. A reviewer and a build would then get
different results.

## Decision {#decision}

### Plugin and wire contracts {#two-contracts}

A **server plugin** handles project transfers and server runs. The native
CLI and desktop also include an HTTP client for context sync. The same
project URL identifies the server in both cases.

<SwimlaneDiagram
  actors={[
    { label: "kapi", sub: "checkout", role: "io" },
    { label: "Server plugin", sub: "subprocess", role: "tool" },
    { label: "Server", sub: "workspace project", role: "translate" },
  ]}
  messages={[
    { from: 0, to: 2, label: "Sync context", detail: "Read and write context objects" },
    { from: 0, to: 1, label: "Push content", detail: "Source connector" },
    { from: 1, to: 2, label: "Upload changes", detail: "Commit the push" },
  ]}
  caption="Two independent requests from a connected checkout. Context sync calls the server directly. A content push goes through the plugin."
/>

- **Share context.** A checkout can exchange recorded operations with a
  workspace project through the server's context object routes. The client
  uses a stored sign-in or a token from the environment. It can sync
  without starting the plugin. See [the remote layout](../../implementation/context/workspace-storage.md#sharing-through-a-remote).
- **Transfer content.** kapi discovers a plugin from its manifest. The
  source connector serves `push` and `pull`. The plugin contributes
  `server-up` for [the update loop on the server](server-convergence.md).
  These three exchange the project's context with the content, and report it
  as one `connector.ContextExchange`, with the decisions the server left to a
  reviewer, the terms outside the region the sender manages, what took effect
  because nobody but the sender may approve it, and the changes a pull found
  waiting for approval
  ([Push and pull](push-and-pull.md#shared-context)).
  It also supplies the server information shown by `status` and `ls`.
- **Plugin features.** A request field an older plugin would ignore, and
  whose omission would change what the route writes, is sent only to a
  plugin whose health response lists the feature. Otherwise kapi rejects the
  command, before the route runs. A preview push (`push.preview.origin`)
  and a pull limited to some collections (`pull.collections`) work this way.

The [HTTP contract](../../implementation/server/server-wire.md) lets another
server work with these clients. A custom plugin can adapt the
[plugin routes](../engine/plugin-system.md#the-venue-extension) to another
protocol. Direct clients still need the HTTP routes they call. In
particular, replacing a source connector leaves the context sync protocol
unchanged.

### Responsibilities of kapi and the server {#the-boundary}

| kapi (the checkout) | The server |
| --- | --- |
| Reads and writes the project's files; the writer is responsible for format fidelity | Stores each stream's blocks, translations and assets |
| `kapi.yaml` is authoritative for structure and governance | Stores the governance a push contains and resolves it the same way a checkout does ([the context store and graph](../context/context-store-and-graph.md#hosted-venue-governance)) |
| Scans files and declares the items it read | Assigns each item its identity and keeps it across renames |
| Sends the translations in its files ([Push, pull and the sync tree](push-and-pull.md#translations-in-files)) | Names the blocks it has no translation of, and takes translations for those, and [corrections](push-and-pull.md#corrections) in place of a translation that nobody changed or approved there |
| Gates every translation it writes ([Push, pull and the sync tree](push-and-pull.md#the-pull-gate)) | Drafts, recycles and checks on its own keys ([The update loop on the server](server-convergence.md)) |
| Records decisions in the workspace log | Is authoritative for the verdicts it accepts ([Block state and the decision record](../context/block-state-and-decisions.md#a-venue-is-authoritative-for-what-it-accepts)) |
| Falls back to the last known translations, then to source | Publishes delivery bundles ([Content delivery](content-delivery.md)) |

Two rules follow from the split:

- A server never edits `kapi.yaml`. When a reviewer approves a change on the
  server, the change reaches `kapi.yaml` as a proposal. A pull applies the
  proposal or reports a conflict.
- A checkout never makes an approval for the server. A push contains the
  checkout's decisions, and the server accepts or rejects each one.

### Project manifest binding {#the-recipe-binding}

The `server:` block in `kapi.yaml` connects the checkout to a project.
[The project model](../context/project-model.md#converging-somewhere-else)
distinguishes the context backend from the server where runs happen. The
server binding has two fields.

- `url:` the project's compound URL. `<server>/<workspace>/<project>`
  identifies a project in a workspace. `<server>/projects/<project>` identifies
  a project that is not in a workspace yet.
- `converge:` `on-push` (the default) or `manual`. With `on-push`, the server
  starts a run when a push stores content. With `manual`, a push transfers
  content without starting a run. In either mode a client can request a run
  and the server can [resume work on hold](server-convergence.md#a-run).

The extension also has a `stream:` field, the stream a checkout syncs with
([Streams and previews](streams-and-previews.md#choosing-a-stream)). A `kapi.yaml`
without a server block is a local project, regardless of the environment. An
environment variable can redirect a connected project manifest to another server for
development. An environment variable never connects a local project manifest.

### Workspaces and projects {#workspaces-and-projects}

A **workspace** groups projects, members, and the terms and voice profiles
they share. It has a stable id and a slug. Routes use the slug. Anything that
must stay valid after a rename, such as a delivery prefix, uses the id.

If `kapi.yaml` has an `id:`, the server uses it as the **project** id. The
project then has the same id locally and on the server. A signed-in checkout
can reconnect to an existing project it can access in the workspace.
Anonymous creation with an id already in use fails.
The project also has a **context key**, the key its context log is recorded
under. A checkout that connects takes the server's key, so the checkout and the
server continue one log ([the project model](../context/project-model.md#project-identity)).

A project can start without a workspace. Creating such a project needs no
sign-in. The server returns a **claim token** that authorizes content sync for
that one project. A signed-in person can use the token to move the project
into their own workspace. Until then, a push contains no terms. The context object routes
require a workspace, so direct context sync also waits until the claim.

A **claim** ends in one of three ways:

- The project is in the person's workspace with everything a project created
  there has, and the token is spent.
- The claim is rejected. The token was spent, has expired or was never issued,
  the project was deleted, or somebody else has claimed it. A second attempt has
  the same result.
- The claim did not finish, and the response shows that it can be tried again.
  The token still claims the project, and a second attempt by the same person
  finishes what the first began.

From the moment the project is in a workspace, the token opens nothing. It reads
and pushes nothing, and an open connection with it ends. The one request that still
takes it is the claim of the person whose workspace the project is in. A client
keeps its claim token until the server has confirmed the claim.

The server controls read access to a project. The contract fixes two rules. A
published bundle is public and contains no personal names
([Content delivery](content-delivery.md#no-identities)). Every other read
requires a sign-in, an API token or the project's claim token.

### Sign-in {#signing-in}

A server issues **bearer access tokens** and **refresh tokens** through a small
OAuth 2.0 surface. kapi signs in one of two ways:

- **In a browser.** kapi opens the server's sign-in page with an authorization
  code request protected by PKCE (S256) and a loopback redirect to this
  machine, then redeems the code for tokens.
- **With a device code** (RFC 8628), over SSH, in CI, or on request. The
  person enters a short code on any device while kapi polls.

kapi stores the tokens in the operating system's keychain. A kapi with a
configuration directory of its own has a sign-in of its own
([the kapi CLI](../surfaces/kapi-cli.md)). In CI, kapi reads
the token from the environment instead, together with a server URL from the
environment.

A server **rotates** the refresh token on every refresh. It may revoke the
whole sign-in when a used refresh token is presented again. kapi handles this
rule as follows. When several requests find an expired access token at the same
time, one refresh runs for all of them. Before refreshing, kapi reads the
keychain again, because another process may have refreshed first. When a
request receives 401, kapi refreshes and sends the request once more. If the
refresh fails, kapi prompts the person to sign in again.

An **API token** belongs to a workspace and acts for the member who created it.
Work done with a **tool token** is recorded as the named tool's work. A push
made with either kind of token contains content and no approvals. An approval
requires a person's own sign-in
([Push, pull and the sync tree](push-and-pull.md#verdicts)).

kapi rejects a redirect to another host while it has a token for the current
host. A sign-in for one server therefore never reaches another.

### Capability detection {#capabilities}

There is no capabilities document. A server reports what it supports in the
responses where it matters, and kapi reads each one at the call that needs it:

- The push negotiation lists the **parts** the server accepts in addition to
  content, and the **transport** for uploads ([Push, pull and the sync tree](push-and-pull.md#the-push)).
  kapi rejects a push that contains an unlisted part before it sends
  anything.
- A response that can include the freshness ref indicates whether it does. An
  absent ref and an empty ref mean different things. An absent ref provides no
  information. An empty ref means the server's governance is empty.
- When a push requests which blocks have no translation, the tree repeats the
  languages it covers. kapi sends no translations into a language that is not in
  that list.
- A route the server does not have returns **404 or 405**. kapi treats this as
  a server older than the route. It then uses an older route (one object at a
  time instead of a batch read, a scope in the query instead of the body), or
  reports the missing route.
- An echo detects a response with a different meaning than the request. A pull
  at a release tag must include the tag in its response. Otherwise kapi
  rejects the page, so it never writes live translations as pinned ones.

A server that adds a route or a field therefore needs no version negotiation.
A server without a route or field must return 404 or 405 for it.

### Errors {#errors}

A rejection is a non-2xx status with a JSON body. The body contains a stable
machine code (`error`, or `code` on the context object routes), an actionable
sentence for a person (`message`), and a request reference (`reference`) the
person can quote. kapi prints the sentence and the reference.

A 4xx is permanent, so sending the same request again cannot succeed. The
exceptions are 408 and 429, which are transient, and 401, which triggers one
refresh. A 409 with `governance_moved` identifies the governance component that
changed. kapi turns it into one instruction (pull, then push again)
([Freshness and the composite ref](../context/freshness.md#compare-and-swap-per-component)).
A 409 with `both_changed` means that another member changed a field that the
push changes too. kapi reads the context once more and shows both versions
([Terms](../context/terms.md#changed-in-two-places)). A 503
with `Retry-After` means that the server or a dependency such as the AI provider
is temporarily unavailable, and that the same request may work a moment later.
A 502, 503 or 504 from a gateway means that the server is away. kapi repeats a
request in these two cases when a second one has the same effect
([a short absence of the server](push-and-pull.md#short-absence)). It does not
repeat a request after a 503 of the server itself without `Retry-After`, such as
one about a part the server runs without. The codes kapi branches on are listed in the
[wire note](../../implementation/server/server-wire.md#errors).

A server that cannot read what a request depends on must return a 5xx. With a
403, a 404 or a 409, the server would report something about the request that it
has not checked, and kapi would stop, or treat the server as older. The cause
stays in the server's log under the reference, and `message` contains no text of a
database or of another service.

## Consequences {#consequences}

- A team can run its own server. The contract is the Apache client code, and
  the series and its notes describe it field by field.
- kapi works offline with a connected project. A build step waits for the
  server for a limited time, and a pull that cannot reach it falls back
  ([Push, pull and the sync tree](push-and-pull.md#pull-levels)).
- A new server capability ships without a protocol version. Older clients
  ignore fields they do not read. Newer clients fall back on 404 and 405.
- The server and the checkout resolve governance with the same framework code,
  so a check on either side gives the same result for the same `kapi.yaml`.

## Related {#related}

- [Push, pull and the sync tree](push-and-pull.md)
- [Streams and previews](streams-and-previews.md)
- [The update loop on the server](server-convergence.md)
- [Content delivery](content-delivery.md)
- [The plugin system](../engine/plugin-system.md): the server
  extension and the source-connector routes.
- [The project model](../context/project-model.md): project
  identity and the `kapi.yaml` binding.
- [The kapi CLI](../surfaces/kapi-cli.md): the credential store and
  exit codes.

## Implementation notes {#implementation-notes}

- [The server protocol wire](../../implementation/server/server-wire.md#base): prefixes, authorization, sign-in, projects and workspaces, errors and the fallbacks an older server triggers.
