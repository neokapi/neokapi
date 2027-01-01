package billing

import (
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/storage"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
)

// Before version 23 Team was the only plan for sale, so each trial and each payment for a
// plan was for Team.
func TestMigration_PlanOfAPurchase(t *testing.T) {
	db := pgtest.NewTestDB(t)
	at := slices.IndexFunc(Migrations, func(m storage.Migration) bool { return m.Version == 23 })
	require.Positive(t, at)
	require.NoError(t, storage.MigratePostgresNS(db, "billing_schema_migrations", Migrations[:at]))

	bought := time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
	for _, kind := range []PurchaseKind{PurchaseTrial, PurchasePlan, PurchaseCredits} {
		_, err := db.ExecContext(t.Context(), `INSERT INTO billing_purchases (workspace_id, id, kind, stripe_subscription_id, bought_at)
			VALUES ($1, $1, $1, 'sub_1', $2)`, string(kind), bought)
		require.NoError(t, err)
	}

	store, err := NewPgBillingStore(db)
	require.NoError(t, err)
	for kind, want := range map[PurchaseKind]Plan{PurchaseTrial: PlanTeam, PurchasePlan: PlanTeam, PurchaseCredits: ""} {
		purchases, err := store.OpenPurchases(t.Context(), string(kind), time.Now())
		require.NoError(t, err)
		require.Len(t, purchases, 1, "%s", kind)
		assert.Equal(t, want, purchases[0].Plan, "%s", kind)
	}
}
