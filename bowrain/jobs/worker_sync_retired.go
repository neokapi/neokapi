package jobs

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strconv"
	"strings"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// mainStream is the stream whose pushes retire items. A branch stream holds a
// copy of main for work that has not landed, and an overlay holds what a pull
// request changes, so a file missing from either says nothing about the
// project's source: a push to one leaves its items alone, and a preview
// records on the overlay which of main's files the change removes.
const mainStream = "main"

// retires reports whether a push to stream retires the items its source no
// longer has.
func retires(stream string) bool { return stream == mainStream }

// returning names the declared items main holds as retired: files that are
// back in the source.
func returning(ctx context.Context, deps *WorkerDeps, projectID, stream string, declared venue.Tree) ([]string, error) {
	rs, ok := deps.ContentStore.(store.RetiredItemStore)
	if !ok || !retires(stream) || len(declared) == 0 {
		return nil, nil
	}
	names := make([]string, 0, len(declared))
	for path := range declared {
		names = append(names, path)
	}
	sort.Strings(names)
	return rs.RetiredAmong(ctx, projectID, names)
}

// applyReturns brings back what main holds as retired of each item the push
// declares or carries, before its blocks are written. The blocks it carries
// then update the rows that hold their translations, and a block that returns
// unchanged writes nothing more.
//
// An item that is not retired is asked too: a block that did not match when the
// file returned stays retired until its words arrive. Every block the push
// carries for an item is matched at once, whichever chunk brought it, and
// everything returns here: the gate judges the push after this, from the rows
// the store then holds, and a block written later that would still bring
// content back fails the push (PushApplier.StoreBlocksForItem).
//
// It returns the items that were retired, and whether any block came back.
func (p *identityPlan) applyReturns(ctx context.Context, tx store.PushApplier, projectID, stream string, staged []stagedGroup) ([]string, bool, error) {
	if !retires(stream) {
		return nil, false, nil
	}
	blocks := map[string][]*model.Block{}
	for _, path := range p.Returns {
		blocks[path] = nil
	}
	for _, g := range staged {
		if g.ItemName != "" {
			blocks[g.ItemName] = append(blocks[g.ItemName], g.Blocks...)
		}
	}
	var returned []string
	moved := false
	for _, path := range slices.Sorted(maps.Keys(blocks)) {
		back, err := tx.ReturnItem(ctx, projectID, path, blocks[path])
		if err != nil {
			return nil, false, fmt.Errorf("return item %q to the source: %w", path, err)
		}
		if back.Retired {
			returned = append(returned, path)
		}
		moved = moved || back.Blocks > 0
	}
	return returned, moved, nil
}

// heldItem is what the venue holds of one item as a push finds it, with the
// retired blocks the push brings back in place.
type heldItem struct {
	// rows are main's rows once the arriving blocks have brought back the
	// retired ones they match, under the keys they return with. Nothing the
	// push carries has been written to them.
	rows []*venue.StoredBlock
	// returned are the rows among them that hold something retired.
	returned []*venue.StoredBlock
}

// heldItemOf reads what the venue holds of one item, for the checks that
// compare what arrives with what is held before the transition
// (keepUndeclaredProperties). arriving is every block the push carries for the
// item. store.PlanReturn decides what comes back, as it does when the push is
// applied, so a row the push brings back keeps its properties too.
//
// movedFrom is the path the venue still holds the item at when the push moves
// it here, and "" when it does not. The mover keeps its own identity, so a
// retired item it replaces is no longer one.
func heldItemOf(ctx context.Context, deps *WorkerDeps, projectID, stream, itemName, movedFrom string, arriving []*model.Block) (heldItem, error) {
	read := func(stream string, q store.BlockQuery) ([]*venue.StoredBlock, error) {
		// The order the store matches in, which decides between two blocks
		// with the same words.
		q.ProjectID, q.Stream, q.Order = projectID, stream, store.BlockOrderDocument
		return deps.ContentStore.GetBlocks(ctx, q)
	}
	live, err := read(stream, store.BlockQuery{ItemName: cmp.Or(movedFrom, itemName)})
	out := heldItem{rows: live}
	rs, ok := deps.ContentStore.(store.RetiredItemStore)
	if err != nil || !ok || !retires(stream) || itemName == "" {
		return out, err
	}
	shelf, err := read(store.StreamRetired, store.BlockQuery{ItemName: itemName})
	if err != nil || len(shelf) == 0 {
		return out, err
	}
	names, err := rs.RetiredAmong(ctx, projectID, []string{itemName})
	if err != nil {
		return out, err
	}

	onMain := make(map[string]*venue.StoredBlock, len(live))
	for _, r := range live {
		onMain[r.ID] = r
	}
	loose := map[string]bool{}
	ids := make([]string, len(shelf))
	for i, r := range shelf {
		ids[i] = r.ID
	}
	for chunk := range slices.Chunk(ids, heldRowLookup) {
		rows, err := read(stream, store.BlockQuery{IDs: chunk})
		if err != nil {
			return out, err
		}
		for _, r := range rows {
			loose[r.ID] = true
			if onMain[r.ID] == nil {
				onMain[r.ID] = r
			}
		}
	}

	retired := heldBlocksOf(shelf)
	plan := store.PlanReturn(len(names) > 0 && movedFrom == "", arriving, heldBlocksOf(live), retired, loose)
	isLive := make(map[string]bool, len(live))
	for _, r := range live {
		isLive[r.ID] = true
	}
	for _, r := range plan {
		row := shelf[r.Retired]
		if r.Into != "" {
			into := onMain[r.Into]
			fillFrom(into, row)
			row = into
		}
		row.SourceID = r.Key
		out.returned = append(out.returned, row)
		if !isLive[row.ID] {
			isLive[row.ID] = true
			out.rows = append(out.rows, row)
		}
	}
	return out, nil
}

// heldRowLookup bounds how many rows one read names by id.
const heldRowLookup = 5000

// heldBlocksOf is what the rows are matched by (store.PlanReturn).
func heldBlocksOf(rows []*venue.StoredBlock) []store.HeldBlock {
	out := make([]store.HeldBlock, len(rows))
	for i, r := range rows {
		out[i] = store.HeldBlock{
			ID: r.ID, Key: r.SourceID, ContentHash: r.ContentHash, ContextHash: r.ContextHash,
		}
	}
	return out
}

// fillFrom gives into each translation it lacks and the retired row has, as
// the store does when it joins the two.
func fillFrom(into, retired *venue.StoredBlock) {
	if into == nil || into.Block == nil || retired.Block == nil {
		return
	}
	auth := retired.Block.Authoritative(model.AuthorityPolicy{})
	for key, edition := range retired.Block.EachEdition {
		if key == auth {
			continue
		}
		if _, held := into.Block.Edition(key); !held {
			into.Block.SetEdition(key, edition)
		}
	}
}

// retiredEvents is the audit record of the files a push found gone: one event
// that names them all, because a push that removes a directory is one act.
// alone says the push changed nothing else, so no push.completed event
// announces it.
func retiredEvents(projectID, actor, pushID, workspaceSlug, correlation string, retired []string, alone bool) []platev.Event {
	if len(retired) == 0 {
		return nil
	}
	data := map[string]string{
		"stream":         mainStream,
		"items":          strings.Join(retired, ","),
		"count":          strconv.Itoa(len(retired)),
		"push_id":        pushID,
		"workspace_slug": workspaceSlug,
		"correlation_id": correlation,
	}
	if alone {
		data[platev.DataRetiredAlone] = "true"
	}
	return []platev.Event{{
		Type:      platev.EventItemsRetired,
		Source:    "sync-worker",
		ProjectID: projectID,
		Actor:     actor,
		Data:      data,
	}}
}
