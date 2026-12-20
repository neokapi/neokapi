package jobs

import (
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

// heldRowLookup bounds how many rows one read names by id.
const heldRowLookup = 5000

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
