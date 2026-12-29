package store

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/storage"
	"github.com/neokapi/neokapi/bowrain/store/internal/storeutil"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// The edition writes a push carries beside its decisions (venue.EditionWrite)
// say how each translation came to be. The venue keeps three facts from them:
//
//   - the basis, on the edition it holds and on this push's block history
//     row, so a checkout's run is graded stale as the venue's own drafts are.
//     A write that names no source clears it;
//   - the draft mark, for a tool's translation from a recorded source;
//   - the author of a translation written by hand, in edition_writers and on
//     this push's block history row. The edition records whether a person or an
//     agent wrote it (platstore.WrittenByHand).
//
// A write about another translation than the one held changes nothing.

// writeLookupChunk bounds the units one lookup names, well inside the
// statement's parameter limit.
const writeLookupChunk = 1000

// RecordEditionWrites implements platstore.PushApplier.
func (a pushApply) RecordEditionWrites(ctx context.Context, projectID, stream, author string, writes []venue.EditionWrite) (int, error) {
	if len(writes) == 0 {
		return 0, nil
	}
	if err := a.hold(ctx, projectID, stream); err != nil {
		return 0, err
	}
	return recordEditionWritesTx(ctx, a.tx, projectID, stream, author, a.correlation, writes)
}

// RecordDirector implements platstore.PushApplier.
func (a pushApply) RecordDirector(ctx context.Context, projectID, stream, member string) (int, error) {
	if member == "" {
		return 0, nil
	}
	res, err := a.tx.ExecContext(ctx,
		`UPDATE block_history SET directed_by=$1, directed=FALSE
		 WHERE project_id=$2 AND stream=$3 AND correlation_id=$4
		   AND change_type IN `+targetContentChangeTypes+`
		   AND author='' AND directed_by=''`,
		member, projectID, storeutil.DefaultStream(stream), a.correlation)
	if err != nil {
		return 0, fmt.Errorf("name the member the push brought translations in for: %w", err)
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

// RecordSelfReviews implements platstore.PushApplier.
func (a pushApply) RecordSelfReviews(ctx context.Context, projectID, stream, member string, at []platstore.UnitVariant) (int, error) {
	if member == "" || len(at) == 0 {
		return 0, nil
	}
	r := &writeRecorder{tx: a.tx, projectID: projectID, stream: storeutil.DefaultStream(stream)}
	byItem := map[string][]platstore.UnitVariant{}
	var items []string
	for _, uv := range at {
		if _, ok := byItem[uv.ItemName]; !ok {
			items = append(items, uv.ItemName)
		}
		byItem[uv.ItemName] = append(byItem[uv.ItemName], uv)
	}
	recorded := 0
	for _, item := range items {
		var units []string
		for _, uv := range byItem[item] {
			units = append(units, uv.Unit)
		}
		blockIDs, err := r.blocks(ctx, item, units)
		if err != nil {
			return recorded, err
		}
		targets, err := r.translations(ctx, blockIDs)
		if err != nil {
			return recorded, err
		}
		for _, uv := range byItem[item] {
			blockID, ok := blockIDs[uv.Unit]
			if !ok {
				continue
			}
			targetJSON, ok := targets[[2]string{blockID, uv.Variant}]
			if !ok {
				continue
			}
			tgt, err := UnmarshalTargetJSON([]byte(targetJSON))
			if err != nil {
				continue
			}
			if _, err := a.tx.ExecContext(ctx,
				`INSERT INTO block_history (project_id, stream, block_id, locale, change_type, text, author)
				 VALUES ($1, $2, $3, $4, $5, $6, $7)`,
				projectID, r.stream, blockID, uv.Variant, platstore.HistorySelfReview, model.RunsText(tgt.Runs), member); err != nil {
				return recorded, fmt.Errorf("record the self-review of %s/%s: %w", uv.Unit, uv.Variant, err)
			}
			recorded++
		}
	}
	return recorded, nil
}

// recordEditionWritesTx records writes on tx. correlation names the block
// history rows the push wrote, which a translation the pusher wrote by hand is
// attributed on.
func recordEditionWritesTx(ctx context.Context, tx Runner, projectID, stream, author, correlation string, writes []venue.EditionWrite) (int, error) {
	stream = storeutil.DefaultStream(stream)
	byItem := map[string][]venue.EditionWrite{}
	var items []string
	for _, w := range writes {
		if w.ItemName == "" || w.Unit == "" || w.Variant == "" || w.Revision == "" {
			continue
		}
		if key, err := model.ParseEditionKey(w.Variant); err != nil || key.Locale == "" {
			continue
		}
		if _, seen := byItem[w.ItemName]; !seen {
			items = append(items, w.ItemName)
		}
		byItem[w.ItemName] = append(byItem[w.ItemName], w)
	}

	rec := writeRecorder{
		tx: tx, projectID: projectID, stream: stream, author: author, correlation: correlation,
	}
	recorded := 0
	for _, item := range items {
		n, err := rec.item(ctx, item, byItem[item])
		recorded += n
		if err != nil {
			return recorded, err
		}
	}
	return recorded, nil
}

// writeRecorder records one push's edition writes, an item at a time.
type writeRecorder struct {
	tx                  Runner
	projectID, stream   string
	author, correlation string
}

// basisMark is the basis a write gives the translation the venue holds: the
// derivation to record on its edition, or nil to clear the one it records.
type basisMark struct {
	blockID, variant string
	derived          *model.Derivation
}

// originMark is the kind of writer a write by hand gives the translation the
// venue holds.
type originMark struct {
	blockID, variant, kind string
}

// writerKind is the origin kind of a translation that writer wrote by hand.
func writerKind(writer string) string {
	if writer == venue.WriterAgent {
		return model.OriginAgent
	}
	return model.OriginHuman
}

// draftMark is the source a tool's write says it drafted a unit's translation
// from.
type draftMark struct {
	unit, variant, basis string
}

// unitVariant names one translation of a unit within an item.
type unitVariant struct{ unit, variant string }

// writtenBasis is the derivation write w gives the translation it describes,
// and whether it gives one at all. A write that names its source gives the
// edition the document is written in at that revision. One that replaced the
// translation with one made from no recorded source gives none, which clears
// what the translation recorded. A record of what a pull or a merge brought in
// says nothing new about the source and leaves the translation's own record
// alone.
func writtenBasis(w venue.EditionWrite) (*model.Derivation, bool) {
	switch {
	case w.HasBasis():
		return &model.Derivation{Rev: w.Basis}, true
	case w.KnowsNoBasis():
		return nil, true
	}
	return nil, false
}

// sameBasis reports whether a translation recording held already records the
// basis want names. The source is compared by revision: the edition a
// derivation names it under is the one the document is written in either way.
func sameBasis(held, want *model.Derivation) bool {
	if held == nil || want == nil {
		return held == nil && want == nil
	}
	return held.Rev == want.Rev
}

// derivationColumns is d as the block history and target_json store it: the
// text form of the edition key it was made from, and that edition's revision.
// Both are empty for no derivation.
func derivationColumns(d *model.Derivation) (from, rev string, err error) {
	if d == nil {
		return "", "", nil
	}
	text, err := d.From.MarshalText()
	if err != nil {
		return "", "", err
	}
	return string(text), d.Rev, nil
}

// item records the writes of one item.
func (r *writeRecorder) item(ctx context.Context, item string, writes []venue.EditionWrite) (int, error) {
	units := make([]string, 0, len(writes))
	seen := map[string]bool{}
	for _, w := range writes {
		if !seen[w.Unit] {
			seen[w.Unit] = true
			units = append(units, w.Unit)
		}
	}
	writers, err := r.writers(ctx, item, writes)
	if err != nil {
		return 0, err
	}
	blockIDs, err := r.blocks(ctx, item, units)
	if err != nil {
		return 0, err
	}
	targets, err := r.translations(ctx, blockIDs)
	if err != nil {
		return 0, err
	}
	marks, err := r.draftMarks(ctx, item, units)
	if err != nil {
		return 0, err
	}

	var bases []basisMark
	var origins []originMark
	var drafts []draftMark
	recorded := 0
	for _, w := range writes {
		blockID, ok := blockIDs[w.Unit]
		if !ok {
			continue // a unit the venue does not hold
		}
		key, _ := model.ParseEditionKey(w.Variant)

		// The translation the venue holds, when it holds one.
		var held *model.Edition
		if targetJSON, ok := targets[[2]string{blockID, w.Variant}]; ok {
			if tgt, uerr := UnmarshalTargetJSON([]byte(targetJSON)); uerr == nil {
				if model.RunsRevision(key.Canonical(), tgt.Runs) != w.Revision {
					continue // the write describes another translation
				}
				held = &tgt
			}
		}

		// The basis lives on the translation, so a write about one the venue
		// does not hold has nowhere to put it.
		want, gives := writtenBasis(w)
		if venue.IsEarlierSource(w.Basis) && held != nil && held.Derived != nil {
			gives = false // it names the source by its text alone, and the translation names it already
		}
		if held != nil && gives {
			if !sameBasis(held.Derived, want) {
				bases = append(bases, basisMark{blockID: blockID, variant: w.Variant, derived: want})
			}
			if r.correlation != "" {
				if err := r.basisInHistory(ctx, blockID, w.Variant, want); err != nil {
					return recorded, fmt.Errorf("record the basis of %s/%s in its history: %w", w.Unit, w.Variant, err)
				}
			}
		}
		if held != nil && w.ByHand() && !platstore.WrittenByHand(*held) {
			origins = append(origins, originMark{blockID: blockID, variant: w.Variant, kind: writerKind(w.Writer)})
		}
		if m, had := marks[unitVariant{w.Unit, w.Variant}]; w.Produced() && had && m.basis != w.Basis && !m.rejects(w) {
			drafts = append(drafts, draftMark{unit: w.Unit, variant: w.Variant, basis: w.Basis})
		}
		if writer := writers[unitVariant{w.Unit, w.Variant}]; held != nil && writer.Author != "" && r.correlation != "" {
			// A translation an agent wrote names its director, and one
			// written by hand its author, as the venue's own writes do.
			set := "author=$1, directed=FALSE"
			if writer.Directed {
				set = "directed_by=$1, directed=TRUE"
			}
			if _, err := r.tx.ExecContext(ctx,
				`UPDATE block_history SET `+set+`
				 WHERE id = (SELECT MAX(id) FROM block_history
				   WHERE project_id=$2 AND stream=$3 AND block_id=$4 AND locale=$5
				     AND change_type IN `+targetContentChangeTypes+`
				     AND correlation_id=$6)
				   AND author=''`,
				writer.Author, r.projectID, r.stream, blockID, w.Variant, r.correlation); err != nil {
				return recorded, fmt.Errorf("attribute the translation of %s/%s: %w", w.Unit, w.Variant, err)
			}
		}
		if w.ByARun() && held != nil && r.author != "" && r.correlation != "" {
			// A run on the pusher's checkout made it: the pusher directed it.
			if _, err := r.tx.ExecContext(ctx,
				`UPDATE block_history SET directed_by=$1, directed=TRUE
				 WHERE id = (SELECT MAX(id) FROM block_history
				   WHERE project_id=$2 AND stream=$3 AND block_id=$4 AND locale=$5
				     AND change_type IN `+targetContentChangeTypes+`
				     AND correlation_id=$6)
				   AND author=''`,
				r.author, r.projectID, r.stream, blockID, w.Variant, r.correlation); err != nil {
				return recorded, fmt.Errorf("name the director of %s/%s: %w", w.Unit, w.Variant, err)
			}
		}
		recorded++
	}
	// A statement may name a row once, so the last write of a translation
	// answers for it.
	if err := r.recordBases(ctx, lastOf(bases, func(b basisMark) unitVariant { return unitVariant{b.blockID, b.variant} })); err != nil {
		return recorded, err
	}
	if err := r.recordOrigins(ctx, lastOf(origins, func(o originMark) unitVariant { return unitVariant{o.blockID, o.variant} })); err != nil {
		return recorded, err
	}
	return recorded, r.markDrafts(ctx, item, lastOf(drafts, func(d draftMark) unitVariant { return unitVariant{d.unit, d.variant} }))
}

// basisInHistory records basis d on the block history row this push wrote
// for the translation, when it wrote one, so the history keeps the derivation
// each revision of the translation carried.
func (r *writeRecorder) basisInHistory(ctx context.Context, blockID, variant string, d *model.Derivation) error {
	from, rev, err := derivationColumns(d)
	if err != nil {
		return err
	}
	_, err = r.tx.ExecContext(ctx,
		`UPDATE block_history SET basis=$1, basis_from=$2
		 WHERE id = (SELECT MAX(id) FROM block_history
		   WHERE project_id=$3 AND stream=$4 AND block_id=$5 AND locale=$6
		     AND change_type IN `+targetContentChangeTypes+`
		     AND correlation_id=$7)
		   AND (basis <> $1 OR basis_from <> $2)`,
		rev, from, r.projectID, r.stream, blockID, variant, r.correlation)
	return err
}

// lastOf keeps the last of the values that share a key, in the order of their
// first appearance.
func lastOf[T any](in []T, key func(T) unitVariant) []T {
	at := make(map[unitVariant]int, len(in))
	out := make([]T, 0, len(in))
	for _, v := range in {
		k := key(v)
		if i, seen := at[k]; seen {
			out[i] = v
			continue
		}
		at[k] = len(out)
		out = append(out, v)
	}
	return out
}

// basisChunk and draftChunk bound the rows one statement writes, inside the
// statement's parameter limit.
const (
	basisChunk = 1000
	draftChunk = 1000
)

// recordBases records the basis of each translation on its edition
// (target_json.derived), a thousand to a statement: the derivation a mark
// names, or none for a mark that clears it. The rest of the edition stays as
// it is, its status among it, so a basis decides nothing and replaces no
// decision.
func (r *writeRecorder) recordBases(ctx context.Context, bases []basisMark) error {
	for start := 0; start < len(bases); start += basisChunk {
		chunk := bases[start:min(start+basisChunk, len(bases))]
		args := []any{r.projectID, r.stream}
		values := make([]string, len(chunk))
		for i, b := range chunk {
			from, rev, err := derivationColumns(b.derived)
			if err != nil {
				return fmt.Errorf("encode the basis of %s/%s: %w", b.blockID, b.variant, err)
			}
			n := len(args)
			values[i] = fmt.Sprintf("($%d::text,$%d::text,$%d::text,$%d::text)", n+1, n+2, n+3, n+4)
			args = append(args, b.blockID, b.variant, from, rev)
		}
		if _, err := r.tx.ExecContext(ctx,
			`UPDATE translations t SET
				target_json = CASE WHEN v.rev = '' THEN t.target_json - 'derived'
					ELSE jsonb_set(t.target_json, '{derived}', jsonb_build_object('from', v.from_key, 'rev', v.rev)) END,
				updated_at = NOW()
			 FROM (VALUES `+strings.Join(values, ",")+`) AS v(block_id, locale, from_key, rev)
			 WHERE t.project_id=$1 AND t.stream=$2 AND t.block_id=v.block_id AND t.locale=v.locale`,
			args...); err != nil {
			return fmt.Errorf("record the bases of a push's translations: %w", err)
		}
	}
	return nil
}

// recordOrigins records on each edition the kind of writer that wrote it by
// hand, basisChunk to a statement. What a tool recorded there described other
// words, so it goes.
func (r *writeRecorder) recordOrigins(ctx context.Context, origins []originMark) error {
	for chunk := range slices.Chunk(origins, basisChunk) {
		args := []any{r.projectID, r.stream}
		values := make([]string, len(chunk))
		for i, o := range chunk {
			n := len(args)
			values[i] = fmt.Sprintf("($%d::text,$%d::text,$%d::text)", n+1, n+2, n+3)
			args = append(args, o.blockID, o.variant, o.kind)
		}
		if _, err := r.tx.ExecContext(ctx,
			`UPDATE translations t SET
				target_json = jsonb_set(t.target_json, '{origin}', jsonb_build_object('kind', v.kind)), updated_at = NOW()
			 FROM (VALUES `+strings.Join(values, ",")+`) AS v(block_id, locale, kind)
			 WHERE t.project_id=$1 AND t.stream=$2 AND t.block_id=v.block_id AND t.locale=v.locale`,
			args...); err != nil {
			return fmt.Errorf("record who wrote a push's translations: %w", err)
		}
	}
	return nil
}

// markDrafts stamps the draft basis of an item's units a tool's write
// drafted, a thousand to a statement, on the rows that hold another.
func (r *writeRecorder) markDrafts(ctx context.Context, item string, drafts []draftMark) error {
	if len(drafts) == 0 {
		return nil
	}
	for start := 0; start < len(drafts); start += draftChunk {
		chunk := drafts[start:min(start+draftChunk, len(drafts))]
		args := []any{r.projectID, r.stream, item, time.Now().UTC()}
		values := make([]string, len(chunk))
		for i, d := range chunk {
			n := len(args)
			values[i] = fmt.Sprintf("($%d::text,$%d::text,$%d::text)", n+1, n+2, n+3)
			args = append(args, d.unit, d.variant, d.basis)
		}
		if _, err := r.tx.ExecContext(ctx,
			`UPDATE unit_decisions d SET draft_basis=v.basis, updated_at=$4
			 FROM (VALUES `+strings.Join(values, ",")+`) AS v(unit, variant, basis)
			 WHERE d.project_id=$1 AND d.stream=$2
			   AND d.item_id = (SELECT id FROM items WHERE project_id=$1 AND stream=$2 AND name=$3)
			   AND d.unit=v.unit AND d.variant=v.variant AND d.draft_basis <> v.basis`,
			args...); err != nil {
			return fmt.Errorf("mark the drafts of %s: %w", item, err)
		}
	}
	return nil
}

// writers keeps who wrote each of the item's translations by hand
// (edition_writers) and returns the author of each write by hand. That is the
// pusher, or for a revision an earlier push recorded, that push's author: a
// checkout that sends a colleague's record again is not its author. A write
// of another revision by anybody else ends the earlier author's row.
func (r *writeRecorder) writers(ctx context.Context, item string, writes []venue.EditionWrite) (map[unitVariant]platstore.EditionWriter, error) {
	rows, err := r.tx.QueryContext(ctx,
		`SELECT unit, variant, revision, author, directed FROM edition_writers
		 WHERE project_id=$1 AND stream=$2 AND item_name=$3`,
		r.projectID, r.stream, item)
	if err != nil {
		return nil, fmt.Errorf("read the writers of %s: %w", item, err)
	}
	type keptWriter struct {
		at unitVariant
		w  platstore.EditionWriter
	}
	kept, err := storage.ScanRows(rows, func(sc storage.Scanner) (keptWriter, error) {
		var k keptWriter
		err := sc.Scan(&k.at.unit, &k.at.variant, &k.w.Revision, &k.w.Author, &k.w.Directed)
		return k, err
	})
	if err != nil {
		return nil, fmt.Errorf("read the writers of %s: %w", item, err)
	}
	known := make(map[unitVariant]platstore.EditionWriter, len(kept))
	for _, k := range kept {
		known[k.at] = k.w
	}

	out := map[unitVariant]platstore.EditionWriter{}
	for _, w := range writes {
		at := unitVariant{w.Unit, w.Variant}
		prev, had := known[at]
		switch {
		case had && prev.Revision == w.Revision:
			if w.ByHand() {
				out[at] = prev
			}
		case w.ByHand():
			if r.author == "" {
				continue
			}
			directed := w.Writer == venue.WriterAgent
			if _, err := r.tx.ExecContext(ctx,
				`INSERT INTO edition_writers (project_id, stream, item_name, unit, variant, revision, author, origin, directed, written_at)
				 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,NOW())
				 ON CONFLICT (project_id, stream, item_name, unit, variant) DO UPDATE SET
				   revision=EXCLUDED.revision, author=EXCLUDED.author,
				   origin=EXCLUDED.origin, directed=EXCLUDED.directed, written_at=EXCLUDED.written_at`,
				r.projectID, r.stream, item, w.Unit, w.Variant, w.Revision, r.author, w.Origin, directed); err != nil {
				return nil, fmt.Errorf("record who wrote %s/%s: %w", w.Unit, w.Variant, err)
			}
			known[at] = platstore.EditionWriter{Revision: w.Revision, Author: r.author, Directed: directed}
			out[at] = known[at]
		case had:
			if _, err := r.tx.ExecContext(ctx,
				`DELETE FROM edition_writers
				 WHERE project_id=$1 AND stream=$2 AND item_name=$3 AND unit=$4 AND variant=$5`,
				r.projectID, r.stream, item, w.Unit, w.Variant); err != nil {
				return nil, fmt.Errorf("forget who wrote %s/%s: %w", w.Unit, w.Variant, err)
			}
			delete(known, at)
		}
	}
	return out, nil
}

// blocks maps each of the units the venue holds in item to its row.
// blocksOfUnitsQuery reads the blocks n units name in one item. It states that the
// unit is not empty, so that a generic plan can take the partial unique index
// idx_blocks_source_id (see blockOfUnitQuery).
func blocksOfUnitsQuery(n int) string {
	return `SELECT source_id, id FROM blocks
		WHERE project_id=$1 AND stream=$2 AND item_name=$3 AND source_id <> ''
		  AND source_id IN (` + placeholderList("pg", 4, n) + `)`
}

func (r *writeRecorder) blocks(ctx context.Context, item string, units []string) (map[string]string, error) {
	out := map[string]string{}
	for chunk := range chunked(units, writeLookupChunk) {
		args := []any{r.projectID, r.stream, item}
		args = append(args, anyStrings(chunk)...)
		rows, err := r.tx.QueryContext(ctx, blocksOfUnitsQuery(len(chunk)), args...)
		if err != nil {
			return nil, fmt.Errorf("resolve the blocks of %s: %w", item, err)
		}
		pairs, err := storage.ScanRows(rows, func(sc storage.Scanner) ([2]string, error) {
			var p [2]string
			err := sc.Scan(&p[0], &p[1])
			return p, err
		})
		if err != nil {
			return nil, fmt.Errorf("resolve the blocks of %s: %w", item, err)
		}
		for _, p := range pairs {
			out[p[0]] = p[1]
		}
	}
	return out, nil
}

// translations maps each translation the blocks hold, by row and locale, to
// its target_json.
func (r *writeRecorder) translations(ctx context.Context, blockIDs map[string]string) (map[[2]string]string, error) {
	ids := make([]string, 0, len(blockIDs))
	for _, id := range blockIDs {
		ids = append(ids, id)
	}
	out := map[[2]string]string{}
	for chunk := range chunked(ids, writeLookupChunk) {
		args := []any{r.projectID, r.stream}
		args = append(args, anyStrings(chunk)...)
		rows, err := r.tx.QueryContext(ctx,
			`SELECT block_id, locale, target_json FROM translations
			 WHERE project_id=$1 AND stream=$2 AND block_id IN (`+placeholderList("pg", 3, len(chunk))+`)`,
			args...)
		if err != nil {
			return nil, fmt.Errorf("read the translations a push's writes describe: %w", err)
		}
		held, err := storage.ScanRows(rows, func(sc storage.Scanner) ([3]string, error) {
			var t [3]string
			err := sc.Scan(&t[0], &t[1], &t[2])
			return t, err
		})
		if err != nil {
			return nil, fmt.Errorf("read the translations a push's writes describe: %w", err)
		}
		for _, t := range held {
			out[[2]string{t[0], t[1]}] = t[2]
		}
	}
	return out, nil
}

// keptMark is what a ledger row says of the drafts of its unit: the source of
// the latest, and for a row that rejects one, the wording rejected and the
// source it was made from.
type keptMark struct {
	basis              string
	rejected, madeFrom string
}

// rejects reports whether w describes the very draft the row rejects, as a
// push sends it again. It is no new draft, so it leaves the unit owed one.
func (m keptMark) rejects(w venue.EditionWrite) bool {
	return m.rejected != "" && m.rejected == w.Revision && m.madeFrom == w.Basis
}

// draftMarks maps each ledger row the units hold in item to the draft mark
// it carries. A unit with no row is absent: a draft mark lands on a row and
// creates none.
func (r *writeRecorder) draftMarks(ctx context.Context, item string, units []string) (map[unitVariant]keptMark, error) {
	out := map[unitVariant]keptMark{}
	for chunk := range chunked(units, writeLookupChunk) {
		args := []any{r.projectID, r.stream, item}
		args = append(args, anyStrings(chunk)...)
		rows, err := r.tx.QueryContext(ctx,
			`SELECT unit, variant, draft_basis,
				CASE WHEN review_state = 'rejected' THEN revision ELSE '' END, rejection_basis
			 FROM unit_decisions
			 WHERE project_id=$1 AND stream=$2
			   AND item_id = (SELECT id FROM items WHERE project_id=$1 AND stream=$2 AND name=$3)
			   AND unit IN (`+placeholderList("pg", 4, len(chunk))+`)`,
			args...)
		if err != nil {
			return nil, fmt.Errorf("read the draft marks of %s: %w", item, err)
		}
		type row struct {
			at   unitVariant
			mark keptMark
		}
		held, err := storage.ScanRows(rows, func(sc storage.Scanner) (row, error) {
			var k row
			err := sc.Scan(&k.at.unit, &k.at.variant, &k.mark.basis, &k.mark.rejected, &k.mark.madeFrom)
			return k, err
		})
		if err != nil {
			return nil, fmt.Errorf("read the draft marks of %s: %w", item, err)
		}
		for _, k := range held {
			out[k.at] = k.mark
		}
	}
	return out, nil
}

// chunked yields s in pieces of at most n.
func chunked(s []string, n int) func(func([]string) bool) {
	return func(yield func([]string) bool) {
		for start := 0; start < len(s); start += n {
			if !yield(s[start:min(start+n, len(s))]) {
				return
			}
		}
	}
}

// EditionWriters implements platstore.EditionWriterStore.
func (s *PostgresStore) EditionWriters(ctx context.Context, projectID, stream string, items []string) ([]platstore.EditionWriter, error) {
	return editionWritersOn(ctx, s.db, projectID, stream, items)
}

// editionWritersOn is EditionWriters on q, which is the pool or one
// transaction.
func editionWritersOn(ctx context.Context, q Runner, projectID, stream string, items []string) ([]platstore.EditionWriter, error) {
	if len(items) == 0 {
		return nil, nil
	}
	var out []platstore.EditionWriter
	for chunk := range chunked(items, writeLookupChunk) {
		args := []any{projectID, storeutil.DefaultStream(stream)}
		args = append(args, anyStrings(chunk)...)
		rows, err := q.QueryContext(ctx,
			`SELECT item_name, unit, variant, revision, author, directed FROM edition_writers
			 WHERE project_id=$1 AND stream=$2 AND item_name IN (`+placeholderList("pg", 3, len(chunk))+`)
			 ORDER BY item_name, unit, variant`,
			args...)
		if err != nil {
			return nil, fmt.Errorf("read edition writers: %w", err)
		}
		writers, err := storage.ScanRows(rows, func(sc storage.Scanner) (platstore.EditionWriter, error) {
			var w platstore.EditionWriter
			err := sc.Scan(&w.ItemName, &w.Unit, &w.Variant, &w.Revision, &w.Author, &w.Directed)
			return w, err
		})
		if err != nil {
			return nil, fmt.Errorf("read edition writers: %w", err)
		}
		out = append(out, writers...)
	}
	return out, nil
}

var _ platstore.EditionWriterStore = (*PostgresStore)(nil)
