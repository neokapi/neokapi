package blockstore

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/blockstore"
	"github.com/neokapi/neokapi/core/venue"
)

// pgStore is the adapter over a Postgres content store. It carries the one
// capability the SQLite shape does not: a candidate query that narrows a text
// search to the blocks that may hold the needle, so the search reads a handful
// of blocks rather than the project's whole corpus.
//
// The capability is a type, not a flag, because that is how core/blockstore
// asks for it: EachText probes the Store for TextSearcher and scans when the
// probe fails. A SQLite-backed adapter therefore takes the scan, which is the
// right answer for it: SQLite's group_concat gives no ordering guarantee, and
// without document order a needle straddling two runs cannot be found at all.
type pgStore struct {
	*store
}

var _ blockstore.TextSearcher = (*pgStore)(nil)

// candidatePage is how many candidate block ids one query hands back. It
// bounds the size of a page, never the size of the answer: EachBlockText reads
// page after page, keyed on the block id, until the candidates run out, so a
// term used in more blocks than a page holds is still visited in every one of
// them.
const candidatePage = 5000

// blockPage is how many candidate blocks EachBlockText reads, and so holds, at
// once.
const blockPage = 500

// EachBlockText implements blockstore.TextSearcher over the block_texts
// trigram index, which triggers on blocks and translations keep in step with
// every write (store migration 79).
//
// The query narrows; it does not decide. Every candidate is read back through
// the ordinary block-fetch path and verified against blockstore.BlockTexts —
// the one definition of "the text of a block" — so a hit carries the same text,
// under the same locale key, as the universal scan would report for it.
//
// What the query guarantees is the other direction: no block whose text
// contains the needle is missed. That rules out BlockQuery.Text, whose source
// side tests each run separately and so cannot see a needle straddling an
// inline-code boundary ("faithful **write-back**"), and whose target side is
// ORed with the source side, which would file a source-only match under a
// target locale.
//
// Hits are visited in block id order, one page of blocks at a time; a page is
// dropped before the next is read.
func (s *pgStore) EachBlockText(ctx context.Context, needle string, opts blockstore.TextSearchOptions, fn func(blockstore.TextHit) error) error {
	if needle == "" {
		return nil
	}
	// Nil locales means every locale, so both sides are searched and neither
	// carries a locale list. A non-nil empty set asks for no locale at all, and
	// falls out of the three below as nothing to search.
	locales := opts.CanonicalLocales()
	wantSource := locales == nil || slices.Contains(locales, blockstore.SourceLocale)
	anyTarget := locales == nil
	var wantTargets []string
	for _, l := range locales {
		if l != blockstore.SourceLocale {
			wantTargets = append(wantTargets, l)
		}
	}
	if !wantSource && !anyTarget && len(wantTargets) == 0 {
		return nil
	}

	lowerNeedle := strings.ToLower(needle)
	after := ""
	for {
		ids, collections, err := s.textCandidates(ctx, needle, opts.Collection, after, wantSource, anyTarget, wantTargets, opts.Languages())
		if err != nil {
			return err
		}
		if len(ids) == 0 {
			return nil
		}
		after = ids[len(ids)-1]

		for page := range slices.Chunk(ids, blockPage) {
			if err := s.visitCandidates(ctx, page, collections, lowerNeedle, opts, fn); err != nil {
				return err
			}
		}
		if len(ids) < candidatePage {
			return nil
		}
	}
}

// visitCandidates reads one page of candidate blocks and calls fn for each of
// their texts that holds the needle, in block id order.
func (s *pgStore) visitCandidates(ctx context.Context, ids []string, collections map[string]string, lowerNeedle string, opts blockstore.TextSearchOptions, fn func(blockstore.TextHit) error) error {
	rows, err := s.opts.ContentStore.GetBlocks(ctx, platstore.BlockQuery{
		ProjectID: s.opts.ProjectID,
		Stream:    s.opts.Stream,
		IDs:       ids,
	})
	if err != nil {
		return fmt.Errorf("bowrain/blockstore: read text candidates: %w", err)
	}
	slices.SortFunc(rows, func(a, b *venue.StoredBlock) int { return strings.Compare(a.ID, b.ID) })
	for _, sb := range rows {
		kb := toKBF(sb)
		if kb == nil {
			continue
		}
		// BlockTexts returns the source first and every other edition in key
		// order, the order the scan reports them in, so one corpus answers one
		// query the same way twice.
		for _, bt := range blockstore.BlockTexts(kb) {
			if !opts.Wants(bt.Locale) {
				continue
			}
			if !strings.Contains(strings.ToLower(bt.Text), lowerNeedle) {
				continue
			}
			if err := fn(blockstore.TextHit{
				Hash:       kb.Hash,
				Collection: collections[sb.ID],
				Locale:     bt.Locale,
				Text:       bt.Text,
				Block:      kb,
			}); err != nil {
				return err
			}
		}
	}
	return nil
}

// textCandidates returns one page of the ids of the blocks whose text may hold
// the needle, in id order and after the id given (none for the first page), and
// the collection each was stored under.
//
// The page comes from block_texts: one row per block text, lower-cased, under
// the locale it is filed under (the empty locale for the source). The LIKE is
// served by the trigram index on the text; a text holding a plural or a select
// is a candidate whatever the needle (block_texts.nested), because its text in
// the index is not the branch the reader flattens it to.
//
// Constant SQL fragments carrying $N tokens only; every value binds through
// args, including the collection name and the locale list.
func (s *pgStore) textCandidates(
	ctx context.Context,
	needle, collection, after string,
	wantSource, anyTarget bool,
	wantTargets, languages []string,
) ([]string, map[string]string, error) {
	var args []any
	bind := func(v any) string {
		args = append(args, v)
		return "$" + strconv.Itoa(len(args))
	}
	project := bind(s.opts.ProjectID)
	// One stream's text. The same block id sits on every branch holding it, so
	// an unscoped search returns a hit per branch and the caller cannot tell
	// which one it found.
	stream := bind(s.opts.Stream)
	// The needle is lower-cased by the database, as the text in the index was,
	// so both sides fold case by one rule.
	pattern := "'%' || lower(" + bind(escapeLike(needle)) + ") || '%'"

	inner := []string{
		"bt.project_id = " + project,
		"bt.stream = " + stream,
		"(bt.text LIKE " + pattern + " OR bt.nested)",
	}
	if !anyTarget {
		var sides []string
		if wantSource {
			sides = append(sides, "bt.locale = ''")
		}
		if len(wantTargets) > 0 {
			marks := make([]string, len(wantTargets))
			for i, l := range wantTargets {
				marks[i] = bind(l)
			}
			// The locale column holds the EditionKey text form, so a toned or
			// channelled target is filed under "nb;tone=formal", the key
			// BlockTexts files its text under. A requested key matches its own
			// row, and a requested language also matches the tone and channel
			// editions in it (blockstore.TextSearchOptions.Wants).
			sides = append(sides, "bt.locale IN ("+strings.Join(marks, ",")+")")
			if len(languages) > 0 {
				lmarks := make([]string, len(languages))
				for i, l := range languages {
					lmarks[i] = bind(l)
				}
				sides = append(sides, "(bt.locale <> '' AND split_part(bt.locale, ';', 1) IN ("+strings.Join(lmarks, ",")+"))")
			}
		}
		inner = append(inner, "("+strings.Join(sides, " OR ")+")")
	}
	if after != "" {
		inner = append(inner, "bt.block_id > "+bind(after))
	}

	where := []string{
		"b.project_id = " + project,
		"b.stream = " + stream,
		"b.id IN (SELECT bt.block_id FROM block_texts bt WHERE " + strings.Join(inner, " AND ") + ")",
	}
	if collection != "" {
		where = append(where, "c.name = "+bind(collection))
	}

	// Blocks carry an item name, items carry the collection — the same two hops
	// the block iterator makes, done as a join so a hit can name its collection
	// without a second lookup. Both joins are LEFT: a block written without an
	// item still holds text worth finding, it just has no collection to report.
	// The join to blocks also drops a text row whose block is gone.
	q := `SELECT b.id, COALESCE(c.name, '')
		FROM blocks b
		LEFT JOIN items i ON i.project_id = b.project_id AND i.stream = ` + stream + ` AND i.name = b.item_name
		LEFT JOIN collections c ON c.project_id = b.project_id AND c.id = i.collection_id
		WHERE ` + strings.Join(where, " AND ") + `
		ORDER BY b.id
		LIMIT ` + strconv.Itoa(candidatePage)

	rows, err := s.opts.DB.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, nil, fmt.Errorf("bowrain/blockstore: search block text: %w", err)
	}
	defer rows.Close()

	var ids []string
	collections := map[string]string{}
	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, nil, fmt.Errorf("bowrain/blockstore: scan text candidate: %w", err)
		}
		ids = append(ids, id)
		collections[id] = name
	}
	if err := rows.Err(); err != nil {
		return nil, nil, fmt.Errorf("bowrain/blockstore: iterate text candidates: %w", err)
	}
	return ids, collections, nil
}

// escapeLike makes a needle a literal inside a LIKE pattern: the wildcards and
// the escape character itself match only themselves.
func escapeLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}
