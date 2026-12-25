package projectdb

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"sync"

	"github.com/neokapi/neokapi/core/model"
)

// FileDecisionHealth is how the recorded bases on one file stand against the
// source the block cache holds now.
type FileDecisionHealth struct {
	// Collection is the label the block cache files the file's blocks under.
	Collection string
	// Document is the file, relative to the project root.
	Document string
	// Stale counts the units whose record names a source the file has since
	// changed: a decision's basis, or the loop's own basis for a translation
	// nobody has decided.
	Stale int
	// AwaitingReview counts the stale decisions whose translation has been
	// replaced since the decision, as the block history last recorded it, so
	// the unit waits on a person rather than on a draft.
	AwaitingReview int
}

// DecisionHealth grades this checkout's recorded bases per file, live, by
// equality joins of the ledger's view and the block history against the block
// cache's document, unit and source revision columns. It reads no payload.
//
// The grading is `kapi status`'s:
//
//   - A decision is stale when its basis is none of the block's source
//     revisions, or, for a record made before revisions, when its content hash
//     differs from the source's.
//   - A stale decision awaits review when the block history's latest change to
//     its translation left another revision than the one it blessed.
//   - A unit with no decision is graded by the loop's latest write to it.
//
// `kapi status` reads the translation on disk, and this reads the block
// history's record of it, so a translation edited outside kapi is graded as
// kapi last wrote it until kapi reads it back. A row extracted before the
// cache carried revisions grades nothing (BlockStoreStale).
func (d *DB) DecisionHealth(ctx context.Context) ([]FileDecisionHealth, error) {
	w := d.Work()
	if w == nil {
		return nil, ErrNoStore
	}
	checkout := w.Checkout()
	byFile := map[[2]string]*FileDecisionHealth{}
	at := func(collection, document string) *FileDecisionHealth {
		k := [2]string{collection, document}
		h, ok := byFile[k]
		if !ok {
			h = &FileDecisionHealth{Collection: collection, Document: document}
			byFile[k] = h
		}
		return h
	}
	// The two grades read disjoint units, so they run side by side, each on
	// its own joined connection. A pool of one connection runs them in turn.
	type row struct {
		collection, document string
		stale, awaiting      int
	}
	grade := func(what, query string, args ...any) ([]row, error) {
		var out []row
		err := d.Join(ctx, func(ctx context.Context, conn *sql.Conn) error {
			rows, err := conn.QueryContext(ctx, query, args...)
			if err != nil {
				return err
			}
			return scanHealth(rows, func(collection, document string, stale, awaiting int) {
				out = append(out, row{collection, document, stale, awaiting})
			})
		})
		if err != nil {
			return nil, fmt.Errorf("projectdb: grade %s: %w", what, err)
		}
		return out, nil
	}
	var loop []row
	var loopErr error
	var wg sync.WaitGroup
	wg.Go(func() {
		loop, loopErr = grade("the loop's bases", loopHealthQuery, checkout,
			string(model.TargetStatusEstablished), string(model.TargetStatusDraft), model.AbsentRevision)
	})
	decisions, err := grade("decisions", decisionHealthQuery, checkout,
		string(model.TargetStatusEstablished), string(model.TargetStatusDraft))
	wg.Wait()
	if err != nil {
		return nil, err
	}
	if loopErr != nil {
		return nil, loopErr
	}
	for _, r := range decisions {
		h := at(r.collection, r.document)
		h.Stale += r.stale
		h.AwaitingReview += r.awaiting
	}
	for _, r := range loop {
		at(r.collection, r.document).Stale += r.stale
	}
	out := make([]FileDecisionHealth, 0, len(byFile))
	for _, h := range byFile {
		if h.Stale > 0 || h.AwaitingReview > 0 {
			out = append(out, *h)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Collection != out[j].Collection {
			return out[i].Collection < out[j].Collection
		}
		return out[i].Document < out[j].Document
	})
	return out, nil
}

func scanHealth(rows *sql.Rows, add func(collection, document string, stale, awaiting int)) error {
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var collection, document string
		var stale, awaiting int
		if err := rows.Scan(&collection, &document, &stale, &awaiting); err != nil {
			return err
		}
		add(collection, document, stale, awaiting)
	}
	return rows.Err()
}

// decided says the view record aliased v is a verdict: the latest ledger
// entry at its pairing is an approval (?2) or a rejection (?3) that nothing
// revoked. One seek of the pairing index. The queries below test it
// only on a record already graded stale, which is a few rows of the view, so
// the entry's payload is decoded for those alone.
func decided(v string) string {
	return `(SELECT x.revoked = 0 AND json_extract(x.payload, '$.status') IN (?2, ?3)
    FROM ` + ContextSchema + `.unit_decision x
   WHERE x.scope = ` + v + `.scope AND x.unit = ` + v + `.unit AND x.variant = ` + v + `.variant
     AND x.content_hash = ` + v + `.content_hash AND x.target_hash = ` + v + `.target_hash
     AND x.basis = ` + v + `.basis AND x.revision = ` + v + `.revision AND x.beside = ''
   ORDER BY x.recorded_at DESC, x.rowid DESC LIMIT 1)`
}

// sourceStale is the SQL twin of the basis grading (state.Reading.HoldsBasis
// over the block's source revisions, else the content hash), for a record r
// joined to its block b.
const sourceStale = `(CASE
  WHEN r.basis <> '' THEN r.basis NOT IN (b.source_rev_1, b.source_rev_2, b.source_rev_3, b.source_rev_4)
  WHEN r.content_hash <> '' THEN r.content_hash <> b.source_hash
  ELSE 0 END)`

// decisionHealthQuery grades each record of this checkout's view (?1) against
// its block, found through the path the record's document has here, and keeps
// the stale verdicts. For each it reads the block history's latest change to
// the translation: one seek of its primary key.
var decisionHealthQuery = `
SELECT b.collection, b.document, COUNT(*),
       COALESCE(SUM(CASE WHEN r.revision <> '' THEN
           COALESCE((SELECT h.after FROM ` + ContextSchema + `.block_history h
                      WHERE h.doc = r.scope AND h.block = r.unit AND h.edition = r.variant
                      ORDER BY h.op DESC LIMIT 1), r.revision) <> r.revision
         ELSE 0 END), 0)
  FROM ` + ContextSchema + `.unit_view r
  LEFT JOIN ` + ContextSchema + `.document doc ON doc.checkout = r.checkout AND doc.key = r.scope
  JOIN blocks b ON b.document = COALESCE(NULLIF(doc.path, ''), r.scope) AND b.unit = r.unit
 WHERE r.checkout = ?1 AND b.translatable = 1 AND b.source_rev_1 <> ''
   AND CASE WHEN ` + sourceStale + ` THEN
        ` + decided("r") + ` ELSE 0 END
 GROUP BY b.collection, b.document`

// loopHealthQuery grades the translations no verdict covers by the loop's
// latest write to each: the latest change per edition (one pass over the
// history's primary key), kept when a tool made it with a basis and left a
// translation (?4 is the absent revision), joined to its block through the
// document's path, and counted when it is stale and no verdict of this
// checkout's view covers it.
var loopHealthQuery = `
WITH latest AS (
  SELECT h.doc, h.block, h.edition, h.basis, '' AS content_hash, h.actor, h.after
    FROM (SELECT doc, block, edition, MAX(op) AS op FROM ` + ContextSchema + `.block_history
           WHERE edition <> '' GROUP BY doc, block, edition) l
   CROSS JOIN ` + ContextSchema + `.block_history h
      ON h.doc = l.doc AND h.block = l.block AND h.edition = l.edition AND h.op = l.op
)
SELECT b.collection, b.document, COUNT(*), 0
  FROM latest r
  LEFT JOIN ` + ContextSchema + `.document doc ON doc.checkout = ?1 AND doc.key = r.doc
  JOIN blocks b ON b.document = COALESCE(NULLIF(doc.path, ''), r.doc) AND b.unit = r.block
 WHERE r.actor = 'tool' AND r.basis <> '' AND r.after <> ?4
   AND b.translatable = 1 AND b.source_rev_1 <> ''
   AND CASE WHEN ` + sourceStale + ` THEN
        NOT EXISTS (SELECT 1 FROM ` + ContextSchema + `.unit_view v
                    WHERE v.checkout = ?1 AND v.scope = r.doc AND v.unit = r.block AND v.variant = r.edition
                      AND ` + decided("v") + `) ELSE 0 END
 GROUP BY b.collection, b.document`
