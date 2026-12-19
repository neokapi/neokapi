package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/storage"
	"github.com/neokapi/neokapi/bowrain/store/internal/storeutil"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// A translation written by hand at one path can reach another path of the
// project by a push that copies it there. The push names its pusher as the
// writer at the new path (edition_writers), so the person who wrote the
// wording would no longer count as its author there. translation_credits adds
// them back: each row names one more person who counts as the writer of one
// revision of one translation, and the review gate refuses every one of them
// as its approver (TargetCredits). Credit is only ever added. It never moves
// or replaces the writer a path records.
//
// A credit is given only where the wording could have moved: the other path
// recorded the same unit, variant and revision by somebody else, and no longer
// holds that revision once the push is stored. Two cases reach it:
//
//   - the push writes the revision by hand at one path, and another path that
//     recorded it gives it up, in this push or in an earlier one;
//   - the push changes the translation at a path that recorded the revision,
//     and a path an earlier push wrote it to still holds it.

// itemUnitVariant names one translation of a unit at one path.
type itemUnitVariant struct{ item, unit, variant string }

// unitRevision names one revision of one translation of a unit, wherever it is.
type unitRevision struct{ unit, variant, revision string }

// recordedWriter is one edition_writers row.
type recordedWriter struct {
	at               itemUnitVariant
	revision, author string
}

// heldTranslation is the block a path holds for a unit and the revision of
// its translation into one variant; revision is empty when it holds none.
type heldTranslation struct{ blockID, revision string }

// translationCredit is one row of translation_credits.
type translationCredit struct{ blockID, variant, revision, author string }

// creditMovedWriters records the credits a push's writes give, before the
// writes replace what edition_writers records. pusher is the author of the
// push's writes by hand. It runs once the push's blocks are stored, so the
// translations it reads are the ones the push leaves.
func creditMovedWriters(ctx context.Context, tx Runner, projectID, stream, pusher string, writes []venue.EditionWrite) error {
	var items []string
	seen := map[string]bool{}
	for _, w := range writes {
		if !seen[w.ItemName] {
			seen[w.ItemName] = true
			items = append(items, w.ItemName)
		}
	}
	prior, err := recordedWritersOf(ctx, tx, projectID, stream, items)
	if err != nil {
		return err
	}
	priorAt := make(map[itemUnitVariant]recordedWriter, len(prior))
	for _, r := range prior {
		priorAt[r.at] = r
	}

	// handWritten are the revisions this push writes by hand where its pusher
	// becomes their writer; changed are the recorded revisions this push
	// writes something else over.
	var handWritten, changed []recordedWriter
	for _, w := range writes {
		at := itemUnitVariant{w.ItemName, w.Unit, w.Variant}
		prev, had := priorAt[at]
		if had && prev.revision == w.Revision {
			continue
		}
		if w.ByHand() && pusher != "" {
			handWritten = append(handWritten, recordedWriter{at: at, revision: w.Revision, author: pusher})
		}
		if had {
			changed = append(changed, prev)
		}
	}
	if len(handWritten) == 0 && len(changed) == 0 {
		return nil
	}

	wanted := map[unitRevision]bool{}
	for _, r := range append(append([]recordedWriter{}, handWritten...), changed...) {
		wanted[unitRevision{r.at.unit, r.at.variant, r.revision}] = true
	}
	others, err := recordedWritersOfRevisions(ctx, tx, projectID, stream, wanted)
	if err != nil {
		return err
	}
	byRevision := map[unitRevision][]recordedWriter{}
	paths := map[itemUnitVariant]bool{}
	for _, r := range others {
		rev := unitRevision{r.at.unit, r.at.variant, r.revision}
		byRevision[rev] = append(byRevision[rev], r)
		paths[r.at] = true
	}
	for _, r := range handWritten {
		paths[r.at] = true
	}
	for _, r := range changed {
		paths[r.at] = true
	}
	held, err := heldTranslations(ctx, tx, projectID, stream, paths)
	if err != nil {
		return err
	}
	holds := func(at itemUnitVariant, revision string) bool { return held[at].revision == revision }

	var credits []translationCredit
	for _, w := range handWritten {
		if !holds(w.at, w.revision) {
			continue // the write describes another translation than the one held
		}
		for _, o := range byRevision[unitRevision{w.at.unit, w.at.variant, w.revision}] {
			if o.at == w.at || o.author == w.author || holds(o.at, o.revision) {
				continue
			}
			credits = append(credits, translationCredit{held[w.at].blockID, w.at.variant, w.revision, o.author})
		}
	}
	for _, c := range changed {
		if holds(c.at, c.revision) {
			continue
		}
		for _, o := range byRevision[unitRevision{c.at.unit, c.at.variant, c.revision}] {
			if o.at == c.at || o.author == c.author || !holds(o.at, o.revision) {
				continue
			}
			credits = append(credits, translationCredit{held[o.at].blockID, o.at.variant, o.revision, c.author})
		}
	}
	return insertCredits(ctx, tx, projectID, stream, credits)
}

// recordedWritersOf reads what edition_writers records for items.
func recordedWritersOf(ctx context.Context, tx Runner, projectID, stream string, items []string) ([]recordedWriter, error) {
	if len(items) == 0 {
		return nil, nil
	}
	rows, err := tx.QueryContext(ctx,
		`SELECT item_name, unit, variant, revision, author FROM edition_writers
		 WHERE project_id=$1 AND stream=$2 AND item_name = ANY($3::text[])`,
		projectID, stream, items)
	if err != nil {
		return nil, fmt.Errorf("read who wrote the translations a push writes: %w", err)
	}
	return scanRecordedWriters(rows)
}

// recordedWritersOfRevisions reads the edition_writers rows, at any path,
// that record one of the revisions wanted names.
func recordedWritersOfRevisions(ctx context.Context, tx Runner, projectID, stream string, wanted map[unitRevision]bool) ([]recordedWriter, error) {
	units := make([]string, 0, len(wanted))
	variants := make([]string, 0, len(wanted))
	revisions := make([]string, 0, len(wanted))
	for r := range wanted {
		units, variants, revisions = append(units, r.unit), append(variants, r.variant), append(revisions, r.revision)
	}
	rows, err := tx.QueryContext(ctx,
		`SELECT w.item_name, w.unit, w.variant, w.revision, w.author
		 FROM unnest($3::text[], $4::text[], $5::text[]) AS v(unit, variant, revision)
		 JOIN edition_writers w ON w.project_id=$1 AND w.stream=$2
		   AND w.unit=v.unit AND w.variant=v.variant AND w.revision=v.revision`,
		projectID, stream, units, variants, revisions)
	if err != nil {
		return nil, fmt.Errorf("read who else wrote the translations a push writes: %w", err)
	}
	return scanRecordedWriters(rows)
}

func scanRecordedWriters(rows *sql.Rows) ([]recordedWriter, error) {
	out, err := storage.ScanRows(rows, func(sc storage.Scanner) (recordedWriter, error) {
		var r recordedWriter
		err := sc.Scan(&r.at.item, &r.at.unit, &r.at.variant, &r.revision, &r.author)
		return r, err
	})
	if err != nil {
		return nil, fmt.Errorf("read who wrote a translation: %w", err)
	}
	return out, nil
}

// heldTranslations reads the block each path holds for its unit and the
// revision of its translation into the path's variant. A path that holds no
// block for the unit is absent.
func heldTranslations(ctx context.Context, tx Runner, projectID, stream string, paths map[itemUnitVariant]bool) (map[itemUnitVariant]heldTranslation, error) {
	items := make([]string, 0, len(paths))
	units := make([]string, 0, len(paths))
	variants := make([]string, 0, len(paths))
	for p := range paths {
		items, units, variants = append(items, p.item), append(units, p.unit), append(variants, p.variant)
	}
	rows, err := tx.QueryContext(ctx,
		`SELECT v.item, v.unit, v.variant, b.id, COALESCE(t.target_json, 'null'::jsonb)
		 FROM unnest($3::text[], $4::text[], $5::text[]) AS v(item, unit, variant)
		 JOIN blocks b ON b.project_id=$1 AND b.stream=$2 AND b.item_name=v.item
		   AND b.source_id=v.unit AND b.source_id <> ''
		 LEFT JOIN translations t ON t.project_id=$1 AND t.stream=$2
		   AND t.block_id=b.id AND t.locale=v.variant`,
		projectID, stream, items, units, variants)
	if err != nil {
		return nil, fmt.Errorf("read the translations a push leaves: %w", err)
	}
	type row struct {
		at      itemUnitVariant
		blockID string
		target  []byte
	}
	read, err := storage.ScanRows(rows, func(sc storage.Scanner) (row, error) {
		var r row
		err := sc.Scan(&r.at.item, &r.at.unit, &r.at.variant, &r.blockID, &r.target)
		return r, err
	})
	if err != nil {
		return nil, fmt.Errorf("read the translations a push leaves: %w", err)
	}
	out := make(map[itemUnitVariant]heldTranslation, len(read))
	for _, r := range read {
		out[r.at] = heldTranslation{blockID: r.blockID, revision: heldRevision(r.at.variant, r.target)}
	}
	return out, nil
}

// heldRevision is the revision of the translation target_json holds, as an
// edition write names it, or empty for none.
func heldRevision(variant string, targetJSON []byte) string {
	if len(targetJSON) == 0 || string(targetJSON) == "null" {
		return ""
	}
	key, err := model.ParseEditionKey(variant)
	if err != nil {
		return ""
	}
	tgt, err := UnmarshalTargetJSON(targetJSON)
	if err != nil {
		return ""
	}
	return model.RunsRevision(key.Canonical(), tgt.Runs)
}

// creditChunk bounds the rows one statement inserts.
const creditChunk = 1000

// insertCredits adds credits, keeping any the table already holds.
func insertCredits(ctx context.Context, tx Runner, projectID, stream string, credits []translationCredit) error {
	for start := 0; start < len(credits); start += creditChunk {
		chunk := credits[start:min(start+creditChunk, len(credits))]
		args := []any{projectID, stream}
		values := make([]string, len(chunk))
		for i, c := range chunk {
			n := len(args)
			values[i] = fmt.Sprintf("($1,$2,$%d,$%d,$%d,$%d)", n+1, n+2, n+3, n+4)
			args = append(args, c.blockID, c.variant, c.revision, c.author)
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO translation_credits (project_id, stream, block_id, variant, revision, author)
			 VALUES `+strings.Join(values, ",")+`
			 ON CONFLICT DO NOTHING`,
			args...); err != nil {
			return fmt.Errorf("credit the writers of translations a push moved: %w", err)
		}
	}
	return nil
}

// TargetCredits implements platstore.TargetAuthorStore.
func (s *PostgresStore) TargetCredits(ctx context.Context, projectID, stream string, blockIDs, locales []string) (map[platstore.TargetRef]platstore.TargetCredit, error) {
	return targetCreditsOn(ctx, s.db, projectID, stream, blockIDs, locales)
}

// TargetCredits implements platstore.PushApplier, on the push's transaction.
func (a pushApply) TargetCredits(ctx context.Context, projectID, stream string, blockIDs, locales []string) (map[platstore.TargetRef]platstore.TargetCredit, error) {
	return targetCreditsOn(ctx, a.tx, projectID, stream, blockIDs, locales)
}

// targetCreditsOn reads the credits of each (block, locale) target for the
// revision its translation holds now, on q. A credit for a revision the
// translation no longer holds is left out.
func targetCreditsOn(ctx context.Context, q Runner, projectID, stream string, blockIDs, locales []string) (map[platstore.TargetRef]platstore.TargetCredit, error) {
	out := map[platstore.TargetRef]platstore.TargetCredit{}
	if len(blockIDs) == 0 || len(locales) == 0 {
		return out, nil
	}
	rows, err := q.QueryContext(ctx,
		`SELECT c.block_id, c.variant, c.revision, c.author, t.target_json
		 FROM translation_credits c
		 JOIN translations t ON t.project_id=c.project_id AND t.stream=c.stream
		   AND t.block_id=c.block_id AND t.locale=c.variant
		 WHERE c.project_id=$1 AND c.stream=$2
		   AND c.block_id = ANY($3::text[]) AND c.variant = ANY($4::text[])
		 ORDER BY c.block_id, c.variant, c.author`,
		projectID, storeutil.DefaultStream(stream), blockIDs, locales)
	if err != nil {
		return nil, fmt.Errorf("read the credited writers of translations: %w", err)
	}
	type row struct {
		ref              platstore.TargetRef
		revision, author string
		target           []byte
	}
	read, err := storage.ScanRows(rows, func(sc storage.Scanner) (row, error) {
		var r row
		err := sc.Scan(&r.ref.BlockID, &r.ref.Locale, &r.revision, &r.author, &r.target)
		return r, err
	})
	if err != nil {
		return nil, fmt.Errorf("read the credited writers of translations: %w", err)
	}
	for _, r := range read {
		if r.revision == "" || heldRevision(r.ref.Locale, r.target) != r.revision {
			continue
		}
		c := out[r.ref]
		c.Revision = r.revision
		c.Authors = append(c.Authors, r.author)
		out[r.ref] = c
	}
	return out, nil
}
