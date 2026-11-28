package source

import (
	"cmp"
	"encoding/json"
	"slices"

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

// heldStream names a stream among the held translations.
func heldStream(stream string) string { return cmp.Or(stream, "main") }

// heldEditions is what one pull does with the translations held for its
// stream: the ones it tries again, the ones it leaves, and the ones it
// refuses.
type heldEditions struct {
	// blocks are the held translations the pull tries again, as blocks the
	// server sent.
	blocks []apiclient.SyncBlock
	// untried are the held translations in a language the pull does not
	// write, which stay held.
	untried []bproject.HeldEdition
	// refused are the translations the pull could not write.
	refused []bproject.HeldEdition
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
		var sb apiclient.SyncBlock
		switch {
		case !slices.Contains(locales, e.Language):
			h.untried = append(h.untried, e)
		case json.Unmarshal(e.Block, &sb) == nil:
			h.blocks = append(h.blocks, sb)
		}
	}
	return h
}

// refuse keeps the translation into locale that r names, from the blocks of
// its item, for the next pull. file is the translation's file.
func (h *heldEditions) refuse(blocks []apiclient.SyncBlock, r refusedEdition, file, locale string) {
	e := bproject.HeldEdition{File: file, Language: locale, Key: r.block, Reason: r.reason.Error()}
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

// unwritten reports the translations the pull could not write, in order of
// file, block and language.
func (h *heldEditions) unwritten() []bowrainconn.UnwrittenEdition {
	if len(h.refused) == 0 {
		return nil
	}
	out := make([]bowrainconn.UnwrittenEdition, 0, len(h.refused))
	for _, e := range h.refused {
		out = append(out, bowrainconn.UnwrittenEdition{File: e.File, Block: e.Key, Language: e.Language, Reason: e.Reason})
	}
	slices.SortFunc(out, func(a, b bowrainconn.UnwrittenEdition) int {
		return cmp.Or(cmp.Compare(a.File, b.File), cmp.Compare(a.Block, b.Block), cmp.Compare(a.Language, b.Language))
	})
	return out
}
