package store

import (
	"context"
	"encoding/json"
	"fmt"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/store/internal/storeutil"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/passage"
)

// streamDiffPage is how many changes one answer of DiffStream lists.
const streamDiffPage = 200

// streamDiffSQL finds what reads differently in the stream $2 and its parent $3
// of project $1, and lists $6 of it from $5 on. $4 names the documents the
// comparison is about, NULL for all.
//
// A branch copies its parent's ids, so a text is paired by its id. A text that
// reached both sides separately has an id on each, and is paired by its place in
// the document. A text reads differently when its words do (content_hash) or its
// inline codes do (source_revision).
const streamDiffSQL = `
WITH s AS (
	SELECT id, item_name, COALESCE(NULLIF(source_id, ''), id) AS unit, position, content_hash, source_revision
	FROM blocks WHERE project_id=$1 AND stream=$2
), p AS (
	SELECT id, item_name, COALESCE(NULLIF(source_id, ''), id) AS unit, position, content_hash, source_revision
	FROM blocks WHERE project_id=$1 AND stream=$3 AND ($4::text[] IS NULL OR item_name = ANY($4::text[]))
), pairs AS (
	SELECT s.id AS sid, p.id AS pid FROM s JOIN p ON p.id = s.id
	UNION ALL
	SELECT mine.id, other.id
	FROM (SELECT * FROM s WHERE NOT EXISTS (SELECT 1 FROM p WHERE p.id = s.id)) mine
	FULL OUTER JOIN (SELECT * FROM p WHERE NOT EXISTS (SELECT 1 FROM s WHERE s.id = p.id)) other
		ON other.item_name = mine.item_name AND other.unit = mine.unit
), here AS (
	SELECT t.block_id AS sid, t.locale, t.target_json->'runs' AS runs
	FROM translations t WHERE t.project_id=$1 AND t.stream=$2 AND COALESCE(t.target_json->'runs', 'null') NOT IN ('null', '[]')
), there AS (
	SELECT pairs.sid, t.locale, t.target_json->'runs' AS runs
	FROM translations t JOIN pairs ON pairs.pid = t.block_id AND pairs.sid IS NOT NULL
	WHERE t.project_id=$1 AND t.stream=$3 AND COALESCE(t.target_json->'runs', 'null') NOT IN ('null', '[]')
), changes AS (
	SELECT pairs.sid, pairs.pid, '' AS locale,
		CASE WHEN pairs.pid IS NULL THEN 'added' WHEN pairs.sid IS NULL THEN 'removed' ELSE 'modified' END AS kind
	FROM pairs LEFT JOIN s ON s.id = pairs.sid LEFT JOIN p ON p.id = pairs.pid
	WHERE pairs.sid IS NULL OR pairs.pid IS NULL
	   OR s.content_hash <> p.content_hash OR s.source_revision <> p.source_revision
	UNION ALL
	SELECT pairs.sid, pairs.pid, t.locale, t.kind
	FROM (
		SELECT COALESCE(here.sid, there.sid) AS sid, COALESCE(here.locale, there.locale) AS locale,
			CASE WHEN there.sid IS NULL THEN 'added' WHEN here.sid IS NULL THEN 'removed' ELSE 'modified' END AS kind
		FROM here FULL OUTER JOIN there ON there.sid = here.sid AND there.locale = here.locale
		WHERE here.sid IS NULL OR there.sid IS NULL OR here.runs <> there.runs
	) t
	JOIN pairs ON pairs.sid = t.sid AND pairs.pid IS NOT NULL
), listed AS (
	SELECT c.*, COALESCE(s.item_name, p.item_name) AS item_name, COALESCE(s.unit, p.unit) AS unit,
		COALESCE(s.position, p.position) AS position,
		count(*) FILTER (WHERE kind = 'added') OVER () AS added,
		count(*) FILTER (WHERE kind = 'modified') OVER () AS modified,
		count(*) FILTER (WHERE kind = 'removed') OVER () AS removed
	FROM changes c LEFT JOIN s ON s.id = c.sid LEFT JOIN p ON p.id = c.pid
	ORDER BY item_name, position, unit, locale OFFSET $5 LIMIT $6
)
SELECT l.added, l.modified, l.removed, l.kind, l.item_name, l.unit, l.locale,
	COALESCE(sb.source_json, pb.source_json),
	COALESCE(CASE WHEN l.locale = '' THEN pb.source_json ELSE (pt.target_json->'runs')::text END, ''),
	COALESCE((st.target_json->'runs')::text, '')
FROM listed l
LEFT JOIN blocks sb ON sb.project_id=$1 AND sb.stream=$2 AND sb.id = l.sid
LEFT JOIN blocks pb ON pb.project_id=$1 AND pb.stream=$3 AND pb.id = l.pid
LEFT JOIN translations st ON l.locale <> '' AND st.project_id=$1 AND st.stream=$2 AND st.block_id = l.sid AND st.locale = l.locale
LEFT JOIN translations pt ON l.locale <> '' AND pt.project_id=$1 AND pt.stream=$3 AND pt.block_id = l.pid AND pt.locale = l.locale
ORDER BY l.item_name, l.position, l.unit, l.locale`

// DiffStream compares what the two streams say now, and not what the change log
// says was done to them: a text edited and edited back is no difference.
//
// A preview holds the documents its pull request changes, and names the ones it
// removes. Every other document of the parent stands as it is, so the comparison
// leaves it out.
func (s *PostgresStore) DiffStream(ctx context.Context, projectID, streamName string, offset int) (*platstore.StreamDiff, error) {
	stream, err := s.GetStream(ctx, projectID, streamName)
	if err != nil {
		return nil, fmt.Errorf("get stream: %w", err)
	}
	diff := &platstore.StreamDiff{
		StreamName: streamName, ParentName: storeutil.DefaultStream(stream.Parent), Changes: []platstore.StreamChange{},
	}
	var documents []string
	if stream.IsOverlay() {
		held, err := stringColumn(ctx, s.db, `SELECT name FROM items WHERE project_id=$1 AND stream=$2`, projectID, streamName)
		if err != nil {
			return nil, fmt.Errorf("list the documents of %q: %w", streamName, err)
		}
		documents = append(append([]string{}, held...), stream.OverlayRemoved()...)
	}

	rows, err := s.db.QueryContext(ctx, streamDiffSQL,
		projectID, streamName, diff.ParentName, documents, max(offset, 0), streamDiffPage)
	if err != nil {
		return nil, fmt.Errorf("compare stream %q with %q: %w", streamName, diff.ParentName, err)
	}
	defer rows.Close()
	for rows.Next() {
		var c platstore.StreamChange
		var document, unit, source, there, here string
		if err := rows.Scan(&diff.Added, &diff.Modified, &diff.Removed,
			&c.ChangeType, &document, &unit, &c.Locale, &source, &there, &here); err != nil {
			return nil, fmt.Errorf("scan a stream change: %w", err)
		}
		// A translation filed under no edition's key has the place of its text.
		edition, _ := model.ParseEditionKey(c.Locale)
		c.Place, c.Source = passage.At(document, unit, edition), UnmarshalSourceRuns(source)
		if c.ChangeType == platstore.ChangeModified {
			if err := json.Unmarshal([]byte(there), &c.Was); err != nil {
				return nil, fmt.Errorf("decode the parent's wording of %s %s: %w", document, unit, err)
			}
		}
		if c.Locale != "" {
			if c.ChangeType == platstore.ChangeRemoved {
				here = there
			}
			if err := json.Unmarshal([]byte(here), &c.Text); err != nil {
				return nil, fmt.Errorf("decode a translation of %s %s: %w", document, unit, err)
			}
		}
		diff.Changes = append(diff.Changes, c)
	}
	return diff, rows.Err()
}
