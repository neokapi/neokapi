package store

import (
	"bytes"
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

// StreamEstimate implements platstore.StreamEstimateStore.
func (s *PostgresStore) StreamEstimate(ctx context.Context, projectID, stream string) (*platstore.StreamEstimate, error) {
	var out platstore.StreamEstimate
	var mark []byte
	var counted, started sql.NullTime
	err := s.db.QueryRowContext(ctx, `
		SELECT counts, basis, content, counted_at, started_at FROM stream_estimates WHERE project_id = $1 AND stream = $2`,
		projectID, storeutil.DefaultStream(stream)).Scan(&out.Counts, &out.Basis, &mark, &counted, &started)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil //nolint:nilnil // no estimate is not an error
	}
	if err != nil {
		return nil, fmt.Errorf("read the estimate of %s: %w", projectID, err)
	}
	if started.Valid {
		out.StartedAt = started.Time.UTC()
	}
	if !counted.Valid {
		return &out, nil
	}
	out.CountedAt = counted.Time.UTC()
	holds, err := s.streamContentHolds(ctx, projectID, stream, mark)
	if err != nil {
		return nil, err
	}
	out.Stale = !holds
	return &out, nil
}

// StartStreamEstimate implements platstore.StreamEstimateStore. The row is the
// lock: of two servers that start a count of the stream, one writes it.
func (s *PostgresStore) StartStreamEstimate(ctx context.Context, projectID, stream string, basis []byte, limit time.Duration) (time.Time, error) {
	mark, err := s.markStreamContent(ctx, projectID, stream)
	if err != nil {
		return time.Time{}, err
	}
	now := time.Now().UTC().Truncate(time.Microsecond) // as the column holds it
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO stream_estimates AS e (project_id, stream, started_at, started_basis, started_content)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (project_id, stream) DO UPDATE
		   SET started_at = EXCLUDED.started_at, started_basis = EXCLUDED.started_basis, started_content = EXCLUDED.started_content
		 WHERE e.started_at IS NULL OR e.started_at <= $6`,
		projectID, storeutil.DefaultStream(stream), now, basis, mark, now.Add(-limit))
	if err != nil {
		return time.Time{}, fmt.Errorf("start the estimate of %s: %w", projectID, err)
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return time.Time{}, err
	}
	return now, nil
}

// FinishStreamEstimate implements platstore.StreamEstimateStore.
func (s *PostgresStore) FinishStreamEstimate(ctx context.Context, projectID, stream string, started time.Time, counts []byte) error {
	set := `counts = $4, basis = started_basis, content = started_content, counted_at = started_at, `
	args := []any{projectID, storeutil.DefaultStream(stream), started, counts}
	if counts == nil {
		set, args = "", args[:3]
	}
	if _, err := s.db.ExecContext(ctx, `
		UPDATE stream_estimates SET `+set+`started_at = NULL, started_basis = NULL, started_content = NULL
		 WHERE project_id = $1 AND stream = $2 AND started_at = $3`, args...); err != nil {
		return fmt.Errorf("store the estimate of %s: %w", projectID, err)
	}
	return nil
}

// streamContentMark is the state of what an estimate of a stream reads in the
// store: the rows with a written_xid, and a digest of the few rows without one.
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

// streamCoverageRows are the ones that count for its coverage. No count of it
// comes from a note, from the project's context, or from a retired file and the
// decisions on it, so these are left out.
var streamCoverageRows = []storage.MarkedRows{
	{Table: "blocks", Where: "project_id = $1 AND stream = $2"},
	{Table: "translations", Where: "project_id = $1 AND stream = $2"},
	{Table: "unit_decisions", Where: "project_id = $1 AND stream = $2 AND " + decisionOnLiveItem},
	{Table: "items", Where: "project_id = $1 AND stream = $2 AND " + itemIsLive},
}

// MarkStreamCoverage implements platstore.StreamCoverageMarker. The mark is a
// digest of the settings and the name of the state of the rows
// (storage.RowsState), so equal marks are marks of the same content.
func (s *PostgresStore) MarkStreamCoverage(ctx context.Context, projectID, stream string) ([]byte, error) {
	settings, err := s.streamContentSettings(ctx, projectID, stream)
	if err != nil {
		return nil, err
	}
	state, err := storage.RowsState(ctx, s.db, streamCoverageRows, projectID, storeutil.DefaultStream(stream))
	if err != nil {
		return nil, fmt.Errorf("content of %s: %w", projectID, err)
	}
	return json.Marshal([]string{settings, state})
}

// StreamCoverageHolds implements platstore.StreamCoverageMarker.
func (s *PostgresStore) StreamCoverageHolds(ctx context.Context, projectID, stream string, mark []byte) (bool, error) {
	now, err := s.MarkStreamCoverage(ctx, projectID, stream)
	return err == nil && bytes.Equal(now, mark), err
}

// streamContentSettings is a digest of the rows of project $1 with the settings
// of the streams $2: a stream, then the ones it took its content over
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

// markStreamContent takes the mark of what an estimate of the stream reads. A
// reader takes it before it reads.
func (s *PostgresStore) markStreamContent(ctx context.Context, projectID, stream string) ([]byte, error) {
	var m streamContentMark
	var err error
	if m.Settings, err = s.streamContentSettings(ctx, projectID, stream); err != nil {
		return nil, err
	}
	if m.Rows, err = storage.MarkRows(ctx, s.db, streamContentRows, projectID, storeutil.DefaultStream(stream)); err != nil {
		return nil, fmt.Errorf("content of %s: %w", projectID, err)
	}
	return json.Marshal(m)
}

// streamContentHolds reports whether all of it is as it was when mark was
// taken. A mark it cannot read is one of another release, and does not hold.
func (s *PostgresStore) streamContentHolds(ctx context.Context, projectID, stream string, mark []byte) (bool, error) {
	var m streamContentMark
	if json.Unmarshal(mark, &m) != nil {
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
