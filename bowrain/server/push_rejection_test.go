package server

import (
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
)

// A rejection a checkout recorded before records named their wording names none
// in a push. It is about the translation the server has: that one stays out of
// a delivery, and the language is not ready, until there is another.
func TestSyncPush_ARejectionThatNamesNoWordingHoldsItsTranslationBack(t *testing.T) {
	const item = "locales/en.json"
	record := venue.UnitDecision{
		ItemName: item, Unit: "greeting", Variant: "nb",
		Status: string(model.TargetStatusDraft), ReviewState: venue.ReviewStateRejected,
		DecidedBy: "test-user", Updated: time.Now().UTC().Format(time.RFC3339),
	}
	for name, arrives := range map[string]func(t *testing.T, srv *Server, client *apiclient.Client, pid string){
		"it comes with a push": func(t *testing.T, srv *Server, client *apiclient.Client, _ string) {
			_, err := client.Push(t.Context(), map[string][]*model.Block{}, nil, nil, []venue.UnitDecision{record})
			require.NoError(t, err)
			drainWithAuthority(t, srv)
		},
		"it is in the ledger already": func(t *testing.T, srv *Server, _ *apiclient.Client, pid string) {
			ledger, ok := platstore.Capability[platstore.DecisionStore](srv.ContentStore)
			require.True(t, ok)
			_, err := ledger.UpsertUnitDecisions(t.Context(), pid, "main", []venue.UnitDecision{record})
			require.NoError(t, err)
		},
	} {
		t.Run(name, func(t *testing.T) {
			srv, token := newTestServer(t)
			pid := createProject(t, srv, token)
			ts := httptest.NewServer(srv.GetEcho())
			defer ts.Close()
			client := apiclient.NewProjectBearerClient(ts.URL, pid, token)
			proj, err := srv.ContentStore.GetProject(t.Context(), pid)
			require.NoError(t, err)
			proj.TargetLanguages = []model.LocaleID{"nb"}
			proj.Properties = map[string]string{"workflow_enabled": "false"}
			require.NoError(t, srv.ContentStore.UpdateProject(t.Context(), proj))

			// translated is the document with a translation of each text, as a
			// push sends it.
			translated := func(greeting string) map[string][]*model.Block {
				blocks := catalog(map[string]string{"greeting": "Hello world", "farewell": "Goodbye now"})
				blocks[item][0].SetTargetText("nb", greeting)
				blocks[item][1].SetTargetText("nb", "Ha det")
				return blocks
			}
			// ships is what a delivery hands over, and whether the project
			// calls the language ready.
			ships := func() ([]string, bool) {
				t.Helper()
				docs, err := srv.materializeDelivery(t.Context(), proj, "main")
				require.NoError(t, err)
				var out []string
				for _, doc := range docs {
					for _, text := range doc.Texts {
						if len(text.Translation) > 0 {
							out = append(out, model.RunsText(text.Translation))
						}
					}
				}
				stats, err := editorGetDashboardStats(t.Context(), srv.ContentStore, proj, "main")
				require.NoError(t, err)
				require.NoError(t, deriveShipStates(t.Context(), srv.ContentStore, pid, "main", nil, stats))
				return out, shipManifestFromStats(stats)["nb"].Shippable
			}

			_, err = client.Push(t.Context(), translated("Hallo verden"), catalogItems, nil, nil)
			require.NoError(t, err)
			drainWithAuthority(t, srv)
			texts, ready := ships()
			require.ElementsMatch(t, []string{"Hallo verden", "Ha det"}, texts)
			require.True(t, ready)

			arrives(t, srv, client, pid)
			texts, ready = ships()
			assert.Equal(t, []string{"Ha det"}, texts)
			assert.False(t, ready)

			require.NoError(t, srv.ContentStore.StoreBlocksForItem(t.Context(), pid, "main", item, translated("Hei, verden")[item]))
			texts, ready = ships()
			assert.ElementsMatch(t, []string{"Hei, verden", "Ha det"}, texts, "somebody wrote another one")
			assert.True(t, ready)

			// The checkout sends its record again with every push until it has
			// pulled. It says nothing about the new wording.
			_, err = client.Push(t.Context(), map[string][]*model.Block{}, nil, nil, []venue.UnitDecision{record})
			require.NoError(t, err)
			drainWithAuthority(t, srv)
			texts, ready = ships()
			assert.ElementsMatch(t, []string{"Hei, verden", "Ha det"}, texts)
			assert.True(t, ready)
		})
	}
}
