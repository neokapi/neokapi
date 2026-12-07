package state

import (
	"context"
	"fmt"
	"time"
)

// EntryTally counts the ledger's entries in force one way: per actor and
// document key, or per UTC day and document key.
type EntryTally struct {
	Actor string
	Scope string
	// Day is the UTC date the entries were recorded on, YYYY-MM-DD.
	Day     string
	Entries int
}

// EntryTallies counts the entries in force, as EntriesBy counts one actor's,
// grouped per actor and document key, or per day and document key when byDay
// is set, recorded at or after since. It is one grouped read of the ledger.
func (w *WorkStore) EntryTallies(ctx context.Context, byDay bool, since time.Time) ([]EntryTally, error) {
	group := "actor"
	if byDay {
		group = "substr(recorded_at, 1, 10)"
	}
	args := []any{}
	where := "revoked = 0"
	if !since.IsZero() {
		where += " AND recorded_at >= ?"
		args = append(args, since.UTC().Format(entryTimeLayout))
	}
	rows, err := w.db.QueryContext(ctx, `
SELECT `+group+`, scope, COUNT(*) FROM unit_decision
 WHERE `+where+`
 GROUP BY `+group+`, scope`, args...)
	if err != nil {
		return nil, fmt.Errorf("state: tally entries: %w", err)
	}
	defer rows.Close()
	var out []EntryTally
	for rows.Next() {
		var t EntryTally
		var key string
		if err := rows.Scan(&key, &t.Scope, &t.Entries); err != nil {
			return nil, fmt.Errorf("state: scan entry tally: %w", err)
		}
		if byDay {
			t.Day = key
		} else {
			t.Actor = key
		}
		out = append(out, t)
	}
	return out, rows.Err()
}
