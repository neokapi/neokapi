package event

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
)

// The roll-up read takes the event-id index as a generic plan, the plan a
// cached statement runs (see pgtest.GenericPlan).
func TestRollupEntriesTakeTheEventIndexAsAGenericPlan(t *testing.T) {
	db := pgtest.NewTestDB(t)
	plan := pgtest.GenericPlan(t, db, rollupEntriesQuery, "a1", "20")
	assert.Contains(t, plan, "audit_log_event_id", plan)
}
