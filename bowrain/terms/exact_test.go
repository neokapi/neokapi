package terms_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/storekey/storekeytest"
	sqlterms "github.com/neokapi/neokapi/bowrain/terms"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// Both writers of the terms rows keep a term's forms and its exact marking: the
// store's own, and the projection of the logs.
func TestPostgresTerms_ExactRoundTrip(t *testing.T) {
	ctx := t.Context()
	concept := termtypes.Concept{ID: "c-guest", Terms: []termtypes.Term{
		{Text: "client", Locale: "en", Status: model.TermForbidden, Forms: []string{"clients"}, Exact: true},
		{Text: "guest", Locale: "en", Status: model.TermPreferred},
	}}
	for name, write := range map[string]func(*sqlterms.PostgresStore) error{
		"the store": func(tb *sqlterms.PostgresStore) error { return tb.AddConcept(ctx, concept) },
		"the projection": func(tb *sqlterms.PostgresStore) error {
			return tb.Replace(ctx, sqlterms.Projection{Concepts: []sqlterms.ProjectedConcept{{Concept: concept, Revision: "r1"}}})
		},
	} {
		t.Run(name, func(t *testing.T) {
			tb, err := sqlterms.NewPostgresStoreFromDB(pgtest.NewTestDB(t), storekeytest.Key(t, "ws-exact"))
			require.NoError(t, err)
			require.NoError(t, write(tb))
			one, ok, err := tb.GetConcept(ctx, concept.ID)
			require.NoError(t, err)
			require.True(t, ok)
			all, err := tb.Concepts(ctx)
			require.NoError(t, err)
			require.Len(t, all, 1)
			for _, got := range []termtypes.Concept{one, all[0]} {
				client, guest := got.Terms[0], got.Terms[1]
				if client.Text != "client" {
					client, guest = guest, client
				}
				assert.Equal(t, []string{"clients"}, client.Forms)
				assert.True(t, client.Exact)
				assert.False(t, guest.Exact)
			}
		})
	}
}
