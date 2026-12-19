package storeutil

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/workspace"
)

// WriterRunner is the part of a transaction the writer binding runs on.
type WriterRunner interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// WriterSQL holds the statements of the writer binding in a store's dialect.
// Each takes its arguments in the order its comment gives.
type WriterSQL struct {
	// Claim inserts (project_id, writer, holder_user, holder_claim) unless
	// the row exists.
	Claim string
	// Holder reads holder_user, holder_claim for (project_id, writer).
	Holder string
	// Redeemer reads the user_id that redeemed the claim of (project_id).
	Redeemer string
	// TakeOver sets holder_user (user) and clears holder_claim for
	// (project_id, writer).
	TakeOver string
}

// SegmentWriters returns the writer ids that the segments among names are
// written under, sorted and without repeats. The server's own writer id is
// left out: only the server writes under it (CheckPusher).
func SegmentWriters(names []string) []string {
	var out []string
	for _, name := range names {
		if !strings.HasPrefix(name, workspace.RemoteLogDir) {
			continue
		}
		if w := workspace.SegmentWriter(name); w != "" && w != platstore.ServerWriter {
			out = append(out, w)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// BindWriters holds each writer id that names' segments are written under for
// pushedBy, on q, which is the transaction that stores the segments. The
// first account to write under a writer id holds it, and a writer id another
// account holds refuses the put with a *platstore.ContextWriterHeldError. A
// writer id a claim token holds passes to the member who redeemed that claim
// on that member's first write. With bind false nothing is written: the
// answer is what a put would answer now.
func BindWriters(ctx context.Context, q WriterRunner, stmts WriterSQL, projectID string, pushedBy platstore.Pusher, names []string, bind bool) error {
	if pushedBy.Server || (pushedBy.UserID == "" && pushedBy.Claim == "") {
		return nil
	}
	claim := pushedBy.Claim
	if pushedBy.UserID != "" {
		claim = ""
	}
	for _, w := range SegmentWriters(names) {
		if bind {
			if _, err := q.ExecContext(ctx, stmts.Claim, projectID, w, pushedBy.UserID, claim); err != nil {
				return fmt.Errorf("hold writer id %s: %w", w, err)
			}
		}
		var user, held string
		err := q.QueryRowContext(ctx, stmts.Holder, projectID, w).Scan(&user, &held)
		if errors.Is(err, sql.ErrNoRows) {
			continue // only when bind is false: the writer id is free
		}
		if err != nil {
			return fmt.Errorf("read the holder of writer id %s: %w", w, err)
		}
		switch {
		case user != "":
			if user == pushedBy.UserID {
				continue
			}
		case held != "":
			if pushedBy.UserID == "" && held == pushedBy.Claim {
				continue
			}
			if pushedBy.UserID != "" {
				var redeemer string
				err := q.QueryRowContext(ctx, stmts.Redeemer, held).Scan(&redeemer)
				if err != nil && !errors.Is(err, sql.ErrNoRows) {
					return fmt.Errorf("read who redeemed claim %s: %w", held, err)
				}
				if redeemer == pushedBy.UserID {
					if bind {
						if _, err := q.ExecContext(ctx, stmts.TakeOver, pushedBy.UserID, projectID, w); err != nil {
							return fmt.Errorf("hold writer id %s: %w", w, err)
						}
					}
					continue
				}
			}
		default:
			continue
		}
		return &platstore.ContextWriterHeldError{Writer: w}
	}
	return nil
}

// WarnContestedWriters logs each writer id that the query, run by a
// migration that binds the writer ids already in the logs, names as stamped
// by more than one account. The query returns (project_id, writer) rows. The
// migration binds such a writer id to the account that pushed under it
// first; the warning makes the choice visible.
func WarnContestedWriters(ctx context.Context, tx *sql.Tx, query string) error {
	rows, err := tx.QueryContext(ctx, query)
	if err != nil {
		return fmt.Errorf("read writer ids pushed by more than one account: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var project, writer string
		if err := rows.Scan(&project, &writer); err != nil {
			return err
		}
		slog.WarnContext(ctx, "context writers: a writer id was pushed by more than one account; the earliest pusher holds it",
			"project_id", project, "writer", writer)
	}
	return rows.Err()
}
