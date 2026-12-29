package sqlitestore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/store/internal/storeutil"
	"github.com/neokapi/neokapi/core/id"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// The decision ledger, SQLite flavor: the same contract the Postgres store
// implements (bowrain/store/decisions.go): unit_decisions folds the event log
// to latest-per-(item, unit, variant), block_history keeps the events, and
// target_json.status is a written projection. One contract, two backends.

// UpsertUnitDecisions implements platstore.DecisionStore.
// resolveItemIDSQLite is the item a decision names, by identity rather than
// address. Mirrors resolveItemIDPg: see it for why an unknown name gets a row
// rather than an empty key.
func resolveItemIDSQLite(ctx context.Context, tx *sql.Tx, projectID, stream, itemName string) (string, error) {
	if itemName == "" {
		return "", nil
	}
	var itemID string
	err := tx.QueryRowContext(ctx,
		`SELECT id FROM items WHERE project_id=? AND stream=? AND name=?`,
		projectID, stream, itemName).Scan(&itemID)
	if err == nil {
		return itemID, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("resolve item %q: %w", itemName, err)
	}
	itemID = id.New()
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO items (id, project_id, stream, name, format, item_type)
		 VALUES (?,?,?,?,'','file')
		 ON CONFLICT (project_id, stream, name) DO NOTHING`,
		itemID, projectID, stream, itemName); err != nil {
		return "", fmt.Errorf("record item %q for its decisions: %w", itemName, err)
	}
	if err := tx.QueryRowContext(ctx,
		`SELECT id FROM items WHERE project_id=? AND stream=? AND name=?`,
		projectID, stream, itemName).Scan(&itemID); err != nil {
		return "", fmt.Errorf("resolve item %q after recording it: %w", itemName, err)
	}
	return itemID, nil
}

func (s *SQLiteStore) UpsertUnitDecisions(ctx context.Context, projectID, stream string, decisions []venue.UnitDecision) (int, error) {
	if len(decisions) == 0 {
		return 0, nil
	}
	stream = storeutil.DefaultStream(stream)

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("begin decisions tx: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit; the commit error is what matters

	changed := 0
	at := time.Now()
	now := at.UTC().Format(time.RFC3339)
	verdictStamp := bstore.FormatVerdictAt(at)
	for _, d := range decisions {
		if d.Unit == "" || d.Variant == "" {
			continue
		}

		itemID, err := resolveItemIDSQLite(ctx, tx, projectID, stream, d.ItemName)
		if err != nil {
			return changed, err
		}

		var old venue.UnitDecision
		var tally platstore.RejectionTally
		var haveOld bool
		var parked int
		row := tx.QueryRowContext(ctx,
			`SELECT status, revision, basis, review_state, decided_by, decided_at, note, reasons, agent_host, parked, assignee,
				governing_fingerprint, updated, rejection_basis, rejection_count, verdict_at
			 FROM unit_decisions
			 WHERE project_id=? AND stream=? AND item_id=? AND unit=? AND variant=?`,
			projectID, stream, itemID, d.Unit, d.Variant)
		var verdictAt sql.NullString
		switch err := row.Scan(&old.Status, &old.Revision, &old.Basis, &old.ReviewState, &old.DecidedBy,
			&old.DecidedAt, &old.Note, reasonsInto(&old.Reasons), &old.AgentHost, &parked, &old.Assignee, &old.GoverningFingerprint, &old.Updated,
			&tally.Basis, &tally.Count, &verdictAt); {
		case err == nil:
			old.Parked = parked != 0
			haveOld = true
		case err == sql.ErrNoRows:
		default:
			return changed, fmt.Errorf("read decision %s/%s: %w", d.Unit, d.Variant, err)
		}
		d.Reasons = venue.NormalizeReasons(d.Reasons)
		// A client older than agent_host folds the agent host into the
		// note; the store keeps the note as the person typed it and the host
		// as its own column. A stored row written that way is left as it
		// is: it is the same record (venue.SameDecision) and is read the
		// same way.
		d = venue.SplitNote(d)
		var stored *venue.UnitDecision
		if haveOld {
			stored = &old
			d = venue.CarryReasons(old, d)
			d = venue.CarryHost(venue.SplitNote(old), d)
			if bstore.DecisionUnchanged(old, d) {
				continue
			}
			if old.Updated != "" && d.Updated != "" && d.Updated < old.Updated {
				continue // last-writer-wins: never roll a newer decision back
			}
		}
		// A store accepts what it already holds. Only what this record states
		// anew is checked, after the comparisons above, so an echo of a
		// stored record passes whatever it carries. The push refuses a new
		// one per decision before it gets here (jobs.pushGovernor), so this
		// is the last line for any other writer.
		if err := venue.CheckStatedInput(stored, d); err != nil {
			return changed, fmt.Errorf("decision %s/%s: %w", d.Unit, d.Variant, err)
		}
		// A rejection that names no source judged the one the block holds,
		// and counts against it.
		counted := d
		if counted.ReviewState == venue.ReviewStateRejected && counted.Basis == "" && d.ItemName != "" {
			err := tx.QueryRowContext(ctx,
				`SELECT source_revision FROM blocks WHERE project_id=? AND stream=? AND item_name=? AND source_id=?`,
				projectID, stream, d.ItemName, d.Unit).Scan(&counted.Basis)
			if err != nil && err != sql.ErrNoRows {
				return changed, fmt.Errorf("resolve rejected block %s/%s: %w", d.ItemName, d.Unit, err)
			}
		}
		tally = platstore.CountRejection(stored, tally, counted)
		// The verdict time moves only with the verdict, as in the Postgres
		// store.
		if !haveOld || platstore.VerdictChanged(old, d) {
			verdictAt = sql.NullString{String: verdictStamp, Valid: true}
		}

		if _, err := tx.ExecContext(ctx,
			`INSERT INTO unit_decisions
				(project_id, stream, item_id, item_name, unit, variant, status, revision, basis,
				 review_state, decided_by, decided_at, note, reasons, agent_host, parked, assignee, governing_fingerprint, updated, updated_at,
				 rejection_basis, rejection_count, verdict_at)
			 VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
			 ON CONFLICT (project_id, stream, item_id, unit, variant) DO UPDATE SET
				item_name=excluded.item_name,
				status=excluded.status, revision=excluded.revision, basis=excluded.basis,
				review_state=excluded.review_state, decided_by=excluded.decided_by,
				decided_at=excluded.decided_at, note=excluded.note, reasons=excluded.reasons, agent_host=excluded.agent_host, parked=excluded.parked,
				assignee=excluded.assignee, governing_fingerprint=excluded.governing_fingerprint,
				updated=excluded.updated, updated_at=excluded.updated_at,
				rejection_basis=excluded.rejection_basis, rejection_count=excluded.rejection_count, verdict_at=excluded.verdict_at`,
			projectID, stream, itemID, d.ItemName, d.Unit, d.Variant, d.Status, d.Revision, d.Basis,
			d.ReviewState, d.DecidedBy, d.DecidedAt, d.Note, encodeReasons(d.Reasons), d.AgentHost, boolInt(d.Parked), d.Assignee, d.GoverningFingerprint, d.Updated, now,
			tally.Basis, tally.Count, verdictAt); err != nil {
			return changed, fmt.Errorf("upsert decision %s/%s: %w", d.Unit, d.Variant, err)
		}
		changed++

		var blockID, blockRevision string
		if d.ItemName != "" {
			err := tx.QueryRowContext(ctx,
				`SELECT id, source_revision FROM blocks WHERE project_id=? AND stream=? AND item_name=? AND source_id=?`,
				projectID, stream, d.ItemName, d.Unit).Scan(&blockID, &blockRevision)
			if err != nil && err != sql.ErrNoRows {
				return changed, fmt.Errorf("resolve decision block %s/%s: %w", d.ItemName, d.Unit, err)
			}
		}
		if blockID == "" {
			continue
		}

		if _, err := tx.ExecContext(ctx,
			`INSERT INTO block_history
				(project_id, block_id, locale, change_type, text, origin, author, stream, created_at)
			 VALUES (?,?,?,'decision','',?,?,?,?)`,
			projectID, blockID, d.Variant, d.ReviewState, d.DecidedBy, stream, now); err != nil {
			return changed, fmt.Errorf("log decision %s/%s: %w", d.Unit, d.Variant, err)
		}

		// The projection holds only while both halves of the blessed pairing do:
		// the source it was blessed for (platstore.DecisionProjects), and the
		// translation the row carries.
		if d.Status == "" {
			continue
		}
		if !platstore.DecisionProjects(d.Status, d.Basis, blockRevision) {
			continue
		}
		var targetJSON string
		err = tx.QueryRowContext(ctx,
			`SELECT target_json FROM translations WHERE project_id=? AND stream=? AND block_id=? AND locale=?`,
			projectID, stream, blockID, d.Variant).Scan(&targetJSON)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return changed, fmt.Errorf("read target for decision %s/%s: %w", d.Unit, d.Variant, err)
		}
		tgt, uerr := bstore.UnmarshalTargetJSON([]byte(targetJSON))
		if uerr != nil {
			continue
		}
		if d.Revision != platstore.VariantRevision(d.Variant, tgt.Runs) {
			continue // decision blesses a different translation: stale on arrival
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE translations SET target_json = json_set(target_json, '$.status', ?), updated_at=?
			 WHERE project_id=? AND stream=? AND block_id=? AND locale=?`,
			d.Status, now, projectID, stream, blockID, d.Variant); err != nil {
			return changed, fmt.Errorf("project decision status %s/%s: %w", d.Unit, d.Variant, err)
		}
	}

	if err := tx.Commit(); err != nil {
		return changed, fmt.Errorf("commit decisions: %w", err)
	}
	return changed, nil
}

// ListUnitDecisions implements platstore.DecisionStore.
func (s *SQLiteStore) ListUnitDecisions(ctx context.Context, projectID, stream string) ([]venue.UnitDecision, error) {
	stream = storeutil.DefaultStream(stream)
	rows, err := s.db.QueryContext(ctx,
		`SELECT item_name, unit, variant, status, revision, basis, review_state,
			decided_by, decided_at, note, reasons, agent_host, parked, assignee, governing_fingerprint, updated, verdict_at
		 FROM unit_decisions WHERE project_id=? AND stream=?
		 ORDER BY item_name, unit, variant`,
		projectID, stream)
	if err != nil {
		return nil, fmt.Errorf("list decisions: %w", err)
	}
	defer rows.Close()

	var out []venue.UnitDecision
	for rows.Next() {
		d := venue.UnitDecision{ProjectID: projectID, Stream: stream}
		var parked int
		var verdictAt sql.NullString
		if err := rows.Scan(&d.ItemName, &d.Unit, &d.Variant, &d.Status, &d.Revision, &d.Basis,
			&d.ReviewState, &d.DecidedBy, &d.DecidedAt, &d.Note, reasonsInto(&d.Reasons), &d.AgentHost, &parked, &d.Assignee, &d.GoverningFingerprint, &d.Updated, &verdictAt); err != nil {
			return nil, fmt.Errorf("scan decision: %w", err)
		}
		d.Parked = parked != 0
		d.VerdictAt = verdictAt.String
		out = append(out, d)
	}
	return out, rows.Err()
}

// ListItemLedger implements platstore.DecisionStore, as the Postgres store
// does.
func (s *SQLiteStore) ListItemLedger(ctx context.Context, projectID, stream, itemName string, locale model.LocaleID) ([]platstore.LedgerRow, error) {
	stream = storeutil.DefaultStream(stream)
	tones := string(locale) + ";"
	rows, err := s.db.QueryContext(ctx,
		`SELECT item_name, unit, variant, status, revision, basis, review_state,
			decided_by, decided_at, note, reasons, agent_host, parked, assignee, governing_fingerprint, updated, verdict_at,
			draft_basis, rejection_basis, rejection_count
		 FROM unit_decisions
		 WHERE project_id=? AND stream=? AND item_name=?
		   AND item_id IN (COALESCE((SELECT id FROM items WHERE project_id=? AND stream=? AND name=?), ''), '')
		   AND (variant = ? OR substr(variant, 1, length(?)) = ?)
		 ORDER BY unit, variant`,
		projectID, stream, itemName, projectID, stream, itemName, string(locale), tones, tones)
	if err != nil {
		return nil, fmt.Errorf("list the decisions of %q in %s: %w", itemName, locale, err)
	}
	defer rows.Close()

	var out []platstore.LedgerRow
	for rows.Next() {
		var r platstore.LedgerRow
		var tally platstore.RejectionTally
		d := &r.UnitDecision
		var parked int
		var verdictAt sql.NullString
		if err := rows.Scan(&d.ItemName, &d.Unit, &d.Variant, &d.Status, &d.Revision, &d.Basis,
			&d.ReviewState, &d.DecidedBy, &d.DecidedAt, &d.Note, reasonsInto(&d.Reasons), &d.AgentHost, &parked,
			&d.Assignee, &d.GoverningFingerprint, &d.Updated, &verdictAt,
			&r.DraftBasis, &tally.Basis, &tally.Count); err != nil {
			return nil, fmt.Errorf("scan decision: %w", err)
		}
		d.ProjectID, d.Stream, d.Parked, d.VerdictAt = projectID, stream, parked != 0, verdictAt.String
		if tally.Count > 0 {
			tally.ItemName, tally.Unit, tally.Variant = d.ItemName, d.Unit, d.Variant
			r.Rejections = tally
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ListVerdicts implements platstore.VerdictReader.
func (s *SQLiteStore) ListVerdicts(ctx context.Context, projectID, stream string) ([]platstore.UnitVerdict, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT item_name, unit, variant, review_state FROM unit_decisions
		 WHERE project_id=? AND stream=? AND review_state <> ''
		 ORDER BY item_name, unit, variant`,
		projectID, storeutil.DefaultStream(stream))
	if err != nil {
		return nil, fmt.Errorf("list verdicts: %w", err)
	}
	defer rows.Close()
	var out []platstore.UnitVerdict
	for rows.Next() {
		var v platstore.UnitVerdict
		if err := rows.Scan(&v.ItemName, &v.Unit, &v.Variant, &v.ReviewState); err != nil {
			return nil, fmt.Errorf("scan verdict: %w", err)
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// ListRejectedDecisions implements platstore.RejectionReader.
func (s *SQLiteStore) ListRejectedDecisions(ctx context.Context, projectID, stream, variant string) ([]venue.UnitDecision, error) {
	stream = storeutil.DefaultStream(stream)
	rows, err := s.db.QueryContext(ctx,
		`SELECT item_name, unit, variant, status, revision, basis, review_state,
			decided_by, decided_at, note, reasons, agent_host, parked, assignee, governing_fingerprint, updated, verdict_at
		 FROM unit_decisions
		 WHERE project_id=? AND stream=? AND variant=? AND review_state=?
		 ORDER BY item_name, unit, variant`,
		projectID, stream, variant, venue.ReviewStateRejected)
	if err != nil {
		return nil, fmt.Errorf("list rejected decisions: %w", err)
	}
	defer rows.Close()

	var out []venue.UnitDecision
	for rows.Next() {
		d := venue.UnitDecision{ProjectID: projectID, Stream: stream}
		var parked int
		var verdictAt sql.NullString
		if err := rows.Scan(&d.ItemName, &d.Unit, &d.Variant, &d.Status, &d.Revision, &d.Basis,
			&d.ReviewState, &d.DecidedBy, &d.DecidedAt, &d.Note, reasonsInto(&d.Reasons), &d.AgentHost, &parked, &d.Assignee, &d.GoverningFingerprint, &d.Updated, &verdictAt); err != nil {
			return nil, fmt.Errorf("scan rejected decision: %w", err)
		}
		d.Parked = parked != 0
		d.VerdictAt = verdictAt.String
		out = append(out, d)
	}
	return out, rows.Err()
}

// GetUnitDecision implements platstore.UnitDecisionReader.
func (s *SQLiteStore) GetUnitDecision(ctx context.Context, projectID, stream, itemName, unit, variant string) (*venue.UnitDecision, error) {
	stream = storeutil.DefaultStream(stream)
	d := venue.UnitDecision{ProjectID: projectID, Stream: stream}
	var parked int
	var verdictAt sql.NullString
	err := s.db.QueryRowContext(ctx,
		`SELECT item_name, unit, variant, status, revision, basis, review_state,
			decided_by, decided_at, note, reasons, agent_host, parked, assignee, governing_fingerprint, updated, verdict_at
		 FROM unit_decisions
		 WHERE project_id=? AND stream=? AND item_name=? AND unit=? AND variant=?`,
		projectID, stream, itemName, unit, variant).
		Scan(&d.ItemName, &d.Unit, &d.Variant, &d.Status, &d.Revision, &d.Basis,
			&d.ReviewState, &d.DecidedBy, &d.DecidedAt, &d.Note, reasonsInto(&d.Reasons), &d.AgentHost, &parked, &d.Assignee, &d.GoverningFingerprint, &d.Updated, &verdictAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get decision: %w", err)
	}
	d.Parked = parked != 0
	d.VerdictAt = verdictAt.String
	return &d, nil
}

// TallyDecisionBasis implements platstore.DecisionStore: the SQLite mirror of
// the Postgres grading, joining each decision's recorded basis to the revision
// of the block's current source, and its draft basis beside it for the two
// owed counts. The rejected count reads the verdict as well, for the units a
// reviewer turned down on a source nothing has changed, which the stale
// grading cannot see, and bstore.TallyRejected compares their wording.
func (s *SQLiteStore) TallyDecisionBasis(ctx context.Context, projectID, stream string) ([]platstore.DecisionBasisTally, error) {
	stream = storeutil.DefaultStream(stream)
	rows, err := s.db.QueryContext(ctx,
		`SELECT d.item_name, d.variant,
			COALESCE(SUM(CASE WHEN `+basisStale+` THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN d.basis = '' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN `+basisStale+`
				AND NOT `+draftCurrent+`
				AND (d.review_state = '`+venue.ReviewStateRejected+`' AND EXISTS (SELECT 1 FROM translations t
					WHERE t.project_id = b.project_id AND t.stream = b.stream
					AND t.block_id = b.id AND t.locale = d.variant)
				OR EXISTS (SELECT 1 FROM translations t
					WHERE t.project_id = b.project_id AND t.stream = b.stream
					AND t.block_id = b.id AND t.locale = d.variant AND NOT `+storeutil.SQLiteWrittenByHand+`))
				THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN `+owesDraft+`
				AND NOT `+basisStale+`
				AND EXISTS (SELECT 1 FROM translations t
					WHERE t.project_id = b.project_id AND t.stream = b.stream
					AND t.block_id = b.id AND t.locale = d.variant)
				THEN 1 ELSE 0 END), 0)
		 FROM unit_decisions d
		 JOIN blocks b ON b.project_id = d.project_id
			AND b.stream = d.stream
			AND b.item_id = d.item_id
			AND b.source_id = d.unit
		 WHERE d.project_id=? AND d.stream=? AND `+storeutil.SQLiteAsksForTranslation+`
		 GROUP BY d.item_name, d.variant
		 ORDER BY d.item_name, d.variant`,
		projectID, stream)
	if err != nil {
		return nil, fmt.Errorf("tally decision basis: %w", err)
	}
	defer rows.Close()

	var out []platstore.DecisionBasisTally
	for rows.Next() {
		var t platstore.DecisionBasisTally
		if err := rows.Scan(&t.ItemName, &t.Variant, &t.Stale, &t.BasisUnknown, &t.Owed, &t.RejectedOwed); err != nil {
			return nil, fmt.Errorf("scan decision basis tally: %w", err)
		}
		out = append(out, t)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	derived, err := s.db.QueryContext(ctx, `SELECT i.name, t.locale, COUNT(*), SUM(CASE WHEN `+storeutil.SQLiteWrittenByHand+` THEN 0 ELSE 1 END)
		 FROM translations t
		 JOIN blocks b ON b.project_id = t.project_id AND b.stream = t.stream AND b.id = t.block_id
		 JOIN items i ON i.project_id = b.project_id AND i.stream = b.stream AND i.id = b.item_id
		 WHERE t.project_id=? AND t.stream=? AND `+storeutil.SQLiteAsksForTranslation+`
		   AND `+derivedStale+`
		   AND NOT EXISTS (SELECT 1 FROM unit_decisions d
			WHERE d.project_id = b.project_id AND d.stream = b.stream
			AND d.item_id = b.item_id AND d.unit = b.source_id AND d.variant = t.locale)
		 GROUP BY i.name, t.locale`, projectID, stream)
	if err != nil {
		return nil, fmt.Errorf("tally derived basis: %w", err)
	}
	defer derived.Close()
	for derived.Next() {
		var item, variant string
		var stale, owed int
		if err := derived.Scan(&item, &variant, &stale, &owed); err != nil {
			return nil, fmt.Errorf("scan derived basis tally: %w", err)
		}
		out = platstore.AddDerivedStale(out, item, variant, stale, owed)
	}
	if err := derived.Err(); err != nil {
		return nil, err
	}
	rejected, err := s.db.QueryContext(ctx, rejectedTargets, projectID, stream)
	if err != nil {
		return nil, fmt.Errorf("tally the rejected translations: %w", err)
	}
	return bstore.TallyRejected(out, rejected)
}

// TallyGoverningBases implements platstore.GoverningTallier: the SQLite mirror
// of the Postgres grouped read of approvals by governing fingerprint.
func (s *SQLiteStore) TallyGoverningBases(ctx context.Context, projectID, stream string) ([]platstore.GoverningBasisTally, error) {
	stream = storeutil.DefaultStream(stream)
	rows, err := s.db.QueryContext(ctx,
		`SELECT d.item_name, d.variant, d.governing_fingerprint, COUNT(*)
		 FROM unit_decisions d
		 JOIN blocks b ON b.project_id = d.project_id
			AND b.stream = d.stream
			AND b.item_id = d.item_id
			AND b.source_id = d.unit
		 WHERE d.project_id = ? AND d.stream = ? AND d.review_state = ? AND b.translatable
		 GROUP BY d.item_name, d.variant, d.governing_fingerprint
		 ORDER BY d.item_name, d.variant, d.governing_fingerprint`,
		projectID, stream, venue.ReviewStateApproved)
	if err != nil {
		return nil, fmt.Errorf("tally governing bases: %w", err)
	}
	defer rows.Close()
	var out []platstore.GoverningBasisTally
	for rows.Next() {
		var t platstore.GoverningBasisTally
		if err := rows.Scan(&t.ItemName, &t.Variant, &t.Fingerprint, &t.Approvals); err != nil {
			return nil, fmt.Errorf("scan governing basis tally: %w", err)
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// RecordDraftBases implements platstore.DecisionStore, mirroring the Postgres
// stamp: one UPDATE per unit, keyed on the item by identity, and no row
// created for a unit the ledger does not hold.
func (s *SQLiteStore) RecordDraftBases(ctx context.Context, projectID, stream string, drafts []platstore.DraftBasis) error {
	if len(drafts) == 0 {
		return nil
	}
	stream = storeutil.DefaultStream(stream)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin draft basis tx: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit; the commit error is what matters

	now := time.Now().UTC().Format(time.RFC3339)
	for _, d := range drafts {
		if d.ItemName == "" || d.Unit == "" || d.Variant == "" {
			continue
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE unit_decisions SET draft_basis=?, updated_at=?
			 WHERE project_id=? AND stream=? AND unit=? AND variant=?
			   AND item_id = (SELECT id FROM items WHERE project_id=? AND stream=? AND name=?)`,
			d.Basis, now, projectID, stream, d.Unit, d.Variant, projectID, stream, d.ItemName); err != nil {
			return fmt.Errorf("record draft basis %s/%s: %w", d.Unit, d.Variant, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit draft bases: %w", err)
	}
	return nil
}

// ListDraftBases implements platstore.DecisionStore.
func (s *SQLiteStore) ListDraftBases(ctx context.Context, projectID, stream string) ([]platstore.DraftBasis, error) {
	stream = storeutil.DefaultStream(stream)
	rows, err := s.db.QueryContext(ctx,
		`SELECT item_name, unit, variant, draft_basis
		 FROM unit_decisions WHERE project_id=? AND stream=? AND draft_basis <> ''
		 ORDER BY item_name, unit, variant`,
		projectID, stream)
	if err != nil {
		return nil, fmt.Errorf("list draft bases: %w", err)
	}
	defer rows.Close()

	var out []platstore.DraftBasis
	for rows.Next() {
		var d platstore.DraftBasis
		if err := rows.Scan(&d.ItemName, &d.Unit, &d.Variant, &d.Basis); err != nil {
			return nil, fmt.Errorf("scan draft basis: %w", err)
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

var _ platstore.RejectionLedger = (*SQLiteStore)(nil)

// RecordRepeatedDrafts implements platstore.RejectionLedger, as the Postgres
// store does.
func (s *SQLiteStore) RecordRepeatedDrafts(ctx context.Context, projectID, stream string, drafts []platstore.DraftBasis) error {
	stream = storeutil.DefaultStream(stream)
	now := time.Now().UTC().Format(time.RFC3339)
	for _, d := range drafts {
		if d.ItemName == "" || d.Unit == "" || d.Variant == "" {
			continue
		}
		if _, err := s.db.ExecContext(ctx,
			`UPDATE unit_decisions SET
				rejection_count = CASE WHEN rejection_count > 0 AND rejection_basis = ? THEN rejection_count + 1 ELSE 1 END,
				rejection_basis = ?, updated_at = ?
			 WHERE project_id=? AND stream=? AND unit=? AND variant=?
			   AND item_id = (SELECT id FROM items WHERE project_id=? AND stream=? AND name=?)`,
			d.Basis, d.Basis, now, projectID, stream, d.Unit, d.Variant, projectID, stream, d.ItemName); err != nil {
			return fmt.Errorf("record repeated draft %s/%s: %w", d.Unit, d.Variant, err)
		}
	}
	return nil
}

// ListRejectionTallies implements platstore.RejectionLedger.
func (s *SQLiteStore) ListRejectionTallies(ctx context.Context, projectID, stream string) ([]platstore.RejectionTally, error) {
	stream = storeutil.DefaultStream(stream)
	rows, err := s.db.QueryContext(ctx,
		`SELECT item_name, unit, variant, rejection_basis, rejection_count
		 FROM unit_decisions WHERE project_id=? AND stream=? AND rejection_count > 0
		 ORDER BY item_name, unit, variant`,
		projectID, stream)
	if err != nil {
		return nil, fmt.Errorf("list rejection tallies: %w", err)
	}
	defer rows.Close()

	var out []platstore.RejectionTally
	for rows.Next() {
		var t platstore.RejectionTally
		if err := rows.Scan(&t.ItemName, &t.Unit, &t.Variant, &t.Basis, &t.Count); err != nil {
			return nil, fmt.Errorf("scan rejection tally: %w", err)
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// basisStale is the SQL twin of platstore.BasisStale over the decision row d
// and its block b, as the Postgres store's pgBasisStale.
const basisStale = `(d.basis <> '' AND d.basis <> b.source_revision)`

// draftCurrent says the row's draft mark names the source the block holds now.
// derivedStale mirrors the Postgres grading of a translation's recorded
// derivation against the source the block holds now.
const derivedStale = `(COALESCE(json_extract(t.target_json, '$.derived.rev'), '') <> ''
	AND json_extract(t.target_json, '$.derived.rev') <> b.source_revision
	AND instr(COALESCE(json_extract(t.target_json, '$.derived.from'), ''), ';') = 0)`

const draftCurrent = `(d.draft_basis <> '' AND d.draft_basis = b.source_revision)`

// settleDecisionProjections re-derives the projected statuses of every target
// of a block whose SOURCE just changed, against the decision ledger: the
// SQLite mirror of settleDecisionProjectionsPg, grading through the same
// shared bstore.SettleDecisionProjection.
func settleDecisionProjections(ctx context.Context, tx *sql.Tx, projectID, stream, blockID, sourceRevision string) error {
	// The ledger keys on the unit identity (item + source_id), not the block id.
	var itemID, unit string
	if err := tx.QueryRowContext(ctx,
		`SELECT item_id, source_id FROM blocks WHERE project_id=? AND stream=? AND id=?`,
		projectID, stream, blockID).Scan(&itemID, &unit); err != nil {
		return fmt.Errorf("look up the key of block %s: %w", blockID, err)
	}

	rows, err := tx.QueryContext(ctx,
		`SELECT t.stream, t.locale, COALESCE(json_extract(t.target_json, '$.status'),''), t.target_json,
			COALESCE(d.status,''), COALESCE(d.basis,''), COALESCE(d.revision,'')
		 FROM translations t
		 LEFT JOIN unit_decisions d
			ON d.project_id=t.project_id AND d.stream=t.stream
			AND d.item_id=? AND d.unit=? AND d.variant=t.locale
		 WHERE t.project_id=? AND t.stream=? AND t.block_id=?`,
		itemID, unit, projectID, stream, blockID)
	if err != nil {
		return fmt.Errorf("read projections for block %s: %w", blockID, err)
	}
	var settled []bstore.DecisionProjection
	for rows.Next() {
		var p bstore.DecisionProjection
		var targetJSON string
		if err := rows.Scan(&p.Stream, &p.Locale, &p.Status, &targetJSON,
			&p.DecisionStatus, &p.DecisionBasis, &p.DecisionRevision); err != nil {
			rows.Close()
			return fmt.Errorf("scan projection for block %s: %w", blockID, err)
		}
		p.TargetRevision = bstore.TargetRevisionFromJSON(p.Locale, targetJSON)
		settled = append(settled, p)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	now := time.Now().UTC().Format(time.RFC3339)
	for _, p := range settled {
		status, event, changed := bstore.SettleDecisionProjection(p, sourceRevision)
		if !changed {
			continue
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE translations SET target_json = json_set(target_json, '$.status', ?), updated_at=?
			 WHERE project_id=? AND stream=? AND block_id=? AND locale=?`,
			status, now, projectID, p.Stream, blockID, p.Locale); err != nil {
			return fmt.Errorf("settle projection for block %s: %w", blockID, err)
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO block_history
				(project_id, block_id, locale, change_type, origin, author, stream, created_at)
			 VALUES (?,?,?,?,'','system',?,?)`,
			projectID, blockID, p.Locale, event, p.Stream, now); err != nil {
			return fmt.Errorf("log settled projection for block %s: %w", blockID, err)
		}
	}
	return nil
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
