package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/observe"
	"github.com/neokapi/neokapi/bowrain/storage"
	"github.com/neokapi/neokapi/bowrain/store/internal/storeutil"
	"github.com/neokapi/neokapi/core/id"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// The decision ledger is the server counterpart of core/state. It records the
// reviewer, time, lifecycle state and the pairing each decision blesses: the
// translation (revision) and the source it was blessed for (basis).
// unit_decisions stores the latest decision per (item, unit, variant), and
// block_history keeps the events. target_json.status projects the ledger.
//
// Freshness is derived when read. A decision is current while its basis is
// the source revision the block holds and its revision is the translation's.
// A change to either, an inline code included, makes it stale. Source writes
// update the status projection through storeBlocks and decision.stale.

// resolveItemIDPg is the item a decision names, by identity rather than address.
//
// Decisions arrive keyed by item NAME (the vocabulary of the producer
// that read the file) and are stored keyed by the item's id, so a rename moves
// the address and the approvals stay put.
//
// A name this stream does not hold yet gets a row. The ledger is allowed to
// arrive before the content it judges ("stays ledger-only and heals when the
// content arrives"), and a decision that names a file is itself the assertion
// that the file exists. Minting the row is what gives the key something stable
// to point at; without it every ungrounded decision would key on the empty
// string and collide with every other one.
func resolveItemIDPg(ctx context.Context, tx Runner, projectID, stream, itemName string) (string, error) {
	if itemName == "" {
		return "", nil
	}
	var itemID string
	err := tx.QueryRowContext(ctx,
		`SELECT id FROM items WHERE project_id=$1 AND stream=$2 AND name=$3`,
		projectID, stream, itemName).Scan(&itemID)
	if err == nil {
		return itemID, nil
	}
	if err != sql.ErrNoRows {
		return "", fmt.Errorf("resolve item %q: %w", itemName, err)
	}
	itemID = id.New()
	if err := tx.QueryRowContext(ctx,
		`INSERT INTO items (id, project_id, stream, name, format, item_type, created_at, updated_at)
		 VALUES ($1,$2,$3,$4,'','file',NOW(),NOW())
		 ON CONFLICT (project_id, stream, name) DO UPDATE SET name=EXCLUDED.name
		 RETURNING id`,
		itemID, projectID, stream, itemName).Scan(&itemID); err != nil {
		return "", fmt.Errorf("record item %q for its decisions: %w", itemName, err)
	}
	return itemID, nil
}

// decisionReadBatch is how many records one read of the item ids or of the
// stored rows covers.
const decisionReadBatch = 1000

// resolveItemIDsPg is resolveItemIDPg for every item a batch of decisions
// names: one read for each thousand names, and a row minted for each name the
// stream does not hold yet. The empty name maps to the empty id.
func resolveItemIDsPg(ctx context.Context, tx Runner, projectID, stream string, decisions []venue.UnitDecision) (map[string]string, error) {
	out := map[string]string{"": ""}
	var names []string
	for _, d := range decisions {
		if _, seen := out[d.ItemName]; !seen && d.Unit != "" && d.Variant != "" {
			out[d.ItemName] = ""
			names = append(names, d.ItemName)
		}
	}
	for lo := 0; lo < len(names); lo += decisionReadBatch {
		hi := min(lo+decisionReadBatch, len(names))
		rows, err := tx.QueryContext(ctx,
			`SELECT name, id FROM items WHERE project_id=$1 AND stream=$2 AND name = ANY($3)`,
			projectID, stream, names[lo:hi])
		if err != nil {
			return nil, fmt.Errorf("resolve the items of the decisions: %w", err)
		}
		for rows.Next() {
			var name, itemID string
			if err := rows.Scan(&name, &itemID); err != nil {
				rows.Close()
				return nil, fmt.Errorf("scan item: %w", err)
			}
			out[name] = itemID
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, fmt.Errorf("resolve the items of the decisions: %w", err)
		}
	}
	for _, name := range names {
		if out[name] != "" {
			continue
		}
		itemID, err := resolveItemIDPg(ctx, tx, projectID, stream, name)
		if err != nil {
			return nil, err
		}
		out[name] = itemID
	}
	return out, nil
}

// heldKey is a unit_decisions row's key within one project and stream.
type heldKey struct{ itemID, unit, variant string }

// heldDecision is a stored row as the upsert compares it.
type heldDecision struct {
	decision  venue.UnitDecision
	tally     platstore.RejectionTally
	verdictAt sql.NullTime
}

// heldDecisionsPg reads the stored row of every unit a batch of decisions
// names: one read for each thousand records.
func heldDecisionsPg(ctx context.Context, tx Runner, projectID, stream string, itemIDs map[string]string, decisions []venue.UnitDecision) (map[heldKey]heldDecision, error) {
	out := map[heldKey]heldDecision{}
	var items, units, variants []string
	seen := map[heldKey]bool{}
	for _, d := range decisions {
		if d.Unit == "" || d.Variant == "" {
			continue
		}
		k := heldKey{itemID: itemIDs[d.ItemName], unit: d.Unit, variant: d.Variant}
		if seen[k] {
			continue
		}
		seen[k] = true
		items, units, variants = append(items, k.itemID), append(units, k.unit), append(variants, k.variant)
	}
	for lo := 0; lo < len(units); lo += decisionReadBatch {
		hi := min(lo+decisionReadBatch, len(units))
		rows, err := tx.QueryContext(ctx,
			`SELECT d.item_id, d.unit, d.variant, d.status, d.revision, d.basis, d.review_state, d.decided_by, d.decided_at,
				d.note, d.reasons, d.agent_host, d.parked, d.assignee, d.governing_fingerprint, d.updated,
				d.rejection_basis, d.rejection_count, d.verdict_at
			 FROM unit_decisions d
			 JOIN unnest($3::text[], $4::text[], $5::text[]) AS k(item_id, unit, variant)
			   ON d.item_id = k.item_id AND d.unit = k.unit AND d.variant = k.variant
			 WHERE d.project_id=$1 AND d.stream=$2`,
			projectID, stream, items[lo:hi], units[lo:hi], variants[lo:hi])
		if err != nil {
			return nil, fmt.Errorf("read the stored decisions: %w", err)
		}
		for rows.Next() {
			var k heldKey
			var h heldDecision
			old := &h.decision
			if err := rows.Scan(&k.itemID, &k.unit, &k.variant, &old.Status, &old.Revision, &old.Basis, &old.ReviewState, &old.DecidedBy,
				&old.DecidedAt, &old.Note, reasonsInto(&old.Reasons), &old.AgentHost, &old.Parked, &old.Assignee, &old.GoverningFingerprint, &old.Updated,
				&h.tally.Basis, &h.tally.Count, &h.verdictAt); err != nil {
				rows.Close()
				return nil, fmt.Errorf("scan stored decision: %w", err)
			}
			out[k] = h
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, fmt.Errorf("read the stored decisions: %w", err)
		}
	}
	return out, nil
}

// DecisionUnchanged reports whether an incoming decision carries nothing the
// stored row does not already say: the idempotency test for re-pushes. Shared
// with the SQLite store so the two backends cannot disagree on what counts as
// a change.
//
// The comparison lives in core/venue because the freshness ref's
// decisions component is folded from the same field list. Two lists would let a
// record the store skips as unchanged still move the component, and every
// subsequent push would then be refused for a change nobody made.
func DecisionUnchanged(old, next venue.UnitDecision) bool {
	return venue.SameDecision(old, next) && venue.SameReasons(old, next)
}

// UpsertUnitDecisions implements platstore.DecisionStore: idempotent
// last-writer-wins upsert keyed by (item, unit, variant). A record older than
// the stored one (by Updated) is skipped: both ends send full sets, so a
// stale replay must not roll a newer decision back. Each record that actually
// changes appends a block_history event and re-projects the target status,
// when the unit resolves to a stored block and the decision still blesses the
// current translation.
func (s *PostgresStore) UpsertUnitDecisions(ctx context.Context, projectID, stream string, decisions []venue.UnitDecision) (int, error) {
	// A push judges its records against the ledger it read, so a decision
	// waits for a push that is applying.
	tx, err := beginStreamWrite(ctx, s.db, projectID, stream, false)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit; the commit error is what matters

	changed, err := upsertUnitDecisionsTx(ctx, tx, projectID, stream, decisions)
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit decisions: %w", err)
	}
	return changed, nil
}

// blockOfUnitQuery reads the block a unit names in one item. The unique index
// on a block's unit, idx_blocks_source_id, covers only rows with a unit. A
// cached statement runs as a generic plan, where $4 has no known value, so the
// query states that the unit is not empty; without that the planner cannot
// take the index and reads every block of the stream.
const blockOfUnitQuery = `SELECT id, source_revision FROM blocks
	WHERE project_id=$1 AND stream=$2 AND item_name=$3 AND source_id=$4 AND source_id <> ''`

// upsertUnitDecisionsTx is the work, on whatever executor the caller brings. A
// record whose verdict changes is stamped with the time of the write.
func upsertUnitDecisionsTx(ctx context.Context, tx Runner, projectID, stream string, decisions []venue.UnitDecision) (int, error) {
	return upsertDecisionsGivenAt(ctx, tx, projectID, stream, decisions, nil, nil)
}

// verdictTime is a verdict time as the column holds it: UTC, to the
// microsecond.
func verdictTime(t time.Time) time.Time { return t.UTC().Truncate(time.Microsecond) }

// FormatVerdictAt writes a verdict time as venue.UnitDecision.VerdictAt
// carries it.
func FormatVerdictAt(t time.Time) string {
	return verdictTime(t).Format("2006-01-02T15:04:05.000000Z07:00")
}

// verdictAtText reads the column into venue.UnitDecision.VerdictAt.
func verdictAtText(t sql.NullTime) string {
	if !t.Valid {
		return ""
	}
	return FormatVerdictAt(t.Time)
}

// upsertDecisionsGivenAt is upsertUnitDecisionsTx with the time each verdict
// was given, for a verdict given before it reaches this stream
// (CarryDecisions). givenAt is nil, or holds one time per record. A stamped
// that is not nil receives each record written, keyed as it was given, with the
// verdict time it holds after the write.
func upsertDecisionsGivenAt(ctx context.Context, tx Runner, projectID, stream string, decisions []venue.UnitDecision, givenAt []time.Time, stamped *[]venue.VerdictTime) (int, error) {
	if len(decisions) == 0 {
		return 0, nil
	}
	stream = storeutil.DefaultStream(stream)

	changed := 0
	now := time.Now().UTC()
	// Only a review route marks its writes (platstore.WithReviewer); every
	// other write clears what an earlier review recorded.
	reviewer := platstore.ReviewerOf(ctx)
	var reviewedAt *time.Time
	if reviewer != "" {
		reviewedAt = &now
	}
	itemIDs, err := resolveItemIDsPg(ctx, tx, projectID, stream, decisions)
	if err != nil {
		return 0, err
	}
	held, err := heldDecisionsPg(ctx, tx, projectID, stream, itemIDs, decisions)
	if err != nil {
		return 0, err
	}
	for i, d := range decisions {
		if d.Unit == "" || d.Variant == "" {
			continue
		}
		itemID := itemIDs[d.ItemName]
		key := heldKey{itemID: itemID, unit: d.Unit, variant: d.Variant}
		prior, haveOld := held[key]
		old, tally, oldVerdictAt := prior.decision, prior.tally, prior.verdictAt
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
			if DecisionUnchanged(old, d) {
				continue
			}
			// Last-writer-wins by record time: both directions send full sets,
			// so a replay of an older record must not undo a newer decision.
			if old.Updated != "" && d.Updated != "" && d.Updated < old.Updated {
				continue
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
			var blockID string
			err := tx.QueryRowContext(ctx, blockOfUnitQuery,
				projectID, stream, d.ItemName, d.Unit).Scan(&blockID, &counted.Basis)
			if err != nil && err != sql.ErrNoRows {
				return changed, fmt.Errorf("resolve rejected block %s/%s: %w", d.ItemName, d.Unit, err)
			}
		}
		tally = platstore.CountRejection(stored, tally, counted)

		// Whoever gives a verdict now holds the review permission: the routes
		// and the push ask for it. A record that repeats a verdict somebody
		// else gave says nothing about that person.
		byReviewer := reviewer != "" || !haveOld || platstore.VerdictChanged(old, d)

		// The verdict time moves only with the verdict. A record that names
		// one is not trusted for it: on a push it is the producer's base.
		verdictAt := oldVerdictAt
		if !haveOld || platstore.VerdictChanged(old, d) {
			given := now
			if givenAt != nil {
				given = givenAt[i]
			}
			verdictAt = sql.NullTime{Time: verdictTime(given), Valid: true}
		}

		if _, err := tx.ExecContext(ctx,
			`INSERT INTO unit_decisions
				(project_id, stream, item_id, item_name, unit, variant, status, revision, basis,
				 review_state, decided_by, decided_at, note, reasons, agent_host, parked, assignee, governing_fingerprint, updated, updated_at,
				 rejection_basis, rejection_count, reviewed_by, reviewed_at, verdict_at, by_reviewer)
			 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14::jsonb,$15,$16,$17,$18,$19,$20,$21,$22,$23,$24,$25,$26)
			 ON CONFLICT (project_id, stream, item_id, unit, variant) DO UPDATE SET
				item_name=EXCLUDED.item_name,
				status=EXCLUDED.status, revision=EXCLUDED.revision, basis=EXCLUDED.basis,
				review_state=EXCLUDED.review_state, decided_by=EXCLUDED.decided_by,
				decided_at=EXCLUDED.decided_at, note=EXCLUDED.note, reasons=EXCLUDED.reasons, agent_host=EXCLUDED.agent_host, parked=EXCLUDED.parked,
				assignee=EXCLUDED.assignee, governing_fingerprint=EXCLUDED.governing_fingerprint,
				updated=EXCLUDED.updated, updated_at=EXCLUDED.updated_at,
				rejection_basis=EXCLUDED.rejection_basis, rejection_count=EXCLUDED.rejection_count,
				reviewed_by=EXCLUDED.reviewed_by, reviewed_at=EXCLUDED.reviewed_at, verdict_at=EXCLUDED.verdict_at,
				by_reviewer=unit_decisions.by_reviewer OR EXCLUDED.by_reviewer`,
			projectID, stream, itemID, d.ItemName, d.Unit, d.Variant, d.Status, d.Revision, d.Basis,
			d.ReviewState, d.DecidedBy, d.DecidedAt, d.Note, encodeReasons(d.Reasons), d.AgentHost, d.Parked, d.Assignee, d.GoverningFingerprint, d.Updated, now,
			tally.Basis, tally.Count, reviewer, reviewedAt, verdictAt, byReviewer); err != nil {
			return changed, fmt.Errorf("upsert decision %s/%s: %w", d.Unit, d.Variant, err)
		}
		changed++
		if stamped != nil && verdictAt.Valid {
			*stamped = append(*stamped, venue.VerdictTime{
				ItemName: d.ItemName, Unit: d.Unit, Variant: d.Variant, VerdictAt: FormatVerdictAt(verdictAt.Time),
			})
		}
		// A later record of the same unit in this batch is judged against
		// the row as this one left it.
		held[key] = heldDecision{decision: d, tally: tally, verdictAt: verdictAt}

		// Resolve the stored block the unit names. A decision for content this
		// store has never held stays ledger-only and heals when the content
		// arrives.
		var blockID, blockRevision string
		if d.ItemName != "" {
			err := tx.QueryRowContext(ctx, blockOfUnitQuery,
				projectID, stream, d.ItemName, d.Unit).Scan(&blockID, &blockRevision)
			if err != nil && err != sql.ErrNoRows {
				return changed, fmt.Errorf("resolve decision block %s/%s: %w", d.ItemName, d.Unit, err)
			}
		}
		if blockID == "" {
			continue
		}

		// The event, in the log the audit trail already reads.
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO block_history
				(project_id, block_id, locale, change_type, text, origin, author, actor_role, edit_reason, stream, created_at)
			 VALUES ($1,$2,$3,'decision','',$4,$5,$6,$7,$8,$9)`,
			projectID, blockID, d.Variant, d.ReviewState, d.DecidedBy, platstore.DeciderRole(d.DecidedBy),
			d.Note, stream, now); err != nil {
			return changed, fmt.Errorf("log decision %s/%s: %w", d.Unit, d.Variant, err)
		}

		if err := projectDecisionTx(ctx, tx, projectID, stream, blockID, blockRevision, d, now); err != nil {
			return changed, err
		}
	}

	return changed, nil
}

// projectDecisionTx puts a decision's status on the translation it is about,
// only while BOTH halves of the pairing the decision blessed still hold: the
// source it was blessed for (platstore.DecisionProjects), and the translation
// the row currently carries. A decision arriving against a source this store
// has since changed, its wording or an inline code, is recorded but moves
// nothing; projecting it would stamp an approval onto a source nobody approved
// a translation of. A rejection of a translation written outside kapi names no
// source and lowers it all the same.
func projectDecisionTx(ctx context.Context, tx Runner, projectID, stream, blockID, blockRevision string, d venue.UnitDecision, now time.Time) error {
	if d.Status == "" || !platstore.DecisionProjects(d.Status, d.Basis, blockRevision) {
		return nil
	}
	var targetJSON string
	err := tx.QueryRowContext(ctx,
		`SELECT target_json FROM translations WHERE project_id=$1 AND stream=$2 AND block_id=$3 AND locale=$4`,
		projectID, stream, blockID, d.Variant).Scan(&targetJSON)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read target for decision %s/%s: %w", d.Unit, d.Variant, err)
	}
	tgt, uerr := UnmarshalTargetJSON([]byte(targetJSON))
	if uerr != nil {
		return nil //nolint:nilerr // an unreadable target is not this write's to repair
	}
	if d.Revision != platstore.VariantRevision(d.Variant, tgt.Runs) {
		return nil // decision blesses a different translation: stale on arrival
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE translations SET target_json = jsonb_set(target_json, '{status}', to_jsonb($5::text)), updated_at=$6
		 WHERE project_id=$1 AND stream=$2 AND block_id=$3 AND locale=$4`,
		projectID, stream, blockID, d.Variant, d.Status, now); err != nil {
		return fmt.Errorf("project decision status %s/%s: %w", d.Unit, d.Variant, err)
	}
	return nil
}

// CarryDecisions implements platstore.DecisionProvenanceStore. It holds the
// stream's write lock exclusively, so no verdict is recorded between the
// comparison and the write.
func (s *PostgresStore) CarryDecisions(ctx context.Context, projectID, stream string, carried []platstore.CarriedDecision) (int, []platstore.DecisionKey, error) {
	if len(carried) == 0 {
		return 0, nil, nil
	}
	stream = storeutil.DefaultStream(stream)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, nil, fmt.Errorf("begin carried decisions tx: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit; the commit error is what matters
	if err := lockStream(ctx, tx, projectID, stream, true); err != nil {
		return 0, nil, err
	}
	var write []venue.UnitDecision
	var given []time.Time
	var later []platstore.DecisionKey
	for _, c := range carried {
		d := c.Decision
		var held platstore.Verdict
		var verdictAt sql.NullTime
		err := tx.QueryRowContext(ctx,
			`SELECT status, review_state, revision, basis, verdict_at, updated_at FROM unit_decisions
			 WHERE project_id=$1 AND stream=$2 AND item_name=$3 AND unit=$4 AND variant=$5`,
			projectID, stream, d.ItemName, d.Unit, d.Variant).Scan(&held.Decision.Status, &held.Decision.ReviewState,
			&held.Decision.Revision, &held.Decision.Basis, &verdictAt, &held.Written)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return 0, nil, fmt.Errorf("compare the carried decision %s/%s: %w", d.Unit, d.Variant, err)
		}
		held.At = verdictAt.Time
		if err == nil && !(platstore.Verdict{Decision: d, At: c.ReviewedAt}).Replaces(held) {
			later = append(later, platstore.DecisionKey{Item: d.ItemName, Unit: d.Unit, Variant: d.Variant})
			continue
		}
		write = append(write, d)
		given = append(given, c.ReviewedAt)
	}
	n, err := upsertDecisionsGivenAt(ctx, tx, projectID, stream, write, given, nil)
	if err != nil {
		return 0, nil, err
	}
	if err := tx.Commit(); err != nil {
		return 0, nil, fmt.Errorf("commit carried decisions: %w", err)
	}
	return n, later, nil
}

var _ platstore.DecisionProvenanceStore = (*PostgresStore)(nil)

// DecisionProvenance returns what the server recorded about each decision
// of a stream: the member whose review action last wrote it, and when, when
// anything last wrote it, and when its verdict last changed.
func (s *PostgresStore) DecisionProvenance(ctx context.Context, projectID, stream string) (map[platstore.DecisionKey]platstore.DecisionProvenance, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT item_name, unit, variant, reviewed_by, reviewed_at, updated_at, verdict_at,
			status, review_state, revision, basis
		 FROM unit_decisions WHERE project_id=$1 AND stream=$2`,
		projectID, storeutil.DefaultStream(stream))
	if err != nil {
		return nil, fmt.Errorf("list decision provenance: %w", err)
	}
	defer rows.Close()
	out := map[platstore.DecisionKey]platstore.DecisionProvenance{}
	for rows.Next() {
		var k platstore.DecisionKey
		var p platstore.DecisionProvenance
		var reviewedAt, verdictAt sql.NullTime
		if err := rows.Scan(&k.Item, &k.Unit, &k.Variant, &p.ReviewedBy, &reviewedAt, &p.UpdatedAt, &verdictAt,
			&p.Verdict.Status, &p.Verdict.ReviewState, &p.Verdict.Revision, &p.Verdict.Basis); err != nil {
			return nil, fmt.Errorf("scan decision provenance: %w", err)
		}
		if reviewedAt.Valid {
			p.ReviewedAt = reviewedAt.Time
		}
		if verdictAt.Valid {
			p.VerdictAt = verdictAt.Time
			p.Verdict.VerdictAt = FormatVerdictAt(verdictAt.Time)
		}
		p.Verdict.ItemName, p.Verdict.Unit, p.Verdict.Variant = k.Item, k.Unit, k.Variant
		out[k] = p
	}
	return out, rows.Err()
}

// ListUnitDecisions implements platstore.DecisionStore.
func (s *PostgresStore) ListUnitDecisions(ctx context.Context, projectID, stream string) ([]venue.UnitDecision, error) {
	return listUnitDecisionsTx(ctx, s.db, projectID, stream)
}

// listUnitDecisionsTx is the work, on whatever executor the caller brings. A
// push asserts its expected ledger ref on the transaction it is about to write
// through, so the assertion is a compare-and-swap rather than a look and a hope.
func listUnitDecisionsTx(ctx context.Context, tx Querier, projectID, stream string) ([]venue.UnitDecision, error) {
	stream = storeutil.DefaultStream(stream)
	return queryUnitDecisions(ctx, tx, projectID, stream,
		`SELECT `+unitDecisionColumns+`
		 FROM unit_decisions WHERE project_id=$1 AND stream=$2
		 ORDER BY item_name, unit, variant`,
		projectID, stream)
}

// ListItemLedger implements platstore.DecisionStore. The ledger's key finds
// the item's rows by its id. A row the ledger held before items had ids can
// have none, and is found by the name on it.
func (s *PostgresStore) ListItemLedger(ctx context.Context, projectID, stream, itemName string, locale model.LocaleID) ([]platstore.LedgerRow, error) {
	stream = storeutil.DefaultStream(stream)
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+unitDecisionColumns+`, draft_basis, rejection_basis, rejection_count
		 FROM unit_decisions
		 WHERE project_id=$1 AND stream=$2 AND item_name=$3
		   AND item_id IN (COALESCE((SELECT id FROM items WHERE project_id=$1 AND stream=$2 AND name=$3), ''), '')
		   AND (variant = $4 OR starts_with(variant, $4 || ';'))
		 ORDER BY unit, variant`,
		projectID, stream, itemName, string(locale))
	if err != nil {
		return nil, fmt.Errorf("list the decisions of %q in %s: %w", itemName, locale, err)
	}
	defer rows.Close()

	var out []platstore.LedgerRow
	for rows.Next() {
		var r platstore.LedgerRow
		var tally platstore.RejectionTally
		if r.UnitDecision, err = scanUnitDecision(rows, projectID, stream, &r.DraftBasis, &tally.Basis, &tally.Count); err != nil {
			return nil, err
		}
		if tally.Count > 0 {
			tally.ItemName, tally.Unit, tally.Variant = r.ItemName, r.Unit, r.Variant
			r.Rejections = tally
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

var _ platstore.DecisionChangesReader = (*PostgresStore)(nil)

// ListUnitDecisionsSince implements platstore.DecisionChangesReader.
//
// The position is a transaction id. A trigger stamps every row a write
// inserts or updates with the id of the transaction that wrote it
// (written_xid, version 103), and the position returned is the oldest
// transaction still running when the read began (the snapshot's xmin). A
// transaction the read cannot see either was running then, and so has an id
// at or above that xmin, or started later with a larger id, so the next read
// from the position finds its rows whenever it commits. A transaction id is
// the database's own counter, so the comparison has one clock.
//
// A position above the snapshot's xmax is one this database has not issued:
// the client read a different history, as it does after a restore from a
// snapshot taken before its last pull. It is answered with the whole ledger.
func (s *PostgresStore) ListUnitDecisionsSince(ctx context.Context, projectID, stream string, since int64) ([]venue.UnitDecision, int64, error) {
	defer observe.StartSpan(ctx, "db.query", "store.ListUnitDecisionsSince")()
	stream = storeutil.DefaultStream(stream)
	var position, horizon int64
	if err := s.db.QueryRowContext(ctx,
		`SELECT pg_snapshot_xmin(pg_current_snapshot())::text::bigint,
			pg_snapshot_xmax(pg_current_snapshot())::text::bigint`).Scan(&position, &horizon); err != nil {
		return nil, 0, fmt.Errorf("read the decision ledger position: %w", err)
	}
	if since <= 0 || since > horizon {
		out, err := listUnitDecisionsTx(ctx, s.db, projectID, stream)
		return out, position, err
	}
	out, err := queryUnitDecisions(ctx, s.db, projectID, stream,
		`SELECT `+unitDecisionColumns+`
		 FROM unit_decisions WHERE project_id=$1 AND stream=$2 AND written_xid >= $3::text::xid8
		 ORDER BY item_name, unit, variant`,
		projectID, stream, strconv.FormatInt(since, 10))
	return out, position, err
}

// queryUnitDecisions runs a ledger read that selects unitDecisionColumns.
func queryUnitDecisions(ctx context.Context, tx Querier, projectID, stream, query string, args ...any) ([]venue.UnitDecision, error) {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list decisions: %w", err)
	}
	return scanUnitDecisions(rows, projectID, stream)
}

// ListRejectedDecisions implements platstore.RejectionReader. The partial
// index idx_unit_decisions_rejected holds only the rejected rows, so the read
// costs what it returns.
func (s *PostgresStore) ListRejectedDecisions(ctx context.Context, projectID, stream, variant string) ([]venue.UnitDecision, error) {
	stream = storeutil.DefaultStream(stream)
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+unitDecisionColumns+`
		 FROM unit_decisions
		 WHERE project_id=$1 AND stream=$2 AND variant=$3 AND review_state=$4
		 ORDER BY item_name, unit, variant`,
		projectID, stream, variant, venue.ReviewStateRejected)
	if err != nil {
		return nil, fmt.Errorf("list rejected decisions: %w", err)
	}
	return scanUnitDecisions(rows, projectID, stream)
}

// ListVerdicts implements platstore.VerdictReader.
func (s *PostgresStore) ListVerdicts(ctx context.Context, projectID, stream string) ([]platstore.UnitVerdict, error) {
	defer observe.StartSpan(ctx, "db.query", "store.ListVerdicts")()
	return listVerdicts(ctx, s.db.DB, projectID, storeutil.DefaultStream(stream), "")
}

// listVerdicts reads the verdicts on the live items of a stream on q, or on one
// of them when itemName is set.
func listVerdicts(ctx context.Context, q Runner, projectID, stream, itemName string) ([]platstore.UnitVerdict, error) {
	rows, err := q.QueryContext(ctx,
		`SELECT item_name, unit, variant, review_state FROM unit_decisions
		 WHERE project_id=$1 AND stream=$2 AND review_state <> '' AND ($3::text = '' OR item_name=$3) AND `+decisionOnLiveItem+`
		 ORDER BY item_name, unit, variant`,
		projectID, stream, itemName)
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

// unitDecisionColumns are the columns scanUnitDecision reads, in its order.
const unitDecisionColumns = `item_name, unit, variant, status, revision, basis, review_state,
			decided_by, decided_at, note, reasons, agent_host, parked, assignee, governing_fingerprint, updated, verdict_at`

// scanUnitDecisions reads rows selected as unitDecisionColumns and closes them.
func scanUnitDecisions(rows *sql.Rows, projectID, stream string) ([]venue.UnitDecision, error) {
	defer rows.Close()

	var out []venue.UnitDecision
	for rows.Next() {
		d, err := scanUnitDecision(rows, projectID, stream)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// scanUnitDecision reads one row selected as unitDecisionColumns. A query that
// selects more columns after those passes where they go in more.
func scanUnitDecision(r rowScanner, projectID, stream string, more ...any) (venue.UnitDecision, error) {
	d := venue.UnitDecision{ProjectID: projectID, Stream: stream}
	var verdictAt sql.NullTime
	dest := append([]any{&d.ItemName, &d.Unit, &d.Variant, &d.Status, &d.Revision, &d.Basis,
		&d.ReviewState, &d.DecidedBy, &d.DecidedAt, &d.Note, reasonsInto(&d.Reasons), &d.AgentHost, &d.Parked,
		&d.Assignee, &d.GoverningFingerprint, &d.Updated, &verdictAt}, more...)
	if err := r.Scan(dest...); err != nil {
		return d, fmt.Errorf("scan decision: %w", err)
	}
	d.VerdictAt = verdictAtText(verdictAt)
	return d, nil
}

// GetUnitDecision implements platstore.UnitDecisionReader.
func (s *PostgresStore) GetUnitDecision(ctx context.Context, projectID, stream, itemName, unit, variant string) (*venue.UnitDecision, error) {
	return unitDecision(ctx, s.db.DB, projectID, storeutil.DefaultStream(stream), itemName, unit, variant)
}

// unitDecision reads the decision on record for one unit and variant on q, or
// nil when there is none.
func unitDecision(ctx context.Context, q Runner, projectID, stream, itemName, unit, variant string) (*venue.UnitDecision, error) {
	d := venue.UnitDecision{ProjectID: projectID, Stream: stream}
	var verdictAt sql.NullTime
	err := q.QueryRowContext(ctx,
		`SELECT item_name, unit, variant, status, revision, basis, review_state,
			decided_by, decided_at, note, reasons, agent_host, parked, assignee, governing_fingerprint, updated, verdict_at
		 FROM unit_decisions
		 WHERE project_id=$1 AND stream=$2 AND item_name=$3 AND unit=$4 AND variant=$5`,
		projectID, stream, itemName, unit, variant).
		Scan(&d.ItemName, &d.Unit, &d.Variant, &d.Status, &d.Revision, &d.Basis,
			&d.ReviewState, &d.DecidedBy, &d.DecidedAt, &d.Note, reasonsInto(&d.Reasons), &d.AgentHost, &d.Parked, &d.Assignee, &d.GoverningFingerprint, &d.Updated, &verdictAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get decision: %w", err)
	}
	d.VerdictAt = verdictAtText(verdictAt)
	return &d, nil
}

// TallyDecisionBasis implements platstore.DecisionStore. The basis a decision
// blessed and the block's source revision are both venue.SourceRevision, so
// grading is an equality join on (project, item, unit → source_id), over the
// blocks the store holds that have something to translate.
//
// A decision is stale when its basis names another revision than the block's
// (platstore.BasisStale), and unknown when it names none.
//
// Owed is a stale decision whose row records no draft against the current
// source, on a unit that carries a target for the variant. A translation that a
// person or an agent wrote (platstore.WrittenByHand) is owed one only once it is
// rejected.
//
// RejectedOwed counts rejections of a translation of the present source that no
// draft has answered yet. It leaves out stale rejections, so the two counts are
// disjoint, and a unit held at the stop (platstore.RejectionTally.Holds).
//
// Rejected counts every translation that still has the wording its decision
// rejects (TallyRejected).
//
// The first two reads join the project's whole ledger to its whole block set,
// so all run as a whole-set read (storage.WholeSetRead).
func (s *PostgresStore) TallyDecisionBasis(ctx context.Context, projectID, stream string) ([]platstore.DecisionBasisTally, error) {
	stream = storeutil.DefaultStream(stream)
	var out []platstore.DecisionBasisTally
	err := storage.WholeSetRead(ctx, s.db.DB, func(tx *sql.Tx) error {
		var terr error
		out, terr = tallyDecisionBasis(ctx, tx, projectID, stream)
		return terr
	})
	return out, err
}

func tallyDecisionBasis(ctx context.Context, tx *sql.Tx, projectID, stream string) ([]platstore.DecisionBasisTally, error) {
	rows, err := tx.QueryContext(ctx,
		`SELECT d.item_name, d.variant,
			COALESCE(SUM(CASE WHEN `+pgBasisStale+` THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN d.basis = '' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN `+pgBasisStale+`
				AND NOT `+pgDraftCurrent+`
				AND (d.review_state = '`+venue.ReviewStateRejected+`' AND EXISTS (SELECT 1 FROM translations t
					WHERE t.project_id = b.project_id AND t.stream = b.stream
					AND t.block_id = b.id AND t.locale = d.variant)
				OR EXISTS (SELECT 1 FROM translations t
					WHERE t.project_id = b.project_id AND t.stream = b.stream
					AND t.block_id = b.id AND t.locale = d.variant AND NOT `+storeutil.PgWrittenByHand+`))
				THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN `+pgOwesDraft+`
				AND NOT `+pgBasisStale+`
				AND EXISTS (SELECT 1 FROM translations t
					WHERE t.project_id = b.project_id AND t.stream = b.stream
					AND t.block_id = b.id AND t.locale = d.variant)
				THEN 1 ELSE 0 END), 0)
		 FROM unit_decisions d
		 JOIN blocks b ON b.project_id = d.project_id
			AND b.stream = d.stream
			AND b.item_id = d.item_id
			AND b.source_id = d.unit
		 WHERE d.project_id=$1 AND d.stream=$2 AND `+storeutil.PgAsksForTranslation+`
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
	rows.Close()
	derived, err := tx.QueryContext(ctx, `SELECT i.name, t.locale, COUNT(*), SUM(CASE WHEN `+storeutil.PgWrittenByHand+` THEN 0 ELSE 1 END)
		 FROM translations t
		 JOIN blocks b ON b.project_id = t.project_id AND b.stream = t.stream AND b.id = t.block_id
		 JOIN items i ON i.project_id = b.project_id AND i.stream = b.stream AND i.id = b.item_id
		 WHERE t.project_id=$1 AND t.stream=$2 AND `+storeutil.PgAsksForTranslation+`
		   AND `+pgDerivedStale+`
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
	derived.Close()
	return tallyRejected(ctx, tx, projectID, stream, out)
}

// tallyRejected adds the stream's rejected translations to tallies. The
// translation is a subquery and not a join: a whole-set read joins by hashing
// alone, which would read every translation of the project for the few that are
// rejected.
func tallyRejected(ctx context.Context, tx *sql.Tx, projectID, stream string, tallies []platstore.DecisionBasisTally) ([]platstore.DecisionBasisTally, error) {
	rows, err := tx.QueryContext(ctx,
		`SELECT d.item_name, d.variant, d.revision, `+pgDraftCurrent+`,
			NOT `+pgBasisStale+` AND (`+pgDraftCurrent+` OR `+pgRejectionHeld+`),
			(SELECT t.target_json::text FROM translations t
				WHERE t.project_id = $1 AND t.stream = $2 AND t.block_id = b.id AND t.locale = d.variant)
		 FROM unit_decisions d
		 JOIN blocks b ON b.project_id = d.project_id AND b.stream = d.stream
			AND b.item_id = d.item_id AND b.source_id = d.unit
		 WHERE d.project_id = $1 AND d.stream = $2 AND d.review_state = 'rejected' AND b.translatable`,
		projectID, stream)
	if err != nil {
		return nil, fmt.Errorf("tally the rejected translations: %w", err)
	}
	return TallyRejected(tallies, rows)
}

// TallyGoverningBases implements platstore.GoverningTallier: one grouped read
// of the stream's approvals by item, variant and the governing fingerprint
// each recorded, over the translatable blocks the store holds, joined as
// TallyDecisionBasis joins them.
func (s *PostgresStore) TallyGoverningBases(ctx context.Context, projectID, stream string) ([]platstore.GoverningBasisTally, error) {
	stream = storeutil.DefaultStream(stream)
	rows, err := s.db.QueryContext(ctx,
		`SELECT d.item_name, d.variant, d.governing_fingerprint, COUNT(*)
		 FROM unit_decisions d
		 JOIN blocks b ON b.project_id = d.project_id
			AND b.stream = d.stream
			AND b.item_id = d.item_id
			AND b.source_id = d.unit
		 WHERE d.project_id=$1 AND d.stream=$2 AND d.review_state=$3 AND b.translatable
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

// RecordDraftBases implements platstore.DecisionStore. One UPDATE per unit,
// keyed on the item the unit belongs to by identity rather than by name, so a
// stamp lands on the right row across a rename. A unit with no ledger row
// matches nothing and is left without one: a row carrying only a draft basis
// would read as a decision with an unknown basis.
func (s *PostgresStore) RecordDraftBases(ctx context.Context, projectID, stream string, drafts []platstore.DraftBasis) error {
	if len(drafts) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin draft basis tx: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit; the commit error is what matters

	if err := recordDraftBasesTx(ctx, tx, projectID, stream, drafts); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit draft bases: %w", err)
	}
	return nil
}

// recordDraftBasesTx writes draft marks on tx, so a push can stamp or clear
// them in the transition that records its decisions.
func recordDraftBasesTx(ctx context.Context, tx Runner, projectID, stream string, drafts []platstore.DraftBasis) error {
	stream = storeutil.DefaultStream(stream)
	now := time.Now().UTC()
	for _, d := range drafts {
		if d.ItemName == "" || d.Unit == "" || d.Variant == "" {
			continue
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE unit_decisions SET draft_basis=$6, updated_at=$7
			 WHERE project_id=$1 AND stream=$2 AND unit=$4 AND variant=$5
			   AND item_id = (SELECT id FROM items WHERE project_id=$1 AND stream=$2 AND name=$3)`,
			projectID, stream, d.ItemName, d.Unit, d.Variant, d.Basis, now); err != nil {
			return fmt.Errorf("record draft basis %s/%s: %w", d.Unit, d.Variant, err)
		}
	}
	return nil
}

// ListDraftBases implements platstore.DecisionStore.
func (s *PostgresStore) ListDraftBases(ctx context.Context, projectID, stream string) ([]platstore.DraftBasis, error) {
	stream = storeutil.DefaultStream(stream)
	rows, err := s.db.QueryContext(ctx,
		`SELECT item_name, unit, variant, draft_basis
		 FROM unit_decisions WHERE project_id=$1 AND stream=$2 AND draft_basis <> ''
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

var _ platstore.RejectionLedger = (*PostgresStore)(nil)

// RecordRepeatedDrafts implements platstore.RejectionLedger. The update is the
// SQL twin of the tally's own rule: one more for the same source, a count of
// one for another.
func (s *PostgresStore) RecordRepeatedDrafts(ctx context.Context, projectID, stream string, drafts []platstore.DraftBasis) error {
	stream = storeutil.DefaultStream(stream)
	now := time.Now().UTC()
	for _, d := range drafts {
		if d.ItemName == "" || d.Unit == "" || d.Variant == "" {
			continue
		}
		if _, err := s.db.ExecContext(ctx,
			`UPDATE unit_decisions SET
				rejection_count = CASE WHEN rejection_count > 0 AND rejection_basis = $6 THEN rejection_count + 1 ELSE 1 END,
				rejection_basis = $6, updated_at = $7
			 WHERE project_id=$1 AND stream=$2 AND unit=$4 AND variant=$5
			   AND item_id = (SELECT id FROM items WHERE project_id=$1 AND stream=$2 AND name=$3)`,
			projectID, stream, d.ItemName, d.Unit, d.Variant, d.Basis, now); err != nil {
			return fmt.Errorf("record repeated draft %s/%s: %w", d.Unit, d.Variant, err)
		}
	}
	return nil
}

// ListRejectionTallies implements platstore.RejectionLedger.
func (s *PostgresStore) ListRejectionTallies(ctx context.Context, projectID, stream string) ([]platstore.RejectionTally, error) {
	stream = storeutil.DefaultStream(stream)
	rows, err := s.db.QueryContext(ctx,
		`SELECT item_name, unit, variant, rejection_basis, rejection_count
		 FROM unit_decisions WHERE project_id=$1 AND stream=$2 AND rejection_count > 0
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

// pgBasisStale is the SQL twin of platstore.BasisStale over the decision row d
// and its block b: the basis names a revision of the source other than the one
// the block holds now.
const pgBasisStale = `(d.basis <> '' AND d.basis <> b.source_revision)`

// pgDerivedStale says a translation's recorded derivation (target_json.derived)
// names a revision of the edition the block is written in other than the one
// it holds now: the write that left the translation made it from a source the
// project has since changed. A derivation from a tone or a channel edition is
// not graded here.
const pgDerivedStale = `(COALESCE(t.target_json->'derived'->>'rev', '') <> ''
	AND t.target_json->'derived'->>'rev' <> b.source_revision
	AND position(';' in COALESCE(t.target_json->'derived'->>'from', '')) = 0)`

// pgDraftCurrent says the row's draft mark names the source the block holds
// now: the platform has drafted the unit against it.
const pgDraftCurrent = `(d.draft_basis <> '' AND d.draft_basis = b.source_revision)`

// The block_history change types a re-derived projection files. Both are
// written by "system": nobody reviewed anything, the source moved under a
// decision that was already recorded, and the flip is logged so it is auditable
// rather than silent.
const (
	// DecisionStaleEvent: the source moved away from the wording a decision
	// blessed, so the projection dropped to the presence baseline.
	DecisionStaleEvent = "decision.stale"
	// DecisionRestoredEvent: the source moved back to wording a recorded
	// decision blesses, so that decision applies again.
	DecisionRestoredEvent = "decision.restored"
)

// The edit_reason each event carries, in the log the audit trail reads.
const (
	decisionStaleReason    = "source content changed"
	decisionRestoredReason = "source content restored"
)

// DecisionProjection is one target row of a block whose SOURCE just changed,
// paired with the decision recorded for that unit and locale.
type DecisionProjection struct {
	Stream string
	// Locale is the row's variant in EditionKey text form.
	Locale string
	// Status is the rung the row currently projects.
	Status string
	// TargetRevision is the revision of the translation the row holds now
	// (platstore.VariantRevision): the target half of the pairing a decision
	// blessed.
	TargetRevision string
	// DecisionStatus, DecisionBasis and DecisionRevision are the recorded
	// decision for (unit, locale); all empty when the ledger holds none.
	DecisionStatus   string
	DecisionBasis    string
	DecisionRevision string
}

// SettleDecisionProjection derives target status and a history event after the
// source changes to sourceRevision. Both backends use it.
//
// Decisions retain the pairing reviewed, by revision. A different source, its
// wording or an inline code, lowers status to the presence baseline. If the
// original source returns and the translation is the one the decision blessed,
// the prior decision applies again.
func SettleDecisionProjection(p DecisionProjection, sourceRevision string) (status, event string, changed bool) {
	if p.DecisionStatus != "" && platstore.BasisCurrent(p.DecisionBasis, sourceRevision) &&
		p.DecisionRevision == p.TargetRevision {
		if p.DecisionStatus == p.Status {
			return p.Status, "", false
		}
		return p.DecisionStatus, DecisionRestoredEvent, true
	}
	if p.Status == string(model.TargetStatusEstablished) {
		return string(model.TargetStatusTranslated), DecisionStaleEvent, true
	}
	return p.Status, "", false
}

// DecisionEventReason names the edit_reason a settled projection files.
func DecisionEventReason(event string) string {
	if event == DecisionRestoredEvent {
		return decisionRestoredReason
	}
	return decisionStaleReason
}

// TargetRevisionFromJSON is the revision of the translation a stored
// target_json payload holds for variant. An unreadable payload yields "",
// which no decision's revision equals.
func TargetRevisionFromJSON(variant, targetJSON string) string {
	tgt, err := UnmarshalTargetJSON([]byte(targetJSON))
	if err != nil {
		return ""
	}
	return platstore.VariantRevision(variant, tgt.Runs)
}

// settleDecisionProjectionsPg re-derives the projected statuses of every target
// of the blocks whose SOURCE just changed, against the decision ledger. Runs
// inside the storeBlocks transaction, scoped to the stream whose source moved,
// and only when the source revision actually moved. A branch holding the same
// block id at its own content is judged by its own ledger.
func settleDecisionProjectionsPg(ctx context.Context, tx Runner, projectID, stream string, moved []movedSource) error {
	now := time.Now().UTC()
	for part := range slices.Chunk(moved, writeChunk) {
		// The ledger keys on the unit identity (item + source_id), not the block id.
		rows, err := tx.QueryContext(ctx,
			`SELECT m.id, m.revision, t.locale, COALESCE(t.target_json->>'status',''), t.target_json,
				COALESCE(d.status,''), COALESCE(d.basis,''), COALESCE(d.revision,'')
			 FROM unnest($3::text[], $4::text[]) WITH ORDINALITY AS m(id, revision, n)
			 JOIN blocks b ON b.project_id=$1 AND b.stream=$2 AND b.id=m.id
			 JOIN translations t ON t.project_id=$1 AND t.stream=$2 AND t.block_id=m.id
			 LEFT JOIN unit_decisions d
				ON d.project_id=$1 AND d.stream=$2
				AND d.item_id=b.item_id AND d.unit=b.source_id AND d.variant=t.locale
			 ORDER BY m.n, t.locale`,
			projectID, stream,
			column(part, func(m movedSource) string { return m.blockID }),
			column(part, func(m movedSource) string { return m.revision }))
		if err != nil {
			return fmt.Errorf("read the projections of %d blocks: %w", len(part), err)
		}
		type settled struct{ blockID, locale, status, event string }
		var changed []settled
		for rows.Next() {
			var p DecisionProjection
			var blockID, revision, targetJSON string
			if err := rows.Scan(&blockID, &revision, &p.Locale, &p.Status, &targetJSON,
				&p.DecisionStatus, &p.DecisionBasis, &p.DecisionRevision); err != nil {
				rows.Close()
				return fmt.Errorf("scan a projection: %w", err)
			}
			p.Stream, p.TargetRevision = stream, TargetRevisionFromJSON(p.Locale, targetJSON)
			if status, event, moves := SettleDecisionProjection(p, revision); moves {
				changed = append(changed, settled{blockID, p.Locale, status, event})
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if len(changed) == 0 {
			continue
		}
		blockIDs := column(changed, func(c settled) string { return c.blockID })
		locales := column(changed, func(c settled) string { return c.locale })
		if _, err := tx.ExecContext(ctx,
			`UPDATE translations t SET target_json = jsonb_set(t.target_json, '{status}', to_jsonb(c.status)), updated_at=$3
			 FROM unnest($4::text[], $5::text[], $6::text[]) AS c(block_id, locale, status)
			 WHERE t.project_id=$1 AND t.stream=$2 AND t.block_id=c.block_id AND t.locale=c.locale`,
			projectID, stream, now, blockIDs, locales, column(changed, func(c settled) string { return c.status })); err != nil {
			return fmt.Errorf("settle %d projections: %w", len(changed), err)
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO block_history
				(project_id, stream, block_id, locale, change_type, origin, author, actor_role, edit_reason, created_at)
			 SELECT $1, $2, c.block_id, c.locale, c.event, '', 'system', 'system', c.reason, $3
			 FROM unnest($4::text[], $5::text[], $6::text[], $7::text[]) WITH ORDINALITY AS c(block_id, locale, event, reason, n)
			 ORDER BY c.n`,
			projectID, stream, now, blockIDs, locales,
			column(changed, func(c settled) string { return c.event }),
			column(changed, func(c settled) string { return DecisionEventReason(c.event) })); err != nil {
			return fmt.Errorf("log %d settled projections: %w", len(changed), err)
		}
	}
	return nil
}
