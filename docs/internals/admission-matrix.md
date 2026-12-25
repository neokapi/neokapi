# Authorization matrix

The authorization matrix states who may write what into context state, and
runs every statement against the real entry point. It lives in
`bowrain/server/admission_*_test.go` and is the specification for the
authorization redesign in issue #4112.

## What a cell is

A cell is one write: an entry point, a principal, the reach of the write's
effect, and a backend.

- **Entry points** are the rows of the route table, `matrixEntries`. Each row
  names the routes or Go functions it drives (`Routes`), and a driver that makes
  the write through the router, the push worker or the host function a client
  calls.
- **Principals** are viewer, translator, manager (who manages project A
  through a project membership), workspace admin, narrowed token (the owner's
  token scoped to `translate`), malformed-scope token, tool token, claim token,
  unattributed, three forgeries (a segment under the server's writer name, a
  pushed verdict, a payload actor that disagrees with the push stamp) and the
  system.
- **Reach** is own project, another project, a concept both projects hold,
  or the workspace.
- **Backends** are PostgreSQL, SQLite where the server supports it, and a
  checkout's local store for kapi's entry points.

Each cell expects one outcome: refused at the boundary, admitted as a
suggestion, or admitted. An entry point that only reads (`Reads`) is refused or
answered, and its driver shows that the logs stay as they were.
`expectedOutcome` derives the outcome from the row's fields and the policy, so
no expectation is written by hand:

- the effective permission is the role where the effect lands, intersected
  with the token's scope, and an unreadable scope admits nothing;
- a viewer writes nothing, and unattributed or unreadable input is refused;
- a person with the row's `Govern` permission at the reach is admitted. A
  permission limited to a region admits a write only where the region covers
  every point it changes, and any other becomes a suggestion
  (`admission/region_test.go`, `terms_region_test.go`). A voice belongs to the
  workspace and holds wherever a project binds it, so a change to one governs
  the whole project, and no region covers it. It lands in every project of the
  workspace, so `Server.writeVoiceProfile` refuses a member whose rights in one of
  them were not read (`Server.judgedEverywhere`);
- a write of terms, of a voice or of where rules apply whose content is missing
  or does not decode is refused to everybody (`logTx.readable`);
- any other governed write becomes a suggestion, on every path: a translator's,
  a narrowed token's, a claim token's, and a tool's, which never changes
  governance or `kapi.yaml` settings itself (`contextop.PersonDecides`);
- a write nothing governs (`Govern` 0) is refused to a principal without the
  row's `Submit` permission;
- the server's writer name and its verdicts are refused to every client;
- a keep from the review deck of a person's own hand-written work is refused
  to that person's tokens (`OwnersWork`). A keep of agent or tool work follows
  the rules above for the member who directed it too, under every
  separation-of-duties policy (`SoD`). The `S7.deck-decide-directed-*` rows run
  it under off, warn and block.

These are the founder's rules of 2026-12-07 (#4112), with the keep of
directed agent work from 2026-12-09. Nothing is refused for lack of permission
except a viewer's write. A merge that would leave one of its edits a suggestion
writes nothing: the change-set stays open, for a member who manages its terms.

An approval asks what the write asks. A member approves a waiting operation when
admission would let it take effect as their own (`admission.MayApprove`), and a
change-set when they could make every edit of it (`Server.mayMake`). An edit of
an unknown type, or one that cannot be read, is made by nobody. The merge
asks the approver again, for the review permission too. The owner approves their
own work alone while no other reviewer could approve any edit of it
(`Server.othersApprove`), and splits a change-set when another could approve a
part. Such an owner decides once: their own operations take effect with the push
(`decidesAlone` in `admission/alone.go`), and a change-set they wrote merges when
they send it (`Server.mergeAlone`). Both ask `admission.AskOthers`.

A rejection asks the same as an approval. A change leaves review without one only
for who may approve it, or for who wrote and sent all of it: on the change's page
(`Server.mayWithdraw`), and in admission for an answer that would end it
(`mayEnd` in `admission/withdraw.go`). Anybody else's answer to the rule stands
as a suggestion. The cases are in `changeset_approval_test.go`.

## The invariant

`verifyAdmission` runs after every cell, and `requireAdmission` is the form
another test calls. It checks that:

- every governed operation in a project's log is named by a verdict from the
  server's own segment, or by an admitted marker and is then permitted to its
  effective principal at its reach; one with neither stands as a suggestion,
  and the server's gate must list it as one;
- no pushed segment reads as the server's own;
- every terms row and voice row a cell wrote traces to an admitted operation
  in some log, and every setting equals what the admitted operations fold to.

The system rows (settling, verdicts) also call `systemProvenance`: every
operation under the server's mark must be a system write
(`admission.SystemWrite`), a verdict must name operations a member pushed, and
a settling must follow from the log (`contextop.FollowsFromLog`). The seed
rows (S13) hold the server to writing nothing on its own account for a row no
admitted operation accounts for: the rebuild drops the row, so the expected
outcome is refused.

Two drivers stand in for paths a client cannot reach directly. The push
commit rows drain the queue through `env.drainAsDeployed`, which wires the
worker with its review gate as the deployed worker runs. The pull row (L4)
stores an operation with a direct `PutContextObjects` call, past admission,
and pulls it into a checkout. No reader judges it, so its expected outcome is
a suggestion whoever stored it (`Unjudged`): the checkout keeps it as one for
want of an admitted marker.

`TestAdmissionMatrix_Summary` logs the size of the matrix and the gaps by
redesign PR.

## Gaps

Some cells fail today. `matrixGaps` (`admission_gaps_test.go`) lists each with
the redesign PR expected to close it. These are gaps in the server's
authorization, not exemptions. A listed cell must still fail: when a change
makes it pass, the test fails until the cell is deleted from the list and
`matrixGapCeiling` is lowered. The ceiling only falls, so a passing cell never
moves back onto the list.

The full matrix, with every gap failing, is on the `authz-matrix-spec` branch.

## Adding a write path

1. Add a row to `matrixEntries`, or to the file for its family
   (`admission_entries_push_test.go`, `_routes_`, `_system_`, `_local_`). Name
   the router key, such as `POST /api/v1/:ws/concepts`, in `Routes`.
2. Set `Submit`, `Govern`, `Refuses`, `Pushed`, `Claim`, `Reaches` and
   `Backends` to the intended policy, not to what the code does today.
3. Write the driver. It sets the cell up with `env.fixture`, makes the write
   as `c.Principal` (`env.send` for a route, `env.pushOps` for a push),
   reads what took effect, and returns `env.result`, which runs the invariant.
   It fails the test only when it cannot set the cell up.
4. Run `go test -tags fts5 ./server/ -run 'TestAdmissionMatrix$/<ID>'` from
   `bowrain/`. Fix the entry point for each failing cell. A cell that a
   redesign PR will close goes into `matrixGaps` with that PR's letter.

`TestAdmissionMatrix_EveryWriteRouteHasARow` fails when a route in a
context-writing family has no row. `matrixRoutesWithoutRow` lists the routes
still waiting for one, and like the gap list it only shrinks.
