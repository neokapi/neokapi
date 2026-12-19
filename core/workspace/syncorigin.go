package workspace

import (
	"context"
	"database/sql"
	"fmt"
)

// PulledOps returns the ids of a project's operations that another workspace,
// or a venue, wrote and a pull read from any remote. The operations this
// workspace recorded are not among them, pushed or not.
//
// The answer comes from what this workspace recorded itself: a segment is
// its own when a push of it was confirmed here (workspace_sync_segments.pushed).
// The writer id in a segment's name decides nothing, since whoever can write
// to the remote chooses the name. An operation that a pushed segment holds is
// this workspace's own even when another segment repeats it.
func (w *Workspace) PulledOps(ctx context.Context, key ProjectKey) (map[string]bool, error) {
	db, err := w.sync()
	if err != nil {
		return nil, err
	}
	prefix := string(key) + " "
	rows, err := db.QueryContext(ctx,
		`SELECT name, blob, pushed FROM workspace_sync_segments WHERE substr(remote, 1, length(?)) = ? AND blob <> ''`, prefix, prefix)
	if err != nil {
		return nil, fmt.Errorf("workspace: read sync state: %w", err)
	}
	pulled, pushed, err := segmentsBySide(rows)
	if err != nil {
		return nil, err
	}
	own := map[string]bool{}
	if err := w.eachSegmentOp(ctx, key, pushed, func(id string) { own[id] = true }); err != nil {
		return nil, err
	}
	out := map[string]bool{}
	if err := w.eachSegmentOp(ctx, key, pulled, func(id string) {
		if !own[id] {
			out[id] = true
		}
	}); err != nil {
		return nil, err
	}
	return out, nil
}

// eachSegmentOp calls fn with the id of each operation the segments hold.
func (w *Workspace) eachSegmentOp(ctx context.Context, key ProjectKey, segs []keptSegment, fn func(id string)) error {
	for _, seg := range segs {
		data, err := w.Blob(ctx, seg.blob)
		if err != nil {
			return fmt.Errorf("workspace: read the segment %s: %w", seg.name, err)
		}
		ops, err := DecodeSegment(data, key)
		if err != nil {
			return fmt.Errorf("workspace: read the segment %s: %w", seg.name, err)
		}
		for _, op := range ops {
			fn(op.ID)
		}
	}
	return nil
}

// keptSegment is a segment a sync recorded, and the blob that holds its bytes.
type keptSegment struct{ name, blob string }

// segmentsBySide splits the segments rows lists into those a pull read and
// those this workspace pushed, and closes rows.
func segmentsBySide(rows *sql.Rows) (pulled, pushed []keptSegment, err error) {
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var seg keptSegment
		var mine bool
		if err := rows.Scan(&seg.name, &seg.blob, &mine); err != nil {
			return nil, nil, fmt.Errorf("workspace: read sync state: %w", err)
		}
		if mine {
			pushed = append(pushed, seg)
		} else {
			pulled = append(pulled, seg)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, nil, fmt.Errorf("workspace: read sync state: %w", err)
	}
	return pulled, pushed, nil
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
