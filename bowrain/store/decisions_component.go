package store

import (
	"context"
	"fmt"
	"strconv"
	"sync"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/store/internal/storeutil"
	"github.com/neokapi/neokapi/core/venue"
)

var _ platstore.DecisionsComponentReader = (*PostgresStore)(nil)

// decisionsComponentLimit bounds the streams whose component a store keeps.
// An entry is a few dozen bytes; past the limit the store forgets them all
// and reads each stream's ledger once more.
const decisionsComponentLimit = 1024

// decisionsComponents keeps, per stream, the decisions component of the
// ledger as a whole read found it, with the position that read started from
// (ListUnitDecisionsSince) and the number of records it read.
type decisionsComponents struct {
	mu sync.Mutex
	m  map[[2]string]decisionsComponentEntry
}

type decisionsComponentEntry struct {
	position  int64
	records   int
	component string
}

func (c *decisionsComponents) get(key [2]string) (decisionsComponentEntry, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.m[key]
	return e, ok
}

func (c *decisionsComponents) put(key [2]string, e decisionsComponentEntry) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil || len(c.m) >= decisionsComponentLimit {
		c.m = map[[2]string]decisionsComponentEntry{}
	}
	c.m[key] = e
}

// DecisionsComponent implements platstore.DecisionsComponentReader.
//
// The component kept for a stream still holds when the ledger has as many
// records as the read that computed it and none written at or after that
// read's position. Every record the read did not see was written by a
// transaction at or after the position, so it carries a written_xid at or
// above it (see ListUnitDecisionsSince). A record removed since lowers the
// count, and one written since is counted by the second test. With neither,
// every record held now is one the read saw, unchanged, and as many of them
// as it saw: the same ledger. The check reads only the stream's index
// entries.
func (s *PostgresStore) DecisionsComponent(ctx context.Context, projectID, stream string) (string, error) {
	stream = storeutil.DefaultStream(stream)
	key := [2]string{projectID, stream}
	if e, ok := s.decisionsComponents.get(key); ok {
		var records, written int
		if err := s.db.QueryRowContext(ctx,
			`SELECT count(*), count(*) FILTER (WHERE written_xid >= $3::text::xid8)
			 FROM unit_decisions WHERE project_id=$1 AND stream=$2`,
			projectID, stream, strconv.FormatInt(e.position, 10)).Scan(&records, &written); err != nil {
			return "", fmt.Errorf("check the decisions component: %w", err)
		}
		if records == e.records && written == 0 {
			return e.component, nil
		}
	}
	decisions, position, err := s.ListUnitDecisionsSince(ctx, projectID, stream, 0)
	if err != nil {
		return "", err
	}
	component := venue.DecisionsComponent(decisions)
	if position > 0 {
		s.decisionsComponents.put(key, decisionsComponentEntry{position: position, records: len(decisions), component: component})
	}
	return component, nil
}
