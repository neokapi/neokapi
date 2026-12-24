package store

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/store/internal/storeutil"
	"github.com/neokapi/neokapi/core/id"
)

// This is the durable store behind back-to-source review (RV-F). Today no review
// action can change the source: every review effect is target/locale-scoped
// ("reviewing French never touches German"). A reviewer who catches a source-TEXT
// problem (a typo, wrong wording, missing DNT) while reviewing ONE locale records
// a ProposedSourceChange here; a source owner (PermEditSource) later approves it,
// applying the fix to the block's source, which re-drafts EVERY locale, or
// rejects it. The proposal is the reviewed hand-off between "any reviewer may
// propose" and "only a source owner may change the source".

// SourceProposalKind classifies what a proposal asks for.
type SourceProposalKind string

const (
	// SourceProposalTextFix rewrites the block's source text (typo/wording).
	SourceProposalTextFix SourceProposalKind = "text-fix"
	// SourceProposalMarkDNT marks the source string do-not-translate in addition
	// to writing the proposed source.
	SourceProposalMarkDNT SourceProposalKind = "mark-dnt"
	// SourceProposalApprove approves the source at one revision, leaving its
	// wording alone. A push files it for an approval the venue did not accept
	// from the pusher, and a reviewer with review permission for the source
	// language accepts or declines it.
	SourceProposalApprove SourceProposalKind = "approve"
)

// SourceProposalStatus tracks the proposal lifecycle.
type SourceProposalStatus string

const (
	SourceProposalOpen     SourceProposalStatus = "open"
	SourceProposalApproved SourceProposalStatus = "approved"
	SourceProposalRejected SourceProposalStatus = "rejected"
	// SourceProposalLapsed closes an approval whose source changed before
	// anybody decided it: it approves a revision the block no longer holds.
	SourceProposalLapsed SourceProposalStatus = "lapsed"
	// SourceProposalSettled closes a text fix whose wording somebody wrote
	// before anybody decided it. DecidedBy is who wrote it.
	SourceProposalSettled SourceProposalStatus = "settled"
)

// ProposedSourceChange is a reviewer's proposal to change a block's source. It is
// created open, then resolved to approved (applied + fanned out) or rejected.
type ProposedSourceChange struct {
	ID             string             `json:"id"`
	WorkspaceID    string             `json:"workspace_id"`
	ProjectID      string             `json:"project_id"`
	Stream         string             `json:"stream,omitempty"`
	ItemName       string             `json:"item_name,omitempty"`
	BlockID        string             `json:"block_id"`
	Kind           SourceProposalKind `json:"kind"`
	OriginalSource string             `json:"original_source"`
	ProposedSource string             `json:"proposed_source"`
	Rationale      string             `json:"rationale,omitempty"`
	// FoundInLocale is the target locale the finder was reviewing when they caught
	// the source problem: the attribution "found while reviewing fr".
	FoundInLocale string `json:"found_in_locale,omitempty"`
	FinderUser    string `json:"finder_user,omitempty"`
	// Unit, SourceRevision, PushJobID and WroteSource describe a proposed
	// approval (kind approve): the durable unit, the revision of the source
	// it blesses, the push that carried it, and whether that push wrote the
	// wording.
	Unit           string               `json:"unit,omitempty"`
	SourceRevision string               `json:"source_revision,omitempty"`
	PushJobID      string               `json:"push_job_id,omitempty"`
	WroteSource    bool                 `json:"wrote_source,omitempty"`
	Status         SourceProposalStatus `json:"status"`
	DecidedBy      string               `json:"decided_by,omitempty"`
	DecisionReason string               `json:"decision_reason,omitempty"`
	CreatedAt      time.Time            `json:"created_at"`
	UpdatedAt      time.Time            `json:"updated_at"`
	DecidedAt      *time.Time           `json:"decided_at,omitempty"`
}

// SourceProposalStore persists proposed source changes. Concrete *sql.DB store
// (mirrors TaskStore/ReviewQueueStore); the table exists on both SQLite and
// Postgres, so one store scans identically on either backend.
type SourceProposalStore struct {
	db *sql.DB
}

// NewSourceProposalStore creates a proposed-source-change store over db.
func NewSourceProposalStore(db *sql.DB) *SourceProposalStore {
	return &SourceProposalStore{db: db}
}

// Create inserts a new open proposal.
func (s *SourceProposalStore) Create(ctx context.Context, p *ProposedSourceChange) error {
	if p.ID == "" {
		p.ID = id.New()
	}
	now := time.Now().UTC()
	if p.CreatedAt.IsZero() {
		p.CreatedAt = now
	}
	p.UpdatedAt = now
	if p.Status == "" {
		p.Status = SourceProposalOpen
	}
	if p.Kind == "" {
		p.Kind = SourceProposalTextFix
	}
	if p.Stream == "" {
		p.Stream = "main"
	}

	_, err := s.db.ExecContext(ctx,
		`INSERT INTO proposed_source_changes (id, workspace_id, project_id, stream,
		 item_name, block_id, kind, original_source, proposed_source, rationale,
		 found_in_locale, finder_user, status, decided_by, decision_reason,
		 created_at, updated_at, decided_at, unit, source_revision, push_job_id, wrote_source)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21, $22)`,
		p.ID, p.WorkspaceID, p.ProjectID, p.Stream,
		p.ItemName, p.BlockID, string(p.Kind), p.OriginalSource, p.ProposedSource, p.Rationale,
		p.FoundInLocale, p.FinderUser, string(p.Status), p.DecidedBy, p.DecisionReason,
		p.CreatedAt.UTC().Format(time.RFC3339Nano),
		p.UpdatedAt.UTC().Format(time.RFC3339Nano),
		nil, p.Unit, p.SourceRevision, p.PushJobID, p.WroteSource)
	return err
}

// Get retrieves a proposal by ID.
func (s *SourceProposalStore) Get(ctx context.Context, proposalID string) (*ProposedSourceChange, error) {
	row := s.db.QueryRowContext(ctx, sourceProposalSelect+` WHERE id = $1`, proposalID)
	return scanSourceProposal(row)
}

// ListOpen returns the open proposals for a project, newest first. A proposal
// on a retired item waits with the item and is not listed.
func (s *SourceProposalStore) ListOpen(ctx context.Context, projectID string) ([]ProposedSourceChange, error) {
	rows, err := s.db.QueryContext(ctx,
		sourceProposalSelect+` WHERE project_id = $1 AND status = 'open' AND stream <> $2 ORDER BY created_at DESC`,
		projectID, platstore.StreamRetired)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []ProposedSourceChange
	for rows.Next() {
		p, err := scanSourceProposal(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *p)
	}
	return out, rows.Err()
}

// ListOpenOn returns the open proposals about some blocks of one stream, newest
// first.
func (s *SourceProposalStore) ListOpenOn(ctx context.Context, projectID, stream string, blockIDs []string) ([]ProposedSourceChange, error) {
	if len(blockIDs) == 0 {
		return nil, nil
	}
	rows, err := s.db.QueryContext(ctx,
		sourceProposalSelect+` WHERE project_id = $1 AND status = 'open' AND stream = $2 AND block_id = ANY($3) ORDER BY created_at DESC, id`,
		projectID, storeutil.DefaultStream(stream), blockIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ProposedSourceChange
	for rows.Next() {
		p, err := scanSourceProposal(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *p)
	}
	return out, rows.Err()
}

// Resolve moves an open proposal to approved, rejected or lapsed, stamping who
// decided it and (optionally) why. It is a no-op if the proposal is already
// resolved, so a duplicate decide races to exactly one terminal outcome, and
// it reports whether this call was the one that resolved it.
func (s *SourceProposalStore) Resolve(ctx context.Context, proposalID string, status SourceProposalStatus, decidedBy, reason string) (bool, error) {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	res, err := s.db.ExecContext(ctx,
		`UPDATE proposed_source_changes
		 SET status = $1, decided_by = $2, decision_reason = $3, decided_at = $4, updated_at = $4
		 WHERE id = $5 AND status = 'open'`,
		string(status), decidedBy, reason, now, proposalID)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// Release reopens a proposal decidedBy approved, for an accept that claimed
// it and was then refused. It reports whether the proposal was reopened.
func (s *SourceProposalStore) Release(ctx context.Context, proposalID, decidedBy string) (bool, error) {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	res, err := s.db.ExecContext(ctx,
		`UPDATE proposed_source_changes
		 SET status = 'open', decided_by = '', decision_reason = '', decided_at = NULL, updated_at = $1
		 WHERE id = $2 AND status = 'approved' AND decided_by = $3`,
		now, proposalID, decidedBy)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// CountOpenApprovals counts the open proposed approvals of a project's
// source in one stream.
func (s *SourceProposalStore) CountOpenApprovals(ctx context.Context, projectID, stream string) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM proposed_source_changes
		 WHERE project_id = $1 AND stream = $2 AND kind = 'approve' AND status = 'open'`,
		projectID, stream).Scan(&n)
	return n, err
}

// OpenProposalKey is an open proposal's place in the order they were made.
type OpenProposalKey struct {
	CreatedAt time.Time
	ID        string
}

// CountOpenByKind counts the open proposals about one stream of a project, by
// kind. A kind with none is absent.
func (s *SourceProposalStore) CountOpenByKind(ctx context.Context, projectID, stream string) (map[SourceProposalKind]int, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT kind, COUNT(*) FROM proposed_source_changes
		 WHERE project_id = $1 AND stream = $2 AND status = 'open' GROUP BY kind`,
		projectID, storeutil.DefaultStream(stream))
	if err != nil {
		return nil, fmt.Errorf("count open source proposals: %w", err)
	}
	defer rows.Close()
	out := map[SourceProposalKind]int{}
	for rows.Next() {
		var kind string
		var n int
		if err := rows.Scan(&kind, &n); err != nil {
			return nil, err
		}
		out[SourceProposalKind(kind)] = n
	}
	return out, rows.Err()
}

// ListOpenAfter returns up to limit open proposals of some kinds about one
// stream of a project, oldest first, after the key when there is one.
func (s *SourceProposalStore) ListOpenAfter(ctx context.Context, projectID, stream string, kinds []SourceProposalKind, after *OpenProposalKey, limit int) ([]ProposedSourceChange, error) {
	names := make([]string, len(kinds))
	for i, k := range kinds {
		names[i] = string(k)
	}
	where := ` WHERE project_id = $1 AND stream = $2 AND status = 'open' AND kind = ANY($3)`
	args := []any{projectID, storeutil.DefaultStream(stream), names, limit}
	if after != nil {
		where += ` AND (created_at, id) > ($5, $6)`
		args = append(args, after.CreatedAt, after.ID)
	}
	rows, err := s.db.QueryContext(ctx, sourceProposalSelect+where+` ORDER BY created_at, id LIMIT $4`, args...)
	if err != nil {
		return nil, fmt.Errorf("page open source proposals: %w", err)
	}
	defer rows.Close()
	var out []ProposedSourceChange
	for rows.Next() {
		p, err := scanSourceProposal(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *p)
	}
	return out, rows.Err()
}

const sourceProposalSelect = `SELECT id, workspace_id, project_id, stream, item_name,
	 block_id, kind, original_source, proposed_source, rationale, found_in_locale,
	 finder_user, status, decided_by, decision_reason, created_at, updated_at, decided_at,
	 unit, source_revision, push_job_id, wrote_source
	 FROM proposed_source_changes`

func scanSourceProposal(row scanner) (*ProposedSourceChange, error) {
	var p ProposedSourceChange
	var kind, status string
	var decidedAt sql.NullTime

	err := row.Scan(
		&p.ID, &p.WorkspaceID, &p.ProjectID, &p.Stream, &p.ItemName,
		&p.BlockID, &kind, &p.OriginalSource, &p.ProposedSource, &p.Rationale, &p.FoundInLocale,
		&p.FinderUser, &status, &p.DecidedBy, &p.DecisionReason, &p.CreatedAt, &p.UpdatedAt, &decidedAt,
		&p.Unit, &p.SourceRevision, &p.PushJobID, &p.WroteSource,
	)
	if err != nil {
		return nil, err
	}
	p.Kind = SourceProposalKind(kind)
	p.Status = SourceProposalStatus(status)
	if decidedAt.Valid {
		d := decidedAt.Time.UTC()
		p.DecidedAt = &d
	}
	return &p, nil
}
