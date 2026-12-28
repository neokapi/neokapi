package memory

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/neokapi/neokapi/bowrain/observe"
	"github.com/neokapi/neokapi/bowrain/storage"
	"github.com/neokapi/neokapi/core/edit"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/panics"
	fw "github.com/neokapi/neokapi/memory"
)

// cosmeticBackfills holds the backfill running for each store and workspace
// in this process, so a workspace opened again while one runs waits on it
// rather than starting another.
var cosmeticBackfills sync.Map // "<db>/<workspace>" → chan struct{}

// beforeCosmeticBackfill, when set, runs at the start of each backfill. A
// test holds it to show the store opens before the backfill ends.
var beforeCosmeticBackfill atomic.Pointer[func()]

// startCosmeticBackfill fills, in the background, the cosmetic key of the
// workspace's variants written before the column existed. Until a row has its
// key it only misses the cosmetic tier of the recycle pass, so opening the
// store does not wait: a large workspace takes seconds to fill.
func (tm *PostgresStore) startCosmeticBackfill(ctx context.Context) {
	key := fmt.Sprintf("%p/%s", tm.db, tm.workspaceID)
	done := make(chan struct{})
	if running, loaded := cosmeticBackfills.LoadOrStore(key, done); loaded {
		tm.cosmeticFilled = running.(chan struct{})
		return
	}
	tm.cosmeticFilled = done
	ctx = context.WithoutCancel(ctx)
	go func() {
		defer close(done)
		defer cosmeticBackfills.Delete(key)
		if hook := beforeCosmeticBackfill.Load(); hook != nil {
			(*hook)()
		}
		start := time.Now()
		n := 0
		err := observe.Contain(ctx, "content memory backfill", func() (err error) {
			n, err = tm.backfillCosmeticKeys(ctx)
			return err
		})
		switch {
		case err != nil:
			slog.WarnContext(ctx, "content memory cosmetic-key backfill stopped; the rest fill on the next open",
				"workspace_id", tm.workspaceID, "filled", n, "error", err)
		case n > 0:
			slog.InfoContext(ctx, "content memory cosmetic keys filled",
				"workspace_id", tm.workspaceID, "filled", n, "elapsed", time.Since(start))
		}
	}()
}

// backfillCosmeticKeys fills the cosmetic key (storedCosmeticKey) of every
// variant that has none, or one from an older cosmeticKeyVersion, and returns
// how many it filled. The key follows core/edit's word rules, which SQL
// cannot express, so it is computed here, a batch at a time. A workspace with
// nothing left to fill costs one read of its variants' keys.
func (tm *PostgresStore) backfillCosmeticKeys(ctx context.Context) (int, error) {
	const batch = 1000
	filled := 0
	for {
		rows, err := tm.db.QueryContext(ctx, `
			SELECT entry_id, locale, plain FROM tm_variants
			WHERE workspace_id = $1 AND (cosmetic_key IS NULL OR cosmetic_key NOT LIKE $3)
			LIMIT $2`, tm.workspaceID, batch, cosmeticKeyVersion+"%")
		if err != nil {
			return filled, fmt.Errorf("read variants without a cosmetic key: %w", err)
		}
		var ids, locales, keys []string
		for rows.Next() {
			var id, loc, plain string
			if err := rows.Scan(&id, &loc, &plain); err != nil {
				rows.Close()
				return filled, fmt.Errorf("scan variant without a cosmetic key: %w", err)
			}
			ids, locales, keys = append(ids, id), append(locales, loc), append(keys, storedCosmeticKey(plain))
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return filled, fmt.Errorf("read variants without a cosmetic key: %w", err)
		}
		if len(ids) == 0 {
			return filled, nil
		}
		if err := tm.db.Transition(ctx, func(r storage.Runner) error {
			// The recycle pass finds more once a key is filled, and a reader
			// that compares written_xid finds whether any entry of the workspace
			// was written. One entry of the batch, written again, shows that.
			if _, err := r.ExecContext(ctx, `
				UPDATE tm_entries SET updated_at = updated_at
				WHERE workspace_id = $1 AND id = (
					SELECT id FROM tm_entries WHERE workspace_id = $1 AND id = ANY($2) LIMIT 1)`,
				tm.workspaceID, ids); err != nil {
				return err
			}
			// A row rewritten since the read carries its own key already; the
			// IS NULL keeps this batch from overwriting it with a stale one.
			_, err := r.ExecContext(ctx, `
				UPDATE tm_variants AS v SET cosmetic_key = u.k
				FROM unnest($2::text[], $3::text[], $4::text[]) AS u(id, loc, k)
				WHERE v.workspace_id = $1 AND v.entry_id = u.id AND v.locale = u.loc
					AND (v.cosmetic_key IS NULL OR v.cosmetic_key NOT LIKE $5)`,
				tm.workspaceID, ids, locales, keys, cosmeticKeyVersion+"%")
			return err
		}); err != nil {
			return filled, fmt.Errorf("fill cosmetic keys: %w", err)
		}
		filled += len(ids)
		if len(ids) < batch {
			return filled, nil
		}
	}
}

// RecycleMemory answers the recycle pass's lookups from the exact tiers and
// cosmetic matches alone, read for many blocks at a time.
//
// The recycle pass fills a block from an entry approved for the same source,
// on the plain, structural or generalized key, or for a cosmetic edit of it
// (the same words). It asks for nothing else: no trigram candidates, and no
// match that changes a word. A changed block goes to the drafter.
//
// Lookups run the shared tiered match (memory.TieredLookup) with the cosmetic
// matches as the only fuzzy candidates, so an answer ranks and scores as the
// store's own lookup would among those entries.
type RecycleMemory struct {
	fw.ContentMemory

	store *PostgresStore

	mu       sync.Mutex
	exact    map[keyAt][]string // loaded keys, even those with no entry
	cosmetic map[keyAt][]string
	entries  map[string]fw.Entry
}

// keyAt is a key in one column and one source locale.
type keyAt struct {
	column string
	locale model.LocaleID
	key    string
}

// recycleColumns are the exact-tier columns, as TieredLookup names them.
var recycleColumns = []string{"general_key", "struct_key", "plain"}

// recycleKeyLimit bounds the entries read for one key, as queryExactVariant
// does.
const recycleKeyLimit = 200

// NewRecycleMemory returns an empty RecycleMemory over the store. Prepare
// reads ahead for a set of blocks; a lookup it did not read for reads what it
// needs itself.
func (tm *PostgresStore) NewRecycleMemory() *RecycleMemory {
	return &RecycleMemory{
		ContentMemory: tm,
		store:         tm,
		exact:         map[keyAt][]string{},
		cosmetic:      map[keyAt][]string{},
		entries:       map[string]fw.Entry{},
	}
}

// recycleQuery is the keys one lookup asks with.
type recycleQuery struct {
	plain, structKey, generalKey string
	cosmetic                     string   // queryCosmeticKey(plain)
	placeholders                 []string // sorted edit.Placeholders of the source text
	entities                     []*model.EntityAnnotation
	modes                        map[fw.MatchMode]bool
}

func blockQuery(runs []model.Run, entities []*model.EntityAnnotation) recycleQuery {
	plain := fw.NormalizeText(model.FlattenRuns(runs))
	return recycleQuery{
		plain:        plain,
		structKey:    fw.NormalizeText(model.RunsStructuralText(runs)),
		generalKey:   fw.NormalizeText(model.RunsGeneralizedText(runs)),
		cosmetic:     queryCosmeticKey(plain),
		placeholders: textPlaceholders(model.RunsText(runs)),
		entities:     entities,
		modes:        fw.MatchModesEnabled(nil),
	}
}

func textQuery(text string) recycleQuery {
	n := fw.NormalizeText(text)
	return recycleQuery{plain: n, structKey: n, generalKey: n, cosmetic: queryCosmeticKey(n), placeholders: textPlaceholders(text), modes: fw.MatchModesEnabled([]fw.MatchMode{fw.MatchModePlain})}
}

// cosmeticKeyVersion prefixes every stored cosmetic key. A change to
// edit.WordsKey changes the keys a lookup asks with, so it must bump this:
// the backfill then recomputes every key written under the old rules, which
// would otherwise never match again.
const cosmeticKeyVersion = "1:"

// storedCosmeticKey is the cosmetic_key a variant's plain text is stored
// under. A text with no words stores the bare version, which no lookup asks
// for.
func storedCosmeticKey(plain string) string {
	return cosmeticKeyVersion + edit.WordsKey(plain)
}

// queryCosmeticKey is the key a lookup asks with, or "" for a text with no
// words, which matches nothing.
func queryCosmeticKey(plain string) string {
	k := edit.WordsKey(plain)
	if k == "" {
		return ""
	}
	return cosmeticKeyVersion + k
}

// textPlaceholders returns the placeholders a text writes as text
// (edit.Placeholders), sorted, so two texts compare by the set they carry.
func textPlaceholders(text string) []string {
	p := edit.Placeholders(text)
	slices.Sort(p)
	return p
}

// SameTextPlaceholders reports whether a memory target writes the same
// placeholders as text ({{name}}, %s, <b>) as the source does. A reader that
// keeps a variable as text gives the inline-code check nothing to compare, so
// the recycle pass compares the text as well and never reuses an answer that
// drops, adds or renames one.
func SameTextPlaceholders(sourceText string, target []model.Run) bool {
	return slices.Equal(textPlaceholders(sourceText), textPlaceholders(model.RunsText(target)))
}

func (q recycleQuery) columnKey(column string) string {
	switch column {
	case "general_key":
		return q.generalKey
	case "struct_key":
		return q.structKey
	default:
		return q.plain
	}
}

// Prepare reads the entries every lookup the recycle tool makes for the blocks
// could reach: one query per exact column and one for cosmetic keys, then the
// entries in bulk.
func (m *RecycleMemory) Prepare(ctx context.Context, blocks []*model.Block, sourceLocale model.LocaleID) error {
	var queries []recycleQuery
	for _, b := range blocks {
		if b == nil {
			continue
		}
		src, _ := b.Edition(b.Authoritative(model.AuthorityPolicy{}))
		if len(src.Runs) == 0 {
			continue
		}
		queries = append(queries, blockQuery(src.Runs, fw.ExtractEntityAnnotations(b)), textQuery(model.RunsText(src.Runs)))
		for i := range b.SourceSegmentCount() {
			if runs := b.SourceSegmentRuns(i); len(runs) > 0 {
				queries = append(queries, textQuery(model.RunsText(runs)))
			}
		}
	}
	start := time.Now()
	if err := m.ensure(ctx, model.NormalizeLocale(sourceLocale), queries); err != nil {
		return err
	}
	slog.DebugContext(ctx, "recycle memory read", "blocks", len(blocks), "entries", len(m.entries), "elapsed", time.Since(start))
	return nil
}

// ensure reads the keys of queries not read yet, and the entries they reach.
func (m *RecycleMemory) ensure(ctx context.Context, locale model.LocaleID, queries []recycleQuery) error {
	m.mu.Lock()
	missing := map[string][]string{}
	var cosmetic []string
	seen := map[keyAt]bool{}
	for _, q := range queries {
		for _, col := range recycleColumns {
			k := keyAt{col, locale, q.columnKey(col)}
			if _, ok := m.exact[k]; !ok && !seen[k] {
				seen[k] = true
				missing[col] = append(missing[col], k.key)
			}
		}
		if ck := q.cosmetic; ck != "" {
			k := keyAt{"cosmetic_key", locale, ck}
			if _, ok := m.cosmetic[k]; !ok && !seen[k] {
				seen[k] = true
				cosmetic = append(cosmetic, ck)
			}
		}
	}
	m.mu.Unlock()

	// The columns are read side by side: the time is the database's, and a
	// pass over a large project sends tens of thousands of keys to each.
	if len(cosmetic) > 0 {
		missing["cosmetic_key"] = cosmetic
	}
	reads := make([]map[keyAt][]string, 0, len(missing))
	errs := make([]error, 0, len(missing))
	var wg sync.WaitGroup
	var readMu sync.Mutex
	var relay panics.Relay
	for col, keys := range missing {
		wg.Go(func() {
			into := map[keyAt][]string{}
			var err error
			relay.Run(func() { err = m.readKeys(ctx, col, locale, keys, into) })
			readMu.Lock()
			reads, errs = append(reads, into), append(errs, err)
			readMu.Unlock()
		})
	}
	wg.Wait()
	relay.Raise()
	if err := errors.Join(errs...); err != nil {
		return err
	}
	delete(missing, "cosmetic_key")
	read := map[keyAt][]string{}
	for _, r := range reads {
		maps.Copy(read, r)
	}

	var want []string
	m.mu.Lock()
	for col, keys := range missing {
		for _, key := range keys {
			k := keyAt{col, locale, key}
			m.exact[k] = read[k]
		}
	}
	for _, key := range cosmetic {
		k := keyAt{"cosmetic_key", locale, key}
		m.cosmetic[k] = read[k]
	}
	for _, ids := range read {
		for _, id := range ids {
			if _, ok := m.entries[id]; !ok {
				want = append(want, id)
			}
		}
	}
	m.mu.Unlock()
	return m.loadEntries(ctx, want)
}

// readKeys reads the entries whose variant in locale holds one of keys in
// column, at most recycleKeyLimit a key.
func (m *RecycleMemory) readKeys(ctx context.Context, column string, locale model.LocaleID, keys []string, into map[keyAt][]string) error {
	defer func() {
	}()
	rows, err := m.store.db.QueryContext(ctx, fmt.Sprintf(`
		SELECT %[1]s, entry_id FROM (
			SELECT %[1]s, entry_id, row_number() OVER (PARTITION BY %[1]s ORDER BY entry_id) AS n
			FROM tm_variants
			WHERE workspace_id = $1 AND locale = $2 AND %[1]s = ANY($3)
		) ranked WHERE n <= $4`, column),
		m.store.workspaceID, string(locale), keys, recycleKeyLimit)
	if err != nil {
		return fmt.Errorf("read %s keys: %w", column, err)
	}
	defer rows.Close()
	for rows.Next() {
		var key, id string
		if err := rows.Scan(&key, &id); err != nil {
			return fmt.Errorf("scan %s key: %w", column, err)
		}
		k := keyAt{column, locale, key}
		into[k] = append(into[k], id)
	}
	return rows.Err()
}

func (m *RecycleMemory) loadEntries(ctx context.Context, ids []string) error {
	slices.Sort(ids)
	ids = slices.Compact(ids)
	const batch = 1000
	for start := 0; start < len(ids); start += batch {
		entries, err := m.store.loadEntriesByIDs(ctx, ids[start:min(start+batch, len(ids))])
		if err != nil {
			return err
		}
		m.mu.Lock()
		for _, e := range entries {
			m.entries[e.ID] = e
		}
		m.mu.Unlock()
	}
	return nil
}

// Lookup answers from the exact tiers and the block's cosmetic matches.
func (m *RecycleMemory) Lookup(ctx context.Context, source *model.Block, sourceLocale, targetLocale model.LocaleID, opts fw.LookupOptions) ([]fw.Match, error) {
	if source == nil {
		return nil, nil
	}
	src, _ := source.Edition(source.Authoritative(model.AuthorityPolicy{}))
	if len(src.Runs) == 0 {
		return nil, nil
	}
	return m.lookup(ctx, blockQuery(src.Runs, fw.ExtractEntityAnnotations(source)), sourceLocale, targetLocale, opts)
}

// LookupSegment answers for one segment of a block, as Lookup does for the
// whole of it.
func (m *RecycleMemory) LookupSegment(ctx context.Context, source *model.Block, segmentIdx int, sourceLocale, targetLocale model.LocaleID, opts fw.LookupOptions) ([]fw.Match, error) {
	if source == nil {
		return nil, nil
	}
	runs := source.SourceSegmentRuns(segmentIdx)
	if len(runs) == 0 {
		return nil, nil
	}
	return m.lookup(ctx, blockQuery(runs, fw.ExtractSegmentEntityAnnotations(source, segmentIdx)), sourceLocale, targetLocale, opts)
}

// LookupText answers a plain-text lookup from the plain tier and the text's
// cosmetic matches.
func (m *RecycleMemory) LookupText(ctx context.Context, source string, sourceLocale, targetLocale model.LocaleID, opts fw.LookupOptions) ([]fw.Match, error) {
	opts.MatchModes = []fw.MatchMode{fw.MatchModePlain}
	return m.lookup(ctx, textQuery(source), sourceLocale, targetLocale, opts)
}

func (m *RecycleMemory) lookup(ctx context.Context, q recycleQuery, sourceLocale, targetLocale model.LocaleID, opts fw.LookupOptions) ([]fw.Match, error) {
	opts = fw.ApplyDefaults(opts)
	q.modes = fw.MatchModesEnabled(opts.MatchModes)
	locale := model.NormalizeLocale(sourceLocale)
	target := model.NormalizeLocale(targetLocale)
	if err := m.ensure(ctx, locale, []recycleQuery{q}); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	entriesOf := func(ids []string) []fw.Entry {
		out := make([]fw.Entry, 0, len(ids))
		for _, id := range ids {
			e, ok := m.entries[id]
			if !ok || !opts.Admits(e.ProjectID) {
				continue
			}
			if !slices.Equal(textPlaceholders(model.RunsText(e.Variant(target))), q.placeholders) {
				// The answer drops, adds or renames a variable the source
				// writes as text, which the inline-code check cannot see.
				continue
			}
			out = append(out, e)
		}
		return out
	}
	return fw.TieredLookup(ctx, q.plain, q.structKey, q.generalKey, q.entities, locale, targetLocale, opts, fw.CandidateSource{
		Exact: func(_ context.Context, column, key string, _ model.LocaleID, _ fw.LookupOptions) ([]fw.Entry, error) {
			return entriesOf(m.exact[keyAt{column, locale, key}]), nil
		},
		FuzzyCandidates: func(context.Context, string, string, string, model.LocaleID, fw.LookupOptions) ([]fw.Entry, error) {
			return entriesOf(m.cosmetic[keyAt{"cosmetic_key", locale, q.cosmetic}]), nil
		},
	})
}
