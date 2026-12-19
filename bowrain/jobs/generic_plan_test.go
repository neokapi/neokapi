package jobs

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
)

// The reads of a push's jobs take the push-id index as generic plans, the
// plans a cached statement runs (see pgtest.GenericPlan).
func TestPushJobReadsTakeThePushIndexAsGenericPlans(t *testing.T) {
	db := pgtest.NewTestDB(t)
	plan := pgtest.GenericPlan(t, db, `SELECT id FROM translation_jobs WHERE `+pushJobsFilter, "push-1")
	assert.Contains(t, plan, "idx_jobs_push_id", plan)
}
