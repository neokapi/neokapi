package jobs

import (
	"context"
	"fmt"
	"sort"

	"github.com/neokapi/neokapi/bowrain/core/store"
	bowsync "github.com/neokapi/neokapi/bowrain/sync"
	"github.com/neokapi/neokapi/core/reconcile"
	"github.com/neokapi/neokapi/core/venue"
)

// Which document is which, decided here.
//
// A producer computing WHAT CONTENT TO SEND is safe: it is an optimisation, and
// content addressing verifies it, so a wrong answer is a missing object the
// commit catches. Computing WHAT A DOCUMENT IS is not. A rename grafts one
// document's approvals onto another, so "these two files are the same" is a
// governance claim across a trust boundary, and a buggy or hostile producer
// must not get to make it. The venue computes the transition — added, removed,
// renamed — from the tree it was declared, against the content it holds.
//
// The two halves it decides are the two a payload of changed blocks cannot
// express. A file that moved sends no block at all when its content is
// unchanged, and a file that was deleted sends nothing by definition; both are
// invisible to anything that reads only what arrived.

// identityPlan is what this push does to the project's item identities, decided
// against the state the push started from and applied inside its transition.
type identityPlan struct {
	// Renames maps item id → the path the declaration puts it at.
	Renames map[string]string
	// MovedFrom maps the path a rename puts an item at to the path main or the
	// stream holds it at before the push (followMoves).
	MovedFrom map[string]string
	// Removals are items the declared scope covers and the declaration does not
	// mention. Only a push to main has any (retires).
	Removals []string
	// Returns are declared items main holds as retired.
	Returns []string
	// Outside is what main holds that no pattern of the scope mentions. The
	// push leaves it alone.
	Outside *venue.PushOutside
	// Reads the resolved path an item's blocks should be written under, keyed
	// by the path the producer declared. It is the identity, not the address:
	// a renamed item is renamed BEFORE content lands, so the blocks in the pack
	// are written to the document that already carries the approvals.
	StoreAs map[string]string
}

// planIdentity resolves the declared tree against what the venue holds.
//
// It reads pre-push state, like the conflict checks it runs beside: the
// expectations a push carries are about the state it was built against, and
// answering them from a half-applied transition would compare a producer's
// claim against content this same push had just produced.
func planIdentity(
	ctx context.Context,
	deps *WorkerDeps,
	projectID, stream string,
	scope venue.Scope,
	declared venue.Tree,
) (*identityPlan, error) {
	plan := &identityPlan{
		Renames:   map[string]string{},
		MovedFrom: map[string]string{},
		StoreAs:   map[string]string{},
	}
	// A push that declares no tree makes no claim about the project's shape. It
	// adds and updates, exactly as a push did before trees existed.
	if len(declared) == 0 {
		return plan, nil
	}

	var err error
	if plan.Returns, err = returning(ctx, deps, projectID, stream, declared); err != nil {
		return nil, err
	}

	diffEngine := bowsync.NewDiffEngine(deps.ContentStore, deps.SyncCache)
	// The venue's whole tree, not the scope's: a file moved INTO the scope from
	// outside it is still the same document, and a scoped read would see only
	// its arrival.
	stored, err := diffEngine.LoadTree(ctx, projectID, stream, nil)
	if err != nil {
		return nil, fmt.Errorf("read the project tree to resolve identity: %w", err)
	}

	storedAt := make(map[string]string, len(stored))
	for path, item := range stored {
		storedAt[item.ID] = path
	}
	resolved := reconcile.DocumentUnits(declared.Units(), stored.Units())

	for _, r := range resolved {
		plan.StoreAs[r.Path] = r.Path
		// Unchanged and Edited resolve to the item already at this path, and
		// New has no prior to claim. Neither moves anything.
		if r.Kind == reconcile.Moved {
			plan.Renames[r.Key] = r.Path
			plan.MovedFrom[r.Path] = storedAt[r.Key]
		}
	}

	// A stream other than main keeps its items. This is decided here rather
	// than asked of the producer, so no client can retire an item by pushing
	// to another stream.
	if !retires(stream) {
		return plan, nil
	}

	// Whatever the scope covers and the declaration does not name is gone.
	// Without a scope an item absent from a push means "not looked at" as
	// readily as "removed", and nothing is. An item claimed by a rename is the
	// same document at another path, and its old path is vacated by the rename
	// itself.
	plan.Removals = venue.Gone(stored, declared, scope)
	plan.Outside = venue.OutsideOf(stored, declared, scope)
	return plan, nil
}

// apply performs the plan on the push's transaction.
//
// Renames run first, and before any content lands: a moved file's blocks
// belong to the document that already holds its approvals, and writing them
// under the new path before the item moved there would mint a second one.
// Removals run last, after the pack and the prune, so an item emptied by this
// push is removed by the declaration rather than by the order of operations.
func (p *identityPlan) applyRenames(ctx context.Context, tx store.PushApplier, projectID, stream string) error {
	ids := make([]string, 0, len(p.Renames))
	for id := range p.Renames {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		if err := tx.RenameItem(ctx, projectID, stream, id, p.Renames[id]); err != nil {
			return err
		}
	}
	return nil
}

// applyRemovals retires the planned removals: the items leave every read of
// main, and everything about them is kept for the file's return
// (store.PushApplier.RetireItems).
func (p *identityPlan) applyRemovals(ctx context.Context, tx store.PushApplier, projectID string) ([]string, error) {
	if len(p.Removals) == 0 {
		return nil, nil
	}
	if _, err := tx.RetireItems(ctx, projectID, p.Removals); err != nil {
		return nil, fmt.Errorf("retire the items the source no longer has: %w", err)
	}
	return p.Removals, nil
}

// followMoves files each decision record and edition write that names a path
// this push moves a file away from under the path the file moves to, so it is
// judged and recorded with the file. A path the push still declares holds the
// file the push puts there, and a record naming it stays with that file.
func (p *identityPlan) followMoves(declared venue.Tree, decisions []venue.UnitDecision, writes []venue.EditionWrite) ([]venue.UnitDecision, []venue.EditionWrite) {
	if len(p.MovedFrom) == 0 {
		return decisions, writes
	}
	movedTo := make(map[string]string, len(p.MovedFrom))
	for to, from := range p.MovedFrom {
		if _, declares := declared[from]; !declares {
			movedTo[from] = to
		}
	}
	if len(movedTo) == 0 {
		return decisions, writes
	}
	followed := false
	for i, d := range decisions {
		if to, moved := movedTo[d.ItemName]; moved {
			decisions[i].ItemName, followed = to, true
		}
	}
	for i, w := range writes {
		if to, moved := movedTo[w.ItemName]; moved {
			writes[i].ItemName = to
		}
	}
	if followed {
		decisions = standingDecisions(decisions)
	}
	return decisions, writes
}
