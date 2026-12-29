---
title: How the server applies changes
description: What the server does with a change set, a restore, a job's result, a source proposal and a push, with the packages that do it.
---

# How the server applies changes

Architecture: [Content and streams](/developer/architecture/content-and-streams).

The [Server API](/developer/server) lists the calls and what they return. This page
describes the code behind them, from the checks to the commit. The store itself,
its locks and its streams are in [Content Store](/developer/content-store).

## A change set {#change-sets}

`bowrain/server/content_changes*.go` supplies the policy: who may do what, and
which checks apply. `bowrain/changes/home.go` locks the rows and writes them.

1. The server resolves what the sender may do in the project. An agent on the MCP
   endpoint goes through the same resolver, for the user it acts for. When the
   workspace or the membership can't be read, the call fails and can be sent again.
2. It checks each block the change set writes, with the rules the editor and the ship
   gate use at that place:

   | Text | Checks |
   | --- | --- |
   | A translation | The rule checks, with its placeholders against the source, the protected terms and the term gate |
   | The source | The voice profile's rules, and the workspace's retired, forbidden and competitor terms |

3. In one transaction it locks the blocks' rows, compares the revision in each
   operation, and writes the blocks, the block history and the change log. Nothing
   can be committed between the comparison and the write.
4. Each history entry records the sender and the change set's correlation id, which
   `revert` takes. A committed change set is a `content.changed` event.

**A decision** is also written to the decision ledger and to the workspace's
content memory, as `approve-passing` writes it. The write checks again whether a
`withdraw` would take back an approval or a rejection, so a decision that arrives in
between still applies. A `prereview` is filed under `agent/<client>` against the
revision in `if_match`. The pending-review queue has it as `pre_review`, and the
review context as `ai_score`, `ai_model` and `ai_findings`, while the translation is
at that revision.

An approval of a translation that was made for an earlier original needs `basis`, the
revision of the original as it is now. Without it, or with an older one, the server
rejects the approval with the code `stale` and the subcode `earlier_original`, and
records nothing. `current` in the answer is the original as it is now.
`venue.TranslationStale` determines which translations these are. The review pages show
them by the same rule.

**A note** gets its author and time from the server. **A change of access** is
recorded as `content.access_changed`.

### What the editors send {#editors}

The web editor, the review pages and the desktop app send every save and decision
through `packages/editor/src/changes/`, with the revision in `target_revisions` that
they rendered.

| When | The editor |
| --- | --- |
| It sends a translation | Always sends `runs`: a plural as one plural run with its forms, a match from content memory as the `target_runs` of the match, and an inserted term at the end of the translation's runs. Inline codes and plurals stay whole |
| It sends a decision | Adds the revision of the original beside the translation, as `basis`. If the original has changed, the server rejects the decision as `stale` on `basis`. The page shows the new original, and nothing is decided |
| Another `stale` comes back | Shows the current translation, and sends the operation again only when the person chooses to |
| `gate_failed` comes back | Lists the findings. If the person saves anyway, it sends the change set again with `gate: "report"` |
| A note or an entity is marked | Sends `annotate` or `unannotate` on the source, at positions in `source_runs`. The blocks route has those for each source of more than one run |

### The terms a server keeps in memory {#kept-terms}

The term gate (`bowrain/server/termcheck.go`) keeps the terms of a project in
memory. The commit check, the ship state and the review queue share them.

- Every write to the terms store gives the workspace's terms a new revision in
  `tb_revision`, in the transaction of the write. A check reads the revision first, and
  reads the terms only when it changed. While nobody writes terms, a check costs one
  query on every server.
- A write outside the store, such as SQL you run by hand, changes no revision. The next
  write through the store or a restart brings the terms up to date. A server also drops
  what it keeps when the workspace has no revision.
- A server keeps 64 MB in all and 32 MB for one project. The terms used least recently
  make room for others, and terms that no check has read for ten minutes are dropped.
- A project with more than 32 MB is checked by all its terms, but each check reads them
  from the database. The server logs one warning with the project and the size. As a
  guide, 3,000 concepts take about 5 MB in four languages and 20 MB in twenty.

## Restore earlier content {#restores}

Rollback, revert and restore write what they bring back as a change set from the
person who asked, against the revision each translation has when the route reads it.

- Rollback writes the content of the history entry with its inline codes. An entry that
  records a removal restores nothing, and one that records a decision returns `422`.
- A translation that changed since the route read it keeps its current content.
- A translation that did not exist at the restored point is removed. A block that was
  removed in the meantime stays removed.
- The wording is written even when it brings back findings.

## Work that writes later {#jobs}

A job reads blocks, works for a while and then writes. These jobs commit what they
made as a change set from the tool, against the revision of each block they read: the
translation and extraction jobs, pseudo-translation, translation from content memory
and the passes of a flow. A mark is guarded by the revision of the text it is on.

- **What changed in the meantime wins.** A block whose source moved, or whose
  translation a person changed, keeps its current content. The rest is committed, and
  the server logs how many blocks were left out, by code. A removed item stays removed.
- **Marks and properties go in a second write**, such as candidates from content memory
  and extracted terms. The settlement of the source and the review recheck use that
  write too, because they check content without changing it. A row takes the data
  while its source and the languages the work was about are unchanged, so two jobs
  can draft two languages of a block at the same time. Work for no single language, such
  as a verdict on the whole block, needs every language unchanged.
- **Candidates of all languages are in one row.** A job replaces only its own: a new
  draft replaces the candidate of the last draft in its language, and a candidate that
  was read from the file stays.
- **A property such as the settlement stamp leaves the context hash alone**, so the
  next push compares with the hashes of the last one and uploads only what changed.

**Approved translations.** A flow run, a redraft or another job stores its text at
`translated` at most. It replaces an approved translation only in a redraft that was
allowed to withdraw the approval. The job for a redraft records whether the person who
asked had the review permission, and the block's access. If the access is another one
when the draft is written, the job writes nothing. The history of a draft has no author:
the member who started the job is its director, in `directed_by`.

**The automation action `write_overlay`** writes marks and the data of a plugin. It
rejects a translation.

## Proposed changes to the source {#source-proposals}

Approving a proposal is the approver's own edit of the source. It goes through the
rules of the changes route, against the source the proposal was made for.

| When | What happens |
| --- | --- |
| The source has changed since | The approval is rejected and the proposal stays open. Reject it, or edit the source yourself |
| The write fails | The proposal stays open, because the approval is in the same transaction |
| A code of the source is missing from the proposed text | The route returns `422`, because an approval would remove the code from the document. Words sent without markers keep their codes |
| Anybody writes exactly the proposed wording, codes included | The proposal closes as `settled`. `decided_by` is the writer, and the audit log has `source.proposal.settled` |
| The source already has the wording when somebody approves | The proposal closes as `settled` and the route returns `409`. `decided_by` is `system`, because nobody recorded who wrote it. The decision `close` does the same and returns `200` |

The list of open proposals and the review queue have `outdated` on a proposal that
can't be approved any more: `changed` when the source has changed since, `written`
when it already has the wording, and `gone` when the block was removed.

The member who proposed the change is told when somebody else approves, rejects or
settles it, as long as they may still read the content.

## Pushes {#pushes}

The worker (`bowrain/jobs/worker.go`) applies a push after its commit, under a write
lock on its stream. Removing a file in the editor takes the same lock. The server's
other writes share it with one another, so they wait for a push and a push waits for
them. A write that waited leaves out the blocks the push removed or changed.

Three writers change what a row contains beside its text without a change set: the
status of a decision while it is applied, the term candidate of an entity somebody
promotes, and a push, which applies the state of its files.

### Settings from kapi.yaml {#governance}

A push has the project's governance as a `governance.write` operation in its ledger part:
`kapi.yaml` without its flows, plugins, gates and platform keys, and the settings that
`kapi.yaml` owns.

| Setting | From `kapi.yaml` |
| --- | --- |
| `converge_policy` | When new content is drafted |
| `translate_after` | How far a source has to be before it is translated |
| `term_rules` | The term rules, as `core/profile.RecipeTermRules` encodes them: `all` for the rules on flow steps and in `defaults.tools`, `locales` for those under `defaults.locales.<lang>.tools` |
| `target_languages` | The languages that are drafted. An empty list leaves the project's own |
| `frozen_languages` | The languages that are published and not drafted |

- Each write has the id of the write it replaces. The server applies it only when that is
  the project's current one, and otherwise returns `409 governance_moved`. A write with
  the same content as the current one is never stale.
- Without `manage_project` the write is kept as a suggestion and changes nothing.
- A document the server can't read, or a setting outside the schema of `kapi.yaml`, is
  rejected.
- The document and the settings are replaced in one transaction. Each change is a
  `project.setting_changed` audit event with the actor and both values.

The ship state, the review queue and `approve-passing` read the term rules through
the term gate (`store.RecipeTermRulesOf`). The translation and recycle jobs add them to
the workspace's rules, and a rule from `kapi.yaml` replaces the stored rule for the same
term.

### Decisions in a push {#decisions}

A push compares the ref it last read only for the governance it writes. When its
records have a decision (a review state, an approval, a translation that waits for
review, an assignee or a note), the decisions are compared too, and the server returns
`409 governance_moved` when another one was committed since. Records of what was made for
a block compare nothing and merge by time. Only decisions count, so the records a
run writes while it drafts don't make a push stale. The worker compares once more in
the push's transaction, with the ledger as it was before the push wrote anything.

### Files that are removed {#removed-files}

Removing a file deletes its content and leaves its decisions. The item's row stays,
because the decisions are stored under it, and a producer sends its record again only
when the record changes. Content that is pushed to the path again gets the same item
with those decisions. An item without a decision is removed. The tree leaves out an item
with no blocks, so a client never receives a file it does not have.

### A run after a push {#runs}

A run first waits for the pushes that are queued or being applied, up to a limit, and
settles the source after them. A client confirms a push for a few seconds before it may
start a run, and a large push takes longer. Without the wait, the run would read blocks
the push is about to change.

### What a pull reads {#pulls}

A pull follows the stream's change log from the client's cursor. A page has each block
once, at its latest change since the cursor. A block that changes after its page is
sent appears again on a later page. A block row without an item is left out, the cursor
still moves past it, and the server logs how many it left out.
