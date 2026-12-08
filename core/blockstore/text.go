package blockstore

import (
	"context"
	"errors"
	"strings"

	"github.com/neokapi/neokapi/core/kbf"
	"github.com/neokapi/neokapi/core/model"
)

// SourceLocale is the locale key a block's own text is filed under. It is empty
// on purpose: a block cache holds no opinion about which language its source is
// in; the recipe does. It is kbf.SourceEdition, the key a block files the
// edition it was read in under, and every other edition is filed under its own
// edition key.
const SourceLocale = kbf.SourceEdition

// BlockText is one block's plain text in one locale.
type BlockText struct {
	// Locale is SourceLocale for the block's source text, or the canonical
	// edition key of another edition: a locale id, with a tone or a channel
	// where the edition has one ("nb", "en;channel=short").
	Locale string
	// Text is the flattened plain text: placeholders contribute their
	// equivalent, paired codes contribute their content, plural and select
	// constructs contribute their 'other' branch. It is what a reader of the
	// rendered content would see, which is the text a term occurs in.
	Text string
}

// BlockTexts returns the block's plain text per edition: the source first, then
// each other edition that carries any, in the order of its key. Empty texts are
// omitted: there is nothing to index or search in them. A translation filed
// under no language has no key to be found under, so it is not among them, and
// neither is an edition under a key kbf.ReadKey refuses: the key its text would
// shorten to belongs to another edition, whose text it would be filed beside.
//
// This is the one definition of "the text of a block" the search index, the
// in-memory scan and the occurrence query all share, so a match found by one is
// found by the others.
func BlockTexts(b *Block) []BlockText {
	if b == nil {
		return nil
	}
	keys := b.TargetKeys()
	out := make([]BlockText, 0, 1+len(keys))
	if src := model.FlattenRuns(b.SourceRuns()); src != "" {
		out = append(out, BlockText{Locale: SourceLocale, Text: src})
	}
	for _, key := range keys {
		ek, err := kbf.ReadKey(key)
		if err != nil {
			continue
		}
		if txt := model.FlattenRuns(b.Editions[key].Runs); txt != "" {
			// Canonical, the form every locale filter asks in.
			out = append(out, BlockText{Locale: kbf.KeyText(ek), Text: txt})
		}
	}
	return out
}

// TextSearchOptions narrows a block-text search.
type TextSearchOptions struct {
	// Collection restricts the search to one collection. Empty means all.
	Collection string
	// Locales restricts the search to these locale keys, where the empty
	// string means the source text (SourceLocale). A language also takes the
	// tone and channel editions in it ("nb" takes "nb;tone=formal"); a full
	// edition key takes that edition alone. Nil means every locale.
	Locales []string
	// Limit caps the number of hits a search returns. A search that returns
	// hits never returns more than MaxTextHits: zero, or a larger value, means
	// MaxTextHits. EachText visits every hit and ignores it.
	Limit int
}

// MaxTextHits is the most hits one search returns, whatever its Limit. Each hit
// carries its block, so an answer with no ceiling holds as many blocks as the
// needle matches, which for a common word in a large project is most of the
// project. A caller that needs every match (a count, the occurrence graph)
// visits them with EachText, which holds one at a time.
const MaxTextHits = 5000

// limit is the number of hits a search that returns them may hold.
func (o TextSearchOptions) limit() int {
	if o.Limit <= 0 || o.Limit > MaxTextHits {
		return MaxTextHits
	}
	return o.Limit
}

// Wants reports whether text filed under locale, a BlockText.Locale, passes
// the locale filter.
func (o TextSearchOptions) Wants(locale string) bool {
	if o.Locales == nil {
		return true
	}
	language, _, qualified := strings.Cut(locale, ";")
	for _, l := range o.CanonicalLocales() {
		if l == locale || (qualified && l != SourceLocale && l == language) {
			return true
		}
	}
	return false
}

// CanonicalLocales returns the locale filter with every entry in canonical
// form, the form BlockTexts files a text under: a locale normalized, and an
// edition key with a tone or a channel in its canonical text form. Nil stays
// nil (no filter) and the source key stays the empty string. An entry
// kbf.ReadKey refuses is kept as given, so it matches no text rather than the
// shorter key it would read as.
func (o TextSearchOptions) CanonicalLocales() []string {
	if o.Locales == nil {
		return nil
	}
	out := make([]string, len(o.Locales))
	for i, l := range o.Locales {
		if strings.Contains(l, ";") {
			out[i] = l
			if ek, err := kbf.ReadKey(l); err == nil {
				out[i] = kbf.KeyText(ek)
			}
			continue
		}
		out[i] = string(model.NormalizeLocale(model.LocaleID(l)))
	}
	return out
}

// Languages returns the entries of the locale filter that name a language
// alone, canonical: the ones that also take the tone and channel editions in
// that language. Nil when there is no filter.
func (o TextSearchOptions) Languages() []string {
	if o.Locales == nil {
		return nil
	}
	var out []string
	for _, l := range o.CanonicalLocales() {
		if l != SourceLocale && !strings.Contains(l, ";") {
			out = append(out, l)
		}
	}
	return out
}

// TextHit is one block's text in one locale, matched by a text search.
type TextHit struct {
	// Hash is the block's durable content key.
	Hash string
	// Collection is the collection the block was stored under, where the
	// store can derive it. A scanned store reads blocks through the session
	// API, which carries no collection, so it reports only the collection the
	// search was filtered to — empty when it was not filtered.
	Collection string
	// Locale is SourceLocale for source text, or the edition key the text was
	// filed under (BlockText.Locale): a locale id, with a tone or a channel
	// where the edition has one ("nb", "nb;tone=formal"). The language is the
	// part before the first ';'.
	Locale string
	// Text is the matched text, verbatim.
	Text string
	// Block is the block itself, so a caller can name and place the hit
	// without a second round trip.
	Block *Block
}

// TextSearcher is the optional capability of finding blocks by the text inside
// them without reading every block. The SQLite store implements it over an FTS5
// trigram index; stores that do not are scanned instead (see EachText).
//
// It is a CANDIDATE filter, not a matcher. An implementation may visit hits
// whose text does not in fact contain the needle (a trigram index matches on
// three-character grams and an index is allowed to be approximate), so callers
// verify the text themselves. What it may never do is miss a block whose text
// contains the needle case-insensitively.
//
// EachBlockText calls fn once per hit, in a stable order, and stops at the
// first error fn returns, returning it. The hit's Block is valid during the
// call only: an implementation holds no more than a bounded page of blocks at a
// time, whatever the number of hits, and fn keeps what it needs from a hit
// rather than the hit. opts.Limit is ignored.
type TextSearcher interface {
	EachBlockText(ctx context.Context, needle string, opts TextSearchOptions, fn func(TextHit) error) error
}

// errStop ends a visit early once a search has the hits it can return.
var errStop = errors.New("blockstore: enough hits")

// EachText visits every block text that may contain needle,
// case-insensitively, holding one page of blocks at a time. It uses the
// store's own index when it has one and otherwise scans every block, as the
// in-memory store a streaming flow uses does. Both paths visit the same hits
// for the same corpus; only the work differs.
//
// An empty needle matches nothing, since every text would qualify.
func EachText(ctx context.Context, store Store, needle string, opts TextSearchOptions, fn func(TextHit) error) error {
	if needle == "" || store == nil {
		return nil
	}
	if s, ok := store.(TextSearcher); ok {
		return s.EachBlockText(ctx, needle, opts, fn)
	}
	return scanText(ctx, store, needle, opts, fn)
}

// TextPage is the answer to a search that returns hits: at most the search's
// limit of them, and whether more matched than it holds.
type TextPage struct {
	Hits []TextHit
	// Truncated reports that the needle matched more texts than Hits holds.
	Truncated bool
}

// SearchTextPage returns the first hits for needle, up to opts.Limit and never
// more than MaxTextHits, and says whether there were more.
func SearchTextPage(ctx context.Context, store Store, needle string, opts TextSearchOptions) (TextPage, error) {
	limit := opts.limit()
	var page TextPage
	err := EachText(ctx, store, needle, opts, func(h TextHit) error {
		if len(page.Hits) == limit {
			page.Truncated = true
			return errStop
		}
		page.Hits = append(page.Hits, h)
		return nil
	})
	if err != nil && !errors.Is(err, errStop) {
		return TextPage{}, err
	}
	return page, nil
}

// SearchText returns the first hits for needle, up to opts.Limit and never
// more than MaxTextHits. SearchTextPage says whether the answer is complete;
// EachText visits every hit.
func SearchText(ctx context.Context, store Store, needle string, opts TextSearchOptions) ([]TextHit, error) {
	page, err := SearchTextPage(ctx, store, needle, opts)
	return page.Hits, err
}

// scanText is the universal fallback: read every block, flatten it, visit the
// texts that contain the needle.
func scanText(ctx context.Context, store Store, needle string, opts TextSearchOptions, fn func(TextHit) error) error {
	sess, err := store.Begin(ctx)
	if err != nil {
		return err
	}
	defer sess.Close()

	lowerNeedle := strings.ToLower(needle)
	for b, err := range sess.Blocks(BlockFilter{Collection: opts.Collection}) {
		if err != nil {
			return err
		}
		for _, bt := range BlockTexts(b) {
			if !opts.Wants(bt.Locale) {
				continue
			}
			if !strings.Contains(strings.ToLower(bt.Text), lowerNeedle) {
				continue
			}
			if err := fn(TextHit{
				Hash:       b.Hash,
				Collection: opts.Collection,
				Locale:     bt.Locale,
				Text:       bt.Text,
				Block:      b,
			}); err != nil {
				return err
			}
		}
	}
	return nil
}
