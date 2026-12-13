package source

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/neokapi/neokapi/core/change/filehome"
	"github.com/neokapi/neokapi/core/ref/refcache"
	"github.com/neokapi/neokapi/core/storage/filelock"
	bowrainconn "github.com/neokapi/neokapi/core/venue/connector"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
	bproject "github.com/neokapi/neokapi/host/venue/project"
)

// A pull writes every translation it can and keeps the ones the change
// service refuses. The server's change feed is forward-only, so the project's
// position cannot stay behind for one translation without every translation
// after it being sent again on each pull. The refused translation is kept in
// the sync cache instead (bproject.SyncCache.Unwritten), as the server sent
// it, and each later pull of its language tries it again.

// The kept translations and the position are two files, and the position
// must never stand past a translation the list has lost. So everything that
// writes them holds one lock, on the sync cache's file. A pull holds it from
// reading the position to saving both, and reads both again once it holds it.
// Only a pull changes the list. Every other save writes the list the file
// holds (saveSyncState), which a pull by another connector may have written
// after this one loaded its cache.

// Every other field of the sync cache is saved the same way: as the file
// holds it unless this connector changed it (bproject.MergeSyncCache).

// heldStream names a stream among the held translations.
func heldStream(stream string) string { return cmp.Or(stream, "main") }

// lockSyncState takes the lock on the checkout's sync state and returns the
// function that gives it back.
func (c *BowrainSourceConnector) lockSyncState(ctx context.Context) (func(), error) {
	return heldLock(filehome.Lock(ctx, bproject.SyncCachePathFor(c.project.Layout)))
}

// closeLockBound is how long Close waits for the sync lock
// (filehome.LockWaitBound). A test shortens it.
var closeLockBound = filehome.LockWaitBound

// heldLock turns a lock that was taken into the function that gives it back.
func heldLock(l *filelock.Lock, err error) (func(), error) {
	if err != nil {
		return nil, fmt.Errorf("take the lock on the checkout's sync state: %w", err)
	}
	return func() {
		l.Unlock()
		_ = l.Close()
	}, nil
}

// readSyncState brings this connector up to what the checkout's files hold,
// for a caller that holds the sync lock. Another connector, or a command such
// as kapi auth claim, may have saved them since this one loaded them.
//
// Every field of the sync cache is settled by bproject.MergeSyncCache: a
// field this connector did not change as the file holds it. The kept
// translations are therefore the file's unless this connector's pull changed
// them, and a pull reads them here first. The terms snapshot this connector
// set is its own, because it belongs with the terms identity in the ref file.
// Every field of the ref file is settled by its own rule (refcache.Merge).
func (c *BowrainSourceConnector) readSyncState() {
	disk := bproject.LoadSyncCache(c.project.Layout)
	merged := bproject.MergeSyncCache(c.cacheRead, c.cache, disk)
	if c.baselineSet {
		merged.ConceptBaseline = c.cache.ConceptBaseline
	}
	*c.cache = *merged
	c.noteCache()
	c.settleRefs()
}

// noteCache records the sync cache as this connector holds it now, which is
// what it has just read from the file or saved to it.
func (c *BowrainSourceConnector) noteCache() {
	c.cacheRead = c.cache.Clone()
}

// settleRefs replaces the refs this connector holds with the ones to save: a
// field it did not change as the ref file holds it, and a field it changed by
// that field's rule (refcache.Merge).
func (c *BowrainSourceConnector) settleRefs() {
	if c.refs == nil {
		return
	}
	file := refcache.Load(c.project.Layout, c.refs.ServerURL, c.refs.ProjectID)
	*c.refs = *refcache.Merge(c.refsRead, c.refs, file)
	c.noteRefs()
}

// noteRefs records the refs as this connector holds them now, which is what
// it has just read from the ref file or saved to it.
func (c *BowrainSourceConnector) noteRefs() {
	c.refsRead = c.refs.Clone()
}

// saveSyncState saves the sync cache and the refs under the sync lock.
func (c *BowrainSourceConnector) saveSyncState(ctx context.Context) error {
	unlock, err := c.lockSyncState(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	return c.saveLocked()
}

// saveSyncStateOnClose is saveSyncState for Close, which has no context to
// give: it waits for the lock while a pull or a push holds it, for at most
// closeLockBound. A lock still held then is reported as a save that
// did not happen: this connector's position is not recorded, so the next
// pull or push starts from the position saved before it.
func (c *BowrainSourceConnector) saveSyncStateOnClose() error {
	unlock, err := heldLock(filehome.LockWithin(bproject.SyncCachePathFor(c.project.Layout), closeLockBound))
	if errors.Is(err, filelock.ErrStillHeld) {
		return fmt.Errorf("could not save the checkout's sync state: another kapi command held its lock for more than %s; "+
			"the next pull or push starts from the position saved before this one: %w", closeLockBound, err)
	}
	if err != nil {
		return err
	}
	defer unlock()
	return c.saveLocked()
}

// saveLocked saves the sync cache and the refs, for a caller that holds the
// sync lock and is not a pull. It first brings this connector up to what the
// files hold (readSyncState), so it saves what it changed and nothing it only
// loaded.
func (c *BowrainSourceConnector) saveLocked() error {
	c.readSyncState()
	if err := c.cache.Save(c.project.Layout); err != nil {
		return fmt.Errorf("save sync cache: %w", err)
	}
	if err := c.refs.Save(c.project.Layout); err != nil {
		return fmt.Errorf("save freshness refs: %w", err)
	}
	return nil
}

// heldEditions is what one pull does with the translations held for its
// stream: the ones it tries again, the ones it leaves, the ones it refuses,
// and the ones it can no longer try.
type heldEditions struct {
	// blocks are the held translations the pull tries again, as blocks the
	// server sent.
	blocks []apiclient.SyncBlock
	// untried are the held translations in a language the pull does not
	// write, which stay held.
	untried []bproject.HeldEdition
	// refused are the translations the pull could not write.
	refused []bproject.HeldEdition
	// lost are the held translations whose block was not kept with them, or
	// no longer reads. The pull cannot try them again, so it reports each one
	// and holds it no longer.
	lost []bproject.HeldEdition
	// withheld are the translations of a file the pull did not write because
	// it refused another translation of the file, and the file is missing.
	// Each is written with the file once the refused one can be, so none is
	// held.
	withheld []bowrainconn.UnwrittenEdition
}

// withhold reports the translation into locale of each block in keys as
// unwritten, except the ones the pull refused: file is missing because the
// pull refused the translations in refused, and every other translation the
// file holds is missing with it.
func (h *heldEditions) withhold(keys []string, refused []refusedEdition, file, locale string) {
	names := make([]string, 0, len(refused))
	for _, r := range refused {
		names = append(names, r.block)
	}
	reason := fmt.Sprintf("%s was not written, because the translation of %s could not be written; it is written with this translation once that one can be",
		file, blockList(names))
	for _, k := range keys {
		if slices.Contains(names, k) {
			continue
		}
		h.withheld = append(h.withheld, bowrainconn.UnwrittenEdition{File: file, Block: k, Language: locale, Reason: reason})
	}
}

// blockList names the blocks in keys for a reason: "block note", or
// "blocks note and title", or "blocks a, b and c".
func blockList(keys []string) string {
	switch len(keys) {
	case 1:
		return "block " + keys[0]
	case 2:
		return "blocks " + keys[0] + " and " + keys[1]
	default:
		return "blocks " + strings.Join(keys[:len(keys)-1], ", ") + " and " + keys[len(keys)-1]
	}
}

// newHeldEditions sorts what was held into what a pull of locales tries
// again and what it leaves. A pull that replays the feed tries none and
// leaves none: the server sends every translation again.
func newHeldEditions(was []bproject.HeldEdition, locales []string, replay bool) *heldEditions {
	h := &heldEditions{}
	if replay {
		return h
	}
	for _, e := range was {
		if !slices.Contains(locales, e.Language) {
			h.untried = append(h.untried, e)
			continue
		}
		var sb apiclient.SyncBlock
		if err := json.Unmarshal(e.Block, &sb); err != nil || len(sb.Targets[e.Language]) == 0 {
			h.lost = append(h.lost, e)
			continue
		}
		h.blocks = append(h.blocks, sb)
	}
	return h
}

// refuse keeps the translation into locale that r names, from the blocks of
// its item, for the next pull. file is the translation's file.
func (h *heldEditions) refuse(blocks []apiclient.SyncBlock, r refusedEdition, file, locale string) {
	e := bproject.HeldEdition{File: file, Language: locale, Key: r.block, Reason: r.why()}
	if r.hold != nil {
		e.Rule = r.hold.Rule
	}
	// The last block that holds the translation is the one the pull tried:
	// a block the server sent after a held one takes its place.
	for _, sb := range slices.Backward(blocks) {
		segments, ok := sb.Targets[locale]
		if !ok || targetMatchKey(sb.Name, sb.SourceText) != r.match {
			continue
		}
		sb.Targets = map[string][]apiclient.SyncSegment{locale: segments}
		if data, err := json.Marshal(sb); err == nil {
			e.Block = data
		}
		break
	}
	h.refused = append(h.refused, e)
}

// kept is everything held once the pull is done.
func (h *heldEditions) kept() []bproject.HeldEdition {
	return append(slices.Clone(h.untried), h.refused...)
}

// lostReason says why a held translation leaves the list unwritten, after
// the reason it was refused for.
const lostReason = "; kept from an earlier pull without the block the server sent, so it cannot be tried again and is no longer held. " +
	"The server sends it again when it changes, or on a pull that replays the feed (kapi pull --force)"

// unwritten reports the translations the pull could not write, in order of
// file, block and language: the ones it refused, the ones it held and can no
// longer try, and the other translations of a file it did not write. The ones
// the pull gate held back are reported apart (gated).
func (h *heldEditions) unwritten() []bowrainconn.UnwrittenEdition {
	out := slices.Clone(h.withheld)
	for _, e := range h.refused {
		if e.Rule == "" {
			out = append(out, bowrainconn.UnwrittenEdition{File: e.File, Block: e.Key, Language: e.Language, Reason: e.Reason})
		}
	}
	for _, e := range h.lost {
		out = append(out, bowrainconn.UnwrittenEdition{File: e.File, Block: e.Key, Language: e.Language, Reason: e.Reason + lostReason})
	}
	return sortedEditions(out)
}

// gated reports the translations the pull gate held back, in order of file,
// block and language. Each is tried again on the next pull of its language,
// and none makes the pull fail.
func (h *heldEditions) gated() []bowrainconn.UnwrittenEdition {
	var out []bowrainconn.UnwrittenEdition
	for _, e := range h.refused {
		if e.Rule != "" {
			out = append(out, bowrainconn.UnwrittenEdition{File: e.File, Block: e.Key, Language: e.Language, Reason: e.Reason, Rule: e.Rule})
		}
	}
	return sortedEditions(out)
}

// sortedEditions sorts out by file, block and language, and is nil when out
// is empty.
func sortedEditions(out []bowrainconn.UnwrittenEdition) []bowrainconn.UnwrittenEdition {
	if len(out) == 0 {
		return nil
	}
	slices.SortFunc(out, func(a, b bowrainconn.UnwrittenEdition) int {
		return cmp.Or(cmp.Compare(a.File, b.File), cmp.Compare(a.Block, b.Block), cmp.Compare(a.Language, b.Language))
	})
	return out
}
