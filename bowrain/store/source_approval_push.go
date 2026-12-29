package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"sort"
	"time"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/store/internal/storeutil"
	"github.com/neokapi/neokapi/core/id"
	"github.com/neokapi/neokapi/core/model"
)

// Proposed source approvals, on a push's transaction and on every block write.
//
// A push files a proposal for each source approval the venue did not accept
// from the pusher (kind approve in proposed_source_changes). A write that
// stores another revision of a unit's source lapses every open proposal for
// the unit, inside the same transaction as the write, whoever made it: a
// push, the editor, an ingest.

var _ platstore.SourceApprovalFiler = pushApply{}

// proposedBlockQuery reads the block a proposed approval names. It states that the
// unit is not empty, so that a generic plan can take the partial unique index
// idx_blocks_source_id (see blockOfUnitQuery).
const proposedBlockQuery = `SELECT b.id, b.source_json, b.item_id FROM blocks b
	WHERE b.project_id = $1 AND b.stream = $2 AND b.item_name = $3 AND b.source_id = $4
	  AND b.source_id <> ''
	LIMIT 1`

// DeclinedSourceApprovals reports which of keys a reviewer declined.

func (a pushApply) DeclinedSourceApprovals(ctx context.Context, projectID, stream string, keys []platstore.SourceApprovalKey) (map[platstore.SourceApprovalKey]bool, error) {
	return declinedSourceApprovals(ctx, a.tx, projectID, stream, keys)
}

// FileSourceApprovals records each proposed approval on the push's
// transaction. See platstore.SourceApprovalFiler.
func (a pushApply) FileSourceApprovals(ctx context.Context, proposals []platstore.SourceApprovalProposal) ([]platstore.FiledSourceApproval, error) {
	return fileSourceApprovals(ctx, a.tx, proposals)
}

func declinedSourceApprovals(ctx context.Context, tx Runner, projectID, stream string, keys []platstore.SourceApprovalKey) (map[platstore.SourceApprovalKey]bool, error) {
	out := map[platstore.SourceApprovalKey]bool{}
	if len(keys) == 0 {
		return out, nil
	}
	stream = storeutil.DefaultStream(stream)
	want := map[platstore.SourceApprovalKey]bool{}
	units := make([]string, 0, len(keys))
	seen := map[string]bool{}
	for _, k := range keys {
		want[k] = true
		if !seen[k.Unit] {
			seen[k.Unit] = true
			units = append(units, k.Unit)
		}
	}
	sort.Strings(units)
	rows, err := tx.QueryContext(ctx,
		`SELECT item_name, unit, source_revision FROM proposed_source_changes
		 WHERE project_id = $1 AND stream = $2 AND kind = 'approve' AND status = 'rejected'
		   AND unit = ANY($3)`,
		projectID, stream, units)
	if err != nil {
		return nil, fmt.Errorf("read the declined source approvals: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var k platstore.SourceApprovalKey
		if err := rows.Scan(&k.ItemName, &k.Unit, &k.Revision); err != nil {
			return nil, err
		}
		if want[k] {
			out[k] = true
		}
	}
	return out, rows.Err()
}

func fileSourceApprovals(ctx context.Context, tx Runner, proposals []platstore.SourceApprovalProposal) ([]platstore.FiledSourceApproval, error) {
	out := make([]platstore.FiledSourceApproval, 0, len(proposals))
	now := time.Now().UTC()
	for _, p := range proposals {
		stream := storeutil.DefaultStream(p.Stream)
		p.Stream = stream
		// The row the unit landed in, and its source as stored, for a
		// reviewer to read. A unit the store holds no row for is filed with
		// neither, and its proposal lapses at the first write of its source.
		var blockID, sourceJSON, itemID string
		err := tx.QueryRowContext(ctx,
			proposedBlockQuery,
			p.ProjectID, stream, p.ItemName, p.Unit).Scan(&blockID, &sourceJSON, &itemID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("read the block of the proposed approval of %s: %w", p.Unit, err)
		}
		text := model.RunsText(UnmarshalSourceRuns(sourceJSON))
		var (
			proposalID string
			inserted   bool
		)
		err = tx.QueryRowContext(ctx,
			`INSERT INTO proposed_source_changes (id, workspace_id, project_id, stream, item_name, item_id,
				block_id, kind, original_source, finder_user, status, unit, source_revision,
				push_job_id, wrote_source, created_at, updated_at)
			 VALUES ($1, $2, $3, $4, $5, $6, $7, 'approve', $8, $9, 'open', $10, $11, $12, $13, $14, $14)
			 ON CONFLICT (project_id, stream, item_name, unit, source_revision)
				WHERE kind = 'approve' AND status = 'open'
			 DO UPDATE SET push_job_id = EXCLUDED.push_job_id, block_id = EXCLUDED.block_id,
				original_source = EXCLUDED.original_source, updated_at = EXCLUDED.updated_at
			 RETURNING id, (xmax = 0)`,
			id.New(), p.WorkspaceID, p.ProjectID, stream, p.ItemName, itemID,
			blockID, text, p.Proposer, p.Unit, p.Revision,
			p.PushJobID, p.WroteSource, now).Scan(&proposalID, &inserted)
		if err != nil {
			return nil, fmt.Errorf("file the proposed approval of %s: %w", p.Unit, err)
		}
		out = append(out, platstore.FiledSourceApproval{
			ID: proposalID, BlockID: blockID, SourceApprovalProposal: p, New: inserted,
		})
	}
	return out, nil
}

// OnSourceApprovalsLapsed sets what hears the proposed source approvals a
// committed block write lapsed, with the actor its change context names. A
// caller that collects them itself (platstore.WithSourceApprovalLapses), as a
// push does on its transaction, records them and fn hears nothing of them.
func (s *PostgresStore) OnSourceApprovalsLapsed(fn func(ctx context.Context, actor string, lapsed []platstore.LapsedSourceApproval)) {
	s.onLapsed = fn
}

// collectLapses installs a collector on ctx when the caller brought none, and
// returns it, or nil when the caller collects.
func (s *PostgresStore) collectLapses(ctx context.Context) (context.Context, *platstore.SourceApprovalLapses) {
	if platstore.SourceApprovalLapsesFrom(ctx) != nil {
		return ctx, nil
	}
	l := &platstore.SourceApprovalLapses{}
	return platstore.WithSourceApprovalLapses(ctx, l), l
}

// reportLapses hands what a committed write lapsed to onLapsed.
func (s *PostgresStore) reportLapses(ctx context.Context, l *platstore.SourceApprovalLapses) {
	if l == nil || s.onLapsed == nil {
		return
	}
	if lapsed := l.All(); len(lapsed) > 0 {
		s.onLapsed(context.WithoutCancel(ctx), ChangeContextFromContext(ctx).Actor, lapsed)
	}
}

// lapseSourceApprovalsPg lapses the open proposed approvals of the units of moved
// blocks that are for another revision than the one the write stored. Runs inside
// the block write's transaction, beside the decision projections the same change
// re-derives. Each lapsed proposal is added to the collector ctx carries, in the
// order of the blocks.
func lapseSourceApprovalsPg(ctx context.Context, tx Runner, projectID, stream string, moved []movedSource) error {
	lapses := platstore.SourceApprovalLapsesFrom(ctx)
	for part := range slices.Chunk(moved, writeChunk) {
		rows, err := tx.QueryContext(ctx,
			`WITH lapsed AS (
				UPDATE proposed_source_changes p
				SET status = 'lapsed', decided_by = 'system', decision_reason = 'source content changed',
					decided_at = $3, updated_at = $3
				FROM unnest($4::text[], $5::text[]) WITH ORDINALITY AS m(id, revision, n)
				JOIN blocks b ON b.project_id = $1 AND b.stream = $2 AND b.id = m.id AND b.source_id <> ''
				WHERE p.project_id = $1 AND p.stream = $2 AND p.item_name = b.item_name AND p.unit = b.source_id
				  AND p.kind = 'approve' AND p.status = 'open' AND p.source_revision <> m.revision
				RETURNING m.n, p.id, p.item_name, p.unit, m.id AS block_id, m.revision, p.source_revision, p.finder_user
			 )
			 SELECT id, item_name, unit, block_id, revision, source_revision, finder_user FROM lapsed ORDER BY n, id`,
			projectID, stream, time.Now().UTC(),
			column(part, func(m movedSource) string { return m.blockID }),
			column(part, func(m movedSource) string { return m.revision }))
		if err != nil {
			return fmt.Errorf("lapse the proposed approvals of %d blocks: %w", len(part), err)
		}
		for rows.Next() {
			l := platstore.LapsedSourceApproval{ProjectID: projectID, Stream: stream}
			if err := rows.Scan(&l.ID, &l.ItemName, &l.Unit, &l.BlockID, &l.Current, &l.Revision, &l.Proposer); err != nil {
				rows.Close()
				return err
			}
			lapses.Add(l)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
	}
	return nil
}

// openTextFix is an open proposal of a new wording for a block.
type openTextFix struct {
	platstore.LapsedSourceApproval
	proposed string
}

// openTextFixesPg reads the open text fixes of some blocks of a stream, by block.
func openTextFixesPg(ctx context.Context, tx Runner, projectID, stream string, blockIDs []string) (map[string][]openTextFix, error) {
	rows, err := tx.QueryContext(ctx,
		`SELECT id, item_name, finder_user, proposed_source, block_id FROM proposed_source_changes
		 WHERE project_id = $1 AND stream = $2 AND kind = 'text-fix' AND status = 'open' AND block_id = ANY($3)`,
		projectID, stream, blockIDs)
	if err != nil {
		return nil, fmt.Errorf("read the proposed wordings: %w", err)
	}
	defer rows.Close()
	out := map[string][]openTextFix{}
	for rows.Next() {
		f := openTextFix{ProjectID: projectID, Stream: stream, Settled: true}
		if err := rows.Scan(&f.ID, &f.ItemName, &f.Proposer, &f.proposed, &f.BlockID); err != nil {
			return nil, err
		}
		out[f.BlockID] = append(out[f.BlockID], f)
	}
	return out, rows.Err()
}

// settleTextFixesPg settles the text fixes of a block that a write carried out:
// source is exactly the wording one asked for, inline codes with it
// (model.RunsEditText, the form HandleProposeChanges stores). Whoever wrote it,
// and in however many steps, nothing in the proposal is left to decide. It runs
// inside the block write's transaction and reports to the collector
// lapseSourceApprovalsPg reports to. The proposal the operation approves is
// left to approveProposalPg.
func settleTextFixesPg(ctx context.Context, tx Runner, fixes []openTextFix, source []model.Run, sourceRevision string) error {
	if len(fixes) == 0 {
		return nil
	}
	lapses := platstore.SourceApprovalLapsesFrom(ctx)
	writer := proposalWriter(ctx, lapses)
	written := model.RunsEditText(source)
	for _, f := range fixes {
		if f.proposed != written || (lapses != nil && lapses.Approving != nil && lapses.Approving.ID == f.ID) {
			continue
		}
		res, err := tx.ExecContext(ctx,
			`UPDATE proposed_source_changes
			 SET status = 'settled', decided_by = $2, decision_reason = 'the text was given this wording',
				decided_at = $3, updated_at = $3
			 WHERE id = $1 AND status = 'open'`,
			f.ID, writer, time.Now().UTC())
		if err != nil {
			return fmt.Errorf("settle the proposed wording %s: %w", f.ID, err)
		}
		if n, _ := res.RowsAffected(); n > 0 {
			f.Current = sourceRevision
			lapses.Add(f.LapsedSourceApproval)
		}
	}
	return nil
}

// proposalWriter names who a write settles or approves a proposal as.
func proposalWriter(ctx context.Context, lapses *platstore.SourceApprovalLapses) string {
	if lapses != nil && lapses.Writer != "" {
		return lapses.Writer
	}
	if actor := ChangeContextFromContext(ctx).Actor; actor != "" {
		return actor
	}
	return "system"
}

// approveProposalPg records the proposal the operation carries out as approved,
// on the transaction that carries it out, when that is what this transaction
// does (platstore.SourceProposalApproval.Review). A proposal somebody decided
// first fails the transaction with platstore.ErrSourceProposalDecided. A
// mark-dnt proposal also enters its text in the do-not-translate list, which is
// what it asks for.
//
// It runs last, once the block's row is held, as a write that settles a
// proposal does: the two then wait for each other in one order.
func approveProposalPg(ctx context.Context, tx Runner, review bool) error {
	lapses := platstore.SourceApprovalLapsesFrom(ctx)
	if lapses == nil || lapses.Approving == nil || lapses.Approving.Review != review {
		return nil
	}
	a := lapses.Approving
	var projectID, kind, proposed, locale string
	err := tx.QueryRowContext(ctx,
		`UPDATE proposed_source_changes
		 SET status = 'approved', decided_by = $2, decision_reason = $3, decided_at = $4, updated_at = $4
		 WHERE id = $1 AND status = 'open'
		 RETURNING project_id, kind, proposed_source, found_in_locale`,
		a.ID, proposalWriter(ctx, lapses), a.Reason, time.Now().UTC()).Scan(&projectID, &kind, &proposed, &locale)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("approve the proposal %s: %w", a.ID, platstore.ErrSourceProposalDecided)
	}
	if err != nil {
		return fmt.Errorf("approve the proposal %s: %w", a.ID, err)
	}
	if SourceProposalKind(kind) == SourceProposalMarkDNT {
		// The list holds words, and the proposal names the codes between them.
		words := model.RunsText(model.ParseRunsEditText(proposed, nil))
		if err := addDNTEntry(ctx, tx, projectID, words, "", locale, "source-proposal"); err != nil {
			return fmt.Errorf("keep the text of proposal %s from translation: %w", a.ID, err)
		}
	}
	return nil
}
