package memory

import (
	"cmp"
	"context"
	"slices"

	"github.com/neokapi/neokapi/core/model"
)

// Candidates returns the queries one lookup puts to the store. The queries
// remember the entries they loaded, so each lookup takes its own.
func (tm *SQLiteStore) Candidates() CandidateSource {
	return CandidateSource{
		Exact:           tm.exactTiers(),
		FuzzyCandidates: tm.queryFuzzyCandidates,
		Cosmetic:        tm.queryCosmeticCandidates,
	}
}

// Preview answers an automatic fill's lookup as a content memory would after a
// write that has not been made: the entries of the write are held in memory,
// over the store they would go into. The store is read and never written, and
// the ranking is the store's own (TieredLookup).
type Preview struct {
	candidates func() CandidateSource
	entries    map[string]Entry
	keys       map[previewKey][]string
	hidden     map[string]bool
}

// previewKey is one key a candidate query asks for: the column, the locale and
// the value.
type previewKey struct {
	column string
	locale model.LocaleID
	value  string
}

// cosmeticColumn names the cosmetic key among the columns of a previewKey.
const cosmeticColumn = "cosmetic_key"

// NewPreview is a content memory with written put into it and the entries
// deleted names taken out. candidates is the memory's own (Candidates), or nil
// for a memory that does not exist yet. An entry of written replaces the one
// the store holds under its id, and carries every variant that one keeps.
func NewPreview(candidates func() CandidateSource, written []Entry, deleted []string) *Preview {
	p := &Preview{
		candidates: candidates,
		entries:    make(map[string]Entry, len(written)),
		keys:       map[previewKey][]string{},
		hidden:     make(map[string]bool, len(written)+len(deleted)),
	}
	for _, id := range deleted {
		p.hidden[id] = true
	}
	for _, e := range written {
		e = cloneEntry(e)
		NormalizeEntryLocales(&e)
		p.hidden[e.ID] = true
		p.entries[e.ID] = e
		for locale, k := range buildVariantKeys(e) {
			for column, value := range map[string]string{
				"plain": k.plain, "struct_key": k.structural, "general_key": k.generalized, cosmeticColumn: k.cosmetic,
			} {
				at := previewKey{column, locale, value}
				p.keys[at] = append(p.keys[at], e.ID)
			}
		}
	}
	return p
}

// ReuseLookup answers for source as the memory's own Lookup would after the
// write, when an automatic fill asks from point (ReuseOptions).
func (p *Preview) ReuseLookup(ctx context.Context, source *model.Block, sourceLocale, targetLocale model.LocaleID, point string) ([]Match, error) {
	if source == nil {
		return nil, nil
	}
	runs := source.SourceRuns()
	if len(runs) == 0 {
		return nil, nil
	}
	var base CandidateSource
	if p.candidates != nil {
		base = p.candidates()
	}
	// An automatic fill finds every answer by a key, so no query for similar
	// texts is needed.
	return TieredLookup(ctx,
		NormalizeText(model.FlattenRuns(runs)),
		NormalizeText(model.RunsStructuralText(runs)),
		NormalizeText(model.RunsGeneralizedText(runs)),
		ExtractEntityAnnotations(source), sourceLocale, targetLocale, ApplyDefaults(ReuseOptions(point)), CandidateSource{
			Exact: func(ctx context.Context, column, key string, sourceLocale model.LocaleID, opts LookupOptions) ([]Entry, error) {
				var held []Entry
				if base.Exact != nil {
					var err error
					if held, err = base.Exact(ctx, column, key, sourceLocale, opts); err != nil {
						return nil, err
					}
				}
				return p.over(held, column, key, sourceLocale), nil
			},
			Cosmetic: func(ctx context.Context, key string, sourceLocale model.LocaleID, opts LookupOptions) ([]Entry, error) {
				var held []Entry
				if base.Cosmetic != nil {
					var err error
					if held, err = base.Cosmetic(ctx, key, sourceLocale, opts); err != nil {
						return nil, err
					}
				}
				return p.over(held, cosmeticColumn, key, sourceLocale), nil
			},
		})
}

// over is held as the write leaves it: without the entries it replaces or
// takes out, and with its own under the key asked for, in id order.
func (p *Preview) over(held []Entry, column, key string, locale model.LocaleID) []Entry {
	out := make([]Entry, 0, len(held))
	for _, e := range held {
		if !p.hidden[e.ID] {
			out = append(out, e)
		}
	}
	for _, id := range p.keys[previewKey{column, locale, key}] {
		out = append(out, p.entries[id])
	}
	slices.SortFunc(out, func(a, b Entry) int { return cmp.Compare(a.ID, b.ID) })
	return out
}
