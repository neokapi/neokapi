package store

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
)

// A cached statement runs as a generic plan, where a parameter has no known
// value. The unique index on a block's unit covers only rows with a unit, so
// each lookup by unit states that the unit is not empty; this test holds every
// such lookup to the index.
func TestUnitLookupsTakeTheUnitIndexAsGenericPlans(t *testing.T) {
	db := pgtest.NewTestDB(t)
	_, err := NewPostgresStoreFromDB(db)
	require.NoError(t, err)
	for name, c := range map[string]struct {
		query string
		args  []string
	}{
		"a decision's block":          {blockOfUnitQuery, []string{"p", "main", "a.json", "u1"}},
		"the blocks of units":         {blocksOfUnitsQuery(2), []string{"p", "main", "a.json", "u1", "u2"}},
		"a proposed approval's block": {proposedBlockQuery, []string{"p", "main", "a.json", "u1"}},
	} {
		t.Run(name, func(t *testing.T) {
			plan := pgtest.GenericPlan(t, db, c.query, c.args...)
			assert.Contains(t, plan, "idx_blocks_source_id", plan)
		})
	}
}
