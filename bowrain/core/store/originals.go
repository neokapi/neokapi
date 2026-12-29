package store

import (
	"slices"

	"github.com/neokapi/neokapi/core/model"
)

// OriginalsQuery sets which originals EachOriginal reads, and the languages it
// looks for open work in.
type OriginalsQuery struct {
	ProjectID string
	// Stream is the stream to read. Empty is the default one.
	Stream string
	// Items limits the read to the originals of these items. Nil reads every
	// item.
	Items []string
	// Languages are the languages the originals are translated into.
	Languages []model.LocaleID
}

// OriginalState is what EachOriginal reads about a block beside its original.
type OriginalState struct {
	// Open is false when no translation is due: each language of the query has
	// one with text, all were made from the present original, and no decision
	// rejects one or was made about an earlier original. It is true for every
	// other block, including some with no work, so a caller that counts work
	// reads those in full (GetBlocks) and applies its own test. A query without
	// languages asks for the originals alone, and Open is false for each.
	Open bool
	// Position is the block's place in its item, counted from 1, or 0 for a
	// block that no push or upload has placed. Blocks at one position are in the
	// order of their ids, as in a listing in document order (BlockOrderDocument).
	Position int
}

// LanguageKeys returns the languages of the query as a translation of the
// language itself, in no tone or channel, is filed under them, and the number
// of translations an original has when every language has one. A language that
// is spelled otherwise than its translations are filed has no key, so each of
// its originals has open work and is read in full.
func (q OriginalsQuery) LanguageKeys() (keys []string, all int) {
	seen := map[model.LocaleID]bool{}
	for _, l := range q.Languages {
		if seen[l] {
			continue
		}
		seen[l] = true
		if key, err := model.Variant(l).MarshalText(); err == nil && l == model.NormalizeLocale(l) {
			keys = append(keys, string(key))
		}
	}
	slices.Sort(keys)
	return keys, len(seen)
}
