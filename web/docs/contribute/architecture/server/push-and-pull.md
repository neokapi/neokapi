---
id: push-and-pull
sidebar_position: 2
title: "Push, pull and the sync tree"
description: "Architecture decision: how a checkout and a server exchange a project. A push negotiates against the server's tree, uploads content-addressed chunks and commits one manifest that carries content, declared context, decisions, terms and context operations; a pull pages translations and decisions back and writes them through the pull gate."
keywords: [push, pull, sync tree, record hash, scope, manifest, chunk, ingest, freshness ref, compare-and-swap, pull gate, last known, release tag, server venue, architecture decision, neokapi]
---

import { SwimlaneDiagram } from "@neokapi/docs-shared";

# Push, pull and the sync tree

## Summary {#summary}

A **push** sends what a checkout read to the server; a **pull** brings back
what the server holds. Both are built on the server's **tree**: every item of a
stream reduced to its block keys and hashes. A push diffs its own scan against
the tree, uploads only the blocks the server lacks, and commits one manifest
that the server applies as one state. A pull pages the stream's translations
and decisions from a cursor and writes each translation through the **pull
gate**, which holds back any translation that would break its file.

Every step is idempotent. A push retried after any failure sends nothing the
server already holds, and a pull retried from the same cursor writes the same
files.

## Context {#context}

A checkout and a server hold the same project in different shapes. The
checkout has files, a recipe and a decision record in git. The server has
blocks per stream, the identities it assigned them, and translations and
decisions made by its own loop and its reviewers. Several checkouts push to
one stream: laptops, CI runners pinned to older releases, fresh clones with no
local state. Each knows only what it read.

So the exchange must answer three questions without trusting any one
checkout's memory: what the server lacks, what is gone, and which of the
checkout's claims the server accepts.

## Decision {#decision}

### Identity on the wire {#identity-on-the-wire}

An **item** is a file, named by its path in the project. The server assigns
each item an id and keeps it when the file moves, so a renamed file keeps its
translations. A **block** is named by its durable key, the unit a decision and
a translation are filed under ([Identity](../foundations/identity.md)).

Each block has a **record hash**: its content hash, its context hash and the
revision of its source, folded together (`venue.RecordHash`). The source
revision is taken under the project's source language, as the server takes it,
so a block whose inline codes alone changed is a changed block. The push states
the language it took revisions under, and a server whose project is written in
another language refuses the push, since every decision the push carries would
read as stale there.

### The tree {#the-tree}

The server serves a stream's **tree**, optionally narrowed to a scope. Each
item in it carries the server's item id and, in document order, its block keys,
content hashes, context hashes and record hashes. The tree also carries a root
hash over the whole and the freshness ref it was computed at
([Freshness and the composite ref](../context/freshness.md)).

A push reads the tree for two things. Its record hashes say what the server
already holds: the push sends only blocks whose record hash is absent anywhere
in the tree, so a block that moved between files is not sent again. Its keys
and hashes are the **priors** block identity resolves against, so a cold
checkout and a warm one assign the same keys to the same blocks. A checkout's
own cache is never the source of either answer: a fresh clone has none, and
another machine's push makes it wrong.

### The push {#the-push}

<SwimlaneDiagram
  actors={[
    { label: "checkout", sub: "kapi push", role: "io" },
    { label: "server", sub: "sync API", role: "translate" },
    { label: "object storage", sub: "chunks by hash", role: "tool" },
  ]}
  messages={[
    { from: 0, to: 1, label: "tree (scope)", detail: "keys · hashes · ref" },
    { from: 0, to: 0, label: "diff scan against tree" },
    { from: 0, to: 1, label: "init", detail: "hashes · epoch · source language" },
    { from: 1, to: 0, label: "upload id · parts · transport · ref" },
    { from: 0, to: 1, label: "upload grant (chunk hashes)" },
    { from: 0, to: 2, label: "PUT chunk", detail: "skipped when held" },
    { from: 0, to: 1, label: "commit manifest" },
    { from: 1, to: 0, label: "202 · push id" },
    { from: 0, to: 1, label: "status (push id)" },
    { from: 1, to: 0, label: "applied · governance · parts" },
  ]}
  caption="One push: negotiate, upload what the server lacks, commit one manifest, confirm the ingest."
/>

**Init** negotiates. The push states its item hashes, its context hash, the
collections the recipe declares, the content-model epoch it reads into and the
source language. The server answers with an upload id, whether anything
differs, which collections it holds that the recipe no longer declares, the
**parts** it applies beside content, the **transport** its uploads take, and
the stream's ref. When nothing differs and the push carries no other part, the
push ends there and reports the stream unchanged.

**Upload** sends blocks in chunks. A chunk is named by the SHA-256 of its bytes.
The push asks the server for a grant over a set of chunk hashes; the server
names the hashes it already holds and, for direct transport, gives a presigned
URL for each of the rest. With proxy transport the chunk goes through the API.
Either way the server verifies each chunk by its hash at commit.

**Commit** sends one manifest: the chunks, per-item metadata, and every part
listed in the next section. The server answers 202 with a push id and applies
the manifest in one transaction. The checkout then asks the push's **status**
until the ingest is applied, or until a short window passes:

- **applied**: the server stored the push. Only now does the checkout record
  what it sent, so the next push diffs against what the server really holds.
- **queued** or **unknown**: the server accepted the push and has not
  confirmed it in the window, or cannot be asked. This is no failure; the
  checkout records nothing and the next push checks again.
- **failed**: the push is an error, and the checkout records nothing, so the
  next push sends the same content again.

### What a push carries {#what-a-push-carries}

| Part | What it says | Where it is decided |
| --- | --- | --- |
| Content | The changed blocks, with runs, overlays and skeleton | This AD |
| Scope and tree | Which paths the push speaks for, and every item read within them with its block keys | [The scope](#the-scope) |
| Block property keys | The property keys this checkout's readers emit | [The scope](#the-scope) |
| Declared context | The recipe's collections, their coordinates and resolved governance, when the context hash differs | [Coordinates and governance](../context/coordinates-and-governance.md) |
| Decisions | The project's decision record | [Verdicts](#verdicts), [Block state and the decision record](../context/block-state-and-decisions.md) |
| Edition writes | How each translation came to be: its source basis and its writer | [The review model](../surfaces/context-centric-review.md#a-push-carries-decisions-the-venue-settles-them) |
| Terms | Ordinary concept edits, applied directly, and governed ones as one proposal for review | [Terms](../context/terms.md) |
| Context operations | The log segments the server lacks, including any governance write | [Context operations](../context/context-operations.md#governance-writes), [the context store and graph](../context/context-store-and-graph.md#hosted-venue-governance) |
| Expected ref | The governance components the checkout last observed | [Guards](#guards) |

Each part lands in the push's transaction or none does. A push that carries
decisions, writes, terms or context operations commits even when no block
changed.

### The scope {#the-scope}

A changed-block payload cannot say what is gone. The **scope** and the
declared **tree** say it. The scope is the set of paths the push is
authoritative over: the recipe's globs with their exclusions, or the paths of
`kapi push <path>`. The tree lists every item the checkout read inside the
scope, with the block keys each holds now.

Inside the scope the server deletes an item the tree omits and prunes the
blocks an item no longer lists. Outside it the server touches nothing. A push
that declares no scope removes nothing, so an older producer stays additive.
A collection the recipe stopped declaring is reported back and never deleted,
because the content grouped under it is still there.

Block properties follow the same rule. The push declares the property keys its
readers emit, and the server removes only those. A CI runner on an older
release cannot delete a property it has never heard of.

### Guards {#guards}

A push is refused, before anything is uploaded where possible, when:

- **The content model is older.** A stream records the highest content-model
  epoch it has received, and refuses a producer below it, so an older kapi
  cannot flatten what a newer one wrote. `kapi push --force` sends a stated
  downgrade.
- **The source language differs** from the project's.
- **Governance moved.** The manifest names the governance components it was
  computed against (the ref the checkout last observed, never one fetched
  during the push). The server compares only the components the push writes
  and answers 409 `governance_moved` naming the one that moved. The checkout
  pulls and pushes again ([Freshness and the composite ref](../context/freshness.md#compare-and-swap-per-component)).
- **A part is unsupported.** A push carrying a part the server did not name at
  init is refused by the checkout itself.

### Verdicts {#verdicts}

The server is authoritative for what it accepts
([Block state and the decision record](../context/block-state-and-decisions.md#a-venue-is-authoritative-for-what-it-accepts)).
It holds each approval and each lowered rung a push carries to the same gate
its own review surfaces apply: review permission for the language, the
workspace's separation-of-duties policy, and no approvals from an API token.
A verdict that fails is withheld and the content still lands, at translated.

The answer comes back with the push: refusals counted per language, kind and
reason, the refused units (bounded, with a flag when cut), and approvals the
server recorded as proposals for a reviewer. Each reason is a stable string the
checkout compares against. The checkout retires each refused verdict in its own
record to the basis the server kept, so the next push does not send it again.
The full rules are in
[The review model](../surfaces/context-centric-review.md#a-push-carries-decisions-the-venue-settles-them).

### The pull {#the-pull}

A pull reads the stream in pages from a **cursor**, the content position of
the ref. Each page carries:

- **Blocks** with their translations as full runs, for the languages asked.
- **Contexts**: the project's collections and who owns each. A collection the
  recipe declares is the recipe's; the pull reports where the server governs it
  differently and never applies that ([the project model](../context/project-model.md)).
- **Decisions**: the server's ledger, reconciled into the checkout's working
  store, last writer wins. `kapi commit` remains the only way into the tracked
  record.
- **The ref**, so the checkout learns governance it did not write.

Contexts and decisions are small and arrive whole on every page; blocks are
paged. A translation for an item this checkout no longer has is skipped and the
cursor moves on, so a renamed or deleted file never wedges the stream. A pull
also applies the recipe changes a reviewer approved on the server: each is one
recipe field, applied through the same setter as a local fix, reported as a
conflict when the recipe already says otherwise, and marked applied on the
server. Marking twice is harmless.

A pull **at a release tag** reads the translations the tag kept, from the tag's
start, and neither reads nor moves the checkout's position in the stream. The
server echoes the tag in each page; a page without the echo is refused.

### The pull gate {#the-pull-gate}

A pull writes into files a build ships, with nobody reading them first. Before a
translation is written, the pull checks it against the source this checkout
reads:

| Rule | Holds a translation back when |
| --- | --- |
| `source` | the server made it from a source other than the one the checkout holds |
| `codes` | it drops or changes an inline code, or the plural or select its source chooses by |
| `placeholders` | it drops an interpolation placeholder |
| `markup` | its text adds or drops a tag, link or template action the source does not hold |
| `message` | its source is an ICU message and it no longer parses as one |

From the server the pull takes only the translated text and where each code
sits; every code it writes is the source's own. A held translation is
reported with its rule and never fails the pull: its language lags for that
string. The block keeps what the file held, which is the source in a file no
earlier pull wrote.

### Pull levels {#pull-levels}

Every pull reports which translations it wrote:

| Level | Meaning |
| --- | --- |
| `live` | the server's translations, read on this pull |
| `pinned` | a release tag's translations |
| `bundle` | a published bundle's translations ([Content delivery](content-delivery.md)) |
| `last-known` | the server could not be reached; the translations of the last pull that reached it |
| `source` | nothing could be reached and nothing was recorded; every file keeps what it held |

Each pull that reaches the server records what it brought in a **last known**
file, owned by one server, project, stream and tag. A pull that cannot reach
the server writes from that file through the same gate and moves nothing else.
A build never fails because a language lags or the server is down; only
`--fail-on-unwritten` turns the `source` level into an error.

### Shared context {#shared-context}

A recipe may keep its context on the server it connects to
([the context store and graph](../context/context-store-and-graph.md#sharing-through-a-backend-and-a-remote)).
The server then stores the context layout's objects for the project: it lists a
directory, reads objects (one at a time or many in one framed answer), and
creates them in batches, one transaction per batch. It never replaces an object:
a write of a name it holds with other bytes is refused. It refuses operations
bound to another project key, a key derived from one checkout, and governing
operations outside the pusher's reach. A push carries the objects the server
lacks as one of its parts, so context and content land together.

## Consequences {#consequences}

- A fresh clone, a laptop and a pinned CI runner push the same project without
  deleting each other's work: absence counts only inside a declared scope, and
  properties only for declared keys.
- A retried push costs at most the chunks that never arrived, and a push whose
  ingest was not confirmed is sent again rather than stranded.
- A server outage degrades a build to the last known translations, never to a
  failure.
- A server must hash, scope and grade exactly as `core/venue` does, and store a
  block without loss. The shared fixture in `core/venue/venuetest` holds every
  field, run kind and overlay kind a block can carry, and a server's own
  round-trip test can use it ([Note: Content-model parity](../../implementation/foundations/content-parity.md)).

## Related {#related}

- [The server venue](the-server-venue.md)
- [Streams and previews](streams-and-previews.md)
- [Block state and the decision record](../context/block-state-and-decisions.md)
- [Freshness and the composite ref](../context/freshness.md)
- [The change contract](../engine/the-change-contract.md): how a
  checkout changes content locally before it pushes.
- [The review model](../surfaces/context-centric-review.md)
- [Note: Decision ledger](../../implementation/context/decision-ledger.md#a-venue-answers-a-pushed-record)

## Implementation notes {#implementation-notes}

- [The server venue wire](../../implementation/server/server-wire.md#push): the tree, ref, push and pull routes and their bodies, context objects and assets.
