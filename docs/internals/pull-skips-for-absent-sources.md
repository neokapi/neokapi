# Pull skips for sources absent from the checkout

Status: decided 2026-12-20. The founder accepted every recommendation in
this note. Nothing here is built yet. Paths were checked
on `main` at `125587bb7`.

Issue #4361 records that the docs build's pull logs many lines of the form

```text
pull: skipping <item> (<language>): its source file is not in this checkout, and the server still holds the item
```

and proposes to retire those items on the server so the pull stops reporting
them. This note checks that proposal against what #4684 and #4670 settled, and
proposes a different change.

## What #4684 and #4670 settled

- **#4670, Keep server items when a push read no file under their pattern
  (merged 2026-12-16).** A push declares its `kapi.yaml` patterns and the files it
  read. A pattern that matched no file counts as an exclusion, so the server
  keeps the items under it. The case it names is a collection of generated
  catalogs that nobody generated in the pushing checkout.
- **#4684, Retire items whose source file is gone and keep their translations
  (merged 2026-12-19).** A push to main retires the items whose source file
  is gone. A retired item leaves every read, the server keeps its rows, and it
  returns with its translations and approvals when the file comes back. The
  last file under a pattern keeps its item, and a push to any other stream
  retires nothing.

So the server already retires an item whose source a push to main no longer
has. It keeps an item whose pattern matched nothing in the pushing checkout,
on purpose.

## What the docs build skips

The docs build (`docs-kapi.yml`, step "Pull the published translations",
`.github/actions/pull-bundle`) runs `kapi pull --bundle latest --stream main
--locale nb,qpa --json`. Run 50584405058 on main (2026-12-20) logged 862 skip
lines, all for qpa:

| Source | Lines |
| --- | --- |
| `bowrain/packages/app/i18n/` | 409 |
| `apps/kapi-desktop/frontend/i18n/` | 300 |
| `bowrain/mobile/i18n/` | 93 |
| `bowrain/apps/ctrl/i18n/` | 23 |
| `bowrain/web/landing/i18n/` | 15 |
| `bowrain/emails/i18n/` | 13 |
| `bowrain/apps/pulse/i18n/` | 7 |
| docs pages | 2 |

The Pulse app was retired in #4926, so a later run has no lines for
`bowrain/apps/pulse/i18n/`.

**860 lines are generated catalogs.** Each is a `.kbf.json` catalog under an
`i18n/` directory that `.gitignore` excludes. `make l10n-extract` writes them,
the content convergence workflow runs it and pushes them, and the docs build
does not run it. Their source is not gone: it is absent from this checkout
only. Retiring them would remove the app catalogs, with their translations,
from the server's reads. #4670 keeps them for this reason, so the proposal in
#4361 is the wrong fix for these lines.

**2 lines are deleted docs pages**:
`web/docs/contribute/architecture/server/the-server-venue.md` (removed in
#4745, 2026-12-19 07:56) and `web/docs/reference/commands/share.mdx`
(removed in #4777, 2026-12-20). The bundle the build read was published at
2026-12-19 03:15 (`streams/main/latest.json`, run `qssrCwjT`). That is before
both deletions and before #4684. A bundle published after a push to main that
retired them leaves them out, so no change is needed for these two.

The bundle pointer had not moved in about 26 hours when the build ran, though
convergence ran on main at 03:09 and twice after 05:00 on 2026-12-20. Why no
publication followed is a separate question, recorded under Open items.

## What is left

1. **The output is not a summary.** The pull prints one line per item and
   language on stderr, beside `--json` output that is the result. 860 lines
   say one thing: a collection's generated files are absent here.
2. **The pull reads items the build does not use.** The docs build writes
   only the docs collections. It has no way to pull only those
   (`bowrain/plugin/commands/pull.go` takes no collection or path argument),
   so it reads and skips every app catalog in the bundle.

## Proposal

1. **Summarize the skips.** Print one line per collection with the number of
   items skipped and the reason, and list each item only in the `--json`
   report. Two reasons need different words:
   - the item sits under a pattern that matched no file in this checkout,
     usually a generated file the build did not generate;
   - the item's file is gone while others under its pattern are present,
     which on main means the translations source is older than the deletion.
2. **Let a pull name its collections.** Add `--collection <name>` (repeatable)
   to `kapi pull`, with the same names `kapi.yaml` declares. The docs build
   then pulls only the collections it builds. A pull that names no collection
   behaves as it does now.

Step 1 alone makes the docs build log readable. Step 2 also stops the build
from reading the app catalogs at all.

## Open items for #4361

- Replace the item's proposed fix with this proposal, or close the item if the
  summary in step 1 is enough.
- Find why the bundle for main was not published after 2026-12-19 03:15.
