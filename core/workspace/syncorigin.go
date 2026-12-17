package workspace

import (
	"context"
	"database/sql"
	"fmt"
)

// PulledOps returns the ids of a project's operations that another workspace,
// or a venue, wrote and a pull read from any remote. The operations this
// workspace recorded are not among them, pushed or not. The answer comes from
// the pulled segments, which name their writer.
func (w *Workspace) PulledOps(ctx context.Context, key ProjectKey) (map[string]bool, error) {
	db, err := w.sync()
	if err != nil {
		return nil, err
	}
	writer, err := heldWriterID(ctx, db)
	if err != nil {
		return nil, err
	}
	prefix := string(key) + " "
	rows, err := db.QueryContext(ctx,
		`SELECT name, blob FROM workspace_sync_segments WHERE substr(remote, 1, length(?)) = ? AND blob <> ''`, prefix, prefix)
	if err != nil {
		return nil, fmt.Errorf("workspace: read sync state: %w", err)
	}
	segs, err := foreignSegments(rows, writer)
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, seg := range segs {
		data, err := w.Blob(ctx, seg.blob)
		if err != nil {
			return nil, fmt.Errorf("workspace: read the pulled segment %s: %w", seg.name, err)
		}
		ops, err := DecodeSegment(data, key)
		if err != nil {
			return nil, fmt.Errorf("workspace: read the pulled segment %s: %w", seg.name, err)
		}
		for _, op := range ops {
			out[op.ID] = true
		}
	}
	return out, nil
}

// keptSegment is a segment a pull read, and the blob that holds its bytes.
type keptSegment struct{ name, blob string }

// foreignSegments reads the segments writer did not write, and closes rows.
func foreignSegments(rows *sql.Rows, writer string) ([]keptSegment, error) {
	defer func() { _ = rows.Close() }()
	var out []keptSegment
	for rows.Next() {
		var seg keptSegment
		if err := rows.Scan(&seg.name, &seg.blob); err != nil {
			return nil, fmt.Errorf("workspace: read sync state: %w", err)
		}
		if SegmentWriter(seg.name) != writer {
			out = append(out, seg)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("workspace: read sync state: %w", err)
	}
	return out, nil
}

// RemoteOps returns the ids of a project's operations that a remote is known
// to hold, sent from here or read from it.
func (w *Workspace) RemoteOps(ctx context.Context, key ProjectKey) (map[string]bool, error) {
	db, err := w.sync()
	if err != nil {
		return nil, err
	}
	prefix := string(key) + " "
	rows, err := db.QueryContext(ctx,
		`SELECT id FROM workspace_sync_known WHERE substr(remote, 1, length(?)) = ?`, prefix, prefix)
	if err != nil {
		return nil, fmt.Errorf("workspace: read sync state: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("workspace: read sync state: %w", err)
		}
		out[id] = true
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("workspace: read sync state: %w", err)
	}
	return out, nil
}
