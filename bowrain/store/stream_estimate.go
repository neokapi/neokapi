package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/storage"
	"github.com/neokapi/neokapi/bowrain/store/internal/storeutil"
)

// GetStreamEstimate implements platstore.StreamEstimateStore.
func (s *PostgresStore) GetStreamEstimate(ctx context.Context, projectID, stream string) (*platstore.StreamEstimate, error) {
	out := platstore.StreamEstimate{ProjectID: projectID, Stream: storeutil.DefaultStream(stream)}
	var took int64
	err := s.db.QueryRowContext(ctx, `
		SELECT basis, counts, counted_at, took_ms FROM stream_estimates WHERE project_id = $1 AND stream = $2`,
		out.ProjectID, out.Stream).Scan(&out.Basis, &out.Counts, &out.CountedAt, &took)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil //nolint:nilnil // no estimate is not an error
	}
	if err != nil {
		return nil, fmt.Errorf("read the estimate of %s: %w", projectID, err)
	}
	out.Took = time.Duration(took) * time.Millisecond
	return &out, nil
}

// PutStreamEstimate implements platstore.StreamEstimateStore.
func (s *PostgresStore) PutStreamEstimate(ctx context.Context, est platstore.StreamEstimate) error {
	if _, err := s.db.ExecContext(ctx, `
		INSERT INTO stream_estimates AS e (project_id, stream, basis, counts, counted_at, took_ms)
		VALUES ($1, $2, $3, $4, $5, $6)
		ON CONFLICT (project_id, stream) DO UPDATE
		   SET basis = EXCLUDED.basis, counts = EXCLUDED.counts, counted_at = EXCLUDED.counted_at, took_ms = EXCLUDED.took_ms
		 WHERE e.counted_at <= EXCLUDED.counted_at`,
		est.ProjectID, storeutil.DefaultStream(est.Stream), est.Basis, est.Counts, est.CountedAt, est.Took.Milliseconds()); err != nil {
		return fmt.Errorf("store the estimate of %s: %w", est.ProjectID, err)
	}
	return nil
}

// streamContentMark is what MarkStreamContent encodes: the rows with a
// written_xid, and a digest of the few rows without one.
type streamContentMark struct {
	Rows     storage.RowsMark `json:"rows"`
	Settings string           `json:"settings"`
}

// streamContentRows are the rows of project $1 an estimate of stream $2 reads
// that have a written_xid. A project's context belongs to all of its streams.
var streamContentRows = []storage.MarkedRows{
	{Table: "blocks", Where: "project_id = $1 AND stream = $2"},
	{Table: "translations", Where: "project_id = $1 AND stream = $2"},
	{Table: "annotations", Where: "project_id = $1 AND stream = $2"},
	{Table: "unit_decisions", Where: "project_id = $1 AND stream = $2"},
	{Table: "items", Where: "project_id = $1 AND stream = $2"},
	{Table: "context_objects", Where: "project_id = $1"},
}

// streamContentSettings is a digest of the rows of project $1 that say how the
// streams $2 are worked on: a stream, then the ones it took its content over
// from, whose collections it sees. A push writes the governance document again
// when it holds the same, so its digest stands for it.
const streamContentSettings = `SELECT md5(COALESCE(string_agg(held, E'\n' ORDER BY held), '')) FROM (
	SELECT 'project ' || (to_jsonb(p) - 'updated_at')::text AS held FROM projects p WHERE p.id = $1
	UNION ALL SELECT 'stream ' || to_jsonb(s)::text FROM streams s WHERE s.project_id = $1 AND s.name = ANY($2)
	UNION ALL SELECT 'collection ' || (to_jsonb(c) - 'updated_at')::text FROM collections c
		WHERE c.project_id = $1 AND (c.stream = '' OR c.stream = ANY($2))
	UNION ALL SELECT 'governance ' || g.stream || ' ' || g.digest FROM project_governance g WHERE g.project_id = $1) settings`

func (s *PostgresStore) streamContentSettings(ctx context.Context, projectID, stream string) (string, error) {
	streams, err := collectionStreams(ctx, s.db, projectID, stream)
	if err != nil {
		return "", err
	}
	var digest string
	if err := s.db.QueryRowContext(ctx, streamContentSettings, projectID, streams).Scan(&digest); err != nil {
		return "", fmt.Errorf("read the settings of %s: %w", projectID, err)
	}
	return digest, nil
}

// MarkStreamContent implements platstore.StreamEstimateStore.
func (s *PostgresStore) MarkStreamContent(ctx context.Context, projectID, stream string) (string, error) {
	var m streamContentMark
	var err error
	if m.Settings, err = s.streamContentSettings(ctx, projectID, stream); err != nil {
		return "", err
	}
	if m.Rows, err = storage.MarkRows(ctx, s.db, streamContentRows, projectID, storeutil.DefaultStream(stream)); err != nil {
		return "", fmt.Errorf("content of %s: %w", projectID, err)
	}
	b, err := json.Marshal(m)
	return string(b), err
}

// StreamContentHolds implements platstore.StreamEstimateStore. A mark it cannot
// read is one of another release, and does not hold.
func (s *PostgresStore) StreamContentHolds(ctx context.Context, projectID, stream, mark string) (bool, error) {
	var m streamContentMark
	if json.Unmarshal([]byte(mark), &m) != nil {
		return false, nil
	}
	settings, err := s.streamContentSettings(ctx, projectID, stream)
	if err != nil || settings != m.Settings {
		return false, err
	}
	holds, err := m.Rows.Holds(ctx, s.db, streamContentRows, projectID, storeutil.DefaultStream(stream))
	if err != nil {
		return false, fmt.Errorf("content of %s: %w", projectID, err)
	}
	return holds, nil
}
