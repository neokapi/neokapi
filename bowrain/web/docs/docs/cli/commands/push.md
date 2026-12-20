---
title: push
sidebar_position: 5
---

# kapi push

Share your checkout's work with the team. A push sends the content, terms
edits, voice binding, decisions and the
[settings the recipe controls](/cli/project-model#settings-a-push-carries) to the
workspace, where the browser, Kapi Desktop and every other checkout read them.
`kapi push` only moves content and drafts nothing. With the project's
`server.converge` policy at its default `on-push`, the server starts a run
when it receives the push.

## Usage {#usage}

```bash
kapi push [paths...] [flags]
```

## Examples {#examples}

```bash
# Push all local changes to the server
kapi push

# Push specific files
kapi push src/locales/en/

# Show what would be pushed without uploading
kapi push --dry-run

# Re-upload every block, ignoring what the server already holds
kapi push --force

# Push only local terms edits (no content, no automations)
kapi push --concepts

# Example output:
# Pushed 47 blocks (scanned 12 files)
```

## Options {#options}

| Flag         | Description                                                                 | Default |
| ------------ | --------------------------------------------------------------------------- | ------- |
| `--force`    | Re-upload everything, even unchanged blocks                                 | `false` |
| `--dry-run`  | Show what would be uploaded without sending                                 | `false` |
| `--stream`   | Target stream (default: auto-detected from git/CI)                          | `$auto` |
| `--concepts` | Sync only local terms edits to the workspace (direct edits + governed change-set); no content transport, no automations | `false` |
| `--preview`  | Push the content alone into a preview stream over main, for a pull request (see [Pull request previews](/server/pull-request-previews)) | `false` |
| `--pr`       | The GitHub pull request a `--preview` is for, as a number or `owner/repo#<n>`; its stream is `pr/<n>` | from CI |

## The protocol {#the-protocol}

A push declares its tree and uploads only what the server lacks. The same
protocol serves `kapi push`, `kapi up`, and the server-side connectors, and
[`kapi pull`](/cli/commands/pull) reads the same tree back.

1. **Scan.** kapi reads the recipe's `collections:`, extracts every block, and
   computes a hash of each item's content, inline codes included, so a changed
   link counts as a changed block. If a file a collection covers cannot be read
   (it fails to parse, or it is a catalog in a schema this kapi does not read),
   the push stops before sending anything and reports the file and the reason.
   A file that no format reads is left out of the tree, and the server keeps
   what it stores at that path.
2. **Declare the tree.** The client sends the server its whole tree: every
   tracked item, its path, its collection and the point it sits at, and its
   hash. The server diffs that against the tree it stores and returns the
   items it needs.
3. **Upload.** Only the items the server requested are uploaded, in chunks, to
   presigned upload URLs (or through the server when the blob store is not
   reachable from the client). Media assets referenced by the content are
   uploaded the same way.
4. **Commit.** The client commits a manifest listing what it uploaded. The
   server validates it, returns `202`, and a worker applies the push: content is
   stored, and the output's `ingest` field shows whether the push was applied
   or queued when the command returned.

Because the push declares the whole tree, the server also handles:

- **Deletions.** A push to `main` retires the files that are gone from the
  source. See [Deleted files](#deleted-files).
- **Renames.** An item with the same content at a new path is a rename, so its
  targets, decisions and history move with it instead of starting over.
- **Collections and points.** Each item is sent with the collection and the
  coordinates the recipe resolved for it; the workspace's profile cards are
  derived from that declaration. The server rejects content at a point whose
  axis no recipe declares.

`sync/sync-cache.json` in the checkout's state directory records the last tree the client declared and the
ref it was committed as. It is gitignored and survives deleting the checkout's `work/`.
Deleting it loses an anonymous project's claim token. Otherwise the next push
declares the tree again, and the server returns the items it is missing.

## Deleted files {#deleted-files}

When you delete a source file and push to `main`, the server retires it. The
file leaves the project's lists, counts, review and search, and the server keeps
its translations and approvals:

```
Retired 2 files whose source is gone: docs/old.md, docs/setup.md
  The server keeps their translations. Restore a file and push to bring them back
```

Restore the file at the same path and push, and its translations return with it:

```
Brought back 1 file with its translations: docs/old.md
```

`--dry-run` lists what the push would retire. A push to any other stream retires
nothing.

A missing file is not always a deleted one, so kapi keeps some files and says
so:

```
Kept 1 file on the server that this checkout does not have: i18n/en.json
  No file here matches their pattern, or git still tracks them
```

- **The pattern matches no file at all.** The files may be generated ones that
  this checkout did not build. If you did delete the last file under a pattern,
  delete the item in the web app.
- **Git still tracks the file**, as in a sparse checkout. A deletion counts once
  you stage or commit it.

The server also leaves the files that no pattern in `kapi.yaml` matches, such as
files someone uploaded in the web app or a collection you took out of the
recipe. The push reports how many there are.

With `--json` the full lists are in `retired_items`, `returned_items` and
`kept_items`, with their counts in `items_retired`, `items_returned` and
`items_kept`. `outside_recipe` has a `count` and the first paths. `kapi up` writes
the same fields as one `items` record in its NDJSON stream.

## The project's context {#project-context}

In a project claimed into a workspace, a push also sends the project's
context: the rules, suggestions and decisions recorded on your machine that
the server does not hold yet. It reads what other members shared first. If it
cannot read the context, it sends nothing and tells you why.

When you and another member changed the same term, the later change stands.
Push names the term, so that you can check it.

The server stores the content and the context together or not at all. If your
role may not write what the push carries, the whole push is refused. The
message gives the number of context operations, and `kapi context log` lists
them. Ask a project admin for a role that may write the project's context, then
push again.

`--dry-run` and `--preview` exchange no context.

## Decisions the server accepts {#decisions-the-server-accepts}

Push sends the project's committed decision record with the content it
applies to. The server applies the review rules, so an approval sent this way
is subject to the same rules as one made in the web app. You need review permission for that
language in that project, and the workspace's
[separation of duties](/server/members-and-roles#governance-controls) applies
with you as the decider.

A push also sends how each translation was written, from the project's
record of its changes: the source a run made it from, and who wrote it.

- The server grades a translation a run on your machine produced against that
  source, as it grades one it drafted itself. If the source changed since, in
  its wording or an inline code such as a link, the dashboard shows it as
  stale, as your machine does (see
  [What an approval leaves behind](/server/review#what-an-approval-leaves-behind)).
- A translation you wrote by hand (with `kapi apply` or in Kapi Desktop)
  counts as yours for separation of duties. When the workspace policy blocks
  approving your own work, the server rejects your approval of it, in the same
  push or a later one.
- A translation an agent wrote for you, or a run on your machine produced, is
  work you directed. With separation of duties off, or when you are the only
  member who can review, your approval of it decides it. In a team under warn
  or block, the server records your approval as your self-review, and another
  reviewer's approval decides it.
- Any other translation your push brings in that the server did not hold
  before, such as one `kapi merge` brought in, also counts as yours: you
  answer for what you push. A translation the server already holds keeps the
  attribution it has, so pushing work you pulled from a colleague does not
  make it yours.

Each translation's record is sent once, and again when it changes.

The content lands either way. The push reports each verdict the server refused,
per language, and the translation stays awaiting review:

```
Pushed 47 blocks (12 uploaded), 512 words (scanned 12 files)
2 approvals not accepted for fr-FR: no review permission
1 approval not accepted for de-DE: separation of duties
1 approval not accepted for de-DE: recorded as your self-review: another member approves it
3 local record(s) now match the platform; they will not be sent again
```

The last line shows the project's record updated to the server's response, so
the next push does not send the same rejected verdicts again.

An approval of the source needs review permission for the source language.
Without it the source is stored unapproved, and the server sends your approval
to a reviewer of the source language, who accepts or declines it:

```
1 source approval sent for review
```

Your project keeps its record of that approval while the approval is pending.
When the reviewer accepts it, the source is approved on the server. When the
reviewer declines it, the next push reports the unit and kapi removes the record, so the
source is unapproved in your project too. A workspace whose policy blocks
approving your own work does not let you accept an approval you sent.

A push made with an API token sends no approvals, whatever the token's scope.
This is what a CI run does. The content is stored unapproved, the push reports
how many approvals it did not send, and the project's record keeps every one
of them:

```
3 approvals not accepted for fr-FR: an API token carries no approvals: a person approves with their own sign-in
```

Those approvals are sent to the server when a reviewer pushes the same record with
their own sign-in, or approves in the web app.

Withdrawing an approval needs the same permission. A push that lowers a target
the server stores as approved, with the translation and its source unchanged,
withdraws the approval. The withdrawal applies only when you hold review
permission for that language. Otherwise the translation stays approved, the
push reports the demotion it did not apply, and kapi restores the project's
record to what the server stores:

```
1 demotion not accepted for nb-NO: withdrawing an approved translation needs review permission
1 local record(s) now match the platform; they will not be sent again
```

A rejection applies to the translation it identifies. If the server replaced that
translation after your working copy last pulled, the rejection leaves the
server's translation as it is, with its rung and its record. The push reports
the rejection it did not apply, and kapi replaces the project's record with the
server's. Pull before rejecting, so that the rejection refers to the translation
on the server.

```
1 demotion not accepted for nb: the rejection names a translation the platform no longer holds
1 local record(s) now match the platform; they will not be sent again
```

An edited translation lands at translated, as an edit made in the web app does.
Taking back an approval at reviewed is ordinary translation work and needs no
review permission.

`kapi up` prints the same lines after its push phase, on a connected project and
after `kapi up --local`. With `--json` it writes them as one `governance` record
in its NDJSON stream, with the field names `kapi push --json` uses:

```json
{"type":"governance","verdicts_refused":[{"locale":"nb","kind":"demotion","reason":"the rejection names a translation the platform no longer holds","count":1}],"verdicts_retired":1}
```

## Terms edits {#terms-edits}

When the project is claimed into a workspace, push also sends the local terms
edits in the bound terms store. It compares the store with the baseline that
[`kapi pull`](/cli/commands/pull) recorded. A project that has never pulled has
no baseline: its push adds and edits terms, and removes nothing. Ordinary edits, such as
definitions, notes, proposed terms and non-governed relations, apply directly
through the concept endpoints. Governed edits, such as a term set to
`forbidden` or `preferred`, an un-forbidding, a `replaced_by` relation, or a
concept delete, go into a single submitted change-set **proposal** for
review, with the same separation of duties the
[Context](/server/context#tiered-governance) hub enforces. Push reports what
applied directly and what it proposed, with a link to review the change-set.

## The voice binding {#the-voice-binding}

When the recipe binds a voice profile (`defaults.voice`, or a profile's own
`voice:`), push sends it to the
workspace [Context](/server/context) hub, matched by profile name: created on
first push, left alone when the content is unchanged, and otherwise applied as
a **new profile version**. The previous server-side version stays in the
version history, and vocabulary rules the server promoted from corrections are
kept. The output reports whether the voice was carried, skipped, or would be
pushed on a dry run.

## Exit codes {#exit-codes}

- `0`: success (changes pushed or already up to date)
- `1`: error (server rejected, network error, and so on)

## Related commands {#related-commands}

- [`kapi pull`](/cli/commands/pull): fetch the server's changes into the tree
- [`kapi status`](/cli/commands/status): coverage, ship standing, and what is pending
- [`kapi diff`](/cli/commands/diff): the changed blocks, per file
- [`kapi up`](/cli/commands/up): push, run on the server, pull

## When to use {#when-to-use}

Push to Bowrain Server to:

- **Share your work** with your team, and let the server catch the project up
- **Send terms edits**: ordinary edits apply directly; governed edits are sent
  as a [change-set](/server/context#experiments-change-sets-and-pilots)
  proposal
- **Send the voice profile** the recipe binds
- **Integrate with CI/CD** pipelines, where `kapi up` is usually the better
  verb because it also waits for the run and pulls the results

## Best practices {#best-practices}

1. **Run `kapi status`** before pushing to see what changed
2. **Pull first** if working with a team, so the tree you declare is current
3. **Use `--dry-run`** when unsure about what will be uploaded
