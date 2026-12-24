package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"
	"time"

	"github.com/neokapi/neokapi/bowrain/core/store"
	bowsync "github.com/neokapi/neokapi/bowrain/sync"
	"github.com/neokapi/neokapi/core/venue"
)

// An overlay (#4487) holds only what differs from main. A preview push
// declares the whole tree it read. Before it is applied, each declared item
// equal to main's is dropped from the push. An item the overlay takes for the
// first time is copied from main first, so the blocks the change leaves alone
// keep main's translations. What the overlay held of an item that now equals
// main, or that the push no longer declares, goes. The items of main the push
// no longer declares are the change's removals, kept as a stream property.

// overlayChange is what a preview push changes relative to main.
type overlayChange struct {
	// same names the declared items equal to main, which the push does not
	// write.
	same map[string]bool
	// Removed are the items of main the push no longer declares.
	Removed []string
}

// keep returns the staged groups of the items that differ from main.
func (c *overlayChange) keep(staged []stagedGroup) []stagedGroup {
	out := staged[:0:0]
	for _, g := range staged {
		if !c.same[g.ItemName] {
			out = append(out, g)
		}
	}
	return out
}

// overlayDifferences narrows a preview push to what differs from main. It
// rewrites manifest.Tree to the differing items, deletes from the overlay
// what it should no longer hold, and copies from main each differing item the
// overlay does not hold yet. It runs before the push is staged, so a block the
// producer did not send because main holds it is in the overlay when staging
// looks for it.
func overlayDifferences(ctx context.Context, deps *WorkerDeps, projectID, stream string, manifest *syncPushManifest) (*overlayChange, error) {
	overlays, ok := store.Overlays(deps.ContentStore)
	if !ok {
		return nil, errors.New("this content store keeps no overlay streams")
	}
	engine := bowsync.NewDiffEngine(deps.ContentStore, deps.SyncCache)
	main, err := engine.LoadTree(ctx, projectID, "main", nil)
	if err != nil {
		return nil, fmt.Errorf("read main's tree: %w", err)
	}
	held, err := engine.LoadTree(ctx, projectID, stream, nil)
	if err != nil {
		return nil, fmt.Errorf("read the overlay's tree: %w", err)
	}
	scoped := len(manifest.Scope) > 0
	declared := manifest.Tree

	same := map[string]bool{}
	for path, ti := range declared {
		if m, ok := main[path]; ok && sameAsMain(m, ti) {
			same[path] = true
		}
	}

	change := &overlayChange{same: same}
	if scoped {
		for path := range main {
			if _, ok := declared[path]; !ok && manifest.Scope.Covers(path) {
				change.Removed = append(change.Removed, path)
			}
		}
		sort.Strings(change.Removed)
	}

	// What the overlay should no longer hold.
	for _, path := range slices.Sorted(maps.Keys(held)) {
		_, declaredNow := declared[path]
		gone := !declaredNow && scoped && manifest.Scope.Covers(path)
		if same[path] || gone {
			if err := deps.ContentStore.DeleteItem(ctx, projectID, stream, path); err != nil {
				return nil, fmt.Errorf("drop %q from the overlay: %w", path, err)
			}
		}
	}

	// The differing items the overlay takes for the first time start as
	// main's copy.
	var fresh []string
	narrowed := make(venue.Tree, len(declared))
	for path, ti := range declared {
		if same[path] {
			continue
		}
		narrowed[path] = ti
		if _, ok := held[path]; !ok {
			if _, inMain := main[path]; inMain {
				fresh = append(fresh, path)
			}
		}
	}
	sort.Strings(fresh)
	if err := overlays.CopyItemsFromParent(ctx, projectID, stream, fresh); err != nil {
		return nil, err
	}
	manifest.Tree = narrowed
	return change, nil
}

// clearContentHead removes the overlay's content head before a preview's
// content lands, so an overlay whose drafting is bound to a head drafts
// nothing while its content is changing. A failure fails the push.
func clearContentHead(ctx context.Context, deps *WorkerDeps, projectID, stream string) error {
	overlays, ok := store.Overlays(deps.ContentStore)
	if !ok {
		return errors.New("this server keeps no overlay streams")
	}
	return overlays.SetStreamProperties(ctx, projectID, stream, nil, []string{store.StreamPropertyContentHead})
}

// recordOverlay keeps the overlay's removals, the time of its latest
// preview and the head its content was built from on the overlay stream. It
// changes those properties alone, so it never undoes a change to the
// overlay's drafting made while the push ran. A failure is logged by the
// caller: the content landed, the overlay drafts nothing while its content
// head is missing, and the next preview records them again.
func recordOverlay(ctx context.Context, deps *WorkerDeps, projectID, stream string, removed []string, head string, now time.Time) error {
	overlays, ok := store.Overlays(deps.ContentStore)
	if !ok {
		return errors.New("this server keeps no overlay streams")
	}
	if removed == nil {
		removed = []string{}
	}
	raw, err := json.Marshal(removed)
	if err != nil {
		return err
	}
	set := map[string]string{
		store.StreamPropertyRemoved:     string(raw),
		store.StreamPropertyPreviewedAt: now.UTC().Format(time.RFC3339),
	}
	if head != "" {
		set[store.StreamPropertyContentHead] = head
	}
	return overlays.SetStreamProperties(ctx, projectID, stream, set, nil)
}

// sameAsMain reports whether a declared item holds what main holds: blocks
// with the same source text and, when the producer declared it, the same
// context. Blocks are compared by hash, because a block the overlay held under
// a key of its own is main's again when its text returns to main's. Order is
// left out, since a reorder changes no translation, and so is the source
// revision, because each push names its own.
//
// Main lists a block twice when somebody changed its source on the server: as
// it is stored, and as main's file last pushed it (bowsync.LoadTree). The
// change leaves the block alone when it holds either. The blocks main lists
// once are matched first. Two blocks listed twice that share a text can still
// miss a match, which only makes the overlay hold a copy of the item.
func sameAsMain(main, declared venue.TreeItem) bool {
	withContext := len(declared.Context) == len(declared.Content) && len(main.Context) == len(main.Content)
	var once, twice [][2][2]string
	for i := 0; i < len(main.Content); i++ {
		stored := blockHashes(main.Content[i], main.Context, i, withContext)
		if i+1 < len(main.Keys) && main.Keys[i] == main.Keys[i+1] {
			i++
			twice = append(twice, [2][2]string{stored, blockHashes(main.Content[i], main.Context, i, withContext)})
			continue
		}
		once = append(once, [2][2]string{stored, stored})
	}
	if len(once)+len(twice) != len(declared.Content) {
		return false
	}
	held := make(map[[2]string]int, len(declared.Content))
	for i, c := range declared.Content {
		held[blockHashes(c, declared.Context, i, withContext)]++
	}
	for _, versions := range append(once, twice...) {
		k := versions[0]
		if held[k] == 0 {
			k = versions[1]
		}
		if held[k] == 0 {
			return false
		}
		held[k]--
	}
	return true
}

// blockHashes is the comparison key of one block in sameAsMain: its content
// hash and, when both sides carry one per block, its context hash.
func blockHashes(content string, context []string, i int, withContext bool) [2]string {
	if withContext {
		return [2]string{content, context[i]}
	}
	return [2]string{content}
}
