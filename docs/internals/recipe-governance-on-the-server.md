# Recipe governance on the server: what is left after #4794 and #4805

Status: decided 2026-12-20. The founder accepted every recommendation in
this note. Nothing here is built yet. Paths were checked
on `main` at `125587bb7`, with the two open pull requests below read from
their branches.

Issue #4361 records three symptoms from the dogfood project:

- A language frozen or changed in `kapi.yaml` does not reach the server. A CI
  checkout reports `recipe_governance: behind`, and the server project's
  target languages stay as they were. Switching the target from nb to qpa
  drafted about 37,000 nb units with pseudo-ai (run MpXbGXEq, cancelled).
- The collection `neokapi-desktop` (fKipZP9k) kept `voice_profile_id`
  `Z1pVh1Gp`, which no voice profile holds, through a recipe push.
- The two were filed as one recipe-governance gap.

Four pull requests cover part of this. This note names each part they cover
and describes the two parts that remain.

## What is covered

- **#4794, Publish frozen languages from the translations the server holds
  (open).** Adds `defaults.frozen_languages` and sends it as the recipe-owned
  setting `frozen_languages` in the governance write, beside `converge`,
  `translate_after` and the term rules. The server writes it from the head
  into the project's properties, and publishing and pull read it. A frozen
  language therefore reaches the server, once a governance write from the
  recipe is accepted.
- **#4805, Record agreement with the server's governance on pull (open).** A
  checkout that only pulled had agreed with nothing, so its next edit of
  `kapi.yaml` read as `behind` and the push sent no governance write. After
  #4805, a pull whose recipe equals the head records that head as agreed
  (`transfer.AgreeGovernanceAfterPull`). An edit made after that pull is sent
  as a governance write.
- **#4751, Bind a collection's voice again when its bound profile is missing
  (merged 2026-12-19).** The push's context comparison reports a collection
  whose bound profile id the workspace does not hold as changed
  (`ContextDiffResult.UnresolvedVoice`). The push then carries that
  collection's context, and the commit binds it again
  (`bowrain/jobs/worker_context.go`, `governanceConfig`).
- **#4512, Check without the voice when its binding does not resolve
  (merged).** Edits on such a collection no longer answer 500.

The stale voice binding is not part of the governance gap. A collection's
voice binding travels in the push's declared contexts. The push sends them
whenever push init reports the context as changed, whatever the governance
state (`host/venue/transfer/transfer.go`, `Push`; `bowrain/sync/context.go`,
`CompareContext`). The comparison reported no change, because the context
hash covers what the recipe declares and the profile id is minted on the
server. #4751 closes that.
The binding on fKipZP9k is rewritten by the first dogfood push after #4751
deployed; check it there before closing the item.

## Gap 1: a CI checkout cannot agree with the head

#4805 records agreement only when the recipe at the pull equals the head. A CI
run starts from a fresh clone with no sync cache, so it has no agreement. When
the commit it builds edited `kapi.yaml`, the recipe already differs from the
head at the first pull. `host.StageGovernanceWrite` then reads the checkout as
one that "never agreed with a head it has", which is `behind`, and the push
sends nothing. #4805 states this case and leaves it open: the checkout cannot
tell an edit made in the repository from a head it has not taken.

This is the CI path the dogfood loop uses (`converge-content.yml`:
`kapi context sync --no-push`, then `kapi up`). After #4794 and #4805, a
frozen language committed to `kapi.yaml` still does not reach the server from
CI. It reaches the server only from a developer checkout that pulled before
the edit.

The repository can answer the question the sync cache answers on a developer
machine. Two ways to use it:

1. **Record the commit on the governance write.** A push from a git checkout
   sends the commit its recipe was read from, and the server keeps it beside
   the head. At the next push, the checkout treats the head as agreed when
   that commit is an ancestor of `HEAD` and `kapi.yaml` at that commit has the
   head's digest. The edit since then was made in the repository, so the
   push writes it over the head. A head with no commit, or one from a commit
   outside this history, stays `behind`.
2. **Search the history for the head's digest.** Without a server change, the
   checkout walks `kapi.yaml`'s history and takes the newest commit whose
   governance digest equals the head's. That costs one encode per revision of
   the file, and it can match a commit from an unrelated branch that happens
   to hold the same governance.

Option 1 is exact and cheap. It needs a field on the governance write and a
change to `StageGovernanceWrite`. It does not change who may write
governance: admission still judges the write, and a pusher without
`manage_project` produces a suggestion.

## Gap 2: target languages are not projected from the head

The governance document carries the recipe's `defaults.target_languages`, and
the server stores the document from the head (`governlog.Materialize`). The
project's `target_languages` column is a separate value, and no part of the
push writes it. Only the project API, the editor's project settings and the
MCP project tool write it (`bowrain/server/handlers_editor.go`,
`bowrain/server/mcp/tools_content.go`). Convergence, publishing, review and
estimates all read the column (`proj.TargetLanguages`).
`platstore.ApplyRecipeSettings` writes only `converge_policy`,
`translate_after`, `term_rules` and, with #4794, `frozen_languages`.

So once Gap 1 is closed and the governance write lands, a recipe that changes
its target languages still leaves the server drafting the old ones. This is
the "server project's targets win" half of the qpa/nb incident.

The direction runs the other way today. The review-languages API turns a
project language on or off on the server and files a recipe change for the
next pull (`bowrain/server/handlers_review_languages.go`,
`recipePathTargetLanguages`).

A person needs to decide which side owns the list:

- **The recipe owns it.** Add `target_languages` as a recipe-owned setting,
  written from the head as `frozen_languages` is. The server-side toggle then
  becomes a governance write over the head, or a suggestion for a member who
  may not manage the project, rather than a column write.
- **The server owns it.** Keep the column as the source and stop sending the
  recipe's list as governance. `kapi` then reports a recipe whose list
  differs from the server's as behind and offers the pull's recipe change.

Either choice removes the state in which the recipe and the server each hold
a list and neither one wins by design. The first matches how the other
recipe-owned settings already work.

## Open items for #4361

- Gap 1: choose option 1 or 2.
- Gap 2: choose the owner of the target-language list.
- The voice binding on fKipZP9k: confirm it after the next dogfood push, then
  tick the item with #4751.
