# Recipe governance on the server after #4794 and #4805

Status: decided 2026-12-20 and built. The founder accepted every
recommendation in this note. #4868 built both, and #4929 routed the
remaining server writers of target languages and the converge policy through
the same path. [Context
operations](../../web/docs/contribute/architecture/context/context-operations.md#governance-writes)
describes the contract.

Issue #4361 records three symptoms from the dogfood project:

- A language frozen or changed in `kapi.yaml` does not reach the server. A CI
  checkout reports `recipe_governance: behind`, and the server project's
  target languages stay as they were. Switching the target from nb to qpa
  drafted about 37,000 nb units with pseudo-ai (run MpXbGXEq, cancelled).
- The collection `neokapi-desktop` (fKipZP9k) kept `voice_profile_id`
  `Z1pVh1Gp`, which no voice profile holds, through a recipe push.
- The two were filed as one recipe-governance gap.

Four pull requests covered part of this. This note names each part they
cover and the two gaps that were left, with what closed each.

## What is covered

- **#4794, Publish frozen languages from the translations the server holds
  (merged).** Adds `defaults.frozen_languages` and sends it as the recipe-owned
  setting `frozen_languages` in the governance write, beside `converge`,
  `translate_after` and the term rules. The server writes it from the head
  into the project's properties, and publishing and pull read it. A frozen
  language therefore reaches the server, once a governance write from the
  recipe is accepted.
- **#4805, Record agreement with the server's governance on pull (merged 2026-12-20).** A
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
The first dogfood push after #4751 deployed rewrote the binding on
fKipZP9k.

## Gap 1: a CI checkout cannot agree with the head (closed)

#4805 records agreement only when the recipe at the pull equals the head. A CI
run starts from a fresh clone with no sync cache, so it has no agreement. When
the commit it builds edited `kapi.yaml`, the recipe already differs from the
head at the first pull, and `host.StageGovernanceWrite` read the checkout as
`behind`. A frozen language committed to `kapi.yaml` therefore reached the
server only from a developer checkout that pulled before the edit.

Decision: record the commit on the governance write (option 1 of two; the
other searched `kapi.yaml`'s history for the head's digest, which costs one
encode per revision and can match an unrelated branch).

Built in #4868:

- A push from a git checkout names the commit its recipe was read from
  (`projector.Governance.Commit`), when the recipe at that commit holds the
  governance the write holds. A recipe with uncommitted changes, a checkout
  outside git and a write made on the server name none.
- `StageGovernanceWrite` takes a head as agreed when its commit is an ancestor
  of `HEAD` and the recipe there has the head's digest (`recipeAgreesAt`). The
  edit since then was made in the repository, so the push writes it over the
  head. A head with no commit, or one outside this history, stays `behind`.
- `converge-content.yml` checks out the full history, because a shallow clone
  lacks the head's commit.

Admission still judges the write; the commit changes nothing about who may
write governance.

## Gap 2: target languages are not projected from the head (closed)

The governance document carried the recipe's `defaults.target_languages`, but
no part of the push wrote the project's `target_languages` column, which
convergence, publishing, review and estimates read. The review-languages API
wrote the column and filed a recipe change for the next pull. The recipe and
the server each held a list, and neither one won by design.

Decision: the recipe owns the list.

Built:

- `target_languages` is a recipe-owned setting, written from the head as
  `frozen_languages` is (`platstore.ApplyRecipeSettings`, #4868). A head whose
  recipe declares no target languages leaves the project's own list in force.
- Every server surface that changes target languages records a governance
  write over the head, as the caller, and files the list as a pending recipe
  change for the next pull: the review-languages toggle (#4868), the project
  settings route and the MCP `update_project` tool (#4929). The project
  settings route treats the converge policy the same way; the pending change
  sets `server.converge`, which `project.SetField` writes into the venue's
  block. All three canonicalize language codes, refuse the source language as
  a target, and keep at least one target language.
- A project with no governance head has no recipe in force. The settings route
  and the MCP tool write its columns directly, as before.
- On a project with a governance head, the settings route refuses the other
  recipe-owned properties (`translate_after`, `term_rules`,
  `frozen_languages`) with 409 `recipe_owned_setting`, naming the recipe
  field to change. Routing them through a governance write is a possible
  follow-up. A project with no head still takes them.
- Each surface requires `manage_project`. A member without it gets a refusal,
  not a suggestion. A tool token is refused on every surface
  (`tool_token_refused`), and a write admission keeps only as a suggestion
  answers 403 and files no recipe change. Whether a member without
  `manage_project` should be able to file a suggestion is open for the
  founder.

## Open items for #4361

- Gap 1 and Gap 2: closed by #4868 and #4929.
- The voice binding on fKipZP9k: confirmed by a read-only production read on
  2026-12-20 (context `{"channel":"desktop","product":"neokapi"}`, no
  `voice_profile_id`); ticked with #4751.
