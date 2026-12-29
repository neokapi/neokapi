package store

import (
	"cmp"
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"strings"
	"time"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/storage"
	"github.com/neokapi/neokapi/bowrain/store/internal/storeutil"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/tool"
	"github.com/neokapi/neokapi/core/venue"
)

// A rejected translation.
//
// A reviewer who rejects a translation has decided on it, so it waits for a
// new draft and not for a reviewer. It waits until its unit has a current
// draft mark: a write that changes the translation sets one, whoever makes
// it, and so does a run whose draft repeats the wording. The translation then
// waits for review again. A unit at the stop (platstore.RejectionTally.Holds)
// is drafted no more and stays with the reviewers.

// pgRejectionHeld is the SQL twin of platstore.RejectionTally.Holds over the
// decision row d and its block b.
var pgRejectionHeld = `(d.rejection_basis <> '' AND d.rejection_basis = b.source_revision
	AND d.rejection_count >= ` + strconv.Itoa(tool.MaxRejections) + `)`

// pgOwesDraft says the decision row d rejected a translation of block b that
// nothing has replaced: the loop owes the unit a draft.
var pgOwesDraft = `(d.review_state = 'rejected' AND NOT ` + pgDraftCurrent + ` AND NOT ` + pgRejectionHeld + `)`

// pgRejectedRefs lists the block and the language of each translation of the
// project ($1) and the stream ($2) that a reviewer rejected and that waits for
// a new draft. Its d and b are its own.
//
// A rejection stored before it took the review permission does not say whether
// the person could review (by_reviewer), so its translation stays with the
// reviewers until one of them decides on it or it is written again.
var pgRejectedRefs = `SELECT b.id, d.variant FROM unit_decisions d
	JOIN blocks b ON b.project_id = d.project_id AND b.stream = d.stream
		AND b.item_id = d.item_id AND b.source_id = d.unit
	WHERE d.project_id = $1 AND d.stream = $2 AND d.by_reviewer AND ` + pgOwesDraft

// pgRejected says translation t of block b, in a query over the project ($1)
// and the stream ($2), is rejected and waits for a new draft. The rejected
// translations are few, so Postgres reads them once and looks each row up
// among them.
var pgRejected = `(b.id, t.locale) IN (` + pgRejectedRefs + `)`

// RejectedAwaitingDraft implements platstore.RejectionLedger.
func (s *PostgresStore) RejectedAwaitingDraft(ctx context.Context, projectID, stream string, blockIDs []string) (map[platstore.TargetRef]bool, error) {
	args := []any{projectID, storeutil.DefaultStream(stream)}
	scope := ""
	if blockIDs != nil {
		args = append(args, blockIDs)
		scope = ` AND b.id = ANY($3)`
	}
	rows, err := s.db.QueryContext(ctx, pgRejectedRefs+scope, args...)
	if err != nil {
		return nil, fmt.Errorf("read the rejected translations: %w", err)
	}
	defer rows.Close()
	out := map[platstore.TargetRef]bool{}
	for rows.Next() {
		var ref platstore.TargetRef
		if err := rows.Scan(&ref.BlockID, &ref.Locale); err != nil {
			return nil, fmt.Errorf("scan a rejected translation: %w", err)
		}
		out[ref] = true
	}
	return out, rows.Err()
}

// TallyRejected adds the rejected translations of rows to tallies
// (platstore.AddRejected) and closes rows. A row is a rejection: its item, its
// variant, the revision of the wording it rejects, whether the unit has a
// current draft mark, whether no pass drafts it again, and the target_json of
// the translation now, or NULL for none. The tables hold no revision of a
// translation, so the wording is compared here, by the rule a delivery goes by
// (platstore.RejectsTranslation).
func TallyRejected(tallies []platstore.DecisionBasisTally, rows *sql.Rows) ([]platstore.DecisionBasisTally, error) {
	defer rows.Close()
	for rows.Next() {
		d := venue.UnitDecision{ReviewState: venue.ReviewStateRejected}
		var written, forPerson bool
		var target []byte
		if err := rows.Scan(&d.ItemName, &d.Variant, &d.Revision, &written, &forPerson, &target); err != nil {
			return nil, fmt.Errorf("scan a rejected translation: %w", err)
		}
		key, err := model.ParseEditionKey(d.Variant)
		if err != nil || len(target) == 0 {
			continue // it names no language, or the text has no translation
		}
		now, err := UnmarshalTargetJSON(target)
		if err != nil {
			return nil, fmt.Errorf("read a rejected translation of %s into %s: %w", d.ItemName, d.Variant, err)
		}
		if platstore.RejectsTranslation(d, key, now.Runs, written) {
			tallies = platstore.AddRejected(tallies, d.ItemName, d.Variant, forPerson)
		}
	}
	return tallies, rows.Err()
}

// decidedByReviewer is the stored decision d as a review compares its own with
// it. A rejection stored before it took the review permission names nobody, so
// a reviewer who rejects the same wording again records a decision of their
// own, also when they are the person who gave the first one.
func decidedByReviewer(ctx context.Context, tx Runner, projectID, stream string, d *venue.UnitDecision) (*venue.UnitDecision, error) {
	if d == nil || d.ReviewState != venue.ReviewStateRejected {
		return d, nil
	}
	var known bool
	if err := tx.QueryRowContext(ctx,
		`SELECT by_reviewer FROM unit_decisions WHERE project_id=$1 AND stream=$2 AND item_name=$3 AND unit=$4 AND variant=$5`,
		projectID, stream, d.ItemName, d.Unit, d.Variant).Scan(&known); err != nil {
		return nil, fmt.Errorf("read who rejected %s/%s: %w", d.Unit, d.Variant, err)
	}
	if known {
		return d, nil
	}
	unnamed := *d
	unnamed.DecidedBy = ""
	return &unnamed, nil
}

// owedRevisions reads, of the blocks a write is about to replace, the
// translations that are owed a draft, each as target_json. A write that
// changes one is a new draft of it even where only an inline code changed,
// which the text alone does not show.
func owedRevisions(ctx context.Context, tx Runner, projectID, stream string, blockIDs []string) (map[platstore.TargetRef]string, error) {
	if len(blockIDs) <= wholeSet {
		return readOwedRevisions(ctx, tx, projectID, stream, blockIDs)
	}
	var owed map[platstore.TargetRef]string
	err := storage.WholeSetPlan(ctx, tx, func() (err error) {
		owed, err = readOwedRevisions(ctx, tx, projectID, stream, blockIDs)
		return err
	})
	return owed, err
}

func readOwedRevisions(ctx context.Context, tx Runner, projectID, stream string, blockIDs []string) (map[platstore.TargetRef]string, error) {
	rows, err := tx.QueryContext(ctx,
		`SELECT b.id, d.variant, t.target_json::text FROM unit_decisions d
		 JOIN blocks b ON b.project_id = d.project_id AND b.stream = d.stream
			AND b.item_id = d.item_id AND b.source_id = d.unit
		 JOIN translations t ON t.project_id = b.project_id AND t.stream = b.stream
			AND t.block_id = b.id AND t.locale = d.variant
		 WHERE d.project_id = $1 AND d.stream = $2 AND b.id = ANY($3)
			AND NOT `+pgDraftCurrent+` AND (d.review_state = 'rejected' OR `+pgBasisStale+`)`,
		projectID, stream, blockIDs)
	if err != nil {
		return nil, fmt.Errorf("read the translations owed a draft: %w", err)
	}
	defer rows.Close()
	out := map[platstore.TargetRef]string{}
	for rows.Next() {
		var ref platstore.TargetRef
		var target string
		if err := rows.Scan(&ref.BlockID, &ref.Locale, &target); err != nil {
			return nil, fmt.Errorf("scan a translation owed a draft: %w", err)
		}
		out[ref] = TargetRevisionFromJSON(ref.Locale, target)
	}
	return out, rows.Err()
}

// markWritten stamps the draft mark of each translation a write changed with
// the source its block holds now. A decided unit somebody has written since is
// a reviewer's to decide, so no run drafts over it. A unit with no decision
// has no row, and is given none.
//
// owed is what owedRevisions read. A rejection that names no wording held back
// the translation this write replaces, so it is given that one's name, and the
// same wording stays rejected when it comes back. One that held nothing back,
// because the unit had no translation or was written since, gets the name of no
// wording (model.AbsentRevision). A checkout, which reads no draft mark, then
// takes the new translation as well.
func markWritten(ctx context.Context, tx Runner, projectID, stream string, changed []platstore.TargetRef, owed map[platstore.TargetRef]string) error {
	now := time.Now().UTC()
	for start := 0; start < len(changed); start += draftChunk {
		chunk := changed[start:min(start+draftChunk, len(changed))]
		args := []any{projectID, stream, now}
		values := make([]string, len(chunk))
		for i, ref := range chunk {
			values[i] = fmt.Sprintf("($%d::text,$%d::text,$%d::text)", len(args)+1, len(args)+2, len(args)+3)
			args = append(args, ref.BlockID, ref.Locale, cmp.Or(owed[ref], model.AbsentRevision))
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE unit_decisions d SET draft_basis = b.source_revision, updated_at = $3,
				revision = CASE WHEN d.review_state = 'rejected' AND d.revision = '' THEN v.replaced ELSE d.revision END
			 FROM (VALUES `+strings.Join(values, ",")+`) AS v(block_id, variant, replaced)
			 JOIN blocks b ON b.project_id = $1 AND b.stream = $2 AND b.id = v.block_id
			 WHERE d.project_id = $1 AND d.stream = $2 AND d.item_id = b.item_id
				AND d.unit = b.source_id AND d.variant = v.variant
				AND (d.draft_basis <> b.source_revision OR d.review_state = 'rejected' AND d.revision = '')`, args...); err != nil {
			return fmt.Errorf("mark the translations written: %w", err)
		}
	}
	return nil
}

// changedTranslations names the translations of b, stored under blockID, that
// a write changes: those whose text is another than prev holds, and those owed
// a draft whose runs are.
func changedTranslations(blockID string, b *model.Block, prev map[string]string, owed map[platstore.TargetRef]string) []platstore.TargetRef {
	var out []platstore.TargetRef
	src := b.EditionKeyOf(model.EditionKey{})
	for key, e := range b.EachEdition {
		if key == src {
			continue
		}
		ref := platstore.TargetRef{BlockID: blockID, Locale: VariantKeyText(key)}
		was, waits := owed[ref]
		if model.RunsText(e.Runs) != prev[ref.Locale] || waits && model.RunsRevision(key.Canonical(), e.Runs) != was {
			out = append(out, ref)
		}
	}
	return out
}
