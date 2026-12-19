package billing

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
)

// The reference lookups take their partial unique indexes as generic plans,
// the plans a cached statement runs (see pgtest.GenericPlan).
func TestReferenceLookupsTakeTheirIndexesAsGenericPlans(t *testing.T) {
	db := pgtest.NewTestDB(t)
	_, err := NewPgBillingStore(db)
	require.NoError(t, err)

	plan := pgtest.GenericPlan(t, db, chargedQuery, "w", "deduct", "job-1")
	assert.Contains(t, plan, "credit_ledger_usage_ref", plan)
	plan = pgtest.GenericPlan(t, db, grantedQuery, "w", "cs_1")
	assert.Contains(t, plan, "credit_ledger_purchase_ref", plan)
}
