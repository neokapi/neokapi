---
id: the-server-venue
sidebar_position: 1
title: "The server venue"
description: "Architecture decision: what a server owes kapi so a project can converge, review and deliver there. The contract is the Apache code in core/venue and host/venue: the recipe binding, the venue plugin routes, the HTTP wire, sign-in, and how a client finds out what a server supports."
keywords: [server venue, venue, core/venue, host/venue, venue plugin, sign-in, device authorization, PKCE, refresh token, claim token, workspace, project, error envelope, architecture decision, neokapi]
---

import { PipelineDiagram } from "@neokapi/docs-shared";

# The server venue

## Summary {#summary}

A **server venue** is a server a project's recipe connects to. It holds the
project's content for each stream, runs the convergence loop on keys the team
shares, keeps the record of what reviewers decided, and can publish the
project's translations for builds to read. kapi works the same project on one
machine without a server. A server adds the shared state a team needs.

This series describes the server as a contract: what kapi sends, what it
expects back, and what each side promises. The contract is the Apache code
that speaks it: `core/venue` (the shared types and hashes), `host/venue/client`
(the HTTP client), `host/venue/auth` (sign-in), `host/venue/bundle` (the
delivery format) and the packages beside them. Any server that answers that
code as this series describes works with kapi. The series names no particular
server.

## Context {#context}

kapi reads files into blocks, writes translations back through format writers,
checks content against the project's context, and records decisions in the
project's own record ([Block state and the decision record](../context/block-state-and-decisions.md)).
None of that needs a server. A team needs three things a single checkout
cannot give it: one copy of the content and its decisions that every checkout
and reviewer sees, a loop that runs on shared keys and shared content memory
while nobody's laptop is open, and a place a build can fetch the current
translations from.

The server takes those three jobs and leaves the rest with kapi. The split has
to be exact, because both sides judge the same content: a server that resolved
governance differently from a checkout, or graded a decision against a
different revision of the source, would give a reviewer one answer and a build
another.

## Decision {#decision}

### Two contracts: the plugin and the wire {#two-contracts}

<PipelineDiagram
  channelLabel=""
  stages={[
    { label: "kapi", sub: "push · pull · up", role: "io" },
    { label: "venue plugin", sub: "routes + server-up", note: "host/venue/client", role: "tool" },
    { label: "server", sub: "HTTP /api/v1", note: "streams · loop · review", role: "translate" },
    { label: "delivery host", sub: "bundles over HTTPS", role: "io" },
  ]}
  caption="kapi reaches a server through a venue plugin. The plugin speaks the HTTP wire; a build can also read published bundles without the server."
/>

kapi links no server client. A **venue plugin** supplies the server half
([the plugin system](../engine/plugin-system.md#the-venue-extension)). It registers a
recipe extension marked as the venue, serves the source-connector routes
(`push`, `pull`, `status`, `ls`) and the hidden `server-up` route that runs
`kapi up` on the server ([Convergence on the server](server-convergence.md)). The plugin talks
to the server over HTTP with JSON bodies, through `host/venue/client`.

So a server can be reached two ways:

- **Speak the wire.** A server that answers the routes in
  [The server venue wire](../../implementation/server/server-wire.md)
  works with the existing venue client and plugin, both Apache-2.0.
- **Bring a plugin.** A server with a different wire ships its own plugin
  that serves the same routes and returns the same results
  (`core/venue/connector`). kapi sees no difference.

Either way the semantics in this series hold: what a push may delete, what a
pull may write, what a refused approval leaves behind.

### What stays with kapi and what the server owns {#the-boundary}

| kapi (the checkout) | The server |
| --- | --- |
| Reads and writes the project's files; format fidelity is the writer's | Holds each stream's blocks, translations and assets |
| The recipe is authoritative for structure and governance | Holds the governance a push carries and resolves it as a checkout does ([the context store and graph](../context/context-store-and-graph.md#hosted-venue-governance)) |
| Scans files and declares what it read | Assigns each item its identity and keeps it across renames |
| Gates every translation it writes ([Push, pull and the sync tree](push-and-pull.md#the-pull-gate)) | Drafts, recycles and checks on its own keys ([Convergence on the server](server-convergence.md)) |
| Keeps the project's decision record in git | Is authoritative for the verdicts it accepts ([Block state and the decision record](../context/block-state-and-decisions.md#a-venue-is-authoritative-for-what-it-accepts)) |
| Falls back to the last known translations, then to source | Publishes delivery bundles ([Content delivery](content-delivery.md)) |

Two rules follow from the split. A server never edits the recipe: a change a
reviewer approves on the server reaches the recipe as a proposal a pull applies
or reports. And a checkout never decides an approval on the server's behalf: a
push carries the checkout's decisions, and the server settles each one.

### The recipe binding {#the-recipe-binding}

A project connects to a server through the recipe extension the venue plugin
registers. The framework reads two fields from it and nothing else
([the project model](../context/project-model.md#converging-somewhere-else)):

- `url:` the project's compound URL. `<server>/<workspace>/<project>` names a
  project in a workspace; `<server>/projects/<project>` names a project that is
  in no workspace yet.
- `converge:` `on-push` (the default) or `manual`. With `on-push` the server
  starts a run whenever a push lands content. With `manual` it starts one only
  when asked. A push moves content either way.

The extension also carries `stream:`, the stream a checkout syncs with
([Streams and previews](streams-and-previews.md#choosing-a-stream)). A recipe with no
venue block is a local project, whatever the environment says. An environment
variable may redirect a connected recipe to another server for development; it
never connects one.

### Workspaces and projects {#workspaces-and-projects}

A **workspace** groups projects, members and the terms and voice profiles they
share. It has a stable id and a slug; routes name it by slug, and anything that
must survive a rename (a delivery prefix) uses the id.

A **project** keeps its recipe's `id:` on the server when the recipe has one,
so the project has one name locally and on the server, and a second checkout
that connects with the same id is answered with the existing project. The
project also has a **context key**, the key its context log is recorded under.
A checkout that connects adopts the server's key, so the checkout and the
server continue one log ([the project model](../context/project-model.md#project-identity)).

A project may start with no workspace. Creating one needs no sign-in, and the
server answers with a **claim token** that authorizes sync for that one
project. A signed-in person later claims it into a workspace with the token.
Until then the workspace's shared terms are out of the project's reach, and a
push carries no terms.

Who may read a project is the server's to decide. Two facts are fixed by the
contract: a published bundle is public and names no person
([Content delivery](content-delivery.md#no-identities)), and every other read needs a
sign-in, an API token or the project's claim token.

### Signing in {#signing-in}

A server issues **bearer access tokens** and **refresh tokens** through a small
OAuth 2.0 surface. kapi signs in one of two ways:

- **In a browser.** kapi opens the server's sign-in page with an authorization
  code request protected by PKCE (S256) and a loopback redirect to this
  machine, then redeems the code for tokens.
- **With a device code** (RFC 8628), over SSH, in CI, or on request. The
  person enters a short code on any device while kapi polls.

kapi keeps the tokens in the operating system's keychain. In CI a token comes
from the environment instead, and that token pairs with a server URL from the
environment.

A server **rotates** the refresh token on every refresh and may revoke the
whole sign-in when a used refresh token is presented again. kapi is written for
that rule. When several requests meet an expired access token at once, one
refresh runs for all of them, and before refreshing kapi rereads the keychain,
since another process may have refreshed first. A request answered 401 is
refreshed and sent once more; a failed refresh asks the person to sign in again.

An **API token** belongs to a workspace and stands for the member who minted
it. A **tool token** records work done with it as the named tool's. A push made
with either kind carries content and no approvals: an approval needs a person's
own sign-in ([Push, pull and the sync tree](push-and-pull.md#verdicts)).

kapi refuses a redirect to another host while it holds a token for this one, so
a sign-in for one server never reaches another.

### Finding out what a server supports {#capabilities}

There is no capabilities document. A server states what it supports where the
answer matters, and kapi reads each answer at the call that needs it:

- The push negotiation names the **parts** the server applies beside content
  and the **transport** its uploads take ([Push, pull and the sync tree](push-and-pull.md#the-push)).
  A push that carries a part the server does not name is refused before
  anything is sent.
- A response that can carry the freshness ref says whether it does. An absent
  ref and an empty ref are different answers: the first says nothing, the
  second says the server's governance is empty.
- A route the server does not have answers **404 or 405**. kapi reads that as a
  server older than the route, and either uses an older route (one object at a
  time instead of a batch read, a scope in the query instead of the body) or
  reports what the server lacks.
- A request the server answers with a different meaning than asked is caught
  by an echo: a pull at a release tag must name the tag in its answer, or kapi
  refuses the page rather than write live translations as pinned ones.

A server that adds a route or a field therefore needs no version negotiation.
A server that lacks one must answer 404 or 405 for it.

### Errors {#errors}

A refusal is a non-2xx status with a JSON body. The body carries a stable
machine code (`error`, or `code` on the context object routes), a sentence a
person can act on (`message`) and a request reference (`reference`) the person
can quote. kapi prints the sentence and the reference.

A 4xx is permanent: sending the same request again cannot succeed. The
exceptions are 408 and 429, which are transient, and 401, which triggers one
refresh. A 409 with `governance_moved` names the governance component that
moved; kapi turns it into one instruction (pull, then push again)
([Freshness and the composite ref](../context/freshness.md#compare-and-swap-per-component)). A 503
with `Retry-After` says a dependency such as the AI provider is unavailable for
now. The codes kapi branches on are listed in the
[wire note](../../implementation/server/server-wire.md#errors).

## Consequences {#consequences}

- A team can run its own server. The contract is the Apache client code, and
  the series and its notes describe it field by field.
- kapi works offline against a connected project: nothing in a build waits on
  the server, and a pull that cannot reach it falls back
  ([Push, pull and the sync tree](push-and-pull.md#pull-levels)).
- A new server capability ships without a protocol version. Older clients
  ignore fields they do not read; newer clients fall back on 404 and 405.
- The server and the checkout resolve governance with the same framework code,
  so a check on either side reaches the same verdict for the same recipe.

## Related {#related}

- [Push, pull and the sync tree](push-and-pull.md)
- [Streams and previews](streams-and-previews.md)
- [Convergence on the server](server-convergence.md)
- [Content delivery](content-delivery.md)
- [The plugin system](../engine/plugin-system.md): the venue
  extension and the source-connector routes.
- [The project model](../context/project-model.md): project
  identity and the recipe binding.
- [The kapi CLI](../surfaces/kapi-cli.md): the credential store and
  exit codes.

## Implementation notes {#implementation-notes}

- [The server venue wire](../../implementation/server/server-wire.md#base): prefixes, authorization, sign-in, projects and workspaces, errors and the fallbacks an older server triggers.
